package windows_test

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"forestmdm/internal/core"
)

const wipePath = "./Device/Vendor/MSFT/RemoteWipe/doWipe"

func TestManagementBodyLimit(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-LIMIT")
	offer := h.sync(syncML(p.source, 1, 1, "", ""))
	body := syncML(p.source, 1, 2, p.cred(offer), strings.Repeat(" ", 1<<20))
	for _, length := range []int64{int64(len(body)), -1} {
		input := strings.NewReader(body)
		r := httptest.NewRequest("POST", management, input)
		r.ContentLength = length
		w := httptest.NewRecorder()
		h.servers[0].ServeHTTP(w, r)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("length %d: status %d", length, w.Code)
		}
		if length >= 0 && input.Len() != len(body) {
			t.Fatal("read an oversized request with known length")
		}
	}
}

func TestRejectBeforeReadingSyncBody(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-HEADER")
	offer := h.sync(syncML(p.source, 1, 1, "", ""))
	for _, cred := range []string{"", (pc{password: "wrong"}).cred(offer)} {
		// Send just the header. Any attempt to read the next chunk
		// would stall on a slow client.
		header, _, _ := strings.Cut(syncML(p.source, 1, 2, cred, ""), "<SyncBody>")
		r := httptest.NewRequest("POST", management, &headerOnly{strings.NewReader(header), t})
		w := httptest.NewRecorder()
		h.servers[0].ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "<Chal>") {
			t.Fatalf("did not challenge the unauthenticated header: %d", w.Code)
		}
	}
	h.request("POST", management, "<SyncML><SyncHdr>"+strings.Repeat(" ", 64<<10), 413)
}

type headerOnly struct {
	header *strings.Reader
	t      *testing.T
}

func (r *headerOnly) Read(buf []byte) (int, error) {
	if r.header.Len() == 0 {
		r.t.Fatal("read the body before authentication")
	}
	return r.header.Read(buf)
}

func TestStatelessChallenge(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-PC")
	wipe := h.queue(p, "wipe", "")
	state := func() []byte {
		link, err := h.a.Store.ChannelLink(t.Context(), "windows", p.source)
		if err != nil {
			t.Fatal(err)
		}
		return link.State
	}
	before := state()
	offer := h.sync(syncML(p.source, 1, 1, "", ""))
	stranger := pc{user: "unrelated", password: "unrelated"}
	for range 20 {
		var random [2]byte
		rand.Read(random[:])
		sid := int(binary.BigEndian.Uint16(random[:])) + 2
		for _, source := range []string{p.source, "TEST-UNKNOWN"} {
			for _, attempt := range []struct {
				msg        int
				cred, code string
			}{
				{1, "", "407"},
				{1, stranger.cred(offer), "407"},
				{2, stranger.cred(offer), "401"},
			} {
				result := h.sync(syncML(source, sid, attempt.msg, attempt.cred, ""))
				status := result.Body.Ops[0]
				if len(result.Body.Ops) != 2 || status.Data != attempt.code || status.Nonce == "" {
					t.Fatal("challenge disclosed enrollment or work")
				}
			}
		}
	}
	if !bytes.Equal(state(), before) {
		t.Fatal("untrusted requests rewrote link state")
	}
	h.checkCommand(wipe, core.CmdQueued, "")
	work := h.sync(syncML(p.source, 1, 2, p.cred(offer), ""))
	if work.find(wipePath).ID == "" {
		t.Fatal("another source's challenges prevented command delivery")
	}
	h.checkCommand(wipe, core.CmdSent, "")
	// Once a distinct session replaces this one the old answer cannot
	// authenticate again, even within the challenge acceptance window.
	_, next := h.start(p, 2)
	if next.find(wipePath).ID != "" {
		t.Fatal("repeated an ambiguous wipe in another session")
	}
	if replay := h.sync(syncML(p.source, 1, 2, p.cred(offer), "")); replay.Body.Ops[0].Data != "401" {
		t.Fatal("accepted an old challenge answer")
	}
}

func TestFailedSessionSaveRollsBackClaim(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-ROLLBACK")
	cmd := h.queue(p, "restart", "")
	challenge := h.sync(syncML(p.source, 1, 1, "", ""))
	request := syncML(p.source, 1, 2, p.cred(challenge), "")
	// Pin the current state with a foreign key in this private test database.
	// Only the session save fails. Touching last_seen_at and claiming still work.
	exec := func(q string) {
		if _, err := h.a.Store.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE UNIQUE INDEX pinned_windows_state ON device_channels(state)")
	exec("CREATE TABLE pinned_windows_link (state TEXT REFERENCES device_channels(state))")
	exec("INSERT INTO pinned_windows_link (state) SELECT state FROM device_channels")
	h.request("POST", management, request, 503)
	h.checkCommand(cmd, core.CmdQueued, "")
	exec("DROP TABLE pinned_windows_link")
	exec("DROP INDEX pinned_windows_state")
	retry := h.sync(request)
	if retry.find("./Device/Vendor/MSFT/Reboot/RebootNow").ID == "" {
		t.Fatal("retry lost claimed command")
	}
	h.checkCommand(cmd, core.CmdSent, "")
}

func TestWithdrawnCommandsOnRetry(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-RETRY")
	canceled := h.queue(p, "wipe", "")
	expired := h.queue(p, "unenroll", "")
	restart := h.queue(p, "restart", "")
	cred, r := h.start(p, 1)
	const leave = "./Device/Vendor/MSFT/DMClient/Provider/Forest/Unenroll"
	const reboot = "./Device/Vendor/MSFT/Reboot/RebootNow"
	if r.find(wipePath).ID == "" || r.find(leave).ID == "" || r.find(reboot).ID == "" {
		t.Fatal("expected all three commands")
	}
	ctx := t.Context()
	// The core at 7a0f08b only allows canceling a queued command via REST.
	if ok, err := h.a.Store.FinishCommand(ctx, canceled.ID, core.CmdCanceled, nil, ""); err != nil || !ok {
		t.Fatal("could not simulate cancellation", err)
	}
	if _, err := h.a.Store.Exec(ctx, "UPDATE commands SET expires_at = ? WHERE id = ?", 1, expired.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := h.a.Store.ExpireCommands(ctx); err != nil || n != 1 {
		t.Fatal("could not expire command", err)
	}
	retry := h.sync(syncML(p.source, 1, 2, cred, "<Alert><CmdID>1</CmdID><Data>1201</Data></Alert>"))
	if retry.find(wipePath).ID != "" || retry.find(leave).ID != "" {
		t.Fatal("cached response repeated a withdrawn command")
	}
	if retry.find(reboot).ID != r.find(reboot).ID {
		t.Fatal("retry lost or renumbered a pending command")
	}
	h.sync(syncML(p.source, 1, 3, cred, answer(retry, nil, "")))
	h.start(p, 2)
	h.checkCommand(canceled, core.CmdCanceled, "")
	h.checkCommand(expired, core.CmdExpired, "")
	h.checkCommand(restart, core.CmdSucceeded, "")
}

func TestLateAnswerAfterFilteredRetry(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-LATE")
	cmd := h.queue(p, "wipe", "")
	refresh := h.queue(p, "refresh", "")
	raw := h.queue(p, "raw", "<Get><Item><Target><LocURI>./DevDetail/HwV</LocURI></Target></Item></Get>")
	cred, original := h.start(p, 1)
	ctx := t.Context()
	if _, err := h.a.Store.Exec(ctx, "UPDATE commands SET expires_at = ? WHERE device_id = ?", 1, p.device); err != nil {
		t.Fatal(err)
	}
	if n, err := h.a.Store.ExpireCommands(ctx); err != nil || n != 3 {
		t.Fatal("could not expire command", err)
	}
	request := syncML(p.source, 1, 2, cred, "<Alert><CmdID>1</CmdID><Data>1201</Data></Alert>")
	for range 2 {
		if retry := h.sync(request); len(retry.Body.Ops) != 3 || retry.find(wipePath).ID != "" {
			t.Fatal("repeated expired work")
		}
	}
	h.checkCommand(cmd, core.CmdExpired, "")
	// The original package arrived after all. Windows can answer its
	// command even though the retried response no longer contains it.
	answers := answer(original, map[string]string{"./DevInfo/Man": "Test Manufacturer", "./DevDetail/HwV": "test-revision"}, "")
	first, rest, found := strings.Cut(answers, "<Results>")
	if !found {
		t.Fatal("missing Get results")
	}
	h.sync(syncML(p.source, 1, 3, cred, first))
	h.checkCommand(cmd, core.CmdSucceeded, "200")
	h.checkCommand(raw, core.CmdExpired, "")
	h.checkCommand(refresh, core.CmdExpired, "")
	h.sync(syncML(p.source, 1, 4, cred, "<Results>"+rest))
	h.checkCommand(raw, core.CmdSucceeded, "test-revision")
	h.checkCommand(refresh, core.CmdSucceeded, "fields")
}
