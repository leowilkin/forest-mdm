package store

import "testing"

type named string

func TestCleanArgs(t *testing.T) {
	same := []any{"plain", 7, []byte{0, 0xff}, nil}
	if got := cleanArgs(same); &got[0] != &same[0] {
		t.Fatal("arguments with nothing to clean were copied")
	}
	in := []any{"a\x00b", named("c\x00d"), "e\xfff", []byte{0, 0xff}, 7}
	got := cleanArgs(in)
	if got[0] != "ab" || got[1] != "cd" || got[2] != "ef" {
		t.Fatalf("text was not cleaned: %q", got[:3])
	}
	if b := got[3].([]byte); len(b) != 2 || b[0] != 0 || b[1] != 0xff {
		t.Fatalf("binary was changed: %v", b)
	}
	if in[0] != "a\x00b" {
		t.Fatal("the caller's arguments were changed")
	}
}
