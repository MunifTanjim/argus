package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// confirmShown is the id of the confirmation popup in front, or "" when
// none shows.
func confirmShown(m model) string {
	if p, ok := m.popups.front().(confirmPopup); ok {
		return p.popupID
	}
	return ""
}

// confirmBody is the body of the confirmation popup in front, as one line.
func confirmBody(m model) string {
	p, ok := m.popups.front().(confirmPopup)
	if !ok {
		return ""
	}
	return strings.Join(p.state(&ctx{m: &m}).body, " ")
}

// answerConfirm checks that popup id shows and that n cancels it, then
// answers y. The y must close the popup and return a command.
func answerConfirm(t *testing.T, m model, id string) (model, tea.Cmd) {
	t.Helper()
	if confirmShown(m) != id {
		t.Fatalf("popup = %q, want %q", confirmShown(m), id)
	}
	if n, cmd := upd(m, keyMsg("n")); confirmShown(n) != "" || cmd != nil {
		t.Errorf("n should close the %s popup without a command", id)
	}
	m, cmd := upd(m, keyMsg("y"))
	if confirmShown(m) != "" || cmd == nil {
		t.Fatalf("y should close the %s popup and return a command", id)
	}
	return m, cmd
}

func testConfirm(accepted *int, live func(*ctx) confirmLive) model {
	m := homeTestModel()
	m.popups = m.popups.open(confirmPopup{popupID: "t", title: "T", action: "Do", cursor: 1, live: live,
		accept: func(*ctx) tea.Cmd { *accepted++; return nil }})
	return m
}

func TestConfirmPopupKeys(t *testing.T) {
	for _, tc := range []struct {
		name   string
		keys   []tea.KeyPressMsg
		accept int
	}{
		{"y", []tea.KeyPressMsg{keyMsg("y")}, 1},
		{"n", []tea.KeyPressMsg{keyMsg("n")}, 0},
		{"esc", []tea.KeyPressMsg{keyMsg("esc")}, 0},
		{"enter on the default choice, Cancel", []tea.KeyPressMsg{keyMsg("enter")}, 0},
		{"enter on the action", []tea.KeyPressMsg{keyMsg("k"), keyMsg("enter")}, 1},
	} {
		n := 0
		m := pressKeys(testConfirm(&n, nil), tc.keys...)
		if n != tc.accept || confirmShown(m) != "" {
			t.Errorf("%s: accepted %d times, shown %q; want %d, closed", tc.name, n, confirmShown(m), tc.accept)
		}
	}
}

func TestConfirmPopupWaitHoldsAccept(t *testing.T) {
	n, wait := 0, true
	m := testConfirm(&n, func(*ctx) confirmLive { return confirmLive{body: []string{"q"}, wait: wait} })
	m, _ = upd(m, keyMsg("y"))
	if n != 0 || confirmShown(m) != "t" {
		t.Fatalf("y while it waits: accepted %d, shown %q; want no accept and the popup open", n, confirmShown(m))
	}
	wait = false
	m, _ = upd(m, keyMsg("y"))
	if n != 1 || confirmShown(m) != "" {
		t.Fatalf("y after the wait: accepted %d, shown %q; want one accept and the popup closed", n, confirmShown(m))
	}
}

func TestConfirmPopupClickWaits(t *testing.T) {
	n := 0
	m := testConfirm(&n, func(*ctx) confirmLive { return confirmLive{wait: true} })
	m = withMouse(m)
	x, y := popupRow(t, m, 0)
	m, _ = click(m, x, y)
	if n != 0 || confirmShown(m) != "t" {
		t.Fatalf("a click on the action while it waits: accepted %d, shown %q; want no accept and the popup open", n, confirmShown(m))
	}
}

func TestConfirmPopupGoneClosesWithoutAccept(t *testing.T) {
	n := 0
	m := testConfirm(&n, func(*ctx) confirmLive { return confirmLive{gone: true} })
	m, _ = upd(m, keyMsg("y"))
	if n != 0 || confirmShown(m) != "" {
		t.Fatalf("y on a gone target: accepted %d, shown %q; want no accept and the popup closed", n, confirmShown(m))
	}
}
