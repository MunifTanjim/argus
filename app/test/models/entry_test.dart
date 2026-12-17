import 'dart:convert';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/entry.dart';

const _aiEntries = '''
[{"id":"i0","kind":"thinking","text":"hmm","signature":true},
 {"id":"i1","kind":"tool","toolName":"Bash","toolId":"t1","inputPreview":"ls -la","result":"ok"},
 {"id":"i2","kind":"text","text":"done"},
 {"id":"1.end","kind":"turn_end","timestamp":"2026-06-21T00:00:00Z","modelName":"Opus 4.8","modelColor":"#d3869b",
  "thinking":1,"toolCount":1,
  "usage":{"input":100,"output":20,"cacheRead":30,"cacheCreation":5},
  "stopReason":"end_turn","durationMs":1234,
  "hasContext":true,"contextPct":42.5,"contextFirstPct":40,"contextDeltaTokens":12}]''';

const _userChunk = '{"id":"u1","kind":"user","text":"hello there"}';
const _sysChunk =
    '{"id":"s1","kind":"system","summary":"compacted","detail":"freed 10k","isError":false}';

void main() {
  test('AI turn entries parse items, usage and context', () {
    final es = (jsonDecode(_aiEntries) as List)
        .map((e) => Entry.fromJson(e as Map<String, dynamic>))
        .toList();
    expect(es.length, 4);
    expect(es[0].kind, EntryKind.thinking);
    expect(es[0].signature, isTrue);
    expect(es[1].kind, EntryKind.tool);
    expect(es[1].toolName, 'Bash');
    expect(es[1].inputPreview, 'ls -la');
    expect(es[2].kind, EntryKind.text);
    final end = es[3];
    expect(end.kind, EntryKind.turnEnd);
    expect(end.modelName, 'Opus 4.8');
    expect(end.modelColor, '#d3869b');
    expect(end.usage.context, 135); // 100 + 30 + 5
    expect(end.usage.output, 20);
    expect(end.durationMs, 1234);
    expect(end.contextPct, 42.5);
  });

  test('parses a turn_end entry', () {
    final e = Entry.fromJson({
      'id': '1.end',
      'kind': 'turn_end',
      'modelName': 'Opus 4.8',
      'usage': {'output': 30},
      'durationMs': 1200,
      'interrupted': true,
    });
    expect(e.kind, EntryKind.turnEnd);
    expect(e.usage.output, 30);
    expect(e.interrupted, isTrue);
  });

  test('user and system entries parse', () {
    final u = Entry.fromJson(jsonDecode(_userChunk) as Map<String, dynamic>);
    expect(u.kind, EntryKind.user);
    expect(u.text, 'hello there');

    final s = Entry.fromJson(jsonDecode(_sysChunk) as Map<String, dynamic>);
    expect(s.kind, EntryKind.system);
    expect(s.summary, 'compacted');
    expect(s.detail, 'freed 10k');
  });

  test('TranscriptDelta parses envelope', () {
    final d = TranscriptDelta.fromJson(
      jsonDecode('{"sub_id":"ab","from_index":2,"entries":[$_userChunk]}')
          as Map<String, dynamic>,
    );
    expect(d.subId, 'ab');
    expect(d.fromIndex, 2);
    expect(d.entries.single.id, 'u1');
  });

  test('null/missing fields degrade gracefully', () {
    final c = Entry.fromJson(
      jsonDecode('{"id":"x","kind":"weird"}') as Map<String, dynamic>,
    );
    expect(c.kind, EntryKind.unknown);
    expect(c.subagents, isEmpty);
    expect(c.usage.context, 0);
  });

  test('toJson round-trips through fromJson', () {
    const trace = [Entry(id: 'tr0', kind: EntryKind.text, text: 'inner')];
    final entries = <Entry>[
      const Entry(
        id: 'e1',
        kind: EntryKind.turnEnd,
        timestamp: '2026-06-21T00:00:00Z',
        modelName: 'Opus 4.8',
        modelColor: '#d3869b',
        usage: Usage(input: 100, output: 20, cacheRead: 30, cacheCreation: 5),
        stopReason: 'end_turn',
        durationMs: 1234,
        thinking: 1,
        toolCount: 2,
        interrupted: true,
        hasContext: true,
        contextPct: 42.5,
        contextFirstPct: 40,
        contextDeltaTokens: 12,
      ),
      const Entry(
        id: 'e2',
        kind: EntryKind.subagent,
        toolName: 'Task',
        toolId: 't2',
        inputPreview: 'go',
        resultIsError: true,
        subagents: [
          Subagent(
            id: 'a1',
            name: 'worker',
            type: 'general',
            desc: 'does stuff',
            status: 'running',
            color: 'blue',
            isTeammate: true,
            idle: true,
            hasTrace: true,
            trace: trace,
            summary: 'Tests pass',
          ),
        ],
      ),
      const Entry(
        id: 'e3',
        kind: EntryKind.tool,
        toolName: 'Workflow',
        toolId: 't3',
        workflow: WorkflowRef(
          runId: 'r1',
          toolId: 't3',
          name: 'wf',
          status: 'done',
          remote: true,
        ),
      ),
      const Entry(
        id: 'e4',
        kind: EntryKind.user,
        text: 'raw',
        signature: true,
        summary: 's',
        label: 'l',
        detail: 'd',
        isError: true,
        argusMessages: [
          ArgusMessage(
            id: 'm1',
            kind: 'request',
            from: 'f',
            session: 's',
            replyTo: 'r',
            child: 'c',
            childSession: 'cs',
            body: 'hi',
          ),
        ],
      ),
      const Entry(
        id: 'e5',
        kind: EntryKind.tool,
        toolInput: '{"a":1}',
        result: 'out',
      ),
      const Entry(
        id: 'e6',
        kind: EntryKind.tool,
        gitOp: GitOp(
          kind: 'pr',
          number: 142,
          url: 'https://github.com/o/r/pull/142',
          action: 'created',
        ),
      ),
      const Entry(
        id: 'e7',
        kind: EntryKind.tool,
        gitOp: GitOp(kind: 'push', branch: 'fix/a'),
      ),
      const Entry(
        id: 'e8',
        kind: EntryKind.tool,
        noBody: true,
        group: Group(
          summary: 'Read 2 files, 1 failed',
          count: 3,
          countByKind: [('read', 2), ('failed', 1)],
        ),
      ),
    ];
    for (final e in entries) {
      final j = e.toJson();
      expect(j.containsKey('toolInput'), isFalse);
      expect(j.containsKey('result'), isFalse);
      expectSameEntry(
        Entry.fromJson(jsonDecode(jsonEncode(j)) as Map<String, dynamic>),
        e,
        withBody: false,
      );
    }
    expect(entries[0].toJson()['kind'], 'turn_end');
  });

  test('gitOp: a PR and a push parse; absent stays null', () {
    final pr = Entry.fromJson({
      'id': 'a',
      'kind': 'tool',
      'gitOp': {
        'kind': 'pr',
        'number': 142,
        'url': 'https://github.com/o/r/pull/142',
        'action': 'created',
      },
    });
    expect(pr.gitOp?.kind, 'pr');
    expect(pr.gitOp?.number, 142);
    expect(pr.gitOp?.action, 'created');

    final push = Entry.fromJson({
      'id': 'b',
      'kind': 'tool',
      'gitOp': {'kind': 'push', 'branch': 'fix/a'},
    });
    expect(push.gitOp?.branch, 'fix/a');
    expect(Entry.fromJson({'id': 'c', 'kind': 'tool'}).gitOp, isNull);
  });

  test('group parses and round-trips', () {
    final j = {
      'id': 'a',
      'kind': 'tool',
      'group': {
        'summary': 'Read 2 files, ran flutter test, 1 failed',
        'count': 5,
        'countByKind': [
          ['thinking', 1],
          ['read', 2],
          ['bash', 1],
          ['failed', 1],
        ],
      },
    };
    final e = Entry.fromJson(j);
    expect(e.group?.summary, 'Read 2 files, ran flutter test, 1 failed');
    expect(e.group?.count, 5);
    expect(e.group?.countByKind, [
      ('thinking', 1),
      ('read', 2),
      ('bash', 1),
      ('failed', 1),
    ]);
    expect(jsonDecode(jsonEncode(e.toJson()))['group'], j['group']);
    expect(Entry.fromJson({'id': 'b', 'kind': 'tool'}).group, isNull);
    expect(
      Entry.fromJson({'id': 'b', 'kind': 'tool'}).toJson(),
      isNot(contains('group')),
    );
    final d = e.withToolBody(const ToolDetail(toolInput: 'x'));
    expect(d.group?.count, 5);
  });

  test('group: the thinking time parses and round-trips', () {
    final j = {
      'id': 'a',
      'kind': 'tool',
      'group': {
        'summary': 'Thought for 42s, ran ls',
        'count': 2,
        'countByKind': [
          ['thinking', 1],
          ['bash', 1],
        ],
        'thinkingDuration': 41800,
      },
    };
    final e = Entry.fromJson(j);
    expect(e.group?.thinkingDuration, 41800);
    expect(jsonDecode(jsonEncode(e.toJson()))['group'], j['group']);
  });

  test('group: a bad countByKind pair is skipped, not thrown', () {
    final e = Entry.fromJson({
      'id': 'a',
      'kind': 'tool',
      'group': {
        'count': 3,
        'countByKind': [
          ['read', 2],
          'bash',
          ['bash'],
          [1, 'x'],
          ['other', 1.0],
        ],
      },
    });
    expect(e.group?.countByKind, [('read', 2), ('other', 1)]);
  });

  test('noBody: parses; absent from an older node is false', () {
    expect(
      Entry.fromJson({'id': 'a', 'kind': 'tool', 'noBody': true}).noBody,
      isTrue,
    );
    expect(Entry.fromJson({'id': 'b', 'kind': 'tool'}).noBody, isFalse);
  });

  test('withToolBody keeps the gitOp', () {
    const e = Entry(
      id: 'a',
      kind: EntryKind.tool,
      gitOp: GitOp(kind: 'pr', number: 1, action: 'created'),
    );
    expect(e.withToolBody(const ToolDetail(result: 'x')).gitOp?.number, 1);
  });
}

void expectSameEntry(Entry a, Entry b, {bool withBody = true}) {
  expect(a.id, b.id);
  expect(a.kind, b.kind);
  expect(a.timestamp, b.timestamp);
  expect(a.text, b.text);
  expect(a.signature, b.signature);
  expect(a.toolName, b.toolName);
  expect(a.toolId, b.toolId);
  expect(a.inputPreview, b.inputPreview);
  expect(a.resultIsError, b.resultIsError);
  if (withBody) {
    expect(a.toolInput, b.toolInput);
    expect(a.result, b.result);
  }
  expect(a.modelName, b.modelName);
  expect(a.modelColor, b.modelColor);
  expect(a.usage.input, b.usage.input);
  expect(a.usage.output, b.usage.output);
  expect(a.usage.cacheRead, b.usage.cacheRead);
  expect(a.usage.cacheCreation, b.usage.cacheCreation);
  expect(a.stopReason, b.stopReason);
  expect(a.durationMs, b.durationMs);
  expect(a.thinking, b.thinking);
  expect(a.toolCount, b.toolCount);
  expect(a.interrupted, b.interrupted);
  expect(a.hasContext, b.hasContext);
  expect(a.contextPct, b.contextPct);
  expect(a.contextFirstPct, b.contextFirstPct);
  expect(a.contextDeltaTokens, b.contextDeltaTokens);
  expect(a.summary, b.summary);
  expect(a.label, b.label);
  expect(a.detail, b.detail);
  expect(a.isError, b.isError);
  expect(a.workflow?.runId, b.workflow?.runId);
  expect(a.workflow?.toolId, b.workflow?.toolId);
  expect(a.workflow?.name, b.workflow?.name);
  expect(a.workflow?.status, b.workflow?.status);
  expect(a.workflow?.remote, b.workflow?.remote);
  expect(a.noBody, b.noBody);
  expect(a.group?.summary, b.group?.summary);
  expect(a.group?.count, b.group?.count);
  expect(a.group?.countByKind, b.group?.countByKind);
  expect(a.gitOp?.kind, b.gitOp?.kind);
  expect(a.gitOp?.number, b.gitOp?.number);
  expect(a.gitOp?.url, b.gitOp?.url);
  expect(a.gitOp?.action, b.gitOp?.action);
  expect(a.gitOp?.branch, b.gitOp?.branch);
  expect(a.argusMessages.length, b.argusMessages.length);
  for (var i = 0; i < a.argusMessages.length; i++) {
    final x = a.argusMessages[i], y = b.argusMessages[i];
    expect(x.id, y.id);
    expect(x.kind, y.kind);
    expect(x.from, y.from);
    expect(x.session, y.session);
    expect(x.replyTo, y.replyTo);
    expect(x.child, y.child);
    expect(x.childSession, y.childSession);
    expect(x.body, y.body);
  }
  expect(a.subagents.length, b.subagents.length);
  for (var i = 0; i < a.subagents.length; i++) {
    final x = a.subagents[i], y = b.subagents[i];
    expect(x.id, y.id);
    expect(x.name, y.name);
    expect(x.type, y.type);
    expect(x.desc, y.desc);
    expect(x.status, y.status);
    expect(x.color, y.color);
    expect(x.isTeammate, y.isTeammate);
    expect(x.idle, y.idle);
    expect(x.hasTrace, y.hasTrace);
    expect(x.summary, y.summary);
    expect(x.trace.length, y.trace.length);
    for (var k = 0; k < x.trace.length; k++) {
      expectSameEntry(x.trace[k], y.trace[k], withBody: withBody);
    }
  }
}
