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
import 'package:flutter_riverpod/misc.dart' show Override;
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
  Entry(
    id: 'c',
    kind: EntryKind.tool,
    toolName: 'ZZBeta',
    group: Group(
      summary: 'Used 2 other tools',
      count: 3,
      countByKind: [('thinking', 1), ('other', 2)],
    ),
  ),
  Entry(id: 'd', kind: EntryKind.text, text: 'prose'),
  Entry(
    id: 'e',
    kind: EntryKind.skill,
    toolName: 'Skill',
    inputPreview: 'x',
    group: Group(
      summary: 'Used skill x',
      count: 1,
      countByKind: [('skill', 1)],
    ),
  ),
  Entry(
    id: 't',
    kind: EntryKind.subagent,
    text: 'hi',
    subagents: [Subagent(name: 'mate', isTeammate: true)],
  ),
  Entry(
    id: 'f',
    kind: EntryKind.tool,
    toolName: 'ZZGamma',
    group: Group(
      summary: 'Used ZZGamma',
      count: 1,
      countByKind: [('other', 1)],
    ),
  ),
  Entry(id: 'n', kind: EntryKind.turnEnd),
  Entry(
    id: 'k',
    kind: EntryKind.thinking,
    text: 'more',
    group: Group(summary: 'Thought', count: 1, countByKind: [('thinking', 1)]),
  ),
];

/// [e] as an older node sends it, with no group.
Entry _ungrouped(Entry e) => Entry.fromJson(e.toJson()..remove('group'));

String _shape(FeedRow r) => switch (r) {
  EntryFeedRow(:final entry) => entry.id,
  GroupSummaryFeedRow(:final key) => 'S$key',
  GroupEdgeFeedRow(:final key, :final top) => '${top ? 'T' : 'B'}$key',
};

List<String> _shapes(List<FeedRow> rows) => rows.map(_shape).toList();

/// Shows group summaries in words.
List<Override> _words() => [
  appearanceStoreProvider.overrideWithValue(
    AppearanceStore(_FakeKv({'appearance.groupSummary': 'text'})),
  ),
];

Widget _feed(
  Map<String, String> kv, {
  List<Entry> entries = _entries,
  bool live = false,
  ToolDetailApi? api,
}) => ProviderScope(
  overrides: [
    // Most tests read the words; the default is icons.
    appearanceStoreProvider.overrideWithValue(
      AppearanceStore(
        _FakeKv(kv..putIfAbsent('appearance.groupSummary', () => 'text')),
      ),
    ),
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
    test('collapsed by default: one summary per group', () {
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

    test('a summary carries the group entries', () {
      final rows = groupEntries(_entries, verbose: false);
      final groups = rows.whereType<GroupSummaryFeedRow>().toList();
      expect(
        [for (final r in groups) r.entries.map((e) => e.id).join()],
        ['hac', 'e', 'f', 'k'],
      );
    });

    test('verbose expands every group into header, entries, footer', () {
      final rows = groupEntries(_entries, verbose: true);
      expect(_shapes(rows), [
        'u', 'Th', 'h', 'a', 'c', 'Bh', 'd', 'Te', 'e', 'Be', 't', //
        'Tf', 'f', 'Bf', 'n', 'Tk', 'k', 'Bk',
      ]);
    });

    test('edge rows carry the group entries', () {
      final rows = groupEntries(_entries, verbose: true);
      final top = rows.whereType<GroupEdgeFeedRow>().first;
      expect((top.key, top.top, top.entries.map((e) => e.id).join()),
          ('h', true, 'hac'));
    });

    test('a folded group stays folded in a verbose transcript', () {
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

    test('group key survives growth', () {
      final grown = [
        ..._entries.take(_entries.length - 1),
        const Entry(id: 'k', kind: EntryKind.thinking, text: 'more'),
        const Entry(
          id: 'z',
          kind: EntryKind.tool,
          toolName: 'ZZDelta',
          group: Group(
            summary: 'Used ZZDelta',
            count: 2,
            countByKind: [('thinking', 1), ('other', 1)],
          ),
        ),
      ];
      final last =
          groupEntries(grown, verbose: false).last as GroupSummaryFeedRow;
      expect((last.key, last.entries.map((e) => e.id).join()), ('k', 'kz'));
    });

    test('a subagent spawn ends a group and stands alone', () {
      const entries = [
        Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
        Entry(
          id: 'a',
          kind: EntryKind.tool,
          toolName: 'ZZAlpha',
          group: Group(
            summary: 'Used ZZAlpha',
            count: 2,
            countByKind: [('thinking', 1), ('other', 1)],
          ),
        ),
        Entry(
          id: 's',
          kind: EntryKind.subagent,
          toolName: 'Task',
          subagents: [Subagent(name: 'worker')],
        ),
        Entry(
          id: 'c',
          kind: EntryKind.tool,
          toolName: 'ZZBeta',
          group: Group(
            summary: 'Used ZZBeta',
            count: 1,
            countByKind: [('other', 1)],
          ),
        ),
      ];
      expect(_shapes(groupEntries(entries, verbose: false)), [
        'Sh',
        's',
        'Sc',
      ]);
    });

    test('agent-ref ops stay inside a group', () {
      const entries = [
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(id: 'w', kind: EntryKind.subagent, toolName: 'wait_agent'),
        Entry(
          id: 'x',
          kind: EntryKind.subagent,
          toolName: 'close_agent',
          group: Group(
            summary: 'Used ZZAlpha, managed subagents',
            count: 3,
            countByKind: [('other', 1), ('task', 2)],
          ),
        ),
      ];
      final rows = groupEntries(entries, verbose: false);
      expect(_shapes(rows), ['Sa']);
      expect((rows.single as GroupSummaryFeedRow).entries, hasLength(3));
    });

    test('entries without group show unfolded', () {
      final rows = groupEntries(
        [for (final e in _entries) _ungrouped(e)],
        verbose: false,
      );
      expect(_shapes(rows), [for (final e in _entries) e.id]);
    });

    test('a bad group count shows the entries unfolded', () {
      const entries = [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(
          id: 'h',
          kind: EntryKind.thinking,
          text: 'hmm',
          group: Group(count: 9, countByKind: [('thinking', 1)]),
        ),
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
      ];
      expect(_shapes(groupEntries(entries, verbose: false)), ['u', 'h', 'a']);
      expect(groupStartingAt(entries, 'h'), isEmpty);
    });

    test('a zero group count shows the entries unfolded', () {
      const entries = [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(
          id: 'a',
          kind: EntryKind.tool,
          toolName: 'ZZAlpha',
          group: Group(summary: 'Used ZZAlpha', countByKind: [('other', 1)]),
        ),
        Entry(id: 'd', kind: EntryKind.text, text: 'prose'),
      ];
      expect(_shapes(groupEntries(entries, verbose: false)), ['u', 'a', 'd']);
      expect(groupStartingAt(entries, 'a'), isEmpty);
      expect(groupStartingAt(entries, 'd'), isEmpty);
    });

    test('a group that covers a text entry shows unfolded', () {
      const entries = [
        Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
        Entry(id: 'd', kind: EntryKind.text, text: 'prose'),
        Entry(
          id: 'a',
          kind: EntryKind.tool,
          toolName: 'ZZAlpha',
          group: Group(
            summary: 'Used ZZAlpha',
            count: 3,
            countByKind: [('thinking', 1), ('other', 1)],
          ),
        ),
      ];
      expect(_shapes(groupEntries(entries, verbose: false)), ['h', 'd', 'a']);
      expect(groupStartingAt(entries, 'h'), isEmpty);
    });

    test('a group that reaches into the group before shows unfolded', () {
      const entries = [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
        Entry(
          id: 'a',
          kind: EntryKind.tool,
          toolName: 'ZZAlpha',
          group: Group(
            summary: 'Used ZZAlpha',
            count: 2,
            countByKind: [('thinking', 1), ('other', 1)],
          ),
        ),
        Entry(
          id: 'b',
          kind: EntryKind.tool,
          toolName: 'ZZBeta',
          group: Group(
            summary: 'Used 2 other tools',
            count: 3,
            countByKind: [('thinking', 1), ('other', 2)],
          ),
        ),
      ];
      final rows = groupEntries(entries, verbose: false);
      expect(_shapes(rows), ['u', 'Sh', 'b']);
      expect((rows[1] as GroupSummaryFeedRow).group.summary, 'Used ZZAlpha');
      expect(groupStartingAt(entries, 'h').map((e) => e.id).join(), 'ha');
    });

    group('live', () {
      const tail = [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(
          id: 'b',
          kind: EntryKind.tool,
          toolName: 'ZZBeta',
          group: Group(
            summary: 'Used 2 other tools',
            count: 3,
            countByKind: [('thinking', 1), ('other', 2)],
          ),
        ),
      ];

      test('splits the newest tool out of the last group', () {
        final rows = groupEntries(tail, verbose: false, live: true);
        expect(_shapes(rows), ['u', 'Sh', 'b']);
        expect((rows[1] as GroupSummaryFeedRow).entries.map((e) => e.id).join(),
            'ha');
      });

      test('leaves earlier groups alone', () {
        expect(_shapes(groupEntries(_entries, verbose: false, live: true)),
            ['u', 'Sh', 'd', 'Se', 't', 'Sf', 'n', 'Sk']);
      });

      test('a group that ends in thinking splits nothing', () {
        final rows = groupEntries([
          ...tail.take(3),
          const Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
          const Entry(
            id: 'k',
            kind: EntryKind.thinking,
            text: 'more',
            group: Group(
              summary: 'Used 2 other tools',
              count: 4,
              countByKind: [('thinking', 2), ('other', 2)],
            ),
          ),
        ], verbose: false, live: true);
        expect(_shapes(rows), ['u', 'Sh']);
      });

      test('a one-tool group shows only the tool', () {
        final rows = groupEntries(const [
          Entry(id: 'u', kind: EntryKind.user, text: 'go'),
          Entry(
            id: 'a',
            kind: EntryKind.tool,
            toolName: 'ZZAlpha',
            group: Group(
              summary: 'Used ZZAlpha',
              count: 1,
              countByKind: [('other', 1)],
            ),
          ),
        ], verbose: false, live: true);
        expect(_shapes(rows), ['u', 'a']);
      });

      test('an expanded group is not split', () {
        expect(_shapes(groupEntries(tail, verbose: true, live: true)),
            ['u', 'Th', 'h', 'a', 'b', 'Bh']);
      });
    });
  });

  Finder inKey(String key, Finder f) =>
      find.descendant(of: find.byKey(ValueKey(key)), matching: f);

  // A folded group's summary is its words, on one text.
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

  testWidgets('default: groups collapsed to icons and words', (
    tester,
  ) async {
    final sem = tester.ensureSemantics();
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    expectWords('group:h', 'Used 2 other tools');
    // It opens the sheet, so it is marked like a tool row, not as a fold.
    expect(inKey('group:h', find.byIcon(Icons.chevron_right)), findsNothing);
    final open = inKey('group:h', find.text(' ›'));
    expect(open, findsOneWidget);
    expect(
      tester.getTopRight(open).dx,
      tester.getTopRight(find.byKey(const ValueKey('group:h'))).dx,
      reason: 'at the right edge, like a tool row',
    );
    expect(find.bySemanticsLabel('thought, Used 2 other tools'),
        findsOneWidget);
    expect(find.byKey(const ValueKey('group:f')), findsOneWidget);
    expectWords('group:f', 'Used ZZGamma');
    expectWords('group:e', 'Used skill x');
    expectWords('group:k', 'Thought');
    expect(find.bySemanticsLabel('Thought'), findsOneWidget);
    expect(find.text('Used ZZGamma'), findsOneWidget); // the words, on screen
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.text('Thinking'), findsNothing);
    expect(find.text('prose'), findsOneWidget);
    sem.dispose();
  });

  testWidgets('verbose: footer and header fold a group; folded opens sheet', (
    tester,
  ) async {
    final sem = tester.ensureSemantics();
    await tester.pumpWidget(_feed({'appearance.verboseTranscript': 'true'}));
    await tester.pumpAndSettle();
    expect(
      inKey('group-top:h', find.byIcon(Icons.expand_more)),
      findsOneWidget,
    );
    expect(
      inKey('group-bottom:h', find.byIcon(Icons.expand_less)),
      findsOneWidget,
    );
    expectWords('group-bottom:h', 'Used 2 other tools');
    expect(
      find.bySemanticsLabel('collapse, thought, Used 2 other tools'),
      findsNWidgets(2), // header and footer read the same
    );
    expect(find.textContaining('collapse'), findsNothing);

    await tester.tap(find.byKey(const ValueKey('group-bottom:h')));
    await tester.pump();
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.byKey(const ValueKey('group-bottom:h')), findsNothing);

    // Folded, it opens the sheet like any other group: it does not unfold.
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsOneWidget);
    expect(find.byKey(const ValueKey('group-top:h')), findsNothing);
    sem.dispose();
  });

  testWidgets('verbose: groups start expanded and can collapse', (
    tester,
  ) async {
    await tester.pumpWidget(_feed({'appearance.verboseTranscript': 'true'}));
    await tester.pumpAndSettle();
    expect(find.text('ZZAlpha'), findsOneWidget);
    expect(find.text('ZZGamma'), findsOneWidget);
    expectWords('group-top:h', 'Used 2 other tools');
    for (final k in ['h', 'e', 'f', 'k']) {
      expect(find.byKey(ValueKey('group-bottom:$k')), findsOneWidget);
    }

    await tester.tap(find.byKey(const ValueKey('group-top:h')));
    await tester.pump();
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.byKey(const ValueKey('group:h')), findsOneWidget);
    expect(find.text('ZZGamma'), findsOneWidget);
  });

  testWidgets('tapping a folded group lists its rows in a sheet', (
    tester,
  ) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();

    final sheet = find.byType(BottomSheet);
    expect(_inSheet('Used 2 other tools'), findsOneWidget);
    expect(_inSheet('ZZAlpha'), findsOneWidget);
    expect(_inSheet('ZZBeta'), findsOneWidget);
    expect(_inSheet('ZZGamma'), findsNothing, reason: 'another group');
    // The feed itself stays folded.
    expect(find.byKey(const ValueKey('group-top:h')), findsNothing);
    expect(find.byKey(const ValueKey('group:h')), findsOneWidget);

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
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();

    // The detail keeps the sheet's height.
    final handle = find.byKey(const Key('sheet-handle'));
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
    // In the header: a code block lower down scrolls sideways itself.
    await tester.flingFrom(Offset(200, top + 40), const Offset(300, 0), 1500);
    await tester.pumpAndSettle();
    expectList();

    // The detail drags the sheet too.
    await open();
    await tester.drag(handle, const Offset(0, -200));
    await tester.pumpAndSettle();
    expect(tester.getTopLeft(handle).dy, lessThan(top - 150));

    // Close shuts the whole sheet from a detail.
    await tester.tap(find.byKey(const Key('sheet-close')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);

    // And from the list.
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('sheet-close')));
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);

    // Dragged down, it closes too.
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();
    await tester.fling(handle, const Offset(0, 600), 2000);
    await tester.pumpAndSettle();
    expect(find.byType(BottomSheet), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a row with nothing to show does not open', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:h')));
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

  testWidgets('the group sheet snaps to half or full screen', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();
    final sheet = find.byType(BottomSheet);
    final handle = find.byKey(const Key('sheet-handle'));
    double height() => tester.getSize(sheet).height;
    final half = height();
    final screen = tester.getSize(find.byType(Scaffold)).height;
    expect(half, moreOrLessEquals(screen / 2, epsilon: 40), reason: 'opens at half');

    // A short, slow drag up falls back to half.
    await tester.timedDrag(handle, const Offset(0, -60), const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(height(), half);

    // Past the middle, it goes to full screen.
    await tester.timedDrag(handle, const Offset(0, -200), const Duration(seconds: 1));
    await tester.pumpAndSettle();
    final full = height();
    expect(full, greaterThan(half + 150));

    // A short, slow drag down from full goes back to full.
    await tester.timedDrag(handle, const Offset(0, 60), const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(height(), full);

    // Past the middle, it goes back to half.
    await tester.timedDrag(handle, const Offset(0, 200), const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(height(), half);

    // A short, slow drag down from half stays at half.
    await tester.timedDrag(handle, const Offset(0, 30), const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(height(), half);

    // Further down, it closes.
    await tester.timedDrag(handle, const Offset(0, 120), const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(sheet, findsNothing);
  });

  testWidgets('the group sheet lays its rows on a timeline', (tester) async {
    await tester.pumpWidget(_feed({}));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:h')));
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
      Entry(
        id: 'a',
        kind: EntryKind.tool,
        toolName: 'ZZAlpha',
        group: Group(
          summary: 'Used ZZAlpha',
          count: 2,
          countByKind: [('thinking', 1), ('other', 1)],
        ),
      ),
    ];
    await tester.pumpWidget(_feed({}, entries: entries));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:h')));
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

  testWidgets('a growing group extends the line', (tester) async {
    const first = [
      Entry(id: 'u', kind: EntryKind.user, text: 'go'),
      Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
      Entry(
        id: 'b',
        kind: EntryKind.tool,
        toolName: 'ZZBeta',
        group: Group(
          summary: 'Used 2 other tools',
          count: 2,
          countByKind: [('other', 2)],
        ),
      ),
    ];
    final kv = <String, String>{};
    Widget feed(List<Entry> entries) =>
        _feed(kv, entries: entries, live: true);
    await tester.pumpWidget(feed(first));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:a')));
    await tester.pumpAndSettle();
    Finder tileOf(String name) => find.ancestor(
      of: _inSheet(name),
      matching: find.byType(TimelineTile),
    );
    expect(_railIn(tileOf('ZZBeta'), 'rail-below'), findsNothing);

    await tester.pumpWidget(
      feed(const [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
        Entry(
          id: 'c',
          kind: EntryKind.tool,
          toolName: 'ZZGamma',
          group: Group(
            summary: 'Used 3 other tools',
            count: 3,
            countByKind: [('other', 3)],
          ),
        ),
      ]),
    );
    await tester.pumpAndSettle();
    expect(_railIn(tileOf('ZZBeta'), 'rail-below'), findsOneWidget);
    expect(_railIn(tileOf('ZZGamma'), 'rail-below'), findsNothing);
  });

  testWidgets('an open group sheet follows a growing group', (tester) async {
    const first = [
      Entry(id: 'u', kind: EntryKind.user, text: 'go'),
      Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
      Entry(
        id: 'b',
        kind: EntryKind.tool,
        toolName: 'ZZBeta',
        group: Group(
          summary: 'Used 2 other tools',
          count: 2,
          countByKind: [('other', 2)],
        ),
      ),
    ];
    final kv = <String, String>{};
    Widget feed(List<Entry> entries) =>
        _feed(kv, entries: entries, live: true);
    await tester.pumpWidget(feed(first));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('group:a')));
    await tester.pumpAndSettle();

    // The live group's newest tool is part of the sheet.
    expect(_inSheet('ZZBeta'), findsOneWidget);

    await tester.pumpWidget(
      feed(const [
        Entry(id: 'u', kind: EntryKind.user, text: 'go'),
        Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
        Entry(id: 'b', kind: EntryKind.tool, toolName: 'ZZBeta'),
        Entry(
          id: 'c',
          kind: EntryKind.tool,
          toolName: 'ZZGamma',
          group: Group(
            summary: 'Used 3 other tools',
            count: 3,
            countByKind: [('other', 3)],
          ),
        ),
      ]),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(_inSheet('ZZGamma'), findsOneWidget);
    expect(_inSheet('Used 3 other tools'), findsOneWidget);

    // A reload without the group leaves the sheet as it was.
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
    await tester.pumpWidget(_feed({'appearance.groupSummary': 'icons'}));
    await tester.pumpAndSettle();
    expectIcons(tester, 'group:h',
        [(Icons.lightbulb_outline, 1), (Icons.play_arrow, 2)]);
    expect(find.byKey(const Key('group-words')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('group:h')));
    await tester.pumpAndSettle();
    expect(_inSheet('ZZAlpha'), findsOneWidget);
    expect(_inSheet('ZZBeta'), findsOneWidget);
  });

  testWidgets('the icons style shows the thinking time for its count', (
    tester,
  ) async {
    await tester.pumpWidget(_feed(
      {'appearance.groupSummary': 'icons'},
      entries: const [
        Entry(id: 't', kind: EntryKind.thinking, text: 'hmm'),
        Entry(
          id: 'b',
          kind: EntryKind.tool,
          toolName: 'Bash',
          group: Group(
            summary: 'Thought for 42s, ran ls',
            count: 2,
            countByKind: [('thinking', 1), ('bash', 1)],
            thinkingDuration: 41800,
          ),
        ),
      ],
    ));
    await tester.pumpAndSettle();
    final pair = find
        .ancestor(
          of: inKey('group:t', find.byIcon(Icons.lightbulb_outline)),
          matching: find.byType(Row),
        )
        .first;
    expect(find.descendant(of: pair, matching: find.text('42s')),
        findsOneWidget);
    expect(find.descendant(of: pair, matching: find.text('1')), findsNothing);
  });

  test('thinkingTime rounds to the second, as the node does', () {
    expect(thinkingTime(300), '1s');
    expect(thinkingTime(41800), '42s');
    expect(thinkingTime(65000), '1m 5s');
    expect(thinkingTime(3725000), '1h 2m');
  });

  testWidgets('words that lead with the thinking time say it once', (
    tester,
  ) async {
    final sem = tester.ensureSemantics();
    await tester.pumpWidget(ProviderScope(
      overrides: _words(),
      child: const MaterialApp(
        home: Scaffold(
          body: TranscriptFeed(
            detailRef: ToolDetailRef.live('s'),
            stickToBottom: false,
            entries: [
              Entry(id: 't', kind: EntryKind.thinking, text: 'hmm'),
              Entry(
                id: 'b',
                kind: EntryKind.tool,
                toolName: 'Bash',
                group: Group(
                  summary: 'Thought for 42s, ran ls',
                  count: 2,
                  countByKind: [('thinking', 1), ('bash', 1)],
                  thinkingDuration: 42000,
                ),
              ),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(find.text('Thought for 42s, ran ls'), findsOneWidget);
    expect(find.bySemanticsLabel('Thought for 42s, ran ls'), findsOneWidget);
    sem.dispose();
  });

  testWidgets('a failed tool adds its count to the words', (
    tester,
  ) async {
    await tester.pumpWidget(ProviderScope(
      overrides: _words(),
      child: const MaterialApp(
        home: Scaffold(
          body: TranscriptFeed(
            detailRef: ToolDetailRef.live('s'),
            stickToBottom: false,
            entries: [
              Entry(
                  id: 'a',
                  kind: EntryKind.tool,
                  toolName: 'ZZAlpha',
                  resultIsError: true,
                  group: Group(
                    summary: 'Used ZZAlpha, 1 failed',
                    count: 1,
                    countByKind: [('other', 1), ('failed', 1)],
                  )),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expectWords('group:a', 'Used ZZAlpha, 1 failed');
  });

  testWidgets('a group with every kind fits a narrow screen', (tester) async {
    tester.view.physicalSize = const Size(320, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(ProviderScope(
      overrides: _words(),
      child: const MaterialApp(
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
                  resultIsError: true,
                  group: Group(
                    summary: 'Read a file, searched, edited a file, '
                        'ran 2 commands, +4 more, 1 failed',
                    count: 10,
                    countByKind: [
                      ('thinking', 1),
                      ('read', 1),
                      ('search', 1),
                      ('edit', 1),
                      ('bash', 2),
                      ('web', 1),
                      ('todo', 1),
                      ('skill', 1),
                      ('other', 1),
                      ('failed', 1),
                    ],
                  )),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(inKey('group:h', find.byKey(const Key('group-words'))).hitTestable(),
        findsOneWidget);
    expect(find.textContaining('1 failed'), findsOneWidget);
  });

  testWidgets('a live feed shows the newest tool as a row', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: _words(),
      child: const MaterialApp(
        home: Scaffold(
          body: TranscriptFeed(
            detailRef: ToolDetailRef.live('s'),
            stickToBottom: false,
            live: true,
            entries: [
              Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
              Entry(
                id: 'b',
                kind: EntryKind.tool,
                toolName: 'ZZBeta',
                group: Group(
                  summary: 'Used 2 other tools',
                  count: 2,
                  countByKind: [('other', 2)],
                ),
              ),
            ],
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(find.text('ZZBeta'), findsOneWidget);
    // The fold counts the newest tool too: the node sends one summary.
    expectWords('group:a', 'Used 2 other tools');
  });

  testWidgets('a folded group says what git operation it did, in words', (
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
        group: Group(
          summary: 'Created PR #142, ran ls',
          count: 2,
          countByKind: [('bash', 2)],
        ),
      ),
    ];
    await tester.pumpWidget(
      ProviderScope(
        overrides: _words(),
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
    expect(find.byKey(const Key('group-words')), findsOneWidget);
    expect(find.text('Created PR #142, ran ls'), findsOneWidget);
    // Opened, the top and bottom controls keep the same words.
    await tester.tap(find.byKey(const ValueKey('group:a')));
    await tester.pumpAndSettle();
    expect(find.text('Created PR #142, ran ls'), findsNWidgets(2));
  });

  testWidgets('entries without group show unfolded', (tester) async {
    await tester.pumpWidget(
      _feed({}, entries: [for (final e in _entries) _ungrouped(e)]),
    );
    await tester.pumpAndSettle();
    for (final k in ['h', 'e', 'f', 'k']) {
      expect(find.byKey(ValueKey('group:$k')), findsNothing);
    }
    expect(find.text('ZZAlpha'), findsOneWidget);
    expect(find.text('ZZGamma'), findsOneWidget);
  });

  testWidgets('a bad group count shows the entries unfolded', (tester) async {
    await tester.pumpWidget(
      _feed(
        {},
        entries: const [
          Entry(id: 'u', kind: EntryKind.user, text: 'go'),
          Entry(
            id: 'a',
            kind: EntryKind.tool,
            toolName: 'ZZAlpha',
            group: Group(
              summary: 'Used ZZAlpha',
              count: 9,
              countByKind: [('other', 1)],
            ),
          ),
        ],
      ),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.byKey(const ValueKey('group:u')), findsNothing);
    expect(find.byKey(const ValueKey('group:a')), findsNothing);
    expect(find.text('ZZAlpha'), findsOneWidget);
  });

  testWidgets('the live feed folds the older entries with the full summary', (
    tester,
  ) async {
    await tester.pumpWidget(
      _feed(
        {},
        live: true,
        entries: const [
          Entry(id: 'u', kind: EntryKind.user, text: 'go'),
          Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
          Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
          Entry(
            id: 'b',
            kind: EntryKind.tool,
            toolName: 'ZZBeta',
            group: Group(
              summary: 'Used 2 other tools',
              count: 3,
              countByKind: [('thinking', 1), ('other', 2)],
            ),
          ),
        ],
      ),
    );
    await tester.pumpAndSettle();
    expectWords('group:h', 'Used 2 other tools');
    expect(find.text('ZZAlpha'), findsNothing);
    expect(find.byKey(const ValueKey('b')), findsOneWidget);
    expect(find.text('ZZBeta'), findsOneWidget);
  });

  testWidgets('icons style draws one icon per kind', (tester) async {
    await tester.pumpWidget(
      _feed(
        {'appearance.groupSummary': 'icons'},
        entries: const [
          Entry(id: 'h', kind: EntryKind.thinking, text: 'hmm'),
          Entry(id: 'a', kind: EntryKind.tool, toolName: 'ZZAlpha'),
          Entry(
            id: 'b',
            kind: EntryKind.tool,
            toolName: 'ZZBeta',
            group: Group(
              summary: 'Read 2 files, 1 failed',
              count: 3,
              countByKind: [('thinking', 1), ('read', 2), ('failed', 1)],
            ),
          ),
        ],
      ),
    );
    await tester.pumpAndSettle();
    const icons = [
      (Icons.lightbulb_outline, 1),
      (Icons.menu_book_outlined, 2),
      (Icons.error_outline, 1),
    ];
    expectIcons(tester, 'group:h', icons);
    expect(inKey('group:h', find.byType(Icon)), findsNWidgets(icons.length));
    final xs = [
      for (final (icon, _) in icons)
        tester.getTopLeft(inKey('group:h', find.byIcon(icon))).dx,
    ];
    expect(xs, orderedEquals([...xs]..sort()));
    expect(find.byKey(const Key('group-words')), findsNothing);
  });
}
