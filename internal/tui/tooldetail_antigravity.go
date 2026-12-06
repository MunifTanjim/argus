package tui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// Strips the "Created At:"/"Completed At:" timestamp lines that prefix every
// antigravity tool result.
func agyResultBody(result string) string {
	lines := strings.Split(result, "\n")
	i := 0
	for i < len(lines) {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "Created At:") || strings.HasPrefix(t, "Completed At:") {
			i++
			continue
		}
		break
	}
	return strings.TrimLeft(strings.Join(lines[i:], "\n"), "\n")
}

// agy-legacy: agy 1.0.x appended these sentences to results; agy 1.5.25 does not.
var agyBoilerplate = []string{
	"If relevant, proactively run terminal commands to execute this code for the USER. Don't ask for permission.",
	"Do not output the path of this image to show to the user since the user can already see it. However, you can embed this image in artifacts for the USER's review.",
}

func stripAgyBoilerplate(s string) string {
	for _, b := range agyBoilerplate {
		s = strings.ReplaceAll(s, b, "")
	}
	return strings.TrimSpace(s)
}

func stripAgyReminder(s string) string {
	if i := strings.Index(s, "REMINDER:"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// Cuts the model instructions agy appends to a background-task body.
func stripAgyTaskInstructions(s string) string {
	if i := strings.Index(s, "YOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// agyDetail renders a current-format step error as the call's input plus an
// Error section, so a renderer that parses the result never sees the error
// text. Legacy ERROR_MESSAGE results still go to the renderer
// (agy-legacy: agy 1.0.x error type).
func agyDetail(fn func(model, transcript.Entry, int) string) func(model, transcript.Entry, int) string {
	return func(m model, it transcript.Entry, width int) string {
		if !it.ResultIsError {
			return fn(m, it, width)
		}
		msg, ok := strings.CutPrefix(agyResultBody(it.Result), "Encountered error in step execution:")
		if !ok {
			return fn(m, it, width)
		}
		in := it
		in.Result, in.ResultIsError = "", false
		var sb strings.Builder
		if body := fn(m, in, width); body != "" {
			sb.WriteString(body + "\n")
		}
		appendResult(&sb, it, width, m.renderToolText(strings.TrimSpace(msg), width))
		return strings.TrimRight(sb.String(), "\n")
	}
}

func appendResult(sb *strings.Builder, it transcript.Entry, width int, body string) {
	if strings.TrimSpace(body) == "" {
		return
	}
	if sb.Len() > 0 {
		if !strings.HasSuffix(sb.String(), "\n") {
			sb.WriteString("\n")
		}
		sb.WriteString(sectionRule(width) + "\n")
	}
	sb.WriteString(sectionLabel(resultLabelText(it), it.ResultIsError) + "\n")
	sb.WriteString(body)
}

func formatBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fk", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func (m model) runCommandDetail(it transcript.Entry, width int) string {
	var in struct {
		CommandLine string `json:"CommandLine"`
		Cwd         string `json:"Cwd"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.CommandLine != "" {
		if in.Cwd != "" {
			sb.WriteString(StyleDim.Render("# "+in.Cwd) + "\n")
		}
		sb.WriteString(StyleSecondaryBold.Render("$ "+in.CommandLine) + "\n")
	} else if it.ToolInput != "" {
		sb.WriteString(dumpLines(prettyJSON(it.ToolInput), width) + "\n")
	}

	if it.Result != "" {
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		sb.WriteString(sectionLabel(resultLabelText(it), it.ResultIsError) + "\n")
		sb.WriteString(m.runCommandResultBody(it.Result, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// Parses "Command exited with code N." / "Command output:" bodies, the legacy
// tab-indented "The command completed successfully." / "Output:" ones, and
// run_workflow's "Workflow … completed." / "Output:".
func (m model) runCommandResultBody(result string, width int) string {
	result = stripAgyTaskInstructions(result)
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimSuffix(ln, "\r")
	}
	outIdx, indent := -1, ""
	for i, ln := range lines {
		trimmed := strings.TrimLeft(ln, "\t")
		// agy-legacy: "Output:"/"Stdout:"/"Stderr:" and the tab indent are agy 1.0.x.
		if trimmed == "Output:" || trimmed == "Stdout:" || trimmed == "Stderr:" || trimmed == "Command output:" {
			outIdx, indent = i, ln[:len(ln)-len(trimmed)]
			break
		}
	}
	if outIdx < 0 {
		return dumpLines(stripLinePrefix(strings.Join(lines, "\n"), "\t"), width)
	}
	var headLines []string
	for _, ln := range stripLines(lines[:outIdx+1], indent) {
		if strings.TrimSpace(ln) != "" {
			headLines = append(headLines, ln)
		}
	}
	head := strings.Join(headLines, "\n")
	out := dumpLines(head, width)
	if outIdx+1 < len(lines) {
		body := strings.TrimRight(strings.Join(stripLines(lines[outIdx+1:], indent), "\n"), "\n")
		if body != "" {
			out += "\n" + m.renderToolText(body, width)
		}
	}
	return out
}

func stripLines(lines []string, prefix string) []string {
	out := make([]string, len(lines))
	for i, ln := range lines {
		out[i] = strings.TrimPrefix(ln, prefix)
	}
	return out
}

func stripLinePrefix(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimLeft(ln, prefix)
	}
	return strings.Join(lines, "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) grepSearchDetail(it transcript.Entry, width int) string {
	var in struct {
		Query           string `json:"Query"`
		SearchPath      string `json:"SearchPath"`
		IsRegex         bool   `json:"IsRegex"`
		CaseInsensitive bool   `json:"CaseInsensitive"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Query != "" {
		sb.WriteString(StyleSecondaryBold.Render(`"` + in.Query + `"`))
		if in.SearchPath != "" {
			sb.WriteString(StyleDim.Render(" in " + in.SearchPath))
		}
		var flags []string
		if in.IsRegex {
			flags = append(flags, "regex")
		}
		if in.CaseInsensitive {
			flags = append(flags, "case-insensitive")
		}
		if len(flags) > 0 {
			sb.WriteString(StyleDim.Render("  (" + strings.Join(flags, " · ") + ")"))
		}
	} else if it.ToolInput != "" {
		sb.WriteString(m.renderToolText(it.ToolInput, width))
	}

	appendResult(&sb, it, width, m.grepSearchResult(it.Result, width))
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) grepSearchResult(result string, width int) string {
	body := agyResultBody(result)
	if body == "" {
		return ""
	}
	var rows []string
	for _, ln := range strings.Split(body, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		var e struct {
			File        string `json:"File"`
			LineNumber  int    `json:"LineNumber"`
			LineContent string `json:"LineContent"`
		}
		if json.Unmarshal([]byte(ln), &e) == nil && e.File != "" {
			loc := fmt.Sprintf("%s:%d", e.File, e.LineNumber)
			rows = append(rows, StyleDim.Render(loc)+" "+strings.TrimSpace(e.LineContent))
		} else {
			rows = append(rows, ln)
		}
	}
	return hardWrap(strings.Join(rows, "\n"), width)
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) listDirDetail(it transcript.Entry, width int) string {
	var in struct {
		DirectoryPath string `json:"DirectoryPath"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.DirectoryPath != "" {
		sb.WriteString(StyleSecondary.Render(in.DirectoryPath))
	}
	appendResult(&sb, it, width, m.listDirResult(it.Result, width))
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) listDirResult(result string, width int) string {
	body := agyResultBody(result)
	if body == "" {
		return ""
	}
	var rows []string
	for _, ln := range strings.Split(body, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		var e struct {
			Name      string `json:"name"`
			IsDir     bool   `json:"isDir"`
			SizeBytes string `json:"sizeBytes"`
		}
		if json.Unmarshal([]byte(ln), &e) == nil && e.Name != "" {
			if e.IsDir {
				rows = append(rows, StyleSecondary.Render(e.Name+"/"))
				continue
			}
			row := e.Name
			if n, err := strconv.Atoi(e.SizeBytes); err == nil {
				row += "  " + StyleDim.Render(formatBytes(n))
			}
			rows = append(rows, row)
		} else {
			rows = append(rows, ln)
		}
	}
	return hardWrap(strings.Join(rows, "\n"), width)
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) viewFileDetail(it transcript.Entry, width int) string {
	var in struct {
		AbsolutePath string `json:"AbsolutePath"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.AbsolutePath != "" {
		sb.WriteString(StyleSecondary.Render(in.AbsolutePath) + "\n")
	}
	meta, content := splitViewFileResult(it.Result)
	if meta != "" {
		sb.WriteString(StyleDim.Render(meta) + "\n")
	}
	switch {
	case content != "":
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderToolText(content, width))
	case it.Result != "":
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderToolText(agyResultBody(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func splitViewFileResult(result string) (meta, content string) {
	body := agyResultBody(result)
	if body == "" {
		return "", ""
	}
	lines := strings.Split(body, "\n")
	var metaParts []string
	contentStart := -1
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(t, "Total Lines:"), strings.HasPrefix(t, "Total Bytes:"), strings.HasPrefix(t, "Showing lines"):
			metaParts = append(metaParts, t)
		case strings.HasPrefix(t, "The following code"):
			contentStart = i + 1
		}
		if contentStart >= 0 {
			break
		}
	}
	if contentStart >= 0 && contentStart < len(lines) {
		content = strings.TrimRight(strings.Join(lines[contentStart:], "\n"), "\n")
	}
	return strings.Join(metaParts, " · "), content
}

func (m model) readFileDetail(it transcript.Entry, width int) string {
	var in struct {
		Path      string `json:"Path"`
		StartLine int    `json:"StartLine"`
		EndLine   int    `json:"EndLine"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Path != "" {
		head := StyleSecondary.Render(in.Path)
		if in.StartLine > 0 || in.EndLine > 0 {
			head += StyleDim.Render(fmt.Sprintf("  (lines %d–%d)", in.StartLine, in.EndLine))
		}
		sb.WriteString(head + "\n")
	}
	meta, content := splitReadFileResult(it.Result)
	if meta != "" {
		sb.WriteString(StyleDim.Render(meta) + "\n")
	}
	if content != "" {
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderToolText(content, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// Splits a read_file body into its "Showing lines A-B of N" header and the
// numbered lines that follow.
func splitReadFileResult(result string) (meta, content string) {
	body := strings.TrimRight(agyResultBody(result), "\n")
	first, rest, _ := strings.Cut(body, "\n")
	if strings.HasPrefix(strings.TrimSpace(first), "Showing lines") {
		return strings.TrimSpace(first), rest
	}
	return "", body
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) writeToFileDetail(it transcript.Entry, width int) string {
	var in struct {
		TargetFile  string `json:"TargetFile"`
		Description string `json:"Description"`
		CodeContent string `json:"CodeContent"`
		Overwrite   bool   `json:"Overwrite"`
	}
	unmarshalInput(it.ToolInput, &in)
	return m.agyWriteDetail(it, width, in.TargetFile, in.Description, in.CodeContent, in.Overwrite)
}

func (m model) writeFileDetail(it transcript.Entry, width int) string {
	var in struct {
		Path      string `json:"Path"`
		Content   string `json:"Content"`
		Overwrite bool   `json:"Overwrite"`
	}
	unmarshalInput(it.ToolInput, &in)
	return m.agyWriteDetail(it, width, in.Path, "", in.Content, in.Overwrite)
}

func (m model) agyWriteDetail(it transcript.Entry, width int, path, desc, content string, overwrite bool) string {
	var sb strings.Builder
	if desc != "" {
		sb.WriteString(StyleDim.Render("# "+desc) + "\n")
	}
	if path != "" {
		head := StyleSecondary.Render(path)
		if overwrite {
			head += StyleDim.Render("  (overwrite)")
		}
		sb.WriteString(head + "\n")
	}
	if content != "" {
		sb.WriteString(sectionRule(width) + "\n")
		sb.WriteString(strings.Join(addedLines(content), "\n"))
	} else if it.ToolInput != "" {
		sb.WriteString(m.renderToolText(it.ToolInput, width))
	}
	appendResult(&sb, it, width, m.renderToolText(stripAgyBoilerplate(agyResultBody(it.Result)), width))
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) replaceFileContentDetail(it transcript.Entry, width int) string {
	var in struct {
		TargetFile         string `json:"TargetFile"`
		Description        string `json:"Description"`
		StartLine          int    `json:"StartLine"`
		EndLine            int    `json:"EndLine"`
		TargetContent      string `json:"TargetContent"`
		ReplacementContent string `json:"ReplacementContent"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Description != "" {
		sb.WriteString(StyleDim.Render("# "+in.Description) + "\n")
	}
	if in.TargetFile != "" {
		head := StyleSecondary.Render(in.TargetFile)
		if in.StartLine > 0 || in.EndLine > 0 {
			head += StyleDim.Render(fmt.Sprintf("  (lines %d–%d)", in.StartLine, in.EndLine))
		}
		sb.WriteString(head + "\n")
	}
	if in.TargetContent != "" || in.ReplacementContent != "" {
		sb.WriteString(sectionRule(width) + "\n")
		sb.WriteString(strings.Join(lineDiff(in.TargetContent, in.ReplacementContent), "\n"))
	} else if it.ToolInput != "" {
		sb.WriteString(m.renderToolText(it.ToolInput, width))
	}
	if it.ResultIsError {
		appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) multiReplaceFileContentDetail(it transcript.Entry, width int) string {
	var in struct {
		TargetFile        string `json:"TargetFile"`
		Description       string `json:"Description"`
		ReplacementChunks []struct {
			StartLine          int    `json:"StartLine"`
			EndLine            int    `json:"EndLine"`
			TargetContent      string `json:"TargetContent"`
			ReplacementContent string `json:"ReplacementContent"`
		} `json:"ReplacementChunks"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Description != "" {
		sb.WriteString(StyleDim.Render("# "+in.Description) + "\n")
	}
	if in.TargetFile != "" {
		head := StyleSecondary.Render(in.TargetFile)
		if n := len(in.ReplacementChunks); n > 0 {
			head += StyleDim.Render(fmt.Sprintf("  (%d edits)", n))
		}
		sb.WriteString(head + "\n")
	}
	if len(in.ReplacementChunks) > 0 {
		sb.WriteString(sectionRule(width))
		for i, c := range in.ReplacementChunks {
			sb.WriteString("\n" + StyleDim.Render(fmt.Sprintf("─── edit %d (lines %d–%d) ───", i+1, c.StartLine, c.EndLine)) + "\n")
			sb.WriteString(strings.Join(lineDiff(c.TargetContent, c.ReplacementContent), "\n"))
		}
	} else if it.ToolInput != "" {
		sb.WriteString(m.renderToolText(it.ToolInput, width))
	}
	if it.ResultIsError {
		appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) editFileDetail(it transcript.Entry, width int) string {
	type edit struct {
		Target      string `json:"Target"`
		Replacement string `json:"Replacement"`
	}
	var in struct {
		Path string `json:"Path"`
		edit
		Edits []edit `json:"Edits"`
	}
	unmarshalInput(it.ToolInput, &in)
	edits := in.Edits
	if len(edits) == 0 && (in.Target != "" || in.Replacement != "") {
		edits = []edit{in.edit}
	}

	var sb strings.Builder
	if in.Path != "" {
		head := StyleSecondary.Render(in.Path)
		if n := len(edits); n > 1 {
			head += StyleDim.Render(fmt.Sprintf("  (%d edits)", n))
		}
		sb.WriteString(head + "\n")
	}
	switch {
	case len(edits) == 1:
		sb.WriteString(sectionRule(width) + "\n")
		sb.WriteString(strings.Join(lineDiff(edits[0].Target, edits[0].Replacement), "\n") + "\n")
	case len(edits) > 1:
		sb.WriteString(sectionRule(width))
		for i, e := range edits {
			sb.WriteString("\n" + StyleDim.Render(fmt.Sprintf("─── edit %d ───", i+1)) + "\n")
			sb.WriteString(strings.Join(lineDiff(e.Target, e.Replacement), "\n"))
		}
		sb.WriteString("\n")
	case it.ToolInput != "":
		sb.WriteString(m.renderToolText(it.ToolInput, width) + "\n")
	}
	appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) searchWebDetail(it transcript.Entry, width int) string {
	var in struct {
		Query  string `json:"query"`
		Domain string `json:"domain"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Query != "" {
		sb.WriteString(StyleSecondaryBold.Render(`"` + in.Query + `"`))
		if in.Domain != "" {
			sb.WriteString(StyleDim.Render("  " + in.Domain))
		}
	}
	body := agyResultBody(it.Result)
	if idx := strings.Index(body, "returned the following summary:"); idx >= 0 {
		body = strings.TrimSpace(body[idx+len("returned the following summary:"):])
	}
	if body != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n" + sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderMD(body, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) generateImageDetail(it transcript.Entry, width int) string {
	var in struct {
		Prompt      string `json:"Prompt"`
		ImageName   string `json:"ImageName"`
		AspectRatio string `json:"AspectRatio"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.ImageName != "" {
		head := StyleSecondaryBold.Render(in.ImageName)
		if in.AspectRatio != "" {
			head += StyleDim.Render("  (" + in.AspectRatio + ")")
		}
		sb.WriteString(head + "\n")
	}
	if in.Prompt != "" {
		sb.WriteString(StyleDim.Render("# "+in.Prompt) + "\n")
	}
	appendResult(&sb, it, width, m.renderToolText(agyImageResult(it.Result), width))
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func agyImageResult(result string) string {
	body := stripAgyBoilerplate(agyResultBody(result))
	var keep []string
	for _, ln := range strings.Split(body, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "Using prompt:") {
			continue
		}
		keep = append(keep, t)
	}
	return strings.Join(keep, "\n")
}

func (m model) defineSubagentDetail(it transcript.Entry, width int) string {
	// json matches keys case-insensitively, so name/description also take the
	// current PascalCase keys; system_prompt needs its own field.
	// agy-legacy: system_prompt and the enable_* flags are agy 1.0.x keys.
	var in struct {
		Name                string `json:"name"`
		Description         string `json:"description"`
		SystemPrompt        string `json:"system_prompt"`
		SystemPromptPascal  string `json:"SystemPrompt"`
		EnableWriteTools    *bool  `json:"enable_write_tools"`
		EnableMCPTools      *bool  `json:"enable_mcp_tools"`
		EnableSubagentTools *bool  `json:"enable_subagent_tools"`
	}
	unmarshalInput(it.ToolInput, &in)
	prompt := in.SystemPrompt
	if prompt == "" {
		prompt = in.SystemPromptPascal
	}

	var sb strings.Builder
	if in.Name != "" {
		sb.WriteString(StyleSecondaryBold.Render(in.Name) + "\n")
	}
	if in.Description != "" {
		sb.WriteString(wrapDim(in.Description, width) + "\n")
	}
	// Only legacy calls carry the enable_* flags.
	if in.EnableWriteTools != nil || in.EnableMCPTools != nil || in.EnableSubagentTools != nil {
		var tools []string
		if in.EnableWriteTools != nil && *in.EnableWriteTools {
			tools = append(tools, "write")
		}
		if in.EnableMCPTools != nil && *in.EnableMCPTools {
			tools = append(tools, "mcp")
		}
		if in.EnableSubagentTools != nil && *in.EnableSubagentTools {
			tools = append(tools, "subagent")
		}
		label := "none"
		if len(tools) > 0 {
			label = strings.Join(tools, " · ")
		}
		sb.WriteString(StyleDim.Render("tools: "+label) + "\n")
	}
	if prompt != "" {
		sb.WriteString(sectionRule(width) + "\n")
		sb.WriteString(StyleSecondaryBold.Render("System Prompt") + "\n")
		sb.WriteString(m.renderMD(prompt, width))
	}
	if it.ResultIsError {
		appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) manageSubagentsDetail(it transcript.Entry, width int) string {
	var in struct {
		Action string `json:"Action"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Action != "" {
		sb.WriteString(StyleSecondaryBold.Render(in.Action))
	}
	if body := agyResultBody(it.Result); body != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n" + sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderToolText(body, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) manageTaskDetail(it transcript.Entry, width int) string {
	var in struct {
		Action string `json:"Action"`
		TaskID string `json:"TaskId"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Action != "" {
		head := StyleSecondaryBold.Render(in.Action)
		if in.TaskID != "" {
			head += StyleDim.Render("  " + in.TaskID)
		}
		sb.WriteString(head)
	}
	if body := stripAgyReminder(agyResultBody(it.Result)); body != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n" + sectionRule(width) + "\n")
		}
		sb.WriteString(dumpLines(body, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) askQuestionDetail(it transcript.Entry, width int) string {
	var in struct {
		Questions []struct {
			Question    string   `json:"question"`
			MultiSelect bool     `json:"is_multi_select"`
			Options     []string `json:"options"`
		} `json:"questions"`
	}
	unmarshalInput(it.ToolInput, &in)
	if len(in.Questions) == 0 {
		return m.genericToolBody(it, width)
	}
	answers := parseAgyAnswers(agyResultBody(it.Result))

	blocks := make([]string, 0, len(in.Questions))
	for qi, q := range in.Questions {
		var b strings.Builder
		b.WriteString(StyleAccentBold.Render(Icon.Chat.Glyph+" Agent is asking") + "\n")
		if q.Question != "" {
			b.WriteString(m.renderMD(q.Question, width-2))
		}
		ans := answers[qi]
		for _, opt := range q.Options {
			isChosen := ans != "" && strings.Contains(ans, opt)
			var mark string
			if q.MultiSelect {
				if isChosen {
					mark = "[x] "
				} else {
					mark = "[ ] "
				}
			} else if isChosen {
				mark = lipgloss.NewStyle().Foreground(ColorAccent).Render("◉") + " "
			} else {
				mark = StyleDim.Render("○") + " "
			}
			label := StyleSecondary.Render(opt)
			if isChosen {
				label = StylePrimaryBold.Render(opt)
			}
			b.WriteString("\n" + mark + label)
		}
		blocks = append(blocks, b.String())
	}
	return strings.Join(blocks, "\n"+sectionRule(width)+"\n")
}

func parseAgyAnswers(result string) map[int]string {
	out := map[int]string{}
	for _, ln := range strings.Split(result, "\n") {
		ln = strings.TrimSpace(ln)
		if len(ln) < 3 || ln[0] != 'A' {
			continue
		}
		colon := strings.IndexByte(ln, ':')
		if colon < 0 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(ln[1:colon]))
		if err != nil {
			continue
		}
		out[n-1] = strings.TrimSpace(ln[colon+1:])
	}
	return out
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) askPermissionDetail(it transcript.Entry, width int) string {
	var in struct {
		Action string `json:"Action"`
		Target string `json:"Target"`
		Reason string `json:"Reason"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Action != "" {
		title := in.Action
		if in.Target != "" {
			title += "(" + in.Target + ")"
		}
		sb.WriteString(StyleSecondaryBold.Render(title) + "\n")
	}
	if in.Reason != "" {
		sb.WriteString(wrapDim(in.Reason, width))
	}
	appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	return strings.TrimRight(sb.String(), "\n")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func (m model) listPermissionsDetail(it transcript.Entry, width int) string {
	body := agyResultBody(it.Result)
	if body == "" {
		return m.genericToolBody(it, width)
	}
	return m.renderToolText(body, width)
}

func (m model) sendMessageDetail(it transcript.Entry, width int) string {
	var in struct {
		Message   string `json:"Message"`
		Recipient string `json:"Recipient"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Recipient != "" {
		sb.WriteString(StyleSecondaryBold.Render("→ "+in.Recipient) + "\n")
	}
	if in.Message != "" {
		sb.WriteString(m.renderMD(in.Message, width))
	} else if it.ToolInput != "" {
		sb.WriteString(m.renderToolText(it.ToolInput, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) scheduleDetail(it transcript.Entry, width int) string {
	var in struct {
		DurationSeconds json.RawMessage `json:"DurationSeconds"` // number; agy-legacy: a string in agy 1.0.x
		Prompt          string          `json:"Prompt"`
		TimerCondition  string          `json:"TimerCondition"`
		CronExpression  string          `json:"CronExpression"`
		IsDaemon        bool            `json:"IsDaemon"`
	}
	unmarshalInput(it.ToolInput, &in)
	dur := strings.Trim(string(in.DurationSeconds), `"`)
	if dur == "null" {
		dur = ""
	}

	var sb strings.Builder
	if dur != "" {
		head := StyleSecondaryBold.Render("Timer " + dur + "s")
		if in.TimerCondition != "" {
			head += StyleDim.Render("  (condition: " + in.TimerCondition + ")")
		}
		sb.WriteString(head + "\n")
	}
	if in.CronExpression != "" {
		head := StyleSecondaryBold.Render("Cron " + in.CronExpression)
		if in.IsDaemon {
			head += StyleDim.Render("  (daemon)")
		}
		sb.WriteString(head + "\n")
	}
	if in.Prompt != "" {
		sb.WriteString(StyleDim.Render("# "+in.Prompt) + "\n")
	}
	appendResult(&sb, it, width, m.renderToolText(stripAgyTaskInstructions(agyResultBody(it.Result)), width))
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) updateStepsDetail(it transcript.Entry, width int) string {
	var in struct {
		Steps []struct {
			Title  string `json:"title"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	unmarshalInput(it.ToolInput, &in)
	if len(in.Steps) == 0 {
		return m.genericToolBody(it, width)
	}
	var rows []string
	for _, s := range in.Steps {
		rows = append(rows, taskRow(s.Status, s.Title))
	}
	return strings.Join(rows, "\n")
}

func (m model) runWorkflowDetail(it transcript.Entry, width int) string {
	var in struct {
		Description string `json:"Description"`
		Script      string `json:"Script"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	if in.Description != "" {
		sb.WriteString(StyleDim.Render("# "+in.Description) + "\n")
	}
	if in.Script != "" {
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		script := strings.TrimRight(in.Script, "\n")
		if out, ok := newCodeHighlighter(m.hasDark, "python").highlight(script); ok {
			script = strings.TrimRight(out, "\n")
		}
		sb.WriteString(hardWrap(script, width) + "\n")
	} else if in.Description == "" && it.ToolInput != "" {
		sb.WriteString(m.renderToolText(it.ToolInput, width) + "\n")
	}
	if it.Result != "" {
		appendResult(&sb, it, width, m.runCommandResultBody(agyResultBody(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// agySwarmJSON decodes a swarm-family result body (JSON after the preamble).
func agySwarmJSON(result string, v any) bool {
	return json.Unmarshal([]byte(agyResultBody(result)), v) == nil
}

func (m model) swarmDetail(it transcript.Entry, width int) string {
	var in struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		Title  string `json:"title"`
		Brief  string `json:"brief"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	head := StyleSecondaryBold.Render(in.Action)
	for _, v := range []string{in.Name, in.Title} {
		if v != "" {
			head += " " + v
		}
	}
	sb.WriteString(head + "\n")
	if in.Brief != "" {
		sb.WriteString(m.renderMD(in.Brief, width) + "\n")
	}
	// note and open_board are instructions to the model, not reader signal.
	var res map[string]any
	if agySwarmJSON(it.Result, &res) {
		var rows []string
		for _, k := range []string{"status", "model_display_name", "conversation_id"} {
			if v, ok := res[k].(string); ok && v != "" {
				rows = append(rows, StyleDim.Render(k+": ")+v)
			}
		}
		appendResult(&sb, it, width, strings.Join(rows, "\n"))
	} else {
		appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) postMessageDetail(it transcript.Entry, width int) string {
	var in struct {
		Text string `json:"text"`
	}
	unmarshalInput(it.ToolInput, &in)
	var res struct {
		Seq int `json:"seq"`
	}

	var sb strings.Builder
	if agySwarmJSON(it.Result, &res) && res.Seq > 0 {
		sb.WriteString(StyleDim.Render("posted as #"+strconv.Itoa(res.Seq)) + "\n")
	}
	if in.Text != "" {
		sb.WriteString(m.renderMD(in.Text, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) readBoardDetail(it transcript.Entry, width int) string {
	var in struct {
		Since int `json:"since"`
	}
	unmarshalInput(it.ToolInput, &in)
	var res struct {
		Messages []struct {
			Seq   int    `json:"seq"`
			Agent string `json:"agent"`
			Text  string `json:"text"`
			Time  string `json:"time"`
		} `json:"messages"`
	}

	var sb strings.Builder
	sb.WriteString(StyleDim.Render("after #"+strconv.Itoa(in.Since)) + "\n")
	if !agySwarmJSON(it.Result, &res) {
		appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
		return strings.TrimRight(sb.String(), "\n")
	}
	if len(res.Messages) == 0 {
		sb.WriteString(StyleDim.Render("no new messages"))
	}
	for i, msg := range res.Messages {
		if i > 0 {
			sb.WriteString("\n")
		}
		head := StyleSecondaryBold.Render("#" + strconv.Itoa(msg.Seq) + " " + msg.Agent)
		if msg.Time != "" {
			head += StyleDim.Render("  " + msg.Time)
		}
		sb.WriteString(head + "\n" + m.renderMD(msg.Text, width) + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) swarmWaitDetail(it transcript.Entry, width int) string {
	var in struct {
		Since        int  `json:"since"`
		MentionsOnly bool `json:"mentions_only"`
	}
	unmarshalInput(it.ToolInput, &in)

	var sb strings.Builder
	head := "after #" + strconv.Itoa(in.Since)
	if in.MentionsOnly {
		head += ", mentions only"
	}
	sb.WriteString(StyleDim.Render(head) + "\n")
	appendResult(&sb, it, width, m.renderToolText(agyResultBody(it.Result), width))
	return strings.TrimRight(sb.String(), "\n")
}
