import 'dart:math';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/session_repository.dart';
import '../state/control.dart';
import '../state/gateway.dart' show nodeViasProvider;
import '../state/grouping.dart';
import '../state/terminals.dart';
import 'fold_header.dart';
import 'shell_drawer.dart';
import 'terminal_tile.dart';
import 'theme.dart';
import 'top_bar.dart';

class TerminalListScreen extends ConsumerWidget {
  const TerminalListScreen({super.key});

  Future<void> _create(BuildContext context, WidgetRef ref) async {
    final nodes = switch (await ref.read(sessionRepositoryProvider).nodes()) {
      Ok(:final value) => [
        for (final n in value)
          if (n.terminalSupported) n,
      ],
      Error() => const <NodeRef>[],
    };
    if (!context.mounted) return;
    String? nodeId;
    if (nodes.length > 1) {
      final vias = ref.read(nodeViasProvider);
      nodeId = await showDialog<String>(
        context: context,
        builder: (ctx) => SimpleDialog(
          title: const Text('New terminal on'),
          children: [
            for (final n in nodes)
              SimpleDialogOption(
                onPressed: () => Navigator.of(ctx).pop(n.id),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(n.label),
                    if (vias[n.id] case final via?)
                      Text(
                        'via $via',
                        style: TextStyle(
                          color: ctx.tokens.textDim,
                          fontSize: 11,
                        ),
                      ),
                  ],
                ),
              ),
          ],
        ),
      );
      if (nodeId == null) return;
    } else if (nodes.length == 1) {
      nodeId = nodes.single.id;
    }
    if (context.mounted) await createTerminal(context, ref, nodeId);
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final terms = ref.watch(terminalsProvider).terminals;
    final capable =
        ref
            .watch(serverInfoProvider)
            .value
            ?.nodes
            .where((n) => n.terminalSupported)
            .length ??
        0;
    final outdated = ref.watch(outdatedNodeIdsProvider);
    final grouped = max(terms.map((t) => t.nodeId).toSet().length, capable) > 1;
    final folded = grouped
        ? ref.watch(foldedTerminalNodesProvider)
        : const <String>{};
    final counts = <String, int>{};
    for (final t in terms) {
      counts[t.nodeId] = (counts[t.nodeId] ?? 0) + 1;
    }
    final rows = <Widget>[];
    String? node;
    for (final t in terms) {
      if (grouped && t.nodeId != node) {
        node = t.nodeId;
        final id = t.nodeId;
        final label = t.nodeLabel.isEmpty ? id : t.nodeLabel;
        rows.add(
          FoldHeader(
            key: Key('terminal-node-$id'),
            icon: Icons.dns_outlined,
            label: outdated.contains(id) ? '$label (outdated)' : label,
            count: counts[id]!,
            folded: folded.contains(id),
            onTap: () =>
                ref.read(foldedTerminalNodesProvider.notifier).toggle(id),
          ),
        );
      }
      if (!folded.contains(t.nodeId)) rows.add(TerminalTile(terminal: t));
    }
    return Scaffold(
      appBar: TopBar(
        leading: shellMenuButton(context),
        title: const Text('Terminals'),
      ),
      floatingActionButton: FloatingActionButton(
        heroTag: null,
        tooltip: 'New terminal',
        onPressed: () => _create(context, ref),
        child: const Icon(Icons.add),
      ),
      body: TerminalListBody(children: rows),
    );
  }
}
