package tui

import (
	"fmt"
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/palette"
)

// xColor writes c as an X color spec, the way a terminal answers OSC 4.
func xColor(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("rgb:%04x/%04x/%04x", r, g, b)
}

// ansiReply is the OSC 4 reply for ANSI color i, ended by BEL for even i
// and by ST for odd i.
func ansiReply(i int, c color.Color) uv.UnknownOscEvent {
	end := "\x07"
	if i%2 == 1 {
		end = "\x1b\\"
	}
	return uv.UnknownOscEvent(fmt.Sprintf("\x1b]4;%d;%s%s", i, xColor(c), end))
}

// paletteReplies are the messages Bubble Tea delivers for a terminal that
// answers a re-query with p: fg, bg, then the 16 ANSI colors.
func paletteReplies(p termPalette) []tea.Msg {
	msgs := []tea.Msg{tea.ForegroundColorMsg{Color: p.fg}, tea.BackgroundColorMsg{Color: p.bg}}
	for i, c := range p.ansi {
		msgs = append(msgs, ansiReply(i, c))
	}
	return msgs
}

// liveModel is a transcript model showing palette p.
func liveModel(p termPalette) model {
	m := paletteModel()
	m.applyPalette(p)
	return m
}

func TestThemeQueryStartsOnEvents(t *testing.T) {
	defer setTestTheme()
	for _, msg := range []tea.Msg{uv.DarkColorSchemeEvent{}, uv.LightColorSchemeEvent{}, tea.FocusMsg{}} {
		m := liveModel(fixture("gruvbox"))
		m, cmd := upd(m, msg)
		if !m.themeQuery.active {
			t.Errorf("%T: no query started", msg)
		}
		if cmd == nil {
			t.Errorf("%T: no command came back", msg)
		}
	}
}

func TestThemeQueryOneAtATime(t *testing.T) {
	defer setTestTheme()
	m := liveModel(fixture("gruvbox"))
	for range 10 {
		m, _ = upd(m, tea.FocusMsg{})
	}
	if !m.themeQuery.active || m.themeQuery.gen != 1 {
		t.Errorf("themeQuery = active %v gen %d, want one active query with gen 1", m.themeQuery.active, m.themeQuery.gen)
	}
}

func TestThemeQuerySendsQueries(t *testing.T) {
	defer setTestTheme()
	m := liveModel(fixture("gruvbox"))
	_, cmd := m.startThemeQuery()
	if raw, ok := findMsg[tea.RawMsg](cmd); !ok || raw.Msg != ansiQueries {
		t.Errorf("raw query = %q, want the OSC 4 queries", raw.Msg)
	}
}

func TestThemeQueryAppliesWhenComplete(t *testing.T) {
	defer setTestTheme()
	m := liveModel(fixture("gruvbox"))
	before := themeGen
	m, _ = upd(m, tea.FocusMsg{})
	for _, msg := range paletteReplies(fixture("gruvbox-light")) {
		m, _ = upd(m, msg)
	}
	if m.themeQuery.active {
		t.Error("the query is still active after all 18 replies")
	}
	if themeGen != before+1 {
		t.Errorf("themeGen = %d, want %d", themeGen, before+1)
	}
	if !m.palette.equal(fixture("gruvbox-light")) {
		t.Error("the model does not hold the new palette")
	}
}

func TestThemeQueryNoChange(t *testing.T) {
	defer setTestTheme()
	m := liveModel(fixture("gruvbox"))
	before := themeGen
	m, _ = upd(m, tea.FocusMsg{})
	for _, msg := range paletteReplies(fixture("gruvbox")) {
		m, _ = upd(m, msg)
	}
	if m.themeQuery.active {
		t.Error("the query is still active after all 18 replies")
	}
	if themeGen != before {
		t.Errorf("themeGen = %d, want %d: the same palette was applied again", themeGen, before)
	}
}

func TestThemeQueryTimeoutKeepsPalette(t *testing.T) {
	defer setTestTheme()
	m := liveModel(fixture("gruvbox"))
	before := themeGen
	light := fixture("gruvbox-light")
	m, _ = upd(m, tea.FocusMsg{})
	m, _ = upd(m, tea.ForegroundColorMsg{Color: light.fg})
	m, _ = upd(m, tea.BackgroundColorMsg{Color: light.bg})
	m, _ = upd(m, themeQueryTimeoutMsg{gen: 1})
	if m.themeQuery.active {
		t.Error("the query is still active after its timeout")
	}
	if themeGen != before || !m.palette.equal(fixture("gruvbox")) {
		t.Error("an incomplete answer changed the full palette")
	}

	m, _ = upd(m, tea.FocusMsg{})
	m, _ = upd(m, themeQueryTimeoutMsg{gen: 1})
	if !m.themeQuery.active {
		t.Error("a timeout from an older query ended the current one")
	}
}

func TestThemeQueryMiddleModeAppliesOnTimeout(t *testing.T) {
	defer setTestTheme()
	dark, light := fixture("gruvbox"), fixture("gruvbox-light")
	m := liveModel(termPalette{fg: dark.fg, bg: dark.bg})
	before := themeGen
	m, _ = upd(m, tea.FocusMsg{})
	m, _ = upd(m, tea.ForegroundColorMsg{Color: light.fg})
	m, _ = upd(m, tea.BackgroundColorMsg{Color: light.bg})
	m, _ = upd(m, themeQueryTimeoutMsg{gen: m.themeQuery.gen})
	if themeGen != before+1 {
		t.Errorf("themeGen = %d, want %d", themeGen, before+1)
	}
	if !sameColor(m.palette.fg, light.fg) || !sameColor(m.palette.bg, light.bg) {
		t.Error("the model does not hold the new foreground and background")
	}
}

func TestStrayOSCIsDropped(t *testing.T) {
	defer setTestTheme()
	m := liveModel(fixture("gruvbox"))
	before := themeGen
	light := fixture("gruvbox-light")
	for _, stray := range []tea.Msg{
		uv.UnknownOscEvent("\x1b]4;3;rgb:d7d7/9999/2121\x07"),
		tea.ForegroundColorMsg{Color: light.fg},
		tea.BackgroundColorMsg{Color: light.bg},
	} {
		got, _, used := m.themeReply(stray)
		if !used {
			t.Errorf("%T with no query was not used", stray)
		}
		if got.themeQuery.active || !got.palette.equal(m.palette) || themeGen != before {
			t.Errorf("%T with no query changed the theme state", stray)
		}

		key := keyMsg("j")
		want, _ := upd(m, key)
		after, _ := upd(m, stray)
		after, _ = upd(after, key)
		if after.View().Content != want.View().Content {
			t.Errorf("%T: a key after the stray reply drew a different frame", stray)
		}
	}
}

func TestViewReportsFocus(t *testing.T) {
	defer setTestTheme()
	if !testModel().View().ReportFocus {
		t.Error("the view does not report focus")
	}
}

func TestInitEnablesLightDarkMode(t *testing.T) {
	defer setTestTheme()
	for _, msg := range execCmd(newModel(&recordingClient{}, nil).Init()) {
		if raw, ok := msg.(tea.RawMsg); ok && raw.Msg == ansi.SetModeLightDark {
			return
		}
	}
	t.Error("Init does not enable mode 2031")
}

func TestThemeQueryFollowsUpOnce(t *testing.T) {
	defer setTestTheme()
	ends := []struct {
		name string
		end  func(model) model
	}{
		{"timeout", func(m model) model {
			m, _ = upd(m, themeQueryTimeoutMsg{gen: m.themeQuery.gen})
			return m
		}},
		{"complete", func(m model) model {
			for _, msg := range paletteReplies(fixture("gruvbox-light")) {
				m, _ = upd(m, msg)
			}
			return m
		}},
	}
	for _, e := range ends {
		for _, events := range []int{1, 10} {
			m := liveModel(fixture("gruvbox"))
			m, _ = upd(m, tea.FocusMsg{})
			for range events {
				m, _ = upd(m, uv.LightColorSchemeEvent{})
			}
			m = e.end(m)
			if !m.themeQuery.active || m.themeQuery.gen != 2 {
				t.Errorf("%s, %d events: after the query, active %v gen %d, want one follow-up with gen 2",
					e.name, events, m.themeQuery.active, m.themeQuery.gen)
			}
			m = e.end(m)
			if m.themeQuery.active || m.themeQuery.gen != 2 {
				t.Errorf("%s, %d events: after the follow-up, active %v gen %d, want no query and gen 2",
					e.name, events, m.themeQuery.active, m.themeQuery.gen)
			}
		}
	}
}

func TestOscBody(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"\x1b]4;1;rgb:cc/24/1d\x07", "4;1;rgb:cc/24/1d"},
		{"\x1b]4;1;rgb:cc/24/1d\x1b\\", "4;1;rgb:cc/24/1d"},
		{"\x9d4;1;rgb:cc/24/1d\x9c", "4;1;rgb:cc/24/1d"},
		{"\x9d4;1;rgb:cc/24/1d\x07", "4;1;rgb:cc/24/1d"},
		{"\x1b]4;1;rgb:cc/24/1d\x9c", "4;1;rgb:cc/24/1d"},
	} {
		if got := oscBody(tc.in); got != tc.want {
			t.Errorf("oscBody(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLiveSwitchRematches(t *testing.T) {
	defer setTestTheme()
	m := liveModel(userGruvbox())
	m, _ = upd(m, tea.FocusMsg{})
	for _, msg := range paletteReplies(fixture("gruvbox-light")) {
		m, _ = upd(m, msg)
	}
	light, ok := palette.Lookup("gruvbox", false)
	if !ok {
		t.Fatal("no gruvbox light palette")
	}
	if got, want := hexOf(ColorSurface), hexOf(light.Bg1); got != want {
		t.Errorf("surface %s, want gruvbox light bg1 %s", got, want)
	}
}
