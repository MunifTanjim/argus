import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/core/result.dart';
import 'package:argus/data/session_repository.dart';
import 'package:argus/models/session.dart';
import 'package:argus/state/respond_params.dart';
import 'package:argus/ui/interaction_panel.dart';
import 'package:argus/ui/theme.dart';
import '../support/fake_session_repository.dart';

class _RecordingControl extends FakeSessionRepository {
  final respondCalls = <Map<String, dynamic>>[];
  @override
  Future<Result<void>> respond(Map<String, dynamic> params) async {
    respondCalls.add(params);
    return const Result.ok(null);
  }
}

Session _session(Map<String, dynamic> interaction,
        {String agent = 'claude', bool canOpenTerminal = false}) =>
    Session.fromJson(jsonDecode(jsonEncode({
      'id': 'mac:%1',
      'agent': agent,
      'can_open_terminal': canOpenTerminal,
      'status': 'awaiting',
      'source': 'hooked',
      'tmux': {
        'server': 'argus',
        'pane_id': '%1',
        'session_name': 's',
        'window_index': 0,
        'current_path': '/p',
      },
      'interaction': interaction,
    })) as Map<String, dynamic>);

Future<void> _pumpPanel(
    WidgetTester tester, Session s, SessionRepository c) async {
  await tester.pumpWidget(ProviderScope(
    overrides: [sessionRepositoryProvider.overrideWithValue(c)],
    child: MaterialApp(
        home: Scaffold(
            body: SizedBox(height: 600, child: InteractionPanel(session: s)))),
  ));
  await tester.pump();
}

void main() {
  group('question layout', () {
    Map<String, dynamic> q(String text) => {
          'question': text,
          'options': ['A', 'B'],
        };

    testWidgets('a question sits on the panel, not in a card', (tester) async {
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'questions': [q('Which one?')],
          }),
          _RecordingControl());
      expect(find.text('Which one?'), findsOneWidget);
      expect(find.byType(Card), findsNothing);
      expect(find.byType(Divider), findsNothing);
    });

    testWidgets('the question header is flat: an outline and no fill',
        (tester) async {
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'questions': [
              {...q('Which one?'), 'header': 'Approach'},
            ],
          }),
          _RecordingControl());
      // A Chip paints a surface-colored Material under its label, which
      // shows as a box on the composer's canvas.
      expect(find.byType(Chip), findsNothing);
      final box = tester.widget<Container>(find.ancestor(
          of: find.text('Approach'), matching: find.byType(Container)).first);
      final d = box.decoration! as BoxDecoration;
      expect(d.color, isNull);
      expect((d.border! as Border).top.color, ArgusTokens.fallback.line);
    });

    testWidgets('a line separates two questions', (tester) async {
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'questions': [q('First?'), q('Second?')],
          }),
          _RecordingControl());
      expect(find.byType(Card), findsNothing);
      final line = find.byType(Divider);
      expect(line, findsOneWidget);
      expect(tester.getTopLeft(line).dy,
          greaterThan(tester.getTopLeft(find.text('First?')).dy));
      expect(tester.getTopLeft(line).dy,
          lessThan(tester.getTopLeft(find.text('Second?')).dy));
    });
  });

  testWidgets('permission allow sends option_value allow', (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(
        tester, _session({'kind': 'permission', 'tool_name': 'Bash'}), c);
    await tester.tap(find.text('Allow'));
    await tester.pumpAndSettle();
    expect(c.respondCalls.single['option_value'], 'allow');
    expect(c.respondCalls.single['kind'], 'permission');
  });

  testWidgets('permission heading uses the tool display name',
      (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(
        tester,
        _session({'kind': 'permission', 'tool_name': 'exec_command'},
            agent: 'codex'),
        c);
    expect(find.text('Permission requested · Exec Command'), findsOneWidget);
  });

  group('model switch question', () {
    final ix = {
      'kind': 'permission',
      'title': 'Switch model?',
      'message': 'This conversation is cached for the current model. '
          'Switching to **Opus 5.5** means the full history gets re-read.',
      'request_id': 'r9',
      'options': [
        {'label': 'Yes, switch to Opus 5.5', 'value': 'allow'},
        {'label': 'No, go back', 'value': 'deny'},
      ],
    };

    testWidgets('shows its own heading, message and both choices',
        (tester) async {
      await _pumpPanel(tester, _session(ix), _RecordingControl());
      expect(find.text('Switch model?'), findsOneWidget);
      expect(find.text('Permission requested'), findsNothing);
      expect(find.textContaining('cached for the current model'),
          findsOneWidget);
      expect(find.text('Yes, switch to Opus 5.5'), findsOneWidget);
      expect(find.text('No, go back'), findsOneWidget);
    });

    testWidgets('yes sends allow in one tap', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, _session(ix), c);
      await tester.tap(find.text('Yes, switch to Opus 5.5'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single['option_value'], 'allow');
      expect(c.respondCalls.single['request_id'], 'r9');
    });

    testWidgets('no sends deny in one tap, with no reason box first',
        (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, _session(ix), c);
      await tester.tap(find.text('No, go back'));
      await tester.pumpAndSettle();
      expect(find.byType(TextField), findsNothing);
      expect(c.respondCalls.single['option_value'], 'deny');
      expect(c.respondCalls.single['request_id'], 'r9');
    });
  });

  testWidgets('permission renders formatted tool detail, not raw JSON',
      (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(
        tester,
        _session({
          'kind': 'permission',
          'tool_name': 'Bash',
          'tool_input': '{"command":"ls -la","description":"list files"}',
        }),
        c);
    await tester.pump();
    // The per-tool renderer formats the command as a bash code block instead of
    // dumping the JSON.
    expect(find.textContaining('ls -la'), findsOneWidget);
    expect(find.textContaining('list files'), findsOneWidget);
    expect(find.textContaining('"command"'), findsNothing);
  });

  testWidgets('permission deny reveals reason and sends option_value deny',
      (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(
        tester, _session({'kind': 'permission', 'tool_name': 'Bash'}), c);
    await tester.tap(find.text('Deny'));
    await tester.pump();
    await tester.enterText(find.byType(TextField), 'too risky');
    await tester.tap(find.text('Send'));
    await tester.pumpAndSettle();
    expect(c.respondCalls.single['option_value'], 'deny');
    expect(c.respondCalls.single['reason'], 'too risky');
  });

  testWidgets('plan approve sends option_value allow with kind plan',
      (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(tester, _session({'kind': 'plan', 'plan': '# Plan'}), c);
    await tester.tap(find.text('Allow'));
    await tester.pumpAndSettle();
    expect(c.respondCalls.single['kind'], 'plan');
    expect(c.respondCalls.single['option_value'], 'allow');
  });

  testWidgets('long plan scrolls without overflow', (tester) async {
    final c = _RecordingControl();
    final longPlan = List.generate(200, (i) => 'Step $i: do the thing').join('\n\n');
    await _pumpPanel(tester, _session({'kind': 'plan', 'plan': longPlan}), c);
    await tester.pumpAndSettle();
    // No RenderFlex overflow exception, the detail is scrollable, and the
    // action button stays rendered (pinned below the scroll area).
    expect(tester.takeException(), isNull);
    expect(find.byType(SingleChildScrollView), findsOneWidget);
    expect(find.text('Allow'), findsOneWidget);
  });

  testWidgets('permission renders server option buttons', (tester) async {
    final c = _RecordingControl();
    final s = _session({
      'kind': 'permission',
      'tool_name': 'Bash',
      'options': [
        {'label': 'Allow', 'value': 'allow'},
        {'label': 'Deny', 'value': 'deny', 'reject': true},
      ],
    });
    await _pumpPanel(tester, s, c);
    expect(find.text('Allow'), findsOneWidget);
    expect(find.text('Deny'), findsOneWidget);
    await tester.tap(find.text('Allow'));
    await tester.pumpAndSettle();
    expect(c.respondCalls.single['option_value'], 'allow');
    expect(c.respondCalls.single['kind'], 'permission');
  });

  testWidgets('a decision stays inline after it is sent', (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(
        tester, _session({'kind': 'permission', 'tool_name': 'Bash'}), c);
    await tester.tap(find.text('Allow'));
    await tester.pumpAndSettle();
    expect(c.respondCalls, hasLength(1));
    expect(find.byType(InteractionPanel), findsOneWidget); // no route was popped
  });

  testWidgets('permission deny with blank reason omits reason key',
      (tester) async {
    final c = _RecordingControl();
    await _pumpPanel(
        tester, _session({'kind': 'permission', 'tool_name': 'Bash'}), c);
    await tester.tap(find.text('Deny'));
    await tester.pump();
    // leave the reason TextField empty
    await tester.tap(find.text('Send'));
    await tester.pumpAndSettle();
    expect(c.respondCalls.single['option_value'], 'deny');
    expect(c.respondCalls.single.containsKey('reason'), isFalse);
  });

  group('question', () {
    Session questionSession({bool multi = false}) => _session({
          'kind': 'question',
          'questions': [
            {
              'question': 'Pick one',
              'multi_select': multi,
              'options': ['A', 'B'],
            }
          ],
        });

    Session notesSession() => _session({
          'kind': 'question',
          'questions': [
            {
              'question': 'Pick a size',
              'allow_notes': true,
              'options': ['Small', 'Large', 'None of the above'],
            }
          ],
        });

    testWidgets('allow_notes hides type-your-own and sends a note',
        (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, notesSession(), c);
      expect(find.text(otherLabel), findsNothing);
      await tester.tap(find.text('Large'));
      await tester.pump();
      await tester.tap(find.text('Add note'));
      await tester.pump();
      await tester.enterText(
          find.widgetWithText(TextField, 'Note'), 'extra large');
      await tester.pump();
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single['answers'], {'Pick a size': 'Large'});
      expect(c.respondCalls.single['notes'], {'Pick a size': 'extra large'});
    });

    testWidgets('allow_notes question shows no custom answer field',
        (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, notesSession(), c);
      expect(find.widgetWithText(TextField, 'Your answer'), findsNothing);
    });

    testWidgets('clearing the note removes it', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, notesSession(), c);
      await tester.tap(find.text('Small'));
      await tester.tap(find.text('Add note'));
      await tester.pump();
      await tester.enterText(find.widgetWithText(TextField, 'Note'), 'x');
      await tester.tap(find.byTooltip('Remove note'));
      await tester.pump();
      expect(find.widgetWithText(TextField, 'Note'), findsNothing);
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single.containsKey('notes'), isFalse);
    });

    testWidgets('questions without allow_notes show no note button',
        (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, questionSession(), c);
      expect(find.text('Add note'), findsNothing);
      expect(find.text(otherLabel), findsOneWidget);
    });

    testWidgets('cancel_interrupts questions offer interrupt instead of chat', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, questionSession(), c);
      expect(find.text('Chat about this'), findsOneWidget);
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'cancel_interrupts': true,
            'questions': [
              {
                'question': 'Pick one',
                'options': ['A', 'B'],
                'allow_notes': true,
              }
            ],
          }),
          c);
      expect(find.text('Chat about this'), findsNothing);
      await tester.tap(find.text('Interrupt'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single, {
        'session_id': 'mac:%1',
        'kind': 'question',
        'question_action': 'cancel',
      });
    });

    testWidgets('allow_unanswered submits after confirmation', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'allow_unanswered': true,
            'questions': [
              {
                'question': 'Pick one',
                'options': ['A', 'B'],
              }
            ],
          }),
          c);
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(find.text('Submit with unanswered questions?'), findsOneWidget);
      expect(find.text('1 unanswered question'), findsOneWidget);
      await tester.tap(find.text('Go back'));
      await tester.pumpAndSettle();
      expect(c.respondCalls, isEmpty);
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Proceed'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single, {
        'session_id': 'mac:%1',
        'kind': 'question',
        'behavior': 'allow',
      });
    });

    testWidgets('responds echo the request_id', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'request_id': '7',
            'cancel_interrupts': true,
            'questions': [
              {
                'question': 'Pick one',
                'options': ['A', 'B'],
              }
            ],
          }),
          c);
      await tester.tap(find.text('A'));
      await tester.pump();
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single['request_id'], '7');
    });

    testWidgets('partial answers submit without confirmation unless allowed',
        (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'questions': [
              {
                'question': 'Pick one',
                'options': ['A', 'B'],
              },
              {
                'question': 'Pick two',
                'options': ['C', 'D'],
              }
            ],
          }),
          c);
      await tester.tap(find.text('A'));
      await tester.pump();
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(find.text('Submit with unanswered questions?'), findsNothing);
      expect(c.respondCalls.single['answers'], {'Pick one': 'A'});
    });

    testWidgets('single-select submits chosen label', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, questionSession(), c);
      await tester.tap(find.text('B'));
      await tester.pump();
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single['answers'], {'Pick one': 'B'});
    });

    testWidgets('submit disabled until an answer exists', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, questionSession(), c);
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(c.respondCalls, isEmpty);
    });

    testWidgets('multi-select collects toggled labels', (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(tester, questionSession(multi: true), c);
      await tester.tap(find.text('A'));
      await tester.tap(find.text('B'));
      await tester.pump();
      await tester.tap(find.text('Submit'));
      await tester.pumpAndSettle();
      expect(c.respondCalls.single['answers'], {
        'Pick one': ['A', 'B']
      });
    });

    testWidgets('single-select renders descriptions and previews',
        (tester) async {
      final c = _RecordingControl();
      await _pumpPanel(
          tester,
          _session({
            'kind': 'question',
            'questions': [
              {
                'question': 'Pick one',
                'options': ['A', 'B'],
                'option_descriptions': ['does A', 'does B'],
                'option_previews': ['preview-alpha', 'preview-bravo'],
              }
            ],
          }),
          c);
      expect(find.text('does A'), findsOneWidget);
      expect(find.text('does B'), findsOneWidget);
      expect(find.textContaining('preview-alpha'), findsOneWidget);
      expect(find.textContaining('preview-bravo'), findsOneWidget);
    });
  });

  group('terminal dialog card', () {
    final ix = {
      'kind': 'terminal',
      'title': 'Switch model?',
      'message': 'Claude Code is waiting for an answer in its terminal.',
    };

    testWidgets('the terminal card shows its title, message, and Live Screen button',
        (tester) async {
      await _pumpPanel(tester, _session(ix, canOpenTerminal: true), _RecordingControl());
      expect(find.text('Switch model?'), findsOneWidget);
      expect(find.text('Claude Code is waiting for an answer in its terminal.'),
          findsOneWidget);
      expect(find.text('Open Live Screen'), findsOneWidget);
    });

    testWidgets('the terminal card has no button when the terminal cannot open',
        (tester) async {
      await _pumpPanel(tester, _session(ix), _RecordingControl());
      expect(find.text('Switch model?'), findsOneWidget);
      expect(find.text('Open Live Screen'), findsNothing);
    });
  });
}
