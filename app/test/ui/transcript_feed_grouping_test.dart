import 'package:argus/models/entry.dart';
import 'package:argus/pairing/gateway_store.dart';
import 'package:argus/state/appearance.dart';
import 'package:argus/state/tool_detail.dart';
import 'package:argus/ui/item_detail_screen.dart';
import 'package:argus/ui/item_row.dart';
import 'package:argus/ui/theme.dart';
import 'package:argus/ui/timeline_tile.dart';
import 'package:argus/ui/transcript_feed.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:super_sliver_list/super_sliver_list.dart';

import '../support/fake_tool_detail_api.dart';

class _FakeKv implements SecureKv {
  _FakeKv(this._m);
  final Map<String, String> _m;
  @override
  Future<String?> read(String key) async => _m[key];
  @override
  Future<void> write(String key, String value) async => _m[key] = value;
  @override
  Future<void> delete(String key) async => _m.remove(key);
}

// Tool names are absent from the tool registry so ItemRow renders the raw name.
const _entries = [
  Entry(id: 'u', kind: EntryKind.user, text: 'go'),
  Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
  Entry(
    id: 'a',
    kind: EntryKind.tool,
    toolName: 'ZZAlpha',
    toolInput: '{"q":"one"}',
  ),
  Entry(id: 'c', kind: EntryKind.tool, toolName: 'ZZBeta'),
  Entry(id: 'd', kind: EntryKind.text, text: 'prose'),
  Entry(id: 'e', kind: EntryKind.skill, toolName: 'Skill', inputPreview: 'x'),
  Entry(
    id: 't',
    kind: EntryKind.subagent,
    text: 'hi',
    subagents: [Subagent(name: 'mate', isTeammate: true)],
  ),
  Entry(id: 'f', kind: EntryKind.tool, toolName: 'ZZGamma'),
  Entry(id: 'n', kind: EntryKind.turnEnd),
  Entry(id: 'k', kind: EntryKind.thinking, text: 'more'),
];

String _shape(FeedRow r) => switch (r) {
  EntryFeedRow(:final entry) => entry.id,
  RunSummaryFeedRow(:final key) => 'S$key',
  RunEdgeFeedRow(:final key, :final top) => '${top ? 'T' : 'B'}$key',
};

List<String> _shapes(List<FeedRow> rows) => rows.map(_shape).toList();

Widget _feed(
  Map<String, String> kv, {
  List<Entry> entries = _entries,
  bool live = false,
  ToolDetailApi? api,
}) => ProviderScope(
  overrides: [
    appearanceStoreProvider.overrideWithValue(AppearanceStore(_FakeKv(kv))),
    if (api != null) toolDetailApiProvider.overrideWithValue(api),
  ],
  child: MaterialApp(
    home: Scaffold(
      body: TranscriptFeed(
        detailRef: const ToolDetailRef.live('s'),
        entries: entries,
        stickToBottom: false,
        live: live,
      ),
    ),
  ),
);

Finder _inSheet(String text) =>
    find.descendant(of: find.byType(BottomSheet), matching: find.text(text));

Finder _tiles() => find.descendant(
  of: find.byType(BottomSheet),
  matching: find.byType(TimelineTile),
);

Finder _railIn(Finder tile, String key) =>
    find.descendant(of: tile, matching: find.byKey(Key(key)));

Finder _itemRow(String name) =>
    find.ancestor(of: find.text(name), matching: find.byType(ItemRow));

// A tool whose body has to be fetched.
const _stripped = Entry(
  id: 'a',
  kind: EntryKind.tool,
  toolName: 'ZZAlpha',
  toolId: 't1',
);

void main() {
  group('groupEntries', () {
    test('collapsed by default: one summary per run', () {
      final rows = groupEntries(_entries, verbose: false);
      expect(_shapes(rows), [
        'u',
        'Sh',
        'd',
        'Se',
        't',
        'Sf',
        'n',
        'Sk',
      ]);
    });

    test('a summary carries the run entries', () {
      final rows = groupEntries(_entries, verbose: false);
      final runs = rows.whereType<RunSummaryFeedRow>().toList();
      expect(
        [for (final r in runs) r.entries.map((e) => e.id).join()],
        ['hac', 'e', 'f', 'k'],
      );
    });

    test('verbose expands every run into header, entries, footer', () {
      final rows = groupEntries(_entries, verbose: true);
      expect(_shapes(rows), [
        'u', 'Th', 'h', 'a', 'c', 'Bh', 'd', 'Te', 'e', 'Be', 't', //
        'Tf', 'f', 'Bf', 'n', 'Tk', 'k', 'Bk',
      ]);
    });

    test('edge rows carry the run entries', () {
      final rows = groupEntries(_entries, verbose: true);
      final top = rows.whereType<RunEdgeFeedRow>().first;
      expect((top.key, top.top, top.entries.map((e) => e.id).join()),
          ('h', true, 'hac'));
    });

    test('a folded run stays folded in a verbose transcript', () {
      expect(
        _shapes(groupEntries(_entries, verbose: true, folded: {'h', 'k'})),
        [
          'u',
          'Sh',
          'd',
          'Te',
          'e',
          'Be',
          't',
          'Tf',
          'f',
          'Bf',
          'n',
          'Sk',
        ],
      );
    });

    test('run key survives growth', () {
      final grown = [
        ..._entries,
        const Entry(id: 'z', kind: EntryKind.tool, toolName: 'ZZDelta'),
      ];
      final last =
          groupEntries(grown, verbose: false).last as RunSummaryFeedRow;
      expect((last.key, last.entries.map((e) => e.id).join()), ('k', 'kz'));
    });

    test('a subagent spawn ends a run and stands alone', () {
      const entries = [
        Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(
          id: 's',
          kind: EntryKind.subagent,
          toolName: 'Task',
          subagents: [Subagent(name: 'worker')],
        ),
        Entry(id: 'c', kind: EntryKind.tool, toolName: 'ZZBeta'),
      ];
      expect(_shapes(groupEntries(entries, verbose: false)), [
        'Sh',
        's',
        'Sc',
      ]);
    });

    test('agent-ref ops stay inside a run', () {
      const entries = [
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(id: 'w', kind: EntryKind.subagent, toolName: 'wait_agent'),
        Entry(id: 'x', kind: EntryKind.subagent, toolName: 'close_agent'),
      ];
      final rows = groupEntries(entries, verbose: false);
      expect(_shapes(rows), ['Sa']);
      expect((rows.single as RunSummaryFeedRow).entries, hasLength(3));
    });

    group('live', () {
      const tail = [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
      ];

      test('splits the newest tool out of the last run', () {
        final rows = groupEntries(tail, verbose: false, live: true);
        expect(_shapes(rows), ['u', 'Sh', 'b']);
        expect((rows[1] as RunSummaryFeedRow).entries.map((e) => e.id).join(),
            'ha');
      });

      test('leaves earlier runs alone', () {
        expect(_shapes(groupEntries(_entries, verbose: false, live: true)),
            ['u', 'Sh', 'd', 'Se', 't', 'Sf', 'n', 'Sk']);
      });

      test('a run that ends in thinking splits nothing', () {
        final rows = groupEntries([
          ...tail,
          const Entry(id: 'k', kind: EntryKind.thinking, text: 'more'),
        ], verbose: false, live: true);
        expect(_shapes(rows), ['u', 'Sh']);
      });

      test('a one-tool run shows only the tool', () {
        final rows = groupEntries(const [
          Entry(id: 'u', kind: EntryKind.user, text: 'go'),
          Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        ], verbose: false, live: true);
        expect(_shapes(rows), ['u', 'a']);
      });

      test('an expanded run is not split', () {
        expect(_shapes(groupEntries(tail, verbose: true, live: true)),
            ['u', 'Th', 'h', 'a', 'b', 'Bh']);
      });
    });
  });

  Finder inKey(String key, Finder f) =>
      find.descendant(of: find.byKey(ValueKey(key)), matching: f);

  // A folded run's summary is its words, on one text.
  void expectWords(String key, String words) {
    expect(inKey(key, find.text(words)), findsOneWidget, reason: words);
  }

  // Each icon is dim and has its own count next to it.
  void expectIcons(
      WidgetTester tester, String key, List<(IconData, int)> icons) {
    for (final (icon, n) in icons) {
      final f = inKey(key, find.byIcon(icon));
      expect(f, findsOneWidget, reason: '$icon');
      expect(tester.widget<Icon>(f).color, ArgusTokens.fallback.textDim);
      final pair = find.ancestor(of: f, matching: find.byType(Row)).first;
      expect(find.descendant(of: pair, matching: find.text('$n')),
          findsOneWidget, reason: '$icon count');
    }
  }

  testWidgets('default: runs collapsed to icons and words', (
    tester,
  ) async {
    final sem = tester.ensureSemantics();
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    expectWords('run:h', 'Used 2 other tools');
    // It opens the sheet, so it is marked like a tool row, not as a fold.
    expect(inKey('run:h', find.byIcon(Icons.chevron_right)), findsNothing);
    final open = inKey('run:h', find.text(' ›'));
    expect(open, findsOneWidget);
    expect(
      tester.getTopRight(open).dx,
      tester.getTopRight(find.byKey(const ValueKey('run:h'))).dx,
      reason: 'at the right edge, like a tool row',
    );
    expect(find.bySemanticsLabel('thought, used 2 other tools'),
        findsOneWidget);
    expect(find.byKey(const ValueKey('run:f')), findsOneWidget);
    expectWords('run:f', 'Used ZZGamma');
    expectWords('run:e', 'Used skill x');
    // Thinking alone has no words: its icon stands in.
    expectIcons(tester, 'run:k', [(Icons.lightbulb_outline, 1)]);
    expect(find.text('Used ZZGamma'), findsOneWidget); // the words, on screen
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.text('Thinking'), findsNothing);
    expect(find.text('prose'), findsOneWidget);
    sem.dispose();
  });

  testWidgets('verbose: footer and header fold a run, which opens the sheet', (
    tester,
  ) async {
    final sem = tester.ensureSemantics();
    await tester.pumpWidget(_feed({'appearance.verboseTranscript': 'true'}));
    await tester.pumpAndSettle();
    expect(inKey('run-top:h', find.byIcon(Icons.expand_more)), findsOneWidget);
    expect(
      inKey('run-bottom:h', find.byIcon(Icons.expand_less)),
      findsOneWidget,
    );
    expectWords('run-bottom:h', 'Used 2 other tools');
    expect(
      find.bySemanticsLabel('collapse, thought, used 2 other tools'),
      findsNWidgets(2), // header and footer read the same
    );
    expect(find.textContaining('collapse'), findsNothing);

    await tester.tap(find.byKey(const ValueKey('run-bottom:h')));
    await tester.pump();
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.byKey(const ValueKey('run-bottom:h')), findsNothing);

    // Folded, it opens the sheet like any other run: it does not unfold.
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsOneWidget);
    expect(find.byKey(const ValueKey('run-top:h')), findsNothing);
    sem.dispose();
  });

  testWidgets('verbose: runs start expanded and can collapse', (tester) async {
    await tester.pumpWidget(_feed({'appearance.verboseTranscript': 'true'}));
    await tester.pumpAndSettle();
    expect(find.text('ZZAlpha'), findsOneWidget);
    expect(find.text('ZZGamma'), findsOneWidget);
    expectWords('run-top:h', 'Used 2 other tools');
    for (final k in ['h', 'e', 'f', 'k']) {
      expect(find.byKey(ValueKey('run-bottom:$k')), findsOneWidget);
    }

    await tester.tap(find.byKey(const ValueKey('run-top:h')));
    await tester.pump();
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.byKey(const ValueKey('run:h')), findsOneWidget);
    expect(find.text('ZZGamma'), findsOneWidget);
  });

  testWidgets('tapping a folded run lists its rows in a sheet', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();

    final sheet = find.byType(BottomSheet);
    expect(_inSheet('Used 2 other tools'), findsOneWidget);
    expect(_inSheet('ZZAlpha'), findsOneWidget);
    expect(_inSheet('ZZBeta'), findsOneWidget);
    expect(_inSheet('ZZGamma'), findsNothing, reason: 'another run');
    // The feed itself stays folded.
    expect(find.byKey(const ValueKey('run-top:h')), findsNothing);
    expect(find.byKey(const ValueKey('run:h')), findsOneWidget);

    // Thinking shows its first line, like a tool's input.
    expect(_inSheet('hmm'), findsOneWidget);

    await tester.tapAt(const Offset(10, 10));
    await tester.pumpAndSettle();
    expect(sheet, findsNothing);
    expect(find.text('ZZAlpha'), findsNothing);
  });

  testWidgets('a row detail slides in on the same sheet, and goes back', (
    tester,
  ) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();

    // Drag the sheet higher first: the detail keeps that height.
    final handle = find.byKey(const Key('sheet-handle'));
    await tester.drag(handle, const Offset(0, -150));
    await tester.pumpAndSettle();
    final top = tester.getTopLeft(handle).dy;

    // The row, not the detail's title of the same name.
    final row = find.descendant(
      of: find.byType(ItemRow),
      matching: find.text('ZZAlpha'),
    );
    Future<void> open() async {
      await tester.tap(row);
      await tester.pumpAndSettle();
      expect(find.byType(ItemDetailScreen), findsNothing, reason: 'no page');
      expect(find.byType(BottomSheet), findsOneWidget, reason: 'one sheet');
      expect(find.byType(ItemDetailLoader), findsOneWidget);
      expect(row, findsNothing, reason: 'the list is covered');
      expect(tester.getTopLeft(handle).dy, top);
    }

    void expectList() {
      expect(find.byType(ItemDetailLoader), findsNothing);
      expect(find.byType(BottomSheet), findsOneWidget);
      expect(row, findsOneWidget);
      expect(tester.getTopLeft(handle).dy, top);
    }

    await open();
    await tester.tap(find.byKey(const Key('sheet-back')));
    await tester.pumpAndSettle();
    expectList();

    // The system's back.
    await open();
    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    expectList();

    // A swipe to the right.
    await open();
    await tester.flingFrom(const Offset(200, 500), const Offset(300, 0), 1500);
    await tester.pumpAndSettle();
    expectList();

    // The detail drags the sheet too.
    await open();
    await tester.drag(handle, const Offset(0, -100));
    await tester.pumpAndSettle();
    expect(tester.getTopLeft(handle).dy, lessThan(top - 40));

    // Close shuts the whole sheet from a detail.
    await tester.tap(find.byKey(const Key('sheet-close')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);

    // And from the list.
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('sheet-close')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);

    // Dragged down, it closes too.
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    await tester.fling(handle, const Offset(0, 600), 2000);
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a row with nothing to show does not open', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    // Only the row with a body is tappable.
    expect(tester.widget<ItemRow>(_itemRow('ZZAlpha')).onTap, isNotNull);
    expect(tester.widget<ItemRow>(_itemRow('ZZBeta')).onTap, isNull);
  });

  testWidgets('a row the node marks empty opens once it has a body', (
    tester,
  ) async {
    const empty = Entry(
      id: 'a',
      kind: EntryKind.tool,
      toolName: 'ZZAlpha',
      toolId: 't1',
      noBody: true,
    );
    final kv = <String, String>{};
    Widget feed(Entry e) => _feed(kv, entries: [e], live: true);
    ItemRow row() => tester.widget<ItemRow>(find.byType(ItemRow));
    await tester.pumpWidget(feed(empty));
    await tester.pumpAndSettle();
    expect(row().onTap, isNull);

    // Its result comes in: the entry arrives again, unmarked.
    await tester.pumpWidget(feed(_stripped));
    await tester.pumpAndSettle();
    expect(row().onTap, isNotNull);
  });

  // An older node does not mark empty entries.
  testWidgets('a fetch that finds nothing says so', (tester) async {
    await tester.pumpWidget(
      _feed(
        {},
        entries: const [_stripped],
        live: true,
        api: FakeToolDetailApi(),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('ZZAlpha'));
    await tester.pumpAndSettle();
    expect(_inSheet('No input or output'), findsOneWidget);
  });

  testWidgets('verbose: a tool row opens its detail in the sheet', (
    tester,
  ) async {
    await tester.pumpWidget(_feed({'appearance.verboseTranscript': 'true'}));
    await tester.pumpAndSettle();
    await tester.tap(find.text('ZZAlpha'));
    await tester.pumpAndSettle();
    expect(find.byType(ItemDetailScreen), findsNothing, reason: 'no page');
    expect(find.byType(BottomSheet), findsOneWidget);
    expect(find.byType(ItemDetailLoader), findsOneWidget);
    // Opened straight on the detail: there is no list to go back to.
    expect(find.byKey(const Key('sheet-back')), findsNothing);
    await tester.tap(find.byKey(const Key('sheet-close')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);
    // A row with nothing to show stays shut.
    expect(tester.widget<ItemRow>(_itemRow('ZZBeta')).onTap, isNull);
  });

  testWidgets('the run sheet drags higher', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    final handle = find.byKey(const Key('sheet-handle'));
    final before = tester.getTopLeft(handle).dy;
    await tester.drag(handle, const Offset(0, -400));
    await tester.pumpAndSettle();
    expect(tester.getTopLeft(handle).dy, lessThan(before - 200));
  });

  testWidgets('the run sheet lays its rows on a timeline', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();

    expect(_tiles(), findsNWidgets(3));
    expect(_railIn(_tiles().first, 'rail-above'), findsNothing);
    expect(_railIn(_tiles().first, 'rail-below'), findsOneWidget);
    expect(_railIn(_tiles().last, 'rail-above'), findsOneWidget);
    expect(_railIn(_tiles().last, 'rail-below'), findsNothing);
    expect(
      find.descendant(
        of: find.byType(BottomSheet),
        matching: find.textContaining('›'),
      ),
      findsNothing,
    );
  });

  testWidgets('a thinking row opens its text on the sheet', (tester) async {
    const entries = [
      Entry(id: 'u', kind: EntryKind.user, text: 'go'),
      Entry(
        id: 'h',
        kind: EntryKind.thinking,
        text: 'first idea\nsecond idea',
      ),
      Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
    ];
    await tester.pumpWidget(_feed({}, entries: entries));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    final inSheet = find.descendant(
      of: find.byType(BottomSheet),
      matching: find.textContaining('second idea'),
    );
    expect(inSheet, findsNothing);

    await tester.tap(_inSheet('Thinking'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('sheet-back')), findsOneWidget);
    expect(inSheet, findsOneWidget);

    await tester.tap(find.byKey(const Key('sheet-back')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('sheet-back')), findsNothing);
    expect(_inSheet('ZZAlpha'), findsOneWidget);
  });

  testWidgets('the feed keeps its inline rows', (tester) async {
    await tester.pumpWidget(_feed({'appearance.verboseTranscript': 'true'}));
    await tester.pumpAndSettle();
    expect(find.text('ZZAlpha'), findsOneWidget);
    expect(find.byType(TimelineTile), findsNothing);
  });

  testWidgets('a growing run extends the line', (tester) async {
    const first = [
      Entry(id: 'u', kind: EntryKind.user, text: 'go'),
      Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
      Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
    ];
    final kv = <String, String>{};
    Widget feed(List<Entry> entries) =>
        _feed(kv, entries: entries, live: true);
    await tester.pumpWidget(feed(first));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:a')));
    await tester.pumpAndSettle();
    Finder tileOf(String name) => find.ancestor(
      of: _inSheet(name),
      matching: find.byType(TimelineTile),
    );
    expect(_railIn(tileOf('ZZBeta'), 'rail-below'), findsNothing);

    await tester.pumpWidget(
      feed(const [
        ...first,
        Entry(id: 'c', kind: EntryKind.tool, toolName: 'ZZGamma'),
      ]),
    );
    await tester.pumpAndSettle();
    expect(_railIn(tileOf('ZZBeta'), 'rail-below'), findsOneWidget);
    expect(_railIn(tileOf('ZZGamma'), 'rail-below'), findsNothing);
  });

  testWidgets('an open run sheet follows a growing run', (tester) async {
    const first = [
      Entry(id: 'u', kind: EntryKind.user, text: 'go'),
      Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
      Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
    ];
    final kv = <String, String>{};
    Widget feed(List<Entry> entries) =>
        _feed(kv, entries: entries, live: true);
    await tester.pumpWidget(feed(first));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('run:a')));
    await tester.pumpAndSettle();

    // The live run's newest tool is part of the sheet.
    expect(_inSheet('ZZBeta'), findsOneWidget);

    await tester.pumpWidget(
      feed(const [
        ...first,
        Entry(id: 'c', kind: EntryKind.tool, toolName: 'ZZGamma'),
      ]),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(_inSheet('ZZGamma'), findsOneWidget);
    expect(_inSheet('Used 3 other tools'), findsOneWidget);

    // A reload without the run leaves the sheet as it was.
    await tester.pumpWidget(feed(const []));
    await tester.pumpAndSettle();
    expect(_inSheet('ZZGamma'), findsOneWidget);
  });

  testWidgets('an expanded entry stays expanded after scrolling away', (
    tester,
  ) async {
    final prompt = List.generate(30, (i) => 'line $i').join('\n');
    final entries = [
      Entry(id: 'u', kind: EntryKind.user, text: prompt),
      for (var i = 0; i < 100; i++)
        Entry(id: 'p$i', kind: EntryKind.text, text: 'prose $i'),
    ];
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          appearanceStoreProvider.overrideWithValue(
            AppearanceStore(_FakeKv({})),
          ),
        ],
        child: MaterialApp(
          home: Scaffold(
            body: TranscriptFeed(
              detailRef: const ToolDetailRef.live('s'),
              entries: entries,
              stickToBottom: false,
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('Show more'));
    await tester.pumpAndSettle();
    expect(find.text('Show less'), findsOneWidget);

    final lc = tester
        .widget<SuperSliverList>(find.byType(SuperSliverList))
        .listController!;
    final sc = tester
        .widget<CustomScrollView>(find.byType(CustomScrollView))
        .controller!;
    lc.jumpToItem(
      index: entries.length - 1,
      scrollController: sc,
      alignment: 1,
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('u')), findsNothing, reason: 'unmounted');

    lc.jumpToItem(
      index: 0,
      scrollController: sc,
      alignment: 0,
    );
    await tester.pumpAndSettle();
    expect(find.text('Show less'), findsOneWidget);
  });

  testWidgets('the icons style shows counts, and opens the same sheet', (
    tester,
  ) async {
    await tester.pumpWidget(_feed({'appearance.runSummary': 'icons'}));
    await tester.pumpAndSettle();
    expectIcons(tester, 'run:h',
        [(Icons.lightbulb_outline, 1), (Icons.play_arrow, 2)]);
    expect(find.byKey(const Key('run-words')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('run:h')));
    await tester.pumpAndSettle();
    expect(_inSheet('ZZAlpha'), findsOneWidget);
    expect(_inSheet('ZZBeta'), findsOneWidget);
  });

  testWidgets('a failed tool adds its count to the words', (
    tester,
  ) async {
    await tester.pumpWidget(const ProviderScope(
      child: MaterialApp(
        home: Scaffold(
          body: TranscriptFeed(
            detailRef: ToolDetailRef.live('s'),
            stickToBottom: false,
            entries: [
              Entry(
                  id: 'a',
                  kind: EntryKind.tool,
                  toolName: 'ZZAlpha',
                  resultIsError: true),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expectWords('run:a', 'Used ZZAlpha, 1 failed');
  });

  testWidgets('a run with every kind fits a narrow screen', (tester) async {
    tester.view.physicalSize = const Size(320, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(const ProviderScope(
      child: MaterialApp(
        home: Scaffold(
          body: TranscriptFeed(
            detailRef: ToolDetailRef.live('s', agent: 'claude'),
            stickToBottom: false,
            entries: [
              Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
              Entry(id: 'r', kind: EntryKind.tool, toolName: 'Read'),
              Entry(id: 'g', kind: EntryKind.tool, toolName: 'Grep'),
              Entry(id: 'e', kind: EntryKind.tool, toolName: 'Edit'),
              Entry(id: 'b', kind: EntryKind.tool, toolName: 'Bash'),
              Entry(id: 'w', kind: EntryKind.tool, toolName: 'WebFetch'),
              Entry(id: 't', kind: EntryKind.tool, toolName: 'TodoWrite'),
              Entry(id: 's', kind: EntryKind.skill, toolName: 'Skill'),
              Entry(id: 'x', kind: EntryKind.tool, toolName: 'ZZOther'),
              Entry(
                  id: 'f',
                  kind: EntryKind.tool,
                  toolName: 'Bash',
                  resultIsError: true),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(inKey('run:h', find.byKey(const Key('run-words'))).hitTestable(),
        findsOneWidget);
    expect(find.textContaining('1 failed'), findsOneWidget);
  });

  testWidgets('a live feed shows the newest tool as a row', (tester) async {
    await tester.pumpWidget(const ProviderScope(
      child: MaterialApp(
        home: Scaffold(
          body: TranscriptFeed(
            detailRef: ToolDetailRef.live('s'),
            stickToBottom: false,
            live: true,
            entries: [
              Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
              Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(find.text('ZZBeta'), findsOneWidget);
    expectWords('run:a', 'Used ZZAlpha');
  });

  testWidgets('a folded run says what git operation it did, in words', (
    tester,
  ) async {
    const entries = [
      Entry(id: 'u', kind: EntryKind.user, text: 'open the pr'),
      Entry(id: 'a', kind: EntryKind.tool, toolName: 'Bash', inputPreview: 'ls'),
      Entry(
        id: 'b',
        kind: EntryKind.tool,
        toolName: 'Bash',
        gitOp: GitOp(kind: 'pr', number: 142, action: 'created'),
      ),
    ];
    await tester.pumpWidget(
      ProviderScope(
        child: const MaterialApp(
          home: Scaffold(
            body: TranscriptFeed(
              detailRef: ToolDetailRef.live('s'),
              entries: entries,
              stickToBottom: false,
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('run-words')), findsOneWidget);
    expect(find.text('Created PR #142, ran ls'), findsOneWidget);
    // Opened, the top and bottom controls keep the same words.
    await tester.tap(find.byKey(const ValueKey('run:a')));
    await tester.pumpAndSettle();
    expect(find.text('Created PR #142, ran ls'), findsNWidgets(2));
  });
}
