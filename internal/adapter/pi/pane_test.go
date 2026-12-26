package pi

import (
	"context"
	"testing"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

func TestPaneLookupSkipsWithoutPidOrClients(t *testing.T) {
	ctx := context.Background()
	if server, pane := paneLookup(nil)(ctx, 42); server != "" || pane != "" {
		t.Fatalf("nil clients = (%q, %q)", server, pane)
	}
	clients := map[session.TmuxServer]mux.Mux{session.TmuxServerArgus: tmux.New("argus-never-started")}
	if server, pane := paneLookup(clients)(ctx, 0); server != "" || pane != "" {
		t.Fatalf("pid 0 = (%q, %q)", server, pane)
	}
}
