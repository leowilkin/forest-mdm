package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
	"github.com/go-webauthn/webauthn/protocol"
	wa "github.com/go-webauthn/webauthn/webauthn"
	"github.com/pquerna/otp/totp"
)

type factors struct {
	Secret   string
	Last     int64
	Keys     []wa.Credential
	Codes    []string
	Idle     int
	Failures int
	Until    int64
}

func (f *factors) enabled() bool { return f.Secret != "" || len(f.Keys) > 0 }

type proof struct {
	Verified  bool
	Recent    int64
	Grant     string
	Pending   string
	Challenge *wa.SessionData
	Mode      string
	Deadline  int64
}

func (s *Server) loadSecurity(ctx context.Context, x *op.Actor) (f factors, p proof, err error) {
	db := s.App.Store
	f.Idle = 30
	b, e := db.KVGet(ctx, "auth.factors", x.ID)
	if e == nil {
		plain, e := s.App.Decrypt(b)
		if e != nil {
			return f, p, e
		}
		if e = json.Unmarshal(plain, &f); e != nil {
			return f, p, e
		}
	} else if !errors.Is(e, store.ErrNotFound) {
		return f, p, e
	}
	var enc string
	var last int64
	now := time.Now().UnixMilli()
	err = db.QueryRow(ctx, "SELECT security, CASE WHEN last_seen=0 THEN created_at ELSE last_seen END FROM sessions WHERE token_hash=? AND user_id=? AND expires_at>?", x.SessionHash, x.ID, now).Scan(&enc, &last)
	if err != nil || now-last >= int64(f.Idle)*60000 {
		return f, p, op.Unauthorized()
	}
	if enc != "" {
		plain, e := db.Open(enc)
		if e != nil {
			return f, p, e
		}
		err = json.Unmarshal(plain, &p)
	}
	return
}

func (s *Server) authorize(ctx context.Context, m op.Meta, in any) error {
	x := op.ActorFrom(ctx)
	if m.Role == op.Public {
		return nil
	}
	db := s.App.Store
	if x.Type == "token" {
		if m.NoMCP && m.ID != "auth.me" {
			return op.Forbidden("sign in through the console")
		}
		if m.Method == "GET" {
			return nil
		}
		var scopes string
		if err := db.QueryRow(ctx, "SELECT scopes FROM api_tokens WHERE id=?", x.ID).Scan(&scopes); err != nil || !slices.Contains(strings.Split(scopes, ","), m.ID) {
			return op.Forbidden("create a token with the %s scope", m.ID)
		}
		return nil
	}
	if x.Type != "user" {
		return op.Unauthorized()
	}
	if m.ID == "auth.logout" || m.ID == "auth.security" {
		return nil
	}
	f, p, e := s.loadSecurity(ctx, x)
	if e != nil {
		return e
	}
	now := time.Now().UnixMilli()
	if m.ID != "auth.me" && !p.Verified && (f.enabled() || x.Role == op.Admin) {
		return op.Errorf(403, "mfa_required", "complete account verification first")
	}
	if m.Method != "GET" {
		b, e := json.Marshal(in)
		if e != nil {
			return e
		}
		var cmd struct{ Type string }
		_ = json.Unmarshal(b, &cmd)
		wipe := m.ID == "android.enterprise.unbind" || m.ID == "android.devices.remove" || ((m.ID == "commands.bulk" || m.ID == "devices.command") && slices.Contains([]string{"wipe", "unenroll", "raw"}, cmd.Type))
		if wipe || now-p.Recent >= 300000 {
			digest := app.HashSecret(m.ID + string(b))
			if !wipe || p.Grant != digest || now-p.Recent >= 60000 {
				e := op.Errorf(403, "reauth", "verify your identity to continue")
				if wipe {
					e.Fields = map[string]string{"grant": digest}
				}
				return e
			}
			// Serialize consumption with verification, including across replicas.
			e = db.WithKVLock(ctx, "auth", x.ID, func(ctx context.Context) error {
				_, fresh, e := s.loadSecurity(ctx, x)
				if e != nil {
					return e
				}
				if fresh.Grant != digest || fresh.Recent != p.Recent {
					return op.Forbidden("verify this action again")
				}
				fresh.Grant = ""
				return s.saveProof(ctx, x, fresh)
			})
			if e != nil {
				return e
			}
		}
	}
	if m.Method == "GET" {
		return nil
	}
	_, e = db.Exec(ctx, "UPDATE sessions SET last_seen=? WHERE token_hash=? AND last_seen<?", now, x.SessionHash, now-15000)
	return e
}
func (s *Server) saveProof(ctx context.Context, x *op.Actor, p proof) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.App.Store.Exec(ctx, "UPDATE sessions SET security=?,last_seen=? WHERE token_hash=?", s.App.Store.Seal(b), time.Now().UnixMilli(), x.SessionHash)
	return err
}

type securityInput struct {
	Action     string `json:"action"`
	Code       string `json:"code,omitempty"`
	Grant      string `json:"grant,omitempty"`
	Credential string `json:"credential,omitempty"`
	Session    string `json:"session,omitempty"`
	Minutes    int    `json:"minutes,omitempty"`
}
type sessionInfo struct {
	ID      string `json:"id"`
	Created int64  `json:"created"`
	Current bool   `json:"current"`
}
type securityInfo struct {
	Required bool          `json:"required"`
	TOTP     bool          `json:"totp"`
	Passkeys int           `json:"passkeys"`
	Codes    []string      `json:"codes,omitempty"`
	URI      string        `json:"uri,omitempty"`
	Options  string        `json:"options,omitempty"`
	Minutes  int           `json:"minutes"`
	Sessions []sessionInfo `json:"sessions,omitempty"`
}

func (s *Server) registerSecurity() {
	op.Register(s.Registry, op.Meta{ID: "auth.security", Method: "POST", Path: "/auth/security", Role: op.Viewer, Tag: "auth", Summary: "Manage second factors and verify a browser session", NoMCP: true, NoAudit: true}, s.security)
}
func (s *Server) security(ctx context.Context, in securityInput) (out securityInfo, err error) {
	x := op.ActorFrom(ctx)
	if x.Type != "user" {
		return out, op.Unauthorized()
	}
	db := s.App.Store
	var denied error
	err = db.WithKVLock(ctx, "auth", x.ID, func(ctx context.Context) error {
		f, p, e := s.loadSecurity(ctx, x)
		if e != nil {
			return e
		}
		now := time.Now()
		ms := now.UnixMilli()
		required := !p.Verified && (x.Role == op.Admin || f.enabled())
		recent := ms-p.Recent < 300000
		if in.Action == "activity" {
			if required {
				return op.Forbidden("complete account verification first")
			}
			_, e = db.Exec(ctx, "UPDATE sessions SET last_seen=? WHERE token_hash=?", ms, x.SessionHash)
			return e
		}
		if in.Action == "status" {
			out.Required = required
			out.TOTP = f.Secret != ""
			out.Passkeys = len(f.Keys)
			out.Minutes = f.Idle
			if required {
				return nil
			}
			rows, e := db.Query(ctx, "SELECT token_hash,created_at FROM sessions WHERE user_id=? AND expires_at>? AND (CASE WHEN last_seen=0 THEN created_at ELSE last_seen END)>?", x.ID, ms, ms-int64(f.Idle)*60000)
			if e != nil {
				return e
			}
			defer rows.Close()
			for rows.Next() {
				var item sessionInfo
				var hash string
				if e = rows.Scan(&hash, &item.Created); e != nil {
					return e
				}
				item.Current = hash == x.SessionHash
				item.ID = app.HashSecret(hash)
				out.Sessions = append(out.Sessions, item)
			}
			return rows.Err()
		}
		if f.Until > ms && f.Failures >= 8 {
			return op.Errorf(429, "rate_limit", "wait five minutes before trying again")
		}
		if f.Until <= ms {
			f.Failures = 0
			f.Until = ms + 300000
		}
		verified, changed := false, false
		if in.Action != "verify" && in.Action != "assert" && in.Action != "login" && (!recent || required && f.enabled()) {
			return op.Errorf(403, "reauth", "verify your identity first")
		}
		switch in.Action {
		case "verify":
			if !f.enabled() {
				u, e := db.User(ctx, x.ID)
				if e != nil {
					return e
				}
				verified = app.CheckPassword(u.PasswordHash, in.Code)
			} else {
				if f.Secret != "" {
					verified = f.check(in.Code, now)
				}
				if i := slices.Index(f.Codes, app.HashSecret(in.Code)); i >= 0 {
					f.Codes = slices.Delete(f.Codes, i, i+1)
					verified = true
				}
			}
		case "totp":
			k, e := totp.Generate(totp.GenerateOpts{Issuer: "Forest", AccountName: x.Name})
			if e != nil {
				return e
			}
			p.Pending = k.Secret()
			p.Deadline = ms + 300000
			p.Mode = "totp"
			out.URI = k.URL()
		case "confirm":
			if p.Mode != "totp" || ms >= p.Deadline {
				return op.BadRequest("start authenticator setup again")
			}
			tmp := factors{Secret: p.Pending}
			if tmp.check(in.Code, now) {
				f.Secret = tmp.Secret
				f.Last = tmp.Last
				changed = true
				p.Pending = ""
				p.Mode = ""
			}
		case "register", "login", "create", "assert":
			verified, changed, e = s.passkey(ctx, x, &f, &p, in, &out)
			if e != nil {
				return e
			}
		case "remove_totp":
			f.Secret = ""
			changed = true
		case "remove_keys":
			f.Keys = nil
			changed = true
		case "recovery":
			if !f.enabled() {
				return op.BadRequest("add a second factor first")
			}
			changed = true
		case "timeout":
			if in.Minutes < 5 || in.Minutes > 480 {
				return op.BadRequest("choose 5 to 480 minutes")
			}
			f.Idle = in.Minutes
		case "revoke":
			rows, e := db.Query(ctx, "SELECT token_hash FROM sessions WHERE user_id=?", x.ID)
			if e != nil {
				return e
			}
			var target string
			for rows.Next() {
				var hash string
				if e = rows.Scan(&hash); e != nil {
					rows.Close()
					return e
				}
				if app.HashSecret(hash) == in.Session && hash != x.SessionHash {
					target = hash
				}
			}
			rows.Close()
			if target == "" {
				return op.NotFound("session")
			}
			_, e = db.Exec(ctx, "DELETE FROM sessions WHERE token_hash=? AND user_id=?", target, x.ID)
			return e
		default:
			return op.BadRequest("unknown security action")
		}
		if changed {
			if !f.enabled() && x.Role == op.Admin {
				return op.Forbidden("add another factor before removing this one")
			}
			f.Codes = nil
			if f.enabled() {
				for range 10 {
					code := app.NewSecret(15)
					out.Codes = append(out.Codes, code)
					f.Codes = append(f.Codes, app.HashSecret(code))
				}
			}
			if _, e = db.Exec(ctx, "DELETE FROM sessions WHERE user_id=? AND token_hash<>?", x.ID, x.SessionHash); e != nil {
				return e
			}
			p = proof{Verified: f.enabled(), Recent: ms}
		} else if verified {
			p = proof{Verified: f.enabled(), Recent: ms, Grant: in.Grant}
		} else if slices.Contains([]string{"verify", "assert", "create", "confirm"}, in.Action) {
			f.Failures++
			denied = op.Forbidden("verification failed. Try a new code or another method")
		}
		if changed || verified {
			f.Failures = 0
		}
		b, e := json.Marshal(f)
		if e != nil {
			return e
		}
		if e = db.KVSet(ctx, "auth.factors", x.ID, s.App.Encrypt(b)); e != nil {
			return e
		}
		return s.saveProof(ctx, x, p)
	})
	if err == nil {
		err = denied
	}
	if in.Action != "status" && in.Action != "activity" {
		s.App.Audit(ctx, "auth.security", "user", x.ID, map[string]any{"action": safeAction(in.Action), "success": err == nil})
	}
	return
}
func safeAction(a string) string {
	if slices.Contains(strings.Fields("verify totp confirm register login create assert remove_totp remove_keys recovery timeout revoke"), a) {
		return a
	}
	return "unknown"
}
func (f *factors) check(code string, t time.Time) bool {
	for _, offset := range []int{0, -1, 1} {
		at := t.Add(time.Duration(offset) * 30 * time.Second)
		step := at.Unix() / 30
		expected, e := totp.GenerateCode(f.Secret, at)
		if e == nil && step > f.Last && subtle.ConstantTimeCompare([]byte(expected), []byte(code)) == 1 {
			f.Last = step
			return true
		}
	}
	return false
}

type passUser struct {
	actor *op.Actor
	f     *factors
}

func (u passUser) WebAuthnID() []byte                   { return []byte(u.actor.ID) }
func (u passUser) WebAuthnName() string                 { return u.actor.Name }
func (u passUser) WebAuthnDisplayName() string          { return u.actor.Name }
func (u passUser) WebAuthnCredentials() []wa.Credential { return u.f.Keys }
func (s *Server) passkey(ctx context.Context, x *op.Actor, f *factors, p *proof, in securityInput, out *securityInfo) (bool, bool, error) {
	origin, e := url.Parse(s.App.PublicURL(ctx))
	if e != nil || origin.Scheme != "https" || origin.Hostname() == "" {
		return false, false, op.BadRequest("set the permanent HTTPS address in Settings before using passkeys")
	}
	w, e := wa.New(&wa.Config{RPID: origin.Hostname(), RPDisplayName: "Forest", RPOrigins: []string{"https://" + origin.Host}, AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired}})
	if e != nil {
		return false, false, e
	}
	u := passUser{x, f}
	if in.Action == "register" || in.Action == "login" {
		var options any
		if in.Action == "register" {
			options, p.Challenge, e = w.BeginRegistration(u)
		} else {
			options, p.Challenge, e = w.BeginLogin(u, wa.WithUserVerification(protocol.VerificationRequired))
		}
		if e != nil {
			return false, false, op.BadRequest("could not start passkey verification")
		}
		p.Mode = in.Action
		p.Deadline = time.Now().Add(3 * time.Minute).UnixMilli()
		b, e := json.Marshal(options)
		out.Options = string(b)
		return false, false, e
	}
	challenge, mode := p.Challenge, p.Mode
	p.Challenge = nil
	p.Mode = ""
	if challenge == nil || time.Now().UnixMilli() >= p.Deadline {
		return false, false, nil
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(in.Credential))
	if e != nil {
		return false, false, e
	}
	if in.Action == "create" && mode == "register" {
		c, e := w.FinishRegistration(u, *challenge, req)
		if e != nil {
			return false, false, nil
		}
		for _, k := range f.Keys {
			if slices.Equal(k.ID, c.ID) {
				return false, false, op.Conflict("this passkey is already registered")
			}
		}
		f.Keys = append(f.Keys, *c)
		return false, true, nil
	}
	if in.Action == "assert" && mode == "login" {
		c, e := w.FinishLogin(u, *challenge, req)
		if e != nil || c.Authenticator.CloneWarning {
			return false, false, nil
		}
		for i, k := range f.Keys {
			if slices.Equal(k.ID, c.ID) {
				f.Keys[i] = *c
				return true, false, nil
			}
		}
	}
	return false, false, nil
}
