import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_riverpod/legacy.dart';

import '../core/result.dart';
import '../transport/gateway_client.dart';
import '../transport/jsonrpc.dart';
import 'compat.dart';
import 'gateway.dart';
import 'grouping.dart';

/// Low-level wrapper over the session control RPCs. The UI depends on
/// `SessionRepository` rather than on this service directly; the repository
/// wraps it. Resolves the client fresh on each call so that reconnects (which
/// replace the manager's internal client) are transparent.
///
/// Every method returns a [Result]: a missing client or a failed RPC surfaces
/// as [Error] instead of throwing or silently doing nothing.
class SessionService {
  SessionService(this._clientOf);
  final GatewayClient? Function() _clientOf;

  /// Runs [body] against the current client, mapping a null client or any
  /// thrown error to [Error].
  Future<Result<T>> _guard<T>(Future<T> Function(GatewayClient c) body) async {
    final c = _clientOf();
    if (c == null) return Result.error(StateError('not connected'));
    try {
      return Result.ok(await body(c));
    } catch (e) {
      return Result.error(e);
    }
  }

  Future<Result<void>> respond(Map<String, dynamic> params) =>
      _guard((c) => c.call('sessions.respond', params));

  Future<Result<void>> sendInput(String sessionId, String text) =>
      _guard((c) => c.call('sessions.input', {
            'session_id': sessionId,
            'text': text,
            'submit': true,
            'prepare': true,
          }));

  /// Uploads an image for [sessionId] and returns its upload id.
  Future<Result<String>> uploadFile(String sessionId, Uint8List data) =>
      _guard((c) async {
        final r = await c.call('file.upload', {
          'session_id': sessionId,
          'data': data,
        });
        return (r as Map)['id'] as String;
      });

  /// Sends a prompt with image attachments; returns the node's warning, if any.
  Future<Result<String?>> sendInputWithImages(
    String sessionId,
    String text,
    List<String> attachments,
  ) =>
      _guard((c) async {
        final r = await c.call('sessions.input', {
          'session_id': sessionId,
          'text': text,
          'submit': true,
          'prepare': false,
          'attachments': attachments,
        });
        return (r as Map?)?['warning'] as String?;
      });

  Future<Result<String>> capture(String sessionId) => _guard((c) async {
        final r = await c.call('sessions.capture', {'session_id': sessionId});
        return (r as Map?)?['screen'] as String? ?? '';
      });

  Future<Result<void>> sendKeys(String sessionId, List<String> keys) =>
      _guard((c) => c.call('sessions.key', {
            'session_id': sessionId,
            'keys': keys,
          }));

  Future<Result<void>> sendRaw(String sessionId, String text) =>
      _guard((c) => c.call('sessions.input', {
            'session_id': sessionId,
            'text': text,
            'submit': false,
            'prepare': false,
          }));

  Future<Result<void>> spawn({
    String? nodeId,
    String? cwd,
    String? agent,
    String? model,
    String? name,
    String? prompt,
  }) =>
      _guard((c) => c.call('sessions.spawn', {
            if (prompt != null && prompt.isNotEmpty) 'prompt': prompt,
            if (nodeId != null && nodeId.isNotEmpty) 'node_id': nodeId,
            if (cwd != null && cwd.isNotEmpty) 'cwd': cwd,
            if (agent != null && agent.isNotEmpty) 'agent': agent,
            if (model != null && model.isNotEmpty) 'model': model,
            if (name != null && name.isNotEmpty) 'name': name,
          }));

  Future<Result<ResumeOutcome>> resume({
    String? nodeId,
    required String agent,
    required String agentSessionId,
    required String cwd,
  }) =>
      _guard((c) async {
        final r = await c.call('sessions.resume', {
          'agent': agent,
          'agent_session_id': agentSessionId,
          'cwd': cwd,
          if (nodeId != null && nodeId.isNotEmpty) 'node_id': nodeId,
        }) as Map?;
        return ResumeOutcome(sessionId: r?['session_id'] as String? ?? '');
      });

  /// An empty [nodeId] targets the sole node.
  Future<Result<List<AgentInfo>>> listAgents(String? nodeId) =>
      _guard((c) async {
        final r = await c.call('agents.list', {
          if (nodeId != null && nodeId.isNotEmpty) 'node_id': nodeId,
        });
        final list = (r as Map?)?['agents'] as List? ?? const [];
        return [
          for (final a in list)
            AgentInfo(
              id: (a as Map)['id'] as String? ?? '',
              name: a['name'] as String? ?? '',
              color: a['color'] as String? ?? '',
              spawnable: a['spawnable'] as bool? ?? false,
            ),
        ];
      });

  /// An empty [nodeId] targets the sole node. A node too old to know the
  /// method offers no models.
  Future<Result<List<ModelInfo>>> listModels(String? nodeId, String agent) =>
      _guard((c) async {
        try {
          final r = await c.call('agent.model.list', {
            'agent': agent,
            if (nodeId != null && nodeId.isNotEmpty) 'node_id': nodeId,
          });
          final list = (r as Map?)?['models'] as List? ?? const [];
          return [
            for (final m in list)
              ModelInfo(
                id: (m as Map)['id'] as String? ?? '',
                name: m['name'] as String? ?? '',
              ),
          ];
        } on RpcError catch (e) {
          if (e.isMethodNotFound) return const <ModelInfo>[];
          rethrow;
        }
      });

  /// An empty [nodeId] targets the sole node.
  Future<Result<DirCompletion>> completeDir(String? nodeId, String path) =>
      _guard((c) async {
        final r = await c.call('host.completeDir', {
          'path': path,
          if (nodeId != null && nodeId.isNotEmpty) 'node_id': nodeId,
        }) as Map?;
        return DirCompletion(
          home: r?['home'] as String? ?? '',
          paths: [for (final p in r?['paths'] as List? ?? const []) p as String],
        );
      });

  /// A node too old to know the method offers no completions.
  Future<Result<List<PromptCompletion>>> completePrompt(
          String sessionId, String trigger) =>
      _guard((c) async {
        try {
          final r = await c.call('session.prompt.complete', {
            'session_id': sessionId,
            'trigger': trigger,
          });
          final list = (r as Map?)?['items'] as List? ?? const [];
          return [
            for (final i in list)
              PromptCompletion(
                name: (i as Map)['name'] as String? ?? '',
                description: i['description'] as String? ?? '',
              ),
          ];
        } on RpcError catch (e) {
          if (e.isMethodNotFound) return const <PromptCompletion>[];
          rethrow;
        }
      });

  Future<Result<void>> kill(String sessionId) =>
      _guard((c) => c.call('sessions.kill', {'session_id': sessionId}));

  /// How many live sessions a kill of [sessionId] also kills.
  Future<Result<int>> descendantCount(String sessionId) => _guard((c) async {
        final r = await c.call('session.descendant.count', {'session_id': sessionId});
        return (r as Map)['count'] as int;
      });

  /// Renames a session through the agent's own rename feature. Returns
  /// whether the agent has applied the name; false means it takes it later.
  Future<Result<bool>> rename(String sessionId, String name) =>
      _guard((c) async {
        final r = await c.call('session.rename', {
          'session_id': sessionId,
          'name': name,
        });
        return (r as Map?)?['applied'] as bool? ?? false;
      });

  /// Fetches server-wide metadata (version + connected nodes) for the settings
  /// screen (server.info).
  Future<Result<ServerInfo>> serverInfo() => _guard((c) async {
        final r = await c.call('server.info') as Map<String, dynamic>;
        return ServerInfo(
          version: r['version'] as String? ?? '',
          nodes: _parseNodes(r['nodes'] as List? ?? const []),
        );
      });

  /// Lists the nodes connected to the gateway, so the spawn picker can offer a
  /// target even before any session exists on that node. Derived from server.info.
  Future<Result<List<NodeRef>>> nodes() async => switch (await serverInfo()) {
        Ok(:final value) => Result.ok(value.nodes),
        Error(:final error) => Result.error(error),
      };
}

/// Server-wide metadata returned by server.info.
class ServerInfo {
  const ServerInfo({required this.version, required this.nodes});
  final String version;
  final List<NodeRef> nodes;

  /// Whether the server meets the app's minimum server version.
  bool get supported => isSupported(version, minServerVersion);
}

/// Parses node maps (from server.info) into [NodeRef]s, dropping any with an empty
/// id. A gateway always sends non-empty ids; a plain node serves itself with an
/// empty id for its directly-connected TUI, which the app never hits.
List<NodeRef> _parseNodes(List<dynamic> raw) => raw
    .map((e) => e as Map<String, dynamic>)
    .map((m) {
      final id = m['id'] as String? ?? '';
      final label = m['label'] as String?;
      final version = m['version'] as String? ?? '';
      final outdated = !isSupported(version, minNodeVersion);
      // An outdated node gets no capabilities, so every capability gate hides it.
      final caps = outdated ? null : m['capabilities'] as Map<String, dynamic>?;
      return NodeRef(
        id,
        label != null && label.isNotEmpty ? label : id,
        spawnSupported: caps?['spawn_session'] as bool? ?? false,
        terminalSupported: caps?['terminal'] as bool? ?? false,
        hostWakelockSupported: caps?['host_wakelock'] as bool? ?? false,
        version: version,
      );
    })
    .where((n) => n.id.isNotEmpty)
    .toList();

final sessionServiceProvider = Provider<SessionService>(
  (ref) => SessionService(() => ref.read(gatewayProvider)?.client),
);

/// Bumped on every gateway roster change (node.event), so [serverInfoProvider]
/// refetches when a node joins or leaves after connect instead of waiting for a
/// reconnect.
final rosterRevisionProvider = StateProvider<int>((ref) => 0);

/// Read of server metadata (version + nodes) for the settings screen. Resolves
/// to null when the call fails (e.g. not connected).
final serverInfoProvider = FutureProvider.autoDispose<ServerInfo?>((ref) async {
  ref.watch(connStateProvider); // refetch on (re)connect
  ref.watch(rosterRevisionProvider); // refetch on roster change (node.event)
  final result = await ref.read(sessionServiceProvider).serverInfo();
  return switch (result) {
    Ok(:final value) => value,
    Error() => null,
  };
});

/// Ids of connected nodes older than the app's minimum node version. Their
/// sessions take no actions (see session_detail_screen.dart).
final outdatedNodeIdsProvider = Provider.autoDispose<Set<String>>((ref) => {
      for (final n in ref.watch(serverInfoProvider).value?.nodes ?? const <NodeRef>[])
        if (n.outdated) n.id,
    });
