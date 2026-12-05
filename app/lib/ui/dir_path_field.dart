import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/session_repository.dart';

/// A directory path on [nodeId] (null = sole node), completed by the node.
/// Starts at the node's home while [controller] is empty, also after a node
/// change; clearing another node's path is the caller's job.
class DirPathField extends ConsumerStatefulWidget {
  const DirPathField({
    super.key,
    required this.nodeId,
    required this.controller,
    this.fieldKey,
    this.onChanged,
  });

  final String? nodeId;
  final TextEditingController controller;
  final Key? fieldKey;
  final ValueChanged<String>? onChanged;

  @override
  ConsumerState<DirPathField> createState() => _DirPathFieldState();
}

class _DirPathFieldState extends ConsumerState<DirPathField> {
  final _focus = FocusNode();
  int _completeCalls = 0; // only the latest call asks the node
  (String, List<String>)? _seeded; // the home and its children, from the seed

  @override
  void initState() {
    super.initState();
    _seedHome();
  }

  @override
  void didUpdateWidget(DirPathField old) {
    super.didUpdateWidget(old);
    if (old.nodeId == widget.nodeId) return;
    _seeded = null;
    _seedHome();
  }

  @override
  void dispose() {
    _focus.dispose();
    super.dispose();
  }

  void _changed() => widget.onChanged?.call(widget.controller.text);

  Future<void> _seedHome() async {
    final nodeId = widget.nodeId;
    final result = await ref
        .read(sessionRepositoryProvider)
        .completeDir(nodeId, '');
    if (!mounted || nodeId != widget.nodeId) return;
    final ctl = widget.controller;
    if (result case Ok(
      :final value,
    ) when value.home.isNotEmpty && ctl.text.isEmpty) {
      final home = value.home.endsWith('/') ? value.home : '${value.home}/';
      _seeded = (home, value.paths);
      ctl.value = TextEditingValue(
        text: home,
        selection: TextSelection.collapsed(offset: home.length),
      );
      _changed();
    }
  }

  // Asks only once [path] has stayed unchanged for [_completeDebounce].
  Future<Iterable<String>> _completePath(String path) async {
    final call = ++_completeCalls;
    if (_seeded case (final home, final paths) when path == home) return paths;
    await Future<void>.delayed(_completeDebounce);
    if (!mounted || call != _completeCalls || path.isEmpty) return const [];
    final result = await ref
        .read(sessionRepositoryProvider)
        .completeDir(widget.nodeId, path);
    if (result case Ok(:final value)) return value.paths;
    return const [];
  }

  @override
  Widget build(BuildContext context) => Autocomplete<String>(
    textEditingController: widget.controller,
    focusNode: _focus,
    optionsBuilder: (v) => _completePath(v.text),
    onSelected: (_) => _changed(),
    fieldViewBuilder: (context, controller, focusNode, onSubmit) => TextField(
      key: widget.fieldKey,
      controller: controller,
      focusNode: focusNode,
      autofocus: true,
      autocorrect: false,
      enableSuggestions: false,
      decoration: const InputDecoration(
        labelText: 'Path',
        hintText: '/path/to/project',
      ),
      onChanged: widget.onChanged,
      onSubmitted: (_) => onSubmit(),
    ),
  );
}

const _completeDebounce = Duration(milliseconds: 300);
