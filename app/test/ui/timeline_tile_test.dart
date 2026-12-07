import 'package:argus/ui/theme.dart';
import 'package:argus/ui/timeline_tile.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

Widget _tile(TimelineSlot slot, {VoidCallback? onTap}) => MaterialApp(
  home: Scaffold(
    body: TimelineTile(
      slot: slot,
      onTap: onTap,
      icon: const Icon(Icons.terminal, size: 16),
      child: const Text('Bash'),
    ),
  ),
);

final _above = find.byKey(const Key('rail-above'));
final _below = find.byKey(const Key('rail-below'));

void main() {
  testWidgets('a middle tile draws the line above and below', (tester) async {
    await tester.pumpWidget(_tile(const TimelineSlot()));
    expect(_above, findsOneWidget);
    expect(_below, findsOneWidget);
  });

  testWidgets('the first tile has no line above, the last none below', (
    tester,
  ) async {
    await tester.pumpWidget(_tile(const TimelineSlot(first: true)));
    expect(_above, findsNothing);
    expect(_below, findsOneWidget);

    await tester.pumpWidget(_tile(const TimelineSlot(last: true)));
    expect(_above, findsOneWidget);
    expect(_below, findsNothing);
  });

  testWidgets('a lone tile draws no line', (tester) async {
    await tester.pumpWidget(_tile(const TimelineSlot(first: true, last: true)));
    expect(_above, findsNothing);
    expect(_below, findsNothing);
  });

  testWidgets('a one-line tile is as tall as a two-line tile', (tester) async {
    await tester.pumpWidget(const MaterialApp(
      home: Scaffold(
        body: Column(
          children: [
            TimelineTile(
              key: Key('one'),
              slot: TimelineSlot(),
              icon: Icon(Icons.lightbulb, size: 16),
              child: Text('Thinking', style: activityMono),
            ),
            TimelineTile(
              key: Key('two'),
              slot: TimelineSlot(),
              icon: Icon(Icons.terminal, size: 16),
              subtitle: 'ls -la',
              child: Text('Bash', style: activityMono),
            ),
          ],
        ),
      ),
    ));
    expect(
      tester.getSize(find.byKey(const Key('one'))).height,
      tester.getSize(find.byKey(const Key('two'))).height,
    );
  });

  testWidgets('a tap anywhere on the tile calls onTap', (tester) async {
    var taps = 0;
    await tester.pumpWidget(_tile(const TimelineSlot(), onTap: () => taps++));
    await tester.tap(find.byIcon(Icons.terminal));
    await tester.tap(find.text('Bash'));
    expect(taps, 2);
  });
}
