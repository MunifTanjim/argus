import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/session_repository.dart';
import '../state/gateway.dart' show nodeViasProvider;
import '../state/grouping.dart';
import '../state/sessions.dart';
import 'picker.dart';

/// The node choice of a dialog that acts on one node. Nodes from server.info
/// are preferred over session-derived nodes, so a node is offered even with
/// zero sessions.
mixin NodeChoice<T extends ConsumerStatefulWidget> on ConsumerState<T> {
  // Empty until the server.info call returns.
  List<NodeRef> _remoteNodes = const [];

  /// The chosen node; null when there is no picker (the sole node).
  String? chosenNodeId;

  /// Whether the caller fixed the node, so a node list load keeps it.
  bool get nodeFixed => false;

  /// Whether only spawn-capable nodes can be picked. A picker also
  /// starts on one.
  bool get requiresSpawn => true;

  /// Runs after a pick or a node list load moves the choice to another node.
  void nodeChanged() {}

  /// Seeds an unset choice from session-derived nodes, then loads the nodes
  /// from server.info.
  void initNodeChoice() {
    if (chosenNodeId == null) {
      final nodes = nodesFromSessions(ref.read(sessionsProvider).values);
      if (nodes.length >= 2) chosenNodeId = _defaultNode(nodes);
    }
    _loadNodes();
  }

  Future<void> _loadNodes() async {
    final result = await ref.read(sessionRepositoryProvider).nodes();
    if (!mounted) return;
    if (result case Ok(:final value) when value.isNotEmpty) {
      final prev = chosenNodeId;
      setState(() {
        _remoteNodes = value;
        if (!nodeFixed &&
            value.length >= 2 &&
            (prev == null || !value.any((n) => n.id == prev))) {
          chosenNodeId = _defaultNode(value);
        }
      });
      if (chosenNodeId != prev) nodeChanged();
    }
  }

  /// The node a picker starts on: the first spawn-capable node when
  /// [requiresSpawn], else the first node.
  String? _defaultNode(List<NodeRef> nodes) =>
      (requiresSpawn
          ? nodes.where((n) => n.spawnSupported).firstOrNull?.id
          : null) ??
      nodes.firstOrNull?.id;

  /// The nodes to offer. Call it from build.
  List<NodeRef> watchNodes() => _remoteNodes.isNotEmpty
      ? _remoteNodes
      : nodesFromSessions(ref.watch(sessionsProvider).values);

  /// The "Node" picker over [nodes]. It is read-only while [busy].
  Widget nodePickerField(List<NodeRef> nodes, {required bool busy}) {
    final node = nodes.where((n) => n.id == chosenNodeId).firstOrNull;
    return PickerField(
      label: 'Node',
      value: node?.label ?? 'Choose a node',
      onTap: busy ? null : () => _pickNode(nodes),
    );
  }

  Future<void> _pickNode(List<NodeRef> nodes) async {
    final vias = ref.read(nodeViasProvider);
    final v = await pickChoice(
      context,
      title: 'Node',
      selected: chosenNodeId,
      choices: [
        for (final n in nodes)
          Choice(
            value: n.id,
            title: n.label,
            subtitle: _nodeSubtitle(
              cantSpawn: requiresSpawn && !n.spawnSupported,
              via: vias[n.id],
            ),
            enabled: !requiresSpawn || n.spawnSupported,
          ),
      ],
    );
    if (v == null || v == chosenNodeId || !mounted) return;
    setState(() => chosenNodeId = v);
    nodeChanged();
  }
}

/// A node choice's subtitle, as "can't spawn · via tcp"; null when empty.
String? _nodeSubtitle({required bool cantSpawn, String? via}) {
  final parts = [if (cantSpawn) "can't spawn", if (via != null) 'via $via'];
  return parts.isEmpty ? null : parts.join(' · ');
}
