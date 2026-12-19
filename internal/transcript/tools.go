package transcript

// ToolCategory groups tools that share an icon and a summary verb.
type ToolCategory int

const (
	CatOther ToolCategory = iota
	CatRead
	CatEdit
	CatWrite
	CatBash
	CatGrep
	CatGlob
	CatTask
	CatTodo
	CatSkill
	CatWeb
)

// ToolInfo is a tool's display name and category. An empty Display means the
// tool's own name is shown.
type ToolInfo struct {
	Display  string
	Category ToolCategory
}

// Agent names as recorded on sessions.
const (
	AgentClaude      = "claude"
	AgentCodex       = "codex"
	AgentAntigravity = "antigravity"
	AgentOpenCode    = "opencode"
	AgentPi          = "pi"
)

// tools holds each agent's tools. Lookup prefers the session's agent, so two
// agents may use one name for different tools.
var tools = map[string]map[string]ToolInfo{
	AgentClaude: {
		"Read":             {"", CatRead},
		"NotebookRead":     {"", CatRead},
		"Edit":             {"", CatEdit},
		"MultiEdit":        {"", CatEdit},
		"NotebookEdit":     {"", CatEdit},
		"Write":            {"", CatWrite},
		"Bash":             {"", CatBash},
		"BashOutput":       {"", CatBash},
		"KillShell":        {"", CatBash},
		"Grep":             {"", CatGrep},
		"Glob":             {"", CatGlob},
		"LS":               {"", CatGlob},
		"WebFetch":         {"", CatWeb},
		"WebSearch":        {"", CatWeb},
		"AskUserQuestion":  {"", CatOther},
		"ExitPlanMode":     {"", CatOther},
		"EnterPlanMode":    {"", CatOther},
		"TodoWrite":        {"", CatTodo},
		"TaskCreate":       {"Task Create", CatTodo},
		"TaskUpdate":       {"Task Update", CatTodo},
		"TaskList":         {"Task List", CatTodo},
		"TaskGet":          {"Task Get", CatTodo},
		"TaskOutput":       {"Task Output", CatBash},
		"TaskStop":         {"Task Stop", CatBash},
		"ToolSearch":       {"Tool Search", CatGrep},
		"LSP":              {"LSP", CatOther},
		"Task":             {"", CatTask}, // ItemSubagent: subagent view
		"Agent":            {"", CatTask}, // ItemSubagent: subagent view
		"Skill":            {"", CatSkill},
		"Workflow":         {"", CatOther},
		"Monitor":          {"", CatBash},
		"SendMessage":      {"Send Message", CatTask},
		"SubagentHandback": {"Subagent Handback", CatTask},
		"ListAgents":       {"List Agents", CatTask},
		"ScheduleWakeup":   {"Schedule Wakeup", CatOther},
		"EnterWorktree":    {"Enter Worktree", CatOther},
		"ExitWorktree":     {"Exit Worktree", CatOther},
	},
	AgentCodex: {
		"exec_command":             {"Exec Command", CatBash},
		"apply_patch":              {"Apply Patch", CatEdit},
		"update_plan":              {"Update Plan", CatOther},
		"view_image":               {"View Image", CatRead},
		"exec":                     {"Exec", CatBash},
		"request_user_input":       {"Question", CatOther},
		"request_user_input_async": {"Async Question", CatOther},
		"web_search":               {"Web Search", CatWeb},
		"wait_agent":               {"Wait Agent", CatTask},  // ItemSubagent: status view
		"close_agent":              {"Close Agent", CatTask}, // ItemSubagent: status view
		"spawn_agent":              {"Spawn Agent", CatTask}, // ItemSubagent: rendered by the subagent view
		"wait":                     {"Wait", CatBash},
		"clock.sleep":              {"Sleep", CatOther},
		"permissions":              {"Permissions", CatOther}, // approval prompts only
		// codex multi-agent v2: agents are addressed by path
		"collaboration.spawn_agent":     {"Spawn Agent", CatTask},
		"collaboration.wait_agent":      {"Wait Agent", CatTask},
		"collaboration.send_message":    {"Send Message", CatTask},
		"collaboration.followup_task":   {"Follow-up Task", CatTask},
		"collaboration.interrupt_agent": {"Interrupt Agent", CatTask},
		"collaboration.list_agents":     {"List Agents", CatTask},
		"Skill":                         {"", CatSkill}, // skill loads, shown like Claude's Skill rows
	},
	AgentOpenCode: {
		"read":      {"Read", CatRead},
		"edit":      {"Edit", CatEdit},
		"write":     {"Write", CatWrite},
		"bash":      {"Bash", CatBash},
		"shell":     {"Shell", CatBash},
		"execute":   {"Execute", CatBash},
		"grep":      {"Grep", CatGrep},
		"glob":      {"Glob", CatGlob},
		"webfetch":  {"Webfetch", CatWeb},
		"websearch": {"Websearch", CatWeb},
		"todowrite": {"Todo", CatTodo},
		"skill":     {"Skill", CatSkill},
		"task":      {"Task", CatTask},
		"subagent":  {"Subagent", CatTask},
		"question":  {"Question", CatOther},
	},
	AgentPi: {
		// Pi's built-ins share opencode's lowercase names and input shapes
		// (path/command/pattern keys), so the same renderers apply.
		"read":  {"Read", CatRead},
		"edit":  {"Edit", CatEdit},
		"write": {"Write", CatWrite},
		"bash":  {"Bash", CatBash},
		"grep":  {"Grep", CatGrep},
		"find":  {"Find", CatGlob},
		"ls":    {"Ls", CatGlob},
	},
	AgentAntigravity: {
		"run_command":                {"Run Command", CatBash},
		"grep_search":                {"Grep Search", CatGrep},
		"list_dir":                   {"List Dir", CatGlob},
		"view_file":                  {"View File", CatRead},
		"write_to_file":              {"Write to File", CatWrite},
		"replace_file_content":       {"Replace File Content", CatEdit},
		"multi_replace_file_content": {"Multi Replace File Content", CatEdit},
		"search_web":                 {"Search Web", CatWeb},
		"generate_image":             {"Generate Image", CatOther},
		"invoke_subagent":            {"Invoke Subagent", CatTask}, // ItemSubagent: rendered by the subagent view
		"define_subagent":            {"Define Subagent", CatTask},
		"manage_subagents":           {"Manage Subagents", CatTask},
		"manage_task":                {"Manage Task", CatOther},
		"ask_question":               {"Ask Question", CatOther},
		"ask_permission":             {"Ask Permission", CatOther},
		"list_permissions":           {"List Permissions", CatOther},
		"send_message":               {"Send Message", CatOther},
		"schedule":                   {"Schedule", CatOther},
	},
}

// toolLookupOrder is the search order when the agent is unknown.
var toolLookupOrder = []string{AgentClaude, AgentCodex, AgentOpenCode, AgentAntigravity, AgentPi}

// LookupTool resolves agent's entry for a tool. An unknown agent ("") falls back
// to any agent's entry, in toolLookupOrder. MCP tools (mcp__<server>__<tool>), named
// the same by every agent, resolve to CatOther with display "server › tool".
func LookupTool(agent, name string) (ToolInfo, bool) {
	info, _, ok := ResolveTool(agent, name)
	return info, ok
}

// ResolveTool is LookupTool that also returns the agent whose entry matched:
// "" for an MCP tool.
func ResolveTool(agent, name string) (info ToolInfo, owner string, ok bool) {
	if info, ok := tools[agent][name]; ok {
		return info, agent, true
	}
	if agent == "" {
		for _, a := range toolLookupOrder {
			if info, ok := tools[a][name]; ok {
				return info, a, true
			}
		}
	}
	if display, ok := MCPDisplayName(name); ok {
		return ToolInfo{Display: display, Category: CatOther}, "", true
	}
	return ToolInfo{}, "", false
}

// IsAgentRefTool reports whether name is a codex tool that refers to an
// existing subagent rather than spawning one.
func IsAgentRefTool(name string) bool {
	return name == "wait_agent" || name == "close_agent"
}
