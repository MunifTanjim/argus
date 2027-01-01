package tui

import (
	"fmt"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/bundle"
	"github.com/MunifTanjim/argus/internal/session"
)

type exportDoneMsg struct {
	path string
	err  error
}

// askExportSession asks before it writes the open history transcript to a
// .argus file in the working directory.
func (m tview) askExportSession() {
	if m.c.m.viewer {
		return
	}
	askExport(m.c, m.exportTarget())
}

// exportTarget is the transcript an export writes. ok is false when no
// session is open.
type exportTarget struct {
	params api.ExportBundleParams
	ok     bool
}

// askExport opens a popup that asks before it exports t. If t is not ok, the
// accept says that no session is open.
func askExport(c *ctx, t exportTarget) {
	c.openPopup(confirmPopup{popupID: "export", title: "Export session", action: "Export",
		body: []string{"Export this session to a .argus file?"},
		accept: func(c *ctx) tea.Cmd {
			if !t.ok {
				c.setFlash("export: no session open")
				return nil
			}
			c.setFlash("exporting…")
			return c.m.exportCmd(t)
		}})
}

func (m model) exportCmd(t exportTarget) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.ExportBundleResult
		err := client.Call(api.MethodSessionExport, t.params, &res)
		if err != nil {
			return exportDoneMsg{err: err}
		}
		p, werr := writeExportFile(res.Filename, res.Data)
		return exportDoneMsg{path: p, err: werr}
	}
}

func (m tview) exportTarget() exportTarget {
	if m.live || m.history.openPath == "" {
		return exportTarget{}
	}
	h := m.history
	return exportTarget{ok: true, params: api.ExportBundleParams{NodeID: h.openNodeID, Agent: h.openAgent,
		TranscriptPath: h.openPath, Metadata: historyExportMetadata(h.openSession, h.project)}}
}

func historyExportMetadata(s session.HistorySession, p session.HistoryProject) bundle.Metadata {
	return bundle.Metadata{
		Title:        s.Title,
		FirstMessage: s.FirstMessage,
		ModelName:    s.ModelName,
		ModelColor:   s.ModelColor,
		LastActivity: s.LastActivity,
		Tokens:       s.Tokens,
		TurnCount:    s.TurnCount,
		DurationMs:   s.DurationMs,
		Cwd:          p.Cwd,
		Repo:         p.Repo,
	}
}

// writeExportFile writes data to filename in the working directory, adding a
// numeric suffix if the name is taken. Returns the absolute path written.
func writeExportFile(filename string, data []byte) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	// filename comes from the (possibly remote) node; strip any directory
	// components so it can only ever land in cwd, never traverse out of it.
	base := filepath.Base(filename)
	if base == "." || base == string(filepath.Separator) || base == ".." {
		return "", fmt.Errorf("export: node returned invalid filename %q", filename)
	}
	filename = base
	ext := filepath.Ext(filename)
	stem := filename[:len(filename)-len(ext)]
	target := nextAvailablePath(cwd, stem, ext)
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return "", err
	}
	return target, nil
}

// nextAvailablePath returns dir/base+ext, adding a numeric "-N" suffix before
// ext until it finds a name that does not exist on disk.
func nextAvailablePath(dir, base, ext string) string {
	target := filepath.Join(dir, base+ext)
	for i := 1; ; i++ {
		if _, err := os.Stat(target); err != nil {
			return target // free slot (not-exist) or unreadable; caller surfaces real errors
		}
		target = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
	}
}
