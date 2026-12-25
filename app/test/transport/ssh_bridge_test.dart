import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:argus/e2e/e2e.dart';
import 'package:argus/pairing/gateway_store.dart';
import 'package:argus/state/gateway.dart'
    show
        NodeSshDeclines,
        NodeSshPrompter,
        nodeSshDismissCooldown,
        nodeSshOpener,
        noteAppResumed;
import 'package:argus/transport/connection.dart' show RpcLink;
import 'package:argus/transport/frame_reader.dart';
import 'package:argus/transport/ssh_bridge.dart';
import 'package:argus/transport/ssh_gateway.dart';
import 'package:argus/transport/ssh_hostkey_store.dart';
import 'package:argus/transport/ssh_key_store.dart';
import 'package:argus/ui/node_ssh_prompter.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../e2e/loopback.dart';

Uint8List _json(Object? v) => Uint8List.fromList(utf8.encode(jsonEncode(v)));

typedef _Path = ({String nodeId, String via});

class _MemKv implements SecureKv {
  final m = <String, String>{};
  @override
  Future<String?> read(String key) async => m[key];
  @override
  Future<void> write(String key, String value) async => m[key] = value;
  @override
  Future<void> delete(String key) async => m.remove(key);
}

/// A node's local socket at the far end of `argus bridge`: plain JSON-RPC,
/// session.event streamed as soon as the client connects.
class _SocketNode implements NodeBridge {
  _SocketNode(this.id, this.identityPub) {
    _send({
      'jsonrpc': '2.0',
      'method': 'session.event',
      'params': {
        'type': 'upsert',
        'session': {'id': 'early'},
      },
    });
  }

  final String id;
  final String identityPub;

  /// Reported by node.identify instead of [id] / [identityPub] when set.
  String? reportId;
  String? reportPub;

  /// When set, requests other than node.identify wait for it.
  Completer<void>? gate;

  /// Issued by node.identify to a client declaring resume when set, which
  /// makes channel.resume succeed.
  String? resumeToken;

  final _out = StreamController<Uint8List>();
  final _reader = FrameReader();
  final requests = <({String method, Object? params})>[];

  /// Every line the client wrote.
  final lines = <String>[];
  bool closed = false;

  @override
  Stream<Uint8List> get stream => _out.stream;

  @override
  void add(List<int> data) {
    if (closed) return;
    for (final f in _reader.add(data)) {
      if (f is JsonFrame) unawaited(_handle(f.line));
    }
  }

  Future<void> _handle(String line) async {
    lines.add(line);
    final j = jsonDecode(line) as Map<String, dynamic>;
    final method = j['method'];
    if (method is! String) return;
    requests.add((method: method, params: j['params']));
    final Object? result;
    switch (method) {
      case 'node.identify':
        final caps = (j['params'] as Map?)?['capabilities'];
        final token = caps is Map && caps['resume'] == true
            ? resumeToken
            : null;
        result = {
          'id': reportId ?? id,
          if ((reportPub ?? identityPub).isNotEmpty)
            'identity_pubkey': reportPub ?? identityPub,
          'capabilities': <String, Object?>{},
          'resume_token': ?token,
        };
      case 'channel.resume' when resumeToken != null:
        result = {'token': '$resumeToken-next'};
      case 'ping':
        result = null;
      case 'sessions.list':
        await gate?.future;
        result = [
          {'id': 's1', 'status': 'idle'},
        ];
      default:
        await gate?.future;
        result = {'ok': true, 'via': 'ssh'};
    }
    _send({'jsonrpc': '2.0', 'id': j['id'], 'result': result});
  }

  void emit(String method, Object? params, {int seq = 0}) => _send({
    'jsonrpc': '2.0',
    'method': method,
    'params': params,
    if (seq > 0) 'seq': seq,
  });

  void _send(Map<String, Object?> m) {
    if (closed || _out.isClosed) return;
    _out.add(Uint8List.fromList(utf8.encode('${jsonEncode(m)}\n')));
  }

  /// Ends the link from the far side (ssh exited).
  Future<void> drop() async {
    if (!_out.isClosed) await _out.close();
  }

  @override
  Future<void> close() async {
    closed = true;
    if (!_out.isClosed) await _out.close();
  }
}

class _Prompter implements NodeSshPrompter {
  _Prompter({this.trust = false});

  /// The answer: true trusts, false declines, null gives none.
  bool? trust;
  bool forget = false;

  /// Throws instead of answering when set.
  bool fail = false;

  /// When set, the answer waits for it.
  Completer<void>? gate;
  final asked = <(String, String)>[];
  final changed = <String>[];

  /// The node named by each prompt, in order.
  final nodes = <String>[];

  @override
  Future<bool?> confirmHostKey(
    String node,
    String hostPort,
    String fingerprint,
  ) async {
    nodes.add(node);
    asked.add((hostPort, fingerprint));
    await gate?.future;
    if (fail) throw StateError('no dialog');
    return trust;
  }

  @override
  Future<bool> hostKeyChanged(
    String node,
    String hostPort,
    String message,
  ) async {
    nodes.add(node);
    changed.add(hostPort);
    return forget;
  }
}

/// Fails every prompt: the first ones synchronously, before any await, while
/// [syncThrows] lasts, then once [gate] completes.
class _FailingPrompter implements NodeSshPrompter {
  int syncThrows = 0;
  Completer<void>? gate;
  int asked = 0;

  @override
  Future<bool?> confirmHostKey(
    String node,
    String hostPort,
    String fingerprint,
  ) {
    asked++;
    if (syncThrows > 0) {
      syncThrows--;
      throw StateError('no dialog');
    }
    return (gate?.future ?? Future<void>.value()).then<bool?>(
      (_) => throw StateError('no dialog'),
    );
  }

  @override
  Future<bool> hostKeyChanged(String node, String hostPort, String m) async =>
      false;
}

/// A bridge whose command died at once, as ssh reports it.
class _DeadBridge implements NodeBridge, BridgeDiagnostics {
  @override
  Stream<Uint8List> get stream => const Stream.empty();
  @override
  void add(List<int> data) {}
  @override
  Future<void> close() async {}
  @override
  Future<BridgeReport> diagnostics() async =>
      (exit: 'exit status 255', stderr: 'Permission denied (publickey).');
}

/// A bridge whose command still runs, refusing node.identify.
class _RefusingBridge extends _SocketNode implements BridgeDiagnostics {
  _RefusingBridge(super.id, super.identityPub);

  @override
  Future<void> _handle(String line) async {
    final j = jsonDecode(line) as Map<String, dynamic>;
    if (j['method'] != 'node.identify') return super._handle(line);
    _send({
      'jsonrpc': '2.0',
      'id': j['id'],
      'error': {'code': -32601, 'message': 'no such method'},
    });
  }

  @override
  Future<BridgeReport> diagnostics() async =>
      (exit: null, stderr: 'banner text');
}

/// Node ids are upper-case letters; node X is reached at host-x.
class _SshFleet {
  _SshFleet({
    this.nodeIds = const ['A'],
    this.plaintext = false,
    this.gatewayP2P = false,
    this.tcp = false,
    Map<String, String>? targets,
    this.command,
    this.labels = const {},
  }) : targets = targets ?? const {'A': 'ssh://me@host-a:2222'};

  final List<String> nodeIds;
  final bool plaintext;
  final bool gatewayP2P;
  final bool tcp;
  final Map<String, String> targets;
  final String? command;
  final Map<String, String> labels;

  late final Map<String, LoopbackNode> nodes;
  late final MultiNodeLoopbackLink gw;
  late final E2EClient client;
  final paths = <_Path>[];
  final events = <NodeEvent>[];
  final opened = <({SshNodeTarget target, String command})>[];
  final bridges = <String, List<_SocketNode>>{};
  final tcpDials = <String>[];

  /// Runs on each new socket node before it is returned.
  void Function(_SocketNode n)? onBridge;

  /// Replaces [open] as the client's opener when set.
  SshOpener? opener;

  String _nodeFor(String host) => host.substring('host-'.length).toUpperCase();

  Future<NodeBridge> open(
    SshNodeTarget t,
    String command,
    Duration timeout, [
    String node = '',
  ]) async {
    opened.add((target: t, command: command));
    final id = _nodeFor(t.host);
    final n = _SocketNode(
      id,
      plaintext ? '' : base64.encode(nodes[id]!.keyPair.publicKey),
    );
    onBridge?.call(n);
    (bridges[id] ??= []).add(n);
    return n;
  }

  final directsA = <LoopbackDirectLink>[];

  Future<RpcLink> _dialTcp(String url, Duration timeout) async {
    tcpDials.add(url);
    final d = LoopbackDirectLink(nodes['A']!);
    directsA.add(d);
    return d;
  }

  Future<void> start() async {
    nodes = {
      for (final id in nodeIds)
        id: LoopbackNode(id, await generateKeyPair(), (m, p) {
          if (m == 'sessions.list') {
            return _json([
              {'id': 's1', 'status': 'idle'},
            ]);
          }
          return _json({'ok': true, 'via': 'gateway'});
        }, plaintext: plaintext),
    };
    gw = MultiNodeLoopbackLink(
      nodes,
      serverInfo: {
        'capabilities': {'p2p': gatewayP2P},
      },
      p2pEndpoints: tcp
          ? {
              'A': ['ws://node-a.tailnet:7000/p2p'],
            }
          : const {},
      labels: labels,
    );
    client = E2EClient(
      gw.incoming,
      gw.send,
      await generateKeyPair(),
      plaintext: plaintext,
      directDialer: tcp ? _dialTcp : null,
      sshOpener: opener ?? open,
      sshTargets: targets,
      sshCommand: command ?? defaultNodeSshCommand,
    );
    client.nodePaths.listen(paths.add);
    client.events.listen(events.add);
    await client.connect();
    await client.channelsSettled;
  }

  Future<void> close() async {
    await client.close();
    await gw.close();
  }
}

Future<void> _until(
  bool Function() done, {
  Duration timeout = const Duration(seconds: 3),
  String reason = '',
}) async {
  final deadline = DateTime.now().add(timeout);
  while (!done()) {
    if (DateTime.now().isAfter(deadline)) fail('timed out: $reason');
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
}

Future<void> _settle() =>
    Future<void>.delayed(const Duration(milliseconds: 150));

const _ed = 'ssh-ed25519';

/// Opens like SshBridge.open does up to the exec channel: the host key goes
/// through [NodeHostKeyCheck], then the fleet's socket node is returned.
SshBridgeOpen _hostKeyOpen(_SshFleet f, Map<String, String> fingerprints) =>
    (
      SshNodeTarget t,
      SshKey key,
      HostKeyStore hk, {
      String command = defaultNodeSshCommand,
      required Future<bool> Function(String fingerprint) confirmHostKey,
      Duration timeout = const Duration(seconds: 15),
    }) async {
      final check = NodeHostKeyCheck(hk, t.hostPort, confirmHostKey);
      if (!await check.verify(_ed, fingerprints[t.host]!)) throw check.failure!;
      return f.open(t, command, timeout);
    };

void main() {
  late Duration retry;
  setUp(() {
    retry = E2EClient.p2pRetryInterval;
    E2EClient.p2pRetryInterval = const Duration(hours: 1);
  });
  tearDown(() => E2EClient.p2pRetryInterval = retry);

  test('runs the configured command', () async {
    final f = _SshFleet(command: '/opt/argus/bin/argus bridge');
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    final o = f.opened.single;
    expect(o.command, '/opt/argus/bin/argus bridge');
    expect(o.target.host, 'host-a');
    expect(o.target.user, 'me');
    expect(o.target.sshPort, 2222);
    await f.close();

    final d = _SshFleet();
    await d.start();
    await _until(() => d.opened.isNotEmpty, reason: 'ssh dial');
    expect(d.opened.single.command, 'argus bridge');
    await d.close();
  });

  test('first-seen host key asks; declined stays on relay', () async {
    final hk = HostKeyStore(_MemKv());
    final prompter = _Prompter(trust: false);
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: hk,
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      onNotTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(() => prompter.asked.isNotEmpty, reason: 'asked');
    expect(prompter.asked.single, ('host-a:2222', 'SHA256:aaa'));
    expect(prompter.nodes.single, 'A-box');
    await _settle();
    expect(f.paths, [(nodeId: 'A', via: 'gateway')]);
    expect(await hk.pinned('host-a:2222', _ed), isNull);
    expect(f.bridges, isEmpty);
    expect(f.client.linkFailures['A']?.kind, 'ssh');
    expect(f.client.linkFailures['A']?.reason, contains('not trusted'));

    // A declined key is not asked again.
    f.client.retryUpgradesNow();
    await _settle();
    expect(prompter.asked, hasLength(1));
    expect(f.client.nodeVias, {'A': 'gateway'});
    await f.close();

    // Trusted: pinned, and the node moves to ssh without waiting for a retry.
    final hk2 = HostKeyStore(_MemKv());
    final yes = _Prompter(trust: true);
    final g = _SshFleet();
    g.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: hk2,
      prompter: () => yes,
      onTrusted: () => g.client.retryUpgradesNow(),
      open: _hostKeyOpen(g, {'host-a': 'SHA256:aaa'}),
    );
    await g.start();
    await _until(() => g.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    expect(yes.asked, hasLength(1));
    expect(await hk2.pinned('host-a:2222', _ed), 'SHA256:aaa');
    await g.close();
  });

  test('ask again prompts once more for a declined key', () async {
    final prompter = _Prompter(trust: false);
    final declines = NodeSshDeclines();
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: HostKeyStore(_MemKv()),
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      onNotTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
      declines: declines,
    );
    await f.start();
    await _until(
      () => f.client.linkFailures['A']?.hostKey != null,
      reason: 'declined',
    );
    final hostKey = f.client.linkFailures['A']!.hostKey!;
    expect(hostKey, 'host-a:2222 SHA256:aaa');
    expect(prompter.asked, hasLength(1));

    prompter.trust = true;
    declines.askAgain(hostKey);
    f.client.retryUpgradesNow();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    expect(prompter.asked, hasLength(2));
    await f.close();
  });

  test('trusting a first-seen key moves a node from tcp to ssh', () async {
    final hk = HostKeyStore(_MemKv());
    final prompter = _Prompter(trust: true)..gate = Completer<void>();
    final f = _SshFleet(gatewayP2P: true, tcp: true);
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: hk,
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(prompter.asked, hasLength(1));
    final tcp = f.directsA.single;

    prompter.gate!.complete();
    await _until(() => f.paths.last.via == 'ssh', reason: 'ssh');
    expect(f.paths, [
      (nodeId: 'A', via: 'gateway'),
      (nodeId: 'A', via: 'tcp'),
      (nodeId: 'A', via: 'ssh'),
    ]);
    expect(await hk.pinned('host-a:2222', _ed), 'SHA256:aaa');
    await _until(() => tcp.closed, reason: 'tcp link retired');
    final r = await f.client.call('host.info', {'node_id': 'A'});
    expect((r as Map)['via'], 'ssh');
    await f.close();
  });

  test(
    'a dismissed host-key prompt waits for the cooldown or a resume',
    () async {
      final hk = HostKeyStore(_MemKv());
      final prompter = _Prompter(trust: null); // dismisses: no answer
      var clock = DateTime(2026);
      final f = _SshFleet();
      f.opener = nodeSshOpener(
        loadKey: () async => const SshKey('pem'),
        hostKeys: hk,
        prompter: () => prompter,
        onTrusted: () => f.client.retryUpgradesNow(),
        open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
        now: () => clock,
      );
      await f.start();
      await _until(() => prompter.asked.isNotEmpty, reason: 'asked');
      await _settle();

      // Dismissed: later dials do not ask again within the cooldown.
      f.client.retryUpgradesNow();
      await _settle();
      expect(prompter.asked, hasLength(1));

      // Past the cooldown it asks again.
      clock = clock.add(nodeSshDismissCooldown);
      f.client.retryUpgradesNow();
      await _until(() => prompter.asked.length == 2, reason: 'after cooldown');
      await _settle();
      f.client.retryUpgradesNow();
      await _settle();
      expect(prompter.asked, hasLength(2));

      // An app resume ends the cooldown at once.
      noteAppResumed();
      prompter.trust = true;
      f.client.retryUpgradesNow();
      await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'resumed');
      expect(prompter.asked, hasLength(3));
      await f.close();
    },
  );

  test('a host-key prompt that could not be shown is asked again', () async {
    for (final (name, configure) in <(String, void Function(_Prompter))>[
      ('prompt failed', (p) => p.fail = true),
    ]) {
      final hk = HostKeyStore(_MemKv());
      final prompter = _Prompter();
      configure(prompter);
      final f = _SshFleet();
      f.opener = nodeSshOpener(
        loadKey: () async => const SshKey('pem'),
        hostKeys: hk,
        prompter: () => prompter,
        onTrusted: () => f.client.retryUpgradesNow(),
        open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
      );
      await f.start();
      await _until(() => prompter.asked.isNotEmpty, reason: '$name: asked');
      await _settle();
      expect(f.client.nodeVias, {'A': 'gateway'}, reason: name);

      prompter
        ..fail = false
        ..trust = true;
      f.client.retryUpgradesNow();
      await _until(
        () => f.paths.any((p) => p.via == 'ssh'),
        reason: '$name: asked again and trusted',
      );
      expect(prompter.asked, hasLength(2), reason: name);
      await f.close();
    }

    // No prompter (no UI yet): nothing remembered, asked once one exists.
    final hk = HostKeyStore(_MemKv());
    _Prompter? prompter;
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: hk,
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(() => f.opened.isEmpty && f.client.nodeVias.isNotEmpty);
    await _settle();
    expect(f.client.nodeVias, {'A': 'gateway'});
    prompter = _Prompter(trust: true);
    f.client.retryUpgradesNow();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'no UI');
    expect(prompter.asked, hasLength(1));
    await f.close();
  });

  test('duplicate names differing by case rejected', () {
    expect(parseNodeSshLines('a = ssh://h1\nb = ssh://h2'), {
      'a': 'ssh://h1',
      'b': 'ssh://h2',
    });
    expect(
      () => parseNodeSshLines('Box = ssh://h1\nb = ssh://h2\nbox = ssh://h3'),
      throwsA(
        isA<FormatException>()
            .having((e) => e.message, 'message', 'duplicate node name')
            .having((e) => e.source, 'source', 'box = ssh://h3'),
      ),
    );
  });

  test('stderr tail keeps only the last 4 KiB', () {
    final t = StderrTail();
    t.add(utf8.encode('${'x' * 5000}\n'));
    t.add(utf8.encode('last line\n'));
    expect(t.text.length, lessThanOrEqualTo(stderrTailSize));
    expect(t.text, endsWith('last line'));
    expect(StderrTail().text, '');
  });

  test('stderr tail keeps the last bytes across many chunks', () {
    final t = StderrTail();
    final all = StringBuffer();
    for (var i = 0; i < 3000; i++) {
      final line = 'line $i\n';
      all.write(line);
      t.add(utf8.encode(line));
    }
    final s = all.toString();
    expect(t.text, s.substring(s.length - stderrTailSize).trim());
    // A chunk of exactly the size, then one larger, replace it all.
    t.add(List.filled(stderrTailSize, 0x61));
    expect(t.text, 'a' * stderrTailSize);
    t.add([...List.filled(stderrTailSize, 0x62), 0x63]);
    expect(t.text, '${'b' * (stderrTailSize - 1)}c');
  });

  group('bridge report', () {
    final tail = StderrTail()..add(utf8.encode('boom\n'));
    test('exited cleanly', () async {
      expect(await bridgeReport(Future.value(), () => 0, tail), (
        exit: 'exited',
        stderr: 'boom',
      ));
    });
    test('exit status', () async {
      expect(await bridgeReport(Future.value(), () => 255, tail), (
        exit: 'exit status 255',
        stderr: 'boom',
      ));
    });
    test('still running', () async {
      final sw = Stopwatch()..start();
      final r = await bridgeReport(
        Completer<void>().future,
        () => null,
        tail,
        wait: const Duration(milliseconds: 50),
      );
      expect(r, (exit: null, stderr: 'boom'));
      expect(sw.elapsed, lessThan(const Duration(seconds: 1)));
    });
  });

  test('bridge failure includes stderr', () async {
    final f = _SshFleet();
    f.opener = (t, command, timeout, node) async => _DeadBridge();
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'failure',
    );
    final reason = f.client.linkFailures['A']!.reason;
    expect(reason, contains('exit status 255'));
    expect(reason, contains('Permission denied (publickey).'));
    await f.close();
  });

  test('bridge failure keeps the cause while the command runs', () async {
    final f = _SshFleet();
    f.opener = (t, command, timeout, node) async =>
        _RefusingBridge('A', base64.encode(f.nodes['A']!.keyPair.publicKey));
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'failure',
    );
    final reason = f.client.linkFailures['A']!.reason;
    expect(reason, contains('no such method'));
    expect(reason, contains('(ssh: banner text)'));
    await f.close();
  });

  test('pending host key reason while prompt open', () async {
    final prompter = _Prompter(trust: false)..gate = Completer<void>();
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: HostKeyStore(_MemKv()),
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      onNotTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'failure',
    );
    expect(
      f.client.linkFailures['A']!.reason,
      contains('waiting for you to confirm the host key'),
    );
    prompter.gate!.complete();
    await _until(
      () => f.client.linkFailures['A']?.reason.contains('not trusted') ?? false,
      reason: 'declined',
    );
    await f.close();
  });

  test('a prompt shown after one that failed reads as pending', () async {
    final prompter = _Prompter(trust: false)..fail = true;
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: HostKeyStore(_MemKv()),
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      onNotTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(
      () => f.client.linkFailures['A']?.reason.contains('not trusted') ?? false,
      reason: 'failed prompt',
    );
    await _settle();
    final asked = prompter.asked.length;
    prompter
      ..fail = false
      ..gate = Completer<void>();
    f.client.retryUpgradesNow();
    await _until(() => prompter.asked.length > asked, reason: 'shown');
    await _until(
      () => f.client.linkFailures['A']?.reason.contains('waiting') ?? false,
      reason: 'pending while shown',
    );
    prompter.gate!.complete();
    await _until(
      () => f.client.linkFailures['A']?.reason.contains('not trusted') ?? false,
      reason: 'declined',
    );
    await f.close();
  });

  test('no waiting reason when the prompt could not be shown', () async {
    for (final (name, prompter) in <(String, _Prompter?)>[
      ('no prompter', null),
      ('prompt failed', _Prompter()..fail = true),
    ]) {
      final f = _SshFleet();
      f.opener = nodeSshOpener(
        loadKey: () async => const SshKey('pem'),
        hostKeys: HostKeyStore(_MemKv()),
        prompter: () => prompter,
        onTrusted: () => f.client.retryUpgradesNow(),
        onNotTrusted: () => f.client.retryUpgradesNow(),
        open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
      );
      await f.start();
      await _until(
        () => f.client.linkFailures.containsKey('A'),
        reason: '$name: failure',
      );
      await _until(
        () =>
            f.client.linkFailures['A']?.reason.contains('not trusted') ?? false,
        reason: '$name: reason corrected',
      );
      // Nobody answered: there is no answer to ask again about.
      expect(f.client.linkFailures['A']?.hostKey, isNull, reason: name);
      await f.close();
    }
  });

  // A prompt that fails at once, inside the dial, neither redials from
  // inside it nor leaves a reason behind; one that fails after the dial
  // reported it pending redials once, without asking, to correct the reason,
  // even after an earlier failure.
  test('a failed prompt leaves the right reason in either order', () async {
    final prompter = _FailingPrompter()..syncThrows = 1;
    var notTrusted = 0;
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: HostKeyStore(_MemKv()),
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      onNotTrusted: () {
        notTrusted++;
        f.client.retryUpgradesNow();
      },
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    String? reason() => f.client.linkFailures['A']?.reason;
    await _until(
      () => reason()?.contains('not trusted') ?? false,
      reason: 'failed at once',
    );
    await _settle();
    expect(notTrusted, 0);
    expect(prompter.asked, 1);

    // Fails after the dial reported it pending.
    prompter.gate = Completer<void>();
    f.client.retryUpgradesNow();
    await _until(
      () => reason()?.contains('waiting') ?? false,
      reason: 'pending',
    );
    prompter.gate!.complete();
    await _until(
      () => reason()?.contains('not trusted') ?? false,
      reason: 'corrected',
    );
    await _settle();
    expect(notTrusted, 1);
    expect(prompter.asked, 2, reason: 'the correcting redial does not ask');
    await f.close();
  });

  test('no SSH key is reported as the reason', () async {
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => null,
      hostKeys: HostKeyStore(_MemKv()),
      prompter: () => null,
      onTrusted: () {},
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'failure',
    );
    expect(f.client.linkFailures['A'], (
      kind: 'ssh',
      reason:
          'no SSH key configured for node links; pick one in the connection',
      hostKey: null,
    ));
    expect(f.client.nodeVias, {'A': 'gateway'});
    await f.close();
  });

  test('a failure clears once the node is on a direct link', () async {
    final hk = HostKeyStore(_MemKv());
    final prompter = _Prompter(trust: true)..gate = Completer<void>();
    final f = _SshFleet();
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: hk,
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:aaa'}),
    );
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'failure',
    );
    prompter.gate!.complete();
    await _until(() => f.client.nodeVias['A'] == 'ssh', reason: 'ssh');
    expect(f.client.linkFailures, isEmpty);
    await f.close();
  });

  testWidgets('the dialog prompter cannot ask without a navigator', (
    tester,
  ) async {
    final p = DialogNodeSshPrompter(GlobalKey<NavigatorState>());
    await expectLater(
      p.confirmHostKey('A-box', 'h:22', 'SHA256:x'),
      throwsA(isA<StateError>()),
    );
  });

  testWidgets('dismissing the trust dialog gives no answer', (tester) async {
    final key = GlobalKey<NavigatorState>();
    await tester.pumpWidget(
      MaterialApp(navigatorKey: key, home: const SizedBox()),
    );
    final p = DialogNodeSshPrompter(key);
    bool? answer = true;
    var done = false;
    unawaited(
      p.confirmHostKey('A-box', 'h:22', 'SHA256:x').then((a) {
        answer = a;
        done = true;
      }),
    );
    await tester.pumpAndSettle();
    expect(find.text('Trust SSH host key?'), findsOneWidget);
    expect(find.textContaining('node A-box'), findsOneWidget);
    await tester.tapAt(const Offset(5, 5)); // the barrier
    await tester.pumpAndSettle();
    expect(done, isTrue);
    expect(answer, isNull);

    unawaited(
      p.confirmHostKey('A-box', 'h:22', 'SHA256:x').then((a) => answer = a),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('node-ssh-decline')));
    await tester.pumpAndSettle();
    expect(answer, isFalse);
  });

  test('changed host key fails that node only', () async {
    final hk = HostKeyStore(_MemKv());
    await hk.pin('host-a:22', _ed, 'SHA256:old');
    await hk.pin('host-b:22', _ed, 'SHA256:bbb');
    final prompter = _Prompter();
    final f = _SshFleet(
      nodeIds: ['A', 'B'],
      targets: {'A': 'ssh://host-a', 'B': 'ssh://host-b'},
    );
    f.opener = nodeSshOpener(
      loadKey: () async => const SshKey('pem'),
      hostKeys: hk,
      prompter: () => prompter,
      onTrusted: () => f.client.retryUpgradesNow(),
      open: _hostKeyOpen(f, {'host-a': 'SHA256:new', 'host-b': 'SHA256:bbb'}),
    );
    await f.start();
    await _until(
      () => f.paths.contains((nodeId: 'B', via: 'ssh')),
      reason: 'B on ssh',
    );
    await _until(() => prompter.changed.isNotEmpty, reason: 'surfaced');
    expect(prompter.changed, ['host-a:22']);
    expect(prompter.nodes, ['A-box']);
    expect(prompter.asked, isEmpty);
    expect(f.client.nodeVias, {'A': 'gateway', 'B': 'ssh'});
    expect(f.client.linkFailures['A']?.reason, contains('host key changed'));
    expect(f.client.linkFailures.containsKey('B'), isFalse);
    expect(await hk.pinned('host-a:22', _ed), 'SHA256:old');

    // Surfaced once, not on every retry.
    f.client.retryUpgradesNow();
    await _settle();
    expect(prompter.changed, hasLength(1));
    await f.close();
  });

  // Like Go holdDirect, each tcp link held starts its SSH retries from the
  // first delay, however far a previous link's backed off.
  test('ssh retries start over on each tcp link', () async {
    final max = E2EClient.p2pRetryMax;
    addTearDown(() => E2EClient.p2pRetryMax = max);
    E2EClient.p2pRetryInterval = const Duration(milliseconds: 40);
    E2EClient.p2pRetryMax = const Duration(minutes: 10);
    final f = _SshFleet(gatewayP2P: true, tcp: true);
    var attempts = 0;
    f.opener = (t, command, timeout, node) async {
      attempts++;
      throw StateError('no ssh');
    };
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    // The SSH retries back off past a second.
    await _until(() => attempts >= 6, reason: 'ssh retries');
    await f.directsA.last.drop();
    await _until(
      () => f.paths.where((p) => p.via == 'tcp').length == 2,
      reason: 'tcp again',
    );
    final before = attempts;
    await _until(
      () => attempts > before,
      timeout: const Duration(milliseconds: 500),
      reason: 'ssh retried soon on the new tcp link',
    );
    await f.close();
  });

  test('ssh preferred over tcp', () async {
    final f = _SshFleet(gatewayP2P: true, tcp: true);
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    await _settle();
    expect(f.paths, [(nodeId: 'A', via: 'gateway'), (nodeId: 'A', via: 'ssh')]);
    expect(f.tcpDials, isEmpty);
    expect(f.client.nodeVias, {'A': 'ssh'});

    final sock = f.bridges['A']!.single;
    // Direct frames: params, no route, no body.
    final identify = jsonDecode(sock.lines.first) as Map<String, dynamic>;
    expect(identify['method'], 'node.identify');
    expect(identify.containsKey('route'), isFalse);
    expect(identify.containsKey('body'), isFalse);

    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    final r = await f.client.call('host.info', {'node_id': 'A'});
    expect((r as Map)['via'], 'ssh');
    expect((jsonDecode(sock.lines.last) as Map)['params'], {'node_id': 'A'});

    // The event sent before the switch never reached the client; later ones
    // do, like relay notifications.
    sock.emit('session.event', {
      'type': 'upsert',
      'session': {'id': 'late'},
    });
    Iterable<NodeEvent> sessionEvents() =>
        f.events.where((e) => e.method == 'session.event');
    await _until(() => sessionEvents().isNotEmpty, reason: 'event');
    expect(sessionEvents().single.nodeId, 'A');
    expect(
      jsonDecode(utf8.decode(sessionEvents().single.params)),
      containsPair('session', {'id': 'late'}),
    );
    await f.close();
    expect(sock.closed, isTrue);
  });

  test(
    'an upgrade from before the node left does not move its reopened relay',
    () async {
      final f = _SshFleet(gatewayP2P: true, tcp: true);
      final stale = Completer<void>();
      final held = Completer<void>();
      var opens = 0;
      // The first attempt's ssh waits for the node's reopen, then fails and
      // falls through to tcp. The reopen's own attempt waits in ssh, so it
      // never dials tcp.
      f.opener = (t, command, timeout, node) async {
        opens++;
        await (opens == 1 ? stale.future : held.future);
        throw StateError('ssh unavailable');
      };
      await f.start();
      await _until(() => opens == 1, reason: 'first attempt');
      final node = {
        'id': 'A',
        'identity_pubkey': base64.encode(f.nodes['A']!.keyPair.publicKey),
        'capabilities': {'p2p': true},
        'p2p_endpoints': ['ws://node-a.tailnet:7000/p2p'],
      };
      f.gw.pushNotification('node.event', {
        'type': 'offline',
        'node': {...node, 'online': false},
      });
      await _until(() => f.paths.last.via == '', reason: 'lost');
      f.gw.pushNotification('node.event', {
        'type': 'online',
        'node': {...node, 'online': true},
      });
      await _until(() => opens == 2, reason: 'reopened');
      expect(f.paths.last, (nodeId: 'A', via: 'gateway'));

      stale.complete();
      await _until(
        () =>
            f.directsA.isNotEmpty &&
            (f.directsA.single.closed || f.paths.last.via == 'tcp'),
        reason: 'stale attempt done',
      );
      expect(f.paths.last, (nodeId: 'A', via: 'gateway'));
      expect(f.client.nodeVias, {'A': 'gateway'});
      expect(f.directsA.single.closed, isTrue);
      await f.close();
      held.complete();
    },
  );

  test('an ssh link resumes and numbers notifications', () async {
    final f = _SshFleet();
    f.onBridge = (n) => n.resumeToken = 'tok-ssh';
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    final sock = f.bridges['A']!.single;
    expect(sock.requests.first.params, {
      'capabilities': {'resume': true},
    });
    final resume = sock.requests.singleWhere(
      (r) => r.method == 'channel.resume',
    );
    final seq = f.nodes['A']!.sessionSeq('chan-0');
    expect(resume.params, {'token': 'tok-1', 'last_seq': seq});

    Map<String, Object?> event(String id) => {
      'type': 'upsert',
      'session': {'id': id},
    };
    sock.emit('session.event', event('one'), seq: seq + 1);
    sock.emit('session.event', event('again'), seq: seq + 1);
    sock.emit('session.event', event('two'), seq: seq + 2);
    List<Object?> ids() => [
      for (final e in f.events)
        if (e.method == 'session.event')
          (jsonDecode(utf8.decode(e.params)) as Map)['session']['id'],
    ];
    await _until(() => ids().length == 2, reason: 'events');
    await _settle();
    // The link's own early event went with its own session.
    expect(ids(), ['one', 'two']);
    await f.close();
  });

  test('identity mismatch stays on relay', () async {
    final f = _SshFleet(gatewayP2P: true, tcp: true);
    f.onBridge = (n) => n.reportId = 'B';
    await f.start();
    await _until(() => f.bridges.isNotEmpty, reason: 'ssh dial');
    // Falls through to tcp, never to ssh.
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.paths.where((p) => p.via == 'ssh'), isEmpty);
    expect(f.bridges['A']!.single.closed, isTrue);
    await f.close();

    final g = _SshFleet();
    g.onBridge = (n) => n.reportPub = base64.encode(Uint8List(32));
    await g.start();
    await _until(() => g.bridges.isNotEmpty, reason: 'ssh dial');
    await _settle();
    expect(g.paths, [(nodeId: 'A', via: 'gateway')]);
    expect(g.bridges['A']!.single.closed, isTrue);
    await g.close();
  });

  test('works in plaintext profile', () async {
    final f = _SshFleet(plaintext: true);
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    await f.close();
  });

  test('rejects dash-prefixed user or host', () async {
    expect(
      () => parseSshNodeTarget('ssh://-oProxyCommand=x@host'),
      throwsFormatException,
    );
    expect(() => parseSshNodeTarget('ssh://-host'), throwsFormatException);
    expect(
      () => parseSshGatewayUrl('ssh://-oProxyCommand=x@host'),
      throwsFormatException,
    );
    expect(() => parseSshGatewayUrl('ssh://-host'), throwsFormatException);
    expect(() => parseSshNodeTarget('ssh://host/x'), throwsFormatException);
    expect(() => parseSshNodeTarget('ssh://host?x=1'), throwsFormatException);
    expect(() => parseSshNodeTarget('https://host'), throwsFormatException);
    final t = parseSshNodeTarget('ssh://me@host:2222');
    expect((t.user, t.host, t.sshPort), ('me', 'host', 2222));
    expect(parseSshNodeTarget('ssh://host').hostPort, 'host:22');

    // Such a target is never dialed.
    final f = _SshFleet(targets: {'A': 'ssh://-oProxyCommand=x@host-a'});
    await f.start();
    await _settle();
    expect(f.opened, isEmpty);
    expect(f.client.nodeVias, {'A': 'gateway'});
    await f.close();
  });

  test('ssh drop falls back to relay at once', () async {
    final f = _SshFleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    final sock = f.bridges['A']!.single;
    sock.gate = Completer<void>();
    final inflight = f.client.call('host.info', {'node_id': 'A'});
    await _until(
      () => sock.requests.any((r) => r.method == 'host.info'),
      reason: 'call reached the node',
    );
    final sw = Stopwatch()..start();
    await sock.drop();
    await expectLater(inflight, throwsA(anything));
    expect(sw.elapsed, lessThan(const Duration(seconds: 2)));
    await _until(() => f.paths.length == 3, reason: 'fallback');
    expect(f.paths.last, (nodeId: 'A', via: 'gateway'));
    expect(sock.closed, isTrue);
    final r = await f.client.call('host.info', {'node_id': 'A'});
    expect((r as Map)['via'], 'gateway');
    await f.close();
  });

  test('ssh link closes when the node leaves', () async {
    final f = _SshFleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'ssh');
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {'id': 'A'},
    });
    await _until(() => f.paths.last.via == '', reason: 'lost');
    expect(f.bridges['A']!.single.closed, isTrue);
    await f.close();
  });

  test(
    'targets match id or label case-insensitively; shared label skipped',
    () async {
      final f = _SshFleet(targets: {'a-BOX': 'ssh://host-a'});
      await f.start();
      await _until(() => f.paths.any((p) => p.via == 'ssh'), reason: 'label');
      await f.close();

      final g = _SshFleet(targets: {'a': 'ssh://host-a'});
      await g.start();
      await _until(() => g.paths.any((p) => p.via == 'ssh'), reason: 'id');
      await g.close();

      final h = _SshFleet(
        nodeIds: ['A', 'B'],
        targets: {'Box': 'ssh://host-a'},
        labels: {'A': 'box', 'B': 'BOX'},
      );
      await h.start();
      await _settle();
      expect(h.opened, isEmpty);
      expect(h.client.nodeVias, {'A': 'gateway', 'B': 'gateway'});
      await h.close();
    },
  );
}
