package tui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
)

type addProjectClient struct {
	spawnPickClient
	dirPaths []string // host.completeDir paths, in call order
	added    []api.ProjectAddParams
}

func (c *addProjectClient) Call(method string, params, out any) error {
	switch method {
	case api.MethodHostCompleteDir:
		c.dirPaths = append(c.dirPaths, params.(api.HostCompleteDirParams).Path)
	case api.MethodProjectAdd:
		p := params.(api.ProjectAddParams)
		c.added = append(c.added, p)
		*out.(*api.ProjectAddResult) = api.ProjectAddResult{ProjectID: p.NodeID + ":p9", Name: "repo"}
		return nil
	}
	return c.spawnPickClient.Call(method, params, out)
}

func runAddProjectReplies(m model, cmd tea.Cmd) model {
	for _, msg := range execCmd(cmd) {
		switch msg.(type) {
		case addProjectNodesMsg, dirsMsg:
			var next tea.Cmd
			m, next = upd(m, msg)
			m = runAddProjectReplies(m, next)
		}
	}
	return m
}

func addProjectOf(m model) (addProjectComp, bool) {
	a, ok := m.main.top().(addProjectComp)
	return a, ok
}

// openAddProject presses A on the tree and runs the replies.
func openAddProject(t *testing.T, c *addProjectClient) (model, int) {
	t.Helper()
	m := projectsTestModel()
	m.width, m.height = 120, 30
	m.client = c
	m = selectRow(m, "n1:p1")
	m = withFocus(m, leftSidebar)
	n := len(m.main)
	m, cmd := upd(m, keyMsg("A"))
	m = runAddProjectReplies(m, cmd)
	if _, ok := addProjectOf(m); !ok || len(m.main) != n+1 || m.focused != mainPane {
		t.Fatalf("A on the tree: top %#v stack %d focus %v, want the flow pushed on %d with the main pane focused", m.main.top(), len(m.main), m.focused, n)
	}
	return m, n
}

func TestAddProjectKeyOpensFlow(t *testing.T) {
	two := []api.NodeInfo{{ID: "n1"}, {ID: "n2"}}
	c := &addProjectClient{spawnPickClient: spawnPickClient{nodes: two, homes: map[string]string{"n2": "/home/b"}}}
	m, _ := openAddProject(t, c)
	if a, _ := addProjectOf(m); a.step != addProjectStepNode || len(c.dirPaths) != 0 {
		t.Fatalf("2 nodes: step %v dir asks %v, want the node step and no completion yet", a.step, c.dirPaths)
	}
	m, cmd := upd(m, keyMsg("j"))
	m, cmd = upd(m, keyMsg("enter"))
	m = runAddProjectReplies(m, cmd)
	a, _ := addProjectOf(m)
	if a.step != addProjectStepPath || a.nodeID != "n2" || a.path.Value() != "/home/b/" {
		t.Errorf("node n2 picked: step %v node %q path %q, want the path step on n2 seeded with its home", a.step, a.nodeID, a.path.Value())
	}

	for _, nodes := range [][]api.NodeInfo{nil, {{ID: "n1"}}} {
		c := &addProjectClient{spawnPickClient: spawnPickClient{nodes: nodes}}
		m, _ := openAddProject(t, c)
		a, _ := addProjectOf(m)
		want := ""
		if len(nodes) == 1 {
			want = "n1"
		}
		if a.step != addProjectStepPath || a.nodeID != want || len(c.dirPaths) != 1 || c.dirPaths[0] != "" {
			t.Errorf("%d nodes: step %v node %q dir asks %q, want the path step on %q asking for the home", len(nodes), a.step, a.nodeID, c.dirPaths, want)
		}
	}
}

func TestAddProjectSubmitsPath(t *testing.T) {
	c := &addProjectClient{spawnPickClient: spawnPickClient{nodes: []api.NodeInfo{{ID: "n1"}}}}
	m, n := openAddProject(t, c)
	m = typeKeys(m, "/srv/repo")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if _, ok := addProjectOf(m); ok || len(m.main) != n || m.focused != leftSidebar {
		t.Errorf("enter: top %#v stack %d focus %v, want the flow closed with the tree focused", m.main.top(), len(m.main), m.focused)
	}
	if len(c.added) != 1 || c.added[0] != (api.ProjectAddParams{NodeID: "n1", Path: "/srv/repo"}) {
		t.Errorf("enter: project.add calls %+v, want one for n1 /srv/repo", c.added)
	}
}

func TestAddProjectEmptyPathIgnored(t *testing.T) {
	c := &addProjectClient{spawnPickClient: spawnPickClient{nodes: []api.NodeInfo{{ID: "n1"}}}}
	m, n := openAddProject(t, c)
	m = typeKeys(m, "  ")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if _, ok := addProjectOf(m); !ok || len(m.main) != n+1 || len(c.added) != 0 {
		t.Errorf("enter on a blank path: open=%v project.add calls %+v, want the flow open and no call", ok, c.added)
	}
}

func TestAddProjectEscCloses(t *testing.T) {
	cases := []struct {
		name  string
		nodes []api.NodeInfo
	}{
		{"node step", []api.NodeInfo{{ID: "n1"}, {ID: "n2"}}},
		{"path step", []api.NodeInfo{{ID: "n1"}}},
	}
	for _, tc := range cases {
		c := &addProjectClient{spawnPickClient: spawnPickClient{nodes: tc.nodes}}
		m, n := openAddProject(t, c)
		m = pressKeys(m, keyMsg("esc"))
		if _, ok := addProjectOf(m); ok || len(m.main) != n || m.focused != leftSidebar {
			t.Errorf("%s, esc: top %#v stack %d focus %v, want the flow closed with the tree focused", tc.name, m.main.top(), len(m.main), m.focused)
		}
		if id := m.left.tree.cursorRowID(); id != "n1:p1" {
			t.Errorf("%s, esc: cursor on %q, want n1:p1 (the row the flow started from)", tc.name, id)
		}
	}
}

func TestAddProjectErrorFlashes(t *testing.T) {
	m := projectsTestModel()
	m, _ = upd(m, projectAddedMsg{err: errors.New("not a repository")})
	if m.flash != "add project: not a repository" {
		t.Errorf("flash = %q, want the add error", m.flash)
	}
}

func TestAddProjectSelectsNewProject(t *testing.T) {
	m := projectsTestModel()
	m.client = &addProjectClient{}
	m = selectRow(m, "n1:w2")
	m, _ = upd(m, projectAddedMsg{projectID: "n1:p", name: "new"})
	if m.flash != "added new" {
		t.Errorf("flash = %q, want added new", m.flash)
	}
	tree := append(m.left.tree.data, api.ProjectNode{
		ID: "n1:p", Name: "new", Kind: "git", Dir: "/new/.git", NodeID: "n1", NodeLabel: "home",
		Workspaces: []api.WorkspaceNode{{ID: "n1:w9", Dir: "/new", IsMain: true, Branch: "main"}},
	})
	m, _ = upd(m, projectsTreeMsg{tree: tree})
	if id := m.left.tree.cursorRowID(); id != "n1:p" {
		t.Errorf("the list with the new project: cursor on %q, want n1:p", id)
	}
}

func flowCount(m model) int {
	n := 0
	for _, c := range m.main {
		if _, ok := c.(flow); ok {
			n++
		}
	}
	return n
}

func TestAddProjectReplyAfterPresetSpawnKeepsOneFlow(t *testing.T) {
	c := &addProjectClient{}
	m := projectsTestModel()
	m.width, m.height = 120, 30
	m.client = c
	m = selectRow(m, "n1:p1")
	m = withFocus(m, leftSidebar)
	n := len(m.main)
	m, addCmd := upd(m, keyMsg("A"))
	m, spawnCmd := upd(m, keyMsg("s"))
	if !spawnOpen(m) {
		t.Fatal("s on a project row should open the preset spawn")
	}
	m = runAddProjectReplies(m, addCmd)
	m = runSpawnReplies(m, spawnCmd)
	if _, ok := addProjectOf(m); !ok || flowCount(m) != 1 || len(m.main) != n+1 {
		t.Errorf("add-project reply after the spawn: top %#v flows %d stack %d, want one add-project flow on %d", m.main.top(), flowCount(m), len(m.main), n)
	}
}

func TestPresetSpawnAfterAddProjectKeepsOneFlow(t *testing.T) {
	c := &addProjectClient{}
	m, n := openAddProject(t, c)
	m = withFocus(m, leftSidebar)
	m = selectRow(m, "n1:p1")
	m, cmd := upd(m, keyMsg("s"))
	m = runSpawnReplies(m, cmd)
	if !spawnOpen(m) || flowCount(m) != 1 || len(m.main) != n+1 {
		t.Errorf("spawn over add-project: top %#v flows %d stack %d, want one spawn flow on %d", m.main.top(), flowCount(m), len(m.main), n)
	}
}
