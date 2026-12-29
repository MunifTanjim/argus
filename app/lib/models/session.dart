import 'enums.dart';

List<String> _strList(Object? v) =>
    v == null ? const [] : (v as List).map((e) => e as String).toList();

class TmuxLocation {
  final TmuxServerKind server;
  final String paneId;
  final String sessionName;
  final int windowIndex;
  final String currentPath;

  const TmuxLocation({
    required this.server,
    required this.paneId,
    required this.sessionName,
    required this.windowIndex,
    required this.currentPath,
  });

  factory TmuxLocation.fromJson(Map<String, dynamic> j) => TmuxLocation(
        server: tmuxServerFromWire(j['server'] as String?),
        paneId: j['pane_id'] as String? ?? '',
        sessionName: j['session_name'] as String? ?? '',
        windowIndex: (j['window_index'] as num?)?.toInt() ?? 0,
        currentPath: j['current_path'] as String? ?? '',
      );
}

class Summary {
  final String? modelName;
  final String? modelColor;
  final bool hasContext;
  final double contextPct;
  final int tokens;
  final bool hasCost;
  final double costUsd;
  final String? task;
  final String? lastActivity;
  final String? effort;

  const Summary({
    this.modelName,
    this.modelColor,
    this.hasContext = false,
    this.contextPct = 0,
    this.tokens = 0,
    this.hasCost = false,
    this.costUsd = 0,
    this.task,
    this.lastActivity,
    this.effort,
  });

  factory Summary.fromJson(Map<String, dynamic> j) => Summary(
        modelName: j['model_name'] as String?,
        modelColor: j['model_color'] as String?,
        hasContext: j['has_context'] as bool? ?? false,
        contextPct: (j['context_pct'] as num?)?.toDouble() ?? 0,
        tokens: (j['tokens'] as num?)?.toInt() ?? 0,
        hasCost: j['has_cost'] as bool? ?? false,
        costUsd: (j['cost_usd'] as num?)?.toDouble() ?? 0,
        task: j['task'] as String?,
        lastActivity: j['last_activity'] as String?,
        effort: j['effort'] as String?,
      );

  /// Whether the token count shows: when there is one, or when the context is
  /// known to be empty, as after a compaction until the next answer, which
  /// Claude's status line shows as 0 (0%).
  bool get showsTokens => tokens > 0 || hasContext && contextPct == 0;
}

class QuestionSpec {
  final String? header;
  final String? question;
  final bool multiSelect;
  final List<String> options;
  final List<String> optionDescriptions;
  final List<String> optionPreviews;
  final bool allowNotes;

  const QuestionSpec({
    this.header,
    this.question,
    this.multiSelect = false,
    this.options = const [],
    this.optionDescriptions = const [],
    this.optionPreviews = const [],
    this.allowNotes = false,
  });

  factory QuestionSpec.fromJson(Map<String, dynamic> j) => QuestionSpec(
        header: j['header'] as String?,
        question: j['question'] as String?,
        multiSelect: j['multi_select'] as bool? ?? false,
        options: _strList(j['options']),
        optionDescriptions: _strList(j['option_descriptions']),
        optionPreviews: _strList(j['option_previews']),
        allowNotes: j['allow_notes'] as bool? ?? false,
      );
}

/// A server-built decision choice (e.g. ExitPlanMode approve variants). The
/// client renders [label] and echoes [value] back; [reject] marks the deny
/// choice, which opens a free-text field prompted by [placeholder].
class DecisionOption {
  final String label;
  final String value;
  final bool reject;
  final String placeholder;

  const DecisionOption({
    required this.label,
    required this.value,
    this.reject = false,
    this.placeholder = '',
  });

  factory DecisionOption.fromJson(Map<String, dynamic> j) => DecisionOption(
        label: j['label'] as String? ?? '',
        value: j['value'] as String? ?? '',
        reject: j['reject'] as bool? ?? false,
        placeholder: j['placeholder'] as String? ?? '',
      );
}

class Interaction {
  final InteractionKind kind;

  /// The heading to show in place of the kind's own ("Switch model?").
  final String? title;
  final String? message;
  final String? toolName;
  final String? toolInput;
  final List<QuestionSpec> questions;
  final String? plan;
  final List<DecisionOption> options;

  /// Questions the agent cannot decline: cancelling interrupts the turn, and
  /// there is no "chat about this" (Codex).
  final bool cancelInterrupts;

  /// Questions that may be submitted with some or all unanswered (Codex).
  final bool allowUnanswered;

  /// Identifies the pending request this interaction shows; responds echo it.
  final String? requestId;

  const Interaction({
    required this.kind,
    this.title,
    this.message,
    this.toolName,
    this.toolInput,
    this.questions = const [],
    this.plan,
    this.options = const [],
    this.cancelInterrupts = false,
    this.allowUnanswered = false,
    this.requestId,
  });

  factory Interaction.fromJson(Map<String, dynamic> j) => Interaction(
        kind: interactionKindFromWire(j['kind'] as String?),
        title: j['title'] as String?,
        message: j['message'] as String?,
        toolName: j['tool_name'] as String?,
        toolInput: j['tool_input'] as String?,
        questions: (j['questions'] as List?)
                ?.map((e) => QuestionSpec.fromJson(e as Map<String, dynamic>))
                .toList() ??
            const [],
        plan: j['plan'] as String?,
        options: (j['options'] as List?)
                ?.map((e) => DecisionOption.fromJson(e as Map<String, dynamic>))
                .toList() ??
            const [],
        cancelInterrupts: j['cancel_interrupts'] as bool? ?? false,
        allowUnanswered: j['allow_unanswered'] as bool? ?? false,
        requestId: j['request_id'] as String?,
      );
}

class RunningSubagent {
  final String id;
  final String? type;
  final String? name;
  final String? desc;
  final DateTime? since;

  const RunningSubagent({
    required this.id,
    this.type,
    this.name,
    this.desc,
    this.since,
  });

  factory RunningSubagent.fromJson(Map<String, dynamic> j) => RunningSubagent(
        id: j['id'] as String? ?? '',
        type: j['type'] as String?,
        name: j['name'] as String?,
        desc: j['desc'] as String?,
        since: DateTime.tryParse(j['since'] as String? ?? ''),
      );
}

class RunningShell {
  final String id;
  final String? toolUseId;
  final String? command;
  final String? desc;
  final DateTime? since;

  const RunningShell({
    required this.id,
    this.toolUseId,
    this.command,
    this.desc,
    this.since,
  });

  factory RunningShell.fromJson(Map<String, dynamic> j) => RunningShell(
        id: j['id'] as String? ?? '',
        toolUseId: j['tool_use_id'] as String?,
        command: j['command'] as String?,
        desc: j['desc'] as String?,
        since: DateTime.tryParse(j['since'] as String? ?? ''),
      );
}

class RunningWorkflow {
  final String runId;
  final String? name;
  final int done;
  final int total;
  final DateTime? since;

  const RunningWorkflow({
    required this.runId,
    this.name,
    this.done = 0,
    this.total = 0,
    this.since,
  });

  factory RunningWorkflow.fromJson(Map<String, dynamic> j) => RunningWorkflow(
        runId: j['run_id'] as String? ?? '',
        name: j['name'] as String?,
        done: (j['done'] as num?)?.toInt() ?? 0,
        total: (j['total'] as num?)?.toInt() ?? 0,
        since: DateTime.tryParse(j['since'] as String? ?? ''),
      );
}

class Session {
  final String id;
  final String agent;
  final String? agentSessionId;
  final String? name;
  final TmuxLocation tmux;
  final String? cwd;
  final String? transcriptPath;
  final SessionStatus status;
  final String statusLabel;

  /// When [status] last changed; null from a node too old to say.
  final DateTime? statusSince;
  final SessionSource source;
  final FrontendKind frontend;
  final InputMode inputMode;
  final String? repo;
  final String? branch;
  final String? workspaceId;
  final Summary? summary;
  final Interaction? interaction;

  /// Also empty from a node too old to report them.
  final List<RunningSubagent> subagents;
  final List<RunningShell> shells;
  final List<RunningWorkflow> workflows;
  final String? nodeId;
  final String? nodeLabel;
  final bool offline;

  /// Node-computed on emit: true for a real pane, or a paneless session whose
  /// agent can spawn a viewer here.
  final bool canOpenTerminal;

  /// Node-computed on emit: argus can send the session a prompt now. The single
  /// signal for allowing a send.
  final bool canPrompt;

  /// Node-computed: the session takes image attachments with a prompt.
  final bool canAttachImage;

  /// The ID that names the session outside argus: `<agent>:<agent session
  /// id>`, which stays the same when the session is resumed in another pane,
  /// else [id] until the agent reports its session id.
  String get outwardId {
    final asid = agentSessionId ?? '';
    return asid.isEmpty ? id : '$agent:$asid';
  }

  const Session({
    required this.id,
    required this.agent,
    required this.tmux,
    required this.status,
    this.statusLabel = '',
    this.statusSince,
    required this.source,
    this.frontend = FrontendKind.unknown,
    this.inputMode = InputMode.none,
    this.agentSessionId,
    this.name,
    this.cwd,
    this.transcriptPath,
    this.repo,
    this.branch,
    this.workspaceId,
    this.summary,
    this.interaction,
    this.subagents = const [],
    this.shells = const [],
    this.workflows = const [],
    this.nodeId,
    this.nodeLabel,
    this.offline = false,
    this.canOpenTerminal = false,
    this.canPrompt = false,
    this.canAttachImage = false,
  });

  factory Session.fromJson(Map<String, dynamic> j) => Session(
        id: j['id'] as String,
        agent: j['agent'] as String? ?? '',
        agentSessionId: j['agent_session_id'] as String?,
        name: j['name'] as String?,
        tmux: TmuxLocation.fromJson(j['tmux'] as Map<String, dynamic>),
        cwd: j['cwd'] as String?,
        transcriptPath: j['transcript_path'] as String?,
        status: statusFromWire(j['status'] as String?),
        statusLabel: j['status_label'] as String? ?? '',
        statusSince: DateTime.tryParse(j['status_since'] as String? ?? ''),
        source: sourceFromWire(j['source'] as String?),
        frontend: frontendFromWire(j['frontend'] as String?),
        inputMode: inputModeFromWire(j['input_mode'] as String?),
        repo: j['repo'] as String?,
        branch: j['branch'] as String?,
        workspaceId: j['workspace_id'] as String?,
        summary: j['summary'] == null
            ? null
            : Summary.fromJson(j['summary'] as Map<String, dynamic>),
        interaction: j['interaction'] == null
            ? null
            : Interaction.fromJson(j['interaction'] as Map<String, dynamic>),
        subagents: (j['subagents'] as List?)
                ?.map((e) => RunningSubagent.fromJson(e as Map<String, dynamic>))
                .toList() ??
            const [],
        shells: (j['shells'] as List?)
                ?.map((e) => RunningShell.fromJson(e as Map<String, dynamic>))
                .toList() ??
            const [],
        workflows: (j['workflows'] as List?)
                ?.map((e) => RunningWorkflow.fromJson(e as Map<String, dynamic>))
                .toList() ??
            const [],
        nodeId: j['node_id'] as String?,
        nodeLabel: j['node_label'] as String?,
        offline: j['offline'] as bool? ?? false,
        canOpenTerminal: j['can_open_terminal'] as bool? ?? false,
        canPrompt: j['can_prompt'] as bool? ?? false,
        canAttachImage: j['can_attach_image'] as bool? ?? false,
      );

  /// This session marked offline.
  Session asOffline() => Session(
        id: id,
        agent: agent,
        agentSessionId: agentSessionId,
        name: name,
        tmux: tmux,
        cwd: cwd,
        transcriptPath: transcriptPath,
        status: status,
        statusLabel: statusLabel,
        statusSince: statusSince,
        source: source,
        frontend: frontend,
        inputMode: inputMode,
        repo: repo,
        branch: branch,
        workspaceId: workspaceId,
        summary: summary,
        interaction: interaction,
        subagents: subagents,
        shells: shells,
        workflows: workflows,
        nodeId: nodeId,
        nodeLabel: nodeLabel,
        offline: true,
        canOpenTerminal: canOpenTerminal,
        canPrompt: canPrompt,
      );

  /// The label shown wherever a session needs a title: repo, else name, else id.
  String get displayTitle => (repo?.isNotEmpty ?? false)
      ? repo!
      : (name?.isNotEmpty ?? false)
          ? name!
          : id;

  /// The Claude session name, shown as a secondary label beside [displayTitle].
  /// Null when it would duplicate the primary title (e.g. repo is empty, so the
  /// name is already the title).
  String? get displayName =>
      (name?.isNotEmpty ?? false) && name != displayTitle ? name : null;

  /// Whether argus can drive this session's terminal. Mirrors the backend
  /// session.Controllable(): true when the session has a pane.
  bool get controllable => tmux.paneId.isNotEmpty;

  /// Whether argus can send a free-text prompt to this session by any channel.
  /// Mirrors the backend session.AcceptsInput(): true for tmux (pane) and for
  /// API agents like opencode, false for decision-only sessions.
  bool get acceptsInput => inputMode != InputMode.none;

  /// A permission, question or plan awaiting the user. Mirrors the backend
  /// session.InteractionPending().
  bool get interactionPending =>
      interaction != null && interaction!.kind != InteractionKind.idle;

  /// Waiting on a pending prompt, as opposed to having finished its turn.
  bool get blocked =>
      status == SessionStatus.awaitingInput && interactionPending;

  /// Orders blocked sessions first.
  static int compareBlocked(Session a, Session b) =>
      a.blocked == b.blocked ? 0 : (a.blocked ? -1 : 1);

  /// Orders the most recently active first, then by id; a session with no
  /// known activity goes last.
  static int compareActivity(Session a, Session b) {
    final c = _activity(b).compareTo(_activity(a));
    return c != 0 ? c : a.id.compareTo(b.id);
  }

  static final _never = DateTime.fromMillisecondsSinceEpoch(0, isUtc: true);

  // Sorts call [_activity] O(n log n) times; a summary is immutable, so its
  // parsed time is kept with it.
  static final _activityOf = Expando<DateTime>();

  static DateTime _activity(Session s) {
    final sum = s.summary;
    if (sum == null) return _never;
    return _activityOf[sum] ??=
        DateTime.tryParse(sum.lastActivity ?? '') ?? _never;
  }

  /// Whether a paneless API session can be torn down (dismissed). Kill is
  /// unconditional, so status and interaction do not gate it.
  bool get _dismissable => inputMode == InputMode.api && !controllable;

  /// Whether the "Kill Session" action applies. A tmux session's pane is killed;
  /// a paneless API session is dismissed. The backend routes sessions.kill for
  /// both; this only gates when the single action is offered.
  bool get canKill => controllable || _dismissable;
}
