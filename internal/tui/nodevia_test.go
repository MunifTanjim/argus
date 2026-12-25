package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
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

// The node summary says why a node on the gateway has no direct link, as the
// app's node screen does.
func TestNodeSummaryShowsLinkFailure(t *testing.T) {
	for _, tc := range []struct {
		kind, want string
	}{
		{"tcp", "Via        gateway · no direct link"},
		{"ssh", "Via        gateway · no SSH link"},
	} {
		c := &hostClient{info: api.HostInfo{UptimeSeconds: 720}}
		m := nodeSummaryModel(c)
		m.width = 200
		m.nodeVias = map[string]string{"n1": "gateway"}
		m.linkFailures = map[string]client.LinkFailure{"n1": {Kind: tc.kind, Reason: "the node announces no direct endpoints"}}
		m, _ = upd(m, hostInfoMsg{nodeID: "n1", info: c.info})
		view := ansi.Strip(m.View().Content)
		for _, want := range []string{tc.want, "             the node announces no direct endpoints"} {
			if !strings.Contains(view, want) {
				t.Errorf("%s: node summary misses %q:\n%s", tc.kind, want, view)
			}
		}
	}
}

// A node on a direct link shows no failure, even one not yet cleared.
func TestNodeSummaryHidesFailureOffGateway(t *testing.T) {
	c := &hostClient{info: api.HostInfo{UptimeSeconds: 720}}
	m := nodeSummaryModel(c)
	m.nodeVias = map[string]string{"n1": "tcp"}
	m.linkFailures = map[string]client.LinkFailure{"n1": {Kind: "ssh", Reason: "ssh to box failed"}}
	m, _ = upd(m, hostInfoMsg{nodeID: "n1", info: c.info})
	view := ansi.Strip(m.View().Content)
	if strings.Contains(view, "ssh to box failed") || strings.Contains(view, "no SSH link") {
		t.Fatalf("failure shown for a node on tcp:\n%s", view)
	}
}

// A failure reason comes from ssh stderr, which the remote host controls: the
// summary drops its escape and control characters and shows at most three
// lines, the last ending with ….
func TestHostLinesSanitizesFailureReason(t *testing.T) {
	reason := "\x1b]0;owned\x07\x1b[31mPermission denied\x1b[0m\r\n" + strings.Repeat("noise line\n", 40) + "\x9b2J\x00end"
	out := hostLines(hostEntry{info: api.HostInfo{UptimeSeconds: 720}}, "gateway", &client.LinkFailure{Kind: "ssh", Reason: reason}, false, time.Time{}, 60)
	plain := ansi.Strip(out)
	if strings.Contains(plain, "owned") {
		t.Errorf("reason kept the OSC title:\n%q", out)
	}
	for _, bad := range []string{"\x1b]", "\x1b[31m", "\x07", "\x9b", "\x00", "\r"} {
		if strings.Contains(out, bad) {
			t.Errorf("reason kept %q:\n%q", bad, out)
		}
	}
	var reasonLines []string
	for _, l := range strings.Split(plain, "\n") {
		if strings.HasPrefix(l, strings.Repeat(" ", 2+hostLabelWidth)) {
			reasonLines = append(reasonLines, l)
		}
	}
	if len(reasonLines) != 3 {
		t.Fatalf("reason lines = %d, want 3:\n%s", len(reasonLines), plain)
	}
	if !strings.Contains(reasonLines[0], "Permission denied") || !strings.HasSuffix(reasonLines[2], "…") {
		t.Fatalf("reason lines = %q, want the first words then …", reasonLines)
	}
}
