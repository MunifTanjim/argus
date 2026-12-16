import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:super_sliver_list/super_sliver_list.dart';

import '../models/entry.dart';
import '../state/appearance.dart';
import '../state/tool_detail.dart';
import 'entry_row.dart';
import 'prompt_scrollbar.dart';
import 'responsive.dart';
import 'group_sheet.dart';
import 'theme.dart';
import 'tool_registry.dart';

/// A group expanded in place is flattened into its own rows (header, entries,
/// footer) so the list stays virtualized.
sealed class FeedRow {
  const FeedRow();
}

class EntryFeedRow extends FeedRow {
  const EntryFeedRow(this.entry, {this.showModel = true});
  final Entry entry;

  /// False for a turn footer whose model is the previous footer's; it hides
  /// the model, so a model switch stands out.
  final bool showModel;
}

/// A collapsed group.
class GroupSummaryFeedRow extends FeedRow {
  const GroupSummaryFeedRow(this.key, this.entries, this.group);

  /// The group's first entry id: stable as the group grows, since entries are
  /// append-only.
  final String key;

  /// The entries the row folds; a live group's newest tool is left out.
  final List<Entry> entries;

  /// The node's summary of the whole group, from its last entry.
  final Group group;
}

/// The header ([top]) or footer control row of an expanded group.
class GroupEdgeFeedRow extends FeedRow {
  const GroupEdgeFeedRow(
    this.key,
    this.entries,
    this.group, {
    required this.top,
  });

  final String key;
  final List<Entry> entries;
  final Group group;
  final bool top;
}

/// Maps the start index of each group to its last index. The node marks a
/// group's last entry with its [Group]; one whose range leaves the entries,
/// overlaps the group before, or covers an entry that is not thinking or a
/// tool call is ignored.
Map<int, int> _groupEnds(List<Entry> entries) {
  final ends = <int, int>{};
  var next = 0;
  for (var j = 0; j < entries.length; j++) {
    final g = entries[j].group;
    if (g == null) continue;
    final start = j - g.count + 1;
    if (g.count < 1 || start < 0 || start < next) continue;
    if (!_allGroupable(entries, start, j)) continue;
    ends[start] = j;
    next = j + 1;
  }
  return ends;
}

bool _allGroupable(List<Entry> entries, int start, int end) {
  for (var i = start; i <= end; i++) {
    final e = entries[i];
    if (e.kind != EntryKind.thinking && !e.isToolCall) return false;
  }
  return true;
}

/// The whole group that starts at the entry [key], including a live group's
/// newest tool; empty when no group starts there.
List<Entry> groupStartingAt(List<Entry> entries, String key) {
  final start = entries.indexWhere((e) => e.id == key);
  final end = start < 0 ? null : _groupEnds(entries)[start];
  return end == null ? const [] : entries.sublist(start, end + 1);
}

/// Folds each group the node marked. When [live] (the session is working), the
/// newest group's last tool stays out of its fold, so what runs now is in view.
List<FeedRow> groupEntries(
  List<Entry> entries, {
  required bool verbose,
  Set<String> folded = const {},
  bool live = false,
}) {
  final ends = _groupEnds(entries);
  final rows = <FeedRow>[];
  String? lastModel;
  var i = 0;
  while (i < entries.length) {
    final e = entries[i];
    final end = ends[i];
    if (end == null) {
      var showModel = true;
      if (e.kind == EntryKind.turnEnd) {
        final model = e.modelName;
        if (model != null && model.isNotEmpty) {
          showModel = model != lastModel;
          lastModel = model;
        }
      }
      rows.add(EntryFeedRow(e, showModel: showModel));
      i++;
      continue;
    }
    final members = entries.sublist(i, end + 1);
    i = end + 1;
    final key = members.first.id;
    final group = members.last.group!;
    if (verbose && !folded.contains(key)) {
      rows.add(GroupEdgeFeedRow(key, members, group, top: true));
      for (final e in members) {
        rows.add(EntryFeedRow(e));
      }
      rows.add(GroupEdgeFeedRow(key, members, group, top: false));
    } else if (live && i == entries.length && members.last.isToolCall) {
      final older = members.sublist(0, members.length - 1);
      if (older.isNotEmpty) {
        rows.add(GroupSummaryFeedRow(key, older, group));
      }
      rows.add(EntryFeedRow(members.last));
    } else {
      rows.add(GroupSummaryFeedRow(key, members, group));
    }
  }
  return rows;
}

/// The icon for a kind in a group's counts: the tool rows' category icon, so
/// a folded group and its open rows match.
IconData _kindIcon(String kind) => switch (kind) {
  'thinking' => Icons.lightbulb_outline,
  'failed' => Icons.error_outline,
  _ => categoryIcon(switch (kind) {
    'read' => ToolCategory.read,
    'search' => ToolCategory.grep,
    'edit' => ToolCategory.edit,
    'bash' => ToolCategory.bash,
    'web' => ToolCategory.web,
    'todo' => ToolCategory.todo,
    'skill' => ToolCategory.skill,
    'task' => ToolCategory.task,
    _ => ToolCategory.other,
  }),
};

/// [ms] as "42s", "1m 5s" or "1h 2m", rounded to the second and never under
/// 1s, as the node writes it in a group's words.
String thinkingTime(int ms) {
  final s = math.max((ms + 500) ~/ 1000, 1);
  if (s >= 3600) return '${s ~/ 3600}h ${s % 3600 ~/ 60}m';
  if (s >= 60) return '${s ~/ 60}m ${s % 60}s';
  return '${s}s';
}

/// What a screen reader says for a folded group. Commas, not dots: a screen
/// reader can say "middle dot" aloud.
String _groupLabel(Group g) {
  final thought = g.countByKind.any((p) => p.$1 == 'thinking' && p.$2 > 0);
  if (!thought) return g.summary;
  if (g.summary.isEmpty) return 'thought';
  // The node's words name the thinking when its time is known, or when the
  // group is thinking alone.
  if (g.thinkingDuration > 0 || g.countByKind.length == 1) return g.summary;
  return 'thought, ${g.summary}';
}

/// Used by both the session detail and subagent trace screens.
///
/// When [stickToBottom] is true (live feeds) the view opens pinned to the
/// bottom and tails new items while the user stays at the bottom; once the user
/// scrolls up it stops following until they return to the bottom. Static views
/// (history, inlined traces) pass false to keep the natural top-anchored scroll.
class TranscriptFeed extends ConsumerStatefulWidget {
  const TranscriptFeed({
    super.key,
    required this.detailRef,
    required this.entries,
    this.emptyText = 'No transcript yet.',
    this.stickToBottom = true,
    this.header,
    this.onHeaderVisible,
    this.bottomInset = 0,
    this.live = false,
    this.queue = const [],
  });

  /// Addresses the transcript so tool rows can fetch their bodies on demand.
  final ToolDetailRef detailRef;
  final List<Entry> entries;
  final String emptyText;
  final bool stickToBottom;

  /// Shown above the first row and scrolled with the rows.
  final Widget? header;

  /// Called when [header] scrolls out of view (false) or back (true).
  final ValueChanged<bool>? onHeaderVisible;

  /// Room below the last row for what floats over the feed's bottom edge.
  final double bottomInset;

  /// The session is working: the newest tool stays out of its fold.
  final bool live;

  /// Prompts waiting for the session, shown below the last row.
  final List<QueuedPrompt> queue;

  @override
  ConsumerState<TranscriptFeed> createState() => TranscriptFeedState();
}

/// Keeps the content at the bottom edge in place when the viewport resizes, so
/// the soft keyboard or a growing composer pushes the transcript up instead of
/// covering it. Only while [anchored] holds, so static feeds stay top-anchored.
class _BottomAnchoredScrollController extends ScrollController {
  _BottomAnchoredScrollController(this.anchored);

  final bool Function() anchored;

  @override
  ScrollPosition createScrollPosition(
    ScrollPhysics physics,
    ScrollContext context,
    ScrollPosition? oldPosition,
  ) => _BottomAnchoredScrollPosition(
    anchored: anchored,
    physics: physics,
    context: context,
    oldPosition: oldPosition,
  );
}

class _BottomAnchoredScrollPosition extends ScrollPositionWithSingleContext {
  _BottomAnchoredScrollPosition({
    required this.anchored,
    required super.physics,
    required super.context,
    super.oldPosition,
  });

  final bool Function() anchored;

  @override
  bool applyViewportDimension(double viewportDimension) {
    final old = hasViewportDimension ? this.viewportDimension : null;
    final changed = super.applyViewportDimension(viewportDimension);
    if (old != null && anchored() && hasPixels && hasContentDimensions) {
      final to = math.max(minScrollExtent, pixels + old - viewportDimension);
      if (to != pixels) correctPixels(to);
    }
    return changed;
  }
}

class TranscriptFeedState extends ConsumerState<TranscriptFeed> {
  late final ScrollController _sc = _BottomAnchoredScrollController(
    () => widget.stickToBottom,
  );
  final ListController _lc = ListController();

  // The entries a group's sheet follows.
  late final _liveEntries = ValueNotifier(widget.entries);

  // Groups the user folded in a verbose transcript.
  final Set<String> _folded = {};

  // Ids of entries whose body the user expanded. Kept here, not in the rows,
  // because a row's state is dropped when it scrolls out of the list.
  final Set<String> _expanded = {};

  // The rows last built. Rebuilt only when the entries, verbose, or folds
  // change.
  List<FeedRow> _rows = const [];
  List<Entry>? _rowsEntries;
  bool? _rowsVerbose;
  bool? _rowsLive;

  // Whether the view is currently tailing the bottom. Starts true so a freshly
  // opened feed lands on the newest content.
  bool _following = true;

  // Treat "within this many pixels of the bottom" as still following, so a small
  // overscroll/settle doesn't disable tailing.
  static const double _bottomSlack = 24;

  static const double _pad = 12;

  final _headerKey = GlobalKey();
  bool? _headerShown;

  /// Checks the header after the next frame, when the rows under it change.
  void _syncHeaderLater() {
    if (widget.header == null) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _syncHeader();
    });
  }

  @override
  void initState() {
    super.initState();
    _syncHeaderLater();
    _sc.addListener(_syncHeader);
    if (widget.stickToBottom) {
      _sc.addListener(_onScroll);
      WidgetsBinding.instance.addPostFrameCallback((_) => _jumpToBottom());
    }
  }

  void _onScroll() {
    if (!_sc.hasClients) return;
    final p = _sc.position;
    _following = p.pixels >= p.maxScrollExtent - _bottomSlack;
  }

  // Reports when the scroll offset passes the header's bottom edge.
  void _syncHeader() {
    final report = widget.onHeaderVisible;
    if (report == null || widget.header == null) return;
    final bool shown;
    if (widget.entries.isEmpty) {
      // The empty state shows the header at the top, unscrolled.
      shown = true;
    } else {
      final box = _headerKey.currentContext?.findRenderObject() as RenderBox?;
      if (!_sc.hasClients || box == null || !box.hasSize) return;
      shown = _sc.position.pixels < box.size.height + _pad;
    }
    if (shown == _headerShown) return;
    _headerShown = shown;
    report(shown);
  }

  /// A tap on a folded group lists its rows in a sheet.
  void _openGroup(String key) {
    showGroupSheet(
      context,
      detailRef: widget.detailRef,
      entries: _liveEntries,
      groupOf: (entries) => groupStartingAt(entries, key),
    );
  }

  /// A tap on a tool row shown in the feed itself.
  void _openTool(Entry item) {
    showToolSheet(context, detailRef: widget.detailRef, item: item);
  }

  /// Folds a group the verbose transcript shows in place.
  void _foldGroup(String key) => setState(() {
    _folded.add(key);
    _rowsEntries = null;
  });

  /// Resumes tailing from the bottom, as after the user sends a prompt.
  void follow() {
    if (!widget.stickToBottom || !_sc.hasClients) return;
    _following = true;
    WidgetsBinding.instance.addPostFrameCallback((_) => _jumpToBottom());
  }

  void _jumpToBottom() {
    if (!_sc.hasClients) return;
    _sc.jumpTo(_sc.position.maxScrollExtent);
    _syncHeader();
  }

  @override
  void didUpdateWidget(TranscriptFeed oldWidget) {
    super.didUpdateWidget(oldWidget);
    // Each transcript delta yields a new list.
    final newEntries = !identical(widget.entries, oldWidget.entries);
    if (newEntries) {
      // After the frame: the sheet is another route, which cannot be marked
      // dirty while this one builds.
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _liveEntries.value = widget.entries;
      });
    }
    if (newEntries ||
        widget.header != oldWidget.header ||
        widget.bottomInset != oldWidget.bottomInset) {
      _syncHeaderLater();
    }
    // New transcript data arrived, the room below the last row changed, the
    // live row came or went, or the queue changed. Tail to the bottom only if
    // the user was already there.
    if (widget.stickToBottom &&
        _following &&
        (newEntries ||
            widget.bottomInset != oldWidget.bottomInset ||
            widget.live != oldWidget.live ||
            !identical(widget.queue, oldWidget.queue))) {
      WidgetsBinding.instance.addPostFrameCallback((_) => _jumpToBottom());
    }
  }

  @override
  void dispose() {
    _liveEntries.dispose();
    _sc.dispose();
    _lc.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final controller = widget.stickToBottom ? _sc : null;
    final header = widget.header;
    if (widget.entries.isEmpty) {
      // No width cap on the empty state: a single centred line gains nothing
      // from it.
      return ListView(
        controller: controller,
        children: [
          if (header != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(_pad, _pad, _pad, 0),
              child: header,
            ),
          const SizedBox(height: 120),
          Center(
            child: Text(widget.emptyText, style: TextStyle(color: t.textDim)),
          ),
          if (widget.queue.isNotEmpty) ...[_queued(), _bottomRoom()],
        ],
      );
    }
    // Watched here, not in the item builder, where each row built would add a
    // subscription.
    final (verbose, summaryStyle) = ref.watch(
      appearancePrefsProvider.select(
        (p) => (p.verboseTranscript, p.groupSummary),
      ),
    );
    if (!identical(_rowsEntries, widget.entries) ||
        _rowsVerbose != verbose ||
        _rowsLive != widget.live) {
      _rowsEntries = widget.entries;
      _rowsVerbose = verbose;
      _rowsLive = widget.live;
      _rows = groupEntries(
        widget.entries,
        verbose: verbose,
        folded: _folded,
        live: widget.live,
      );
    }
    final rows = _rows;
    final feed = CenteredBody(
      child: PromptScrollbar(
        rows: rows,
        listController: _lc,
        scrollController: _sc,
        child: CustomScrollView(
          controller: _sc,
          slivers: [
            if (header != null)
              SliverPadding(
                padding: const EdgeInsets.fromLTRB(_pad, _pad, _pad, 0),
                sliver: SliverToBoxAdapter(
                  child: KeyedSubtree(key: _headerKey, child: header),
                ),
              ),
            SliverPadding(
              padding: const EdgeInsets.fromLTRB(_pad, _pad, _pad, 0),
              sliver: SuperSliverList.builder(
                listController: _lc,
                // As SuperListView does: build the cache area at once, so extents settle.
                delayPopulatingCacheArea: false,
                itemCount: rows.length,
                itemBuilder: (_, i) => switch (rows[i]) {
                  EntryFeedRow(:final entry, :final showModel) => EntryRow(
                    key: ValueKey(entry.id),
                    detailRef: widget.detailRef,
                    entry: entry,
                    showModel: showModel,
                    showItem: _openTool,
                    expanded: _expanded.contains(entry.id),
                    onToggle: () => setState(() {
                      if (!_expanded.remove(entry.id)) _expanded.add(entry.id);
                    }),
                  ),
                  GroupSummaryFeedRow(:final key, :final group) =>
                    _groupToggle(key, group, summaryStyle),
                  GroupEdgeFeedRow(:final key, :final group, :final top) =>
                    _groupToggle(key, group, summaryStyle, top: top),
                },
              ),
            ),
            if (widget.queue.isNotEmpty) SliverToBoxAdapter(child: _queued()),
            SliverToBoxAdapter(child: _bottomRoom()),
          ],
        ),
      ),
    );
    // Its own scope, so a tapped message that scrolls away hands focus back
    // within the transcript, not to the composer, which opens the keyboard.
    return FocusScope(child: feed);
  }

  /// The queued prompts, below the last row.
  Widget _queued() => Padding(
    padding: const EdgeInsets.symmetric(horizontal: _pad),
    child: Column(
      children: [for (final p in widget.queue) QueuedPromptBand(prompt: p)],
    ),
  );

  /// The room below the last row, clear of the composer.
  Widget _bottomRoom() => SizedBox(height: _pad + widget.bottomInset);

  /// The row of a folded group, or with [top] set, the header or footer of a
  /// group shown in place.
  Widget _groupToggle(
    String groupKey,
    Group group,
    GroupSummaryStyle choice, {
    bool? top,
  }) {
    final folded = top == null;
    final key = ValueKey(switch (top) {
      null => 'group:$groupKey',
      true => 'group-top:$groupKey',
      false => 'group-bottom:$groupKey',
    });
    final t = context.tokens;
    final label = _groupLabel(group);
    final style = activityMono.copyWith(color: t.textDim);
    // An older node sends no words for a group of thinking alone: its icon
    // stands in.
    final showWords =
        choice == GroupSummaryStyle.text && group.summary.isNotEmpty;
    // Pairs wrap, not overflow: a group of every kind is wider than a narrow
    // phone.
    final Widget content = showWords
        // What the group did, in words ("Created PR #142, ran ls").
        ? Text(
            group.summary,
            key: const Key('group-words'),
            maxLines: 2,
            overflow: TextOverflow.ellipsis,
            style: style,
          )
        : Wrap(
            spacing: 10,
            runSpacing: 2,
            children: [
              for (final (kind, n) in group.countByKind)
                Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(_kindIcon(kind), size: 14, color: t.textDim),
                    const SizedBox(width: 2),
                    // Thinking shows its time, when known, in place of its
                    // count.
                    Text(
                      kind == 'thinking' && group.thinkingDuration > 0
                          ? thinkingTime(group.thinkingDuration)
                          : '$n',
                      style: style,
                    ),
                  ],
                ),
            ],
          );
    return Align(
      alignment: Alignment.centerLeft,
      child: Semantics(
        button: true,
        label: folded ? label : 'collapse, $label',
        excludeSemantics: true,
        child: InkWell(
          key: key,
          borderRadius: BorderRadius.circular(context.tokens.radiusSmall),
          onTap: () => folded ? _openGroup(groupKey) : _foldGroup(groupKey),
          child: Padding(
            padding: const EdgeInsets.symmetric(vertical: 4),
            child: folded
                // It opens the sheet, so it ends in the tool rows' open mark.
                ? Row(
                    children: [
                      Expanded(child: content),
                      Text(' ›', style: style),
                    ],
                  )
                : Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Icon(
                        top ? Icons.expand_more : Icons.expand_less,
                        size: 16,
                        color: t.textDim,
                      ),
                      const SizedBox(width: 8),
                      Flexible(child: content),
                    ],
                  ),
          ),
        ),
      ),
    );
  }
}
