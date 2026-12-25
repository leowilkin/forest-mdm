package android_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/channel/android"
	"forestmdm/internal/core"
)

// These tests are about the rule the channel follows everywhere: Forest
// never deletes, erases or removes a device, a work profile or an enterprise
// unless an administrator asked for exactly that, or its stored records prove
// that the device enrolled with a link that was already invalid.

const (
	leaseBucket = "android.state"
	leaseKey    = "lease"
)

func (h *harness) byExternalID(ext string) deviceView {
	h.t.Helper()
	for _, d := range h.devices() {
		for _, c := range d.Channels {
			if c.Channel == android.ID && c.ExternalID == ext {
				return d
			}
		}
	}
	h.t.Fatalf("no Forest device for %s", ext)
	return deviceView{}
}

// expiredLink stores a Forest enrollment link that ran out half an hour ago.
func (h *harness) expiredLink() string {
	h.t.Helper()
	tok := &core.EnrollmentToken{ID: app.NewID(), Name: "expired", Secret: app.NewSecret(16), CreatedAt: core.Now(), ExpiresAt: core.Now().After(-30 * time.Minute)}
	if err := h.app.Store.InsertEnrollmentToken(context.Background(), tok); err != nil {
		h.t.Fatal(err)
	}
	return tok.ID
}

// Unenroll only removes a work profile when Google positively reports a
// personally owned device with one. Management mode alone does not say that.
func TestUnenrollNeedsEraseUnlessPersonalWorkProfile(t *testing.T) {
	h := newHarness(t)
	h.connect()
	h.phone("company-profile", obj{"managementMode": "PROFILE_OWNER", "ownership": "COMPANY_OWNED"})
	h.phone("unknown-owner", obj{"managementMode": "PROFILE_OWNER", "ownership": "OWNERSHIP_UNSPECIFIED"})
	h.phone("unknown-mode", obj{"managementMode": "MANAGEMENT_MODE_UNSPECIFIED", "ownership": "PERSONALLY_OWNED"})
	h.phone("personal", obj{"managementMode": "PROFILE_OWNER", "ownership": "PERSONALLY_OWNED"})
	h.sync()

	for ext, want := range map[string]string{
		"company-profile": "company-owned device with a work profile",
		"unknown-owner":   "ownership unknown",
		"unknown-mode":    "management mode unknown",
	} {
		d := h.byExternalID(ext)
		c := h.command(d.ID, "unenroll", nil)
		if c.Status != core.CmdFailed || !strings.Contains(c.Error, want) || !strings.Contains(c.Error, "Nothing was done") {
			t.Fatalf("unenroll of %s without erase: %+v", ext, c)
		}
		if len(h.g.deletes) != 0 || h.device(d.ID).Status != core.DeviceEnrolled {
			t.Fatalf("unenroll of %s without erase removed it: %v", ext, h.g.deletes)
		}
	}
	// The company-owned case names the command that hands the device over.
	if c := h.command(h.byExternalID("company-profile").ID, "unenroll", nil); !strings.Contains(c.Error, "RELINQUISH_OWNERSHIP") {
		t.Fatalf("company-owned work profile: %s", c.Error)
	}
	// Positively personal: the work profile goes, no flag needed.
	if c := h.command(h.byExternalID("personal").ID, "unenroll", nil); c.Status != core.CmdSucceeded || len(h.g.deletes) != 1 {
		t.Fatalf("personal work profile: %+v deletes=%v", c, h.g.deletes)
	}
	// With the flag, the administrator has asked for exactly this.
	if c := h.command(h.byExternalID("company-profile").ID, "unenroll", obj{"erase": true}); c.Status != core.CmdSucceeded || len(h.g.deletes) != 2 {
		t.Fatalf("company-owned work profile with erase: %+v deletes=%v", c, h.g.deletes)
	}
}

// Two replicas on one database read the device list at the same moment. The
// one device that used the link's only use is enrolled once and never removed.
func TestTwoReplicasSyncAtOnce(t *testing.T) {
	h := newHarness(t)
	h.connect()
	r := h.replica()
	tokenID, _ := h.enrollmentLink(map[string]any{"name": "one phone", "max_uses": 1})
	h.g.addDevice("only", obj{"enrollmentTokenData": tokenData(tokenID), "enrollmentTime": at(-time.Hour)})

	var wg sync.WaitGroup
	results := make([]*android.SyncResult, 8)
	for i := range results {
		ch := h.ch
		if i%2 == 1 {
			ch = r.ch
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := ch.SyncNow(context.Background())
			if err != nil {
				t.Errorf("sync: %v", err)
			}
			results[i] = res
		}()
	}
	wg.Wait()
	enrolled := 0
	for _, res := range results {
		if res != nil {
			enrolled += res.Enrolled
			if res.Rejected != 0 || res.Held != 0 {
				t.Fatalf("a sync turned the device away: %+v", res)
			}
		}
	}
	if enrolled != 1 || len(h.devices()) != 1 || len(h.g.deletes) != 0 {
		t.Fatalf("enrolled %d times, %d devices, deletes %v", enrolled, len(h.devices()), h.g.deletes)
	}
	tok, err := h.app.Store.EnrollmentToken(context.Background(), tokenID)
	if err != nil || tok.Uses != 1 {
		t.Fatalf("link uses: %+v %v", tok, err)
	}
}

// While one replica is in the middle of a sync, the other replica's work
// waits for it instead of deciding from its own, older view.
func TestOtherReplicaWaitsForTheLease(t *testing.T) {
	h := newHarness(t)
	h.connect()
	r := h.replica()
	h.phone("dev1", obj{})
	h.g.addDevice("stray", obj{"enrollmentTokenData": tokenData(h.expiredLink()), "enrollmentTime": at(-time.Hour), "state": "PROVISIONING"})
	h.sync()
	dev := h.byExternalID("dev1")

	gate := h.g.block("GET", "/devices")
	done := make(chan android.SyncResult, 1)
	go func() { done <- h.sync() }()
	<-gate.arrived // replica one holds the lease and waits for Google

	// Replica two is asked to wipe a device meanwhile.
	wiped := make(chan int, 1)
	go func() {
		wiped <- r.do("POST", "/api/v1/devices/"+dev.ID+"/commands", map[string]any{"type": "wipe"}, r.token, nil)
	}()
	time.Sleep(300 * time.Millisecond)
	h.g.with(func() {
		if len(h.g.deletes) != 0 {
			t.Errorf("a second replica acted while the first held the lease: %v", h.g.deletes)
		}
	})
	close(gate.release)
	<-done
	if code := <-wiped; code >= 300 {
		t.Fatalf("wipe through the second replica: %d", code)
	}
	// Whoever delivered it, the wipe happened exactly once.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		h.g.with(func() { n = len(h.g.deletes) })
		if n == 1 {
			break
		}
		if n > 1 || time.Now().After(deadline) {
			t.Fatalf("deletes after the lease was free: %v", h.g.deletes)
		}
		h.sync()
	}
}

// A replica that loses the lease in the middle of a sync (it stalled, its
// lease ran out, another replica took over) removes nothing afterwards, even
// though it had already decided to.
func TestLostLeaseRemovesNothing(t *testing.T) {
	h := newHarness(t)
	h.connect()
	ctx := context.Background()
	h.g.addDevice("late", obj{"enrollmentTokenData": tokenData(h.expiredLink()), "enrollmentTime": at(-10 * time.Minute)})

	gate := h.g.block("GET", "/devices")
	code := make(chan int, 1)
	go func() { code <- h.do("POST", "/api/v1/android/sync", nil, h.token, nil) }()
	<-gate.arrived
	// Another replica takes the lease over while this one waits for Google.
	if err := h.app.Store.KVDelete(ctx, leaseBucket, leaseKey); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.app.Store.KVAcquire(ctx, leaseBucket, leaseKey, "another-replica", time.Minute); err != nil || !ok {
		t.Fatalf("take the lease over: %v %v", ok, err)
	}
	close(gate.release)
	if c := <-code; c != 409 {
		t.Fatalf("sync that lost its lease: want 409, got %d", c)
	}
	if len(h.g.deletes) != 0 || len(h.g.devices) != 1 {
		t.Fatalf("a device was removed without the lease: %v", h.g.deletes)
	}
	// It did not touch the other replica's lease on the way out either.
	if ok, err := h.app.Store.KVRenew(ctx, leaseBucket, leaseKey, "another-replica", time.Minute); err != nil || !ok {
		t.Fatalf("the other replica's lease was disturbed: %v %v", ok, err)
	}
	// With the lease back, the same device is removed: the proof was there.
	if err := h.app.Store.KVRelease(ctx, leaseBucket, leaseKey, "another-replica"); err != nil {
		t.Fatal(err)
	}
	if res := h.sync(); res.Rejected != 1 || len(h.g.deletes) != 1 {
		t.Fatalf("sync with the lease: %+v deletes=%v", res, h.g.deletes)
	}
}

// An administrator on one replica accepts a held device while another one
// removes it. Exactly one of them wins; the device is never both in Forest
// and erased.
func TestAcceptAndRemoveRace(t *testing.T) {
	h := newHarness(t)
	h.connect()
	r := h.replica()
	tokenID, _ := h.enrollmentLink(map[string]any{"name": "one phone", "max_uses": 1})
	h.g.addDevice("first", obj{"enrollmentTokenData": tokenData(tokenID), "enrollmentTime": at(-time.Hour)})
	h.sync()
	const rounds = 6
	for i := 0; i < rounds; i++ {
		ext := "held-" + string(rune('a'+i))
		name := h.g.addDevice(ext, obj{"enrollmentTokenData": tokenData(tokenID), "enrollmentTime": at(-48 * time.Hour)})
		if res := h.sync(); res.Held != 1 {
			t.Fatalf("round %d: %+v", i, res)
		}
		var wg sync.WaitGroup
		var accepted, removed int
		wg.Add(2)
		go func() {
			defer wg.Done()
			accepted = h.do("POST", "/api/v1/android/held/"+ext+"/accept", nil, h.token, nil)
		}()
		go func() {
			defer wg.Done()
			removed = r.do("DELETE", "/api/v1/android/held/"+ext+"?erase=true", nil, r.token, nil)
		}()
		wg.Wait()
		inForest := false
		for _, d := range h.devices() {
			for _, c := range d.Channels {
				inForest = inForest || (c.ExternalID == ext && d.Status == core.DeviceEnrolled)
			}
		}
		erased := false
		h.g.with(func() {
			for _, d := range h.g.deletes {
				erased = erased || strings.HasPrefix(d, name+"?")
			}
		})
		if inForest == erased {
			t.Fatalf("round %d: accept=%d remove=%d, in Forest %v, erased %v", i, accepted, removed, inForest, erased)
		}
		if (accepted < 300) == (removed < 300) {
			t.Fatalf("round %d: accept=%d and remove=%d cannot both win or both lose", i, accepted, removed)
		}
		if erased {
			continue
		}
		// Accepted devices stay; the loser's request must not come back later.
		if res := h.sync(); res.Rejected != 0 || res.Removed != 0 {
			t.Fatalf("round %d: sync after accepting: %+v", i, res)
		}
	}
}

// Google redirects the browser back once, but browsers retry and there may be
// several replicas. However many completions arrive, one enterprise is made.
func TestSignupCompletesOnce(t *testing.T) {
	h := newHarness(t)
	r := h.replica()
	h.must("POST", "/api/v1/android/service-account", map[string]string{"key": serviceAccountKey(t)}, nil)
	h.must("POST", "/api/v1/android/enterprise/signup", map[string]string{}, nil)
	var cb string
	h.g.with(func() { cb = h.g.signups[len(h.g.signups)-1]["callbackUrl"] })
	cb += "&enterpriseToken=good-enterprise-token"

	gate := h.g.block("POST", "/v1/enterprises")
	get := func(u string, out chan<- int) {
		resp, err := http.Get(u)
		if err != nil {
			t.Error(err)
			out <- 0
			return
		}
		resp.Body.Close()
		out <- resp.StatusCode
	}
	codes := make(chan int, 4)
	go get(cb, codes)
	<-gate.arrived // the first completion is at Google
	// The same link again on this replica and on the other one, and the manual
	// operation on top.
	go get(cb, codes)
	go get(strings.Replace(cb, h.srv.URL, r.srv.URL, 1), codes)
	manual := make(chan int, 1)
	go func() {
		manual <- r.do("POST", "/api/v1/android/enterprise/complete", map[string]string{"enterprise_token": "good-enterprise-token"}, r.token, nil)
	}()
	time.Sleep(300 * time.Millisecond)
	// The first is still held at the fake's door, before it is counted. None
	// of the others may have gone to Google beside it.
	h.g.with(func() {
		if len(h.g.created) != 0 {
			t.Errorf("enterprises.create calls that did not wait for the first: %d", len(h.g.created))
		}
	})
	close(gate.release)
	for i := 0; i < 3; i++ {
		if c := <-codes; c != 200 {
			t.Fatalf("callback %d: %d", i, c)
		}
	}
	// The manual call finds the enterprise connected: done already, or a plain conflict.
	if c := <-manual; c != 200 && c != 409 {
		t.Fatalf("manual completion: %d", c)
	}
	if len(h.g.created) != 1 {
		t.Fatalf("enterprises.create was called %d times", len(h.g.created))
	}
	var st android.Status
	r.must("GET", "/api/v1/android/status", nil, &st)
	if !st.Ready || st.Enterprise != fakeEnterprise {
		t.Fatalf("status on the other replica: %+v", st)
	}
}

// The passcode an administrator sets is gone from the database once it has
// been handed to Google, not merely hidden by the API.
func TestPasscodeIsNotKept(t *testing.T) {
	h := newHarness(t)
	h.connect()
	h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	ctx := context.Background()
	for _, c := range []struct {
		typ     string
		payload obj
	}{
		{"clear_passcode", obj{"new_passcode": "482913"}},
		{"raw", obj{"type": "RESET_PASSWORD", "newPassword": "482913"}},
	} {
		cmd := h.command(dev.ID, c.typ, c.payload)
		if got := h.g.lastCommand()["command"].(obj)["newPassword"]; got != "482913" {
			t.Fatalf("%s: Google received %v", c.typ, got)
		}
		stored, err := h.app.Store.Command(ctx, cmd.ID)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(stored.Payload), "482913") || !strings.Contains(string(stored.Payload), "removed after sending") {
			t.Fatalf("%s: stored payload: %s", c.typ, stored.Payload)
		}
		// Nor does it come back with Google's result.
		h.g.finish(h.g.lastCommand()["operation"].(string), nil, "")
		h.sync()
		stored, err = h.app.Store.Command(ctx, cmd.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Status != core.CmdSucceeded || strings.Contains(string(stored.Result)+string(stored.Payload), "482913") {
			t.Fatalf("%s: after the result: %s %s %s", c.typ, stored.Status, stored.Payload, stored.Result)
		}
	}
}

func TestCommandDeliveryAndResults(t *testing.T) {
	h := newHarness(t)
	h.connect()
	name := h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	ctx := context.Background()
	status := func(id string) core.Command {
		t.Helper()
		var c core.Command
		h.must("GET", "/api/v1/commands/"+id, nil, &c)
		return c
	}

	// A command nobody could deliver when it was queued goes out with the next sync.
	queued := &core.Command{ID: app.NewID(), DeviceID: dev.ID, Channel: android.ID, Type: core.CmdLock, Status: core.CmdQueued,
		CreatedAt: core.Now(), UpdatedAt: core.Now(), ExpiresAt: core.Now().After(time.Hour)}
	if err := h.app.Store.InsertCommand(ctx, queued); err != nil {
		t.Fatal(err)
	}
	h.sync()
	last := h.g.lastCommand()
	if c := status(queued.ID); c.Status != core.CmdSent || last == nil || last["device"] != name || last["command"].(obj)["type"] != "LOCK" {
		t.Fatalf("queued command after a sync: %+v, Google received %v", c, last)
	}

	// A command that was canceled after Forest handed it to the channel, and
	// before the channel got to it, is not sent to Google. Here the channel is
	// busy issuing one command while the next one is canceled.
	mk := func(typ string) *core.Command {
		c := &core.Command{ID: app.NewID(), DeviceID: dev.ID, Channel: android.ID, Type: typ, Status: core.CmdQueued,
			CreatedAt: core.Now(), UpdatedAt: core.Now(), ExpiresAt: core.Now().After(time.Hour)}
		if err := h.app.Store.InsertCommand(ctx, c); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond) // keep the two in the order they were made
		return c
	}
	wanted, unwanted := mk(core.CmdRestart), mk(core.CmdWipe)
	gate := h.g.block("POST", ":issueCommand")
	synced := make(chan android.SyncResult, 1)
	go func() { synced <- h.sync() }()
	<-gate.arrived
	if ok, err := h.app.Store.FinishCommand(ctx, unwanted.ID, core.CmdCanceled, nil, ""); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	close(gate.release)
	<-synced
	if c := status(wanted.ID); c.Status != core.CmdSent {
		t.Fatalf("the command that was still wanted: %+v", c)
	}
	if c := status(unwanted.ID); c.Status != core.CmdCanceled || len(h.g.deletes) != 0 || h.device(dev.ID).Status != core.DeviceEnrolled {
		t.Fatalf("a canceled wipe was carried out: %+v deletes=%v", c, h.g.deletes)
	}

	// Google cannot be asked for the result right now: the command is not
	// forgotten, and its result arrives once Google answers again.
	h.g.with(func() { h.g.apiDisabled = true })
	if code := h.do("POST", "/api/v1/android/sync", nil, h.token, nil); code < 400 {
		t.Fatalf("sync while Google refuses: %d", code)
	}
	h.g.with(func() { h.g.apiDisabled = false })
	h.g.finish(last["operation"].(string), nil, "")
	h.sync()
	if c := status(queued.ID); c.Status != core.CmdSucceeded {
		t.Fatalf("result after Google came back: %+v", c)
	}

	// Results that only some commands have are read before anything else: the
	// operation is done and carries no error, and still nothing happened.
	finish := func(typ string, payload any, fields obj) core.Command {
		t.Helper()
		cmd := h.command(dev.ID, typ, payload)
		h.g.finishWith(h.g.lastCommand()["operation"].(string), nil, "", fields)
		h.sync()
		return status(cmd.ID)
	}
	if c := finish("lost_mode_on", nil, obj{"startLostModeStatus": obj{"status": "ALREADY_IN_LOST_MODE"}}); c.Status != core.CmdFailed || !strings.Contains(c.Error, "already in lost mode") {
		t.Fatalf("lost mode that was already on: %+v", c)
	}
	if c := finish("lost_mode_on", nil, obj{"startLostModeStatus": obj{"status": "SUCCESS"}}); c.Status != core.CmdSucceeded {
		t.Fatalf("lost mode: %+v", c)
	}
	if c := finish("lost_mode_off", nil, obj{"stopLostModeStatus": obj{"status": "NOT_IN_LOST_MODE"}}); c.Status != core.CmdFailed || !strings.Contains(c.Error, "not in lost mode") {
		t.Fatalf("leaving lost mode when not in it: %+v", c)
	}
	clear := obj{"type": "CLEAR_APP_DATA", "clearAppsDataParams": obj{"packageNames": []string{"com.example.mail", "com.example.notes"}}}
	c := finish("raw", clear, obj{"clearAppsDataStatus": obj{"results": obj{
		"com.example.mail": obj{"clearingResult": "SUCCESS"}, "com.example.notes": obj{"clearingResult": "APP_NOT_FOUND"}}}})
	if c.Status != core.CmdFailed || !strings.Contains(c.Error, "com.example.notes: the app is not on the device") || strings.Contains(c.Error, "com.example.mail") {
		t.Fatalf("clearing app data: %+v", c)
	}
	// The specific result wins over the general error code beside it.
	both := h.command(dev.ID, "lost_mode_on", nil)
	h.g.finishWith(h.g.lastCommand()["operation"].(string), nil, "UNKNOWN", obj{"startLostModeStatus": obj{"status": "RESET_PASSWORD_RECENTLY"}})
	h.sync()
	if c := status(both.ID); c.Status != core.CmdFailed || !strings.Contains(c.Error, "passcode was reset recently") {
		t.Fatalf("specific failure beside a general one: %+v", c)
	}
}

// The request for an access token has a time limit of its own: an endpoint
// that stops answering cannot hold a request, and the lease, for ever.
func TestTokenEndpointThatStopsAnswering(t *testing.T) {
	h := newHarness(t, func(o *android.Options) { o.TokenTimeout = 300 * time.Millisecond })
	gate := h.g.block("POST", "/token")
	defer close(gate.release)
	finished := make(chan int, 1)
	go func() {
		var st android.Status
		finished <- h.do("POST", "/api/v1/android/service-account", map[string]string{"key": serviceAccountKey(t)}, h.token, &st)
	}()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the request is still waiting for an access token after 10 seconds")
	}
}

func TestEnrollmentCodesAreTracked(t *testing.T) {
	h := newHarness(t)
	h.connect()
	r := h.replica()
	ctx := context.Background()
	id, secret := h.enrollmentLink(map[string]any{"name": "phones"})

	// Many people open the enrollment page at once, on both replicas: one
	// code per mode is made, and everyone sees the same one.
	var wg sync.WaitGroup
	values := make([]string, 8)
	for i := range values {
		who := h
		if i%2 == 1 {
			who = r
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ms := who.methods(secret)
			for _, b := range ms["android-work-profile"].Blocks {
				raw, _ := json.Marshal(b)
				if strings.Contains(string(raw), "ENROLLVALUE") {
					values[i] = string(raw)
					break
				}
			}
		}()
	}
	wg.Wait()
	for _, v := range values {
		if v == "" || v != values[0] {
			t.Fatalf("enrollment pages disagree: %q", values)
		}
	}
	if len(h.g.tokens) != 2 {
		t.Fatalf("Google enrollment tokens for one link: %d", len(h.g.tokens))
	}

	// The code nears its expiry and is replaced. The old one still works at
	// Google until it runs out, so Forest keeps track of it ...
	key := id + "/managed"
	sealed, err := h.app.Store.KVGet(ctx, "android.tokens", key)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := h.app.Decrypt(sealed)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(plain, &rec); err != nil {
		t.Fatal(err)
	}
	first := rec["name"].(string)
	rec["expires"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	plain, _ = json.Marshal(rec)
	if err := h.app.Store.KVSet(ctx, "android.tokens", key, h.app.Encrypt(plain)); err != nil {
		t.Fatal(err)
	}
	h.methods(secret)
	if len(h.g.tokens) != 3 || h.g.tokens[first] == nil {
		t.Fatalf("after renewing: %d tokens at Google", len(h.g.tokens))
	}
	// ... and when the link is revoked, every code ever made for it goes.
	h.must("POST", "/api/v1/enrollment-tokens/"+id+"/revoke", nil, nil)
	h.sync()
	if len(h.g.tokens) != 0 || len(h.g.deletedTokens) != 3 {
		t.Fatalf("after revoking the link: %d tokens left at Google, deleted %v", len(h.g.tokens), h.g.deletedTokens)
	}
}

func TestPolicyPrecedencePerField(t *testing.T) {
	h := newHarness(t)
	h.connect()
	h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	pn := policyOf(dev.ID)
	no := false

	var high, low, self core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "High", "priority": 10, "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Apps:         &core.AppPolicy{Blocked: []core.AppRef{{Platform: core.Android, ID: "com.example.game"}}},
		Restrictions: &core.Restrictions{Camera: &no, Bluetooth: &no, DeveloperOptions: &no},
	}}, &high)
	// A lower-priority policy that wants the blocked app as its kiosk, and
	// whose custom JSON tries to undo what the higher one set.
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Low", "priority": 1, "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Kiosk: &core.KioskPolicy{Enabled: true, Apps: []core.AppRef{{Platform: core.Android, ID: "com.example.game"}}},
		Custom: &core.CustomPolicy{AndroidPolicy: json.RawMessage(`{"cameraAccess": "CAMERA_ACCESS_USER_CHOICE", "bluetoothDisabled": false, "funDisabled": true,
			"advancedSecurityOverrides": {"developerSettings": "DEVELOPER_SETTINGS_ALLOWED", "googlePlayProtectVerifyApps": "VERIFY_APPS_ENFORCED"},
			"applications": [{"packageName": "com.example.game", "installType": "FORCE_INSTALLED", "disabled": true}]}`)},
	}}, &low)

	got := h.g.policy(pn)
	apps := map[string]obj{}
	for _, a := range got["applications"].([]any) {
		apps[a.(obj)["packageName"].(string)] = a.(obj)
	}
	aso, _ := got["advancedSecurityOverrides"].(obj)
	// Every field the higher policy set is as it set it; fields nobody else
	// set come from the lower one.
	if apps["com.example.game"]["installType"] != "BLOCKED" || got["cameraAccess"] != "CAMERA_ACCESS_DISABLED" || got["bluetoothDisabled"] != true ||
		aso["developerSettings"] != "DEVELOPER_SETTINGS_DISABLED" || aso["googlePlayProtectVerifyApps"] != "VERIFY_APPS_ENFORCED" ||
		got["funDisabled"] != true || apps["com.example.game"]["disabled"] != true || got["kioskCustomLauncherEnabled"] != nil {
		t.Fatalf("generated policy: %v", got)
	}
	// The contradiction is reported on the policy that lost, at once, without
	// waiting for the device, and names the other policy.
	sl := h.policyStatus(low.ID)[dev.ID]
	if sl.Status != core.PolicyFailed || !strings.Contains(sl.Detail, "kiosk mode was not applied") || !strings.Contains(sl.Detail, `higher-priority policy "High"`) {
		t.Fatalf("low-priority kiosk: %+v", sl)
	}
	if sh := h.policyStatus(high.ID)[dev.ID]; sh.Status == core.PolicyFailed {
		t.Fatalf("the higher policy must not fail for it: %+v", sh)
	}
	h.must("DELETE", "/api/v1/policies/"+low.ID, nil, nil)

	// A policy that contradicts itself is refused the same way.
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Self", "priority": 5, "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Kiosk: &core.KioskPolicy{Enabled: true, Apps: []core.AppRef{{Platform: core.Android, ID: "com.example.kiosk"}}},
		Apps:  &core.AppPolicy{Blocked: []core.AppRef{{Platform: core.Android, ID: "com.example.kiosk"}}},
	}}, &self)
	if s := h.policyStatus(self.ID)[dev.ID]; s.Status != core.PolicyFailed || !strings.Contains(s.Detail, "blocked by this same policy") {
		t.Fatalf("self-contradicting kiosk: %+v", s)
	}
	for _, a := range h.g.policy(pn)["applications"].([]any) {
		if a.(obj)["installType"] == "KIOSK" {
			t.Fatalf("a refused kiosk reached Google: %v", a)
		}
	}
}

func TestPolicyResultsFollowTheDevice(t *testing.T) {
	h := newHarness(t)
	h.connect()
	name := h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	pn := policyOf(dev.ID)
	no := false
	var p core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Camera", "group_ids": []string{"all"}, "spec": core.PolicySpec{
		Restrictions: &core.Restrictions{Camera: &no},
		Apps:         &core.AppPolicy{Required: []core.AppRef{{Platform: core.Android, ID: "com.example.mail"}}},
	}}, &p)
	status := func() core.PolicyStatus { t.Helper(); return h.policyStatus(p.ID)[dev.ID] }

	// Written, not applied: pending, and it says what it is waiting for.
	h.sync()
	if s := status(); s.Status != core.PolicyPending || !strings.Contains(s.Detail, "has not applied this version") {
		t.Fatalf("before the device has the policy: %+v", s)
	}
	// Applied, with an app still installing: still pending, not failed.
	h.g.applies(name, obj{"settingName": "applications", "packageName": "com.example.mail", "nonComplianceReason": "PENDING"})
	h.sync()
	if s := status(); s.Status != core.PolicyPending || !strings.Contains(s.Detail, "com.example.mail") {
		t.Fatalf("while an app installs: %+v", s)
	}
	h.g.applies(name)
	h.sync()
	if s := status(); s.Status != core.PolicyApplied {
		t.Fatalf("applied: %+v", s)
	}
	// The device reports a problem with a setting no Forest policy names. It
	// is not dropped: the policy is not reported as applied.
	h.g.applies(name, obj{"settingName": "somethingUnexpected", "nonComplianceReason": "API_LEVEL"})
	h.sync()
	if s := status(); s.Status != core.PolicyFailed || !strings.Contains(s.Detail, "somethingUnexpected") {
		t.Fatalf("a problem outside any Forest setting: %+v", s)
	}
	h.g.applies(name)
	h.sync()

	// Someone changes the device's policy at Google behind Forest's back. The
	// next sync writes Forest's policy again and waits for the device.
	before := 0
	h.g.with(func() {
		before = h.g.patches[pn]
		h.g.versions[pn]++
		h.g.policies[pn] = obj{"cameraAccess": "CAMERA_ACCESS_USER_CHOICE"}
	})
	h.g.applies(name)
	h.sync()
	if h.g.patches[pn] != before+1 || h.g.policy(pn)["cameraAccess"] != "CAMERA_ACCESS_DISABLED" {
		t.Fatalf("after a change made at Google: patches %d -> %d, %v", before, h.g.patches[pn], h.g.policy(pn))
	}
	if s := status(); s.Status != core.PolicyPending {
		t.Fatalf("after writing the policy again: %+v", s)
	}
	h.g.applies(name)
	h.sync()
	if s := status(); s.Status != core.PolicyApplied || h.g.patches[pn] != before+1 {
		t.Fatalf("once the device has it again: %+v patches=%d", s, h.g.patches[pn])
	}
}

// Policy changes arriving on two replicas at once end with Google holding
// what Forest's database says, not whichever write happened to land last.
func TestPolicyWritesFromTwoReplicas(t *testing.T) {
	h := newHarness(t)
	h.connect()
	r := h.replica()
	name := h.phone("dev1", obj{})
	h.sync()
	dev := h.devices()[0]
	pn := policyOf(dev.ID)
	var p core.Policy
	h.must("POST", "/api/v1/policies", map[string]any{"name": "Lock", "group_ids": []string{"all"}, "spec": core.PolicySpec{
		ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: 1}}}, &p)

	var wg sync.WaitGroup
	for i := 2; i <= 9; i++ {
		who := h
		if i%2 == 1 {
			who = r
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			who.must("PATCH", "/api/v1/policies/"+p.ID, map[string]any{"spec": core.PolicySpec{ScreenLock: &core.ScreenLockPolicy{MaxIdleMinutes: i}}}, nil)
		}()
	}
	wg.Wait()
	h.must("GET", "/api/v1/policies/"+p.ID, nil, &p)
	want := time.Duration(p.Spec.ScreenLock.MaxIdleMinutes) * time.Minute
	h.g.set(name, obj{})
	h.sync() // delivers anything a busy replica left for the sync
	before := h.g.patches[pn]
	if got := h.g.policy(pn)["maximumTimeToLock"]; got != formatMillis(want) {
		t.Fatalf("Google has maximumTimeToLock %v, Forest wants %d minutes", got, p.Spec.ScreenLock.MaxIdleMinutes)
	}
	// And Forest's record of what it wrote agrees: nothing is written again.
	h.g.set(name, obj{})
	if h.sync(); h.g.patches[pn] != before {
		t.Fatalf("an idle sync wrote the policy again: %d -> %d", before, h.g.patches[pn])
	}
}

func formatMillis(d time.Duration) string {
	b, _ := json.Marshal(d.Milliseconds())
	return string(b)
}
