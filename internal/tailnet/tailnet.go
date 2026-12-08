// Package tailnet identifies tailnet peers through the local tailscaled.
package tailnet

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
)

// Daemon is the subset of the tailscaled local API used here.
type Daemon interface {
	WhoIs(ctx context.Context, remoteAddr string) (*apitype.WhoIsResponse, error)
	Status(ctx context.Context) (*ipnstate.Status, error)
}

// Local returns a Daemon backed by the system tailscaled.
func Local() Daemon { return &local.Client{} }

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
// single-shot dial-time gate: no retry, and a daemon error reads as not
// dialable.
func DialAddr(ctx context.Context, d Daemon, host string) (netip.Addr, bool) {
	st, err := d.Status(ctx)
	if err != nil || st == nil || st.BackendState != "Running" {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		var ok bool
		if ip, ok = peerIP(st, host); !ok {
			return netip.Addr{}, false
		}
	}
	if _, err := d.WhoIs(ctx, ip.String()); err != nil {
		return netip.Addr{}, false
	}
	return ip, true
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

func peerIP(st *ipnstate.Status, name string) (netip.Addr, bool) {
	name = strings.TrimSuffix(name, ".")
	for _, p := range st.Peer {
		if p != nil && len(p.TailscaleIPs) > 0 && strings.EqualFold(strings.TrimSuffix(p.DNSName, "."), name) {
			return p.TailscaleIPs[0], true
		}
	}
	return netip.Addr{}, false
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
	st, err := d.Status(ctx)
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
