# Antigravity tool shapes

Empirical shapes of Antigravity (`agy`) tool calls and results, captured from
`~/.gemini/antigravity-cli/brain/*/.system_generated/logs/transcript_full.jsonl` — not an official spec; treat unlisted fields as possible.

Renderers: `internal/tui/tooldetail_antigravity.go`, `app/lib/ui/tool_detail_antigravity.dart`.

There are two generations. The **current** shapes are from agy 1.5.25. The
**legacy** shapes (agy 1.0.x, July 2026) still appear in old conversations in
history, so renderers keep both.

Every code path and test that exists only for agy 1.0.x carries the tag
`agy-legacy`. To drop agy 1.0.x support, search for the tag:

```sh
grep -rn agy-legacy internal app/lib app/test
```

## Envelope (current, agy 1.5.x)

A `PLANNER_RESPONSE` line carries `tool_calls: [{name, args}]`. One line can
carry **several** calls. Their results are the next lines that are not
`USER_INPUT`/`PLANNER_RESPONSE`, in call order: result N belongs to call N.

Every result line has `type: "GENERIC"`; the tool is known only from the call.
`status` is `DONE`, `RUNNING` (background task), or `ERROR`. An errored result
also carries `error: "<message>"`, and its `content` is
`Encountered error in step execution: <message>` after the preamble.

A `PLANNER_RESPONSE` line also carries `model` (slug, e.g.
`gemini-4-hydrogen-low`), `input_tokens`, `cache_read_tokens`, and
`output_tokens`.

`args` carries `toolSummary` on some tools (`run_command`); `toolAction` is
gone. `toolSummary` drives the collapsed-row preview when present.

Result `content` begins with the timestamp preamble
(`Created At:` / `Completed At:`), as before. `Completed At:` is absent for
background tasks.

## Current tools

### run_command

```json
{ "CommandLine": "echo hi", "Cwd": "/repo", "WaitMsBeforeAsync": 5000,
  "NotificationTimeoutSeconds": 60, "toolSummary": "Echo hi" }
```

`Cwd` and `NotificationTimeoutSeconds` are optional. Result body:

```
Command exited with code 0.

Command output:
hi\r
```

Output lines can end in `\r`. A background command gives the background-task
body (see `schedule`).

### read_file

```json
{ "Path": "/a.go", "StartLine": 1, "EndLine": 40 }
```

`StartLine`/`EndLine` are optional. Result body:

```
Showing lines 1-2 of 2
1: Hello from Antigravity!
2: Line 2: updated
```

### write_file

```json
{ "Path": "/a.txt", "Content": "hello\n", "Overwrite": true }
```

Result body: `Created file.`

### edit_file

Single edit:

```json
{ "Path": "/a.txt", "Target": "Line 2: initial", "Replacement": "Line 2: new",
  "AllowMultiple": false }
```

Several edits in one atomic call:

```json
{ "Path": "/a.txt", "Edits": [ { "Target": "…", "Replacement": "…", "AllowMultiple": false } ] }
```

Result body: `Made 1 replacement in /a.txt starting at line 2 (+1/-1 lines).`

### update_steps

```json
{ "steps": [ { "title": "Run web search", "status": "in_progress" },
             { "title": "Ask a question", "status": "pending" } ] }
```

`status` is `pending`, `in_progress`, or `done`. Result body: `OK`.

### search_web

```json
{ "query": "tmux passthrough" }
```

Result body: `The search for "…" returned the following summary:` then markdown.

### invoke_subagent

```json
{ "TypeName": "demo_echo", "Role": "Echo Tester", "Prompt": "Say hello.",
  "Model": "flash_lite" }
```

A flat object now (legacy wrapped it in `Subagents: [...]`). Result body:

```
Created the following subagent:
{ "conversationId": "…", "logAbsoluteUri": "file:///…/transcript.jsonl", "workspaceUris": ["file:///…"] }
The subagent will send you a message when it has completed its task …
```

### define_subagent

```json
{ "Name": "demo_echo", "Description": "…", "SystemPrompt": "…" }
```

Keys are PascalCase now (legacy: `name`, `description`, `system_prompt`).
Result body: `Subagent "demo_echo" defined successfully. It can now be invoked via invoke_subagent.`

### manage_subagents

```json
{ "Action": "list" }
```

Result body: `You have 0 active subagent(s):` then a JSON array.

### manage_task

```json
{ "Action": "list" }
```

Result body is free-form, e.g. `No background tasks are currently running.`

### run_workflow

```json
{ "Description": "Simple demo workflow", "Script": "return {\"message\": \"hi\"}",
  "WaitMsBeforeAsync": 5000 }
```

`Script` is Python. Result body:

```
Workflow "Simple demo workflow" completed.
Output:
{'message': 'hi'}
```

### schedule — background task

Timer:

```json
{ "DurationSeconds": 60, "Prompt": "60s timer finished" }
```

Recurring:

```json
{ "CronExpression": "*/3 * * * *", "IsDaemon": true, "Prompt": "[monitor] tick" }
```

`DurationSeconds` is a **number** now (legacy: string). Result `status` is
`RUNNING`; body (no `Completed At:`):

```
Tool is running as a background task with task id: <conv>/task-6
Task Description: Timer: 1m, Prompt: 60s timer finished
Task logs are available at: file://…/task-6.log
YOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: …
```

A cron task's description is `Cron: */3 * * * *, Prompt: …`. Text from
`YOU MUST TAKE` on is model instruction, not reader signal.

### ask_question

Same as legacy: `{ "questions": [ { "question", "is_multi_select", "options": [string] } ] }`.
Result body adds a `Duration: 4m15s` line before the `A<n>: <answer>` lines.
A skipped question reads `A2: User Skipped`. A cancelled call is an `ERROR`
result with `"error": "user cancelled ask_question"`.

#### Answering from argus

argus hooks PreToolUse and PostToolUse with matcher `ask_question`. The
PreToolUse payload has `stepIdx` and `toolCall {id, name, args}`. PostToolUse
adds `result` and `error`, and fires for an answer, a skip, and a cancel.

Only `agy server` can take an answer from outside the terminal. It is hidden
and opt-in in 1.5.25:

```
AGY_ENABLE_SHARED_SERVER=1 agy server start|status|stop|restart|run
```

An agy started with `AGY_ENABLE_SHARED_SERVER=1` while the server runs attaches
to it. The server then runs the session's hooks, so a hook's parent pid is the
server pid. A session started before the server, or without the variable, runs
its own hooks. argus uses this to pick the card (`servesHook`):

- attached: a question card, answered through the server;
- not attached, or no server: a `terminal` card.

The server writes `daemon/cli-server.json` (`pid`, `port`, `csrfToken`, and
more) and serves Connect JSON RPCs on `127.0.0.1:<port>`. Every call needs the
header `x-antigravity-csrf-token`. Respond uses two calls on
`/exa.language_server_pb.LanguageServerService/`:

```json
// GetCascadeTrajectorySteps: find the step with type
// CORTEX_STEP_TYPE_ASK_QUESTION and status CORTEX_STEP_STATUS_WAITING.
{ "cascadeId": "<conversation id>" }
// step.metadata.sourceTrajectoryStepInfo = { "trajectoryId", "stepIndex" }
// step.askQuestion.questions = [ { "question", "options": [ { "id", "text" } ], "isMultiSelect" } ]

// HandleCascadeUserInteraction: answer it.
{ "cascadeId": "<conversation id>",
  "interaction": { "trajectoryId": "…", "stepIndex": 2,
    "askQuestion": { "responses": [
      { "question": "Pick fruits", "selectedOptionIds": ["1", "3"] },
      { "question": "Pick a color", "writeInResponse": "Purple" },
      { "question": "Pick a size", "skipped": true } ] } } }
// or "askQuestion": { "cancelled": true }
```

The terminal then shows "Answered from another device."

### send_message

Keeps the legacy shape.

### swarm — coordinator only

The `/swarm` slash command enables it. One tool, many actions:

```json
{ "action": "title", "title": "demo two-file summary" }
{ "action": "add", "name": "summarizer-1", "brief": "Read … Post `@coordinator [done] <summary>` …" }
```

Other actions (from the model's own description, not yet captured): `brief`,
`status`, `models`, `model`, `kill`, `share`, `branch`.

Result bodies are JSON after the preamble:

```
{"status":"titled","title":"demo two-file summary"}
{"status":"added","name":"summarizer-1","model":"gemini-4-hydrogen-low",
 "model_display_name":"Gemini 4 Hydrogen (Low)","conversation_id":"26bc1690-…",
 "open_board":"Run /swarm board …","note":"The brief is on the board as #1, …"}
```

Each member runs in its own conversation (`conversation_id`), so an `add` call
becomes a drillable subagent entry (see `linkSwarmMember`).

### post_message, read_board, swarm_wait — swarm board

Coordinator and members share one message board.

```json
{ "text": "@coordinator [done] Both files summarized." }   // post_message
{ "since": 3 }                                            // read_board
{ "since": 4, "mentions_only": true }                     // swarm_wait
```

Result bodies after the preamble:

- `post_message`: `{"status":"posted","seq":6}`
- `read_board`: `{"messages":[{"seq":4,"agent":"summarizer-1","text":"…","time":"2026-12-05 23:04:21","request_id":"…"}],"head":4}`
- `swarm_wait`: `Waiting for a message that calls on you by name, or on @all posted after #4.`

## Conversation flow (current)

A subagent or swarm member conversation has no `USER_INPUT`. Its task arrives
as a `SYSTEM_MESSAGE`:

```
<SYSTEM_MESSAGE>
[Message] timestamp=… sender=<parent conversation id> priority=MESSAGE_PRIORITY_HIGH content=<task>
</SYSTEM_MESSAGE>
```

`sender=system` marks a runtime notice (for example `[swarm] new board message #4`).
Replies from children and finished background tasks reach the parent the same
way (`sender=<child id>` or `sender=<conv>/task-6`).

A `CHECKPOINT` line is agy's context-compaction summary. It starts with
`{{ CHECKPOINT N }}` and a bold truncation notice, and ends with a
`**IMPORTANT: … DO NOT ACKNOWLEDGE THIS CHECKPOINT MESSAGE …**` instruction to
the model. It becomes a compact row (`checkpointSummary` keeps only the body)
and closes the turn before it.

Each `SYSTEM_MESSAGE` becomes a system row (`systemEntry`): the label is
`Message from <sender>`, `System notice` (`sender=system`), or
`System message` (no `[Message]` header), and the detail is the content.

---

# Legacy shapes (agy 1.0.x)

A legacy `PLANNER_RESPONSE` line carries exactly one call. The result line's
`type` is a RESULT kind (`RUN_COMMAND`, `VIEW_FILE`, …) and an errored call's
result has `type: "ERROR_MESSAGE"`. Every legacy `args` object also carries
`toolAction` and `toolSummary`.

Some legacy results append boilerplate (stripped by `stripAgyBoilerplate`):
`If relevant, proactively run terminal commands …` and
`Do not output the path of this image …`. Legacy `CODE_ACTION` diffs are
wrapped in `[diff_block_start]` … `[diff_block_end]`.


## run_command — result `RUN_COMMAND`

```json
{ "CommandLine": "git status", "Cwd": "/repo", "WaitMsBeforeAsync": 5000 }
```

Result body (after preamble), tab-indented; `Output:` may instead be
`Stdout:`/`Stderr:`:

```
				The command completed successfully.      (or: The command failed with exit code: N)
				Output:
				<command output, verbatim>
```

Background variant (long-running; no `Completed At:`):

```
Tool is running as a background task with task id: <conv>/task-39
Task Description: <cmd>
Task logs are available at: file://…/task-39.log
```

## grep_search — result `GREP_SEARCH`

```json
{ "Query": "probe", "SearchPath": "/repo", "IsRegex": false,
  "CaseInsensitive": true, "MatchPerLine": true }
```

Result body: one JSON object per line —
`{"File": "...", "LineNumber": 41, "LineContent": "..."}`.

## list_dir — result `LIST_DIRECTORY`

```json
{ "DirectoryPath": "/repo" }
```

Result body: one JSON object per line — `{"name": "...", "isDir": true}` for
directories, `{"name": "...", "sizeBytes": "2365"}` for files (`sizeBytes` is a
**string**).

## view_file — result `VIEW_FILE` (or `ERROR_MESSAGE`)

```json
{ "AbsolutePath": "/a.go", "IsSkillFile": false }
```

Result body:

```
File Path: `file:///a.go`
Total Lines: 21
Total Bytes: 17924
Showing lines 1 to 21
The following code has been modified to include a line number before every line, …
1: package main
2: func main() {}
```

## write_to_file — result `CODE_ACTION`

```json
{ "TargetFile": "/a.md", "CodeContent": "# Title\n…", "Description": "…",
  "Overwrite": true,
  "ArtifactMetadata": { "RequestFeedback": false, "Summary": "…", "UserFacing": false } }
```

Result body: `Created file file:///a.md with requested content.` (+ boilerplate).

## replace_file_content — result `CODE_ACTION`

```json
{ "TargetFile": "/a.md", "Description": "…", "Instruction": "…",
  "StartLine": 6, "EndLine": 11, "AllowMultiple": false,
  "TargetContent": "…old…", "ReplacementContent": "…new…" }
```

Result body: `The following changes were made … to: /a.md.` then a
`[diff_block_start]`-wrapped unified diff.

## multi_replace_file_content — result `CODE_ACTION`

```json
{ "TargetFile": "/a.md", "Description": "…", "Instruction": "…",
  "ArtifactMetadata": { "RequestFeedback": false, "Summary": "…", "UserFacing": false },
  "ReplacementChunks": [
    { "StartLine": 3, "EndLine": 4, "AllowMultiple": false,
      "TargetContent": "…", "ReplacementContent": "…" }
  ] }
```

Result body: same as `replace_file_content`.

## search_web — result `SEARCH_WEB`

```json
{ "query": "antigravity probe hook", "domain": "" }
```

Result body: `The search for "…" returned the following summary:` then a markdown
summary.

## generate_image — result `GENERATE_IMAGE`

```json
{ "Prompt": "A sleek … logo", "ImageName": "antigravity_logo", "AspectRatio": "1:1" }
```

Result body: `Using prompt: …` / `Generated image is saved at /…jpg.` (+ boilerplate).

## invoke_subagent — result `INVOKE_SUBAGENT` (or `ERROR_MESSAGE`)

```json
{ "Subagents": [ { "name": "test_subagent", "TypeName": "…" } ] }
```

`TypeName` is required (an omitted one yields an `ERROR_MESSAGE`:
`Subagents[0].TypeName is required`). Result body:
`Created the following subagents:` then a JSON object
`{conversationId, logAbsoluteUri, workspaceUris: [...]}`. Converted to `ItemSubagent`
(see `subagent.go`).

## define_subagent — result `GENERIC`

```json
{ "name": "test_subagent", "description": "…", "system_prompt": "…",
  "enable_write_tools": true, "enable_mcp_tools": false, "enable_subagent_tools": false }
```

Result body: `Subagent "test_subagent" defined successfully. It can now be invoked via invoke_subagent.`

## manage_subagents — result `GENERIC`

```json
{ "Action": "list", "ConversationIds": ["…"] }
```

Result body (free-form): e.g. `You have 1 active subagent(s):` then a JSON spec.

## manage_task — result `GENERIC` (may be followed by `SYSTEM_MESSAGE`)

```json
{ "Action": "status", "TaskId": "<conv>/task-132" }
```

Result body:

```
Task: <conv>/task-132
Status: RUNNING
Log: /…/task-132.log
Last progress: never

REMINDER: Do not call this tool again to poll …
```

(`stripAgyReminder` cuts at `REMINDER:`.) A completed task later surfaces a
`SYSTEM_MESSAGE` line — a conversation-flow event, not this tool's own result.

## ask_question — result `ASK_QUESTION`

```json
{ "questions": [
    { "question": "Which types …?", "is_multi_select": true,
      "options": ["(Recommended) Run all …", "Only run …"] } ] }
```

`options` are **plain strings** (which may themselves contain commas). Result body:
one `A<n>: <answer>` line per answered question (`A1:` = first question).

## ask_permission — result `GENERIC`

```json
{ "Action": "command", "Target": "echo", "Reason": "…" }
```

Result body: `Permission for command(echo) was granted. Reason provided by agent: …`

## list_permissions — result `GENERIC`

```json
{ }
```

Result body: free-form text — workspace access list then ordered grant lines
(`- command(*): ask`, `- read_file(/path): allowed`, …).

## send_message — result `GENERIC` (may be followed by `SYSTEM_MESSAGE`)

```json
{ "Recipient": "<conversationId>", "Message": "…" }
```

Result body: `Message sent to "<id>".`

## schedule — result `GENERIC` (background task)

```json
{ "DurationSeconds": "5", "Prompt": "…", "TimerCondition": "never" }
```

`DurationSeconds` is a **string**. Result body (no `Completed At:`):

```
Tool is running as a background task with task id: <conv>/task-39
Task Description: Timer: 5s, Prompt: …
Task logs are available at: file://…/task-39.log
```

---

## Conversation-flow result kinds (not tool-specific)

- **`CHECKPOINT`** — context-truncation summary injected by agy; begins
  `{{ CHECKPOINT N }}`.
- **`SYSTEM_MESSAGE`** — inter-agent/system notifications wrapped in
  `<SYSTEM_MESSAGE>` tags (e.g. a subagent reporting `Task completed.`).
