// Package tailnet identifies tailnet peers through the local tailscaled.
package tailnet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

// Daemon is the subset of the tailscaled local API used here.
type Daemon interface {
	WhoIs(ctx context.Context, remoteAddr string) (*apitype.WhoIsResponse, error)
	Status(ctx context.Context) (*ipnstate.Status, error)
	// StatusWithoutPeers is Status without the peer list.
	StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error)
}

// Bus is a subscription to tailscaled's notification stream.
type Bus interface {
	Next() (ipn.Notify, error)
	Close() error
}

// Watcher subscribes to tailscaled's notification stream.
type Watcher interface {
	WatchIPNBus(ctx context.Context, mask ipn.NotifyWatchOpt) (Bus, error)
}

type localDaemon struct{ local.Client }

func (l *localDaemon) WatchIPNBus(ctx context.Context, mask ipn.NotifyWatchOpt) (Bus, error) {
	return l.Client.WatchIPNBus(ctx, mask)
}

// Local returns a Daemon backed by the system tailscaled. It is also a
// Watcher.
func Local() Daemon { return &localDaemon{} }

// ErrUserspace reports a tailscaled in userspace-networking mode: it has no
// network interface, so this process cannot dial tailnet addresses.
var ErrUserspace = errors.New("tailscale runs in userspace-networking mode")

// Watch calls onChange when tailscaled reports a new backend state or a new
// name or addresses for this node, and on each (re)connect to it, until ctx
// ends. up tells whether tailscaled is Running; a stream that ends reports
// false. A lost or absent tailscaled is retried with backoff from
// watchRetryBase to watchRetryMax.
func Watch(ctx context.Context, w Watcher, onChange func(up bool), log *slog.Logger) {
	wait := backoff.New(watchRetryBase, watchRetryMax)
	logged := false
	mask := ipn.NotifyInitialState | ipn.NotifyRateLimit
	for ctx.Err() == nil {
		delay := watchRetryBase
		bus, err := w.WatchIPNBus(ctx, mask)
		if err != nil && mask&ipn.NotifyRateLimit != 0 && isBadRequest(err) {
			// tailscaled 1.107 and later reject NotifyRateLimit: they no
			// longer send the netmap updates it limited.
			mask &^= ipn.NotifyRateLimit
			continue
		}
		if err == nil {
			wait.Restart()
			logged = false
			var state, self *string
			for {
				n, err := bus.Next()
				if err != nil {
					break
				}
				changed := false
				if n.State != nil {
					changed = swapIfNew(&state, n.State.String()) || changed
				}
				if n.NetMap != nil {
					changed = swapIfNew(&self, fmt.Sprint(n.NetMap.SelfName(), n.NetMap.GetAddresses().AsSlice())) || changed
				}
				if changed {
					onChange(state != nil && *state == ipn.Running.String())
				}
			}
			_ = bus.Close()
			// The state may have changed while disconnected.
			onChange(false)
		} else {
			delay = wait.Next()
			if !logged && ctx.Err() == nil {
				log.Warn("tailscaled unreachable; retrying", "err", err)
				logged = true
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// isBadRequest reports a 400 from the local API. The client returns only the
// status line, so the reason is not known.
func isBadRequest(err error) bool {
	return strings.HasPrefix(err.Error(), "400 ")
}

// swapIfNew stores v in *last and reports whether it differs from the value
// there; nil holds none yet.
func swapIfNew(last **string, v string) bool {
	if *last != nil && **last == v {
		return false
	}
	*last = &v
	return true
}

// watchRetryBase and watchRetryMax bound the wait between tailscaled
// connection attempts. Vars so tests can shrink them.
var (
	watchRetryBase = time.Second
	watchRetryMax  = 30 * time.Second
)

const (
	peerRetryWindow   = 500 * time.Millisecond
	peerRetryInterval = 50 * time.Millisecond
)

// PeerIdentity returns the stable tailnet node id of remoteAddr ("ip:port"),
// "" when it is not a tailnet peer or tailscaled names no node. In
// userspace-networking mode tailscaled forwards a connection from loopback and
// registers it just after it connects, so not-found is retried briefly for a
// loopback remoteAddr. Other sources and other errors fail fast.
func PeerIdentity(ctx context.Context, d Daemon, remoteAddr string) (string, error) {
	res, err := whoIs(ctx, d, remoteAddr)
	if err != nil || res == nil || res.Node == nil {
		return "", err
	}
	return string(res.Node.StableID), nil
}

// whoIs looks remoteAddr up with PeerIdentity's retry, returning nil for not
// found.
func whoIs(ctx context.Context, d Daemon, remoteAddr string) (*apitype.WhoIsResponse, error) {
	deadline := time.Now()
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil && ap.Addr().Unmap().IsLoopback() {
		deadline = deadline.Add(peerRetryWindow)
	}
	for {
		res, err := d.WhoIs(ctx, remoteAddr)
		if err == nil {
			if res == nil {
				res = &apitype.WhoIsResponse{}
			}
			return res, nil
		}
		if !errors.Is(err, local.ErrPeerNotFound) {
			return nil, err
		}
		if !time.Now().Add(peerRetryInterval).Before(deadline) {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(peerRetryInterval):
		}
	}
}

// DialAddr returns the tailnet IP to dial for host when tailscaled is running
// and host is a tailnet peer. host is an IP or a MagicDNS name; names are
// resolved against the tailnet's peer list, not system DNS, so callers must
// dial the returned IP (see PinnedClient) rather than host. It is a
// single-shot dial-time gate: no retry. ErrUserspace means tailscaled has no
// network interface; any other error means host is not dialable now.
func DialAddr(ctx context.Context, d Daemon, host string) (netip.Addr, error) {
	return NewDialChecker(d).DialAddr(ctx, host)
}

// DialChecker is DialAddr for the endpoints of one dial attempt: it asks
// tailscaled for its status once, without the peer list until a MagicDNS
// name needs it.
type DialChecker struct {
	d     Daemon
	st    *ipnstate.Status
	peers bool // st has the peer list
}

// NewDialChecker returns a DialChecker on d.
func NewDialChecker(d Daemon) *DialChecker { return &DialChecker{d: d} }

// status returns tailscaled's status, with the peer list when peers is set.
// A failed fetch is not kept: the next call asks again.
func (c *DialChecker) status(ctx context.Context, peers bool) (*ipnstate.Status, error) {
	if c.st != nil && (c.peers || !peers) {
		return c.st, nil
	}
	fetch := c.d.StatusWithoutPeers
	if peers {
		fetch = c.d.Status
	}
	st, err := fetch(ctx)
	if err == nil && st != nil {
		c.st, c.peers = st, peers
	}
	return st, err
}

// DialAddr is DialAddr against c's status.
func (c *DialChecker) DialAddr(ctx context.Context, host string) (netip.Addr, error) {
	ip, ipErr := netip.ParseAddr(host)
	st, err := c.status(ctx, ipErr != nil)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("the local tailscaled is unreachable: %w", err)
	}
	if st == nil {
		return netip.Addr{}, errors.New("the local tailscaled is unreachable")
	}
	if st.BackendState != "Running" {
		return netip.Addr{}, fmt.Errorf("the local tailscaled is not running (state %s)", st.BackendState)
	}
	if !st.TUN {
		return netip.Addr{}, ErrUserspace
	}
	if ipErr != nil {
		var ok bool
		if ip, ok = peerIP(st, host); !ok {
			return netip.Addr{}, fmt.Errorf("%s is not a peer in this tailnet", host)
		}
	}
	if _, err := c.d.WhoIs(ctx, ip.String()); err != nil {
		return netip.Addr{}, fmt.Errorf("%s is not a peer in this tailnet: %w", host, err)
	}
	return ip, nil
}

// DirectDialTimeout bounds each direct endpoint's tailnet check, and a
// node's whole direct dial to a peer node.
const DirectDialTimeout = 3 * time.Second

// ErrNoEndpoint is DialEndpoints' error when no endpoint was a ws or wss URL.
var ErrNoEndpoint = errors.New("no ws or wss endpoint")

// DialEndpoints tries the direct endpoints eps in order. Each ws or wss URL
// with a host is checked with check, under DirectDialTimeout, for the tailnet
// IP to dial, and then dialed with dial; the first dial that succeeds ends
// it. Any other URL goes to skip, when set. A check that fails with
// ErrUserspace ends it with that error, as no endpoint can be dialed; any
// other failure moves on to the next endpoint, and the last one is returned.
// It stops once ctx ends.
func DialEndpoints(ctx context.Context, eps []string, check func(ctx context.Context, host string) (netip.Addr, error), dial func(raw string, ip netip.Addr) error, skip func(raw string)) error {
	err := ErrNoEndpoint
	for _, raw := range eps {
		host, ok := api.DirectEndpointHost(raw)
		if !ok {
			if skip != nil {
				skip(raw)
			}
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, DirectDialTimeout)
		ip, cerr := check(cctx, host)
		cancel()
		if errors.Is(cerr, ErrUserspace) {
			return cerr
		}
		if cerr != nil {
			err = cerr
			continue
		}
		if err = dial(raw, ip); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return err
}

// PinnedClient returns an http.Client without proxy or redirects whose
// connections all go to ip, keeping each URL's port. The URL host still
// names the request and TLS server, so a checked tailnet IP is what gets
// dialed even when system DNS would resolve the name elsewhere.
func PinnedClient(ip netip.Addr) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	var d net.Dialer
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		return d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// peerIP resolves name to a tailnet IP by the peers' and this node's DNS
// names: the full name, or the first label when name has none. A short name
// that several nodes share matches none.
func peerIP(st *ipnstate.Status, name string) (netip.Addr, bool) {
	name = strings.TrimSuffix(name, ".")
	short := !strings.Contains(name, ".")
	var found []netip.Addr
	check := func(p *ipnstate.PeerStatus) {
		if p == nil || len(p.TailscaleIPs) == 0 {
			return
		}
		dns := strings.TrimSuffix(p.DNSName, ".")
		if strings.EqualFold(dns, name) {
			found = append(found, p.TailscaleIPs[0])
		} else if label, _, _ := strings.Cut(dns, "."); short && strings.EqualFold(label, name) {
			found = append(found, p.TailscaleIPs[0])
		}
	}
	for _, p := range st.Peer {
		check(p)
	}
	check(st.Self)
	if len(found) != 1 {
		return netip.Addr{}, false
	}
	return found[0], true
}

// Advertised returns the direct endpoint URLs this node announces: advertise
// if set, else ws://<addr>/p2p for each listen address. Only hosts that are
// this node's tailnet IPs or DNS name are kept.
func Advertised(ctx context.Context, d Daemon, listen, advertise []string, log *slog.Logger) []string {
	cands := advertise
	if len(cands) == 0 {
		for _, l := range listen {
			cands = append(cands, "ws://"+l+"/p2p")
		}
	}
	if len(cands) == 0 {
		return nil
	}
	st, err := d.StatusWithoutPeers(ctx)
	if err != nil || st == nil || st.Self == nil {
		log.Warn("tailscaled unreachable; advertising no direct endpoints", "err", err)
		return nil
	}
	var out []string
	for _, c := range cands {
		u, err := url.Parse(c)
		if err != nil || u.Hostname() == "" {
			log.Warn("dropping invalid direct endpoint", "endpoint", c)
			continue
		}
		if !ownHost(st.Self, u.Hostname()) {
			log.Warn("dropping direct endpoint: host is not this node's tailnet address", "endpoint", c)
			continue
		}
		out = append(out, c)
	}
	return out
}

func ownHost(self *ipnstate.PeerStatus, host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		for _, a := range self.TailscaleIPs {
			if a == ip {
				return true
			}
		}
		return false
	}
	dns := strings.TrimSuffix(self.DNSName, ".")
	return dns != "" && strings.EqualFold(host, dns)
}
