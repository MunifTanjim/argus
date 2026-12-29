import 'package:argus/state/draft_images.dart';
import 'package:argus/state/image_attach.dart';
import 'package:argus/ui/image_pill.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import '../support/tiny_png.dart';

DraftImage _img(int n, DraftImageState st) =>
    DraftImage(n: n, bytes: tinyPng, state: st, error: st == DraftImageState.failed ? 'offline' : null);

Future<AttachTextController> _pump(
  WidgetTester t,
  String text,
  Map<int, DraftImage> images, {
  void Function(int)? onPillTap,
  TextRange composing = TextRange.empty,
  int? cursor,
}) async {
  final c = AttachTextController(images: () => images, onPillTap: onPillTap ?? (_) {})
    ..value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: cursor ?? text.length),
      composing: composing,
    );
  addTearDown(c.dispose);
  await t.pumpWidget(
    MaterialApp(
      home: Scaffold(body: TextField(controller: c, autofocus: true)),
    ),
  );
  await t.pump();
  return c;
}

InlineSpan _span(WidgetTester t, AttachTextController c) => c.buildTextSpan(
  context: t.element(find.byType(TextField)),
  withComposing: true,
);

void main() {
  final a = imageChar(1);

  testWidgets('the span is built again only when its inputs change',
      (t) async {
    var images = {1: _img(1, DraftImageState.uploading)};
    final c = AttachTextController(images: () => images, onPillTap: (_) {})
      ..text = 'a${imageChar(1)}';
    addTearDown(c.dispose);
    await t.pumpWidget(MaterialApp(home: Scaffold(body: TextField(controller: c))));
    final first = _span(t, c);
    expect(identical(_span(t, c), first), isTrue);
    images = {1: _img(1, DraftImageState.ready)};
    expect(identical(_span(t, c), first), isFalse);
  });

  testWidgets('a pill is one character', (t) async {
    final c = await _pump(t, 'a${a}b', {1: _img(1, DraftImageState.ready)});
    expect(_span(t, c).toPlainText().length, 3);
    expect(find.byType(ImagePill), findsOneWidget);
  });

  testWidgets('composing next to a pill keeps the length', (t) async {
    final c = await _pump(
      t,
      'a${a}bc',
      {1: _img(1, DraftImageState.ready)},
      composing: const TextRange(start: 2, end: 4),
    );
    expect(_span(t, c).toPlainText().length, 4);
    expect(t.takeException(), isNull);
  });

  testWidgets('an unknown image char still takes one character', (t) async {
    final c = await _pump(t, 'a${imageChar(5)}b', const {});
    expect(_span(t, c).toPlainText().length, 3);
    expect(find.byType(ImagePill), findsNothing);
  });

  testWidgets('backspace after a pill removes it', (t) async {
    final c = await _pump(
      t,
      'a${a}b',
      {1: _img(1, DraftImageState.ready)},
      cursor: 2,
    );
    await t.sendKeyEvent(LogicalKeyboardKey.backspace);
    await t.pump();
    expect(c.text, 'ab');
  });

  testWidgets('an uploading pill shows a spinner', (t) async {
    await _pump(t, a, {1: _img(1, DraftImageState.uploading)});
    expect(
      find.descendant(
        of: find.byType(ImagePill),
        matching: find.byType(CircularProgressIndicator),
      ),
      findsOneWidget,
    );
  });

  testWidgets('a failed pill shows ✗ and reports a tap', (t) async {
    final taps = <int>[];
    await _pump(
      t,
      'x$a',
      {1: _img(1, DraftImageState.failed)},
      onPillTap: taps.add,
    );
    expect(
      find.descendant(
        of: find.byType(ImagePill),
        matching: find.byIcon(Icons.close),
      ),
      findsOneWidget,
    );
    await t.tap(find.byType(ImagePill));
    expect(taps, [1]);
  });
}
