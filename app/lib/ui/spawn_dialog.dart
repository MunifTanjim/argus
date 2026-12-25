import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/session_repository.dart';
import '../models/history.dart';
import '../state/gateway.dart';
import '../state/grouping.dart';
import '../state/history_view_model.dart';
import '../state/sessions.dart';
import '../state/spawn_view_model.dart';
import 'busy_button.dart';
import 'dir_path_field.dart';
import 'node_choice.dart';
import 'picker.dart';
import 'relative_time.dart';
import 'theme.dart';
import 'usage_format.dart';
import 'top_bar.dart';
import 'voice_input_field.dart';

/// A fixed place to spawn in, such as a workspace: the dialog hides its node
/// and directory pickers.
class SpawnTarget {
  const SpawnTarget({
    required this.nodeId,
    required this.cwd,
    required this.label,
    this.prompt = '',
  });

  final String nodeId;
  final String cwd;
  final String label;
  final String prompt;
}

Route<void> spawnRoute({SpawnTarget? target}) => MaterialPageRoute(
      fullscreenDialog: true,
      builder: (_) => SpawnDialog(target: target),
    );

class SpawnDialog extends StatelessWidget {
  const SpawnDialog({super.key, this.target});

  final SpawnTarget? target;

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: const TopBar(title: Text('New session')),
        body: SafeArea(child: SpawnDialogBody(target: target)),
      );
}

class SpawnDialogBody extends ConsumerStatefulWidget {
  const SpawnDialogBody({super.key, this.target});

  final SpawnTarget? target;

  @override
  ConsumerState<SpawnDialogBody> createState() => _SpawnDialogBodyState();
}

class _SpawnDialogBodyState extends ConsumerState<SpawnDialogBody>
    with NodeChoice {
  late final SpawnViewModel _vm;
  late String _prompt = widget.target?.prompt ?? '';
  // Dictation writes into the field directly, so the prompt needs a controller
  // as well as the mirrored _prompt the Spawn button gates on.
  late final _promptCtl = TextEditingController(text: _prompt);

  // null while probing; picker shows only when >=2.
  List<AgentInfo>? _agents;
  String? _agent;

  // null while loading; empty hides the picker.
  List<ModelInfo>? _models;
  bool _modelsFailed = false;
  String? _model; // null = the agent's default

  // Directory state
  String? _selectedCwd; // resolved when projects load or the user picks
  bool _customCwd = false;
  final _pathCtl = TextEditingController();
  final _nameCtl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _vm = SpawnViewModel(ref.read(sessionRepositoryProvider));
    _vm.spawn.addListener(_onCommand);
    final target = widget.target;
    if (target != null && target.nodeId.isNotEmpty) {
      chosenNodeId = target.nodeId;
    }
    initNodeChoice();
    _loadAgents();
  }

  @override
  bool get nodeFixed => widget.target != null;

  @override
  void nodeChanged() {
    setState(() {
      // Another node's directory, path, and agents.
      _selectedCwd = null;
      _clearCustomPath();
      _agents = null;
      _agent = null;
    });
    _loadAgents(); // re-probe the new target node
  }

  // Last call wins if the node changes mid-probe.
  Future<void> _loadAgents() async {
    final nodeId = chosenNodeId;
    final result = await ref.read(sessionRepositoryProvider).listAgents(nodeId);
    if (!mounted || nodeId != chosenNodeId) return;
    switch (result) {
      case Ok(:final value):
        final spawnable = [for (final a in value) if (a.spawnable) a];
        setState(() {
          _agents = spawnable;
          _agent = spawnable.isNotEmpty ? spawnable.first.id : null;
        });
      case Error():
        setState(() {
          _agents = const [];
          _agent = null;
        });
    }
    _loadModels();
  }

  // Last call wins if the node or agent changes mid-load; the model resets to
  // Default so one agent's alias is never sent to another.
  Future<void> _loadModels() async {
    final nodeId = chosenNodeId;
    final agent = _agent;
    setState(() {
      _models = agent == null ? const [] : null;
      _modelsFailed = false;
      _model = null;
    });
    if (agent == null) return;
    final result =
        await ref.read(sessionRepositoryProvider).listModels(nodeId, agent);
    if (!mounted || nodeId != chosenNodeId || agent != _agent) return;
    switch (result) {
      case Ok(:final value):
        setState(() => _models = value);
      case Error():
        setState(() {
          _models = const [];
          _modelsFailed = true;
        });
    }
  }

  void _onCommand() {
    if (mounted) setState(() {}); // reflect running state on the buttons
  }

  @override
  void dispose() {
    _vm.spawn.removeListener(_onCommand);
    _vm.dispose();
    _promptCtl.dispose();
    _nameCtl.dispose();
    _pathCtl.dispose();
    super.dispose();
  }

  String? _effectiveCwd() {
    final target = widget.target;
    if (target != null) return target.cwd;
    final cwd = _customCwd ? _pathCtl.text.trim() : (_selectedCwd ?? '').trim();
    return cwd.isEmpty ? null : cwd;
  }

  Future<void> _spawn() async {
    await _vm.spawn.execute(SpawnRequest(
      nodeId: chosenNodeId,
      cwd: _effectiveCwd(),
      agent: _agent,
      model: _model,
      name: _nameCtl.text.trim(),
      prompt: _prompt.trim(),
    ));
    if (!mounted) return;
    switch (_vm.spawn.result) {
      case Ok():
        Navigator.of(context).pop();
        final client = ref.read(gatewayProvider)?.client;
        if (client != null) {
          await refreshSessions(client, ref.read(sessionsProvider.notifier));
        }
      case Error(:final error):
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text('Failed: $error')),
        );
      case null:
        break;
    }
  }

  @override
  Widget build(BuildContext context) {
    final nodes = watchNodes();
    final busy = _vm.spawn.running;

    // The node the spawn will target: the explicit selection, or the sole node
    // when there's no picker. A node that lacks tmux can't spawn, so the button
    // is disabled with a hint. Unknown target (no nodes) stays enabled — the node
    // rejects it server-side if tmux is missing.
    NodeRef? selectedNode;
    if (chosenNodeId != null) {
      for (final n in nodes) {
        if (n.id == chosenNodeId) {
          selectedNode = n;
          break;
        }
      }
    } else if (nodes.length == 1) {
      selectedNode = nodes.first;
    }
    final spawnable = selectedNode?.spawnSupported ?? true;

    final history = ref.watch(historyProjectsProvider);
    final allProjects = history.value ?? const <HistoryProject>[];
    // Dedupe by cwd: the same path can appear on multiple nodes or repeat in
    // history.
    final seenCwds = <String>{};
    final projects = [
      for (final p in allProjects)
        if (!p.missing && (chosenNodeId == null || (p.nodeId ?? '') == chosenNodeId))
          if (seenCwds.add(p.cwd)) p,
    ];
    // Drop a stale selection from another node's list.
    if (_selectedCwd != null && !seenCwds.contains(_selectedCwd)) {
      _selectedCwd = null;
    }
    _selectedCwd ??= projects.isNotEmpty ? projects.first.cwd : null;

    final target = widget.target;
    // With no directory to offer, go straight to a custom path.
    if (target == null && history.hasValue && projects.isEmpty && !_customCwd) {
      WidgetsBinding.instance.addPostFrameCallback((_) => _useCustomPath());
    }
    final agents = _agents;
    final agent = agents?.where((a) => a.id == _agent).firstOrNull;
    final project = projects.where((p) => p.cwd == _selectedCwd).firstOrNull;
    final models = _models;
    final model = models?.where((m) => m.id == _model).firstOrNull;

    final page = SingleChildScrollView(
      padding: const EdgeInsets.all(16),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (target == null && nodes.length >= 2)
            nodePickerField(nodes, busy: busy),
          if (agents != null && agents.length >= 2)
            PickerField(
              label: 'Agent',
              value: agent?.name ?? 'Choose an agent',
              valueColor: agent == null ? null : _hexColor(context, agent.color),
              onTap: busy ? null : () => _pickAgent(agents),
            ),
          if (_agent != null &&
              (models == null || models.isNotEmpty || _modelsFailed))
            PickerField(
              label: 'Model',
              value: model?.name ?? 'Default',
              detail: models == null
                  ? 'Loading models\u2026'
                  : _modelsFailed
                      ? "Couldn't load models"
                      : null,
              onTap: busy ? null : () => _pickModel(models ?? const []),
            ),
          if (target != null)
            PickerField(
              label: 'Directory',
              value: target.label,
              detail: target.cwd,
            )
          else
            PickerField(
              label: 'Directory',
              value: _customCwd
                  ? 'Custom path'
                  : project?.label ?? 'Choose a directory',
              detail: _customCwd ? null : project?.cwd,
              onTap: busy ? null : () => _pickDirectory(projects),
            ),
          if (target == null && _customCwd)
            Padding(
              padding: const EdgeInsets.only(bottom: 16),
              child: DirPathField(
                nodeId: chosenNodeId,
                controller: _pathCtl,
                fieldKey: const Key('spawn-custom-path'),
                onChanged: (_) => setState(() {}),
              ),
            ),
          Padding(
            padding: const EdgeInsets.only(bottom: 16),
            child: TextField(
              key: const Key('spawn-name'),
              controller: _nameCtl,
              enabled: !busy,
              decoration: const InputDecoration(
                labelText: 'Name',
                hintText: 'Optional',
              ),
              textCapitalization: TextCapitalization.sentences,
              textInputAction: TextInputAction.next,
            ),
          ),
          VoiceInputField(
            controller: _promptCtl,
            onChanged: (v) => setState(() => _prompt = v),
            builder: voiceFieldWithToolbar(
              TextField(
                key: const Key('spawn-prompt'),
                controller: _promptCtl,
                decoration: const InputDecoration(
                  labelText: 'Prompt',
                  hintText: 'What should this session work on?',
                ),
                minLines: 3,
                maxLines: null,
                keyboardType: TextInputType.multiline,
                textCapitalization: TextCapitalization.sentences,
                onChanged: (v) => setState(() => _prompt = v),
              ),
            ),
          ),
          if (!spawnable)
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text(
                'tmux is not available on this node — spawning is disabled.',
                style: Theme.of(context).textTheme.bodySmall?.copyWith(
                      color: Theme.of(context).colorScheme.error,
                    ),
              ),
            ),
          const SizedBox(height: 24),
          BusyButton(
            label: 'Spawn',
            busy: busy,
            // Block while agent probe is in flight: agent isn't known yet.
            onPressed:
                (busy || _prompt.trim().isEmpty || !spawnable || agents == null)
                    ? null
                    : _spawn,
          ),
        ],
      ),
    );
    // Leaving mid-spawn would drop its outcome.
    return PopScope(canPop: !busy, child: page);
  }

  Future<void> _pickAgent(List<AgentInfo> agents) async {
    final v = await pickChoice(
      context,
      title: 'Agent',
      selected: _agent,
      choices: [
        for (final a in agents)
          Choice(value: a.id, title: a.name, color: _hexColor(context, a.color)),
      ],
    );
    if (v == null || v == _agent) return;
    setState(() => _agent = v);
    _loadModels();
  }

  Future<void> _pickModel(List<ModelInfo> models) async {
    final nodeId = chosenNodeId;
    final agent = _agent;
    final v = await pickChoice(
      context,
      title: 'Model',
      selected: _model ?? _defaultModel,
      filterHint: 'Filter models',
      choices: [
        const Choice(value: _defaultModel, title: 'Default'),
        for (final m in models) Choice(value: m.id, title: m.name),
      ],
    );
    // The list was for this node and agent; drop a pick made after either changed.
    if (v == null || !mounted || nodeId != chosenNodeId || agent != _agent) return;
    setState(() => _model = v == _defaultModel ? null : v);
  }

  Future<void> _pickDirectory(List<HistoryProject> projects) async {
    final v = await pickChoice(
      context,
      title: 'Directory',
      selected: _customCwd ? _customValue : _selectedCwd,
      filterHint: 'Filter by name or path',
      choices: [
        for (final p in projects)
          Choice(
            value: p.cwd,
            title: p.label,
            subtitle: p.cwd,
            trailing: relativeTime(p.lastActivity),
          ),
      ],
      footer: const Choice(value: _customValue, title: 'Custom path…'),
    );
    if (v == null) return;
    if (v == _customValue) return _useCustomPath();
    setState(() {
      _customCwd = false;
      _selectedCwd = v;
    });
  }

  void _clearCustomPath() {
    _customCwd = false;
    _pathCtl.clear();
  }

  void _useCustomPath() {
    if (!mounted || _customCwd) return;
    setState(() => _customCwd = true);
  }
}

const _customValue = '__custom__';
const _defaultModel = '__default__';

Color _hexColor(BuildContext context, String hex) =>
    modelColor(hex, context.tokens);
