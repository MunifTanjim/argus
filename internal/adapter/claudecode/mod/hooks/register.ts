import type { AgentInfo, EngineInterface, Next, Register, SessionContextUsage } from 'claude-code'

// How long a forwarded event may hold Claude up before going on without argusd.
const EVENT_TIMEOUT_MS = 2000
const RETRY_MIN_MS = 1000
const RETRY_MAX_MS = 15000
// The longest pause between a permission request's tries while argusd is unreachable.
const ASK_RETRY_MAX_MS = 5000
// The step a retry pause sleeps in, so a settled request stops pausing soon.
const ASK_PAUSE_STEP_MS = 1000
// The notice a model switch waiting on argus raises, kept short and raised again
// a gap after it runs out, so two never stack.
const SWITCH_NOTICE = 'argus is asking "Switch model?". Answer in the app, or press Esc to cancel.'
const SWITCH_NOTICE_MS = 3000
const SWITCH_NOTICE_GAP_MS = 1000
// How long a subagent's permission request waits out an argusd outage: Claude
// shows no dialog for it while the mod waits (anthropics/claude-code#82150).
const SUBAGENT_GRACE_MS = 90000
// How long a command from argus may take to fail before it is acked as accepted.
const ACK_WINDOW_MS = 1000
// How long a fill's saved draft waits for argus's Enter to submit the text.
const DRAFT_TTL_MS = 5000
// How long Claude takes to read a typed "!" and turn bash mode on.
const BANG_MS = 300
// How long a bash mode command's Enter may take to submit it.
const SUBMIT_WAIT_MS = 2000
const SUBMIT_POLL_MS = 25
// How long a submitted command waits for the submit it asks about.
const SUBMITTED_WAIT_MS = 3000
// A shell command's ack window: it outlasts both waits, so a failure is acked.
const SHELL_ACK_WINDOW_MS = 4000
// The statuses a task notification reports for a task that ended.
const FINISHED = new Set(['completed', 'failed', 'killed'])
// How much of a shell's command argusd keeps: clients show one short line.
const COMMAND_MAX = 200
// The failure a fill acks when a dialog holds the keys (modbridge.FailBusy).
const FAIL_BUSY = 'busy'
// The failure a command acks when Claude refused it because the user stopped
// the session and has sent no input since (modbridge.FailHeld).
const FAIL_HELD = 'held'
// The drop reason Claude gives for that refusal.
const DROP_STOPPED = 'the session was stopped and nobody has sent input since'
// The failure a hold or fill acks when the draft has pasted images
// (modbridge.FailDraftImages): putting the draft back would drop them.
const FAIL_DRAFT_IMAGES = 'draft-images'
const IMAGE_MARKER = /\[Image #\d+\]/

// The command kinds run handles, sent on each poll so argusd sends no other.
const KINDS = ['prompt', 'exit', 'fill', 'shell', 'commands', 'read', 'hold', 'release', 'submitted'] as const

export type Command = { id: string; kind: (typeof KINDS)[number]; text: string }

type Env = { tmuxPane: string; tmux: string; rexBlock: string; rexServer: string; autoMode: boolean }

type EventResult = { requestId?: string; instanceId?: string }

type DecisionResult = { done: boolean; output?: string; instanceId?: string }

// One permission request's wait for argus; settled once Claude's side decided.
type Ask = {
  requestId?: string
  // The argusd process holding requestId: a reply from another one lost it.
  instanceId?: string
  agentId?: string
  settled: boolean
  toolName: string
  toolInput: Record<string, unknown>
  // The tool call it asks for, whose row starting to run means Claude allowed it.
  toolUseId?: string
}

type SwitchNext = Next<'classic.PreModelSwitch'>

type Call = { tool: string; input: Record<string, unknown>; agentId?: string }

// A PreModelSwitch hook's answer: allow skips Claude's "Switch model?" dialog, deny
// cancels the switch, ask leaves it to the dialog.
type SwitchDecision = { permissionDecision: 'allow' | 'deny' | 'ask'; permissionDecisionReason?: string }

type Decision =
  | { behavior: 'allow'; updatedInput?: Record<string, unknown>; updatedPermissions?: never[] }
  | { behavior: 'deny'; message?: string; interrupt?: true }

let socketPath = ''
let env: Promise<Env> | undefined
// The last transcript path a classic event carried; classic.PreToolUse has none.
let transcriptPath = ''
// Identifies the live poll loop; a loop stops once a newer one has started.
let pollGen = 0
// The permission requests still waiting on argus.
const asks = new Set<Ask>()
// Claude's own dialogs open in its terminal, reported to argus as a card that
// says to answer there; taken down once the dialog closes.
const dialogs = new Set<Ask>()
// Slash commands running: a switch raised inside one (/model, /config's Model
// row, /fast) shows its dialog until the command ends, the one close every
// card can count on. A switch outside any (a picker) opens no card.
let commandsRunning = 0
// The tool calls in flight, by tool_use_id.
const calls = new Map<string, Call>()
// The running main-loop turn, which $.turn.abort takes; '' when idle.
let turnId = ''
// The model and effort last reported to argusd, so steps report only a change.
let lastModel = ''
let lastEffort: string | undefined
// The cost last reported to argusd, so a measurement reports only a change.
let lastCost: number | undefined
// The live context last reported to argusd, as JSON, so a report sends only a
// change.
let lastContext: string | undefined
// The text a fill put in Claude's input box and the draft it replaced, until
// argus's Enter submits the text.
let filled: { text: string; draft: string; at: number } | undefined
// The draft a hold took out of the input box, until a fill or release puts it back.
let held: string | undefined
// The last prompt submitted and how many images it carried.
let lastSubmit: { text: string; images: number; at: number } | undefined
// When the last fill started: only a later submit can carry its text.
let fillAt: number | undefined
// Fills and holds acked as accepted, not run: argus sends no Enter after such a
// fill and no release after such a hold.
const abandoned = new Set<string>()
// The main loop's running background shells, by task id, in start order.
const shells = new Map<string, Shell>()

type Shell = { id: string; tool_use_id: string; command: string; desc: string }

export const register: Register = (on, options) => {
  socketPath = String(options.socket ?? '')
  env = undefined
  lastModel = ''
  lastEffort = undefined
  lastCost = undefined
  lastContext = undefined
  filled = undefined
  held = undefined
  lastSubmit = undefined
  fillAt = undefined
  abandoned.clear()
  shells.clear()
  calls.clear()

  // The session may move to a new id (/clear, /resume): repoll under it at once.
  on('classic.SessionStart', async ($, e, next) => {
    // A shell belongs to the session that started it.
    const { source } = e as Record<string, unknown>
    if (source === 'clear' || source === 'resume') shells.clear()
    await forward($, 'SessionStart', e)
    startPolling($)
    await resendState($)
    return next(e)
  })
    .catch(($, e, next) => next(e))
  on('classic.UserPromptSubmit', async ($, e, next) => (await forward($, 'UserPromptSubmit', e), next(e)))
    .catch(($, e, next) => next(e))
  // argus's Enter submits a fill: put back the draft it replaced. Matched before
  // the settings hooks beneath run, so a slow hook cannot expire it.
  on('prompt.submit', async ($, e, next) => {
    void endDialogs($)
    lastSubmit = {
      text: e.text,
      images: e.attachments?.filter(a => a.type === 'image').length ?? 0,
      at: await $.clock.now(),
    }
    const draft = await takeDraft($, e.text)
    const result = await next(e)
    if (draft !== undefined) await $.prompt.fill({ text: draft, mode: 'replace' }).catch(() => undefined)
    return result
  })
    .catch(($, e, next) => next(e))
  // argusd never reads the tool's output, which can be large.
  on('classic.PostToolUse', async ($, e, next) => {
    const changed = trackShell(e as Record<string, unknown>)
    await Promise.all([forward($, 'PostToolUse', withoutResponse(e)), changed && reportShells($)])
    return next(e)
  })
    .catch(($, e, next) => next(e))
  on('classic.PostToolUseFailure', async ($, e, next) => (await forward($, 'PostToolUseFailure', e), next(e)))
    .catch(($, e, next) => next(e))
  on('classic.Notification', async ($, e, next) => (await forward($, 'Notification', e), next(e)))
    .catch(($, e, next) => next(e))
  // background_tasks only drops shells, so a subagent's shell never joins.
  on('classic.Stop', async ($, e, next) => {
    const tasks = (e as Record<string, unknown>).background_tasks
    let changed = false
    if (Array.isArray(tasks) && shells.size > 0) {
      const listed = new Set(tasks
        .map(t => t as Record<string, unknown>)
        .filter(t => !FINISHED.has(String(t.status)))
        .map(t => String(t.id)))
      changed = dropShells([...shells.keys()].filter(id => !listed.has(id)))
    }
    await Promise.all([forward($, 'Stop', e), changed && reportShells($)])
    return next(e)
  })
    .catch(($, e, next) => next(e))
  // A model's or a tool's row can quote a notification without being one.
  on('session.append', async ($, e, next) => {
    const fromPerson = !e.agentId && e.origin.kind !== 'model' && e.origin.kind !== 'tool'
    if (fromPerson && shells.size > 0 && dropShells(notifiedTasks(e.message.content))) await reportShells($)
    const effort = fromPerson ? effortSet(e.message.content) : undefined
    if (effort !== undefined) void reportEffort($, effort)
    return next(e)
  })
    .catch(($, e, next) => next(e))
  on('classic.SessionEnd', async ($, e, next) => (await forward($, 'SessionEnd', e), next(e)))
    .catch(($, e, next) => next(e))
  on('classic.SubagentStart', async ($, e, next) => {
    const { agent_id, agent_type } = e as Record<string, unknown>
    await reportSubagents($, { id: String(agent_id ?? ''), type: String(agent_type ?? '') })
    return next(e)
  })
    .catch(($, e, next) => next(e))
  // The new model starts on its saved effort. A model with none keeps the
  // session's effort, so none is reported: argusd keeps its own, and the next
  // step reports what the model runs on. Its window is reported once /model or
  // the next main-loop step has run.
  on('classic.PostModelSwitch', async ($, e, next) => {
    const model = String((e as Record<string, unknown>).to_model ?? '')
    await Promise.all([savedEffort($, model).then(effort => reportModel($, model, effort)), endDialogs($)])
    return next(e)
  })
    .catch(($, e, next) => next(e))

  // Fires after each main-thread turn with the session's cost so far and its
  // live context. Within a turn, each main-loop step reports the context.
  on('session.measure', async ($, e, next) => {
    await reportUsage($, e.cost?.usd, liveContext(e.context))
    return next(e)
  })
    .catch(($, e, next) => next(e))

  // Claude knows no fill after a compaction until its next answer: its status
  // line shows 0 (0%) and its usage holds the old fill for a moment, so the
  // fill is reported unknown here. A precompute replaces nothing yet, and a
  // subagent's compaction leaves the main fill as it was.
  on('session.compact', async ($, e, next) => {
    const result = await next(e)
    if (!e.agentId && e.trigger !== 'precompute' && result.skip === undefined) void reportLiveUsage($, { compacted: true })
    return result
  })
    .catch(($, e, next) => next(e))

  // No effort, or a numeric one (a budget, not a level), reports ''. Each
  // main-loop answer moves the fill, and a model switch the window: report the
  // context once the step ran, as Claude's status line follows it.
  on('turn.step', async function* ($, e, next) {
    if (e.agentId) return yield* next(e)
    await reportModel($, e.model, typeof e.effort === 'string' ? e.effort : '')
    const result = yield* next(e)
    void reportLiveUsage($)
    return result
  })

  // classic.PreToolUse carries the tool call, not the classic stdin shape: rebuild it.
  on('classic.PreToolUse', async ($, e, next) => {
    const { tool, tool_use_id, ...toolInput } = e as Record<string, unknown>
    await forward($, 'PreToolUse', {
      hook_event_name: 'PreToolUse',
      ...(await sessionFields($)),
      tool_name: tool,
      tool_use_id,
      tool_input: toolInput,
      ...agentField(String(tool_use_id)),
    })
    return next(e)
  }).catch(($, e, next) => next(e))

  // The prompt shows in Claude and in argus at once; whichever answers first wins.
  // next(e) is the settings hooks: it resolves with no decision when none decided,
  // and Claude's dialog then shows; a local answer there aborts this hook.
  on('classic.PermissionRequest', async ($, e, next) => {
    const ev = e as Record<string, unknown>
    const ask: Ask = {
      settled: false,
      toolName: String(ev.tool_name ?? ''),
      toolInput: ev.tool_input && typeof ev.tool_input === 'object' && !Array.isArray(ev.tool_input)
        ? (ev.tool_input as Record<string, unknown>)
        : {},
      ...(typeof ev.agent_id === 'string' && ev.agent_id !== '' ? { agentId: ev.agent_id } : {}),
    }
    ask.toolUseId = callOf(ask)
    asks.add(ask)
    try {
      // A local answer or a stopped subagent aborts this hook: take the prompt down in argus.
      next.signal.addEventListener('abort', () => { if (!ask.settled) void settle($, ask) })
      const theirs = next(e)
      const mine = askArgus($, e, ask)
      const first = await Promise.race([
        theirs.then(result => ({ result })),
        mine.then(decision => ({ decision })),
      ])
      if ('result' in first && !first.result.decision) {
        // No settings hook decided: Claude's dialog is up; argus answers too.
        const decision = await mine
        return decision ? { ...first.result, decision } : first.result
      }
      if ('result' in first) {
        // A settings hook decided: take the prompt down in argus too.
        await settle($, ask)
        return first.result
      }
      return first.decision ? { decision: first.decision } : theirs
    } finally {
      asks.delete(ask)
    }
  }).catch(($, e, next) => next(e))

  // Claude asks "Switch model?" in its terminal while the prompt cache is warm,
  // and opens that dialog only once this hook returns, so the hook waits for
  // argus only when argusd says the switch is argus's own: a switch typed in the
  // terminal gets no answer from argus, and no wait.
  on('classic.PreModelSwitch', async ($, e, next) => {
    if ((e as Record<string, unknown>).prompt_cache_warm !== true || socketPath === '') return next(e)
    const result = await decideSwitch($, e, next)
    // Undecided, Claude asks in its own dialog: argus says to answer it there.
    const decision = (result as { permissionDecision?: string } | undefined)?.permissionDecision
    if (!next.signal.aborted && commandsRunning > 0 && decision !== 'allow' && decision !== 'deny') openDialog($, e)
    return result
  }).catch(($, e, next) => next(e))

  // A command typed in the terminal ends once the dialog it raised is answered
  // (Yes, No or Esc): its card comes down. What it changed reaches argus once it
  // has run (afterCommand). One argus sends runs through this mod's own
  // $.command.run, which this hook does not see: execute does the same there.
  on('command.run', async ($, e, next) => {
    commandsRunning++
    let result
    try {
      result = await next(e)
    } finally {
      commandsRunning--
      await endDialogs($)
    }
    afterCommand($, e.command, e.args)
    return result
  })
    .catch(($, e, next) => next(e))

  // The tool call's next(e) covers Claude's permission step: when it returns,
  // Claude has decided any request argus still holds for this call.
  on('tool.call', async ($, e, next) => {
    const { tool, tool_use_id, agentId, ...input } = e as Record<string, unknown>
    const call: Call = { tool: String(tool), input, ...(typeof agentId === 'string' ? { agentId } : {}) }
    const id = String(tool_use_id ?? '')
    const recorded = socketPath !== '' && id !== ''
    if (recorded) calls.set(id, call)
    try {
      const result = await next(e)
      await endAsks($, ask => asksFor(ask, call))
      return result
    } finally {
      if (recorded) calls.delete(id)
    }
  }).catch(($, e, next) => next(e))

  // Claude fires nothing at a local "Yes" and leaves the hook running until the
  // tool ends: the call's row starting to run is the first sign of it.
  on('ui.render', { component: 'ToolGroup' }, async ($, e, next) => {
    endRunning($, e.props.calls)
    return next(e)
  }).catch(($, e, next) => next(e))
  on('ui.render', { component: 'ToolUse' }, async ($, e, next) => {
    endRunning($, [e.props])
    return next(e)
  }).catch(($, e, next) => next(e))

  // An interrupted turn fires no Stop: report every main-loop turn end as one
  // (a second Stop after an answered turn only re-applies the same idle state).
  on('turn.start', async ($, e, next) => {
    // A subagent's turn runs beside the dialog; only the main loop moving on
    // means it closed.
    if (!e.agentId) void endDialogs($)
    turnId = e.turnId
    return next(e)
  })
  on('turn.complete', async ($, e, next) => {
    const done = await next(e)
    if (!e.agentId) {
      turnId = ''
      await forward($, 'Stop', {
        hook_event_name: 'Stop',
        ...(await sessionFields($)),
        stop_hook_active: false,
      })
    }
    // Every main-loop turn end re-sends both sets, so one that reached argusd
    // out of order is corrected. An agent's turn end is where the list tells
    // its next state (waiting on its own background work, idle, ended or
    // killed): at SubagentStop and TeammateIdle it still reads running, and a
    // kill mid-turn fires neither.
    await Promise.all([reportSubagents($), !e.agentId && reportShells($)])
    return done
  }).catch(($, e, next) => next(e))

  on('session.start', async ($, e, next) => {
    void endDialogs($)
    const started = await next(e)
    startPolling($)
    await reportSubagents($)
    return started
  })
}

async function post($: EngineInterface, path: string, body: unknown): Promise<string> {
  const res = await $.http.fetch(`http://argus${path}`, {
    method: 'POST',
    socketPath,
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`argusd ${path}: ${[res.status, res.text.trim()].filter(Boolean).join(' ')}`)
  return res.text
}

function readEnv($: EngineInterface): Promise<Env> {
  env ??= Promise.all([
    $.env.get('TMUX_PANE'),
    $.env.get('TMUX'),
    $.env.get('REX_BLOCK'),
    $.env.get('REX_SERVER'),
    $.env.get('CLAUDE_CODE_ENABLE_AUTO_MODE'),
  ]).then(([tmuxPane, tmux, rexBlock, rexServer, auto]) => ({
    tmuxPane: tmuxPane ?? '',
    tmux: tmux ?? '',
    rexBlock: rexBlock ?? '',
    rexServer: rexServer ?? '',
    autoMode: auto === '1',
  }))
  return env
}

async function sendEvent($: EngineInterface, event: string, payload: object): Promise<EventResult> {
  const p = payload as Record<string, unknown>
  if (typeof p.transcript_path === 'string' && p.transcript_path !== '') transcriptPath = p.transcript_path
  return JSON.parse(await post($, '/claude/event', { event, payload, ...(await readEnv($)) })) as EventResult
}

// Register the permission request with argusd, then wait for the user's answer
// there in requests short enough for $.http.fetch's 30 s limit. A restarted
// argusd gets the request again. Undefined when argus has no answer: no socket
// is configured, the request ended elsewhere, or a subagent's argusd stayed
// unreachable past SUBAGENT_GRACE_MS.
async function askArgus($: EngineInterface, e: object, ask: Ask): Promise<Decision | undefined> {
  if (socketPath === '') return undefined
  try {
    if (!(await registerAsk($, e, ask))) return undefined
    while (!ask.settled) {
      const out = await retrying($, ask, () => post($, '/claude/decision', { requestId: ask.requestId }))
      if (out === undefined) return undefined
      const r = JSON.parse(out) as DecisionResult
      if (r.instanceId && r.instanceId !== ask.instanceId) {
        if (!(await registerAsk($, e, ask))) return undefined
        continue
      }
      if (r.done) return parseDecision(r.output ?? '')
    }
    return undefined
  } catch {
    return undefined
  }
}

// Waits for the answer to a model switch argusd parked, in requests short enough
// for $.http.fetch's 30 s limit. Undefined when argus gives none: the request
// ended, or argusd restarted and lost it.
async function waitSwitch($: EngineInterface, ask: Ask): Promise<SwitchDecision | undefined> {
  try {
    while (!ask.settled) {
      const out = await retrying($, ask, () => post($, '/claude/decision', { requestId: ask.requestId }))
      if (out === undefined) return undefined
      const r = JSON.parse(out) as DecisionResult
      if (r.instanceId && r.instanceId !== ask.instanceId) return undefined
      if (r.done) return parseSwitchDecision(r.output ?? '')
    }
  } catch {
    return undefined
  }
  return undefined
}

// Sends the PermissionRequest event and keeps the request id argusd gives it;
// false when argusd gave none. A request registered after ask settled is
// taken down at once.
async function registerAsk($: EngineInterface, e: object, ask: Ask): Promise<boolean> {
  const r = await retrying($, ask, () => sendEvent($, 'PermissionRequest', e))
  if (!r?.requestId) return false
  ask.requestId = r.requestId
  ask.instanceId = r.instanceId
  if (ask.settled) await settle($, ask)
  return true
}

// Calls argusd until it answers. Undefined once ask settled, or once a
// subagent's outage outlasted SUBAGENT_GRACE_MS. The pauses run as a process,
// not on $.clock, so they cost the hook none of its budget.
async function retrying<T>($: EngineInterface, ask: Ask, call: () => Promise<T>): Promise<T | undefined> {
  let outage: number | undefined
  let pause = RETRY_MIN_MS
  while (!ask.settled) {
    try {
      return await call()
    } catch {
      const now = await $.clock.now()
      outage ??= now
      if (ask.agentId !== undefined && now - outage >= SUBAGENT_GRACE_MS) return undefined
      for (let slept = 0; slept < pause && !ask.settled; slept += ASK_PAUSE_STEP_MS) {
        await $.process.run(['sleep', String(ASK_PAUSE_STEP_MS / 1000)])
      }
      pause = Math.min(pause * 2, ASK_RETRY_MAX_MS)
    }
  }
  return undefined
}

// Waits for argus's answer to a warm model switch argusd parked: argus's own,
// or Claude's dialog when argusd did not park it.
async function decideSwitch($: EngineInterface, e: object, next: SwitchNext) {
  const ask: Ask = { settled: false, toolName: 'PreModelSwitch', toolInput: {} }
  asks.add(ask)
  try {
    // The engine ending this hook (Esc on its panel) takes the question down
    // in argus.
    next.signal.addEventListener('abort', () => {
      if (!ask.settled) void settle($, ask)
    })
    // One try, so an argusd that is down never holds Claude's dialog back.
    const registering = sendEvent($, 'PreModelSwitch', e).catch(() => undefined)
    const registered = await Promise.race([
      registering,
      $.clock.sleep(EVENT_TIMEOUT_MS).then(() => undefined),
    ])
    if (!registered?.requestId) {
      // Registered after the wait ran out: no hook waits on it, take it down.
      void registering.then(r => {
        if (r?.requestId) void post($, '/claude/cancel', { requestId: r.requestId }).catch(() => '')
      })
      return next(e)
    }
    ask.requestId = registered.requestId
    ask.instanceId = registered.instanceId
    // Aborted while registering: take the question down now that it has an id.
    if (ask.settled) {
      void settle($, ask)
      return next(e)
    }
    // No timeout: the wait costs the hook none of its budget, as askArgus's.
    void remindSwitch($, ask)
    return (await waitSwitch($, ask)) ?? next(e)
  } finally {
    // Ends the notices too.
    ask.settled = true
    asks.delete(ask)
  }
}

// While the hook waits, Claude shows only its own "Running PreModelSwitch
// hooks…" panel, which no mod can draw on or reword: a short toast, raised again
// after a gap until the wait ends, says where the question is. Never throws.
async function remindSwitch($: EngineInterface, ask: Ask): Promise<void> {
  try {
    while (!ask.settled) {
      $.ui.toast(SWITCH_NOTICE, { timeoutMs: SWITCH_NOTICE_MS })
      for (let slept = 0; slept < SWITCH_NOTICE_MS + SWITCH_NOTICE_GAP_MS && !ask.settled; slept += ASK_PAUSE_STEP_MS) {
        await $.process.run(['sleep', String(ASK_PAUSE_STEP_MS / 1000)])
      }
    }
  } catch {
    // No way to pause: no more notices.
  }
}

// Reports that Claude shows its own dialog, so argus shows a card that says to
// answer it in the terminal, and holds the card until endDialogs. Never awaited:
// the hook that opens the dialog goes on at once.
function openDialog($: EngineInterface, e: object): void {
  if (socketPath === '') return
  const ask: Ask = { settled: false, toolName: 'TerminalDialog', toolInput: {} }
  dialogs.add(ask)
  void (async () => {
    try {
      const r = await retrying($, ask, () => sendEvent($, 'TerminalDialog', { ...e, title: 'Switch model?' }))
      if (!r?.requestId) return
      ask.requestId = r.requestId
      ask.instanceId = r.instanceId
      // Closed while registering: take it down now that it has an id.
      if (ask.settled) return void (await settle($, ask))
      // Held open by a wait in flight; argusd ends a card nobody waits on.
      while (!ask.settled) {
        const out = await retrying($, ask, () => post($, '/claude/decision', { requestId: ask.requestId }))
        if (out === undefined) return
        const d = JSON.parse(out) as DecisionResult
        if (d.done || (d.instanceId && d.instanceId !== ask.instanceId)) return
      }
    } catch {
      // A card argusd never shows, or lost: nothing to take down.
    } finally {
      dialogs.delete(ask)
    }
  })()
}

// Takes down the card of every dialog Claude has closed.
async function endDialogs($: EngineInterface): Promise<void> {
  const open = [...dialogs]
  dialogs.clear()
  await Promise.all(open.filter(ask => !ask.settled).map(ask => settle($, ask)))
}

// Take down argus's prompt for every open request match picks.
async function endAsks($: EngineInterface, match: (ask: Ask) => boolean): Promise<void> {
  await Promise.all([...asks].filter(ask => !ask.settled && match(ask)).map(ask => settle($, ask)))
}

function endRunning($: EngineInterface, rows: { isRunning?: boolean; tool_use_id?: string }[]): void {
  if (asks.size === 0) return
  const running = new Set(rows.filter(r => r.isRunning && r.tool_use_id).map(r => r.tool_use_id))
  void endAsks($, ask => running.has(ask.toolUseId))
}

// The in-flight call ask is for that no other open request claimed.
function callOf(ask: Ask): string | undefined {
  const claimed = new Set([...asks].map(a => a.toolUseId))
  for (const [id, call] of calls) if (!claimed.has(id) && asksFor(ask, call)) return id
  return undefined
}

// Mirrors argusd's PostToolUse matching.
function asksFor(ask: Ask, call: Call): boolean {
  if (ask.toolName !== call.tool || ask.agentId !== call.agentId) return false
  if (ask.toolName === 'AskUserQuestion' || ask.toolName === 'ExitPlanMode') return true
  return Object.entries(ask.toolInput).every(
    ([k, v]) => k in call.input && JSON.stringify(call.input[k]) === JSON.stringify(v),
  )
}

// Stop waiting on argus for ask and take its prompt down there.
async function settle($: EngineInterface, ask: Ask): Promise<void> {
  ask.settled = true
  if (ask.requestId) await post($, '/claude/cancel', { requestId: ask.requestId }).catch(() => '')
}

// The classic hook fields that name the session, for events rebuilt here.
async function sessionFields($: EngineInterface): Promise<Record<string, string>> {
  const [id, cwd] = await Promise.all([$.session.id(), $.session.cwd()])
  return { session_id: id, transcript_path: transcriptPath, cwd }
}

// The classic agent_id of a subagent's tool call; none on the main loop.
function agentField(toolUseId: string): { agent_id?: string } {
  const id = calls.get(toolUseId)?.agentId
  return id ? { agent_id: id } : {}
}

function withoutResponse(e: object): object {
  const { tool_response: _, ...rest } = e as Record<string, unknown>
  return rest
}

// Forward an event, giving up after EVENT_TIMEOUT_MS so argusd never stalls Claude.
async function forward($: EngineInterface, event: string, payload: object): Promise<void> {
  if (socketPath === '') return
  await Promise.race([
    sendEvent($, event, payload).catch(() => undefined),
    $.clock.sleep(EVENT_TIMEOUT_MS),
  ])
}

// Tell argus what a slash command changed once it ran: a /rename's name, and
// /model's window. Never throws.
function afterCommand($: EngineInterface, command: string, args: string): void {
  if (command === 'rename') void reportRename($, args)
  if (command === 'model') void reportLiveUsage($)
}

// Tell argus a /rename ran, so its card follows. A bare /rename names nothing
// to tell.
async function reportRename($: EngineInterface, args: string): Promise<void> {
  const name = args.trim()
  if (name !== '') await forward($, 'SessionRename', { ...(await sessionFields($)), name })
}

// Report the session's live model to argusd when it changed. effort is left
// out when unknown, keeping argusd's last one. Never throws.
async function reportModel($: EngineInterface, model: string, effort?: string): Promise<void> {
  if (model === '' || (model === lastModel && (effort === undefined || effort === lastEffort))) return
  lastModel = model
  if (effort !== undefined) lastEffort = effort
  try {
    await forward($, 'ModelInfo', {
      hook_event_name: 'ModelInfo',
      ...(await sessionFields($)),
      model,
      ...(effort === undefined ? {} : { effort }),
    })
  } catch {
    // argusd hears of it on the next change or reconnect
  }
}

// Claude's live context window as argusd takes it: the window, and the fill
// once an answer reported one. undefined when Claude names no window.
type LiveContext = { tokens?: number; window: number }

function liveContext(c: SessionContextUsage | undefined): LiveContext | undefined {
  return c === undefined || !(c.window > 0) ? undefined : { tokens: c.tokens, window: c.window }
}

// Report the session's cost so far and its live context to argusd, each only
// when it changed. Never throws.
async function reportUsage($: EngineInterface, usd: number | undefined, context: LiveContext | undefined): Promise<void> {
  const costChanged = usd !== undefined && usd !== lastCost
  const key = context === undefined ? undefined : JSON.stringify(context)
  const contextChanged = key !== undefined && key !== lastContext
  if (!costChanged && !contextChanged) return
  if (costChanged) lastCost = usd
  if (contextChanged) lastContext = key
  try {
    await forward($, 'Usage', {
      hook_event_name: 'Usage',
      ...(await sessionFields($)),
      ...(costChanged ? { cost_usd: usd } : {}),
      ...(contextChanged ? { context } : {}),
    })
  } catch {
    // argusd hears of it on the next change or reconnect
  }
}

// Report the usage Claude holds now. After a compaction the fill is reported
// unknown: Claude holds the old one a moment longer. Never throws.
async function reportLiveUsage($: EngineInterface, { compacted = false } = {}): Promise<void> {
  const usage = await $.session.usage().catch(() => undefined)
  const context = liveContext(usage?.context)
  if (usage === undefined || (compacted && context === undefined)) return
  await reportUsage($, usage.cost?.usd, compacted ? { window: context!.window } : context)
}

// Report the effort /effort left, on the model the session runs. Never throws.
async function reportEffort($: EngineInterface, effort: string): Promise<void> {
  await reportModel($, lastModel || await $.session.model().catch(() => ''), effort)
}

const EFFORT_LEVELS = new Set(['low', 'medium', 'high', 'xhigh', 'max'])

// The effort Claude keeps for model in its settings (modelSettings, keyed by
// model id), which a session starts on. undefined when it keeps none. Never
// throws.
async function savedEffort($: EngineInterface, model: string): Promise<string | undefined> {
  if (model === '') return undefined
  try {
    return savedEffortIn(await $.settings.read(), model)
  } catch {
    return undefined
  }
}

// The effort settings keep for model, by its id as given, without its variant
// ("[1m]"), or without its date ("@20251001"); undefined when none is a level.
export function savedEffortIn(settings: unknown, model: string): string | undefined {
  const all = (settings as { modelSettings?: unknown } | undefined)?.modelSettings
  if (typeof all !== 'object' || all === null) return undefined
  const byModel = all as Record<string, { effortLevel?: unknown } | undefined>
  for (const id of [model, model.replace(/\[.*$/, ''), model.replace(/[@[].*$/, '')]) {
    const level = byModel[id]?.effortLevel
    if (typeof level === 'string' && EFFORT_LEVELS.has(level)) return level
  }
  return undefined
}

// The effort a row of /effort's output says the session is left with: a set
// level, or the one kept when the person declined a change. undefined for any
// other row.
function effortSet(content: unknown): string | undefined {
  const text = textParts(content).join('')
  const m = /^<local-command-stdout>(?:Set effort level to|Kept effort level as) ([a-z]+)\b/.exec(text.trim())
  return m !== null && EFFORT_LEVELS.has(m[1]) ? m[1] : undefined
}

// The agent statuses argus shows as running: a subagent's, and a teammate's.
// A teammate waiting on its own background work ended its turn, and the work
// ending does not wake it.
const RUNNING = new Set(['pending', 'running', 'waiting'])
const TEAMMATE_RUNNING = new Set(['pending', 'running'])

// Whether argus shows the agent: a running top-level one. A teammate in a pane
// of its own is a session argus finds on its own: its id is its address.
function isShown(a: AgentInfo): boolean {
  if (a.parentId) return false
  if (a.teammateId === undefined) return RUNNING.has(a.status)
  return a.id !== a.teammateId && TEAMMATE_RUNNING.has(a.status)
}

// argusd replaces its set with this one. started fixes up the hook's own
// agent, which $.agent.list may not show yet. Never throws.
async function reportSubagents($: EngineInterface, started?: { id: string; type: string }): Promise<void> {
  try {
    // Raised in a subagent, $.session.cwd() is the subagent's.
    const [listed, { cwd: _, ...fields }] = await Promise.all([$.agent.list(), sessionFields($)])
    const subagents = listed
      .filter(isShown)
      .map(a => ({ id: a.id, type: a.type, ...(a.name ? { name: a.name } : {}), desc: a.description }))
    if (started && !listed.some(a => a.id === started.id)) {
      subagents.push({ id: started.id, type: started.type, desc: '' })
    }
    await forward($, 'Subagents', { hook_event_name: 'Subagents', ...fields, subagents })
  } catch {
    // argusd hears of it on the next event
  }
}

// Applies a main-loop tool call to the shell set; true when the set changed.
function trackShell(e: Record<string, unknown>): boolean {
  if (e.agent_id) return false
  const input = (e.tool_input ?? {}) as Record<string, unknown>
  const response = (e.tool_response ?? {}) as Record<string, unknown>
  switch (e.tool_name) {
    case 'Bash': {
      const id = response.backgroundTaskId
      if (typeof id !== 'string' || id === '') return false
      shells.set(id, {
        id,
        tool_use_id: String(e.tool_use_id ?? ''),
        command: String(input.command ?? '').split('\n', 1)[0].slice(0, COMMAND_MAX),
        desc: String(input.description ?? ''),
      })
      return true
    }
    case 'KillShell':
      return shells.delete(String(input.shell_id ?? ''))
    case 'TaskStop':
      return shells.delete(String(response.task_id ?? input.task_id ?? input.shell_id ?? ''))
  }
  return false
}

// Deletes ids from the shell set; true when any was held.
function dropShells(ids: Iterable<string>): boolean {
  let changed = false
  for (const id of ids) changed = shells.delete(id) || changed
  return changed
}

// The texts of a row's content: the string, or its text blocks.
function textParts(content: unknown): string[] {
  return typeof content === 'string' ? [content]
    : Array.isArray(content) ? content.flatMap(b => {
      const { type, text } = b as { type?: string; text?: unknown }
      return type === 'text' ? [String(text ?? '')] : []
    })
    : []
}

// The task ids of the <task-notification>s in a row.
function notifiedTasks(content: unknown): string[] {
  return textParts(content).flatMap(t => t.includes('<task-notification>')
    ? [...t.matchAll(/<task-notification>[\s\S]*?<task-id>([^<]+)<\/task-id>/g)].map(m => m[1])
    : [])
}

// argusd replaces its set with this one. Never throws.
async function reportShells($: EngineInterface): Promise<void> {
  try {
    await forward($, 'Shells', { hook_event_name: 'Shells', ...(await sessionFields($)), shells: [...shells.values()] })
  } catch {
    // argusd hears of it on the next change or reconnect
  }
}

// Send argusd the live model, cost, context and subagents it keeps in memory again,
// unchanged or not. The effort is the one last reported for the model: a
// session-only /effort outlives /clear, a compaction and a reconnect. Only a
// model with none reported yet takes its saved one. Never throws.
async function resendState($: EngineInterface): Promise<void> {
  const reported = { model: lastModel, effort: lastEffort }
  lastModel = ''
  lastEffort = undefined
  lastCost = undefined
  lastContext = undefined
  await Promise.all([
    $.session.model().catch(() => '').then(async model =>
      reportModel($, model, model === reported.model && reported.effort !== undefined ? reported.effort : await savedEffort($, model))),
    reportLiveUsage($),
    reportSubagents($),
    reportShells($),
  ])
}

function startPolling($: EngineInterface): void {
  if (socketPath === '') return
  pollGen++
  schedulePoll($, 0, RETRY_MIN_MS, pollGen)
}

// A loop whose gen is no longer current still runs the commands its in-flight
// poll already received, then stops.
// A poll that succeeds after a failure means argusd may have restarted, losing
// the live model and subagents it kept in memory: report them again.
function schedulePoll($: EngineInterface, delayMs: number, retryMs: number, gen: number, failed = false): void {
  $.clock.after(delayMs, async () => {
    if (gen !== pollGen) return
    try {
      const out = await post($, '/claude/poll', { sessionId: await $.session.id(), kinds: KINDS })
      const { commands } = JSON.parse(out) as { commands?: Command[] }
      if (failed) await resendState($)
      for (const c of commands ?? []) await run($, c)
      if (gen === pollGen) schedulePoll($, 0, RETRY_MIN_MS, gen)
    } catch {
      if (gen === pollGen) schedulePoll($, retryMs, Math.min(retryMs * 2, RETRY_MAX_MS), gen, true)
    }
  })
}

// Run a command and ack it: argusd fails the send in argus when no ack comes.
// A call resolves only once its turn starts, or a command's panel closes, so a
// call still pending after ACK_WINDOW_MS is acked as accepted (not ran) and
// left to finish.
export async function run($: EngineInterface, c: Command): Promise<void> {
  if (c.kind === 'exit') return exit($, c)
  if (c.kind === 'commands') return listCommands($, c)
  if (c.kind === 'read') return readBox($, c)
  if (c.kind === 'submitted') return submittedImages($, c)
  const window = c.kind === 'shell' ? SHELL_ACK_WINDOW_MS : ACK_WINDOW_MS
  const failure = await Promise.race([execute($, c), $.clock.sleep(window).then(() => PENDING)])
  if (failure === PENDING) {
    if (c.kind === 'fill' || c.kind === 'hold') abandoned.add(c.id)
    await ack($, { id: c.id })
    return
  }
  await ack($, failure === '' ? { id: c.id, ran: true } : { id: c.id, error: failure })
}

const PENDING = Symbol('pending')

// Ends the session at once: a command waits for the running turn, so end that
// first, and ack before Claude exits and takes the ack with it.
async function exit($: EngineInterface, c: Command): Promise<void> {
  if (turnId !== '') await $.turn.abort({ turnId }).catch(() => undefined)
  await ack($, { id: c.id })
  await $.command.run({ command: 'exit' }).catch(err => {
    $.ui.log(`argus: exit failed: ${String(err)}`, { to: 'debug' })
  })
}

async function listCommands($: EngineInterface, c: Command): Promise<void> {
  let body: Record<string, unknown>
  try {
    const data = (await $.command.list()).map(({ name, description }) => ({ name, description }))
    body = { id: c.id, ran: true, data }
  } catch (err) {
    body = { id: c.id, error: String(err) }
  }
  await ack($, body)
}

async function readBox($: EngineInterface, c: Command): Promise<void> {
  let body: Record<string, unknown>
  try {
    const { text, cursor } = await $.prompt.read()
    body = { id: c.id, ran: true, data: { text, cursor } }
  } catch (err) {
    body = { id: c.id, error: String(err) }
  }
  await ack($, body)
}

// Acks the image count of the submit that carried c.text, or -1 when none
// arrives in time. A submit from before the last fill carried an older prompt.
async function submittedImages($: EngineInterface, c: Command): Promise<void> {
  let images = -1
  for (let waited = 0; ; waited += SUBMIT_POLL_MS) {
    if (lastSubmit && fillAt !== undefined && lastSubmit.at >= fillAt && lastSubmit.text.trim() === c.text.trim()) {
      images = lastSubmit.images
      break
    }
    if (waited >= SUBMITTED_WAIT_MS) break
    await $.clock.sleep(SUBMIT_POLL_MS)
  }
  await ack($, { id: c.id, ran: true, data: { images } })
}

// argusd fails the send in argus when no ack comes, so a failed ack is dropped.
function ack($: EngineInterface, body: Record<string, unknown>): Promise<string> {
  return post($, '/claude/ack', body).catch(() => '')
}

// Resolves with the command's failure, or '' once it ran. Claude takes no
// prompt starting with "/", so such text must name a slash command.
async function execute($: EngineInterface, c: Command): Promise<string> {
  let failure = ''
  try {
    const slash = /^\/(\S+)\s*([\s\S]*)$/.exec(c.text)
    if (c.kind === 'fill') {
      failure = await fill($, c)
    } else if (c.kind === 'hold') {
      failure = await hold($, c)
    } else if (c.kind === 'release') {
      failure = await release($)
    } else if (c.kind === 'shell') {
      failure = await shell($, c)
    } else if (slash?.[1].includes('/')) {
      failure = `/${slash[1]} is not a slash command, and Claude takes no prompt starting with /`
    } else if (slash) {
      // This mod's own run skips its command.run hook: count it, and close
      // its dialog's card, here.
      commandsRunning++
      try {
        await $.command.run({ command: slash[1], args: slash[2] })
      } finally {
        commandsRunning--
        await endDialogs($)
      }
      afterCommand($, slash[1], slash[2])
    } else {
      const r = await $.prompt.submit({ text: c.text, asUser: true })
      if (r.drop === DROP_STOPPED) failure = FAIL_HELD
      else if (r.drop !== undefined) failure = `prompt dropped: ${r.drop}`
    }
  } catch (err) {
    failure = String(err)
  }
  if (failure !== '') $.ui.log(`argus: ${c.kind} failed: ${failure}`, { to: 'debug' })
  return failure
}

// Resolves with the failure, or '' once filled.
async function fill($: EngineInterface, c: Command): Promise<string> {
  const at = await $.clock.now()
  const box = await $.prompt.read()
  if (held === undefined && IMAGE_MARKER.test(box.text)) return FAIL_DRAFT_IMAGES
  const draft = held ?? box.text
  const r = await $.prompt.fill({ text: c.text, mode: 'replace' })
  if (!r.isFilled) return refused(r)
  held = undefined
  // Acked as accepted while this ran: no Enter follows, so give the draft back.
  if (abandoned.delete(c.id)) {
    await $.prompt.fill({ text: draft, mode: 'replace' })
    return ''
  }
  filled = { text: c.text, draft, at: await $.clock.now() }
  fillAt = at
  return ''
}

// Takes the draft out of the input box so a later fill finds it empty. A draft
// with images cannot be put back as text.
async function hold($: EngineInterface, c: Command): Promise<string> {
  const box = await $.prompt.read()
  // A held draft outlives an interrupted sequence; the box then holds leftovers.
  if (held === undefined && IMAGE_MARKER.test(box.text)) return FAIL_DRAFT_IMAGES
  const r = await $.prompt.fill({ text: '', mode: 'replace' })
  if (!r.isFilled) return refused(r)
  // Acked as accepted while this ran: no release follows, so give the box back.
  if (abandoned.delete(c.id)) {
    await $.prompt.fill({ text: box.text, mode: 'replace' })
    return ''
  }
  held ??= box.text
  return ''
}

// Puts back the held draft, else the draft a fill saved; with neither, clears
// the box. A failure path after a fill sends only a release, so the draft must
// come back from here.
async function release($: EngineInterface): Promise<string> {
  const draft = held ?? filled?.draft ?? ''
  const r = await $.prompt.fill({ text: draft, mode: 'replace' })
  if (!r.isFilled) return refused(r)
  held = undefined
  filled = undefined
  return ''
}

function refused(r: { refusal?: string }): string {
  return r.refusal === 'dialog' ? FAIL_BUSY : `the input box refused the text (${r.refusal ?? 'unknown'})`
}

// Types into Claude's terminal once ready: tmux key names, or literal text.
type Typer = {
  ready(): Promise<unknown>
  keys(keys: string[]): Promise<unknown>
  text(text: string): Promise<unknown>
}

// A typer for Claude's tmux pane, which ready takes out of copy mode, or for
// its Rex block through argusd, as Rex has no server-side copy mode. Undefined
// with neither.
function typer($: EngineInterface, { tmuxPane, tmux, rexBlock }: Env): Typer | undefined {
  if (tmuxPane !== '') {
    const run = (...args: string[]) => tmuxRun($, tmux, args)
    return {
      ready: async () => {
        if ((await run('display-message', '-p', '-t', tmuxPane, '#{pane_in_mode}')).trim() === '1') {
          await run('send-keys', '-t', tmuxPane, '-X', 'cancel')
        }
      },
      keys: keys => run('send-keys', '-t', tmuxPane, '--', ...keys),
      text: text => run('send-keys', '-t', tmuxPane, '-l', '--', text),
    }
  }
  if (rexBlock !== '') {
    return {
      ready: async () => undefined,
      keys: keys => post($, '/claude/keys', { keys }),
      text: text => post($, '/claude/keys', { text }),
    }
  }
  return undefined
}

// Runs "!" bash mode input: only a typed "!" turns the mode on. The draft is
// never put back while the Enter may still submit it. Resolves with the
// failure, or '' once submitted.
async function shell($: EngineInterface, c: Command): Promise<string> {
  const type = typer($, await readEnv($))
  if (!type) return 'bash mode needs a tmux pane or a Rex block'
  const box = await $.prompt.read()
  const cleared = await $.prompt.fill({ text: '', mode: 'replace' })
  if (!cleared.isFilled) return refused(cleared)
  let entered = false
  try {
    await type.ready()
    // Lands in vim INSERT from any state, typing nothing.
    await type.keys(['i', 'BSpace'])
    await type.text('!')
    await $.clock.sleep(BANG_MS)
    // Bash mode keeps the "!" out of the box's text.
    if ((await $.prompt.read()).text !== '') return 'bash mode did not turn on'
    const command = c.text.slice(1)
    // A replacing fill would leave bash mode.
    const f = await $.prompt.fill({ text: command, mode: 'insert' })
    if (!f.isFilled) return refused(f)
    await type.keys(['Enter'])
    entered = true
    if (!(await submitted($, command))) return 'claude did not take the command: the draft was dropped'
    entered = false
    return ''
  } finally {
    if (!entered) await $.prompt.fill({ text: box.text, mode: 'replace' }).catch(() => undefined)
  }
}

async function submitted($: EngineInterface, command: string): Promise<boolean> {
  for (let waited = 0; waited < SUBMIT_WAIT_MS; waited += SUBMIT_POLL_MS) {
    await $.clock.sleep(SUBMIT_POLL_MS)
    if ((await $.prompt.read()).text !== command) return true
  }
  return false
}

// $TMUX starts with the socket of the server that runs Claude's pane.
async function tmuxRun($: EngineInterface, tmux: string, args: string[]): Promise<string> {
  const socket = tmux.split(',')[0]
  const r = await $.process.run(['tmux', ...(socket ? ['-S', socket] : []), ...args])
  if (r.exitCode !== 0) throw new Error(`tmux ${args[0]}: ${r.stderr.trim()}`)
  return r.stdout
}

async function takeDraft($: EngineInterface, text: string): Promise<string | undefined> {
  try {
    const f = filled
    if (!f || f.text.trim() !== text.trim()) return undefined
    filled = undefined
    if (f.draft === '' || (await $.clock.now()) - f.at > DRAFT_TTL_MS) return undefined
    return f.draft
  } catch {
    return undefined
  }
}

export function parseSwitchDecision(output: string): SwitchDecision | undefined {
  if (output === '') return undefined
  const d = (JSON.parse(output) as { hookSpecificOutput?: Record<string, unknown> }).hookSpecificOutput
  const decision = d?.permissionDecision
  if (decision !== 'allow' && decision !== 'deny' && decision !== 'ask') return undefined
  const reason = d?.permissionDecisionReason
  return {
    permissionDecision: decision,
    ...(typeof reason === 'string' && reason !== '' ? { permissionDecisionReason: reason } : {}),
  }
}

export function parseDecision(output: string): Decision | undefined {
  if (output === '') return undefined
  const d = (JSON.parse(output) as { hookSpecificOutput?: { decision?: Record<string, unknown> } })
    .hookSpecificOutput?.decision
  if (d?.behavior === 'deny') {
    return {
      behavior: 'deny',
      ...(typeof d.message === 'string' && d.message !== '' ? { message: d.message } : {}),
      ...(d.interrupt === true ? { interrupt: true as const } : {}),
    }
  }
  if (d?.behavior === 'allow') {
    return {
      behavior: 'allow',
      ...(d.updatedInput ? { updatedInput: d.updatedInput as Record<string, unknown> } : {}),
      ...(d.updatedPermissions ? { updatedPermissions: d.updatedPermissions as never[] } : {}),
    }
  }
  return undefined
}
