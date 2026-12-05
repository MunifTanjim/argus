import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../models/entry.dart';
import '../state/tool_detail.dart';
import 'responsive.dart';
import 'theme.dart';
import 'tool_detail.dart';
import 'tool_registry.dart';
import 'top_bar.dart';

String itemTitle(Entry it, {String? agent}) {
  switch (it.kind) {
    case EntryKind.tool when it.workflow != null:
      return 'Workflow';
    case EntryKind.tool:
      final meta = toolMeta(agent, it.toolName);
      if (meta?.display.isNotEmpty ?? false) return meta!.display;
      return it.toolName ?? 'Tool';
    case EntryKind.subagent:
      final meta = toolMeta(agent, it.toolName);
      if (meta?.display.isNotEmpty ?? false) return meta!.display;
      return it.soleSubagent?.type ?? 'Subagent';
    case EntryKind.skill:
      return 'Skill';
    default:
      return 'Detail';
  }
}

/// Whether [e] carries an input or a result to show.
bool _hasToolBody(Entry e) {
  final input = e.toolInput ?? '';
  return (input.isNotEmpty && input != '{}') || (e.result ?? '').isNotEmpty;
}

/// Whether [e]'s detail may show something. The feed strips bodies: the node
/// marks an entry that has none, and an older node leaves it to the fetch.
bool mayHaveDetail(Entry e) =>
    !e.noBody && ((e.toolId ?? '').isNotEmpty || _hasToolBody(e));

class ItemDetailScreen extends StatelessWidget {
  const ItemDetailScreen({
    super.key,
    required this.item,
    required this.detailRef,
  });

  final Entry item;
  final ToolDetailRef detailRef;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: TopBar(title: Text(itemTitle(item, agent: detailRef.agent))),
      body: ItemDetailLoader(
        item: item,
        detailRef: detailRef,
        builder: (content) => content == null
            ? const Center(child: CircularProgressIndicator())
            : SafeArea(
                top: false,
                child: CenteredBody(
                  child: SingleChildScrollView(
                    padding: const EdgeInsets.all(12),
                    child: content,
                  ),
                ),
              ),
      ),
    );
  }
}

/// Fetches a tool entry's stripped input/result on demand (sessions.toolDetail)
/// and hands [builder] the detail to show; null while it loads.
class ItemDetailLoader extends ConsumerStatefulWidget {
  const ItemDetailLoader({
    super.key,
    required this.item,
    required this.detailRef,
    required this.builder,
  });

  final Entry item;
  final ToolDetailRef detailRef;
  final Widget Function(Widget? content) builder;

  @override
  ConsumerState<ItemDetailLoader> createState() => _ItemDetailLoaderState();
}

class _ItemDetailLoaderState extends ConsumerState<ItemDetailLoader> {
  late Entry _item = widget.item;
  bool _loading = false;
  Object? _error;

  bool get _needsFetch =>
      (widget.item.kind == EntryKind.tool ||
          widget.item.kind == EntryKind.skill ||
          isAgentRefTool(widget.item.toolName)) &&
      (widget.item.toolId?.isNotEmpty ?? false) &&
      widget.item.toolInput == null &&
      widget.item.result == null;

  @override
  void initState() {
    super.initState();
    if (_needsFetch) {
      _loading = true;
      WidgetsBinding.instance.addPostFrameCallback((_) => _fetch());
    }
  }

  Future<void> _fetch() async {
    final result = await ref
        .read(toolDetailApiProvider)
        .fetch(widget.detailRef, widget.item.toolId!);
    if (!mounted) return;
    setState(() {
      _loading = false;
      switch (result) {
        case Ok(:final value):
          _item = widget.item.withToolBody(value);
        case Error(:final error):
          _error = error;
      }
    });
  }

  // Kept while the theme holds: a diff or a code block is costly to build, and
  // the page around it rebuilds, as when a sheet slides back from a detail.
  (ArgusTokens, Widget)? _body;

  Widget _content(ArgusTokens t) {
    final kept = _body;
    if (kept != null && identical(kept.$1, t)) return kept.$2;
    final body = Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (_error != null)
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: Text(
              'Failed to load: $_error',
              style: TextStyle(color: t.textDim),
            ),
          ),
        if (_hasToolBody(_item))
          toolDetailBody(_item, t, agent: widget.detailRef.agent)
        else if (_error == null)
          Text('No input or output', style: TextStyle(color: t.textDim)),
      ],
    );
    _body = (t, body);
    return body;
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return widget.builder(_loading ? null : _content(t));
  }
}
