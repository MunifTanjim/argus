import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/ui/item_row.dart';
import 'package:argus/ui/theme.dart';
import 'package:argus/ui/tool_detail.dart';

Widget _wrapDetail(Entry i) => MaterialApp(
    home: Scaffold(body: SingleChildScrollView(child: toolDetailBody(i, ArgusTokens.fallback))));

Widget _wrapRow(Entry i) =>
    MaterialApp(home: Scaffold(body: ItemRow(item: i)));

void main() {
  testWidgets('TaskCreate shows subject, active form and description',
      (tester) async {
    await tester.pumpWidget(_wrapDetail(const Entry(
      id: 'i',
      kind: EntryKind.tool,
      toolName: 'TaskCreate',
      toolInput:
          '{"subject":"Make reader seekable","description":"Add Seek method","activeForm":"Implementing seeking"}',
    )));
    expect(find.text('Make reader seekable'), findsOneWidget);
    expect(find.text('Implementing seeking'), findsOneWidget);
    expect(find.text('Add Seek method'), findsOneWidget);
  });

  testWidgets('Workflow shows the script, args and result', (tester) async {
    await tester.pumpWidget(_wrapDetail(Entry(
      id: 'i',
      kind: EntryKind.tool,
      toolName: 'Workflow',
      toolInput: jsonEncode({
        'script': "export const meta = { name: 'review' }\nawait agent('scan')",
        'args': {'pr': 7},
      }),
      result: 'all done',
    )));
    expect(find.textContaining('await agent', findRichText: true), findsOneWidget);
    expect(find.textContaining(r'\n', findRichText: true), findsNothing);
    expect(find.text('Args'), findsOneWidget);
    expect(find.textContaining('"pr": 7', findRichText: true), findsOneWidget);
    expect(find.textContaining('all done', findRichText: true), findsOneWidget);
  });

  testWidgets('Workflow by script path shows the path', (tester) async {
    await tester.pumpWidget(_wrapDetail(const Entry(
      id: 'i',
      kind: EntryKind.tool,
      toolName: 'Workflow',
      toolInput: '{"scriptPath":"/w/review.js"}',
    )));
    expect(find.text('/w/review.js'), findsOneWidget);
    expect(find.textContaining('scriptPath', findRichText: true), findsNothing);
  });

  testWidgets('TaskUpdate shows task id and changed fields', (tester) async {
    await tester.pumpWidget(_wrapDetail(const Entry(
      id: 'i',
      kind: EntryKind.tool,
      toolName: 'TaskUpdate',
      toolInput: '{"taskId":"5","status":"in_progress"}',
    )));
    expect(find.text('Task 5'), findsOneWidget);
    expect(find.textContaining('status', findRichText: true), findsWidgets);
    expect(find.textContaining('in_progress', findRichText: true), findsWidgets);
  });

  testWidgets('registry drives the row label and checklist icon for TaskCreate',
      (tester) async {
    await tester.pumpWidget(_wrapRow(const Entry(
      id: 'i',
      kind: EntryKind.tool,
      toolName: 'TaskCreate',
      inputPreview: 'Make reader seekable',
    )));
    expect(find.text('Task Create'), findsOneWidget);
    expect(find.byIcon(Icons.checklist), findsOneWidget);
  });

  testWidgets('built-in Bash still renders via the switch', (tester) async {
    await tester.pumpWidget(_wrapDetail(const Entry(
      id: 'i',
      kind: EntryKind.tool,
      toolName: 'Bash',
      toolInput: '{"command":"ls -la","description":"list"}',
      result: 'total 0',
    )));
    expect(find.textContaining('ls -la'), findsOneWidget);
    expect(find.textContaining('total 0'), findsOneWidget);
  });
}
