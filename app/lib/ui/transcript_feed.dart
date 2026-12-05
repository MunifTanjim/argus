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
import 'run_sheet.dart';
import 'run_summary.dart';
import 'theme.dart';
import 'tool_registry.dart';

/// A run expanded in place is flattened into its own rows (header, entries, footer) so
/// the list stays virtualized.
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

/// Run summaries kept across rebuilds. Each delta makes new rows, but a run
/// whose entries are the same objects keeps its summary.
class RunSummaryCache {
  RunSummaryCache({this.agent});
  final String? agent;
  final _byKey = <String, (List<Entry>, RunSummary)>{};

  RunSummary of(String key, List<Entry> entries) {
    final hit = _byKey[key];
    if (hit != null && _same(hit.$1, entries)) return hit.$2;
    final summary = summarizeRun(entries, agent: agent);
    _byKey[key] = (entries, summary);
    return summary;
  }

  static bool _same(List<Entry> a, List<Entry> b) {
    if (a.length != b.length) return false;
    for (var i = 0; i < a.length; i++) {
      if (!identical(a[i], b[i])) return false;
    }
    return true;
  }
}

/// A collapsed run.
class RunSummaryFeedRow extends FeedRow {
  RunSummaryFeedRow(this.key, this.entries, this._summaries);

  /// The run's first entry id: stable as the run grows, since entries are
  /// append-only.
  final String key;

  /// The entries the summary counts; a live run's newest tool is left out.
  final List<Entry> entries;
  final RunSummaryCache _summaries;

  /// Made on the first build of the row.
  late final RunSummary summary = _summaries.of(key, entries);
}

/// The header ([top]) or footer control row of an expanded run.
class RunEdgeFeedRow extends FeedRow {
  RunEdgeFeedRow(this.key, this.entries, this._summaries, {required this.top});

  final String key;
  final List<Entry> entries;
  final bool top;
  final RunSummaryCache _summaries;

  /// Made on the first build of the row.
  late final RunSummary summary = _summaries.of(key, entries);
}

/// A subagent spawn (not an agent-ref op like wait_agent) stands alone so it
/// stays visible and drillable.
bool _isSpawn(Entry e) =>
    e.kind == EntryKind.subagent &&
    !e.isTeammate &&
    !isAgentRefTool(e.toolName);

/// A workflow row stands alone too, as an entry point to its page.
bool _inRun(Entry e) =>
    e.kind == EntryKind.thinking ||
    (e.isToolCall && !_isSpawn(e) && e.workflow == null);

/// The whole run that starts at the entry [key], including a live run's newest
/// tool; empty when no entry has that id.
List<Entry> runStartingAt(List<Entry> entries, String key) {
  final start = entries.indexWhere((e) => e.id == key);
  if (start < 0) return const [];
  return entries.skip(start).takeWhile(_inRun).toList();
}

/// Folds each maximal run of thinking/tool entries. When [live] (the session
/// is working), the newest run's last tool stays out of its fold, so what runs
/// now is in view. [summaries] keeps run summaries across calls.
List<FeedRow> groupEntries(
  List<Entry> entries, {
  required bool verbose,
  Set<String> folded = const {},
  bool live = false,
  RunSummaryCache? summaries,
}) {
  final cache = summaries ?? RunSummaryCache();
  final rows = <FeedRow>[];
  String? lastModel;
  var i = 0;
  while (i < entries.length) {
    final e = entries[i];
    if (!_inRun(e)) {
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
    final run = <Entry>[];
    while (i < entries.length && _inRun(entries[i])) {
      run.add(entries[i++]);
    }
    final key = run.first.id;
    if (verbose && !folded.contains(key)) {
      rows.add(RunEdgeFeedRow(key, run, cache, top: true));
      for (final e in run) {
        rows.add(EntryFeedRow(e));
      }
      rows.add(RunEdgeFeedRow(key, run, cache, top: false));
    } else if (live && i == entries.length && run.last.isToolCall) {
      final older = run.sublist(0, run.length - 1);
      if (older.isNotEmpty) {
        rows.add(RunSummaryFeedRow(key, older, cache));
      }
      rows.add(EntryFeedRow(run.last));
    } else {
      rows.add(RunSummaryFeedRow(key, run, cache));
    }
  }
  return rows;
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

  // The entries a run's sheet follows.
  late final _liveEntries = ValueNotifier(widget.entries);

  // Runs the user folded in a verbose transcript.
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
  RunSummaryCache? _summaries;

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

  /// A tap on a folded run lists its rows in a sheet.
  void _openRun(String key) {
    showRunSheet(
      context,
      detailRef: widget.detailRef,
      entries: _liveEntries,
      runOf: (entries) => runStartingAt(entries, key),
    );
  }

  /// A tap on a tool row shown in the feed itself.
  void _openTool(Entry item) {
    showToolSheet(context, detailRef: widget.detailRef, item: item);
  }

  /// Folds a run the verbose transcript shows in place.
  void _foldRun(String key) => setState(() {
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
    // New transcript data arrived, the room below the last row changed, or the
    // live row came or went. Tail to the bottom only if the user was already
    // there.
    if (widget.stickToBottom &&
        _following &&
        (newEntries ||
            widget.bottomInset != oldWidget.bottomInset ||
            widget.live != oldWidget.live)) {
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
        ],
      );
    }
    // Watched here, not in the item builder, where each row built would add a
    // subscription.
    final (verbose, summaryStyle) = ref.watch(
      appearancePrefsProvider.select(
        (p) => (p.verboseTranscript, p.runSummary),
      ),
    );
    if (!identical(_rowsEntries, widget.entries) ||
        _rowsVerbose != verbose ||
        _rowsLive != widget.live) {
      _rowsEntries = widget.entries;
      _rowsVerbose = verbose;
      _rowsLive = widget.live;
      final agent = widget.detailRef.agent;
      if (_summaries?.agent != agent) {
        _summaries = RunSummaryCache(agent: agent);
      }
      _rows = groupEntries(
        widget.entries,
        verbose: verbose,
        folded: _folded,
        live: widget.live,
        summaries: _summaries,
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
              padding: EdgeInsets.fromLTRB(
                _pad,
                _pad,
                _pad,
                _pad + widget.bottomInset,
              ),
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
                  RunSummaryFeedRow(:final key, :final summary) => _runToggle(
                    ValueKey('run:$key'),
                    key,
                    true,
                    Icons.chevron_right,
                    summary,
                    summaryStyle,
                  ),
                  RunEdgeFeedRow(:final key, :final summary, :final top) =>
                    _runToggle(
                      ValueKey('${top ? 'run-top' : 'run-bottom'}:$key'),
                      key,
                      false,
                      top ? Icons.expand_more : Icons.expand_less,
                      summary,
                      summaryStyle,
                    ),
                },
              ),
            ),
          ],
        ),
      ),
    );
    // Its own scope, so a tapped message that scrolls away hands focus back
    // within the transcript, not to the composer, which opens the keyboard.
    return FocusScope(child: feed);
  }

  Widget _runToggle(
    Key key,
    String runKey,
    bool folded,
    IconData chevron,
    RunSummary summary,
    RunSummaryStyle choice,
  ) {
    final t = context.tokens;
    final label = summary.label;
    final style = activityMono.copyWith(color: t.textDim);
    // A run of thinking alone has no words: its icon stands in.
    final showWords =
        choice == RunSummaryStyle.text && summary.words.isNotEmpty;
    return Align(
      alignment: Alignment.centerLeft,
      child: Semantics(
        button: true,
        label: folded ? label : 'collapse, $label',
        excludeSemantics: true,
        child: InkWell(
          key: key,
          borderRadius: BorderRadius.circular(context.tokens.radiusSmall),
          onTap: () => folded ? _openRun(runKey) : _foldRun(runKey),
          child: Padding(
            padding: const EdgeInsets.symmetric(vertical: 4),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(chevron, size: 16, color: t.textDim),
                const SizedBox(width: 8),
                // Pairs wrap, not overflow: a run of every kind is wider
                // than a narrow phone.
                Flexible(
                  child: showWords
                      // What the run did, in words ("Created PR #142, ran ls").
                      ? Text(
                          summary.words,
                          key: const Key('run-words'),
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: style,
                        )
                      : Wrap(
                          spacing: 10,
                          runSpacing: 2,
                          children: [
                            for (final (icon, n) in [
                              if (summary.thinking > 0)
                                (Icons.lightbulb_outline, summary.thinking),
                              for (final (g, n) in summary.groups)
                                (runGroupIcon(g), n),
                              if (summary.failed > 0)
                                (Icons.error_outline, summary.failed),
                            ])
                              Row(
                                mainAxisSize: MainAxisSize.min,
                                children: [
                                  Icon(icon, size: 14, color: t.textDim),
                                  const SizedBox(width: 2),
                                  Text('$n', style: style),
                                ],
                              ),
                          ],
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
