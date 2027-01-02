package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/screenview"
	"github.com/MunifTanjim/argus/internal/util"
)

const screenShareNeedsDirectFlash = "screen sharing needs a direct link (Tailscale or SSH)"

// screenShareQuitWait bounds how long quitting waits for the bridges to close. The
// client closes after it, which fails the screen.close calls still in flight.
const screenShareQuitWait = 3 * time.Second

// screenShareOpenURL opens a URL in the browser; tests replace it.
var screenShareOpenURL = screenview.OpenURL

// screenShareCallBounds is how long each screen call may take; tests shorten it.
var screenShareCallBounds = screenview.CallBounds

// screenShareDirectWait is how long an open waits for a node's direct link;
// tests shorten it.
var screenShareDirectWait = screenview.DirectWait

// screenShareIdentifyWait bounds the node.identify that names the node on
// this machine's socket.
const screenShareIdentifyWait = 5 * time.Second

// screenShareBridge is the part of screenview.Bridge the TUI uses.
type screenShareBridge interface {
	Start() (string, error)
	DeliverStream(stream string, n api.Notification) bool
	LinkChanged()
	Close() error
	InputBlocked() (blocked, known bool)
}

type screenShareEntry struct {
	b   screenShareBridge
	url string
	// t is the target as the latest screen.list reported it.
	t api.ScreenTarget
}

// screenShareKey names one screen of a node: the node, the screen kind and
// the screen's id.
type screenShareKey struct{ nodeID, kind, id string }

// screenShareBridges holds a screen bridge for each screen of each node. The
// model and the event pump share it, so it is safe for concurrent use.
type screenShareBridges struct {
	newBridge func(c screenview.InlineCaller, nodeID string, t api.ScreenTarget, link screenview.Link) screenShareBridge

	mu      sync.Mutex
	bridges map[screenShareKey]screenShareEntry
	closed  bool

	// dialLocal connects to the node on this machine's socket. It is set on
	// a TUI that reaches its nodes through a gateway, whose screen calls to
	// that node go over the socket.
	dialLocal func() (Client, error)
	// lmu guards the local connection, apart from mu, so a dial never holds
	// up deliver.
	lmu sync.Mutex
	// local is the connection to the node on this machine's socket, open
	// from the first screen of that node until close; localDone ends its
	// event pump.
	local     Client
	localDone chan struct{}

	// imu guards what is known of the local node. It is never held during a
	// call, so the event goroutine can read it.
	imu sync.Mutex
	// localID is the id of the node on this machine's socket, once known.
	localID string
	// localErr is why the last dial or identify on the socket failed, when
	// a node runs there (see screenview.LocalFailure).
	localErr error
}

func newScreenShareBridges() *screenShareBridges {
	return &screenShareBridges{
		newBridge: func(c screenview.InlineCaller, nodeID string, t api.ScreenTarget, link screenview.Link) screenShareBridge {
			return screenview.NewBridge(c, nodeID, t.Kind, t.ID, link)
		},
		bridges: map[screenShareKey]screenShareEntry{},
	}
}

// has reports whether nodeID has a bridge for a screen of kind.
func (s *screenShareBridges) has(nodeID, kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.bridges {
		if k.nodeID == nodeID && k.kind == kind {
			return true
		}
	}
	return false
}

// hasScreen reports whether nodeID has a bridge for screen t.
func (s *screenShareBridges) hasScreen(nodeID string, t api.ScreenTarget) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.bridges[screenShareKey{nodeID, t.Kind, t.ID}]
	return ok
}

// drop checks the bridges of kind on nodeID against targets, a fresh
// screen.list of kind. It closes each bridge whose screen is gone or no longer
// ready, and returns those screens. It closes bridges, so never call it on
// the goroutine that reads the client's events.
func (s *screenShareBridges) drop(nodeID, kind string, targets []api.ScreenTarget) []api.ScreenTarget {
	var gone []api.ScreenTarget
	var closing []screenShareBridge
	s.mu.Lock()
	for k, e := range s.bridges {
		if k.nodeID != nodeID || k.kind != kind {
			continue
		}
		i := slices.IndexFunc(targets, func(t api.ScreenTarget) bool { return t.ID == k.id })
		if i >= 0 && targets[i].Ready() {
			continue
		}
		delete(s.bridges, k)
		gone = append(gone, e.t)
		closing = append(closing, e.b)
	}
	s.mu.Unlock()
	for _, b := range closing {
		_ = b.Close()
	}
	slices.SortFunc(gone, func(a, b api.ScreenTarget) int { return strings.Compare(a.ID, b.ID) })
	return gone
}

// reuse returns the URL of the bridge for the ready screen t on nodeID, and
// whether t's input is blocked, by the latest state known: the bridge's, or
// t's until the bridge has one. ok is false when t has no bridge.
func (s *screenShareBridges) reuse(nodeID string, t api.ScreenTarget) (url string, blocked, ok bool) {
	key := screenShareKey{nodeID, t.Kind, t.ID}
	s.mu.Lock()
	e, ok := s.bridges[key]
	if !ok {
		s.mu.Unlock()
		return "", false, false
	}
	e.t = t
	s.bridges[key] = e
	s.mu.Unlock()
	blocked, known := e.b.InputBlocked()
	if !known {
		blocked = t.InputBlocked
	}
	return e.url, blocked, true
}

// open starts a bridge for screen t on nodeID and returns its URL. A screen
// that has a bridge keeps it, and open returns its URL.
func (s *screenShareBridges) open(c Client, nodeID string, t api.ScreenTarget) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("the TUI is quitting")
	}
	key := screenShareKey{nodeID, t.Kind, t.ID}
	if e, ok := s.bridges[key]; ok {
		return e.url, nil
	}
	ic, ok := inlineCallerOf(c)
	if !ok {
		return "", screenview.ErrNoInlineCall
	}
	b := s.newBridge(screenview.BoundedInlineBy(ic, screenShareCallBounds()), nodeID, t, screenview.LinkOf(c, nodeID))
	// Start only listens on a loopback port, so it is quick under the lock.
	url, err := b.Start()
	if err != nil {
		_ = b.Close()
		return "", err
	}
	s.bridges[key] = screenShareEntry{b: b, url: url, t: t}
	return url, nil
}

// clientFor returns the client for the screens of nodeID: the connection to
// the node on this machine's socket when nodeID is that node, else c once its
// link to nodeID is direct (see screenview.WaitDirect). It blocks, so never
// call it on the event goroutine.
func (s *screenShareBridges) clientFor(c Client, nodeID string) (Client, error) {
	if lc := s.localFor(nodeID); lc != nil {
		return lc, nil
	}
	if err := screenview.WaitDirect(c, nodeID, screenShareDirectWait); err != nil {
		return nil, err
	}
	return c, nil
}

// localFor returns the connection to the node on this machine's socket when
// that node is nodeID, else nil. Once the local id is known, another node
// needs no dial. The connection stays open, with its screen notifications
// passed to deliver, only for that node, and until close.
func (s *screenShareBridges) localFor(nodeID string) Client {
	if s.dialLocal == nil || nodeID == "" {
		return nil
	}
	s.lmu.Lock()
	defer s.lmu.Unlock()
	if id, _ := s.localState(); id != "" && id != nodeID {
		return nil
	}
	if s.local != nil {
		return s.local
	}
	c, id := s.identifyLocal()
	if c == nil {
		return nil
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if id != nodeID || closed {
		_ = c.Close()
		return nil
	}
	s.local, s.localDone = c, make(chan struct{})
	go s.pumpLocal(c.Events(), s.localDone)
	return c
}

// learnLocal learns the id of the node on this machine's socket, so the
// event goroutine can tell that node from the others. It closes the
// connection it dials. It blocks, so run it off the event goroutine.
func (s *screenShareBridges) learnLocal() {
	if s.dialLocal == nil {
		return
	}
	s.lmu.Lock()
	defer s.lmu.Unlock()
	if id, _ := s.localState(); id != "" || s.local != nil {
		return
	}
	if c, _ := s.identifyLocal(); c != nil {
		_ = c.Close()
	}
}

// identifyLocal dials the socket and asks the node its id, and records the
// result. It returns the connection, or nil on a failure. The caller holds
// lmu.
func (s *screenShareBridges) identifyLocal() (Client, string) {
	c, err := s.dialLocal()
	var id string
	if err == nil {
		id, err = util.CallWithin(context.Background(), screenShareIdentifyWait, func(context.Context) (string, error) {
			var res api.IdentifyResult
			err := c.Call(api.MethodNodeIdentify, nil, &res)
			return res.ID, err
		})
		if err == nil && id == "" {
			err = errors.New("the node on this machine's socket has no id")
		}
		if err != nil {
			_ = c.Close()
			c = nil
		}
	}
	s.imu.Lock()
	s.localErr = screenview.LocalFailure(err)
	if err == nil {
		s.localID = id
	}
	s.imu.Unlock()
	return c, id
}

// localState is the local node's id once known, and why the socket failed.
// It does not block.
func (s *screenShareBridges) localState() (id string, err error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	return s.localID, s.localErr
}

// refusal is the error an open of nodeID through client c is known to end
// with, else nil: the local node's id is known and is not nodeID, and c has
// no link to the node, or screenview.KnownNoDirect. While the local id is
// unknown any node may be local, and the open tries the socket again. It
// does not block, so the event goroutine calls it.
func (s *screenShareBridges) refusal(c any, nodeID string) error {
	if s.dialLocal != nil {
		if id, _ := s.localState(); id == "" || id == nodeID {
			return nil
		}
	}
	if !screenview.Linked(c, nodeID) {
		return &screenview.NotConnectedError{}
	}
	return screenview.KnownNoDirect(c, nodeID)
}

// waitsForDirect reports whether an open of nodeID through client c can wait
// for a direct link: the link is not direct, the client does not already know
// that no direct link will come, and the node is not known to be the one on
// this machine's socket. With the local id unknown, the node may still be
// local; the open's result then replaces the flash at once. It does not block.
func (s *screenShareBridges) waitsForDirect(c any, nodeID string) bool {
	if screenview.Direct(c, nodeID) || screenview.KnownNoDirect(c, nodeID) != nil {
		return false
	}
	if s.dialLocal != nil {
		id, _ := s.localState()
		return id != nodeID
	}
	return true
}

// pumpLocal passes the screen notifications of the local connection to their
// bridges until done closes. The connection has no other use in the TUI, so
// the rest are dropped.
func (s *screenShareBridges) pumpLocal(events <-chan api.Notification, done <-chan struct{}) {
	for {
		select {
		case n, ok := <-events:
			if !ok {
				return
			}
			s.deliver(n)
		case <-done:
			return
		}
	}
}

func (s *screenShareBridges) all() []screenShareBridge {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]screenShareBridge, 0, len(s.bridges))
	for _, e := range s.bridges {
		out = append(out, e.b)
	}
	return out
}

// deliver hands n to the bridge that owns its stream. It reports true for
// every screen notification, so that none enters the TUI's event queue: the
// TUI has no use for them, and frames would fill the queue. The stream id is
// decoded once here; Bridge.DeliverStream never blocks, and only the owning
// bridge decodes the rest. So it runs under the lock.
func (s *screenShareBridges) deliver(n api.Notification) bool {
	if !api.IsScreenMethod(n.Method) {
		return false
	}
	stream := api.ScreenStreamID(n)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.bridges {
		if e.b.DeliverStream(stream, n) {
			break
		}
	}
	return true
}

// linksChanged has each bridge re-read its link. It does not block.
func (s *screenShareBridges) linksChanged() {
	if s == nil {
		return
	}
	for _, b := range s.all() {
		b.LinkChanged()
	}
}

// close ends every bridge; open fails after it. Bridge.Close calls screen.close
// through the client, so never call close on the goroutine that reads the
// client's events.
func (s *screenShareBridges) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	bs := make([]screenShareBridge, 0, len(s.bridges))
	for _, e := range s.bridges {
		bs = append(bs, e.b)
	}
	clear(s.bridges)
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, b := range bs {
		wg.Go(func() { _ = b.Close() })
	}
	wg.Wait()
	// The bridges call screen.close through the local connection, so it
	// closes after them.
	s.lmu.Lock()
	if s.local != nil {
		close(s.localDone)
		_ = s.local.Close()
		s.local = nil
	}
	s.lmu.Unlock()
}

// closeWithin runs close for at most d.
func (s *screenShareBridges) closeWithin(d time.Duration) {
	_, _ = util.CallWithin(context.Background(), d, func(context.Context) (struct{}, error) {
		s.close()
		return struct{}{}, nil
	})
}

// screenShareOpenedMsg is the result of the node screen command.
type screenShareOpenedMsg struct {
	url        string
	openFailed bool   // the browser did not open
	started    bool   // a new bridge started
	blocked    bool   // the target's touch and keyboard input is blocked
	none       string // the flash for a node with no ready target
	// gone names the targets of bridges closed because the targets are no
	// longer ready; opened names the target opened in their place.
	gone   []string
	opened string
	// choices are the ready targets of kind on node, for the user to pick
	// from when there are several.
	choices []api.ScreenTarget
	node    api.NodeInfo
	kind    string
	err     error
	// label names the node; localErr is why this machine's socket failed,
	// for a failed wait.
	label    string
	localErr error
}

type screenShareTickMsg struct{}

func screenShareTick() tea.Cmd {
	return tea.Tick(screenview.LinkRecheck, func(time.Time) tea.Msg { return screenShareTickMsg{} })
}

// noReadyScreen is the flash for node label with no ready target of kind.
func noReadyScreen(kind, label string) string {
	return "no " + api.ScreenReadyNoun(kind) + " on " + label
}

// resolveKind picks the screen kind to open on a node that advertises the
// kinds advertised. A named kind is used as given, and it must be a known
// kind that the node advertises. With no kind named, a node with one kind
// gets it, and a node with several returns them as choices for a picker.
func resolveKind(named string, advertised []string) (kind string, choices []string, err error) {
	switch {
	case named != "":
		if err := api.CheckScreenKind(named); err != nil {
			return "", nil, err
		}
		if !slices.Contains(advertised, named) {
			return "", nil, fmt.Errorf("the node has no %s screens", named)
		}
		return named, nil, nil
	case len(advertised) == 1:
		return advertised[0], nil, nil
	case len(advertised) == 0:
		return "", nil, errors.New("the node has no screens")
	}
	return "", slices.Clone(advertised), nil
}

// openContextScreen opens the screen of the node in context, if it serves
// screens. ok is false when it does not. A node with several kinds opens a
// picker of its kinds.
func openContextScreen(c *ctx) (cmd tea.Cmd, ok bool) {
	n, ok := c.m.screenNode()
	if !ok {
		return nil, false
	}
	kind, choices, err := resolveKind("", n.Capabilities.Screen)
	switch {
	case err != nil:
		c.setFlash("screen failed: " + err.Error())
		return nil, true
	}
	if err := c.m.screenShares.refusal(c.m.client, n.ID); err != nil {
		c.setFlash(screenShareErrFlash(err, n.DisplayName(), nil))
		return nil, true
	}
	switch {
	case kind != "":
		return openScreenShare(c, n, kind, nil), true
	}
	c.openPopup(screenKindPicker(n, choices))
	return nil, true
}

// openScreenShare opens a screen of kind on node n in the browser: want when
// it is set, else the one ready screen of kind. Several ready screens come
// back as choices for a picker, and none opens until the user picks. Calls to
// the node run in the returned command: over the local socket for the node on
// this machine, else after its link is direct.
func openScreenShare(c *ctx, n api.NodeInfo, kind string, want *api.ScreenTarget) tea.Cmd {
	nodeID, label := n.ID, n.DisplayName()
	m := c.m
	client, shares := m.client, m.screenShares
	if err := shares.refusal(client, nodeID); err != nil {
		c.setFlash(screenShareErrFlash(err, label, nil))
		return nil
	}
	if shares.waitsForDirect(client, nodeID) {
		c.setFlash("screen: waiting for a direct link to " + label + "…")
	}
	m.shareOpens++
	return func() tea.Msg {
		cl, err := shares.clientFor(client, nodeID)
		if err != nil {
			_, localErr := shares.localState()
			return screenShareOpenedMsg{err: err, label: label, localErr: localErr}
		}
		list := func(probe bool) (api.ScreenListResult, error) {
			var res api.ScreenListResult
			err := screenview.BoundedBy(cl, screenShareCallBounds()).Call(api.MethodScreenList, api.ScreenListParams{NodeID: nodeID, Kind: kind, ProbeInput: probe}, &res)
			return res, err
		}
		// A kept bridge knows its own input state, so only a new bridge
		// needs the slow input probe.
		probed := !shares.has(nodeID, kind)
		if want != nil {
			probed = !shares.hasScreen(nodeID, *want)
		}
		res, err := list(probed)
		if err != nil {
			return screenShareOpenedMsg{err: err, label: label}
		}
		gone := shares.drop(nodeID, kind, res.Targets)
		var ready []api.ScreenTarget
		for _, t := range res.Targets {
			if t.Ready() && (want == nil || t.ID == want.ID) {
				ready = append(ready, t)
			}
		}
		if want != nil && len(ready) == 0 {
			// The chosen screen stopped: say so, and open no other.
			gone = slices.DeleteFunc(gone, func(t api.ScreenTarget) bool { return t.ID == want.ID })
			return screenShareOpenedMsg{none: want.DisplayName() + " is no longer ready", gone: targetNames(gone)}
		}
		goneName := targetNames(gone)
		switch len(ready) {
		case 0:
			return screenShareOpenedMsg{none: noReadyScreen(kind, label), gone: goneName}
		case 1:
		default:
			return screenShareOpenedMsg{choices: ready, node: n, kind: kind, gone: goneName}
		}
		t := ready[0]
		msg := screenShareOpenedMsg{gone: goneName}
		if len(gone) > 0 {
			msg.opened = t.DisplayName()
		}
		if url, blocked, ok := shares.reuse(nodeID, t); ok {
			msg.url, msg.blocked, msg.openFailed = url, blocked, screenShareOpenURL(url) != nil
			return msg
		}
		if !probed {
			if res, err = list(true); err != nil {
				return screenShareOpenedMsg{err: err, label: label, gone: goneName}
			}
			i := slices.IndexFunc(res.Targets, func(x api.ScreenTarget) bool { return x.ID == t.ID && x.Ready() })
			if i < 0 {
				return screenShareOpenedMsg{none: t.DisplayName() + " is no longer ready", gone: goneName}
			}
			t = res.Targets[i]
		}
		url, err := shares.open(cl, nodeID, t)
		if err != nil {
			return screenShareOpenedMsg{err: err, label: label, gone: goneName}
		}
		msg.url, msg.started, msg.blocked, msg.openFailed = url, true, t.InputBlocked, screenShareOpenURL(url) != nil
		return msg
	}
}

// screenShareErrFlash is the flash for err, an open of the node label that
// failed, with why this machine's socket failed when localErr is set.
func screenShareErrFlash(err error, label string, localErr error) string {
	var flash string
	var nc *screenview.NotConnectedError
	if kind, ok := api.ScreenUnsupportedKind(err); ok && label != "" {
		return api.ScreenUnsupportedText(kind, label)
	}
	switch {
	case api.IsScreenNeedsDirect(err):
		flash = screenShareNeedsDirectFlash
		if r := screenview.NeedsDirectReason(err); r != "" {
			flash += ": " + r
		}
	case errors.As(err, &nc) && label != "":
		flash = "screen failed: " + label + " is not connected"
		if nc.Reason != "" {
			flash += ": " + nc.Reason
		}
	default:
		return "screen failed: " + err.Error()
	}
	if localErr != nil {
		flash += " (local socket: " + localErr.Error() + ")"
	}
	return flash
}

// targetNames names ts in a flash.
func targetNames(ts []api.ScreenTarget) []string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.DisplayName()
	}
	return names
}

// screenKindPicker asks which screen kind of node n to open.
func screenKindPicker(n api.NodeInfo, kinds []string) choicePicker {
	return newChoicePicker(screenKindPickerID, "Open which screen of "+n.DisplayName()+"?", kinds, func(c *ctx, i int) tea.Cmd {
		return openScreenShare(c, n, kinds[i], nil)
	})
}

// screenTargetPicker asks which of targets, the ready screens of kind on node
// n, to open.
func screenTargetPicker(n api.NodeInfo, kind string, targets []api.ScreenTarget) choicePicker {
	title := "Open which " + api.ScreenReadyNoun(kind) + " on " + n.DisplayName() + "?"
	return newChoicePicker(screenTargetPickerID, title, screenTargetLabels(targets), func(c *ctx, i int) tea.Cmd {
		return openScreenShare(c, n, kind, &targets[i])
	})
}

// screenTargetLabels names each of ts for a picker row: its name, with its
// runtime where two names are equal, or its id where the runtime does not
// tell them apart.
func screenTargetLabels(ts []api.ScreenTarget) []string {
	count := func(key func(api.ScreenTarget) string, t api.ScreenTarget) int {
		n := 0
		for _, x := range ts {
			if key(x) == key(t) {
				n++
			}
		}
		return n
	}
	name := api.ScreenTarget.DisplayName
	nameRuntime := func(t api.ScreenTarget) string { return t.DisplayName() + "\x00" + t.Runtime }
	labels := make([]string, len(ts))
	for i, t := range ts {
		switch {
		case count(name, t) == 1 || t.Name == "":
			labels[i] = name(t)
		case t.Runtime != "" && count(nameRuntime, t) == 1:
			labels[i] = t.Name + " (" + t.Runtime + ")"
		default:
			labels[i] = t.Name + " (" + t.ID + ")"
		}
	}
	return labels
}

const (
	screenKindPickerID   = "screen-kind"
	screenTargetPickerID = "screen-target"
)

// noLongerReady says that the targets named in gone are no longer ready.
func noLongerReady(gone []string) string {
	if len(gone) > 1 {
		return strings.Join(gone, ", ") + " are no longer ready"
	}
	return strings.Join(gone, "") + " is no longer ready"
}

func (m model) updateScreenShare(msg tea.Msg) (model, tea.Cmd) {
	switch msg := msg.(type) {
	case screenShareOpenedMsg:
		var gone string
		if len(msg.gone) > 0 {
			gone = " (" + noLongerReady(msg.gone)
			if msg.opened != "" {
				gone += "; opened " + msg.opened
			}
			gone += ")"
		}
		switch {
		case len(msg.choices) > 0:
			m.flash = ""
			if len(msg.gone) > 0 {
				m.flash = noLongerReady(msg.gone)
			}
			p := screenTargetPicker(msg.node, msg.kind, msg.choices)
			// A newer result replaces an open screen picker, so two quick
			// runs of the command never stack two.
			if f := m.popups.front(); f != nil && f.id() == screenTargetPickerID {
				m.popups = m.popups.replaceFront(p)
				return m, nil
			}
			c := &ctx{m: &m}
			c.openPopup(p)
			return m, m.apply(c)
		case msg.err != nil:
			m.flash = screenShareErrFlash(msg.err, msg.label, msg.localErr) + gone
		case msg.none != "":
			m.flash = msg.none + gone
		default:
			m.flash = "screen: " + msg.url + gone
			if msg.blocked {
				m.flash += " (touch input blocked, see viewer)"
			}
			if msg.openFailed {
				m.flash += " (open it in a browser)"
			}
			if msg.started && !m.shareTicking {
				m.shareTicking = true
				return m, screenShareTick()
			}
		}
	case screenShareTickMsg:
		m.screenShares.linksChanged()
		return m, screenShareTick()
	}
	return m, nil
}
