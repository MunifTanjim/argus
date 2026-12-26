package node

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// focusTestNode builds a node with one local session on a mux that records
// the revealed pane.
func focusTestNode(t *testing.T, sessID, paneID string) (*Node, *string) {
	t.Helper()
	revealed := new(string)
	d := newNode(map[session.TmuxServer]mux.Mux{
		session.TmuxServerDefault: revealMux{revealed: revealed},
	})
	d.SetIdentity("nodeA", "nodeA")
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: paneID, AgentSessionID: sessID, Frontend: session.FrontendTmux},
	})
	// ReconcileSessions sets ID = "default:<paneID>".
	return d, revealed
}

func TestFocusRevealsLocalSession(t *testing.T) {
	paneID := "%7"
	sessID := "default:" + paneID // registry key assigned by ReconcileSessions
	d, revealed := focusTestNode(t, "abc", paneID)
	params, _ := json.Marshal(api.SessionRef{SessionID: sessID})
	if _, err := d.handleSessionFocus(context.Background(), params); err != nil {
		t.Fatalf("focus: %v", err)
	}
	if *revealed != paneID {
		t.Fatalf("revealed pane = %q, want %q", *revealed, paneID)
	}
}

func TestFocusStripsOwnNodePrefix(t *testing.T) {
	paneID := "%7"
	sessID := "default:" + paneID // registry key assigned by ReconcileSessions
	d, revealed := focusTestNode(t, "abc", paneID)
	// Gateway-broadcast notifications carry the composite id "nodeA:<sessID>".
	params, _ := json.Marshal(api.SessionRef{SessionID: session.CompositeID("nodeA", sessID)})
	if _, err := d.handleSessionFocus(context.Background(), params); err != nil {
		t.Fatalf("focus: %v", err)
	}
	if *revealed != paneID {
		t.Fatalf("revealed pane = %q, want %q (own-prefix should be stripped)", *revealed, paneID)
	}
}

func TestFocusForeignSessionErrors(t *testing.T) {
	paneID := "%7"
	d, revealed := focusTestNode(t, "abc", paneID)
	// A session owned by another node: not local here -> error, no reveal.
	params, _ := json.Marshal(api.SessionRef{SessionID: session.CompositeID("nodeB", "xyz")})
	if _, err := d.handleSessionFocus(context.Background(), params); err == nil {
		t.Fatal("expected error for foreign session, got nil")
	}
	if *revealed != "" {
		t.Fatalf("revealed %q, want no reveal for foreign session", *revealed)
	}
}

func TestFocusBareIDNotFound(t *testing.T) {
	d, revealed := focusTestNode(t, "abc", "%7")
	// A bare id with no colon: SplitCompositeID returns ok=false, id used as-is;
	// it isn't a registry key, so resolve errors and nothing is revealed.
	params, _ := json.Marshal(api.SessionRef{SessionID: "nocolon"})
	if _, err := d.handleSessionFocus(context.Background(), params); err == nil {
		t.Fatal("expected error for unknown bare id, got nil")
	}
	if *revealed != "" {
		t.Fatalf("revealed %q, want no reveal for unknown bare id", *revealed)
	}
}
