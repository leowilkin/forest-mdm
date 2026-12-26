// Package app is Forest's core: devices, groups, policies, commands, people
// and the channel registry. API operations and channels both call into it.
package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// Version is set at build time with -ldflags "-X forestmdm/internal/app.Version=...".
var Version = "dev"

// Config is read from the environment; see docs/self-hosting/configuration.md.
type Config struct {
	Addr        string // FOREST_ADDR, default :8080
	DatabaseURL string // FOREST_DATABASE_URL, default sqlite:<data>/forest.db
	DataDir     string // FOREST_DATA_DIR, default ./data
	PublicURL   string // FOREST_PUBLIC_URL, optional; can be set during setup instead
	SecretKey   string // FOREST_SECRET_KEY, optional; generated into the data dir if empty
	SetupCode   string // FOREST_SETUP_CODE, optional; printed to the log if empty
	AgentDir    string // FOREST_AGENT_DIR, where prebuilt agent binaries live
	TrustProxy  bool   // FOREST_TRUST_PROXY, honour X-Forwarded-* headers
	LogJSON     bool   // FOREST_LOG_FORMAT=json
	Dev         bool   // FOREST_DEV, relaxes cookie security for http://localhost
}

func ConfigFromEnv() Config {
	get := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return def
	}
	c := Config{
		Addr:       get("FOREST_ADDR", ":8080"),
		DataDir:    get("FOREST_DATA_DIR", "./data"),
		PublicURL:  strings.TrimRight(os.Getenv("FOREST_PUBLIC_URL"), "/"),
		SecretKey:  os.Getenv("FOREST_SECRET_KEY"),
		SetupCode:  os.Getenv("FOREST_SETUP_CODE"),
		TrustProxy: get("FOREST_TRUST_PROXY", "") != "",
		LogJSON:    get("FOREST_LOG_FORMAT", "") == "json",
		Dev:        get("FOREST_DEV", "") != "",
	}
	c.DatabaseURL = get("FOREST_DATABASE_URL", "sqlite:"+filepath.Join(c.DataDir, "forest.db"))
	c.AgentDir = get("FOREST_AGENT_DIR", filepath.Join(c.DataDir, "agents"))
	return c
}

type App struct {
	Config Config
	Store  *store.Store
	Log    *slog.Logger

	key      [32]byte
	channels []Channel
	wake     wakeHub

	setupMu   sync.Mutex
	setupCode string

	logins loginLimiter

	// AppFetchClient downloads app files for apps.upload with a source_url.
	// Nil means a client that only reaches public addresses; tests replace it.
	AppFetchClient *http.Client
}

// New opens the store, loads the instance key and seeds built-in data.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*App, error) {
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	a := &App{Config: cfg, Store: st, Log: log, wake: wakeHub{waiters: map[string][]chan struct{}{}}}
	if err := a.loadKey(); err != nil {
		return nil, err
	}
	st.Seal = func(plain []byte) string { return base64.StdEncoding.EncodeToString(a.Encrypt(plain)) }
	st.Open = func(sealed string) ([]byte, error) {
		raw, err := base64.StdEncoding.DecodeString(sealed)
		if err != nil {
			return nil, err
		}
		return a.Decrypt(raw)
	}
	// Replicas that start together all seed; the insert is a no-op for all but one.
	if err := st.EnsureGroup(ctx, &core.Group{ID: core.AllDevicesGroupID, Name: "All devices",
		Description: "Every device in this instance.", Builtin: true, CreatedAt: core.Now()}); err != nil {
		return nil, err
	}
	if err := a.adoptOwnerLabels(ctx); err != nil {
		return nil, fmt.Errorf("assign devices to people: %w", err)
	}
	return a, nil
}

func (a *App) Close() error { return a.Store.Close() }

// Maintain does the server's housekeeping until ctx ends: once a minute it
// expires commands no device answered in time. Every replica may run it.
func (a *App) Maintain(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if n, err := a.Store.ExpireCommands(ctx); err != nil && ctx.Err() == nil {
			a.Log.Warn("expire commands", "err", err)
		} else if n > 0 {
			a.Log.Info("expired commands no device answered in time", "count", n)
		}
		// An upload that was cut off, or a file left by a version deleted
		// mid-upload, is removed once nobody can still be writing it.
		if n, err := a.Store.CleanBlobs(ctx, core.Now().After(-24*time.Hour)); err != nil && ctx.Err() == nil {
			a.Log.Warn("clean stored files", "err", err)
		} else if n > 0 {
			a.Log.Info("removed unused stored files", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// NewID returns a time-ordered unique id.
func NewID() string {
	id, err := uuid.NewV7()
	if err != nil {
		panic(err)
	}
	return id.String()
}

// NewSecret returns n random bytes as lowercase hex.
func NewSecret(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// HashSecret is how bearer secrets (sessions, API tokens, device secrets) are stored.
func HashSecret(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ---- instance key and secret settings ----

func (a *App) loadKey() error {
	if a.Config.SecretKey != "" {
		a.key = sha256.Sum256([]byte(a.Config.SecretKey))
		return nil
	}
	if a.Store.Postgres() {
		a.Log.Warn("FOREST_SECRET_KEY is not set: using a key file in the data directory. Set it explicitly when running more than one replica.")
	}
	path := filepath.Join(a.Config.DataDir, "secret.key")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(a.Config.DataDir, 0o700); err != nil {
			return err
		}
		b = []byte(NewSecret(32))
		if err := os.WriteFile(path, b, 0o600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	a.key = sha256.Sum256([]byte(strings.TrimSpace(string(b))))
	return nil
}

// Encrypt seals data with the instance key (AES-256-GCM).
func (a *App) Encrypt(plain []byte) []byte {
	block, _ := aes.NewCipher(a.key[:])
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	return gcm.Seal(nonce, nonce, plain, nil)
}

func (a *App) Decrypt(sealed []byte) ([]byte, error) {
	block, _ := aes.NewCipher(a.key[:])
	gcm, _ := cipher.NewGCM(block)
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
}

// Setting reads an instance setting; secret ones are decrypted. Missing settings return "".
func (a *App) Setting(ctx context.Context, key string) string {
	v, secret, err := a.Store.Setting(ctx, key)
	if err != nil {
		return ""
	}
	if !secret {
		return v
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return ""
	}
	plain, err := a.Decrypt(raw)
	if err != nil {
		a.Log.Error("cannot decrypt setting; was FOREST_SECRET_KEY changed?", "key", key)
		return ""
	}
	return string(plain)
}

// SetSetting stores an instance setting. Secret ones are encrypted at rest.
func (a *App) SetSetting(ctx context.Context, key, value string, secret bool) error {
	if secret {
		value = base64.StdEncoding.EncodeToString(a.Encrypt([]byte(value)))
	}
	return a.Store.SetSetting(ctx, key, value, secret)
}

// Well-known setting keys.
const (
	SettingOrgName   = "org.name"
	SettingPublicURL = "server.public_url"
)

// OrgName is the organization name shown to people and devices.
func (a *App) OrgName(ctx context.Context) string {
	if v := a.Setting(ctx, SettingOrgName); v != "" {
		return v
	}
	return "Forest"
}

// PublicURL is the https://host[:port] devices use to reach this server,
// without a trailing slash. Empty until configured.
func (a *App) PublicURL(ctx context.Context) string {
	if a.Config.PublicURL != "" {
		return a.Config.PublicURL
	}
	return strings.TrimRight(a.Setting(ctx, SettingPublicURL), "/")
}

// ---- audit ----

// Audit records an action by the current actor. detail may be nil.
func (a *App) Audit(ctx context.Context, action, targetType, targetID string, detail any) {
	actor := op.ActorFrom(ctx)
	e := &core.AuditEntry{ID: NewID(), At: core.Now(), ActorType: actor.Type, ActorID: actor.ID, ActorName: actor.Name,
		Action: action, TargetType: targetType, TargetID: targetID, IP: actor.IP}
	if detail != nil {
		e.Detail, _ = json.Marshal(detail)
	}
	if err := a.Store.InsertAudit(ctx, e); err != nil {
		a.Log.Error("audit", "err", err)
	}
}

// ---- wake hub: lets a queued command end a device's long poll at once ----

type wakeHub struct {
	mu      sync.Mutex
	waiters map[string][]chan struct{}
}

// Wake releases anything waiting on key (normally a device id) in this process.
func (a *App) Wake(key string) {
	a.wake.mu.Lock()
	for _, ch := range a.wake.waiters[key] {
		close(ch)
	}
	delete(a.wake.waiters, key)
	a.wake.mu.Unlock()
}

// WaitWake blocks until Wake(key), the timeout or ctx ends. It returns true if woken.
func (a *App) WaitWake(ctx context.Context, key string, timeout time.Duration) bool {
	ch := make(chan struct{})
	a.wake.mu.Lock()
	a.wake.waiters[key] = append(a.wake.waiters[key], ch)
	a.wake.mu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	a.wake.mu.Lock()
	ws := a.wake.waiters[key]
	for i, w := range ws {
		if w == ch {
			a.wake.waiters[key] = append(ws[:i], ws[i+1:]...)
			break
		}
	}
	if len(a.wake.waiters[key]) == 0 {
		delete(a.wake.waiters, key)
	}
	a.wake.mu.Unlock()
	return false
}

// ---- first-run setup code ----

// SetupCode returns the one-time code that authorizes creating the first
// administrator. It comes from FOREST_SETUP_CODE or is generated per start.
func (a *App) SetupCode() string {
	a.setupMu.Lock()
	defer a.setupMu.Unlock()
	if a.setupCode == "" {
		a.setupCode = a.Config.SetupCode
		if a.setupCode == "" {
			// 80 random bits, shown in groups of five so it can be read off a log.
			s := strings.ToUpper(NewSecret(10))
			a.setupCode = s[:5] + "-" + s[5:10] + "-" + s[10:15] + "-" + s[15:]
		}
	}
	return a.setupCode
}

// Initialized reports whether the first administrator exists.
func (a *App) Initialized(ctx context.Context) bool {
	n, err := a.Store.CountUsers(ctx)
	return err == nil && n > 0
}

func wrapNotFound(err error, what string) error {
	if errors.Is(err, store.ErrNotFound) {
		return op.NotFound(what)
	}
	return err
}

var _ = fmt.Sprintf
