// Package tui is argus's Bubble Tea terminal client: session list, live registry
// events, transcript view, and screen passthrough for direct pane interaction.
package tui

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/bundle"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/logbuf"
	"github.com/MunifTanjim/argus/internal/session"
)

// Client is the connection the TUI drives. *api.ReconnectingClient also satisfies
// it, surfacing connection transitions on States() and re-dialing on Reconnect().
type Client interface {
	Call(method string, params, out any) error
	Events() <-chan api.Notification
	States() <-chan bool
	Reconnect()
	Close() error
	// Quarantined reports whether this device is unpinned on a network that has a
	// trust log and must run "argus lock pin" before it can reach any node.
	// Always false for plaintext (non-E2E) clients.
	Quarantined() bool
}

// Run connects the TUI and blocks until the user quits. gatewayURL is empty
// when client drives a local socket. Non-nil logs receive the TUI's own log
// output, including the client library's, and are shown in the Logs tab.
// Run closes client before it returns.
func Run(client Client, gatewayURL string, logs *logbuf.Buffer, cfg config.TUIConfig, luaPath string, settings Settings) error {
	quietLogs(logs)
	swap := newSwapClient(client)
	m := newModel(swap, logs)
	m.settings = settings
	if settings != nil {
		withLocalScreens(m, gatewayURL, settings.DialLocal)
	}
	m.statePath = config.GetStatePath("tui.json")
	g, err := loadGroupBy(m.statePath)
	if err != nil {
		log.Printf("tui state: %v", err)
	}
	m.groupBy = g
	tab, err := loadLeftTab(m.statePath)
	if err != nil {
		log.Printf("tui state: %v", err)
	}
	m.left.tab = tab
	return runLive(swap, setupLive(m, gatewayURL, cfg, luaPath), logs)
}

// RunSession runs the TUI on the one live session s until the user quits;
// see Run. It saves no UI state: the full TUI owns that. dialLocal connects
// to the node on this machine's socket, for that node's screens when the TUI
// has a gateway; nil when there is none.
func RunSession(client Client, gatewayURL string, s session.Session, cfg config.TUIConfig, luaPath string, dialLocal func() (Client, error)) error {
	quietLogs(nil)
	swap := newSwapClient(client)
	m := setupLive(newModel(swap, nil), gatewayURL, cfg, luaPath)
	withLocalScreens(m, gatewayURL, dialLocal)
	m, m.startCmd = m.openSingle(s)
	return runLive(swap, m, nil)
}

// withLocalScreens lets the screens of m reach the node on this machine's
// socket through dialLocal, on a TUI with a gateway, and starts to learn that
// node's id in the background. The bridges close the connection on quit.
func withLocalScreens(m model, gatewayURL string, dialLocal func() (Client, error)) {
	if gatewayURL == "" || dialLocal == nil {
		return
	}
	m.screenShares.dialLocal = dialLocal
	go m.screenShares.learnLocal()
}

// quietLogs keeps the standard logger off the alt-screen: the client library
// logs warnings (e.g. a node timing out) through it. Non-nil logs receive
// them instead.
func quietLogs(logs *logbuf.Buffer) {
	if logs != nil {
		log.SetOutput(logs)
	} else {
		log.SetOutput(io.Discard)
	}
}

// openSingle opens the live session s, which m then never leaves. s is known
// before its stream binds, so the stream is keyed by its agent session id and
// starts from the disk cache. That renders entries, so the theme and the disk
// cache must be set up first, as setupLive does. cmd subscribes to the session's
// streams.
func (m model) openSingle(s session.Session) (model, tea.Cmd) {
	m.single = s.ID
	m.singleKey = agentSessionKey(s)
	m.left.hidden, m.right.hidden = true, true // bare() blocks the toggles
	m.sessions[s.ID] = s
	return m.enterSession(s.ID)
}

// setupLive applies cfg to m and sets up its theme and transcript disk cache.
func setupLive(m model, gatewayURL string, cfg config.TUIConfig, luaPath string) model {
	m = m.withKeymaps(cfg, luaPath)
	m.startTheme()
	m.gatewayURL = gatewayURL
	m.disk = newTranscriptDisk()
	m.mouse = cfg.Mouse == config.MouseOn
	m.verboseTranscript = cfg.VerboseTranscript
	m.groupSummary = cfg.GroupSummary
	return m
}

// runLive runs m over the connected swap until the user quits, and closes
// swap before it returns.
func runLive(swap *swapClient, m model, logs *logbuf.Buffer) error {
	defer swap.Close()
	go sendTermKeyLoop(swap, m.termKeyCh) // single ordered sender for live-terminal input
	f := newInputFilter()
	p := tea.NewProgram(m, tea.WithFilter(f.filter))
	f.send = p.Send
	go pumpEvents(swap.Events(), swap.States(), p.Send, m.screenShares.deliver)
	go func() {
		for range swap.Links() {
			p.Send(linksChangedMsg{})
		}
	}()
	if logs != nil {
		go func() {
			for range logs.Notify() {
				p.Send(logTickMsg{})
			}
		}()
	}
	final, err := p.Run()
	// The bridges call screen.close through swap, so they close before it does.
	m.screenShares.closeWithin(screenShareQuitWait)
	resetLightDark()
	if fm, ok := final.(model); ok {
		fm.flushDisk()
	}
	return err
}

// newViewerModel builds a model seeded to display the single exported session
// from an offline file-backed client, opened directly in the transcript view.
func newViewerModel(client *fileClient) model {
	m := newModel(client, nil)
	m.viewer = true
	t := newTranscript()
	t.history = historyState{
		project:     client.syntheticProject(),
		openSession: client.syntheticSession(),
		openPath:    client.entryPath,
		openAgent:   client.manifest.Agent,
	}
	m.main = backStack{t}
	return m
}

// RunBundle extracts and validates the bundle before launching the TUI, so a bad
// bundle errors out without ever opening the alt-screen.
func RunBundle(bundlePath string, redact bool, cfg config.TUIConfig, luaPath string) error {
	pruneOldExtractions()

	dest, err := bundleExtractDir(bundlePath)
	if err != nil {
		return err
	}

	m, err := bundle.ReadManifest(dest)
	if err != nil {
		// Unpack into a fresh temp dir, then atomically swap it in so a crash
		// mid-extract can't leave a partial dir a later run would reuse.
		if m, err = extractBundle(bundlePath, dest); err != nil {
			return err
		}
	}

	client, err := newFileClient(dest, m)
	if err != nil {
		return err
	}
	return RunViewer(client, bundlePath, redact, cfg, luaPath)
}

// extractPrefix marks argus view's extraction and temp dirs in TempDir so
// pruneOldExtractions can find them.
const extractPrefix = "argus-view-"

// extractionMaxAge is not refreshed on reuse, so a still-wanted bundle past this
// age is re-extracted on the next view.
const extractionMaxAge = 48 * time.Hour

// pruneOldExtractions bounds TempDir growth from viewing many distinct bundles.
func pruneOldExtractions() {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-extractionMaxAge)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), extractPrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(os.TempDir(), e.Name()))
	}
}

// bundleExtractDir keys the extraction dir by content hash so a renamed or copied
// bundle reuses its extraction. bundleHash samples only size + head/tail, so a
// mid-file same-size edit can alias an older one — fine here, bundles are
// regenerated whole, not edited in place.
func bundleExtractDir(bundlePath string) (string, error) {
	f, err := os.Open(bundlePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, err := bundleHash(f)
	if err != nil {
		return "", err
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s%016x", extractPrefix, h)), nil
}

// bundleHashChunk is the head/tail block size sampled by bundleHash.
const bundleHashChunk = 65536

// bundleHash hashes a file by size plus its head and tail chunks (whole file when
// smaller than a chunk).
func bundleHash(f *os.File) (uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := info.Size()
	sum := uint64(size)
	if size < bundleHashChunk {
		buf := make([]byte, size)
		if _, err := io.ReadFull(f, buf); err != nil {
			return 0, err
		}
		return sum + sumWords(buf), nil
	}
	buf := make([]byte, bundleHashChunk)
	if _, err := f.ReadAt(buf, 0); err != nil {
		return 0, err
	}
	sum += sumWords(buf)
	if _, err := f.ReadAt(buf, size-bundleHashChunk); err != nil {
		return 0, err
	}
	return sum + sumWords(buf), nil
}

func sumWords(b []byte) uint64 {
	var sum uint64
	for len(b) >= 8 {
		sum += binary.LittleEndian.Uint64(b)
		b = b[8:]
	}
	if len(b) > 0 { // trailing <8 bytes (small-file path): pad so they still count
		var tail [8]byte
		copy(tail[:], b)
		sum += binary.LittleEndian.Uint64(tail[:])
	}
	return sum
}

func extractBundle(bundlePath, dest string) (bundle.Manifest, error) {
	f, err := os.Open(bundlePath)
	if err != nil {
		return bundle.Manifest{}, err
	}
	defer f.Close()

	tmp, err := os.MkdirTemp(os.TempDir(), extractPrefix+"tmp-*")
	if err != nil {
		return bundle.Manifest{}, err
	}
	m, err := bundle.Read(f, tmp)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return bundle.Manifest{}, err
	}
	_ = os.RemoveAll(dest) // clear any stale/partial dir before swapping in
	if err := os.Rename(tmp, dest); err != nil {
		// Lost a race with a concurrent extraction, or a cross-device rename: an
		// existing dest is a valid extraction, so drop ours and reuse it.
		_ = os.RemoveAll(tmp)
		if rm, rerr := bundle.ReadManifest(dest); rerr == nil {
			return rm, nil
		}
		return bundle.Manifest{}, err
	}
	return m, nil
}

// RunViewer runs the TUI as an offline viewer over an extracted .argus bundle,
// opening directly in the transcript view.
func RunViewer(client *fileClient, bundlePath string, redact bool, cfg config.TUIConfig, luaPath string) error {
	log.SetOutput(io.Discard) // keep any stray standard-logger output off the alt-screen
	m := newViewerModel(client).withKeymaps(cfg, luaPath)
	m.startTheme()
	m.mouse = cfg.Mouse == config.MouseOn
	m.verboseTranscript = cfg.VerboseTranscript
	m.groupSummary = cfg.GroupSummary
	m.redactMode = redact
	m.bundlePath = bundlePath
	m.redactSrcDir = client.destDir
	f := newInputFilter()
	p := tea.NewProgram(m, tea.WithFilter(f.filter))
	f.send = p.Send
	_, err := p.Run()
	resetLightDark()
	cerr := client.Close()
	if err != nil {
		return err
	}
	return cerr
}
