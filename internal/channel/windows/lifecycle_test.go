package windows_test

import (
	"strings"
	"testing"

	"forestmdm/internal/core"
)

func (h *harness) queue(p pc, kind, raw string) core.Command {
	req := map[string]any{"type": kind}
	if raw != "" {
		req["payload"] = map[string]string{"syncml": raw}
	}
	var cmd core.Command
	h.api("POST", "/devices/"+p.device+"/commands", req, &cmd)
	return cmd
}
func (h *harness) checkCommand(cmd core.Command, state, contains string) {
	h.t.Helper()
	var result core.Command
	h.api("GET", "/commands/"+cmd.ID, nil, &result)
	if result.Status != state || !strings.Contains(string(result.Result), contains) {
		h.t.Fatalf("%s returned %s, expected %s with %s", cmd.Type, result.Status, state, contains)
	}
}
func (h *harness) checkPolicy(p pc, want string) {
	h.t.Helper()
	var compliance struct{ Policies []core.PolicyStatus }
	h.api("GET", "/devices/"+p.device+"/compliance", nil, &compliance)
	if want == "" && len(compliance.Policies) == 0 {
		return
	}
	if len(compliance.Policies) != 1 || compliance.Policies[0].Status != want {
		h.t.Fatalf("expected %s, got %+v", want, compliance)
	}
}

func TestManagementLifecycle(t *testing.T) {
	h := boot(t)
	p := h.enroll("TEST-PC-1")
	restart := h.queue(p, "restart", "")
	refresh := h.queue(p, "refresh", "")
	raw := h.queue(p, "raw", "<Get><CmdID>900</CmdID><Item><Target><LocURI>./DevDetail/HwV</LocURI></Target></Item></Get>")
	broken := h.queue(p, "raw", "<Get/><Exec/>")
	const camera = "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"
	const detail = "./DevDetail/Ext/Microsoft/"
	const status = "./Vendor/MSFT/DeviceStatus/"
	const mac = "02:00:00:00:00:01"
	var pol core.Policy
	h.api("POST", "/policies", map[string]any{"name": "test policy", "group_ids": []string{"all"}, "spec": map[string]any{
		"restrictions": map[string]any{"camera": false},
		"screen_lock":  map[string]int{"max_idle_minutes": 5},
		"wifi":         []map[string]any{{"ssid": "Test WiFi", "security": "wpa2", "password": "fake-wifi-passphrase"}},
		"custom":       map[string]any{"windows_csp": []map[string]string{{"loc_uri": "./Device/Vendor/MSFT/Policy/Config/Experience/AllowScreenCapture", "format": "int", "data": "0"}}},
	}}, &pol)
	h.checkPolicy(p, core.PolicyPending)
	cred, r := h.start(p, 1)
	const wlan = "./Device/Vendor/MSFT/WiFi/Profile/Test%20WiFi/WlanXml"
	if r.find(camera).Value != "0" || r.find(camera).XMLName.Local != "Replace" || r.find("./Device/Vendor/MSFT/Reboot/RebootNow").XMLName.Local != "Exec" || r.find("./DevDetail/HwV").ID == "900" || !strings.Contains(r.find(wlan).Value, "fake-wifi-passphrase") {
		t.Fatal("missing commands or unredacted policies")
	}
	h.checkCommand(restart, core.CmdSent, "")
	h.checkCommand(broken, core.CmdFailed, "")
	values := map[string]string{
		"./DevInfo/Man": "Test Manufacturer", "./DevInfo/Mod": "Test Model", "./DevDetail/SwV": "10.0.26100.42", "./DevDetail/HwV": "test-revision",
		detail + "SMBIOSSerialNumber": "SER-0001", detail + "DNSComputerName": "TEST-PC", detail + "TotalRAM": "8192", detail + "TotalStorage": "32768", detail + "FreeStorage": "10000",
		status + "OS/Edition": "Pro", status + "Battery/EstimatedChargeRemaining": "82", status + "Firewall/Status": "0", status + "SecureBootState": "1", status + "Compliance/EncryptionCompliance": "1", status + "Antivirus/Status": "0", status + "TPM/SpecificationVersion": "2.0", status + "NetworkIdentifiers": mac,
	}
	next := h.sync(syncML(p.source, 1, 3, cred, answer(r, values, "")))
	ipURI := status + "NetworkIdentifiers/" + mac + "/IPAddressV4"
	if next.find(ipURI).ID == "" {
		t.Fatal("missing adapter query")
	}
	h.sync(syncML(p.source, 1, 4, cred, answer(next, map[string]string{ipURI: "192.0.2.1"}, "")))
	h.checkPolicy(p, core.PolicyApplied)
	h.checkCommand(restart, core.CmdSucceeded, "200")
	h.checkCommand(refresh, core.CmdSucceeded, "fields")
	h.checkCommand(raw, core.CmdSucceeded, "test-revision")
	var d core.Device
	h.api("GET", "/devices/"+p.device, nil, &d)
	f := d.Facts
	if d.Name != "TEST-PC" || d.Model != "Test Model" || d.Manufacturer != "Test Manufacturer" || d.Serial != "SER-0001" || d.OSVersion != "10.0.26100.42" || f.OSName != "Windows 11 Pro" || f.OSBuild != "26100" || f.MemoryBytes != 8192<<20 || f.DiskTotalBytes != 32768<<20 || f.DiskFreeBytes != 10000<<20 || f.BatteryPercent == nil || *f.BatteryPercent != 82 || f.DiskEncrypted == nil || !*f.DiskEncrypted || f.FirewallEnabled == nil || !*f.FirewallEnabled || f.SecureBoot == nil || !*f.SecureBoot || f.Extra["windows_tpm_version"] != "2.0" || f.Extra["windows_antivirus_enabled"] != true || len(f.MACAddresses) != 1 || len(f.IPAddresses) != 1 || f.IPAddresses[0] != "192.0.2.1" {
		t.Fatalf("wrong inventory %+v", d)
	}
	h.api("PATCH", "/policies/"+pol.ID, map[string]any{"spec": map[string]any{"restrictions": map[string]bool{"camera": true}}}, nil)
	cred, r = h.start(p, 2)
	if r.find(camera).Value != "1" || r.find(wlan).XMLName.Local != "Delete" || r.find("./DevInfo/Man").ID != "" {
		t.Fatal("expected revised policy without a new inventory")
	}
	h.sync(syncML(p.source, 2, 3, cred, answer(r, nil, camera)))
	h.checkPolicy(p, core.PolicyFailed)
	cred, r = h.start(p, 3)
	if r.find(camera).Value != "1" {
		t.Fatal("failed policy not retried")
	}
	h.sync(syncML(p.source, 3, 3, cred, answer(r, nil, "")))
	h.checkPolicy(p, core.PolicyApplied)
	h.api("DELETE", "/policies/"+pol.ID, nil, nil)
	h.api("POST", "/windows/settings", map[string]any{"domain": "example.test", "poll_minutes": 45, "enabled": false}, nil)
	h.request("GET", discovery, "", 404)
	wipe := h.queue(p, "wipe", "")
	cred, r = h.start(p, 4)
	const wipeURI = "./Device/Vendor/MSFT/RemoteWipe/doWipe"
	if r.find(camera).XMLName.Local != "Delete" || r.find(wipeURI).XMLName.Local != "Exec" || r.find("./Device/Vendor/MSFT/DMClient/Provider/Forest/Poll/IntervalForRemainingScheduledRetries").Value != "45" {
		t.Fatal("missing removal, wipe or new poll interval")
	}
	h.sync(syncML(p.source, 4, 3, cred, answer(r, nil, wipeURI)))
	h.checkPolicy(p, "")
	h.checkCommand(wipe, core.CmdFailed, "500")
	unenroll := h.queue(p, "unenroll", "")
	cred, r = h.start(p, 5)
	if r.find("./Device/Vendor/MSFT/DMClient/Provider/Forest/Unenroll").Value != "Forest" {
		t.Fatal("missing unenroll")
	}
	h.sync(syncML(p.source, 5, 3, cred, answer(r, nil, "")))
	h.checkCommand(unenroll, core.CmdSucceeded, "200")
	if denied := h.sync(syncML(p.source, 5, 4, cred, "")); denied.Body.Ops[0].Data != "401" || len(denied.Body.Ops) != 2 {
		t.Fatal("accepted unenrolled device")
	}
	h.api("GET", "/devices/"+p.device, nil, &d)
	if d.Status != core.DeviceUnenrolled {
		t.Fatal("still enrolled")
	}
}
