package sim

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// ensureTimeout bounds Connector.Ensure when the caller's context has no
// deadline.
const ensureTimeout = 90 * time.Second

// lease is one holder's claim on a device. A stream lease also marks the
// device as streaming.
type lease struct {
	owner  any
	stream bool
	s      Stream // set once the stream is open; guarded by Manager.mu
	gone   bool   // the lease was ended; guarded by Manager.mu
}

// Manager lists the devices of its connectors, routes each device id to the
// connector that lists it, takes leases on devices and stops the server of a
// device that has had no lease for the idle duration.
//
// An owner is compared with ==, so it must be comparable (a string, a pointer
// or a struct of such); an uncomparable value panics in Stop and Release.
//
// The idle stop calls Connector.Stop while holding the manager lock. That
// blocks every other Manager call while the server stops, and it is
// deliberate: it prevents a new lease from getting a server that is being
// stopped underneath it.
type Manager struct {
	conns []Connector // ordered by platform
	idle  time.Duration
	log   *slog.Logger

	mu      sync.Mutex
	devices map[string]Connector // device id -> connector, learned from List
	leases  map[string][]*lease
	timers  map[string]*time.Timer
	closed  bool
	done    chan struct{}
	wg      sync.WaitGroup
}

// NewManager returns a Manager over conns, the active connector of each
// platform. Of two with the same platform the first is used; the other is
// logged and closed. A device with no lease for idle gets its server stopped.
func NewManager(conns []Connector, idle time.Duration, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	byPlatform := map[string]Connector{}
	for _, c := range conns {
		if kept, ok := byPlatform[c.Platform()]; ok {
			log.Warn("sim: second connector for a platform; closing it", "platform", c.Platform(), "connector", c.Name(), "kept", kept.Name())
			c.Close()
			continue
		}
		byPlatform[c.Platform()] = c
	}
	ordered := make([]Connector, 0, len(byPlatform))
	for _, p := range slices.Sorted(maps.Keys(byPlatform)) {
		ordered = append(ordered, byPlatform[p])
	}
	return &Manager{
		conns: ordered, idle: idle, log: log,
		devices: map[string]Connector{},
		leases:  map[string][]*lease{},
		timers:  map[string]*time.Timer{},
		done:    make(chan struct{}),
	}
}

// list returns the devices of every connector, by platform, with Platform and
// Connector set, and records which connector serves each. A connector whose
// List fails is logged and skipped; list fails only when every connector
// fails. A device id that an earlier connector already lists belongs to that
// connector: the later one's device is logged and skipped. So is one whose
// recorded connector is earlier and failed to list this time. A recorded
// device that its connector, listing fine, no longer returns is forgotten,
// unless it has a lease: the idle stop of its server needs the connector.
func (m *Manager) list(ctx context.Context) ([]api.ScreenTarget, []Connector, []error, error) {
	devs := []api.ScreenTarget{}
	var owners []Connector
	var errs []error
	failed := map[Connector]bool{}
	seen := map[string]Connector{}
	m.mu.Lock()
	known := maps.Clone(m.devices)
	m.mu.Unlock()
	for _, c := range m.conns {
		ds, err := c.List(ctx)
		if err != nil {
			m.log.Warn("sim: list failed; skipping the connector", "platform", c.Platform(), "connector", c.Name(), "err", err)
			errs = append(errs, fmt.Errorf("%s/%s: %w", c.Platform(), c.Name(), err))
			failed[c] = true
			continue
		}
		for _, d := range ds {
			owner := seen[d.ID]
			if owner == nil && failed[known[d.ID]] {
				owner = known[d.ID]
			}
			if owner != nil && owner != c {
				m.log.Warn("sim: device id listed by two connectors; skipping the later", "device", d.ID,
					"platform", c.Platform(), "connector", c.Name(),
					"owner_platform", owner.Platform(), "owner_connector", owner.Name())
				continue
			}
			seen[d.ID] = c
			d.Kind, d.Platform, d.Connector = api.ScreenKindSimulator, c.Platform(), c.Name()
			devs = append(devs, d)
			owners = append(owners, c)
		}
	}
	if len(m.conns) > 0 && len(errs) == len(m.conns) {
		return nil, nil, nil, errors.Join(errs...)
	}
	m.mu.Lock()
	for id, c := range m.devices {
		if seen[id] == nil && !failed[c] && len(m.leases[id]) == 0 {
			delete(m.devices, id)
		}
	}
	maps.Copy(m.devices, seen)
	m.mu.Unlock()
	return devs, owners, errs, nil
}

// List returns the devices of every connector, marking those with an open
// stream.
func (m *Manager) List(ctx context.Context) ([]api.ScreenTarget, error) {
	devs, _, _, err := m.list(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range devs {
		for _, l := range m.leases[devs[i].ID] {
			if l.stream {
				devs[i].Streaming = true
			}
		}
	}
	return devs, nil
}

// find returns the device id and the connector that lists it. When no
// connector lists id and some failed to list, the ErrUnknownDevice error
// names them: the device may be theirs.
func (m *Manager) find(ctx context.Context, id string) (api.ScreenTarget, Connector, error) {
	devs, owners, failed, err := m.list(ctx)
	if err != nil {
		return api.ScreenTarget{}, nil, err
	}
	for i, d := range devs {
		if d.ID == id {
			return d, owners[i], nil
		}
	}
	if len(failed) > 0 {
		why := make([]string, len(failed))
		for i, e := range failed {
			why[i] = e.Error()
		}
		return api.ScreenTarget{}, nil, fmt.Errorf("%w: %s; failed to list: %s", ErrUnknownDevice, id, strings.Join(why, "; "))
	}
	return api.ScreenTarget{}, nil, ErrUnknownDevice
}

// Start boots the device if needed, makes sure its server runs and adds a
// lease for owner. For a device that is starting, the connector's Boot waits
// for the boot to finish.
func (m *Manager) Start(ctx context.Context, id string, owner any) (api.ScreenTarget, error) {
	d, c, err := m.find(ctx, id)
	if err != nil {
		return api.ScreenTarget{}, err
	}
	if d.State != api.ScreenStateOn {
		if d, err = m.boot(ctx, c, id); err != nil {
			return api.ScreenTarget{}, err
		}
	}
	l, err := m.acquire(id, owner, false)
	if err != nil {
		return api.ScreenTarget{}, err
	}
	if err := m.ensure(ctx, c, id); err != nil {
		m.abandon(c, id, l, true)
		return api.ScreenTarget{}, err
	}
	return d, nil
}

// Open makes sure the server runs, opens a stream and adds a lease for owner
// that ends when the stream ends. It fails with ErrNotBooted, before it starts
// a server, for a device that is not booted. The caller consumes the stream's
// frames; the manager only watches Stream.Done, so it never takes frames from
// the caller.
func (m *Manager) Open(ctx context.Context, id string, owner any, queue int) (Stream, error) {
	d, c, err := m.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.State != api.ScreenStateOn {
		return nil, fmt.Errorf("%w: %s", ErrNotBooted, id)
	}
	l, err := m.acquire(id, owner, true)
	if err != nil {
		return nil, err
	}
	if err := m.ensure(ctx, c, id); err != nil {
		m.abandon(c, id, l, true)
		return nil, err
	}
	s, err := c.Open(ctx, id, queue)
	if err != nil {
		m.abandon(c, id, l, false)
		return nil, err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		s.Close()
		return nil, errors.New("sim: manager closed")
	}
	if l.gone {
		// Stop or Release ended the lease while Open was in flight.
		m.mu.Unlock()
		s.Close()
		return nil, errors.New("sim: stream stopped while opening")
	}
	l.s = s
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		select {
		case <-s.Done():
		case <-m.done:
			return
		}
		m.remove(id, func(x *lease) bool { return x == l })
	}()
	return s, nil
}

// ensure calls c.Ensure under a deadline. The caller must call abandon with
// stopServer set when it fails.
// boot boots the device through c, bounded by ensureTimeout when ctx has no
// deadline, and returns the device as listed afterwards. It fails unless the
// device is then on.
func (m *Manager) boot(ctx context.Context, c Connector, id string) (api.ScreenTarget, error) {
	bctx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		bctx, cancel = context.WithTimeout(ctx, ensureTimeout)
		defer cancel()
	}
	berr := c.Boot(bctx, id)
	// A concurrent Start may have booted it first, so a failed Boot is
	// checked against the state too.
	d, _, err := m.find(ctx, id)
	switch {
	case err == nil && d.State == api.ScreenStateOn:
		return d, nil
	case berr != nil:
		return api.ScreenTarget{}, fmt.Errorf("sim: boot %s: %w", id, berr)
	case err != nil:
		return api.ScreenTarget{}, err
	}
	return api.ScreenTarget{}, fmt.Errorf("sim: boot %s: device is %s", id, d.State)
}

func (m *Manager) ensure(ctx context.Context, c Connector, id string) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ensureTimeout)
		defer cancel()
	}
	return c.Ensure(ctx, id)
}

// abandon removes a lease after a failed start. With stopServer it also stops
// the server unless another lease uses it: Ensure may have started a server
// that nobody owns. A failure after Ensure succeeded leaves a healthy, possibly
// shared, server alone, and the idle timer covers it.
func (m *Manager) abandon(c Connector, id string, l *lease, stopServer bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removeLocked(id, func(x *lease) bool { return x == l }, !stopServer)
	if stopServer && len(m.leases[id]) == 0 && !m.closed {
		c.Stop(id)
	}
}

func (m *Manager) acquire(id string, owner any, stream bool) (*lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("sim: manager closed")
	}
	l := &lease{owner: owner, stream: stream}
	m.leases[id] = append(m.leases[id], l)
	if t := m.timers[id]; t != nil {
		t.Stop()
		delete(m.timers, id)
	}
	return l, nil
}

func (m *Manager) remove(id string, match func(*lease) bool) []Stream {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeLocked(id, match, true)
}

// removeLocked drops the matching leases of id and returns their streams,
// which the caller closes outside the lock. When no lease remains and arm is
// set, it starts the idle timer.
func (m *Manager) removeLocked(id string, match func(*lease) bool, arm bool) []Stream {
	ls := m.leases[id]
	kept := ls[:0:0]
	var streams []Stream
	for _, l := range ls {
		if !match(l) {
			kept = append(kept, l)
			continue
		}
		l.gone = true
		if l.s != nil {
			streams = append(streams, l.s)
		}
	}
	if len(kept) == len(ls) {
		return nil
	}
	if len(kept) > 0 {
		m.leases[id] = kept
		return streams
	}
	delete(m.leases, id)
	if arm && !m.closed {
		m.armLocked(id)
	}
	return streams
}

func (m *Manager) armLocked(id string) {
	if t := m.timers[id]; t != nil {
		t.Stop()
	}
	c := m.devices[id]
	if c == nil {
		m.log.Warn("sim: no connector for device; no idle stop", "device", id)
		return
	}
	var t *time.Timer
	t = time.AfterFunc(m.idle, func() {
		// Stop runs under the lock so a lease taken meanwhile cannot have its
		// server stopped underneath it.
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || m.timers[id] != t || len(m.leases[id]) > 0 {
			return
		}
		delete(m.timers, id)
		m.log.Info("sim: stopping idle server", "platform", c.Platform(), "device", id)
		c.Stop(id)
	})
	m.timers[id] = t
}

// Stop ends owner's leases on id and closes the streams it opened there.
func (m *Manager) Stop(id string, owner any) {
	for _, s := range m.remove(id, func(l *lease) bool { return l.owner == owner }) {
		s.Close()
	}
}

// Release ends every lease of owner.
func (m *Manager) Release(owner any) {
	m.mu.Lock()
	ids := make([]string, 0, len(m.leases))
	for u := range m.leases {
		ids = append(ids, u)
	}
	m.mu.Unlock()
	for _, u := range ids {
		m.Stop(u, owner)
	}
}

// connector returns the connector of id by the last List, and lists only for
// a device it has not seen.
func (m *Manager) connector(ctx context.Context, id string) (Connector, error) {
	m.mu.Lock()
	c := m.devices[id]
	m.mu.Unlock()
	if c != nil {
		return c, nil
	}
	_, c, err := m.find(ctx, id)
	return c, err
}

// Screenshot returns a PNG of the device screen. It routes as InputBlocked
// does.
func (m *Manager) Screenshot(ctx context.Context, id string) ([]byte, error) {
	c, err := m.connector(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.Screenshot(ctx, id)
}

// InputBlocked reports whether the touch and keyboard input of a booted device
// is blocked, and the connector's reason. It routes by the last List, and
// lists only for a device it has not seen. An error means the state is
// unknown.
func (m *Manager) InputBlocked(ctx context.Context, id string) (InputState, error) {
	c, err := m.connector(ctx, id)
	if err != nil {
		return InputState{}, err
	}
	return c.InputBlocked(ctx, id)
}

// Close cancels idle timers and lease watchers, then closes the connectors,
// which stop their servers. It does not close streams: their holders own them.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.done)
	for u, t := range m.timers {
		t.Stop()
		delete(m.timers, u)
	}
	m.mu.Unlock()
	m.wg.Wait()
	for _, c := range m.conns {
		c.Close()
	}
}
