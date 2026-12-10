package tui

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

// tileRowOf draws the tile row at the origin and returns it with its zones.
func tileRowOf(m model, cardW int) (string, []hitZone) {
	a := &hitArea{}
	row := m.tileRow(&ctx{m: &m, area: a}, 0, 0, cardW, tileCounts(m.sessions), m.statusFilterFor(homeStatusScope), homeStatusScope)
	return row, a.zones
}

// tileChips splits a drawn tile row at each stripe: chip i is the text from
// its stripe to the next one.
func tileChips(t *testing.T, row string) []string {
	t.Helper()
	parts := strings.Split(row, "▐")
	if len(parts) != 4 {
		t.Fatalf("row has %d stripes, want 3: %q", len(parts)-1, row)
	}
	return parts[1:]
}

func TestTileRowLayout(t *testing.T) {
	m := statusModel()
	row, zones := tileRowOf(m, 60)
	plain := ansi.Strip(row)
	if w := lipgloss.Width(row); w != 60 {
		t.Fatalf("row is %d wide, want 60: %q", w, plain)
	}
	for _, want := range []string{"1  BLOCKED", "1  WAITING", "1  WORKING"} {
		if !strings.Contains(plain, want) {
			t.Errorf("row lacks %q: %q", want, plain)
		}
	}
	if len(zones) != 3 {
		t.Fatalf("got %d zones, want 3", len(zones))
	}
	cells := []rune(plain)
	for i, z := range zones {
		if z.target.kind != hitStatusTile || z.target.index != i || z.target.scope != homeStatusScope {
			t.Errorf("zone %d target = %+v, want the status tile %d", i, z.target, i)
		}
		if z.rect.Dx() != zones[0].rect.Dx() {
			t.Errorf("zone %d is %d wide, want %d: chips are equal", i, z.rect.Dx(), zones[0].rect.Dx())
		}
		if cells[z.rect.Min.X] != '▐' {
			t.Errorf("chip %d starts with %q, want the stripe", i, cells[z.rect.Min.X])
		}
	}
}

func TestTileRowColors(t *testing.T) {
	m := statusModel()
	delete(m.sessions, "n1:s1") // BLOCKED counts 0
	m.statusFilters = map[string][3]bool{homeStatusScope: {tileWaiting: true}}
	m.refilter("")
	row, _ := tileRowOf(m, 60)
	chips := tileChips(t, row)
	if want := sgrPrefix(fgStyle(ColorTextDim)) + "0"; !strings.Contains(chips[tileBlocked], want) {
		t.Errorf("a count of 0 is not in the dim color: %q", chips[tileBlocked])
	}
	for ts, c := range map[tileStatus]color.Color{tileWaiting: ColorWaiting, tileWorking: ColorOngoing} {
		if want := sgrPrefix(lipgloss.NewStyle().Bold(true).Foreground(c)) + "1"; !strings.Contains(chips[ts], want) {
			t.Errorf("tile %d: the count is not bold in the status color: %q", ts, chips[ts])
		}
	}
	// The stripe is dim at 0, in the status color otherwise.
	stripes := strings.Split(row, "▐")
	if want := sgrPrefix(fgStyle(ColorTextDim)); !strings.HasSuffix(stripes[0], want) {
		t.Errorf("the stripe at 0 is not dim: %q", stripes[0])
	}
	if want := sgrPrefix(fgStyle(ColorWaiting)); !strings.HasSuffix(chips[tileBlocked], want) {
		t.Errorf("the WAITING stripe is not in the status color: %q", chips[tileBlocked])
	}
	if want := sgrPrefix(fgStyle(ColorOngoing)); !strings.HasSuffix(chips[tileWaiting], want) {
		t.Errorf("the WORKING stripe is not in the status color: %q", chips[tileWaiting])
	}
	// The active chip's label is in its status color; the others are dim.
	if want := sgrPrefix(fgStyle(ColorWaiting)) + "WAITING"; !strings.Contains(chips[tileWaiting], want) {
		t.Errorf("the active label is not in the status color: %q", chips[tileWaiting])
	}
	if want := sgrPrefix(StyleDim) + "WORKING"; !strings.Contains(chips[tileWorking], want) {
		t.Errorf("an inactive label is not dim: %q", chips[tileWorking])
	}
	if tileColor(tileBlocked) != ColorBlocked {
		t.Error("the BLOCKED color must be ColorBlocked")
	}
	raised, surface := bgPrefix(ColorSurfaceRaised), bgPrefix(ColorSurface)
	if !strings.Contains(chips[tileWaiting], raised) {
		t.Errorf("the active chip is not on the raised surface: %q", chips[tileWaiting])
	}
	for _, i := range []tileStatus{tileBlocked, tileWorking} {
		if !strings.Contains(chips[i], surface) || strings.Contains(chips[i], raised) {
			t.Errorf("chip %d is not on the plain surface: %q", i, chips[i])
		}
	}
}

func TestTileRowNarrow(t *testing.T) {
	m := statusModel()
	row, zones := tileRowOf(m, 30)
	plain := ansi.Strip(row)
	if w := lipgloss.Width(row); w != 30 {
		t.Fatalf("row is %d wide, want 30: %q", w, plain)
	}
	for _, label := range []string{"BLOCKED", "WAITING", "WORKING"} {
		if strings.Contains(plain, label) {
			t.Errorf("a narrow row keeps the label %s: %q", label, plain)
		}
	}
	if strings.Count(plain, "▐ 1") != 3 || len(zones) != 3 {
		t.Errorf("a narrow row must keep the stripes, counts and zones: %q", plain)
	}
	// The labels come back once a chip fits them.
	wide, _ := tileRowOf(m, 3*tileLabelChipW+2)
	if !strings.Contains(ansi.Strip(wide), "WORKING") {
		t.Errorf("at %d cells the labels must fit: %q", 3*tileLabelChipW+2, ansi.Strip(wide))
	}
	if narrow, _ := tileRowOf(m, 3*tileLabelChipW+1); strings.Contains(ansi.Strip(narrow), "WORKING") {
		t.Errorf("below %d cells the labels must go: %q", 3*tileLabelChipW+2, ansi.Strip(narrow))
	}
}

func TestTileRowFallback(t *testing.T) {
	defer setTestTheme()
	initTheme(deriveTokens(termPalette{}, colorprofile.TrueColor))
	initIcons()
	initStyles()
	m := statusModel()
	m.statusFilters = map[string][3]bool{homeStatusScope: {tileWaiting: true}}
	m.refilter("")
	row, _ := tileRowOf(m, 60)
	if strings.Contains(row, "48;") {
		t.Errorf("the fallback row sets a background color: %q", row)
	}
	rev := sgrPrefix(lipgloss.NewStyle().Reverse(true))
	chips := tileChips(t, row)
	if !strings.Contains(chips[tileWaiting], rev) {
		t.Errorf("the active chip is not reverse video: %q", chips[tileWaiting])
	}
	for _, i := range []tileStatus{tileBlocked, tileWorking} {
		if strings.Contains(chips[i], rev) {
			t.Errorf("chip %d is reverse video but not active: %q", i, chips[i])
		}
	}
}

func TestTileClickToggles(t *testing.T) {
	m := withMouse(statusModel())
	m.View()
	x, y, ok := 0, 0, false
	for _, a := range m.hits.areas {
		for _, z := range a.zones {
			if z.target.kind == hitStatusTile && z.target.index == int(tileWaiting) {
				p := a.rect.Min.Add(z.rect.Min)
				x, y, ok = p.X+2, p.Y, true
			}
		}
	}
	if !ok {
		t.Fatal("no WAITING tile zone in the frame")
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if cells := []rune(lines[y]); x-2 >= len(cells) || cells[x-2] != '▐' {
		t.Fatalf("the WAITING zone starts at (%d, %d), which is not the drawn stripe: %q", x-2, y, lines[y])
	}
	m, _ = click(m, x, y)
	if m.statusFilterFor(homeStatusScope) != [3]bool{tileWaiting: true} {
		t.Fatalf("statusFilter = %v, want only WAITING on", m.statusFilters)
	}
	m, _ = click(m, x, y)
	if m.statusFilterOn(homeStatusScope) {
		t.Errorf("a second click must toggle WAITING off: %v", m.statusFilters)
	}
}

func TestHomeWindowWithTiles(t *testing.T) {
	m := homeTestModel()
	m.sessions = map[string]session.Session{}
	m.order = nil
	for i := range 12 {
		id := fmt.Sprintf("n1:s%02d", i)
		m.sessions[id] = session.Session{ID: id, WorkspaceID: "n1:w1", Name: fmt.Sprintf("sess-%02d", i), Status: session.StatusWorking}
	}
	m.refilter("")
	m = typeKeys(m, strings.Repeat("j", 11))
	last := m.order[len(m.order)-1]
	if m.rootSessionID() != last {
		t.Fatalf("cursor on %q, want the last card %q", m.rootSessionID(), last)
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	name := -1
	for i, l := range lines {
		if strings.Contains(l, m.sessions[last].Name) {
			name = i
		}
	}
	if name < 0 {
		t.Fatalf("the last card is not on screen:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines[name:] {
		if strings.Contains(l, "▝") {
			return
		}
	}
	t.Errorf("the last card's bottom line is cut off:\n%s", strings.Join(lines, "\n"))
}

func TestNoTilesOnWelcome(t *testing.T) {
	m := statusModel()
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "BLOCKED") {
		t.Fatalf("home must show the tile row:\n%s", out)
	}
	welcome := statusModel()
	welcome.sessions, welcome.order = map[string]session.Session{}, nil
	if out := ansi.Strip(welcome.View().Content); strings.Contains(out, "BLOCKED") {
		t.Errorf("the welcome view shows the tile row:\n%s", out)
	}
}

func TestWorkspaceTileRow(t *testing.T) {
	m := wsStatusModel()
	lines := strings.Split(ansi.Strip(mainView(m)), "\n")
	row := -1
	for i, l := range lines {
		if strings.Contains(l, "BLOCKED") {
			row = i
			break
		}
	}
	if row < 2 || row+1 >= len(lines) {
		t.Fatalf("no tile row below the tab row:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[row-2], "Sessions") || strings.TrimSpace(lines[row-1]) != "" || strings.TrimSpace(lines[row+1]) != "" {
		t.Errorf("the tile row must sit one blank line below the tab row and above the list:\n%s", strings.Join(lines, "\n"))
	}
	for id, s := range m.sessions {
		if s.WorkspaceID == "n1:w2" {
			delete(m.sessions, id)
		}
	}
	m.main = backStack{workspaceComp{ws: "n1:w2"}}
	m.refilter("")
	if out := ansi.Strip(mainView(m)); strings.Contains(out, "BLOCKED") {
		t.Errorf("a workspace with no sessions shows the tile row:\n%s", out)
	}
}

func TestWorkspaceTileClick(t *testing.T) {
	m := withMouse(wsStatusModel())
	m.View()
	x, y, ok := 0, 0, false
	for _, a := range m.hits.areas {
		for _, z := range a.zones {
			if z.target.kind == hitStatusTile && z.target.index == int(tileWaiting) {
				if z.target.scope != "n1:w1" {
					t.Fatalf("the tile zone carries scope %q, want n1:w1", z.target.scope)
				}
				p := a.rect.Min.Add(z.rect.Min)
				x, y, ok = p.X+2, p.Y, true
			}
		}
	}
	if !ok {
		t.Fatal("no WAITING tile zone in the frame")
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if cells := []rune(lines[y]); x-2 >= len(cells) || cells[x-2] != '▐' {
		t.Fatalf("the WAITING zone starts at (%d, %d), which is not the drawn stripe: %q", x-2, y, lines[y])
	}
	m, _ = click(m, x, y)
	if got := m.statusFilterFor("n1:w1"); got != [3]bool{tileWaiting: true} {
		t.Fatalf("n1:w1 filter = %v, want only WAITING on", got)
	}
	if m.statusFilterOn(homeStatusScope) {
		t.Errorf("a workspace click changed the home filter: %v", m.statusFilters)
	}
	m, _ = click(m, x, y)
	if m.statusFilterOn("n1:w1") {
		t.Errorf("a second click must toggle WAITING off: %v", m.statusFilters)
	}
}

func TestWorkspaceWindowWithTiles(t *testing.T) {
	m := homeTestModel()
	m.sessions = map[string]session.Session{}
	for i := range 12 {
		id := fmt.Sprintf("n1:s%02d", i)
		m.sessions[id] = session.Session{ID: id, WorkspaceID: "n1:w1", Name: fmt.Sprintf("sess-%02d", i), Status: session.StatusWorking}
	}
	m.main = backStack{workspaceComp{ws: "n1:w1"}}
	m.refilter("")
	m = typeKeys(m, strings.Repeat("j", 11))
	ss := m.wsSessions("n1:w1")
	last := ss[len(ss)-1]
	if m.rootSessionID() != last.ID {
		t.Fatalf("cursor on %q, want the last card %q", m.rootSessionID(), last.ID)
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	name := -1
	for i, l := range lines {
		if strings.Contains(l, last.Name) {
			name = i
		}
	}
	if name < 0 {
		t.Fatalf("the last card is not on screen:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines[name:] {
		if strings.Contains(l, "▝") {
			return
		}
	}
	t.Errorf("the last card's bottom line is cut off:\n%s", strings.Join(lines, "\n"))
}

func TestTilesAboveEmptyFilterHint(t *testing.T) {
	m := statusModel()
	delete(m.sessions, "n1:s1")
	m.refilter("")
	m = pressKeys(m, keyMsg("1"))
	out := ansi.Strip(mainView(m))
	tiles, hint := strings.Index(out, "BLOCKED"), strings.Index(out, "no sessions match")
	if tiles < 0 || hint < tiles {
		t.Errorf("the tile row must show above the empty-filter hint:\n%s", out)
	}
}

func TestHomeTilesGolden(t *testing.T) {
	m := statusModel()
	m.sessions["n1:s5"] = session.Session{ID: "n1:s5", WorkspaceID: "n1:w1", Name: "epsilon", Status: session.StatusAwaitingInput}
	m.groupBy = groupByStatus
	m.refilter("")
	m = pressKeys(m, keyMsg("2"))
	assertGolden(t, "home-tiles", m)
}

// A right-click on a zone that is not a row does nothing (mouseClick), so a
// tile neither toggles nor opens the card menu.
func TestTileRightClickDoesNothing(t *testing.T) {
	m := withMouse(statusModel())
	m.View()
	x, y, ok := 0, 0, false
	for _, a := range m.hits.areas {
		for _, z := range a.zones {
			if z.target.kind == hitStatusTile && z.target.index == int(tileWaiting) {
				p := a.rect.Min.Add(z.rect.Min)
				x, y, ok = p.X+2, p.Y, true
			}
		}
	}
	if !ok {
		t.Fatal("no WAITING tile zone in the frame")
	}
	m, _ = rightClick(m, x, y)
	if m.statusFilterOn(homeStatusScope) {
		t.Errorf("a right-click must not toggle a tile: %v", m.statusFilters)
	}
	if _, open := m.popups.front().(contextMenu); open {
		t.Error("a right-click on a tile must not open the card menu")
	}
}
