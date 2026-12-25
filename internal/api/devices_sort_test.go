package api_test

import (
	"testing"

	"forestmdm/internal/core"
)

func TestDeviceListSort(t *testing.T) {
	h := newHarness(t)
	h.setup()
	var tok struct{ Secret string }
	h.must("POST", "/api/v1/enrollment-tokens", map[string]any{"name": "sorting"}, &tok)
	for i, name := range []string{"cedar", "Alder", "birch"} {
		ag := &agentClient{h: h, installID: "install-sort-" + name}
		platform := []core.Platform{core.Linux, core.Windows, core.MacOS}[i]
		if code := ag.enroll(tok.Secret, platform, name); code != 200 {
			t.Fatalf("enroll %s: %d", name, code)
		}
	}
	names := func(query string) []string {
		var page struct {
			Items []struct{ Name string }
		}
		h.must("GET", "/api/v1/devices"+query, nil, &page)
		out := make([]string, len(page.Items))
		for i, d := range page.Items {
			out[i] = d.Name
		}
		return out
	}
	want := func(query string, expect ...string) {
		t.Helper()
		got := names(query)
		if len(got) != len(expect) {
			t.Fatalf("%s: got %v, want %v", query, got, expect)
		}
		for i := range got {
			if got[i] != expect[i] {
				t.Fatalf("%s: got %v, want %v", query, got, expect)
			}
		}
	}
	want("?sort=name", "Alder", "birch", "cedar") // case-insensitive
	want("?sort=-name", "cedar", "birch", "Alder")
	want("?sort=platform", "cedar", "birch", "Alder") // linux, macos, windows
	want("?sort=-name&limit=1&offset=1", "birch")
	if code := h.do("GET", "/api/v1/devices?sort=facts", nil, h.token, nil); code != 422 {
		t.Fatalf("unknown sort key: want 422, got %d", code)
	}
}
