package tui

import "github.com/MunifTanjim/argus/internal/transcript"

func categoryIcon(c transcript.ToolCategory) StyledIcon {
	switch c {
	case transcript.CatRead:
		return Icon.Tool.Read
	case transcript.CatEdit:
		return Icon.Tool.Edit
	case transcript.CatWrite:
		return Icon.Tool.Write
	case transcript.CatBash:
		return Icon.Tool.Bash
	case transcript.CatGrep:
		return Icon.Tool.Grep
	case transcript.CatGlob:
		return Icon.Tool.Glob
	case transcript.CatTask:
		return Icon.Tool.Task
	case transcript.CatTodo:
		return Icon.Tool.Todo
	case transcript.CatSkill:
		return Icon.Tool.Skill
	case transcript.CatWeb:
		return Icon.Tool.Web
	default:
		return Icon.Tool.Misc
	}
}

type toolMeta struct {
	display  string
	category transcript.ToolCategory
	detail   func(m model, it transcript.Entry, width int) string
}

// toolDetails holds each agent's detail renderers. Names, categories and the
// agent-aware lookup are in transcript.LookupTool. Tools without an entry fall
// back to the generic body.
var toolDetails = map[string]map[string]func(m model, it transcript.Entry, width int) string{
	transcript.AgentClaude: {
		"Read":             (model).readDetail,
		"NotebookRead":     (model).readDetail,
		"Edit":             (model).editToolDetail,
		"MultiEdit":        (model).editToolDetail,
		"NotebookEdit":     (model).editToolDetail,
		"Write":            (model).writeDetail,
		"Bash":             (model).bashDetail,
		"Grep":             (model).grepDetail,
		"Glob":             (model).globDetail,
		"LS":               (model).globDetail,
		"WebFetch":         (model).webDetail,
		"WebSearch":        (model).webDetail,
		"AskUserQuestion":  (model).askUserQuestionDetail,
		"TodoWrite":        (model).todoDetail,
		"TaskCreate":       (model).taskCreateDetail,
		"TaskUpdate":       (model).taskUpdateDetail,
		"Workflow":         (model).workflowDetail,
		"Monitor":          (model).bashDetail,
		"SendMessage":      (model).claudeSendMessageDetail,
		"SubagentHandback": (model).subagentHandbackDetail,
		"ToolSearch":       (model).toolSearchDetail,
		"TaskStop":         (model).taskStopDetail,
		"ScheduleWakeup":   (model).scheduleWakeupDetail,
		"EnterWorktree":    (model).enterWorktreeDetail,
		"ExitWorktree":     (model).exitWorktreeDetail,
		"ListAgents":       (model).resultOnlyDetail,
		"ExitPlanMode":     (model).exitPlanModeDetail,
		"Skill":            (model).skillDetail,
	},
	transcript.AgentCodex: {
		"exec_command":             (model).execCommandDetail,
		"apply_patch":              (model).applyPatchDetail,
		"update_plan":              (model).planDetail,
		"view_image":               (model).viewImageDetail,
		"exec":                     (model).codexExecDetail,
		"request_user_input":       (model).codexQuestionDetail,
		"request_user_input_async": (model).codexAsyncQuestionDetail,
		"web_search":               (model).webDetail,
		"wait_agent":               (model).waitAgentDetail,
		"close_agent":              (model).closeAgentDetail,
		"wait":                     (model).codexWaitCellDetail,
		"clock.sleep":              (model).codexSleepDetail,
		// codex multi-agent v2: agents are addressed by path
		"collaboration.wait_agent":      (model).codexV2WaitAgentDetail,
		"collaboration.send_message":    (model).codexAgentMessageDetail,
		"collaboration.followup_task":   (model).codexAgentMessageDetail,
		"collaboration.interrupt_agent": (model).codexInterruptAgentDetail,
		"collaboration.list_agents":     (model).codexListAgentsDetail,
		"Skill":                         (model).skillDetail,
	},
	transcript.AgentOpenCode: {
		"read":      (model).readDetail,
		"edit":      (model).editToolDetail,
		"write":     (model).writeDetail,
		"bash":      (model).bashDetail,
		"shell":     (model).bashDetail,
		"execute":   (model).opencodeExecuteDetail,
		"grep":      (model).grepDetail,
		"glob":      (model).globDetail,
		"webfetch":  (model).webDetail,
		"websearch": (model).webDetail,
		"todowrite": (model).todoDetail,
		"skill":     (model).opencodeSkillDetail,
		"task":      (model).opencodeTaskDetail,
		"subagent":  (model).opencodeTaskDetail,
		"question":  (model).opencodeQuestionDetail,
	},
	transcript.AgentPi: {
		// Pi's built-ins share opencode's lowercase names and input shapes
		// (path/command/pattern keys), so the same renderers apply.
		"read":  (model).readDetail,
		"edit":  (model).editToolDetail,
		"write": (model).writeDetail,
		"bash":  (model).bashDetail,
		"grep":  (model).grepDetail,
		"find":  (model).globDetail,
		"ls":    (model).globDetail,
	},
	transcript.AgentAntigravity: {
		"run_command":                (model).runCommandDetail,
		"grep_search":                (model).grepSearchDetail,
		"list_dir":                   (model).listDirDetail,
		"view_file":                  (model).viewFileDetail,
		"write_to_file":              (model).writeToFileDetail,
		"replace_file_content":       (model).replaceFileContentDetail,
		"multi_replace_file_content": (model).multiReplaceFileContentDetail,
		"search_web":                 (model).searchWebDetail,
		"generate_image":             (model).generateImageDetail,
		"define_subagent":            (model).defineSubagentDetail,
		"manage_subagents":           (model).manageSubagentsDetail,
		"manage_task":                (model).manageTaskDetail,
		"ask_question":               (model).askQuestionDetail,
		"ask_permission":             (model).askPermissionDetail,
		"list_permissions":           (model).listPermissionsDetail,
		"send_message":               (model).sendMessageDetail,
		"schedule":                   (model).scheduleDetail,
	},
}

// lookupTool resolves a tool's display name and category from transcript.LookupTool
// and its detail renderer from toolDetails. MCP tools share mcpDetail.
func lookupTool(agent, name string) (toolMeta, bool) {
	info, owner, ok := transcript.ResolveTool(agent, name)
	if !ok {
		return toolMeta{}, false
	}
	detail := toolDetails[owner][name]
	if owner == "" {
		detail = (model).mcpDetail
	}
	return toolMeta{display: info.Display, category: info.Category, detail: detail}, true
}
