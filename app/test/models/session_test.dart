import 'dart:convert';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/enums.dart';
import 'package:argus/models/session.dart';
import 'package:argus/models/registry_event.dart';

const _sessionJson = '''
{
  "id":"macbook:%3","agent":"claude","status":"awaiting_input","source":"discovered",
  "tmux":{"server":"default","pane_id":"%3","session_name":"argus","window_index":0,"current_path":"/home/u/argus"},
  "repo":"argus",
  "branch":"feat/session-git-branch",
  "summary":{"model_name":"Opus 4.8","model_color":"#d3869b","has_context":true,"context_pct":42.5,"tokens":12300,"task":"fix bug","last_activity":"2026-06-20T10:00:00Z"},
  "interaction":{"kind":"permission","tool_name":"bash","tool_input":"go test ./..."},
  "node_id":"macbook","node_label":"MacBook"
}
''';

void main() {
  test('parses a full session', () {
    final s = Session.fromJson(jsonDecode(_sessionJson));
    expect(s.id, 'macbook:%3');
    expect(s.status, SessionStatus.awaitingInput);
    expect(s.repo, 'argus');
    expect(s.branch, 'feat/session-git-branch');
    expect(s.tmux.paneId, '%3');
    expect(s.tmux.server, TmuxServerKind.default_);
    expect(s.summary!.contextPct, 42.5);
    expect(s.summary!.tokens, 12300);
    expect(s.interaction!.kind, InteractionKind.permission);
    expect(s.interaction!.toolName, 'bash');
    expect(s.nodeLabel, 'MacBook');
    expect(s.offline, isFalse);
  });

  test('outwardId is the agent-facing id, else the session id', () {
    final m = jsonDecode(_sessionJson) as Map<String, dynamic>;
    expect(Session.fromJson(m).outwardId, 'macbook:%3');
    expect(
      Session.fromJson({...m, 'agent_session_id': 'abc'}).outwardId,
      'claude:abc',
    );
  });

  test('parses a minimal session (omitted optionals)', () {
    final s = Session.fromJson(jsonDecode(
        '{"id":"x:%1","agent":"claude","status":"idle","source":"hooked","tmux":{"server":"argus","pane_id":"%1","session_name":"s","window_index":1,"current_path":"/p"}}'));
    expect(s.summary, isNull);
    expect(s.interaction, isNull);
    expect(s.repo, isNull);
    expect(s.branch, isNull);
    expect(s.tmux.server, TmuxServerKind.argus);
  });

  test('parses an AskUserQuestion interaction with options', () {
    final s = Session.fromJson(jsonDecode(
        '{"id":"x:%1","agent":"t","status":"awaiting_input","source":"hooked","tmux":{"server":"default","pane_id":"%1","session_name":"s","window_index":0,"current_path":"/p"},"interaction":{"kind":"question","questions":[{"header":"DB","question":"Which db?","options":["pg","sqlite"],"option_descriptions":["relational","embedded"]}]}}'));
    final q = s.interaction!.questions.single;
    expect(q.header, 'DB');
    expect(q.options, ['pg', 'sqlite']);
    expect(q.optionDescriptions, ['relational', 'embedded']);
    expect(q.multiSelect, isFalse);
  });

  test('parses server status_label', () {
    final s = Session.fromJson({
      'id': 's1', 'agent': 'claude', 'status': 'working', 'source': 'hooked',
      'status_label': 'working',
      'tmux': {'server': 'default', 'pane_id': '%1'},
    });
    expect(s.statusLabel, 'working');
  });

  test('parses a registry event', () {
    final e = RegistryEvent.fromJson(
        jsonDecode('{"type":"updated","session":$_sessionJson}'));
    expect(e.type, RegistryEventType.updated);
    expect(e.session.id, 'macbook:%3');
  });

  test('parses vscode frontend and is not controllable', () {
    final s = Session.fromJson({
      'id': 'claude:vs1',
      'tmux': {'pane_id': ''},
      'status': 'idle',
      'source': 'hooked',
      'frontend': 'vscode',
    });
    expect(s.frontend, FrontendKind.vscode);
    expect(s.controllable, isFalse);
  });

  Session withRepoName({String? repo, String? name}) => Session.fromJson({
        'id': 's1',
        'agent': 'claude',
        'status': 'idle',
        'source': 'discovered',
        'tmux': {'server': 'default', 'pane_id': '%1'},
        if (repo != null) 'repo': repo,
        if (name != null) 'name': name,
      });

  test('displayName surfaces the session name beside a repo title', () {
    expect(withRepoName(repo: 'argus', name: 'auth').displayName, 'auth');
  });

  test('displayName is null when it would duplicate the title', () {
    // No repo: the name is already displayTitle.
    expect(withRepoName(name: 'auth').displayName, isNull);
    // Name equals repo: nothing to add.
    expect(withRepoName(repo: 'argus', name: 'argus').displayName, isNull);
    // No name at all.
    expect(withRepoName(repo: 'argus').displayName, isNull);
  });

  test('tmux session is controllable', () {
    final s = Session.fromJson({
      'id': 's1',
      'tmux': {'pane_id': '%3'},
      'status': 'idle',
      'source': 'discovered',
      'frontend': 'tmux',
    });
    expect(s.frontend, FrontendKind.tmux);
    expect(s.controllable, isTrue);
  });

  test('rex session is controllable', () {
    final s = Session.fromJson({
      'id': 'rex-argus:block:1',
      'tmux': {'server': 'rex-argus', 'pane_id': 'block:1'},
      'status': 'idle',
      'source': 'discovered',
      'frontend': 'rex',
    });
    expect(s.frontend, FrontendKind.rex);
    expect(s.tmux.server, TmuxServerKind.rexArgus);
    expect(s.controllable, isTrue);
  });

  // input_mode is the single "can argus send a prompt" signal, mirroring the
  // backend session.AcceptsInput(). omitempty means a missing key is InputNone.
  Session oc({String status = 'idle', Map<String, dynamic>? interaction}) =>
      Session.fromJson({
        'id': 'oc1',
        'agent': 'opencode',
        'status': status,
        'source': 'hooked',
        'tmux': {'pane_id': ''},
        'frontend': 'external',
        'input_mode': 'api',
        if (interaction != null) 'interaction': interaction,
      });

  test('parses input_mode api: accepts input, not controllable', () {
    final s = oc();
    expect(s.inputMode, InputMode.api);
    expect(s.acceptsInput, isTrue);
    expect(s.controllable, isFalse);
  });

  test('missing input_mode is InputMode.none and rejects input', () {
    final s = Session.fromJson({
      'id': 's1',
      'agent': 'claude',
      'status': 'idle',
      'source': 'hooked',
      'tmux': {'pane_id': ''},
      'frontend': 'vscode',
    });
    expect(s.inputMode, InputMode.none);
    expect(s.acceptsInput, isFalse);
  });

  test('input_mode pane accepts input', () {
    final s = Session.fromJson({
      'id': 's1',
      'agent': 'claude',
      'status': 'idle',
      'source': 'hooked',
      'tmux': {'pane_id': '%1'},
      'frontend': 'tmux',
      'input_mode': 'pane',
    });
    expect(s.inputMode, InputMode.pane);
    expect(s.acceptsInput, isTrue);
  });

  test('canKill: tmux session (controllable) can always be killed', () {
    final s = Session.fromJson({
      'id': 's1',
      'agent': 'claude',
      'status': 'working',
      'source': 'hooked',
      'tmux': {'pane_id': '%1'},
      'frontend': 'tmux',
      'input_mode': 'pane',
    });
    expect(s.canKill, isTrue);
  });

  test('canKill: idle opencode session can be torn down', () {
    expect(oc().canKill, isTrue);
    expect(
        oc(status: 'awaiting_input', interaction: {'kind': 'idle'}).canKill,
        isTrue);
  });

  test('canKill: working opencode session can be torn down (unconditional)', () {
    expect(oc(status: 'working').canKill, isTrue);
  });

  test('canKill: opencode awaiting a permission can be torn down', () {
    final s = oc(
        status: 'awaiting_input',
        interaction: {'kind': 'permission', 'tool_name': 'bash'});
    expect(s.canKill, isTrue);
  });

  test('can_open_terminal: true for a paneless opencode session', () {
    final s = Session.fromJson({
      'id': 'oc1',
      'agent': 'opencode',
      'status': 'idle',
      'source': 'hooked',
      'tmux': {'pane_id': ''},
      'frontend': 'external',
      'input_mode': 'api',
      'can_open_terminal': true,
    });
    expect(s.controllable, isFalse);
    expect(s.canOpenTerminal, isTrue);
  });

  test('can_open_terminal defaults to false when omitted', () {
    expect(oc().canOpenTerminal, isFalse);
  });

  test('can_attach_image: true is read', () {
    final s = Session.fromJson({
      'id': 'n:%1',
      'agent': 'claude',
      'status': 'idle',
      'source': 'hooked',
      'tmux': {'pane_id': '%1'},
      'can_attach_image': true,
    });
    expect(s.canAttachImage, isTrue);
  });

  test('can_attach_image defaults to false when omitted', () {
    expect(oc().canAttachImage, isFalse);
  });
}
