package apple

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/micromdm/plist"
	"github.com/smallstep/scep"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

func TestPendingLimit(t *testing.T) {
	h := boot(t)
	d := h.device("TEST-PENDING")
	// Concurrent downloads share a quota, including the profile which
	// has already used SCEP but has not yet sent TokenUpdate.
	const attempts = 12
	codes := make(chan int, attempts)
	for range attempts {
		go func() {
			r := httptest.NewRequest("GET", d.url, nil)
			w := httptest.NewRecorder()
			h.server.ServeHTTP(w, r)
			codes <- w.Code
		}()
	}
	var accepted int
	for range attempts {
		switch code := <-codes; code {
		case 200:
			accepted++
		case 429:
		default:
			t.Fatalf("unexpected profile response %d", code)
		}
	}
	if accepted != 3 {
		t.Fatalf("accepted %d extra downloads, want 3", accepted)
	}
	d.uses(0)
	h.request("GET", d.url, nil, "", 429)
	// A separate link remains usable. Enrollment releases a slot even
	// when all the other profiles are still pending.
	var tok core.EnrollmentToken
	h.api("POST", "/enrollment-tokens", dict{"name": "shared", "max_uses": 2}, &tok)
	path := "/mdm/apple/enroll/forest.mobileconfig?token=" + tok.Secret
	raw := h.request("GET", path, nil, "", 200)
	var profile struct{ PayloadContent []dict }
	check(t, plist.Unmarshal(raw, &profile))
	fields := profile.PayloadContent[0]["PayloadContent"].(dict)
	for range 4 {
		h.request("GET", path, nil, "", 200)
	}
	h.request("GET", path, nil, "", 429)
	b := &simulator{harness: h, udid: "TEST-SECOND", token: tok}
	b.requestIdentity(fields["URL"].(string), fields["Challenge"].(string), scep.SUCCESS)
	b.auth(200)
	b.update(200)
	b.uses(1)
	h.request("GET", path, nil, "", 200)
	h.request("GET", path, nil, "", 429)
	check(t, h.c.sweep(t.Context(), time.Now().Add(31*time.Minute)))
	h.request("GET", d.url, nil, "", 200)
	d.auth(403)
	d.uses(0)
}

func TestEnrollmentDeadline(t *testing.T) {
	h := boot(t)
	var guide app.Guide
	h.api("GET", "/setup/guides/apple", nil, &guide)
	var tok core.EnrollmentToken
	h.api("POST", "/enrollment-tokens", dict{"name": "test", "max_uses": 1}, &tok)
	var enrollment struct{ Methods []app.EnrollmentMethod }
	h.api("GET", "/enroll/"+tok.Secret, nil, &enrollment)
	checkDeadline := func(blocks []app.Block) {
		t.Helper()
		for _, block := range blocks {
			if strings.Contains(block.Text, "30 minutes") && strings.Contains(block.Text, "SCEP") && strings.Contains(block.Text, "fresh") {
				return
			}
		}
		t.Fatal("missing installation deadline or recovery steps")
	}
	checkDeadline(guide.Steps[3].Blocks)
	for _, m := range enrollment.Methods {
		checkDeadline(m.Blocks)
	}
}

func TestPendingDeviceLimit(t *testing.T) {
	h := boot(t)
	// A UDID first appears at Authenticate. Use distinct links so their
	// individual download quotas cannot explain a refusal here.
	first := h.device("TEST-SAME")
	first.auth(200)
	for range 7 {
		h.device(first.udid).auth(200)
	}
	extra := h.device(first.udid)
	extra.auth(429)
	extra.uses(0)
	first.auth(200)
	first.update(200)
	first.uses(1)
	first.send(dict{"MessageType": "CheckOut"}, 200)
	extra.auth(200)
	extra.update(200)
	extra.uses(1)
}
