package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// The spawn node picker names each node's link as "via …", after "can't spawn".
func TestSpawnNodePickerShowsLink(t *testing.T) {
	c := &spawnPickClient{
		nodes: []api.NodeInfo{
			{ID: "n1", Label: "home", Capabilities: api.NodeCapabilities{SpawnSession: true}},
			{ID: "n2", Label: "work", Capabilities: api.NodeCapabilities{SpawnSession: false}},
		},
		projects: []session.HistoryProject{{Label: "p1", Cwd: "/p/1", NodeID: "n1"}},
	}
	m := openSpawn(t, c)
	m.width, m.height = 100, 24
	m.nodeVias = map[string]string{"n1": "tcp", "n2": "gateway"}
	view := ansi.Strip(spawnView(m))
	for _, want := range []string{"home  via tcp", "work  can't spawn · via gateway"} {
		if !strings.Contains(view, want) {
			t.Errorf("node picker misses %q:\n%s", want, view)
		}
	}
}

// The new-terminal node picker names each node's link as "via …".
func TestTerminalNodePickerShowsLink(t *testing.T) {
	m, _ := terminalsTab(t, twoTerminals, capable("n1", "n2"))
	m.nodeVias = map[string]string{"n1": "ssh"}
	m = typeKeys(m, "a")
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "n1-box  via ssh") {
		t.Fatalf("node picker misses the link:\n%s", view)
	}
}

// The add-project node picker names each node's link, like the spawn picker.
func TestAddProjectNodePickerShowsLink(t *testing.T) {
	two := []api.NodeInfo{{ID: "n1", Label: "home"}, {ID: "n2", Label: "work"}}
	c := &addProjectClient{spawnPickClient: spawnPickClient{nodes: two}}
	m, _ := openAddProject(t, c)
	m.nodeVias = map[string]string{"n1": "tcp", "n2": "gateway"}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"home  via tcp", "work  via gateway"} {
		if !strings.Contains(view, want) {
			t.Errorf("node picker misses %q:\n%s", want, view)
		}
	}
}

// The node summary names the node's link with its host details.
func TestNodeSummaryShowsLink(t *testing.T) {
	c := &hostClient{info: api.HostInfo{UptimeSeconds: 720}}
	m := nodeSummaryModel(c)
	m.nodeVias = map[string]string{"n1": "ssh"}
	m, _ = upd(m, hostInfoMsg{nodeID: "n1", info: c.info})
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Via        ssh") {
		t.Fatalf("node summary misses the link:\n%s", view)
	}
}
