class Usage {
  final int input;
  final int output;
  final int cacheRead;
  final int cacheCreation;

  const Usage({
    this.input = 0,
    this.output = 0,
    this.cacheRead = 0,
    this.cacheCreation = 0,
  });

  int get context => input + cacheRead + cacheCreation;

  factory Usage.fromJson(Map<String, dynamic>? j) {
    if (j == null) return const Usage();
    int n(String k) => (j[k] as num?)?.toInt() ?? 0;
    return Usage(
      input: n('input'),
      output: n('output'),
      cacheRead: n('cacheRead'),
      cacheCreation: n('cacheCreation'),
    );
  }

  Map<String, dynamic> toJson() => {
    'input': input,
    'output': output,
    'cacheRead': cacheRead,
    'cacheCreation': cacheCreation,
  };
}

enum EntryKind {
  user,
  thinking,
  text,
  tool,
  subagent,
  skill,
  turnEnd,
  system,
  compact,
  shell,
  unknown,
}

EntryKind entryKindFromWire(String? s) {
  switch (s) {
    case 'user':
      return EntryKind.user;
    case 'thinking':
      return EntryKind.thinking;
    case 'text':
      return EntryKind.text;
    case 'tool':
      return EntryKind.tool;
    case 'subagent':
      return EntryKind.subagent;
    case 'skill':
      return EntryKind.skill;
    case 'turn_end':
      return EntryKind.turnEnd;
    case 'system':
      return EntryKind.system;
    case 'compact':
      return EntryKind.compact;
    case 'shell':
      return EntryKind.shell;
    default:
      return EntryKind.unknown;
  }
}

String entryKindToWire(EntryKind k) =>
    k == EntryKind.turnEnd ? 'turn_end' : k.name;

/// One `<argus-message>` block of a user prompt, parsed by the node.
class ArgusMessage {
  final String id;
  final String kind;
  final String? from;
  final String? session;
  final String? replyTo;
  final String? child;
  final String? childSession;
  final String body;

  const ArgusMessage({
    required this.id,
    required this.kind,
    this.from,
    this.session,
    this.replyTo,
    this.child,
    this.childSession,
    required this.body,
  });

  factory ArgusMessage.fromJson(Map<String, dynamic> j) => ArgusMessage(
    id: j['id'] as String? ?? '',
    kind: j['kind'] as String? ?? '',
    from: j['from'] as String?,
    session: j['session'] as String?,
    replyTo: j['replyTo'] as String?,
    child: j['child'] as String?,
    childSession: j['childSession'] as String?,
    body: j['body'] as String? ?? '',
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'kind': kind,
    if (from != null) 'from': from,
    if (session != null) 'session': session,
    if (replyTo != null) 'replyTo': replyTo,
    if (child != null) 'child': child,
    if (childSession != null) 'childSession': childSession,
    'body': body,
  };
}

/// A git or GitHub operation a tool call performed: a pull request created,
/// edited or found already open (kind `pr`), or a branch pushed (kind `push`).
class GitOp {
  final String kind;
  final int number;
  final String url;

  /// For a pull request: `created`, `edited` or `existing`.
  final String action;
  final String branch;

  const GitOp({
    this.kind = '',
    this.number = 0,
    this.url = '',
    this.action = '',
    this.branch = '',
  });

  factory GitOp.fromJson(Map<String, dynamic> j) => GitOp(
    kind: j['kind'] as String? ?? '',
    number: j['number'] as int? ?? 0,
    url: j['url'] as String? ?? '',
    action: j['action'] as String? ?? '',
    branch: j['branch'] as String? ?? '',
  );

  Map<String, dynamic> toJson() => {
    'kind': kind,
    if (number != 0) 'number': number,
    if (url.isNotEmpty) 'url': url,
    if (action.isNotEmpty) 'action': action,
    if (branch.isNotEmpty) 'branch': branch,
  };
}

/// The node's summary of a run of tool calls, carried on the run's last entry.
class Group {
  final String summary;
  final int count;
  final List<(String, int)> countByKind;

  /// The time spent in the group's thinking, in milliseconds; 0 when the
  /// agent does not record it.
  final int thinkingDuration;

  const Group({
    this.summary = '',
    this.count = 0,
    this.countByKind = const [],
    this.thinkingDuration = 0,
  });

  factory Group.fromJson(Map<String, dynamic> j) => Group(
    summary: j['summary'] as String? ?? '',
    count: (j['count'] as num?)?.toInt() ?? 0,
    countByKind: [
      for (final p in (j['countByKind'] as List?) ?? const [])
        if (p case [final String k, final num n]) (k, n.toInt()),
    ],
    thinkingDuration: (j['thinkingDuration'] as num?)?.toInt() ?? 0,
  );

  Map<String, dynamic> toJson() => {
    'summary': summary,
    'count': count,
    'countByKind': [
      for (final (k, n) in countByKind) [k, n],
    ],
    if (thinkingDuration > 0) 'thinkingDuration': thinkingDuration,
  };
}

/// Teammates are also modeled as subagents (with [isTeammate] set).
class Subagent {
  final String id;
  final String name;
  final String type;
  final String desc;
  final String status;
  final String color;
  final bool isTeammate;
  final bool idle;
  final bool hasTrace;
  final List<Entry> trace;

  /// The sender's one-line summary of its message (teammates only).
  final String summary;

  const Subagent({
    this.id = '',
    this.name = '',
    this.type = '',
    this.desc = '',
    this.status = '',
    this.color = '',
    this.isTeammate = false,
    this.idle = false,
    this.hasTrace = false,
    this.trace = const [],
    this.summary = '',
  });

  factory Subagent.fromJson(Map<String, dynamic> j) => Subagent(
    id: j['id'] as String? ?? '',
    name: j['name'] as String? ?? '',
    type: j['type'] as String? ?? '',
    desc: j['desc'] as String? ?? '',
    status: j['status'] as String? ?? '',
    color: j['color'] as String? ?? '',
    isTeammate: j['isTeammate'] as bool? ?? false,
    idle: j['idle'] as bool? ?? false,
    hasTrace: j['hasTrace'] as bool? ?? false,
    trace:
        (j['trace'] as List?)
            ?.map((e) => Entry.fromJson(e as Map<String, dynamic>))
            .toList() ??
        const [],
    summary: j['summary'] as String? ?? '',
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'type': type,
    'desc': desc,
    'status': status,
    'color': color,
    'isTeammate': isTeammate,
    'idle': idle,
    'hasTrace': hasTrace,
    if (trace.isNotEmpty) 'trace': trace.map((e) => e.toJson()).toList(),
    if (summary.isNotEmpty) 'summary': summary,
  };
}

/// A Workflow tool run, carried on its [EntryKind.tool] entry.
class WorkflowRef {
  final String runId;

  /// The Workflow tool call that launched the run; its input holds the script.
  final String toolId;
  final String name;
  final String status;
  final bool remote;

  const WorkflowRef({
    this.runId = '',
    this.toolId = '',
    this.name = '',
    this.status = '',
    this.remote = false,
  });

  factory WorkflowRef.fromJson(Map<String, dynamic> j) => WorkflowRef(
    runId: j['runId'] as String? ?? '',
    toolId: j['toolId'] as String? ?? '',
    name: j['name'] as String? ?? '',
    status: j['status'] as String? ?? '',
    remote: j['remote'] as bool? ?? false,
  );

  Map<String, dynamic> toJson() => {
    'runId': runId,
    'toolId': toolId,
    'name': name,
    'status': status,
    'remote': remote,
  };
}

/// One unit of the flat transcript timeline. Fields are used per [kind].
class Entry {
  final String id;
  final EntryKind kind;
  final String? timestamp;
  final String? text;
  final bool signature;
  final String? toolName;
  final String? toolId;
  final String? toolInput;
  final String? inputPreview;
  final String? result;
  final bool resultIsError;
  final GitOp? gitOp;
  final List<Subagent> subagents;
  // workflow
  final WorkflowRef? workflow;
  // The node says there is no input or result to fetch; false from older nodes.
  final bool noBody;
  // The node's summary of the tool-call group this entry ends.
  final Group? group;
  // turn_end
  final String? modelName;
  final String? modelColor;
  final Usage usage;
  final String? stopReason;
  final int durationMs;
  final int thinking;
  final int toolCount;
  final bool interrupted;
  final bool hasContext;
  final double contextPct;
  final double contextFirstPct;
  final int contextDeltaTokens;
  // system / compact / shell
  final String? summary;
  final String? label;
  final String? detail;
  final bool isError;
  // user: the prompt's argus messages; [text] keeps the raw prompt
  final List<ArgusMessage> argusMessages;

  const Entry({
    required this.id,
    required this.kind,
    this.timestamp,
    this.text,
    this.signature = false,
    this.toolName,
    this.toolId,
    this.toolInput,
    this.inputPreview,
    this.result,
    this.resultIsError = false,
    this.gitOp,
    this.subagents = const [],
    this.workflow,
    this.noBody = false,
    this.group,
    this.modelName,
    this.modelColor,
    this.usage = const Usage(),
    this.stopReason,
    this.durationMs = 0,
    this.thinking = 0,
    this.toolCount = 0,
    this.interrupted = false,
    this.hasContext = false,
    this.contextPct = 0,
    this.contextFirstPct = 0,
    this.contextDeltaTokens = 0,
    this.summary,
    this.label,
    this.detail,
    this.isError = false,
    this.argusMessages = const [],
  });

  Subagent? get soleSubagent => subagents.length == 1 ? subagents.first : null;

  bool get isTeammate => soleSubagent?.isTeammate ?? false;

  bool get isToolCall =>
      kind == EntryKind.tool ||
      kind == EntryKind.skill ||
      (kind == EntryKind.subagent && !isTeammate);

  factory Entry.fromJson(Map<String, dynamic> j) => Entry(
    id: j['id'] as String? ?? '',
    kind: entryKindFromWire(j['kind'] as String?),
    timestamp: j['timestamp'] as String?,
    text: j['text'] as String?,
    signature: j['signature'] as bool? ?? false,
    toolName: j['toolName'] as String?,
    toolId: j['toolId'] as String?,
    toolInput: j['toolInput'] as String?,
    inputPreview: j['inputPreview'] as String?,
    result: j['result'] as String?,
    resultIsError: j['resultIsError'] as bool? ?? false,
    gitOp: j['gitOp'] == null
        ? null
        : GitOp.fromJson(j['gitOp'] as Map<String, dynamic>),
    subagents:
        (j['subagents'] as List?)
            ?.map((e) => Subagent.fromJson(e as Map<String, dynamic>))
            .toList() ??
        const [],
    workflow: j['workflow'] == null
        ? null
        : WorkflowRef.fromJson(j['workflow'] as Map<String, dynamic>),
    noBody: j['noBody'] as bool? ?? false,
    group: j['group'] == null
        ? null
        : Group.fromJson(j['group'] as Map<String, dynamic>),
    modelName: j['modelName'] as String?,
    modelColor: j['modelColor'] as String?,
    usage: Usage.fromJson(j['usage'] as Map<String, dynamic>?),
    stopReason: j['stopReason'] as String?,
    durationMs: (j['durationMs'] as num?)?.toInt() ?? 0,
    thinking: (j['thinking'] as num?)?.toInt() ?? 0,
    toolCount: (j['toolCount'] as num?)?.toInt() ?? 0,
    interrupted: j['interrupted'] as bool? ?? false,
    hasContext: j['hasContext'] as bool? ?? false,
    contextPct: (j['contextPct'] as num?)?.toDouble() ?? 0,
    contextFirstPct: (j['contextFirstPct'] as num?)?.toDouble() ?? 0,
    contextDeltaTokens: (j['contextDeltaTokens'] as num?)?.toInt() ?? 0,
    summary: j['summary'] as String?,
    label: j['label'] as String?,
    detail: j['detail'] as String?,
    isError: j['isError'] as bool? ?? false,
    argusMessages:
        (j['argusMessages'] as List?)
            ?.map((e) => ArgusMessage.fromJson(e as Map<String, dynamic>))
            .toList() ??
        const [],
  );

  /// Wire form: omits [toolInput]/[result], like the server's
  /// Entry.MarshalJSON.
  Map<String, dynamic> toJson() => {
    'id': id,
    'kind': entryKindToWire(kind),
    if (timestamp != null) 'timestamp': timestamp,
    if (text != null) 'text': text,
    if (signature) 'signature': signature,
    if (toolName != null) 'toolName': toolName,
    if (toolId != null) 'toolId': toolId,
    if (inputPreview != null) 'inputPreview': inputPreview,
    if (resultIsError) 'resultIsError': resultIsError,
    if (subagents.isNotEmpty)
      'subagents': subagents.map((s) => s.toJson()).toList(),
    if (workflow != null) 'workflow': workflow!.toJson(),
    if (gitOp != null) 'gitOp': gitOp!.toJson(),
    if (noBody) 'noBody': noBody,
    if (group != null) 'group': group!.toJson(),
    if (modelName != null) 'modelName': modelName,
    if (modelColor != null) 'modelColor': modelColor,
    'usage': usage.toJson(),
    if (stopReason != null) 'stopReason': stopReason,
    if (durationMs != 0) 'durationMs': durationMs,
    if (thinking != 0) 'thinking': thinking,
    if (toolCount != 0) 'toolCount': toolCount,
    if (interrupted) 'interrupted': interrupted,
    if (hasContext) 'hasContext': hasContext,
    if (contextPct != 0) 'contextPct': contextPct,
    if (contextFirstPct != 0) 'contextFirstPct': contextFirstPct,
    if (contextDeltaTokens != 0) 'contextDeltaTokens': contextDeltaTokens,
    if (summary != null) 'summary': summary,
    if (label != null) 'label': label,
    if (detail != null) 'detail': detail,
    if (isError) 'isError': isError,
    if (argusMessages.isNotEmpty)
      'argusMessages': argusMessages.map((m) => m.toJson()).toList(),
  };

  /// Entries ship without [toolInput]/[result] (see the server's
  /// Entry.MarshalJSON).
  Entry withToolBody(ToolDetail d) => Entry(
    id: id,
    kind: kind,
    timestamp: timestamp,
    text: text,
    signature: signature,
    toolName: toolName,
    toolId: toolId,
    toolInput: d.toolInput,
    inputPreview: inputPreview,
    result: d.result,
    resultIsError: d.resultIsError,
    gitOp: gitOp,
    subagents: subagents,
    group: group,
  );
}

/// ToolDetail is one tool item's heavy body, fetched on demand via
/// sessions.toolDetail / sessions.historyToolDetail.
class ToolDetail {
  final String? toolInput;
  final String? result;
  final bool resultIsError;

  const ToolDetail({this.toolInput, this.result, this.resultIsError = false});

  factory ToolDetail.fromJson(Map<String, dynamic> j) => ToolDetail(
    toolInput: j['toolInput'] as String?,
    result: j['result'] as String?,
    resultIsError: j['resultIsError'] as bool? ?? false,
  );
}

class QueuedPrompt {
  final String text;

  const QueuedPrompt({required this.text});

  factory QueuedPrompt.fromJson(Map<String, dynamic> j) =>
      QueuedPrompt(text: j['text'] as String? ?? '');
}

class TranscriptDelta {
  final String subId;
  final int fromIndex;
  final List<Entry> entries;

  /// Replaces the queued prompts when present; null leaves them unchanged.
  final List<QueuedPrompt>? queue;

  const TranscriptDelta({
    required this.subId,
    required this.fromIndex,
    required this.entries,
    this.queue,
  });

  factory TranscriptDelta.fromJson(Map<String, dynamic> j) => TranscriptDelta(
    subId: j['sub_id'] as String? ?? '',
    fromIndex: (j['from_index'] as num?)?.toInt() ?? 0,
    entries:
        (j['entries'] as List?)
            ?.map((e) => Entry.fromJson(e as Map<String, dynamic>))
            .toList() ??
        const [],
    queue: (j['queue'] as List?)
        ?.map((e) => QueuedPrompt.fromJson(e as Map<String, dynamic>))
        .toList(),
  );
}
