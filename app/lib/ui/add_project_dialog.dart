import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'busy_button.dart';
import 'dir_path_field.dart';
import 'node_choice.dart';
import 'project_actions.dart';
import 'top_bar.dart';

Route<void> addProjectRoute() => MaterialPageRoute(
  fullscreenDialog: true,
  builder: (_) => const AddProjectDialog(),
);

/// Records a project on a node, by a path in its repository or the directory.
class AddProjectDialog extends ConsumerStatefulWidget {
  const AddProjectDialog({super.key});

  @override
  ConsumerState<AddProjectDialog> createState() => _AddProjectDialogState();
}

class _AddProjectDialogState extends ConsumerState<AddProjectDialog>
    with NodeChoice {
  final _pathCtl = TextEditingController();
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    initNodeChoice();
  }

  @override
  void dispose() {
    _pathCtl.dispose();
    super.dispose();
  }

  @override
  bool get requiresSpawn => false; // adding needs no tmux

  @override
  void nodeChanged() => _pathCtl.clear(); // another node's path

  Future<void> _add() async {
    final ax = ActionContext.of(context);
    final nodeId = chosenNodeId;
    final path = _pathCtl.text.trim();
    setState(() => _busy = true);
    final ok = await ax.run('add project', () async {
      final p = await ax.api.add(nodeId, path);
      return 'Added ${p.name}';
    });
    if (!mounted) return;
    setState(() => _busy = false);
    if (ok) Navigator.of(context).pop();
  }

  @override
  Widget build(BuildContext context) {
    final nodes = watchNodes();
    return PopScope(
      canPop: !_busy, // leaving mid-add would drop its outcome
      child: Scaffold(
        appBar: const TopBar(title: Text('Add project')),
        body: SafeArea(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (nodes.length >= 2)
                  nodePickerField(nodes, busy: _busy),
                DirPathField(
                  nodeId: chosenNodeId,
                  controller: _pathCtl,
                  fieldKey: const Key('add-project-path'),
                ),
                const SizedBox(height: 24),
                ValueListenableBuilder(
                  valueListenable: _pathCtl,
                  builder: (context, path, _) => BusyButton(
                    label: 'Add',
                    busy: _busy,
                    onPressed: !_busy && path.text.trim().isNotEmpty
                        ? _add
                        : null,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
