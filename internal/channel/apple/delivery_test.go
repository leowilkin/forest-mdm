package apple

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"forestmdm/internal/core"
)

// Leave the last inventory result available to replay after a lost response.
func (h *harness) mac() (*simulator, string, wire) {
	d := h.device("DEVICE-MAC")
	d.send(dict{"MessageType": "Authenticate", "ModelName": "MacBook"}, 200)
	d.update(200)
	link, err := h.a.Store.ChannelLink(h.t.Context(), ID, d.udid)
	check(h.t, err)
	info := d.next(wire{}, nil, deviceInfo)
	sec := d.next(info, dict{"QueryResponses": dict{"ProductName": "Mac17,1"}}, securityInfo)
	apps := d.next(sec, dict{"SecurityInfo": dict{}}, appList)
	return d, link.DeviceID, apps
}

func TestStoppedMacCommands(t *testing.T) {
	for _, tc := range []struct{ kind, request string }{{core.CmdWipe, "EraseDevice"}, {core.CmdLock, "DeviceLock"}} {
		for _, status := range []string{core.CmdCanceled, core.CmdExpired} {
			t.Run(tc.kind+"/"+status, func(t *testing.T) {
				h := boot(t)
				d, id, apps := h.mac()
				var cmd core.Command
				h.api("POST", "/devices/"+id+"/commands", dict{"type": tc.kind}, &cmd)
				// The response is lost. The Mac never acknowledges it.
				msg := d.next(apps, dict{"InstalledApplicationList": []dict{}}, tc.request)
				if again := d.next(apps, nil, tc.request); again.CommandUUID != msg.CommandUUID {
					t.Fatal("repeated result changed the pending command")
				}
				if status == core.CmdCanceled {
					// Cancel the way an administrator does, so the test also
					// covers what cancel keeps of a command the Mac has taken.
					h.api("POST", "/commands/"+cmd.ID+"/cancel", nil, nil)
				} else {
					_, err := h.a.Store.Exec(t.Context(), "UPDATE commands SET expires_at = ? WHERE id = ?", time.Now().Add(-90*24*time.Hour).UnixMilli(), cmd.ID)
					check(t, err)
					n, err := h.a.Store.ExpireCommands(t.Context())
					check(t, err)
					if n != 1 {
						t.Fatal("command did not expire")
					}
				}
				if tc.kind == core.CmdLock {
					d.next(apps, nil, "")
				}
				d.next(wire{}, nil, "")
				d.next(apps, nil, "")
				link, err := h.a.Store.ChannelLink(t.Context(), ID, d.udid)
				check(t, err)
				state, err := h.c.decode(link)
				check(t, err)
				if state.Current != nil {
					t.Fatal("stopped command still pending")
				}
				h.api("GET", "/commands/"+cmd.ID, nil, &cmd)
				if cmd.Status != status {
					t.Fatal(cmd.Status)
				}
				// The Mac may have locked or erased itself before the command
				// was stopped. The PIN must survive both ways of stopping it.
				var result struct{ PIN string }
				check(t, json.Unmarshal(cmd.Result, &result))
				if len(result.PIN) != 6 || result.PIN != msg.Command["PIN"] {
					t.Fatal("lost the PIN of a " + status + " command the Mac never acknowledged")
				}
			})
		}
	}
}

func TestSkipStaleCommandBeforeMaintenance(t *testing.T) {
	h := boot(t)
	d, id, apps := h.mac()
	d.next(apps, dict{"InstalledApplicationList": []dict{}}, "")
	for _, query := range []string{
		"UPDATE commands SET expires_at = 1 WHERE id = ?",
		"DELETE FROM commands WHERE id = ?",
	} {
		var cmd core.Command
		h.api("POST", "/devices/"+id+"/commands", dict{"type": core.CmdWipe}, &cmd)
		wipe := d.next(wire{}, nil, "EraseDevice")
		d.next(wipe, dict{"Status": "NotNow"}, "")
		_, err := h.a.Store.Exec(t.Context(), query, cmd.ID)
		check(t, err)
		h.api("POST", "/devices/"+id+"/commands", dict{"type": core.CmdRestart}, nil)
		restart := d.next(wire{}, nil, "RestartDevice")
		d.next(restart, nil, "")
	}
}

func TestMacPINBeforeAcknowledgement(t *testing.T) {
	h := boot(t)
	d, id, apps := h.mac()
	d.next(apps, dict{"InstalledApplicationList": []dict{}}, "")
	for _, tc := range []struct{ kind, request, lowerRole string }{{core.CmdLock, "DeviceLock", "viewer"}, {core.CmdWipe, "EraseDevice", "operator"}} {
		var cmd core.Command
		h.api("POST", "/devices/"+id+"/commands", dict{"type": tc.kind}, &cmd)
		msg := d.next(wire{}, nil, tc.request)
		pin := msg.Command["PIN"].(string)
		path := "/commands/" + cmd.ID
		verify := func(status string) {
			t.Helper()
			var got core.Command
			h.api("GET", path, nil, &got)
			var result struct{ PIN string }
			if got.Status != status || json.Unmarshal(got.Result, &result) != nil || len(pin) != 6 || result.PIN != pin {
				t.Fatalf("missing %s PIN for %s command", tc.kind, status)
			}
		}
		verify(core.CmdSent)
		var token struct{ Token string }
		h.api("POST", "/api-tokens", dict{"name": "restricted", "role": tc.lowerRole}, &token)
		r := httptest.NewRequest("GET", "/api/v1"+path, nil)
		r.Header.Set("Authorization", "Bearer "+token.Token)
		w := httptest.NewRecorder()
		h.server.ServeHTTP(w, r)
		var restricted core.Command
		check(t, json.Unmarshal(w.Body.Bytes(), &restricted))
		if w.Code != 200 || restricted.ID != cmd.ID || bytes.Contains(restricted.Result, []byte(pin)) {
			t.Fatal("incorrect PIN visibility for", tc.lowerRole)
		}
		_, err := h.a.Store.Exec(t.Context(), "UPDATE commands SET expires_at = ? WHERE id = ?", time.Now().Add(-time.Hour).UnixMilli(), cmd.ID)
		check(t, err)
		_, err = h.a.Store.ExpireCommands(t.Context())
		check(t, err)
		verify(core.CmdExpired)
		// A late reply still counts as evidence that the operation ran.
		d.next(msg, nil, "")
		verify(core.CmdSucceeded)
	}
}

func TestCanceledRefresh(t *testing.T) {
	h := boot(t)
	d, id, apps := h.mac()
	var cmd core.Command
	h.api("POST", "/devices/"+id+"/commands", dict{"type": core.CmdRefresh}, &cmd)
	info := d.next(apps, dict{"InstalledApplicationList": []dict{}}, deviceInfo)
	_, err := h.a.Store.FinishCommand(t.Context(), cmd.ID, core.CmdCanceled, nil, "")
	check(t, err)
	d.next(info, dict{"QueryResponses": dict{}}, "")
	d.next(wire{}, nil, "")
}

func TestEraseAndReenroll(t *testing.T) {
	h := boot(t)
	d, id, apps := h.mac()
	h.api("POST", "/devices/"+id+"/commands", dict{"type": core.CmdWipe}, nil)
	wipe := d.next(apps, dict{"InstalledApplicationList": []dict{}}, "EraseDevice")
	d.next(wipe, nil, "")
	replacement := h.device(d.udid)
	replacement.auth(409)
	replacement.uses(0)
	h.request("DELETE", "/api/v1/devices/"+id, nil, "", 204)
	replacement.auth(200)
	replacement.update(200)
	replacement.uses(1)
	d.send(dict{"Status": "Idle"}, 403)
}
