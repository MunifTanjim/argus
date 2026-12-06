import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/ui/tool_detail.dart';
import 'package:argus/ui/theme.dart';
import 'package:argus/ui/tool_detail_antigravity.dart';

Widget _wrap(Entry i) => MaterialApp(
    home: Scaffold(body: SingleChildScrollView(child: toolDetailBody(i, ArgusTokens.fallback))));

void main() {
  group('result helpers', () {
    test('agyResultBody strips leading timestamp lines', () {
      const r = 'Created At: x\nCompleted At: y\nreal payload\nmore';
      expect(agyResultBody(r), 'real payload\nmore');
    });

    test('agyResultBody leaves untimestamped bodies untouched', () {
      expect(agyResultBody('just text'), 'just text');
    });

    test('stripAgyReminder cuts at REMINDER:', () {
      expect(stripAgyReminder('status: ok\nREMINDER: do not poll'), 'status: ok');
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    test('stripAgyBoilerplate removes the appended instruction', () {
      const r =
          "Created file.\nIf relevant, proactively run terminal commands to execute this code for the USER. Don't ask for permission.";
      expect(stripAgyBoilerplate(r), 'Created file.');
    });

    test('formatBytes scales units', () {
      expect(formatBytes(512), '512B');
      expect(formatBytes(1536), '1.5k');
      expect(formatBytes(1572864), '1.5M');
    });

    // agy-legacy: agy 1.0.x run_command body.
    test('splitRunCommandResult splits at the tab-indented Output marker', () {
      const r = 'Created At: x\n\tExit Code: 0\n\tOutput:\n\thello\n\tworld';
      final body = agyResultBody(r);
      final s = splitRunCommandResult(body);
      expect(s.hasMarker, isTrue);
      expect(s.head.contains('Exit Code: 0'), isTrue);
      expect(s.output, 'hello\nworld');
    });

    test('splitRunCommandResult with no marker keeps whole body', () {
      final s = splitRunCommandResult('Task started in background.');
      expect(s.hasMarker, isFalse);
      expect(s.output, '');
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    test('grepRows formats JSON matches as file:line content', () {
      const body =
          '{"File":"a.dart","LineNumber":12,"LineContent":"  final x = 1;"}';
      expect(grepRows(body), ['a.dart:12 final x = 1;']);
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    test('listDirRows marks dirs and sizes files', () {
      const body =
          '{"name":"src","isDir":true}\n{"name":"main.dart","isDir":false,"sizeBytes":"2048"}';
      expect(listDirRows(body), ['src/', 'main.dart  2.0k']);
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    test('splitViewFileResult separates meta from numbered content', () {
      const r =
          'Created At: x\nFile Path: `a.go`\nTotal Lines: 2\nTotal Bytes: 20\nShowing lines 1 to 2\nThe following code has line numbers.\n1: package main\n2: func main() {}';
      final v = splitViewFileResult(r);
      expect(v.meta.contains('Total Lines: 2'), isTrue);
      expect(v.content, '1: package main\n2: func main() {}');
    });

    test('parseAgyAnswers maps A1/A2 to 0-based indices', () {
      expect(parseAgyAnswers('A1: yes\nA2: no'), {0: 'yes', 1: 'no'});
    });

    test('agyResultBody drops the step-execution error lead', () {
      const r =
          'Created At: x\nCompleted At: y\nEncountered error in step execution: file not found';
      expect(agyResultBody(r), 'file not found');
    });

    test('stripAgyReminder cuts background-task instructions', () {
      const r =
          'Tool is running as a background task with task id: c/task-6\nTask Description: Timer: 1m, Prompt: 60s timer finished\nTask logs are available at: file:///l/task-6.log\nYOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: wait or poll';
      expect(stripAgyReminder(r),
          'Tool is running as a background task with task id: c/task-6\nTask Description: Timer: 1m, Prompt: 60s timer finished\nTask logs are available at: file:///l/task-6.log');
    });

    test('splitRunCommandResult splits the 1.5 Command output marker', () {
      const r =
          'Created At: x\nCompleted At: y\nCommand exited with code 0.\n\nCommand output:\nhi\r\nthere\r\n';
      final s = splitRunCommandResult(agyResultBody(r));
      expect(s.hasMarker, isTrue);
      expect(s.head.contains('Command exited with code 0.'), isTrue);
      expect(s.output, 'hi\nthere');
    });

    test('splitReadFileResult separates the Showing lines header', () {
      const r =
          'Created At: x\nCompleted At: y\nShowing lines 1-2 of 2\n1: Hello from Antigravity!\n2: Line 2: updated';
      final v = splitReadFileResult(r);
      expect(v.meta, 'Showing lines 1-2 of 2');
      expect(v.content, '1: Hello from Antigravity!\n2: Line 2: updated');
    });

    test('parseAgyAnswers ignores the Duration line', () {
      expect(parseAgyAnswers('Duration: 4m15s\nA1: yes'), {0: 'yes'});
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    test('agyImageResult drops boilerplate and the Using prompt echo', () {
      const r =
          'Created At: x\nUsing prompt: a cat\nSaved to /tmp/cat.png\nDo not output the path of this image to show to the user since the user can already see it. However, you can embed this image in artifacts for the USER\'s review.';
      expect(agyImageResult(r), 'Saved to /tmp/cat.png');
    });
  });

  group('renderers', () {
    testWidgets('run_command shows cwd, command and split output',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'run_command',
        toolInput: '{"CommandLine":"go test ./...","Cwd":"/repo"}',
        result: 'Created At: x\n\tExit Code: 0\n\tOutput:\n\tok',
      )));
      expect(find.textContaining('go test ./...'), findsOneWidget);
      expect(find.textContaining('/repo'), findsOneWidget);
      expect(find.textContaining('ok'), findsWidgets);
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    testWidgets('write_to_file renders an all-additions diff', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'write_to_file',
        toolInput:
            '{"TargetFile":"a.txt","CodeContent":"line one\\nline two"}',
      )));
      expect(find.text('diff'), findsOneWidget); // diff box header
      expect(find.textContaining('a.txt'), findsOneWidget);
    });

    testWidgets('ask_question marks the chosen option', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'ask_question',
        toolInput:
            '{"questions":[{"question":"Pick one","is_multi_select":false,"options":["Alpha","Beta"]}]}',
        result: 'A1: Beta',
      )));
      expect(find.textContaining('◉ Beta'), findsOneWidget);
      expect(find.textContaining('○ Alpha'), findsOneWidget);
    });

    testWidgets('run_command renders the 1.5 result body', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'run_command',
        toolInput:
            '{"CommandLine":"echo hi","Cwd":"/repo","WaitMsBeforeAsync":5000,"NotificationTimeoutSeconds":60,"toolSummary":"Echo hi"}',
        result:
            'Created At: x\nCompleted At: y\nCommand exited with code 0.\n\nCommand output:\nhi\r\n',
      )));
      expect(find.textContaining('# /repo'), findsOneWidget);
      expect(find.textContaining('echo hi'), findsOneWidget);
      expect(find.textContaining('exited with code 0.', findRichText: true),
          findsOneWidget);
      expect(find.textContaining('\r', findRichText: true), findsNothing);
    });

    testWidgets('run_command background body drops the instructions',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'run_command',
        toolInput: '{"CommandLine":"sleep 100"}',
        result:
            'Created At: x\nTool is running as a background task with task id: c/task-6\nTask Description: sleep 100\nTask logs are available at: file:///l/task-6.log\nYOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: wait',
      )));
      expect(find.textContaining('task-6.log', findRichText: true),
          findsOneWidget);
      expect(find.textContaining('YOU MUST', findRichText: true), findsNothing);
    });

    testWidgets('read_file shows path, range, header and numbered lines',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'read_file',
        toolInput: '{"Path":"/a.go","StartLine":1,"EndLine":40}',
        result:
            'Created At: x\nCompleted At: y\nShowing lines 1-2 of 2\n1: Hello from Antigravity!\n2: Line 2: updated',
      )));
      expect(find.text('/a.go  (lines 1–40)'), findsOneWidget);
      expect(find.text('Showing lines 1-2 of 2'), findsOneWidget);
      expect(find.textContaining('Hello from Antigravity!', findRichText: true),
          findsWidgets);
    });

    testWidgets('read_file error shows the message under Error',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'read_file',
        toolInput: '{"Path":"/missing.go"}',
        result:
            'Created At: x\nCompleted At: y\nEncountered error in step execution: file does not exist',
        resultIsError: true,
      )));
      expect(find.text('Error'), findsOneWidget);
      expect(find.textContaining('file does not exist', findRichText: true),
          findsWidgets);
      expect(find.textContaining('Encountered error', findRichText: true),
          findsNothing);
    });

    testWidgets('write_file renders an all-additions diff and the result',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'write_file',
        toolInput: '{"Path":"/a.txt","Content":"hello\\n","Overwrite":true}',
        result: 'Created At: x\nCompleted At: y\nCreated file.',
      )));
      expect(find.text('diff'), findsOneWidget);
      expect(find.text('● /a.txt  (overwrite)'), findsOneWidget);
      expect(find.text('Created file.'), findsOneWidget);
    });

    testWidgets('edit_file renders a single edit as a diff', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'edit_file',
        toolInput:
            '{"Path":"/a.txt","Target":"Line 2: initial","Replacement":"Line 2: new","AllowMultiple":false}',
        result:
            'Created At: x\nCompleted At: y\nMade 1 replacement in /a.txt starting at line 2 (+1/-1 lines).',
      )));
      expect(find.text('diff'), findsOneWidget);
      expect(find.text('● /a.txt'), findsOneWidget);
      expect(find.textContaining('Made 1 replacement'), findsOneWidget);
    });

    testWidgets('edit_file renders each of several edits', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'edit_file',
        toolInput:
            '{"Path":"/a.txt","Edits":[{"Target":"a","Replacement":"b","AllowMultiple":false},{"Target":"c","Replacement":"d","AllowMultiple":true}]}',
      )));
      expect(find.text('diff'), findsNWidgets(2));
      expect(find.text('● /a.txt  (2 edits)'), findsOneWidget);
      expect(find.text('─── edit 1 ───'), findsOneWidget);
      expect(find.text('─── edit 2 (all occurrences) ───'), findsOneWidget);
    });

    testWidgets('update_steps renders the shared todo list', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'update_steps',
        toolInput:
            '{"steps":[{"title":"Run web search","status":"in_progress"},{"title":"Ask a question","status":"pending"},{"title":"Plan","status":"done"}]}',
        result: 'Created At: x\nCompleted At: y\nOK',
      )));
      expect(find.text('◐ Run web search'), findsOneWidget);
      expect(find.text('☐ Ask a question'), findsOneWidget);
      expect(find.text('☑ Plan'), findsOneWidget);
    });

    testWidgets('run_workflow shows description, script and output',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'run_workflow',
        toolInput:
            '{"Description":"Simple demo workflow","Script":"return {\\"message\\": \\"hi\\"}","WaitMsBeforeAsync":5000}',
        result:
            'Created At: x\nCompleted At: y\nWorkflow "Simple demo workflow" completed.\nOutput:\n{\'message\': \'hi\'}',
      )));
      expect(find.text('Simple demo workflow'), findsOneWidget);
      expect(find.textContaining('return', findRichText: true), findsWidgets);
      expect(find.textContaining('completed.', findRichText: true),
          findsOneWidget);
      expect(find.textContaining("{'message': 'hi'}", findRichText: true),
          findsWidgets);
    });

    testWidgets('define_subagent reads PascalCase keys', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'define_subagent',
        toolInput:
            '{"Name":"demo_echo","Description":"Echoes input","SystemPrompt":"Say hello."}',
      )));
      expect(find.text('demo_echo'), findsOneWidget);
      expect(find.text('Echoes input'), findsOneWidget);
      expect(find.textContaining('Say hello.', findRichText: true),
          findsWidgets);
      expect(find.textContaining('tools:'), findsNothing);
    });

    // agy-legacy: agy 1.0.x snake_case keys.
    testWidgets('define_subagent keeps legacy snake_case keys',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'define_subagent',
        toolInput:
            '{"name":"test_subagent","description":"d","system_prompt":"p","enable_write_tools":true,"enable_mcp_tools":false}',
      )));
      expect(find.text('test_subagent'), findsOneWidget);
      expect(find.text('tools: write'), findsOneWidget);
    });

    testWidgets('schedule accepts a numeric duration and drops instructions',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'schedule',
        toolInput: '{"DurationSeconds":60,"Prompt":"60s timer finished"}',
        result:
            'Created At: x\nTool is running as a background task with task id: c/task-6\nTask Description: Timer: 1m, Prompt: 60s timer finished\nTask logs are available at: file:///l/task-6.log\nYOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: wait',
      )));
      expect(find.text('Timer 60s'), findsOneWidget);
      expect(find.textContaining('YOU MUST', findRichText: true), findsNothing);
    });

    // agy-legacy: agy 1.0.x string DurationSeconds.
    testWidgets('schedule keeps a legacy string duration', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'schedule',
        toolInput:
            '{"DurationSeconds":"5","Prompt":"p","TimerCondition":"never"}',
      )));
      expect(find.text('Timer 5s  (condition: never)'), findsOneWidget);
    });

    testWidgets('ask_question reads answers after a Duration line',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'ask_question',
        toolInput:
            '{"questions":[{"question":"Pick one","is_multi_select":false,"options":["Alpha","Beta"]}]}',
        result: 'Created At: x\nCompleted At: y\nDuration: 4m15s\nA1: Beta',
      )));
      expect(find.textContaining('◉ Beta'), findsOneWidget);
      expect(find.textContaining('○ Alpha'), findsOneWidget);
      expect(find.text('answered after 4m15s'), findsOneWidget);
    });

    // agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
    testWidgets('grep_search renders header and matches', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'grep_search',
        toolInput: '{"Query":"foo","SearchPath":"lib","IsRegex":true}',
        result:
            'Created At: x\n{"File":"lib/a.dart","LineNumber":3,"LineContent":"foo()"}',
      )));
      expect(find.textContaining('"foo"', findRichText: true), findsWidgets);
      expect(find.textContaining('lib/a.dart:3 foo()', findRichText: true),
          findsWidgets);
    });

    testWidgets('schedule shows a cron daemon', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'schedule',
        toolInput:
            '{"CronExpression":"*/3 * * * *","IsDaemon":true,"Prompt":"[monitor] tick"}',
        result:
            'Created At: x\nTool is running as a background task with task id: c/task-6\nTask Description: Cron: */3 * * * *, Prompt: tick',
      )));
      expect(find.textContaining('*/3 * * * *', findRichText: true),
          findsWidgets);
      expect(find.textContaining('(daemon)', findRichText: true), findsOneWidget);
      expect(find.textContaining('Timer'), findsNothing);
    });

    testWidgets('swarm add shows member, brief and result fields',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'swarm',
        toolInput:
            '{"action":"add","name":"summarizer-2","brief":"Summarize SKILL.md in 1-2 sentences."}',
        result:
            'Created At: x\nCompleted At: y\n{"status":"added","name":"summarizer-2","model_display_name":"Gemini 4 Hydrogen (Low)","conversation_id":"52c8b1cd","open_board":"Run /swarm board.","note":"Add the rest of the workers, then end your turn."}',
      )));
      expect(find.textContaining('summarizer-2', findRichText: true),
          findsWidgets);
      expect(find.textContaining('Summarize SKILL.md', findRichText: true),
          findsOneWidget);
      expect(find.textContaining('Gemini 4 Hydrogen (Low)', findRichText: true),
          findsOneWidget);
      expect(find.textContaining('end your turn', findRichText: true),
          findsNothing);
    });

    testWidgets('post_message shows the text and board number',
        (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'post_message',
        toolInput: '{"text":"[done] Both demo files summarized."}',
        result: 'Created At: x\nCompleted At: y\n{"status":"posted","seq":6}',
      )));
      expect(find.text('# posted as #6'), findsOneWidget);
      expect(find.textContaining('Both demo files summarized',
          findRichText: true), findsOneWidget);
    });

    testWidgets('read_board lists messages', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'read_board',
        toolInput: '{"since":3}',
        result:
            'Created At: x\nCompleted At: y\n{"messages":[{"seq":4,"agent":"summarizer-1","text":"demo.txt holds a greeting.","time":"2026-12-05 23:04:21","request_id":"r"}],"head":4}',
      )));
      expect(find.text('# after #3'), findsOneWidget);
      expect(find.textContaining('#4 summarizer-1', findRichText: true),
          findsOneWidget);
      expect(find.textContaining('demo.txt holds a greeting',
          findRichText: true), findsOneWidget);
    });

    testWidgets('swarm_wait shows the cursor and result', (tester) async {
      await tester.pumpWidget(_wrap(const Entry(
        id: 'i',
        kind: EntryKind.tool,
        toolName: 'swarm_wait',
        toolInput: '{"since":3,"mentions_only":true}',
        result:
            'Created At: x\nCompleted At: y\nWaiting for a message that calls on you by name, or on @all posted after #3.',
      )));
      expect(find.text('# after #3, mentions only'), findsOneWidget);
      expect(find.textContaining('Waiting for a message', findRichText: true),
          findsOneWidget);
    });
  });
}
