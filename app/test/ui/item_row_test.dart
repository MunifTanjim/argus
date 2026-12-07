import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/ui/item_row.dart';
import 'package:argus/ui/theme.dart';
import 'package:argus/ui/timeline_tile.dart';
import 'package:argus/ui/tool_registry.dart';

Widget _wrap(Entry item) =>
    MaterialApp(home: Scaffold(body: ItemRow(item: item)));

const _bash = Entry(
    id: 'i', kind: EntryKind.tool, toolName: 'Bash', inputPreview: 'ls -la');

Widget _timeline(Entry item, {VoidCallback? onTap, double scale = 1}) =>
    MaterialApp(
      home: Scaffold(
        body: MediaQuery(
          data: MediaQueryData(textScaler: TextScaler.linear(scale)),
          child: ItemRow(
            item: item,
            agent: 'claude',
            timeline: const TimelineSlot(),
            onTap: onTap ?? () {},
          ),
        ),
      ),
    );

void main() {
  testWidgets('timeline: input sits on its own line under the name',
      (tester) async {
    await tester.pumpWidget(_timeline(_bash));
    expect(tester.getTopLeft(find.text('ls -la')).dy,
        greaterThanOrEqualTo(tester.getBottomLeft(find.text('Bash')).dy));
    expect(find.textContaining('›'), findsNothing);
  });

  testWidgets('timeline: a tap on the input opens the detail', (tester) async {
    var taps = 0;
    await tester.pumpWidget(_timeline(_bash, onTap: () => taps++));
    await tester.tap(find.text('ls -la'));
    expect(taps, 1);
  });

  testWidgets('timeline: the icon has the tool color at 16px', (tester) async {
    await tester.pumpWidget(_timeline(_bash));
    final t = tester.element(find.byType(ItemRow)).tokens;
    final icon = tester.widget<Icon>(find.byType(Icon));
    expect(icon.size, 16);
    expect(icon.color, categoryColor(toolMeta('claude', 'Bash')!.category, t));
  });

  testWidgets('timeline: an error makes the icon and name red', (tester) async {
    await tester.pumpWidget(_timeline(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'Bash',
        inputPreview: 'ls -la',
        resultIsError: true)));
    final t = tester.element(find.byType(ItemRow)).tokens;
    expect(tester.widget<Icon>(find.byType(Icon)).color, t.error);
    expect(tester.widget<Text>(find.text('Bash')).style?.color, t.error);
    expect(find.bySemanticsLabel(RegExp('Bash, error')), findsOneWidget);
  });

  testWidgets('the icon stays level with the name at 2x text', (tester) async {
    await tester.pumpWidget(_timeline(_bash, scale: 2));
    final icon = tester.getCenter(find.byType(Icon)).dy;
    final name = tester.getCenter(find.text('Bash')).dy;
    expect((icon - name).abs(), lessThanOrEqualTo(2));
  });

  testWidgets('the icon keeps its full size at small text', (tester) async {
    await tester.pumpWidget(_timeline(_bash, scale: 0.8));
    final box = find
        .ancestor(of: find.byType(Icon), matching: find.byType(SizedBox))
        .first;
    expect(tester.getSize(box).height, greaterThanOrEqualTo(16));
  });

  testWidgets('inline rows keep their chevron', (tester) async {
    await tester.pumpWidget(
        MaterialApp(home: Scaffold(body: ItemRow(item: _bash, onTap: () {}))));
    expect(find.textContaining('›'), findsOneWidget);
  });

  testWidgets('tool row shows name and input preview', (tester) async {
    await tester.pumpWidget(_wrap(const Entry(
        id: 'i', kind: EntryKind.tool, toolName: 'Bash', inputPreview: 'ls -la')));
    expect(find.text('Bash'), findsOneWidget);
    expect(find.textContaining('ls -la'), findsOneWidget);
  });

  testWidgets('skill row shows Skill label and identifier', (tester) async {
    await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.skill,
        toolName: 'Skill',
        inputPreview: 'superpowers:systematic-debugging')));
    expect(find.text('Skill'), findsOneWidget);
    expect(find.textContaining('superpowers:systematic-debugging'), findsOneWidget);
  });

  testWidgets('subagent row shows type and desc', (tester) async {
    await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.subagent,
        subagents: [Subagent(type: 'Explore', desc: 'find callers')])));
    expect(find.textContaining('Explore'), findsOneWidget);
    expect(find.textContaining('find callers'), findsOneWidget);
  });

  testWidgets('wait_agent row shows the op and target names', (tester) async {
    await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.subagent,
        toolName: 'wait_agent',
        subagents: [Subagent(id: 'a1', name: 'Volta'), Subagent(id: 'a2')])));
    expect(find.text('Wait Agent'), findsOneWidget);
    expect(find.textContaining('Volta, a2'), findsOneWidget);
  });

  testWidgets('text item renders nothing as a row', (tester) async {
    await tester.pumpWidget(
        _wrap(const Entry(id: 'i', kind: EntryKind.text, text: 'hello')));
    expect(find.text('hello'), findsNothing);
  });
}
