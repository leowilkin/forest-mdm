package api_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
)

// An Android device is managed one way at a time: Android Enterprise and the
// Forest agent each take the device during its first setup. So Forest makes
// no link that would add the other channel to a connected Android device,
// attaches no second channel with a link made earlier, and does not merge two
// connected Android records into one.
func TestAndroidDeviceHasOneChannel(t *testing.T) {
	h := newHarness(t)
	h.setup()
	ctx := context.Background()
	status := func(err error) int {
		var oe *op.Error
		if errors.As(err, &oe) {
			return oe.Status
		}
		return 0
	}
	link := func(deviceID string) (string, int, string) {
		var out struct {
			Secret string
			Error  struct{ Message string }
		}
		code := h.do("POST", "/api/v1/enrollment-tokens", map[string]any{"device_id": deviceID}, h.token, &out)
		return out.Secret, code, out.Error.Message
	}

	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "tablets"}, &tok)
	tablet := &agentClient{h: h, installID: "install-tablet"}
	if code := tablet.enroll(tok.Secret, core.Android, "tablet"); code != 200 {
		t.Fatalf("enroll the Android agent: %d", code)
	}

	// The device has the Forest agent as its owner: no link for Android Enterprise.
	_, code, msg := link(tablet.deviceID)
	if code != 409 {
		t.Fatalf("link for a connected Android device: want 409, got %d", code)
	}
	for _, want := range []string{"agent", "only one way", "unenroll or wipe"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the refusal should say %q: %q", want, msg)
		}
	}

	// The same holds the other way round, for a device in Android Enterprise.
	phone, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "android", ExternalID: "ext-phone", Platform: core.Android, Name: "phone", Serial: "SER-0002"})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, msg := link(phone.ID); code != 409 || !strings.Contains(msg, "android") {
		t.Fatalf("link for a device in Android Enterprise: want 409 naming its channel, got %d %q", code, msg)
	}

	// Two connected Android records are two enrollments, not two channels of one device.
	if code := h.do("POST", "/api/v1/devices/"+tablet.deviceID+"/merge", map[string]string{"source_id": phone.ID}, h.token, nil); code != 409 {
		t.Fatalf("merge two connected Android records: want 409, got %d", code)
	}

	// A record whose device has left can be enrolled again through a link of
	// its own, either way; the link is refused once the record is connected.
	if err := h.app.Unenrolled(ctx, "android", "ext-phone"); err != nil {
		t.Fatal(err)
	}
	first, code, _ := link(phone.ID)
	if code != 200 {
		t.Fatalf("link for an unenrolled Android record: want 200, got %d", code)
	}
	second, code, _ := link(phone.ID)
	if code != 200 {
		t.Fatalf("second link for an unenrolled Android record: want 200, got %d", code)
	}
	token := func(secret string) *core.EnrollmentToken {
		tk, err := h.app.Store.EnrollmentTokenBySecret(ctx, secret)
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	d, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "agent", ExternalID: "install-phone", Platform: core.Android, Token: token(first)})
	if err != nil || d.ID != phone.ID {
		t.Fatalf("a link for an unenrolled record should enroll into it: %v %+v", err, d)
	}
	if _, err := h.app.Enroll(ctx, app.EnrollRequest{Channel: "android", ExternalID: "ext-phone-again", Platform: core.Android, Token: token(second)}); status(err) != 409 {
		t.Fatalf("second channel through an earlier link: want 409, got %v", err)
	}
	links, _ := h.app.Store.DeviceChannels(ctx, phone.ID)
	if len(links) != 1 || links[0].Channel != "agent" {
		t.Fatalf("want the agent channel only, got %+v", links)
	}
	if tk := token(second); tk.Uses != 0 {
		t.Fatalf("a refused enrollment must not use the link up: %d uses", tk.Uses)
	}

	// An unenrolled record still merges into the one the device uses now.
	if err := h.app.Unenrolled(ctx, "agent", "install-phone"); err != nil {
		t.Fatal(err)
	}
	if code := h.do("POST", "/api/v1/devices/"+tablet.deviceID+"/merge", map[string]string{"source_id": phone.ID}, h.token, nil); code != 200 {
		t.Fatalf("merge an unenrolled Android record: want 200, got %d", code)
	}

	// Other platforms keep their second channel.
	mac := &agentClient{h: h, installID: "install-mac"}
	if code := mac.enroll(tok.Secret, core.MacOS, "mac"); code != 200 {
		t.Fatalf("enroll a Mac: %d", code)
	}
	if _, code, _ := link(mac.deviceID); code != 200 {
		t.Fatalf("link for a Mac with the agent: want 200, got %d", code)
	}
}
