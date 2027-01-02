package ios

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadState(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server-U1.json"), []byte(`{"pid":7,"port":3100,"url":"http://127.0.0.1:3100","wsUrl":"ws://127.0.0.1:3100/helper/U1/ws","device":"U1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, ok, err := ReadState(dir, "U1")
	if err != nil || !ok || s.Port != 3100 {
		t.Fatalf("got %+v %v %v", s, ok, err)
	}
	if _, ok, err := ReadState(dir, "U2"); ok || err != nil {
		t.Fatalf("missing: ok=%v err=%v", ok, err)
	}
}

func TestReadStateMalformedJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server-U3.json"), []byte(`{"pid":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadState(dir, "U3"); ok || err == nil {
		t.Fatalf("malformed: ok=%v err=%v", ok, err)
	}
}

func TestReadStateRejectsBadUDID(t *testing.T) {
	dir := t.TempDir()
	for _, udid := range []string{"", ".", "..", "/", "../x", "a/b", `a\b`} {
		if _, ok, err := ReadState(dir, udid); ok || err == nil {
			t.Errorf("udid %q: ok=%v err=%v, want error", udid, ok, err)
		}
	}
}
