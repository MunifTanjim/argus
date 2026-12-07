package transcript

import "testing"

func TestLookupToolAgentFirst(t *testing.T) {
	if got, ok := LookupTool("codex", "Skill"); !ok || got.Category != CatSkill {
		t.Errorf("codex Skill = %+v, %v", got, ok)
	}
	if got, ok := LookupTool("opencode", "read"); !ok || got != (ToolInfo{"Read", CatRead}) {
		t.Errorf("opencode read = %+v, %v", got, ok)
	}
	if _, ok := LookupTool("opencode", "run_command"); ok {
		t.Error("a known agent must not borrow another agent's tool")
	}
}

func TestLookupToolUnknownAgentOrder(t *testing.T) {
	if got, ok := LookupTool("", "find"); !ok || got != (ToolInfo{"Find", CatGlob}) {
		t.Errorf("find = %+v, %v", got, ok)
	}
	if got, ok := LookupTool("", "read"); !ok || got.Display != "Read" {
		t.Errorf("read = %+v, %v", got, ok)
	}
}

func TestLookupToolAppValuesWin(t *testing.T) {
	for _, n := range []string{"TaskOutput", "TaskStop"} {
		if got, _ := LookupTool("claude", n); got.Category != CatBash {
			t.Errorf("%s category = %v, want CatBash", n, got.Category)
		}
	}
}

func TestLookupToolMCP(t *testing.T) {
	want, _ := MCPDisplayName("mcp__srv__do")
	got, ok := LookupTool("claude", "mcp__srv__do")
	if !ok || got != (ToolInfo{want, CatOther}) {
		t.Errorf("mcp = %+v, %v", got, ok)
	}
}

func TestIsAgentRefTool(t *testing.T) {
	if !IsAgentRefTool("wait_agent") || !IsAgentRefTool("close_agent") || IsAgentRefTool("collaboration.wait_agent") {
		t.Error("only wait_agent and close_agent are agent refs")
	}
}
