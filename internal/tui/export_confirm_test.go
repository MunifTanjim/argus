package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

func TestExportConfirmGate(t *testing.T) {
	m := withView(model{}, viewHistoryTranscript)
	m = withTr(m, func(t *transcriptComp) {
		t.history.openPath = "/x/session.jsonl"
		t.history.openAgent = "claude"
	})

	// The first press opens the popup and makes no RPC.
	asked, cmd := upd(m, tea.KeyPressMsg{Code: 'E'})
	if confirmShown(asked) != "export" {
		t.Fatal("the export key should open the export popup")
	}
	if cmd != nil {
		t.Fatal("the export popup must not return a command")
	}

	// n cancels, and y runs the export.
	answerConfirm(t, asked, "export")
}

func TestExportConfirmGateSessionList(t *testing.T) {
	m := withHistorySessions(model{}, session.HistoryProject{Repo: "argus", Cwd: "/x"}, session.HistorySessionPage{
		Items: []session.HistorySession{{SessionID: "s1", Agent: "claude", TranscriptPath: "/x/s1.jsonl"}},
	})

	m, cmd := upd(m, tea.KeyPressMsg{Code: 'E'})
	if cmd != nil {
		t.Fatal("the export key must not return a command")
	}
	answerConfirm(t, m, "export")
}

func TestExportKeyInertOnViewer(t *testing.T) {
	m := withView(model{viewer: true}, viewHistoryTranscript)
	m = withTr(m, func(t *transcriptComp) { t.history.openPath = "/x/session.jsonl" })
	res, cmd := m.baseKey(tea.KeyPressMsg{Code: 'E'})
	if confirmShown(res.(model)) != "" {
		t.Fatal("viewer must not ask to export")
	}
	if cmd != nil {
		t.Fatal("viewer export key must be inert")
	}
}

func TestBundleExtractDirContentAddressed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.argus")
	content := bytes.Repeat([]byte("argus-bundle-payload!"), 4096) // > 64 KiB chunk
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}

	d1, err := bundleExtractDir(path)
	if err != nil {
		t.Fatal(err)
	}
	if d2, err := bundleExtractDir(path); err != nil || d2 != d1 {
		t.Fatalf("same bundle should map to same dir: %q vs %q (err=%v)", d1, d2, err)
	}

	// Same content at a different path (copy/rename) reuses the extraction.
	copyPath := filepath.Join(t.TempDir(), "renamed.argus")
	if err := os.WriteFile(copyPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if dc, err := bundleExtractDir(copyPath); err != nil || dc != d1 {
		t.Fatalf("copied bundle should reuse dir: got %q want %q (err=%v)", dc, d1, err)
	}

	// Edited content maps elsewhere.
	if err := os.WriteFile(path, append(content, 'X'), 0o644); err != nil {
		t.Fatal(err)
	}
	if de, err := bundleExtractDir(path); err != nil || de == d1 {
		t.Fatalf("edited bundle should map to a different dir: got %q (err=%v)", de, err)
	}
}
