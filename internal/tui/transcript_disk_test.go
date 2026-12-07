package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/transcript"
)

func diskEntries() []transcript.Entry {
	return []transcript.Entry{
		{Kind: transcript.EntryTool, ToolName: "Bash", ToolInput: "ls", Result: "x", InputPreview: "ls"},
	}
}

func jsonFiles(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTranscriptDiskRoundTrip(t *testing.T) {
	d := &transcriptDisk{dir: filepath.Join(t.TempDir(), "sub"), keep: 5}
	if err := d.save("k", "a1", diskEntries()); err != nil {
		t.Fatal(err)
	}
	got, ok := d.load("k", "a1")
	if !ok || len(got) != 1 {
		t.Fatalf("load = %v, %v", got, ok)
	}
	if got[0].ToolName != "Bash" || got[0].InputPreview != "ls" {
		t.Errorf("entry = %+v", got[0])
	}
	if got[0].ToolInput != "" || got[0].Result != "" {
		t.Errorf("wire form should drop input/result: %+v", got[0])
	}
	if _, ok := d.load("other", "a1"); ok {
		t.Error("missing file should not load")
	}
}

func TestTranscriptDiskAgentSessionMismatch(t *testing.T) {
	d := &transcriptDisk{dir: t.TempDir(), keep: 5}
	if err := d.save("k", "a1", diskEntries()); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.load("k", "a2"); ok {
		t.Error("differing non-empty ids should be ignored")
	}
	if _, ok := d.load("k", ""); !ok {
		t.Error("empty requested id should load")
	}
	if _, ok := d.load("k", "a1"); !ok {
		t.Error("matching id should load")
	}
	if err := d.save("k2", "", diskEntries()); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.load("k2", "a9"); !ok {
		t.Error("empty stored id should load")
	}
}

func TestTranscriptDiskUnknownVersionDeleted(t *testing.T) {
	d := &transcriptDisk{dir: t.TempDir(), keep: 5}
	if err := d.save("k", "a1", diskEntries()); err != nil {
		t.Fatal(err)
	}
	f := jsonFiles(t, d.dir)[0]
	if err := os.WriteFile(f, []byte(`{"version":1,"agentSessionId":"a1","entries":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := d.load("k", "a1"); ok || got != nil {
		t.Error("a stale version (a cache without group) should not load")
	}
	if len(jsonFiles(t, d.dir)) != 0 {
		t.Error("file should be deleted")
	}
}

func TestTranscriptDiskCorruptDeleted(t *testing.T) {
	d := &transcriptDisk{dir: t.TempDir(), keep: 5}
	if err := d.save("k", "a1", diskEntries()); err != nil {
		t.Fatal(err)
	}
	f := jsonFiles(t, d.dir)[0]
	if err := os.WriteFile(f, []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.load("k", "a1"); ok {
		t.Error("corrupt file should not load")
	}
	if len(jsonFiles(t, d.dir)) != 0 {
		t.Error("file should be deleted")
	}
}

func TestTranscriptDiskEvictsOldest(t *testing.T) {
	d := &transcriptDisk{dir: t.TempDir(), keep: 2}
	now := time.Now()
	for i, k := range []string{"a", "b", "c"} {
		if err := d.save(k, "", diskEntries()); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(time.Duration(i-10) * time.Minute)
		if err := os.Chtimes(d.path(k), mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.save("d", "", diskEntries()); err != nil {
		t.Fatal(err)
	}
	if n := len(jsonFiles(t, d.dir)); n != 2 {
		t.Fatalf("files = %d, want 2", n)
	}
	for _, k := range []string{"a", "b"} {
		if _, err := os.Stat(d.path(k)); err == nil {
			t.Errorf("%s should be evicted", k)
		}
	}
	for _, k := range []string{"c", "d"} {
		if _, err := os.Stat(d.path(k)); err != nil {
			t.Errorf("%s should remain", k)
		}
	}
}

func TestTranscriptDiskNoTempLeft(t *testing.T) {
	d := &transcriptDisk{dir: t.TempDir(), keep: 5}
	stale := filepath.Join(d.dir, ".atomic-stale.tmp")
	fresh := filepath.Join(d.dir, ".atomic-fresh.tmp")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := d.save("k", "a1", diskEntries()); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(d.dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") && e.Name() != ".atomic-fresh.tmp" {
			t.Errorf("leftover temp %s", e.Name())
		}
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("fresh temp must be kept")
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("stale temp should be removed")
	}
}
