package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/argon2"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const (
	SessionTTL     = 14 * 24 * time.Hour
	APITokenPrefix = "fst_"
)

// argonSlot lets one argon2id computation run at a time. Each one allocates
// its whole memory cost (64 MiB) at once, so two together, or one started
// before the garbage collector has returned the last, can push a container
// with a small memory limit over it and get the process killed mid-request.
var argonSlot = make(chan struct{}, 1)

func argonKey(password, salt []byte, t, m uint32, p uint8, n uint32) []byte {
	argonSlot <- struct{}{}
	defer func() {
		// Hand the block back now rather than when the heap next doubles.
		runtime.GC()
		<-argonSlot
	}()
	return argon2.IDKey(password, salt, t, m, p, n)
}

// HashPassword returns an argon2id hash in the standard encoded form.
func HashPassword(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	key := argonKey([]byte(password), salt, 2, 64*1024, 2, 32)
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=2,p=2$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func CheckPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argonKey([]byte(password), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func validatePerson(email, password string, needPassword bool) error {
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		return op.Invalid("email", "enter a valid email address")
	}
	if needPassword || password != "" {
		if len(password) < 10 {
			return op.Invalid("password", "use at least 10 characters")
		}
	}
	return nil
}

// CreateUser adds a console user.
func (a *App) CreateUser(ctx context.Context, email, name, role, password string) (*core.User, error) {
	email = strings.TrimSpace(email)
	if err := validatePerson(email, password, true); err != nil {
		return nil, err
	}
	if !op.ValidRole(role) {
		return nil, op.Invalid("role", "must be viewer, operator or admin")
	}
	if _, err := a.Store.UserByEmail(ctx, email); err == nil {
		return nil, op.Conflict("a user with this email already exists")
	}
	u := &core.User{ID: NewID(), Email: email, Name: strings.TrimSpace(name), Role: role, PasswordHash: HashPassword(password), CreatedAt: core.Now()}
	if err := a.Store.InsertUser(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

// CreateFirstAdmin creates the first administrator, guarded by the setup code.
func (a *App) CreateFirstAdmin(ctx context.Context, code, email, name, password string) (*core.User, error) {
	code0 := a.SetupCode()
	// One at a time, so two requests cannot both find the instance empty.
	a.setupMu.Lock()
	defer a.setupMu.Unlock()
	if a.Initialized(ctx) {
		return nil, op.Conflict("this instance is already set up; sign in instead")
	}
	key := "setup:" + op.ActorFrom(ctx).IP
	if a.logins.blocked(key) {
		return nil, op.Errorf(429, "too_many_attempts", "too many wrong setup codes; wait a few minutes")
	}
	// The code is read off a log line and typed or pasted: ignore case,
	// dashes and any spaces that came along.
	norm := func(s string) string {
		return strings.ToUpper(strings.Map(func(r rune) rune {
			if r == '-' || unicode.IsSpace(r) {
				return -1
			}
			return r
		}, s))
	}
	if subtle.ConstantTimeCompare([]byte(norm(code)), []byte(norm(code0))) != 1 {
		a.logins.fail(key)
		return nil, op.Invalid("setup_code", "that is not the setup code from the server log")
	}
	return a.CreateUser(ctx, email, name, string(op.Admin), password)
}

// loginLimiter slows down password guessing: 10 failures per address or email per 15 minutes.
// It lives in memory, so each replica counts on its own.
type loginLimiter struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

func (l *loginLimiter) blocked(keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		l.fails = map[string][]time.Time{}
	}
	cut := time.Now().Add(-15 * time.Minute)
	for _, k := range keys {
		recent := l.fails[k][:0]
		for _, t := range l.fails[k] {
			if t.After(cut) {
				recent = append(recent, t)
			}
		}
		l.fails[k] = recent
		if len(recent) >= 10 {
			return true
		}
	}
	return false
}

func (l *loginLimiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		l.fails = map[string][]time.Time{}
	}
	for _, k := range keys {
		l.fails[k] = append(l.fails[k], time.Now())
	}
}

// Login checks credentials and returns the user and a new session token.
func (a *App) Login(ctx context.Context, email, password string) (*core.User, string, error) {
	ip := op.ActorFrom(ctx).IP
	email = strings.ToLower(strings.TrimSpace(email))
	keys := []string{"ip:" + ip, "email:" + email}
	if a.logins.blocked(keys...) {
		return nil, "", op.Errorf(429, "too_many_attempts", "too many failed sign-ins; wait a few minutes")
	}
	u, err := a.Store.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		CheckPassword(HashPassword("x"), password) // keep timing similar for unknown emails
		a.logins.fail(keys...)
		return nil, "", op.Errorf(401, "bad_credentials", "wrong email or password")
	} else if err != nil {
		return nil, "", err
	}
	if u.Disabled || !CheckPassword(u.PasswordHash, password) {
		a.logins.fail(keys...)
		return nil, "", op.Errorf(401, "bad_credentials", "wrong email or password")
	}
	// The session is only stored while the hash that was just checked is still
	// the user's password, so a sign-in racing a password change cannot outlive it.
	token := NewSecret(32)
	ok, err := a.Store.StartSession(ctx, HashSecret(token), u.ID, u.PasswordHash, core.Now().After(SessionTTL))
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", op.Errorf(401, "bad_credentials", "wrong email or password")
	}
	u.LastLoginAt = core.Now()
	actx := op.WithActor(ctx, &op.Actor{Type: "user", ID: u.ID, Name: u.Email, IP: ip})
	a.Audit(actx, "auth.password_verified", "user", u.ID, nil)
	return u, token, nil
}

// NewSession starts a console session for a user without asking for a
// password. It is for the first administrator, right after they are created.
func (a *App) NewSession(ctx context.Context, userID string) (string, error) {
	token := NewSecret(32)
	return token, a.Store.InsertSession(ctx, HashSecret(token), userID, core.Now().After(SessionTTL))
}

// ChangePassword replaces a user's password after checking the current one,
// ends all their sessions and returns the token of one new session.
func (a *App) ChangePassword(ctx context.Context, userID, current, next string) (string, error) {
	u, err := a.Store.User(ctx, userID)
	if err != nil {
		return "", err
	}
	if !CheckPassword(u.PasswordHash, current) {
		return "", op.Invalid("current", "that is not your current password")
	}
	if len(next) < 10 {
		return "", op.Invalid("new", "use at least 10 characters")
	}
	token := NewSecret(32)
	ok, err := a.Store.ChangePassword(ctx, u.ID, u.PasswordHash, HashPassword(next), HashSecret(token), core.Now().After(SessionTTL))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", op.Conflict("your password was changed a moment ago; sign in again")
	}
	return token, nil
}

// ActorForSession resolves a session cookie value to an actor.
func (a *App) ActorForSession(ctx context.Context, token string) *op.Actor {
	if token == "" {
		return nil
	}
	u, err := a.Store.SessionUser(ctx, HashSecret(token))
	if err != nil || u.Disabled {
		return nil
	}
	return &op.Actor{Type: "user", SessionHash: HashSecret(token), ID: u.ID, Name: u.Email, Role: op.Role(u.Role)}
}

// ActorForAPIToken resolves a bearer token to an actor.
func (a *App) ActorForAPIToken(ctx context.Context, token string) *op.Actor {
	if !strings.HasPrefix(token, APITokenPrefix) {
		return nil
	}
	t, err := a.Store.APITokenByHash(ctx, HashSecret(token))
	if err != nil {
		return nil
	}
	return &op.Actor{Type: "token", ID: t.ID, Name: t.Name, Role: op.Role(t.Role)}
}

// CreateAPIToken makes an API token and returns it with its one-time secret.
func (a *App) CreateAPIToken(ctx context.Context, name, role string, expires core.Time, scopes []string) (*core.APIToken, string, error) {
	if strings.TrimSpace(name) == "" {
		return nil, "", op.Invalid("name", "give the token a name")
	}
	if !op.ValidRole(role) {
		return nil, "", op.Invalid("role", "must be viewer, operator or admin")
	}
	secret := APITokenPrefix + NewSecret(24)
	t := &core.APIToken{Scopes: scopes, ID: NewID(), Name: strings.TrimSpace(name), Role: role, Prefix: secret[:10],
		CreatedBy: op.ActorFrom(ctx).Name, CreatedAt: core.Now(), ExpiresAt: expires}
	if err := a.Store.InsertAPIToken(ctx, t, HashSecret(secret)); err != nil {
		return nil, "", err
	}
	return t, secret, nil
}
