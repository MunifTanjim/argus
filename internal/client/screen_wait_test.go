package client

import (
	"testing"
	"time"
)

// UpgradeTried is false while the node's first direct attempt runs, over
// every path, and true once it has finished.
func TestUpgradeTriedAfterFirstAttempt(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { n.endpoints = nil })
	s.c.retryInterval = time.Hour
	entered, release := make(chan struct{}), make(chan struct{})
	s.c.hooks.upgradeTry = func(string) func() {
		close(entered)
		<-release
		return func() {}
	}
	if s.c.UpgradeTried("n1") {
		t.Fatal("tried before any attempt")
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no upgrade attempt")
	}
	if s.c.UpgradeTried("n1") {
		t.Fatal("tried while the attempt runs")
	}
	close(release)
	awaitFailureChange(t, s.c, "n1")
	waitUntil(t, "first attempt finished", func() bool { return s.c.UpgradeTried("n1") })
}

func TestP2PEnabled(t *testing.T) {
	s := connectP2P(t, true, nil)
	if s.c.P2PEnabled() {
		t.Fatal("p2p on before SetP2POptions")
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	if !s.c.P2PEnabled() {
		t.Fatal("p2p off after SetP2POptions")
	}
}

// NodeIneligible names why the client opens no channel to a node.
func TestNodeIneligible(t *testing.T) {
	s := connectP2P(t, true, nil)
	nd := s.g.nodeDescriptor(s.n)
	if r := s.c.NodeIneligible(nd); r != "" {
		t.Fatalf("online node: %q", r)
	}
	off := nd
	off.Online = false
	if r := s.c.NodeIneligible(off); r != "the node is offline" {
		t.Fatalf("offline node: %q", r)
	}
	keyless := nd
	keyless.IdentityPubKey = ""
	if r := s.c.NodeIneligible(keyless); r != "the node has no identity key" {
		t.Fatalf("keyless node: %q", r)
	}
}
