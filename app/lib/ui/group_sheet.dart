import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../models/entry.dart';
import '../state/tool_detail.dart';
import 'code_block.dart' show appMarkdown;
import 'entry_row.dart';
import 'item_detail_screen.dart';
import 'theme.dart';
import 'timeline_tile.dart';

/// Lists a folded group's thinking and tool rows in a bottom sheet. A tool's
/// detail, or a thinking entry's full text, slides in from the right of the
/// same sheet. [groupOf] picks the group out of [entries], so the sheet follows
/// a group that is still growing.
Future<void> showGroupSheet(
  BuildContext context, {
  required ToolDetailRef detailRef,
  required ValueListenable<List<Entry>> entries,
  required List<Entry> Function(List<Entry> entries) groupOf,
}) {
  return _showTallSheet(
    context,
    (_, scroll) => _GroupSheet(
      scroll: scroll,
      detailRef: detailRef,
      entries: entries,
      groupOf: groupOf,
    ),
  );
}

/// Shows one tool's detail in a bottom sheet, for a row tapped in the
/// transcript.
Future<void> showToolSheet(
  BuildContext context, {
  required ToolDetailRef detailRef,
  required Entry item,
}) {
  return _showTallSheet(
    context,
    (_, scroll) =>
        _ToolPage(scroll: scroll, detailRef: detailRef, item: item),
  );
}

/// Shows an agent message's markdown [body] in a bottom sheet, under [title]
/// (the sender), for a message row tapped in the transcript.
Future<void> showMessageSheet(
  BuildContext context, {
  required String title,
  required String body,
}) {
  return _showTallSheet(
    context,
    (_, scroll) => _SheetPage(
      scroll: scroll,
      title: title,
      sliver: SliverToBoxAdapter(child: appMarkdown(body)),
    ),
  );
}

/// A bottom sheet that opens at half the screen, snaps to half or full screen,
/// and closes when dragged down. [builder]'s scrollable must use the
/// controller it gets, which is what drags the sheet. It opens on [context]'s
/// own navigator.
Future<void> _showTallSheet(
  BuildContext context,
  ScrollableWidgetBuilder builder,
) {
  return showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    useSafeArea: true,
    clipBehavior: Clip.antiAlias,
    backgroundColor: context.tokens.surface,
    builder: (_) => DraggableScrollableSheet(
      expand: false,
      initialChildSize: 0.5,
      // The modal closes when the sheet reaches minChildSize, so the sheet
      // rests only at half and full: a snap to the minimum closes it.
      minChildSize: 0.25,
      snapSizes: const [0.5],
      maxChildSize: 1,
      snap: true,
      builder: builder,
    ),
  );
}

const _slideDuration = Duration(milliseconds: 250);

/// A rightward fling this fast, in pixels a second, goes back from a detail.
const _backFling = 300.0;

class _GroupSheet extends StatefulWidget {
  const _GroupSheet({
    required this.scroll,
    required this.detailRef,
    required this.entries,
    required this.groupOf,
  });

  /// Drags the sheet; the page in view scrolls with it.
  final ScrollController scroll;
  final ToolDetailRef detailRef;
  final ValueListenable<List<Entry>> entries;
  final List<Entry> Function(List<Entry> entries) groupOf;

  @override
  State<_GroupSheet> createState() => _GroupSheetState();
}

class _GroupSheetState extends State<_GroupSheet>
    with SingleTickerProviderStateMixin {
  // The group as last found: a reloaded transcript may no longer hold it.
  List<Entry> _group = const [];

  late final _slide = AnimationController(
    vsync: this,
    duration: _slideDuration,
  );
  late final _position = _slide.drive(
    Tween(
      begin: const Offset(1, 0),
      end: Offset.zero,
    ).chain(CurveTween(curve: Curves.easeInOut)),
  );

  // The tool whose detail is on screen, also while it slides out.
  Entry? _item;

  // Whether the detail is the page in use, and so drags the sheet.
  bool _inDetail = false;

  // Scrolls whichever page is not in use: only one may drag the sheet.
  final _idle = ScrollController();

  @override
  void initState() {
    super.initState();
    _findGroup();
    widget.entries.addListener(_onEntries);
  }

  @override
  void dispose() {
    widget.entries.removeListener(_onEntries);
    _slide.dispose();
    _idle.dispose();
    super.dispose();
  }

  /// Takes the group from the latest entries; false when it did not change.
  bool _findGroup() {
    final found = widget.groupOf(widget.entries.value);
    // Entries compare by identity, so an unchanged group costs no rebuild.
    if (found.isEmpty || listEquals(found, _group)) return false;
    _group = found;
    return true;
  }

  // A live transcript changes on every delta, mostly outside this group.
  void _onEntries() {
    if (_findGroup()) setState(() {});
  }

  void _show(Entry item) {
    setState(() {
      _item = item;
      _inDetail = true;
    });
    _slide.forward(from: 0);
  }

  Future<void> _back() async {
    setState(() => _inDetail = false);
    await _slide.reverse();
    if (mounted && !_inDetail) setState(() => _item = null);
  }

  @override
  Widget build(BuildContext context) {
    final item = _item;
    // Back, from the system or a tap outside, leaves the detail first.
    return PopScope(
      canPop: !_inDetail,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) _back();
      },
      child: Stack(
        fit: StackFit.expand,
        children: [
          AnimatedBuilder(
            animation: _slide,
            // Offstage once covered: it keeps its place for the way back.
            builder: (_, child) =>
                Offstage(offstage: _slide.isCompleted, child: child),
            child: _list(),
          ),
          if (item != null)
            SlideTransition(
              position: _position,
              child: GestureDetector(
                onHorizontalDragEnd: (d) {
                  if ((d.primaryVelocity ?? 0) > _backFling) _back();
                },
                child: _detail(item),
              ),
            ),
        ],
      ),
    );
  }

  Widget _list() {
    // The node's summary rides on the group's last entry.
    final summary = _group.lastOrNull?.group?.summary ?? '';
    return _SheetPage(
      scroll: _inDetail ? _idle : widget.scroll,
      title: summary.isEmpty ? 'Thinking' : summary,
      sliver: SliverList.builder(
        itemCount: _group.length,
        itemBuilder: (_, i) {
          final e = _group[i];
          return EntryRow(
            key: ValueKey(e.id),
            detailRef: widget.detailRef,
            entry: e,
            showItem: _show,
            timeline: TimelineSlot(first: i == 0, last: i == _group.length - 1),
          );
        },
      ),
    );
  }

  Widget _detail(Entry item) {
    final scroll = _inDetail ? widget.scroll : _idle;
    if (item.kind == EntryKind.thinking) {
      return _SheetPage(
        key: ValueKey(item.id),
        scroll: scroll,
        title: 'Thinking',
        onBack: _back,
        sliver: SliverToBoxAdapter(
          child: SelectableText(
            (item.text ?? '').trim(),
            style: activityMono.copyWith(color: context.tokens.text),
          ),
        ),
      );
    }
    return _ToolPage(
      key: ValueKey(item.id),
      scroll: scroll,
      detailRef: widget.detailRef,
      item: item,
      onBack: _back,
    );
  }
}

/// A tool's detail as a page of a sheet.
class _ToolPage extends StatelessWidget {
  const _ToolPage({
    super.key,
    required this.scroll,
    required this.detailRef,
    required this.item,
    this.onBack,
  });

  final ScrollController scroll;
  final ToolDetailRef detailRef;
  final Entry item;
  final VoidCallback? onBack;

  @override
  Widget build(BuildContext context) {
    return ItemDetailLoader(
      item: item,
      detailRef: detailRef,
      builder: (content) => _SheetPage(
        scroll: scroll,
        title: itemTitle(item, agent: detailRef.agent),
        onBack: onBack,
        sliver: SliverToBoxAdapter(
          child:
              content ??
              const Padding(
                padding: EdgeInsets.all(24),
                child: Center(child: CircularProgressIndicator()),
              ),
        ),
      ),
    );
  }
}

/// One page of the sheet: content under a drag handle and [title], which stay
/// in view, with a button that closes the sheet. [onBack] adds a back button
/// before the title.
class _SheetPage extends StatelessWidget {
  const _SheetPage({
    super.key,
    required this.scroll,
    required this.title,
    required this.sliver,
    this.onBack,
  });

  final ScrollController scroll;
  final String title;
  final Widget sliver;
  final VoidCallback? onBack;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final t = context.tokens;
    final back = onBack;
    // Opaque, so a sliding page hides the one under it.
    return Material(
      color: t.surface,
      child: CustomScrollView(
        controller: scroll,
        // A short page drags the sheet too.
        physics: const AlwaysScrollableScrollPhysics(),
        slivers: [
          // Inside the scroll view, so dragging it moves the sheet.
          PinnedHeaderSliver(
            child: Material(
              color: t.surface,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Center(
                    child: Container(
                      key: const Key('sheet-handle'),
                      width: 32,
                      height: 4,
                      margin: const EdgeInsets.symmetric(vertical: 12),
                      decoration: BoxDecoration(
                        color: t.textDim,
                        borderRadius: BorderRadius.circular(2),
                      ),
                    ),
                  ),
                  Padding(
                    padding: EdgeInsets.fromLTRB(
                      back == null ? 16 : 4,
                      0,
                      4,
                      8,
                    ),
                    child: Row(
                      children: [
                        if (back != null)
                          IconButton(
                            key: const Key('sheet-back'),
                            icon: const Icon(Icons.arrow_back),
                            tooltip: 'Back',
                            onPressed: back,
                          ),
                        Expanded(
                          child: Text(
                            title,
                            maxLines: 3,
                            overflow: TextOverflow.ellipsis,
                            style: theme.textTheme.titleSmall?.copyWith(
                              color: t.textDim,
                            ),
                          ),
                        ),
                        IconButton(
                          key: const Key('sheet-close'),
                          icon: const Icon(Icons.close),
                          tooltip: 'Close',
                          // Closes from a detail too: pop, unlike back,
                          // does not stop at the list.
                          onPressed: () => Navigator.of(context).pop(),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
          SliverSafeArea(
            top: false,
            sliver: SliverPadding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
              sliver: sliver,
            ),
          ),
        ],
      ),
    );
  }
}
