import 'package:argus/models/entry.dart';
import 'package:argus/state/gateway.dart';
import 'package:argus/state/tool_detail.dart';
import 'package:argus/ui/entry_row.dart';
import 'package:argus/ui/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

Future<void> _pump(WidgetTester tester, Entry e, {bool canToggle = true}) {
  var expanded = false;
  return tester.pumpWidget(
    ProviderScope(
      overrides: [gatewayProvider.overrideWithValue(null)],
      child: MaterialApp(
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) => SingleChildScrollView(
              child: EntryRow(
                detailRef: const ToolDetailRef.live('s'),
                entry: e,
                expanded: expanded,
                showItem: (_) {},
                onToggle: canToggle
                    ? () => setState(() => expanded = !expanded)
                    : null,
              ),
            ),
          ),
        ),
      ),
    ),
  );
}

const _reply = ArgusMessage(
  id: 'm-1a2b3c4d',
  kind: 'reply',
  from: 'worker-api',
  session: 'home:argus:%5',
  body: '**Purpose**\n\nAll tests pass.',
);

const _notice = ArgusMessage(
  id: 'm-5e6f7a8b',
  kind: 'interaction',
  from: 'argus',
  child: 'worker-db',
  childSession: 'home:argus:%7',
  body: 'Input: {\n  "cmd": "rm -rf build"\n}',
);

Entry _entry(List<ArgusMessage> msgs) => Entry(
  id: 'u',
  kind: EntryKind.user,
  timestamp: '1970-01-01T00:00:00Z',
  text: '<argus-message raw',
  argusMessages: msgs,
);

Color _borderOf(WidgetTester tester, Finder f) {
  final box = tester.widget<Container>(f).decoration! as BoxDecoration;
  return (box.border! as Border).top.color;
}

/// A heading by its full words: name, verb, then the preview, or the session
/// and the ID when open.
Finder _heading(String words) => find.text(words, findRichText: true);

Future<void> _open(WidgetTester tester) async {
  await tester.tap(find.byKey(const ValueKey('argus-card')));
  await tester.pump();
}

void main() {
  testWidgets('one argus message folds to its heading and a preview', (
    tester,
  ) async {
    await _pump(tester, _entry(const [_reply]));
    expect(find.byKey(const ValueKey('argus-card')), findsOneWidget);
    expect(_heading('worker-api sent a reply  ·  Purpose'), findsOneWidget);
    expect(find.textContaining('All tests pass.'), findsNothing);
    expect(find.byIcon(Icons.expand_more), findsOneWidget);
    expect(find.text('You'), findsNothing);
    expect(find.byKey(const ValueKey('user-band')), findsNothing);
    expect(find.text('argus · 1 messages'), findsNothing);
  });

  testWidgets('a tap opens the session, the ID, and the body', (
    tester,
  ) async {
    await _pump(tester, _entry(const [_reply]));
    await _open(tester);
    expect(
      _heading('worker-api sent a reply home:argus:%5 m-1a2b3c4d'),
      findsOneWidget,
    );
    expect(find.textContaining('All tests pass.'), findsWidgets);
    expect(find.textContaining('**Purpose**'), findsNothing);
    expect(find.byIcon(Icons.expand_less), findsOneWidget);
    await _open(tester);
    expect(find.textContaining('All tests pass.'), findsNothing);
  });

  testWidgets('two messages show a count line and kind-colored borders', (
    tester,
  ) async {
    await _pump(tester, _entry(const [_reply, _notice]));
    expect(find.text('argus · 2 messages'), findsOneWidget);
    final frames = find.byWidgetPredicate(
      (w) =>
          w.key is ValueKey<String> &&
          (w.key! as ValueKey<String>).value.startsWith('argus-message:'),
    );
    expect(frames, findsNWidgets(2));
    expect(_borderOf(tester, frames.at(0)), ArgusTokens.fallback.accent);
    expect(_borderOf(tester, frames.at(1)), ArgusTokens.fallback.notice);
    expect(_heading('worker-db needs input  ·  Input: {'), findsOneWidget);
    // One fold mark for the card, on the first frame.
    expect(find.byIcon(Icons.expand_more), findsOneWidget);
    await _open(tester);
    expect(
      _heading('worker-db needs input home:argus:%7 m-5e6f7a8b'),
      findsOneWidget,
    );
    expect(find.textContaining('All tests pass.'), findsWidgets);
    expect(find.textContaining('"cmd"'), findsOneWidget);
  });

  testWidgets('an open notice body keeps its lines as plain monospace text', (
    tester,
  ) async {
    await _pump(tester, _entry(const [_notice]));
    await _open(tester);
    final body = tester.widget<Text>(find.textContaining('"cmd"'));
    expect(body.data, contains('\n  "cmd": "rm -rf build"\n'));
    expect(body.style?.fontFamily, monoFamily);
  });

  testWidgets('an entry without argus messages keeps the user band', (
    tester,
  ) async {
    await _pump(tester, _entry(const []));
    expect(find.byKey(const ValueKey('user-band')), findsOneWidget);
    expect(find.text('You'), findsOneWidget);
    expect(find.byKey(const ValueKey('argus-card')), findsNothing);
  });

  testWidgets('a long body shows in full when open, with no Show more', (
    tester,
  ) async {
    final long = List.generate(60, (i) => 'line $i').join('\n');
    await _pump(
      tester,
      _entry([ArgusMessage(id: 'm-1', kind: 'reply', from: 'w', body: long)]),
    );
    expect(find.text('Show more'), findsNothing);
    await _open(tester);
    expect(find.text('Show more'), findsNothing);
    expect(find.textContaining('line 59'), findsWidgets);
  });

  testWidgets('the preview skips lines without words and markdown marks', (
    tester,
  ) async {
    await _pump(
      tester,
      _entry(const [
        ArgusMessage(
          id: 'm-1',
          kind: 'task',
          from: 'owner',
          body: '---\n\n## Fix the `build` [step](https://x.y)\n\nmore',
        ),
      ]),
    );
    expect(
      _heading('owner sent a task  ·  Fix the build step'),
      findsOneWidget,
    );
    expect(find.byIcon(Icons.person), findsOneWidget);
  });

  testWidgets('the preview skips a code fence and strips list marks', (
    tester,
  ) async {
    await _pump(
      tester,
      _entry(const [
        ArgusMessage(
          id: 'm-1',
          kind: 'reply',
          from: 'w',
          body: '```go\n- [ ] ~~old~~ *new* item\n```',
        ),
      ]),
    );
    expect(_heading('w sent a reply  ·  old new item'), findsOneWidget);
  });

  testWidgets('a card that cannot open has no expanded state', (
    tester,
  ) async {
    await _pump(tester, _entry(const [_reply]), canToggle: false);
    final s = tester.widget<Semantics>(
      find
          .descendant(
            of: find.byKey(const ValueKey('argus-card')),
            matching: find.byType(Semantics),
          )
          .first,
    );
    expect(s.properties.button, isFalse);
    expect(s.properties.expanded, isNull);
  });

  testWidgets('an open card fits a phone-width screen', (tester) async {
    tester.view.physicalSize = const Size(361, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await _pump(
      tester,
      _entry(const [
        ArgusMessage(
          id: 'optimac:m-341fb0941680e931',
          kind: 'interaction',
          from: 'argus',
          child: 'fold-fixture-child-with-a-long-name',
          childSession: 'optimac:claude:f63dd739-1602-43e2-879a-a963a12e2d3a',
          body: 'Question: Which color?',
        ),
      ]),
    );
    await _open(tester);
    expect(tester.takeException(), isNull);
    expect(find.textContaining('needs input', findRichText: true), findsOne);
  });

  testWidgets('the fold mark sits at the right edge of a short heading', (
    tester,
  ) async {
    await _pump(
      tester,
      _entry(const [
        ArgusMessage(id: 'm-1', kind: 'reply', from: 'w', body: 'ok'),
      ]),
    );
    final frame = tester.getRect(
      find.byKey(const ValueKey('argus-message:m-1')),
    );
    final mark = tester.getRect(find.byIcon(Icons.expand_more));
    // The frame's right padding is 12, and its border is 1.
    expect(mark.right, moreOrLessEquals(frame.right - 13));
  });

  testWidgets('each kind names what the sender did', (tester) async {
    for (final (kind, verb) in [
      ('text', 'sent a message'),
      ('turn_ended', 'finished its turn'),
      ('interaction_ended', 'closed a prompt'),
      ('prompt_notice', 'sent a prompt_notice'),
    ]) {
      await _pump(
        tester,
        _entry([ArgusMessage(id: 'm-1', kind: kind, from: 'argus', body: 'x')]),
      );
      expect(_heading('argus $verb  ·  x'), findsOneWidget, reason: kind);
    }
  });
}
