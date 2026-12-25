package android_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fakeProject    = "forest-test-project"
	fakeAccount    = "forest@forest-test-project.iam.example.test"
	fakeEnterprise = "enterprises/LC00test"
)

type obj = map[string]any

// fakeGoogle implements the part of the Android Management API (and the OAuth
// token endpoint) the channel calls. Nothing here reaches the network.
type fakeGoogle struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// knobs
	apiDisabled            bool
	refuseEnterpriseDelete bool
	existing               []obj // enterprises already in the project

	// state
	tokenRequests int
	signups       []map[string]string // query of every signupUrls.create
	created       []map[string]string // query (+ displayName) of every enterprises.create
	enterprise    obj
	policies      map[string]obj // name -> last body
	versions      map[string]int // name -> version
	patches       map[string]int // name -> number of patches
	tokens        map[string]obj // enrollment token name -> body
	deletedTokens []string
	devices       map[string]obj // device name -> resource
	devicePatches []string       // "name -> policyName"
	deletes       []string       // "name?query" of every devices.delete
	commands      []obj          // {device, command}
	ops           map[string]obj // operation name -> operation
	cascaded      []string       // devices Google deleted because their enterprise was deleted
	seq           int

	gmu   sync.Mutex
	gates []*gate
}

// gate holds one request to the fake open until the test lets it go, the way
// a slow Google would.
type gate struct {
	method, suffix string
	arrived        chan struct{}
	release        chan struct{}
}

// block makes the next request with this method whose path ends in suffix
// wait. The test reads from arrived to know it is there, and closes release.
func (f *fakeGoogle) block(method, suffix string) *gate {
	g := &gate{method: method, suffix: suffix, arrived: make(chan struct{}), release: make(chan struct{})}
	f.gmu.Lock()
	f.gates = append(f.gates, g)
	f.gmu.Unlock()
	return g
}

func (f *fakeGoogle) wait(r *http.Request) {
	f.gmu.Lock()
	var hit *gate
	for i, g := range f.gates {
		if g.method == r.Method && strings.HasSuffix(r.URL.Path, g.suffix) {
			hit = g
			f.gates = append(f.gates[:i], f.gates[i+1:]...)
			break
		}
	}
	f.gmu.Unlock()
	if hit != nil {
		close(hit.arrived)
		select {
		case <-hit.release:
		case <-r.Context().Done():
		}
	}
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	f := &fakeGoogle{t: t, policies: map[string]obj{}, versions: map[string]int{}, patches: map[string]int{},
		tokens: map[string]obj{}, devices: map[string]obj{}, ops: map[string]obj{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// serviceAccountKey returns a key file like the one Google Cloud downloads,
// with a freshly generated private key.
func serviceAccountKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	b, _ := json.Marshal(obj{
		"type": "service_account", "project_id": fakeProject, "private_key_id": "key-0001",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email": fakeAccount, "client_id": "100000000000000000001",
		"token_uri": "https://token.invalid.example.test/must-not-be-used",
	})
	return string(b)
}

func (f *fakeGoogle) fail(w http.ResponseWriter, code int, status, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(obj{"error": obj{"code": code, "message": msg, "status": status}})
}

func (f *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	f.wait(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	body := obj{}
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(raw, &body); err != nil {
			f.fail(w, 400, "INVALID_ARGUMENT", "bad JSON")
			return
		}
	} else if r.URL.Path == "/token" {
		form := string(raw)
		if !strings.Contains(form, "assertion=") || !strings.Contains(form, "jwt-bearer") {
			f.fail(w, 400, "INVALID_ARGUMENT", "not a JWT bearer grant")
			return
		}
		f.tokenRequests++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj{"access_token": "fake-access-token", "token_type": "Bearer", "expires_in": 3600})
		return
	}
	if r.Header.Get("Authorization") != "Bearer fake-access-token" {
		f.fail(w, 401, "UNAUTHENTICATED", "missing or wrong access token")
		return
	}
	if f.apiDisabled {
		f.fail(w, 403, "PERMISSION_DENIED", "Android Management API has not been used in project "+fakeProject+" before or it is disabled.")
		return
	}
	q := r.URL.Query()
	p := strings.TrimPrefix(r.URL.Path, "/v1/")
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	flat := func() map[string]string {
		m := map[string]string{}
		for k := range q {
			m[k] = q.Get(k)
		}
		return m
	}
	ent := strings.TrimPrefix(fakeEnterprise, "enterprises/")
	inEnt := strings.TrimPrefix(p, "enterprises/"+ent+"/")
	switch {
	case r.Method == "POST" && p == "signupUrls":
		f.signups = append(f.signups, flat())
		f.seq++
		reply(obj{"name": fmt.Sprintf("signupUrls/S%d", f.seq), "url": "https://signup.example.test/start?token=" + fmt.Sprint(f.seq)})
	case r.Method == "GET" && p == "enterprises":
		list := append([]obj{}, f.existing...)
		reply(obj{"enterprises": list})
	case r.Method == "POST" && p == "enterprises":
		m := flat()
		m["displayName"], _ = body["enterpriseDisplayName"].(string)
		f.created = append(f.created, m)
		if m["enterpriseToken"] != "good-enterprise-token" {
			f.fail(w, 400, "INVALID_ARGUMENT", "The enterprise token is invalid.")
			return
		}
		f.enterprise = obj{"name": fakeEnterprise, "enterpriseDisplayName": m["displayName"]}
		reply(f.enterprise)
	case r.Method == "GET" && p == fakeEnterprise:
		if f.enterprise == nil {
			f.fail(w, 404, "NOT_FOUND", "Enterprise not found.")
			return
		}
		reply(f.enterprise)
	case r.Method == "DELETE" && p == fakeEnterprise:
		if f.refuseEnterpriseDelete {
			f.fail(w, 400, "FAILED_PRECONDITION", "Only EMM-managed enterprises can be deleted.")
			return
		}
		// As Google documents it: deleting an enterprise deletes every device
		// in it, and its policies and enrollment tokens go with it.
		f.enterprise = nil
		for name := range f.devices {
			f.cascaded = append(f.cascaded, name)
		}
		sort.Strings(f.cascaded)
		f.devices, f.policies, f.tokens = map[string]obj{}, map[string]obj{}, map[string]obj{}
		reply(obj{})
	case strings.HasPrefix(inEnt, "policies/"):
		switch r.Method {
		case "PATCH":
			f.versions[p]++
			f.patches[p]++
			f.policies[p] = body
			out := obj{}
			for k, v := range body {
				out[k] = v
			}
			out["name"], out["version"] = p, fmt.Sprint(f.versions[p])
			reply(out)
		case "DELETE":
			delete(f.policies, p)
			reply(obj{})
		}
	case r.Method == "POST" && inEnt == "enrollmentTokens":
		f.seq++
		name := fmt.Sprintf("%s/enrollmentTokens/T%d", fakeEnterprise, f.seq)
		value := fmt.Sprintf("ENROLLVALUE%d", f.seq)
		secs := 3600
		fmt.Sscanf(fmt.Sprint(body["duration"]), "%ds", &secs)
		body["name"], body["value"] = name, value
		body["qrCode"] = `{"android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE":{"com.google.android.apps.work.clouddpc.EXTRA_ENROLLMENT_TOKEN":"` + value + `"}}`
		body["expirationTimestamp"] = time.Now().Add(time.Duration(secs) * time.Second).UTC().Format(time.RFC3339)
		f.tokens[name] = body
		reply(body)
	case r.Method == "DELETE" && strings.HasPrefix(inEnt, "enrollmentTokens/"):
		if _, ok := f.tokens[p]; !ok {
			f.fail(w, 404, "NOT_FOUND", "no such token")
			return
		}
		delete(f.tokens, p)
		f.deletedTokens = append(f.deletedTokens, p)
		reply(obj{})
	case r.Method == "GET" && inEnt == "devices":
		// Two per page, to exercise paging.
		names := make([]string, 0, len(f.devices))
		for n := range f.devices {
			names = append(names, n)
		}
		sort.Strings(names)
		start := 0
		fmt.Sscan(q.Get("pageToken"), &start)
		out := obj{}
		var page []obj
		for i := start; i < len(names) && i < start+2; i++ {
			page = append(page, f.devices[names[i]])
		}
		out["devices"] = page
		if start+2 < len(names) {
			out["nextPageToken"] = fmt.Sprint(start + 2)
		}
		reply(out)
	case strings.Contains(inEnt, "/operations/") && r.Method == "GET":
		o, ok := f.ops[p]
		if !ok {
			f.fail(w, 404, "NOT_FOUND", "no such operation")
			return
		}
		reply(o)
	case strings.HasSuffix(inEnt, ":issueCommand") && r.Method == "POST":
		dev := strings.TrimSuffix(p, ":issueCommand")
		if _, ok := f.devices[dev]; !ok {
			f.fail(w, 404, "NOT_FOUND", "no such device")
			return
		}
		f.seq++
		name := fmt.Sprintf("%s/operations/OP%d", dev, f.seq)
		f.commands = append(f.commands, obj{"device": dev, "command": body, "operation": name})
		f.ops[name] = obj{"name": name, "done": false, "metadata": body}
		reply(f.ops[name])
	case strings.HasPrefix(inEnt, "devices/"):
		d, ok := f.devices[p]
		if !ok {
			f.fail(w, 404, "NOT_FOUND", "no such device")
			return
		}
		switch r.Method {
		case "GET":
			reply(d)
		case "PATCH":
			if q.Get("updateMask") != "policyName" {
				f.fail(w, 400, "INVALID_ARGUMENT", "unexpected updateMask "+q.Get("updateMask"))
				return
			}
			d["policyName"] = body["policyName"]
			f.devicePatches = append(f.devicePatches, fmt.Sprintf("%s -> %v", p, body["policyName"]))
			reply(d)
		case "DELETE":
			f.deletes = append(f.deletes, p+"?"+r.URL.RawQuery)
			delete(f.devices, p)
			reply(obj{})
		}
	default:
		f.fail(w, 404, "NOT_FOUND", "the fake does not implement "+r.Method+" "+r.URL.Path)
		f.t.Errorf("unexpected call to the fake: %s %s", r.Method, r.URL.Path)
	}
}

// ---- helpers for tests; each takes the lock itself ----

func (f *fakeGoogle) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// addDevice puts a device into the enterprise as Google would list it once
// setup on the device has finished.
func (f *fakeGoogle) addDevice(id string, fields obj) string {
	name := fakeEnterprise + "/devices/" + id
	d := obj{
		"name": name, "state": "ACTIVE", "appliedState": "ACTIVE", "managementMode": "DEVICE_OWNER", "ownership": "COMPANY_OWNED",
		"policyName": fakeEnterprise + "/policies/forest-default", "apiLevel": 34,
		"enrollmentTime": time.Now().UTC().Format(time.RFC3339), "lastStatusReportTime": time.Now().UTC().Format(time.RFC3339Nano),
		"hardwareInfo": obj{"brand": "acme", "manufacturer": "Acme", "model": "Phone 9", "serialNumber": "SER-" + id, "hardware": "acme-soc"},
		"softwareInfo": obj{"androidVersion": "14", "androidBuildNumber": "UP1A.000000.001", "securityPatchLevel": "2026-11-05",
			"deviceKernelVersion": "6.1.0-test", "systemUpdateInfo": obj{"updateStatus": "UP_TO_DATE"}},
		"memoryInfo":            obj{"totalRam": "8000000000", "totalInternalStorage": "128000000000"},
		"memoryEvents":          []obj{{"eventType": "INTERNAL_STORAGE_MEASURED", "byteCount": "90000000000"}, {"eventType": "INTERNAL_STORAGE_MEASURED", "byteCount": "64000000000"}},
		"powerManagementEvents": []obj{{"eventType": "BATTERY_LEVEL_COLLECTED", "batteryLevel": 77.0}},
		"deviceSettings":        obj{"isEncrypted": true, "isDeviceSecure": true, "encryptionStatus": "ACTIVE_PER_USER"},
		"securityPosture":       obj{"devicePosture": "SECURE"},
		"networkInfo":           obj{"imei": "000000000000001", "wifiMacAddress": "02:00:00:00:00:01", "telephonyInfos": []obj{{"phoneNumber": "+10000000001"}}},
		"applicationReports": []obj{
			{"packageName": "com.example.mail", "displayName": "Example Mail", "versionName": "1.2.3", "state": "INSTALLED", "applicationSource": "INSTALLED_FROM_PLAY_STORE"},
			{"packageName": "com.example.gone", "displayName": "Gone", "versionName": "1", "state": "REMOVED"},
		},
	}
	for k, v := range fields {
		d[k] = v
	}
	f.with(func() { f.devices[name] = d })
	return name
}

// set changes fields of a listed device and marks its report as new.
func (f *fakeGoogle) set(name string, fields obj) {
	f.with(func() {
		d := f.devices[name]
		for k, v := range fields {
			d[k] = v
		}
		f.seq++
		d["lastStatusReportTime"] = time.Now().UTC().Add(time.Duration(f.seq) * time.Second).Format(time.RFC3339Nano)
	})
}

// applies makes the device report that it runs the current version of the
// policy it is pointed at, with the given non-compliance details.
func (f *fakeGoogle) applies(name string, nonCompliance ...obj) {
	var policy string
	var version int
	f.with(func() {
		policy, _ = f.devices[name]["policyName"].(string)
		version = f.versions[policy]
	})
	f.set(name, obj{"appliedPolicyName": policy, "appliedPolicyVersion": fmt.Sprint(version), "nonComplianceDetails": nonCompliance,
		"policyCompliant": len(nonCompliance) == 0})
}

func (f *fakeGoogle) policy(name string) obj {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(f.policies[name])
	var out obj
	_ = json.Unmarshal(b, &out)
	return out
}

func (f *fakeGoogle) lastCommand() obj {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) == 0 {
		return nil
	}
	return f.commands[len(f.commands)-1]
}

// finish marks an operation as done, optionally with an error.
func (f *fakeGoogle) finish(operation string, opErr obj, errorCode string) {
	f.finishWith(operation, opErr, errorCode, nil)
}

// finishWith also sets fields of the command the operation carries, for the
// results only some commands have (startLostModeStatus and the like).
func (f *fakeGoogle) finishWith(operation string, opErr obj, errorCode string, fields obj) {
	f.with(func() {
		o := f.ops[operation]
		o["done"] = true
		if opErr != nil {
			o["error"] = opErr
		}
		if errorCode != "" {
			o["metadata"].(obj)["errorCode"] = errorCode
		}
		for k, v := range fields {
			o["metadata"].(obj)[k] = v
		}
	})
}

func fmtSscan(v any, secs *int) (int, error) { return fmt.Sscanf(fmt.Sprint(v), "%ds", secs) }
