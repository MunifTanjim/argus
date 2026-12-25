package tui

import (
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
)

// viasClient is a recordingClient that reports links.
type viasClient struct {
	recordingClient
	vias     map[string]string
	failures map[string]client.LinkFailure
}

func (c *viasClient) NodeVias() map[string]string { return c.vias }

func (c *viasClient) LinkFailures() map[string]client.LinkFailure { return c.failures }

// A link change re-reads the client's links; a switch needs nothing else,
// since the client opens subscriptions and attaches again on the new link.
func TestLinksChangedReadsVias(t *testing.T) {
	m := testModel()
	vc := &viasClient{vias: map[string]string{"n1": "tcp"}}
	m.client = vc
	m, cmd := upd(m, linksChangedMsg{})
	runCmd(cmd)
	if m.nodeVias["n1"] != "tcp" {
		t.Fatalf("via = %q, want tcp", m.nodeVias["n1"])
	}
	vc.vias = map[string]string{"n1": "ssh"}
	m, cmd = upd(m, linksChangedMsg{})
	runCmd(cmd)
	if m.nodeVias["n1"] != "ssh" {
		t.Fatalf("via = %q, want ssh", m.nodeVias["n1"])
	}
	if n := vc.count(api.MethodTranscriptSubscribe) + vc.count(api.MethodTerminalOpen) + vc.count(api.MethodTerminalList); n != 0 {
		t.Fatalf("a link change made %d calls, want 0", n)
	}
}

// A dropped connection re-reads the links, so nodes it had are forgotten.
func TestConnStateReadsVias(t *testing.T) {
	m := testModel()
	m.client = &viasClient{vias: map[string]string{}}
	m.nodeVias = map[string]string{"n1": "tcp"}
	m, _ = upd(m, connStateMsg{connected: false})
	if len(m.nodeVias) != 0 {
		t.Fatalf("vias = %v, want none while disconnected", m.nodeVias)
	}
}

// A link change re-reads why each node has no direct link too.
func TestLinksChangedReadsFailures(t *testing.T) {
	m := testModel()
	f := client.LinkFailure{Kind: "tcp", Reason: "the node announces no direct endpoints"}
	vc := &viasClient{vias: map[string]string{"n1": "gateway"}, failures: map[string]client.LinkFailure{"n1": f}}
	m.client = vc
	m, _ = upd(m, linksChangedMsg{})
	if got := m.linkFailures["n1"]; got != f {
		t.Fatalf("link failure = %+v, want %+v", got, f)
	}
	vc.vias, vc.failures = map[string]string{"n1": "tcp"}, nil
	m, _ = upd(m, linksChangedMsg{})
	if len(m.linkFailures) != 0 {
		t.Fatalf("link failures = %+v, want none", m.linkFailures)
	}
}
