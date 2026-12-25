package android

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

// Enrollment modes: one Google enrollment token per Forest token and mode.
const (
	modeManaged = "managed" // company-owned, fully managed (device owner)
	modeProfile = "profile" // personal device with a work profile
)

const (
	tokenLifetime = 30 * 24 * time.Hour
	tokenRenew    = 7 * 24 * time.Hour // make a new code when less than this is left
)

// tokenData travels with the Google enrollment token as additionalData and
// comes back from Google on every device enrolled with it. It is how a new
// device is tied to the Forest enrollment link: the value is set by this
// server and returned by Google's API, never chosen by the device.
type tokenData struct {
	ForestToken string `json:"forest_token"` // the Forest token's id (not its secret)
	Mode        string `json:"mode"`
}

// cachedToken is a Google enrollment token kept (encrypted) in kv so every
// replica shows the same code until it nears expiry.
type cachedToken struct {
	Name    string    `json:"name"` // enterprises/x/enrollmentTokens/y
	Value   string    `json:"value"`
	QR      string    `json:"qr"`
	Expires time.Time `json:"expires"`
}

func tokenKey(tokenID, mode string) string { return tokenID + "/" + mode }

func (c *Channel) loadToken(ctx context.Context, key string) (*cachedToken, bool) {
	sealed, err := c.a.Store.KVGet(ctx, bucketTokens, key)
	if err != nil {
		return nil, false
	}
	plain, err := c.a.Decrypt(sealed)
	if err != nil {
		return nil, false
	}
	var t cachedToken
	if json.Unmarshal(plain, &t) != nil || t.Value == "" {
		return nil, false
	}
	return &t, true
}

// enrollmentToken returns the Google enrollment token for a Forest token and
// mode, creating one when there is none or the current one is about to expire.
// The Forest token's limits are passed on as far as Google has them: its
// expiry caps the lifetime, and a single-use link becomes a one-time token.
func (c *Channel) enrollmentToken(ctx context.Context, cl *client, tok *core.EnrollmentToken, mode string) (*cachedToken, error) {
	now := time.Now()
	life := tokenLifetime
	capped := false
	if !tok.ExpiresAt.IsZero() {
		if left := tok.ExpiresAt.Sub(now); left < life {
			life, capped = left, true
		}
	}
	key := tokenKey(tok.ID, mode)
	if t, ok := c.loadToken(ctx, key); ok {
		left := t.Expires.Sub(now)
		// A code capped by the link's own expiry cannot be made to last longer.
		if left > tokenRenew || (capped && left > time.Minute && t.Expires.After(tok.ExpiresAt.Add(-time.Minute))) {
			return t, nil
		}
	}
	if err := c.ensureDefaultPolicy(ctx, cl); err != nil {
		return nil, err
	}
	usage := "PERSONAL_USAGE_DISALLOWED"
	if mode == modeProfile {
		usage = "PERSONAL_USAGE_ALLOWED"
	}
	data, _ := json.Marshal(tokenData{ForestToken: tok.ID, Mode: mode})
	created, err := cl.svc.Enterprises.EnrollmentTokens.Create(cl.enterprise, &androidmanagement.EnrollmentToken{
		PolicyName:         defaultPolicyName(cl),
		AdditionalData:     string(data),
		AllowPersonalUsage: usage,
		Duration:           fmt.Sprintf("%ds", int64(life.Seconds())),
		OneTimeOnly:        tok.MaxUses == 1,
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	t := &cachedToken{Name: created.Name, Value: created.Value, QR: created.QrCode, Expires: now.Add(life)}
	if ts, err := time.Parse(time.RFC3339, created.ExpirationTimestamp); err == nil {
		t.Expires = ts
	}
	plain, _ := json.Marshal(t)
	if err := c.a.Store.KVSet(ctx, bucketTokens, key, c.a.Encrypt(plain)); err != nil {
		return nil, err
	}
	return t, nil
}

// cleanupTokens deletes the Google enrollment tokens of Forest links that were
// revoked, deleted, expired or used up, so their QR codes stop working at
// Google too. Part of every sync.
func (c *Channel) cleanupTokens(ctx context.Context, cl *client) {
	keys, err := c.a.Store.KVKeys(ctx, bucketTokens, "")
	if err != nil {
		return
	}
	for _, key := range keys {
		id, _, _ := strings.Cut(key, "/")
		if tok, err := c.a.Store.EnrollmentToken(ctx, id); err == nil && tok.Usable() {
			continue
		}
		c.deleteToken(ctx, cl, key)
	}
}

func (c *Channel) deleteToken(ctx context.Context, cl *client, key string) {
	if t, ok := c.loadToken(ctx, key); ok {
		if _, err := cl.svc.Enterprises.EnrollmentTokens.Delete(t.Name).Context(ctx).Do(); err != nil && !isNotFound(err) {
			c.a.Log.Warn("android: delete enrollment token at Google", "err", err)
			return // keep the record and try again at the next sync
		}
	}
	_ = c.a.Store.KVDelete(ctx, bucketTokens, key)
}

func (c *Channel) deleteAllTokens(ctx context.Context, cl *client) {
	keys, _ := c.a.Store.KVKeys(ctx, bucketTokens, "")
	for _, key := range keys {
		c.deleteToken(ctx, cl, key)
	}
}

// Enrollment returns the two ways an Android device joins with this link.
func (c *Channel) Enrollment(ctx context.Context, tok *core.EnrollmentToken) ([]app.EnrollmentMethod, error) {
	if !c.Ready(ctx) || !tok.Usable() {
		return nil, nil
	}
	cl, err := c.bound(ctx)
	if err != nil {
		return nil, err
	}
	managed, err := c.enrollmentToken(ctx, cl, tok, modeManaged)
	if err != nil {
		return nil, explain(err, cl.project)
	}
	profile, err := c.enrollmentToken(ctx, cl, tok, modeProfile)
	if err != nil {
		return nil, explain(err, cl.project)
	}
	link := "https://enterprise.google.com/android/enroll?et=" + url.QueryEscape(profile.Value)
	org := c.a.OrgName(ctx)
	return []app.EnrollmentMethod{
		{ID: "android-fully-managed", Channel: ID, Platforms: platforms, Title: "Company-owned device (fully managed)",
			Summary: "For a new or factory-reset phone or tablet that belongs to " + org + ". Scan a QR code on the first screen.",
			Blocks: []app.Block{
				app.Note("warning", "The device must be new or factory reset. Setting it up this way hands the whole device to "+org+": there is no personal space on it."),
				app.Text("1. Switch the device on. On the first screen (*Welcome* or *Hi there*), tap the same empty spot **six times**.\n2. A QR reader opens. If the device asks for Wi-Fi first, connect it: it downloads the reader.\n3. Scan this code and follow the prompts until setup is finished."),
				app.QR("Scan from the device's first screen", managed.QR),
				app.Text("The device needs Google Play services. It appears in Forest a minute or two after setup finishes."),
			}},
		{ID: "android-work-profile", Channel: ID, Platforms: platforms, Title: "Personal device (work profile)",
			Summary: "For your own phone. Adds a separate work profile that " + org + " manages; your personal apps and data stay private.",
			Blocks: []app.Block{
				app.Text("On the phone, open this link, or scan the code with the phone's camera, then follow the prompts. Android creates a work profile: work apps get a briefcase badge."),
				app.Link("Set up the work profile", link),
				app.QR("Or scan with the phone's camera", link),
				app.Text("If the link does not open, go to **Settings**, **Google**, **Set up & restore**, **Set up your work profile** and enter this code when asked:"),
				app.Copy("Enrollment code", profile.Value),
				app.Note("info", org+" can see and manage the work profile only. Removing it later deletes the work apps and their data and nothing else."),
			}},
	}, nil
}
