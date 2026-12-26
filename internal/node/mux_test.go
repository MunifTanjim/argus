package node

import (
	"context"
	"errors"
	"testing"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// plainMux has only the methods of mux.Mux: none of the tmux-only features.
type plainMux struct{ mux.Mux }

// revealMux is a mux.Revealer that records the revealed pane and reports a
// fixed focus.
type revealMux struct {
	mux.Mux
	revealed *string
	focused  bool
}

func (m revealMux) Reveal(_ context.Context, paneID string) error {
	*m.revealed = paneID
	return nil
}

func (m revealMux) IsFocused(context.Context, string) (bool, error) { return m.focused, nil }

func TestMuxWithoutTmuxFeatures(t *testing.T) {
	ctx := context.Background()
	var m mux.Mux = plainMux{}

	if err := revealPane(ctx, m, "p1"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("revealPane: got %v, want ErrUnsupported", err)
	}
	if focused, err := paneFocused(ctx, m, "p1"); focused || err != nil {
		t.Fatalf("paneFocused: got (%v, %v), want (false, nil)", focused, err)
	}
	if _, err := tmuxOf(m); err == nil {
		t.Fatal("tmuxOf: got no error for a mux that is not tmux")
	}
}

func TestTmuxOf(t *testing.T) {
	c := tmux.New("argus")
	got, err := tmuxOf(c)
	if err != nil || got != c {
		t.Fatalf("tmuxOf: got (%p, %v), want (%p, nil)", got, err, c)
	}
}
