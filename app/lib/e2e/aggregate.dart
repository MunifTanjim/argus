// Client-side aggregation primitives — a Dart port of Go internal/client/aggregate.go.
// Reproduces the gateway's node-qualified addressing so a blind gateway can relay
// while the client merges/routes across nodes.

/// RPC error code returned from push.test (and nodes) when the push target is
/// permanently gone (HTTP 404/410). Mirrors api.CodePushGone on the server side.
const pushGoneCode = 410;

/// Methods sent to every connected node channel. Each node holds its own device
/// store, so these calls must reach all of them. push.vapidKey stays
/// a gateway passthrough (the subscription is created once; nodes store the target).
const Set<String> pushFanoutMethods = {
  'push.register',
  'push.unregister',
  'push.test',
  'push.setPause',
};

/// Methods carrying a composite session_id the client splits and routes to a node.
const Set<String> sessionAddressed = {
  'sessions.transcriptView', 'sessions.toolDetail', 'sessions.capture', 'sessions.input',
  'file.upload',
  'sessions.key', 'sessions.respond', 'sessions.kill', 'sessions.changedFiles',
  'sessions.fileDiff', 'sessions.commits', 'sessions.commitFiles', 'sessions.focus',
  'session.rename', 'session.prompt.complete', 'session.descendant.count', 'sessions.tasks',
  'sessions.workflow', 'transcript.subscribe', 'terminal.open',
};

/// Methods routed by an explicit node_id (or the sole node).
const Set<String> nodeAddressed = {
  'sessions.spawn', 'sessions.resume', 'agents.list', 'agent.model.list',
  'sessions.exportBundle',
  'sessions.historySessions', 'sessions.historyTranscript', 'sessions.historyToolDetail',
  'sessions.historyWorkflow',
  'terminal.create', 'host.info', 'host.setWakelock', 'host.completeDir',
  'project.add',
};

/// Methods routed to the node named by node_id, or to the gateway without one
/// (never to the sole node).
const Set<String> serverAddressed = {
  'server.checkUpgrade', 'server.upgrade', 'server.restart',
};

bool routesToNode(Object? params) =>
    (stringField(params, 'node_id') ?? '').isNotEmpty;

/// Methods carrying a term_id, routed to the node the terminal was opened on.
const Set<String> terminalHandleAddressed = {
  'terminal.input', 'terminal.resize', 'terminal.close',
};

/// Methods carrying the user's input, which must reach a node in the order it
/// was sent, also across a link switch.
const Set<String> inputMethods = {
  'terminal.input', 'sessions.input', 'sessions.key',
};

/// Methods carrying a composite terminal_id the client splits and routes to a
/// node. terminal.open joins them when it names a terminal_id.
const Set<String> terminalAddressed = {'terminal.kill', 'terminal.rename'};

/// Methods carrying a composite workspace_id the client splits and routes to a
/// node.
const Set<String> workspaceAddressed = {
  'workspace.changedFiles', 'workspace.diff', 'workspace.listDir',
  'workspace.readFile', 'workspace.commits', 'workspace.commitFiles',
  'workspace.remove', 'workspace.setTarget', 'workspace.runSetup',
  'workspace.setupLog',
};

/// Methods carrying a composite project_id the client splits and routes to a
/// node.
const Set<String> projectAddressed = {
  'workspace.create', 'project.rename', 'project.setHidden',
  'project.setPinned', 'project.forget', 'project.branches', 'project.prs',
  'project.issues',
};

/// Methods mapped to the result field that carries a node-local id that must
/// be composited.
const Map<String, String> compositeResultFields = {
  'sessions.spawn': 'session_id',
  'sessions.resume': 'session_id',
  'project.add': 'project_id',
  'workspace.create': 'workspace_id',
};

/// Composites the node-local id that [compositeResultFields] names for
/// [method] in [res]. Other results are returned unchanged.
Object? compositeResult(String method, Object? res, String nodeId) {
  final field = compositeResultFields[method];
  if (field == null || res is! Map) return res;
  return compositeField(res.cast<String, dynamic>(), field, nodeId);
}

/// Rewrites [res]'s node-local id in [field] to its composite id. [res] is
/// returned unchanged when [field] is absent or empty.
Map<String, dynamic> compositeField(
  Map<String, dynamic> res,
  String field,
  String nodeId,
) {
  final local = res[field];
  if (local is! String || local.isEmpty) return res;
  return {...res, field: compositeId(nodeId, local)};
}

String compositeId(String nodeId, String id) => '$nodeId:$id';

/// Splits a composite id on the FIRST ':'. ok is false when there is no ':'.
(String, String, bool) splitCompositeId(String s) {
  final i = s.indexOf(':');
  if (i < 0) return ('', s, false);
  return (s.substring(0, i), s.substring(i + 1), true);
}

Map<String, dynamic> withOriginJson(Map<String, dynamic> s, String nodeId, String? label) {
  final id = s['id'];
  final ws = s['workspace_id'];
  return {
    ...s,
    'id': compositeId(nodeId, id is String ? id : ''),
    if (ws is String && ws.isNotEmpty) 'workspace_id': compositeId(nodeId, ws),
    'node_id': nodeId,
    'node_label': label,
    'offline': false,
  };
}

/// Stamps a node-local project with its origin and composites its project and
/// workspace ids, so they match the composited session workspace_id.
Map<String, dynamic> projectWithOriginJson(
    Map<String, dynamic> p, String nodeId, String? label) {
  final ws = p['workspaces'];
  final id = p['id'];
  return {
    ...p,
    'id': compositeId(nodeId, id is String ? id : ''),
    'node_id': nodeId,
    'node_label': label,
    'workspaces': [
      if (ws is List)
        for (final w in ws)
          if (w is Map<String, dynamic>)
            {...w, 'id': compositeId(nodeId, w['id'] is String ? w['id'] as String : '')},
    ],
  };
}

Map<String, dynamic> terminalWithOriginJson(
    Map<String, dynamic> t, String nodeId, String? label) {
  final id = t['id'];
  final ws = t['workspace_id'];
  return {
    ...t,
    'id': compositeId(nodeId, id is String ? id : ''),
    if (ws is String && ws.isNotEmpty) 'workspace_id': compositeId(nodeId, ws),
    'node_id': nodeId,
    'node_label': label,
  };
}

/// Orders [items] by node [key], keeping each node's own order.
List<T> sortByNode<T>(List<T> items, String Function(T) key) {
  final indexed = [for (var i = 0; i < items.length; i++) (i, items[i])];
  indexed.sort((a, b) {
    final c = key(a.$2).compareTo(key(b.$2));
    return c != 0 ? c : a.$1.compareTo(b.$1);
  });
  return [for (final e in indexed) e.$2];
}

Map<String, dynamic> rewriteSessionId(Object? params, String id) {
  final m = <String, dynamic>{};
  if (params is Map) m.addAll(params.cast<String, dynamic>());
  m['session_id'] = id;
  return m;
}

String? stringField(Object? params, String field) {
  if (params is Map) {
    final v = params[field];
    if (v is String) return v;
  }
  return null;
}
