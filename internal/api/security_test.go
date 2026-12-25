package api_test

import (
	"encoding/json"
	"github.com/pquerna/otp/totp"
	"net/url"
	"testing"
	"time"
)

func TestSecurityGate(t *testing.T) {
	h := bootServer(t, true)
	type data = map[string]any
	const pass = "correct horse battery"
	admin := data{"setup_code": "test-code", "email": "admin@example.test", "name": "Admin", "password": pass}
	post := func(path string, body any, want int, out any) {
		t.Helper()
		if got := h.do("POST", "/api/v1/"+path, body, "cookie", out); got != want {
			t.Fatalf("%s: got %d want %d", path, got, want)
		}
	}
	post("setup/admin", admin, 200, nil)
	check := func(want int) {
		t.Helper()
		if got := h.do("GET", "/api/v1/settings", nil, "cookie", nil); got != want {
			t.Fatalf("settings %d want %d", got, want)
		}
	}
	check(403)
	const sec = "auth/security"
	post(sec, data{"action": "verify", "code": pass}, 200, nil)
	check(403)
	var start struct{ URI string }
	post(sec, data{"action": "totp"}, 200, &start)
	u, err := url.Parse(start.URI)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(u.Query().Get("secret"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var confirmed struct{ Codes []string }
	post(sec, data{"action": "confirm", "code": code}, 200, &confirmed)
	if len(confirmed.Codes) != 10 {
		t.Fatal("missing recovery codes")
	}
	check(200)
	var token struct{ Token string }
	post("api-tokens", data{"name": "test", "role": "admin", "scopes": []string{"settings.update"}}, 200, &token)
	if h.do("PATCH", "/api/v1/settings", data{"org_name": "Example"}, token.Token, nil) != 200 || h.do("POST", "/api/v1/api-tokens", data{"name": "other", "role": "admin"}, token.Token, nil) != 403 {
		t.Fatal("token scope enforcement")
	}
	post("auth/login", data{"email": admin["email"], "password": pass}, 200, nil)
	check(403)
	post(sec, data{"action": "verify", "code": code}, 403, nil)
	post(sec, data{"action": "verify", "code": confirmed.Codes[0]}, 200, nil)
	check(200)
	post(sec, data{"action": "verify", "code": confirmed.Codes[0]}, 403, nil)
	// Age the verified session without sleeping or changing the wall clock.
	db := h.app.Store
	var sealed string
	if err := db.QueryRow(t.Context(), "SELECT security FROM sessions ORDER BY created_at DESC LIMIT 1").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := db.Open(sealed)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err = json.Unmarshal(plain, &state); err != nil {
		t.Fatal(err)
	}
	state["Recent"] = time.Now().Add(-6 * time.Minute).UnixMilli()
	plain, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), "UPDATE sessions SET security=? WHERE security=?", db.Seal(plain), sealed); err != nil {
		t.Fatal(err)
	}
	check(200)
	post("groups", data{"name": "Example"}, 403, nil)
	post(sec, data{"action": "verify", "code": confirmed.Codes[2]}, 200, nil)
	post("groups", data{"name": "Example"}, 200, nil)
	var challenge struct {
		Error struct{ Fields map[string]string }
	}
	wipe := data{"type": "wipe"}
	post("devices/missing/commands", wipe, 403, &challenge)
	grant := challenge.Error.Fields["grant"]
	if grant == "" {
		t.Fatal("missing action binding")
	}
	post(sec, data{"action": "verify", "code": confirmed.Codes[1], "grant": grant}, 200, nil)
	post("devices/other/commands", wipe, 403, nil)
	post("devices/missing/commands", wipe, 404, nil)
	post("devices/missing/commands", wipe, 403, nil)
	post(sec, data{"action": "remove_totp"}, 403, nil)
	if _, err = h.app.Store.Exec(t.Context(), "UPDATE sessions SET last_seen=1"); err != nil {
		t.Fatal(err)
	}
	check(401)
}
