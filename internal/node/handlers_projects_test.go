package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/db"
	"github.com/MunifTanjim/argus/internal/projectreg"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func nodeWithRegistry(t *testing.T) *Node {
	t.Helper()
	d := newTestNode(t)
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "argus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	t.Setenv("HOME", os.TempDir())
	d.SetProjectRegistry(projectreg.New(sqlDB))
	return d
}

func TestAdoptSessionWorkspaceAndProjectList(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ctx := context.Background()

	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")

	d := nodeWithRegistry(t)
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{{
		AgentSessionID: "s1", Cwd: dir, Frontend: session.FrontendTmux,
	}})
	var id string
	for _, s := range d.reg.Snapshot() {
		id = s.ID
	}

	s, _ := d.reg.Get(id)
	d.adoptSessionWorkspace(ctx, s)

	got, _ := d.reg.Get(id)
	if got.WorkspaceID == "" {
		t.Fatal("session workspace_id not set")
	}

	res, err := d.handleProjectList(ctx, nil)
	if err != nil {
		t.Fatalf("handleProjectList: %v", err)
	}
	plr := res.(api.ProjectListResult)
	if len(plr.Projects) != 1 || plr.Projects[0].Kind != "git" {
		t.Fatalf("want 1 git project, got %+v", plr.Projects)
	}
	found := false
	for _, w := range plr.Projects[0].Workspaces {
		if w.ID == got.WorkspaceID {
			found = true
		}
	}
	if !found {
		t.Errorf("session workspace_id %q not found in project tree", got.WorkspaceID)
	}
}

func TestProjectForgetRefusesLiveSessions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d := nodeWithRegistry(t)
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{{
		AgentSessionID: "s1", Cwd: dir, Frontend: session.FrontendTmux,
	}})
	for _, s := range d.reg.Snapshot() {
		d.adoptSessionWorkspace(ctx, s)
	}
	projects, _ := d.projreg.Snapshot(ctx)
	raw, _ := json.Marshal(api.ProjectRef{ProjectID: projects[0].ID})

	if _, err := d.handleProjectForget(ctx, raw); rpcCode(err) != api.CodeInvalidRequest || !strings.Contains(err.Error(), "1 live session") {
		t.Errorf("forget with a live session: err = %v", err)
	}
	d.reg.ReconcileSessions("claude", nil)
	if _, err := d.handleProjectForget(ctx, raw); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if ps, _ := d.projreg.Snapshot(ctx); len(ps) != 0 {
		t.Errorf("the project should be forgotten: %+v", ps)
	}
}

func TestProjectListEmptyWithoutRegistry(t *testing.T) {
	d := newTestNode(t)
	res, err := d.handleProjectList(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(res.(api.ProjectListResult).Projects); got != 0 {
		t.Fatalf("want 0 projects without registry, got %d", got)
	}
}

func TestProjectNodesCarryGitError(t *testing.T) {
	nodes := newTestNode(t).toProjectNodes([]projectreg.Project{{ID: "p1", Kind: "git", Error: "worktree list: git missing"}})
	if nodes[0].Error != "worktree list: git missing" {
		t.Errorf("error = %q", nodes[0].Error)
	}
}

func TestSessionAddedOutsideScanGetsWorkspace(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")

	d := nodeWithRegistry(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, stop := d.reg.Subscribe()
	defer stop()
	go d.watchSessionWorkspacesLoop(ctx, events)

	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		Agent: "pi", AgentSessionID: "p1", Cwd: dir,
		Frontend: session.FrontendExternal, Input: session.InputAPI, Status: session.StatusAwaitingInput,
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := d.reg.Get(s.ID); got.WorkspaceID != "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("session added outside a scan never got a workspace")
}

func TestAdoptSessionWorkspaceRunsOnce(t *testing.T) {
	ctx := context.Background()
	d := nodeWithRegistry(t)
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{{AgentSessionID: "s1", Cwd: t.TempDir(), Frontend: session.FrontendTmux}})
	stale := d.reg.Snapshot()[0]

	d.adopting.Store(stale.ID, struct{}{})
	d.adoptSessionWorkspace(ctx, stale)
	if got, _ := d.reg.Get(stale.ID); got.WorkspaceID != "" {
		t.Fatalf("adopted during another adoption: workspace %q", got.WorkspaceID)
	}
	d.adopting.Delete(stale.ID)

	d.reg.SetWorkspaceID(stale.ID, "ws-earlier")
	d.adoptSessionWorkspace(ctx, stale)
	if got, _ := d.reg.Get(stale.ID); got.WorkspaceID != "ws-earlier" {
		t.Fatalf("a stale snapshot adopted again: workspace %q", got.WorkspaceID)
	}
}

func TestProjectAddHandler(t *testing.T) {
	ctx := context.Background()
	d := nodeWithRegistry(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "f.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	call := func(path string) (any, error) {
		raw, _ := json.Marshal(api.ProjectAddParams{Path: path})
		return d.handleProjectAdd(ctx, raw)
	}
	res, err := call("~/proj")
	if err != nil {
		t.Fatalf("~/proj: %v", err)
	}
	if r := res.(api.ProjectAddResult); r.ProjectID == "" || r.Name != "proj" {
		t.Errorf("result = %+v", r)
	}
	ps, _ := d.projreg.Snapshot(ctx)
	if len(ps) != 1 || ps[0].Workspaces[0].Dir != filepath.Join(home, "proj") {
		t.Errorf("project not recorded under home: %+v", ps)
	}

	for _, tc := range []struct{ path, msg string }{
		{"rel/dir", "path must be absolute"},
		{"  ", "path is required"},
		{file, "not a directory"},
		{filepath.Join(home, "missing"), "no such file"},
	} {
		_, err := call(tc.path)
		var rpc *api.RPCError
		if !errors.As(err, &rpc) || rpc.Code != api.CodeInvalidRequest || !strings.Contains(rpc.Message, tc.msg) {
			t.Errorf("%q: err = %v, want invalid-request containing %q", tc.path, err, tc.msg)
		}
	}
}

func TestProjectAddHandlerStoreFailureIsInternal(t *testing.T) {
	d := newTestNode(t)
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "argus.db"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.Close()
	d.SetProjectRegistry(projectreg.New(sqlDB))

	raw, _ := json.Marshal(api.ProjectAddParams{Path: t.TempDir()})
	_, err = d.handleProjectAdd(context.Background(), raw)
	var rpc *api.RPCError
	if !errors.As(err, &rpc) || rpc.Code != api.CodeInternalError {
		t.Fatalf("err = %v, want internal error", err)
	}
}
