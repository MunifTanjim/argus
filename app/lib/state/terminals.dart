import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../e2e/aggregate.dart' show sortByNode;
import '../models/terminal.dart';
import '../transport/gateway_client.dart';
import 'toggle_set.dart';

class TerminalsState {
  const TerminalsState({
    this.terminals = const [],
    this.loaded = false,
    this.error,
  });

  final List<NodeTerminal> terminals;
  final bool loaded;
  final String? error; // the last load failed; terminals are the last good list
}

/// Every connected node's terminals. A node that failed while others answered
/// keeps its last good terminals.
class TerminalsNotifier extends Notifier<TerminalsState> {
  var _generation = 0;
  Future<void>? _running;
  GatewayClient? _again; // a load requested while one runs

  @override
  TerminalsState build() => const TerminalsState();

  /// Loads one at a time. Loads requested while one runs fold into a single
  /// rerun after it; every caller completes when the last run does.
  Future<void> load(GatewayClient? client) {
    if (client == null) return Future.value();
    _again = client;
    return _running ??= _drain();
  }

  Future<void> _drain() async {
    try {
      for (var c = _again; c != null; c = _again) {
        _again = null;
        await _loadOnce(c);
      }
    } finally {
      // Cleared with the last check, so a load arriving after it starts a run.
      _running = null;
    }
  }

  Future<void> _loadOnce(GatewayClient client) async {
    final gen = ++_generation;
    try {
      final res = await client.call('terminal.list');
      if (gen != _generation) return;
      final failed = res is Map ? res['failed_nodes'] : null;
      final kept = failed is List && failed.isNotEmpty
          ? [
              for (final t in state.terminals)
                if (failed.contains(t.nodeId)) t,
            ]
          : const <NodeTerminal>[];
      state = TerminalsState(
        terminals: sortByNode(
          [...parseTerminalList(res), ...kept],
          (t) => '${t.nodeLabel}\u0000${t.nodeId}',
        ),
        loaded: true,
      );
    } catch (e) {
      if (gen != _generation) return;
      state = TerminalsState(
        terminals: state.terminals,
        loaded: state.loaded,
        error: '$e',
      );
    }
  }

  void clear() {
    _generation++;
    _again = null;
    state = const TerminalsState();
  }
}

final terminalsProvider = NotifierProvider<TerminalsNotifier, TerminalsState>(
  TerminalsNotifier.new,
);

/// The nodes whose terminals the terminal list folds. Kept in memory: every
/// app start shows all terminals.
final foldedTerminalNodesProvider =
    NotifierProvider<ToggleSet<String>, Set<String>>(ToggleSet<String>.new);
