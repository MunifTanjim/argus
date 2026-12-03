import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:argus/e2e/e2e.dart';
import 'package:argus/state/gateway.dart' show resumeDirectLinks;
import 'package:argus/transport/connection.dart' show RpcLink;
import 'package:argus/transport/jsonrpc.dart' show RpcError;
import 'package:argus/transport/ws_link.dart';
import 'package:flutter_test/flutter_test.dart';

import 'loopback.dart';

Uint8List _json(Object? v) => Uint8List.fromList(utf8.encode(jsonEncode(v)));

const _endpoint = 'ws://node-a.tailnet:7000/p2p';
const _token = 'argus-client-token-xyz';
final _directChan = RegExp(r'^p[0-9a-f]{16}$');

typedef _Path = ({String nodeId, String via});

class _Fleet {
  _Fleet({
    this.gatewayP2P = true,
    this.plaintext = false,
    this.badMac = false,
    this.identifyOpener = false,
    this.reachable = true,
    this.handshakeTimeout = const Duration(seconds: 15),
    this.callTimeout = const Duration(seconds: 30),
  });

  final Duration handshakeTimeout;
  final Duration callTimeout;

  /// Runs in the dialer before the link is returned.
  Future<void> Function()? onDial;

  final bool gatewayP2P;
  final bool plaintext;
  final bool badMac;
  final bool identifyOpener;
  bool reachable;

  late final LoopbackNode node;
  late final MultiNodeLoopbackLink gw;
  late final E2EClient client;
  final paths = <_Path>[];
  final dials = <String>[];
  final directs = <LoopbackDirectLink>[];

  /// Runs inside the node's handler, after the request was recorded.
  void Function(String method)? onRequest;

  /// Answers a request in place of the default reply when non-null.
  Object? Function(String method, String chanId)? reply;

  /// Runs before connect, so listeners see the first events.
  void Function(E2EClient client)? beforeConnect;

  Future<RpcLink> _dial(String url, Duration timeout) async {
    dials.add(url);
    if (!reachable) throw const SocketException('unreachable');
    await onDial?.call();
    final d = LoopbackDirectLink(
      node,
      tokenHash: plaintext ? hashToken(_token) : null,
      badMac: badMac,
      identifyOpener: identifyOpener,
    );
    directs.add(d);
    return d;
  }

  Future<void> start() async {
    node = LoopbackNode('A', await generateKeyPair(), (m, p) {
      onRequest?.call(m);
      final r = reply?.call(m, node.requests.last.chanId);
      if (r != null) return _json(r);
      if (m == 'sessions.list') {
        return _json([
          {'id': 's1', 'status': 'idle'},
        ]);
      }
      return _json({'ok': true});
    }, plaintext: plaintext);
    gw = MultiNodeLoopbackLink(
      {'A': node},
      serverInfo: {
        'capabilities': {'p2p': gatewayP2P},
      },
      p2pEndpoints: {
        'A': [_endpoint],
      },
    );
    client = E2EClient(
      gw.incoming,
      gw.send,
      await generateKeyPair(),
      plaintext: plaintext,
      p2pToken: plaintext ? _token : null,
      directDialer: _dial,
      handshakeTimeout: handshakeTimeout,
      callTimeout: callTimeout,
    );
    client.nodePaths.listen(paths.add);
    beforeConnect?.call(client);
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

void main() {
  late Duration retry;
  setUp(() {
    retry = E2EClient.p2pRetryInterval;
    E2EClient.p2pRetryInterval = const Duration(hours: 1);
  });
  tearDown(() => E2EClient.p2pRetryInterval = retry);

  test('upgrades to tcp after relay open', () async {
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.paths, [(nodeId: 'A', via: 'gateway'), (nodeId: 'A', via: 'tcp')]);
    expect(f.client.nodeVias, {'A': 'tcp'});
    expect(f.dials, [_endpoint]);

    final hs = f.directs.single.sent
        .map((l) => jsonDecode(l) as Map<String, dynamic>)
        .firstWhere((j) => j['method'] == 'e2e.handshake');
    final chanId = (hs['route'] as Map)['chan_id'] as String;
    expect(chanId, matches(_directChan));

    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    expect(f.node.requests.last.chanId, chanId);

    // The relay channel is closed once its calls settle.
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay close',
    );
    await f.close();
  });

  test('falls back to relay when tcp drops', () async {
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');

    final gate = Completer<void>();
    f.node.gate = gate;
    final inflight = f.client.call('host.info', {'node_id': 'A'});
    await _until(
      () => f.node.requests.any((r) => r.method == 'host.info'),
      reason: 'call reached the node',
    );
    final sw = Stopwatch()..start();
    await f.directs.single.drop();
    await expectLater(inflight, throwsA(anything));
    expect(sw.elapsed, lessThan(const Duration(seconds: 2)));
    f.node.gate = null;
    gate.complete();

    await _until(() => f.paths.length == 3, reason: 'fallback path');
    expect(f.paths.last, (nodeId: 'A', via: 'gateway'));
    expect(f.gw.relayOpenCalls, ['A', 'A']);
    expect(f.client.nodeVias, {'A': 'gateway'});
    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    expect(f.node.requests.last.chanId, 'chan-1');
    await f.close();
  });

  test('switch replays subscriptions and terminal attaches', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = (m, chan) => m != 'transcript.subscribe'
        ? null
        : _directChan.hasMatch(chan)
        ? {
            'sub_id': 's1',
            'from_index': 3,
            'entries': [{}],
          }
        : {
            'sub_id': 's1',
            'from_index': 0,
            'entries': [{}, {}],
          };
    final events = <({String method, Object? params})>[];
    f.beforeConnect = (client) => client.aggregatedEvents.listen(events.add);
    await f.start();

    await f.client.call('transcript.subscribe', {
      'sub_id': 's1',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
    f.node.emitNotification(
      'transcript.delta',
      utf8.encode(
        jsonEncode({
          'sub_id': 's1',
          'from_index': 2,
          'entries': [{}],
        }),
      ),
      chanId: 'chan-0',
    );
    await _until(
      () => events.any((e) => e.method == 'transcript.delta'),
      reason: 'relay delta',
    );
    await f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });
    await f.client.call('terminal.resize', {
      'term_id': 't1',
      'cols': 100,
      'rows': 40,
    });
    await f.client.call('terminal.open', {
      'term_id': 't2',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });
    await f.client.call('terminal.close', {'term_id': 't2'});
    events.clear();

    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');

    final direct = f.node.requests
        .where((r) => _directChan.hasMatch(r.chanId))
        .toList();
    Map<String, dynamic> params(String method) =>
        jsonDecode(
              utf8.decode(direct.singleWhere((r) => r.method == method).params),
            )
            as Map<String, dynamic>;
    expect(params('transcript.subscribe'), {
      'sub_id': 's1',
      'session_id': 's1',
      'have_entries': 3,
    });
    expect(params('terminal.open'), {
      'term_id': 't1',
      'session_id': 's1',
      'cols': 100,
      'rows': 40,
    });
    expect(
      events.any(
        (e) =>
            e.method == 'transcript.delta' &&
            (e.params as Map)['from_index'] == 3,
      ),
      isTrue,
      reason: 'catch-up delta delivered',
    );
    expect(
      events.any(
        (e) =>
            e.method == 'terminal.changed' &&
            (e.params as Map)['node_id'] == 'A',
      ),
      isTrue,
      reason: 'terminal.changed after the switch',
    );
    await f.close();
  });

  test('switch does not reopen handles closed during it', () async {
    final f = _Fleet();
    final closes = <Future<Object?>>[];
    f.onRequest = (m) {
      if (m != 'sessions.list' ||
          !_directChan.hasMatch(f.node.requests.last.chanId)) {
        return;
      }
      // Hold the replies, so the replay runs before the closes are answered.
      final gate = f.node.gate = Completer<void>();
      Future<void>.delayed(const Duration(milliseconds: 300), () {
        f.node.gate = null;
        gate.complete();
      });
      closes
        ..add(f.client.call('transcript.unsubscribe', {'sub_id': 's1'}))
        ..add(f.client.call('terminal.close', {'term_id': 't1'}));
    };
    final events = <({String method, Object? params})>[];
    f.beforeConnect = (client) => client.aggregatedEvents.listen(events.add);
    f.reply = (m, chan) => m == 'transcript.subscribe'
        ? {
            'sub_id': 's1',
            'from_index': 0,
            'entries': [{}],
          }
        : null;
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    await f.start();
    await f.client.call('transcript.subscribe', {
      'sub_id': 's1',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
    await f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });
    events.clear();

    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await Future.wait(closes);
    await _settle();

    // Whatever reached the node last for each handle must close it.
    final direct = [
      for (final r in f.node.requests)
        if (_directChan.hasMatch(r.chanId)) r.method,
    ];
    String lastOf(Set<String> methods) =>
        direct.lastWhere(methods.contains, orElse: () => '');
    expect(
      lastOf({'transcript.subscribe', 'transcript.unsubscribe'}),
      'transcript.unsubscribe',
      reason: 'node left subscribed: $direct',
    );
    expect(
      lastOf({'terminal.open', 'terminal.close'}),
      'terminal.close',
      reason: 'node left attached: $direct',
    );
    expect(
      events.where((e) => e.method == 'transcript.delta'),
      isEmpty,
      reason: 'catch-up delivered for an unsubscribed handle',
    );
    await f.close();
  });

  test('switch has no offline flicker and no duplicate deltas', () async {
    final f = _Fleet();
    final log = <String>[];
    f.onRequest = (m) {
      final chan = f.node.requests.last.chanId;
      if (m == 'sessions.list' && _directChan.hasMatch(chan)) {
        // Covered by the list: must not be delivered.
        f.node.emitNotification(
          'session.event',
          utf8.encode(
            jsonEncode({
              'type': 'updated',
              'session': {'id': 's1', 'status': 'before-list'},
            }),
          ),
          chanId: chan,
        );
      }
    };
    f.beforeConnect = (client) {
      client.sessionReconciles.listen((r) {
        log.add('reconcile ${r.nodeId}');
        for (final s in r.sessions) {
          expect(s['offline'], isNot(true));
          log.add('  ${s['id']}');
        }
      });
      client.nodePaths.listen((p) => log.add('path ${p.via}'));
      client.aggregatedEvents.listen((e) {
        if (e.method != 'session.event') return;
        final s = (e.params as Map)['session'] as Map;
        log.add('event ${s['status']}');
      });
    };
    await f.start();

    await _until(() => log.contains('path tcp'), reason: 'tcp');
    expect(log, ['path gateway', 'reconcile A', '  A:s1', 'path tcp']);

    final direct = f.node.lastChanId!;
    expect(direct, matches(_directChan));
    // The replaced relay link delivers nothing more.
    f.node.emitNotification(
      'session.event',
      utf8.encode(
        jsonEncode({
          'type': 'updated',
          'session': {'id': 's1', 'status': 'old-link'},
        }),
      ),
      chanId: 'chan-0',
    );
    f.node.emitNotification(
      'session.event',
      utf8.encode(
        jsonEncode({
          'type': 'updated',
          'session': {'id': 's1', 'status': 'new-link'},
        }),
      ),
      chanId: direct,
    );
    await _until(() => log.contains('event new-link'), reason: 'new event');
    await _settle();
    expect(log, [
      'path gateway',
      'reconcile A',
      '  A:s1',
      'path tcp',
      'event new-link',
    ]);
    await f.close();
  });

  test('stays on relay when endpoint unreachable', () async {
    final f = _Fleet(reachable: false);
    await f.start();
    await _until(() => f.dials.isNotEmpty, reason: 'dial attempt');
    await _settle();
    expect(f.paths, [(nodeId: 'A', via: 'gateway')]);
    expect(f.client.nodeVias, {'A': 'gateway'});
    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    expect(f.gw.relayCloseCalls, isEmpty);
    await f.close();
  });

  test('no upgrade without gateway p2p capability', () async {
    final f = _Fleet(gatewayP2P: false);
    await f.start();
    await _settle();
    expect(f.dials, isEmpty);
    expect(f.paths, [(nodeId: 'A', via: 'gateway')]);
    await f.close();
  });

  test('plaintext never sends token without valid proof', () async {
    final f = _Fleet(plaintext: true, badMac: true);
    await f.start();
    await _until(
      () => f.directs.isNotEmpty && f.directs.single.closed,
      reason: 'direct link closed',
    );
    await _settle();
    final sent = f.directs.single.sent;
    expect(sent.any((l) => l.contains('token.challenge')), isTrue);
    expect(sent.any((l) => l.contains('token.present')), isFalse);
    expect(sent.any((l) => l.contains(_token)), isFalse);
    expect(f.paths, [(nodeId: 'A', via: 'gateway')]);
    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    await f.close();
  });

  test('plaintext tag and mac match go vector', () {
    final v =
        jsonDecode(
              File('test/e2e/testdata/p2p_admission.json').readAsStringSync(),
            )
            as Map<String, dynamic>;
    final hash = v['token_hash'] as String;
    expect(hashToken(v['token'] as String), hash);
    expect(p2pTag(hash, v['nonce'] as String), v['tag']);
    expect(
      p2pMac(
        hash,
        v['node_id'] as String,
        v['chan_id'] as String,
        v['nonce'] as String,
      ),
      v['mac'],
    );
  });

  test('plaintext never sends the token hash', () async {
    final f = _Fleet(plaintext: true, identifyOpener: true);
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final d = f.directs.single;
    final hash = hashToken(_token);
    expect(d.sent.any((l) => l.contains(hash)), isFalse);

    final msgs = [
      for (final l in d.sent) jsonDecode(l) as Map<String, dynamic>,
    ];
    final chal = msgs.indexWhere((j) => j['method'] == 'token.challenge');
    final present = msgs.indexWhere((j) => j['method'] == 'token.present');
    expect(chal, greaterThanOrEqualTo(0));
    expect(present, greaterThan(chal));
    final cp = msgs[chal]['params'] as Map;
    final nonce = cp['nonce'] as String;
    expect(base64.decode(nonce), hasLength(32));
    expect(base64.encode(base64.decode(nonce)), nonce); // standard, padded
    expect(cp['chan_id'], matches(_directChan));
    expect((msgs[present]['params'] as Map)['token'], _token);
    // Only token.present carries the token.
    expect(
      [
        for (var i = 0; i < d.sent.length; i++)
          if (d.sent[i].contains(_token)) i,
      ],
      [present],
    );
    // The node's node.identify got an immediate method-not-found.
    expect(d.identifyReplies.single.error?.code, -32601);

    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    expect(f.node.requests.last.chanId, cp['chan_id']);
    await f.close();
  });

  test('resume triggers an immediate upgrade attempt', () async {
    final f = _Fleet(reachable: false);
    await f.start();
    await _until(() => f.dials.length == 1, reason: 'first attempt');
    await _settle();
    f.reachable = true;
    resumeDirectLinks(f.client);
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.dials, hasLength(2));
    await f.close();
  });

  test('lose node closes the link', () async {
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {
        'id': 'A',
        'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
        'online': false,
      },
    });
    await _until(() => f.directs.single.closed, reason: 'direct closed');
    await _until(() => f.paths.length == 3, reason: 'lost path');
    expect(f.paths.last, (nodeId: 'A', via: ''));
    expect(f.client.nodeVias, isEmpty);
    await f.close();
  });

  test('gateway loss closes direct links', () async {
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await f.gw.close();
    await _until(() => f.directs.single.closed, reason: 'direct closed');
    await _until(() => f.paths.length == 3, reason: 'lost path');
    expect(f.paths.last, (nodeId: 'A', via: ''));
    await f.client.close();
  });

  test('direct dial connects to a ws endpoint', () async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));
    server.listen((req) async {
      final ws = await WebSocketTransformer.upgrade(req);
      ws.listen((d) => ws.add('{"jsonrpc":"2.0","id":1,"result":"pong"}\n'));
    });
    final link = await WebSocketRpcLink.connectDirect(
      'ws://127.0.0.1:${server.port}/p2p',
    );
    final got = link.incoming.first;
    link.send('{"jsonrpc":"2.0","id":1,"method":"ping"}\n');
    expect((await got).result, 'pong');
    await link.close();
  });

  test('direct dial follows no redirects', () async {
    final target = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => target.close(force: true));
    var reached = false;
    target.listen((req) async {
      reached = true;
      await WebSocketTransformer.upgrade(req);
    });
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));
    server.listen((req) {
      req.response
        ..statusCode = HttpStatus.found
        ..headers.set(
          HttpHeaders.locationHeader,
          'http://127.0.0.1:${target.port}/p2p',
        );
      req.response.close();
    });
    await expectLater(
      WebSocketRpcLink.connectDirect('ws://127.0.0.1:${server.port}/p2p'),
      throwsA(isA<WebSocketException>()),
    );
    expect(reached, isFalse);
  });

  test('a late reply keeps the channel usable', () async {
    final f = _Fleet(callTimeout: const Duration(milliseconds: 200));
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final gate = Completer<void>();
    f.node.gate = gate;
    await expectLater(
      f.client.call('host.info', {'node_id': 'A'}),
      throwsA(isA<TimeoutException>()),
    );
    f.node.gate = null;
    gate.complete(); // the late reply arrives
    await _settle();
    expect(await f.client.call('host.info', {'node_id': 'A'}), {'ok': true});
    await f.close();
  });

  test('a link that drops during the switch never reports tcp', () async {
    final f = _Fleet();
    final gate = Completer<void>();
    f.beforeConnect = (_) => f.node.gate = gate;
    await f.start();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'sessions.list' && _directChan.hasMatch(r.chanId),
      ),
      reason: 'sessions.list on the direct link',
    );
    await f.directs.single.drop();
    f.node.gate = null;
    gate.complete();
    await _until(() => f.paths.length == 2, reason: 'fallback path');
    await _settle();
    expect(f.paths, [
      (nodeId: 'A', via: 'gateway'),
      (nodeId: 'A', via: 'gateway'),
    ]);
    expect(f.client.nodeVias, {'A': 'gateway'});
    await f.close();
  });

  test('a direct link that connects after the deadline is closed', () async {
    final f = _Fleet(handshakeTimeout: const Duration(milliseconds: 300));
    f.onDial = () => Future<void>.delayed(const Duration(milliseconds: 600));
    await f.start();
    await _until(() => f.directs.isNotEmpty, reason: 'late link');
    await _until(() => f.directs.single.closed, reason: 'late link closed');
    expect(f.directs.single.sent, isEmpty);
    expect(f.paths, [(nodeId: 'A', via: 'gateway')]);
    await f.close();
  });

  test('terminal input during a switch waits for its attach', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    var opening = false;
    var early = false;
    Future<Object?>? input;
    f.reply = (m, chan) {
      if (!_directChan.hasMatch(chan)) return null;
      if (m == 'terminal.open') {
        // Sent before the node answered the reattach.
        opening = true;
        input = f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'});
        opening = false;
      } else if (m == 'terminal.input' && opening) {
        early = true;
      }
      return null;
    };
    await f.start();
    await f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });

    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(await input, {'ok': true});
    expect(early, isFalse, reason: 'input reached the node before its attach');
    final direct = [
      for (final r in f.node.requests)
        if (_directChan.hasMatch(r.chanId)) r.method,
    ];
    // Reattached first, before the sessions reconcile; input after it.
    expect(direct.where((m) => m != 'node.identify').first, 'terminal.open');
    expect(
      direct.indexOf('terminal.input'),
      greaterThan(direct.indexOf('terminal.open')),
    );
    await f.close();
  });

  test('terminal output before the sessions reconcile is delivered', () async {
    final f = _Fleet();
    f.onRequest = (m) {
      final chan = f.node.requests.last.chanId;
      if (m != 'sessions.list' || !_directChan.hasMatch(chan)) return;
      for (final method in ['terminal.output', 'terminal.changed']) {
        f.node.emitNotification(
          method,
          utf8.encode(jsonEncode({'term_id': 't1', 'data': 'x'})),
          chanId: chan,
        );
      }
    };
    final events = <String>[];
    f.beforeConnect = (c) => c.events.listen((e) => events.add(e.method));
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await _settle();
    expect(events, contains('terminal.output'));
    // Only output and exits pass before the list; the switch's own
    // terminal.changed is emitted once.
    expect(events.where((m) => m == 'terminal.changed'), hasLength(1));
    await f.close();
  });

  test('an endpoint update retries the upgrade at once', () async {
    const moved = 'ws://node-a.tailnet:7100/p2p';
    final f = _Fleet();
    // Only the new endpoint answers.
    f.onDial = () async {
      if (f.dials.last != moved) throw const SocketException('unreachable');
    };
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'first attempt failed',
    );
    final forged = await generateKeyPair();
    f.gw.pushNotification('node.event', {
      'type': 'updated',
      'node': {
        'id': 'A',
        'label': 'A-box',
        // Ignored for an open node: the pin stays on the opened key.
        'identity_pubkey': base64.encode(forged.publicKey),
        'online': true,
        'capabilities': {'p2p': true},
        'p2p_endpoints': [moved],
      },
    });
    // The retry interval is an hour: only the update can trigger this.
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.dials, [_endpoint, moved]);
    expect(f.client.linkFailures, isEmpty);
    await f.close();
  });

  test('an unchanged update does not retry', () async {
    final f = _Fleet(reachable: false);
    await f.start();
    await _until(() => f.dials.length == 1, reason: 'first attempt');
    await _settle();
    f.gw.pushNotification('node.event', {
      'type': 'updated',
      'node': {
        'id': 'A',
        'label': 'renamed',
        'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
        'online': true,
        'capabilities': {'p2p': true},
        'p2p_endpoints': [_endpoint],
      },
    });
    await _settle();
    expect(f.dials, hasLength(1));
    await f.close();
  });

  test('input for a terminal reopened during a switch is not held', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    var failed = false;
    Future<Object?>? oldInput;
    f.reply = (m, chan) {
      if (!_directChan.hasMatch(chan) || m != 'terminal.open' || failed) {
        return null;
      }
      // The old handle's reattach: its input is held, then the terminal is
      // closed and the reattach fails.
      failed = true;
      oldInput = f.client
          .call('terminal.input', {'term_id': 't1', 'data': 'old'})
          .then<Object?>((r) => r, onError: (Object e) => e);
      unawaited(f.client.call('terminal.close', {'term_id': 't1'}));
      throw RpcError(-32000, 'no such terminal');
    };
    await f.start();
    final open = {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    };
    await f.client.call('terminal.open', open);
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    // Not dropped by the old replay's mark.
    expect(await oldInput, isNot(isA<StateError>()));

    await f.client.call('terminal.open', open);
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'new'}),
      {'ok': true},
    );
    await f.close();
  });

  test(
    'a terminal open in flight during a switch lands on the new link',
    () async {
      final f = _Fleet();
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      final openGate = Completer<void>();
      await f.start();
      f.node.hold = (m, chan) =>
          m == 'terminal.open' && chan == 'chan-0' ? openGate.future : null;
      final open = f.client.call('terminal.open', {
        'term_id': 't1',
        'session_id': 'A:s1',
        'cols': 80,
        'rows': 24,
      });
      await _until(
        () => f.node.requests.any((r) => r.method == 'terminal.open'),
        reason: 'open reached the node',
      );

      dialGate.complete();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      // The relay waits for the open's reply before it closes.
      expect(f.gw.relayCloseCalls, isEmpty);
      openGate.complete();
      expect(await open, {'ok': true});
      expect(
        await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
        {'ok': true},
      );

      final direct = [
        for (final r in f.node.requests)
          if (_directChan.hasMatch(r.chanId)) r.method,
      ];
      expect(direct, contains('terminal.open'));
      expect(
        direct.indexOf('terminal.input'),
        greaterThan(direct.indexOf('terminal.open')),
      );
      await _until(
        () => f.gw.relayCloseCalls.contains('chan-0'),
        reason: 'relay close',
      );
      await f.close();
    },
  );

  test(
    'a terminal closed while its open is in flight is not reopened',
    () async {
      final f = _Fleet();
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      final openGate = Completer<void>();
      await f.start();
      f.node.hold = (m, chan) =>
          m == 'terminal.open' && chan == 'chan-0' ? openGate.future : null;
      final open = f.client.call('terminal.open', {
        'term_id': 't1',
        'session_id': 'A:s1',
        'cols': 80,
        'rows': 24,
      });
      await _until(
        () => f.node.requests.any((r) => r.method == 'terminal.open'),
        reason: 'open reached the node',
      );
      dialGate.complete();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      await f.client.call('terminal.close', {'term_id': 't1'});
      openGate.complete();
      await open;
      await _settle();

      final relay = [
        for (final r in f.node.requests)
          if (r.chanId == 'chan-0') r.method,
      ];
      expect(relay.last, 'terminal.close', reason: '$relay');
      expect(
        f.node.requests.where(
          (r) => r.method == 'terminal.open' && _directChan.hasMatch(r.chanId),
        ),
        isEmpty,
      );
      await f.close();
    },
  );

  test('a replay does not close the attach of a reopen in flight', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final holds = <Completer<void>>[];
    await f.start();
    final open = {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    };
    await f.client.call('terminal.open', open);
    f.node.hold = (m, chan) {
      if (m != 'terminal.open' || !_directChan.hasMatch(chan)) return null;
      return (holds..add(Completer<void>())).last.future;
    };

    dialGate.complete();
    await _until(() => holds.length == 1, reason: 'replay reached the node');
    // Closed and opened again under the same id while the replay is held.
    await f.client.call('terminal.close', {'term_id': 't1'});
    final reopen = f.client.call('terminal.open', open);
    await _until(() => holds.length == 2, reason: 'reopen reached the node');
    holds[0].complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await _settle();
    holds[1].complete();
    expect(await reopen, {'ok': true});

    final direct = [
      for (final r in f.node.requests)
        if (_directChan.hasMatch(r.chanId) && r.method.startsWith('terminal.'))
          r.method,
    ];
    expect(direct, ['terminal.open', 'terminal.close', 'terminal.open']);
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      {'ok': true},
    );
    await f.close();
  });

  test('a lost node\'s handles are not replayed when it returns', () async {
    final f = _Fleet(reachable: false);
    final events = <({String method, Object? params})>[];
    f.beforeConnect = (client) => client.aggregatedEvents.listen(events.add);
    await f.start();
    await f.client.call('transcript.subscribe', {
      'sub_id': 's1',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
    await f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });
    final node = {
      'id': 'A',
      'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
      'capabilities': {'p2p': true},
      'p2p_endpoints': [_endpoint],
    };
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {...node, 'online': false},
    });
    await _until(() => f.paths.last.via == '', reason: 'lost');
    // The attach is reported ended, so the view does not take it for live.
    await _until(
      () => events.any(
        (e) =>
            e.method == 'terminal.exited' &&
            (e.params as Map)['term_id'] == 't1' &&
            (e.params as Map)['reason'] == 'detached',
      ),
      reason: 'terminal.exited',
    );
    await expectLater(
      f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      throwsA(isA<RpcError>()),
    );

    f.reachable = true;
    f.gw.pushNotification('node.event', {
      'type': 'online',
      'node': {...node, 'online': true},
    });
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await _settle();
    final direct = [
      for (final r in f.node.requests)
        if (_directChan.hasMatch(r.chanId)) r.method,
    ];
    expect(direct, isNot(contains('terminal.open')));
    expect(direct, isNot(contains('transcript.subscribe')));
    await f.close();
  });

  test('input held for a reattach fails when the node is lost', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final replayGate = Completer<void>();
    await f.start();
    await f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });
    f.node.hold = (m, chan) =>
        m == 'terminal.open' && _directChan.hasMatch(chan)
        ? replayGate.future
        : null;
    dialGate.complete();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'terminal.open' && _directChan.hasMatch(r.chanId),
      ),
      reason: 'replay reached the node',
    );
    final input = f.client
        .call('terminal.input', {'term_id': 't1', 'data': 'x'})
        .then<Object?>((r) => r, onError: (Object e) => e);
    await _settle();
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {'id': 'A', 'online': false},
    });
    expect(await input, isA<RpcError>());
    replayGate.complete();
    await f.close();
  });

  test(
    'a fallback during the replay after an upgrade replays on the relay',
    () async {
      final f = _Fleet();
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      f.reply = (m, chan) => m == 'transcript.subscribe'
          ? {
              'sub_id': 's1',
              'from_index': 0,
              'entries': [{}],
            }
          : null;
      await f.start();
      await f.client.call('transcript.subscribe', {
        'sub_id': 's1',
        'session_id': 'A:s1',
        'have_entries': 0,
      });
      await f.client.call('terminal.open', {
        'term_id': 't1',
        'session_id': 'A:s1',
        'cols': 80,
        'rows': 24,
      });
      final replayGate = Completer<void>();
      f.node.hold = (m, chan) =>
          m == 'terminal.open' && _directChan.hasMatch(chan)
          ? replayGate.future
          : null;
      dialGate.complete();
      await _until(
        () => f.node.requests.any(
          (r) => r.method == 'terminal.open' && _directChan.hasMatch(r.chanId),
        ),
        reason: 'replay reached the node',
      );
      // Held for the reattach on the dying link, then sent after the replay
      // on the relay.
      final early = f.client
          .call('terminal.input', {'term_id': 't1', 'data': 'early'})
          .then<Object?>((r) => r, onError: (Object e) => e);
      await f.directs.single.drop();
      await _until(() => f.paths.length == 2, reason: 'fallback path');
      replayGate.complete();
      expect(f.paths, [
        (nodeId: 'A', via: 'gateway'),
        (nodeId: 'A', via: 'gateway'),
      ]);
      expect(f.gw.relayOpenCalls, ['A', 'A']);
      expect(await early, {'ok': true});
      expect(
        await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
        {'ok': true},
      );

      final relay = [
        for (final r in f.node.requests)
          if (r.chanId == 'chan-1') r.method,
      ];
      expect(
        relay,
        containsAllInOrder([
          'terminal.open',
          'terminal.input',
          'terminal.input',
        ]),
      );
      expect(relay, contains('transcript.subscribe'));
      expect(
        f.node.requests.where(
          (r) => r.method == 'terminal.input' && _directChan.hasMatch(r.chanId),
        ),
        isEmpty,
      );
      await f.close();
    },
  );

  test('a subscribe in flight during a switch lands on the new link', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = (m, chan) => m == 'transcript.subscribe'
        ? {
            'sub_id': 's1',
            'from_index': 0,
            'entries': [{}],
          }
        : null;
    await f.start();
    final subGate = Completer<void>();
    f.node.hold = (m, chan) =>
        m == 'transcript.subscribe' && chan == 'chan-0' ? subGate.future : null;
    final sub = f.client.call('transcript.subscribe', {
      'sub_id': 's1',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
    await _until(
      () => f.node.requests.any((r) => r.method == 'transcript.subscribe'),
      reason: 'subscribe reached the node',
    );
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    subGate.complete();
    expect(await sub, isA<Map<String, dynamic>>());
    List<Object?> resubs() => [
      for (final r in f.node.requests)
        if (r.method == 'transcript.subscribe' &&
            _directChan.hasMatch(r.chanId))
          jsonDecode(utf8.decode(r.params)),
    ];
    await _until(
      () => resubs().isNotEmpty,
      reason: 'resubscribe on the direct link',
    );
    await _settle();
    expect(resubs(), [
      {'sub_id': 's1', 'session_id': 's1', 'have_entries': 1},
    ]);
    await f.close();
  });

  test('a subscribe unsubscribed in flight is not opened again', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = (m, chan) => m == 'transcript.subscribe'
        ? {
            'sub_id': 's1',
            'from_index': 0,
            'entries': [{}],
          }
        : null;
    await f.start();
    final subGate = Completer<void>();
    f.node.hold = (m, chan) =>
        m == 'transcript.subscribe' && chan == 'chan-0' ? subGate.future : null;
    final sub = f.client.call('transcript.subscribe', {
      'sub_id': 's1',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
    await _until(
      () => f.node.requests.any((r) => r.method == 'transcript.subscribe'),
      reason: 'subscribe reached the node',
    );
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await f.client.call('transcript.unsubscribe', {'sub_id': 's1'});
    subGate.complete();
    await sub;
    await _settle();

    final relay = [
      for (final r in f.node.requests)
        if (r.chanId == 'chan-0') r.method,
    ];
    expect(relay, contains('transcript.unsubscribe'));
    final direct = [
      for (final r in f.node.requests)
        if (_directChan.hasMatch(r.chanId)) r.method,
    ];
    expect(direct, isNot(contains('transcript.subscribe')));
    expect(direct, isNot(contains('transcript.unsubscribe')));
    await f.close();
  });

  test('opens whose direct link drops are sent again on the relay', () async {
    final f = _Fleet();
    f.reply = (m, chan) => m == 'transcript.subscribe'
        ? {
            'sub_id': 's1',
            'from_index': 0,
            'entries': [{}],
          }
        : null;
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final gate = Completer<void>();
    f.node.hold = (m, chan) =>
        (m == 'terminal.open' || m == 'transcript.subscribe') &&
            _directChan.hasMatch(chan)
        ? gate.future
        : null;
    final open = f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });
    final sub = f.client.call('transcript.subscribe', {
      'sub_id': 's1',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
    await _until(
      () =>
          f.node.requests
              .where((r) => _directChan.hasMatch(r.chanId))
              .where(
                (r) =>
                    r.method == 'terminal.open' ||
                    r.method == 'transcript.subscribe',
              )
              .length ==
          2,
      reason: 'opens reached the node',
    );
    await f.directs.single.drop();
    expect(await open, {'ok': true});
    expect(await sub, isA<Map<String, dynamic>>());
    await _until(() => f.paths.length == 3, reason: 'fallback path');
    expect(f.paths.last, (nodeId: 'A', via: 'gateway'));
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      {'ok': true},
    );
    gate.complete();
    await _settle();

    final relay = [
      for (final r in f.node.requests)
        if (r.chanId == 'chan-1') r.method,
    ];
    expect(relay, containsAllInOrder(['terminal.open', 'terminal.input']));
    expect(relay.where((m) => m == 'terminal.open'), hasLength(1));
    expect(relay.where((m) => m == 'transcript.subscribe'), hasLength(1));
    await f.close();
  });

  test('the replaced link closes only after its calls drain', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final callGate = Completer<void>();
    await f.start();
    f.node.hold = (m, chan) =>
        m == 'host.info' && chan == 'chan-0' ? callGate.future : null;
    final inflight = f.client.call('host.info', {'node_id': 'A'});
    await _until(
      () => f.node.requests.any((r) => r.method == 'host.info'),
      reason: 'call reached the node',
    );
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await _settle();
    expect(f.gw.relayCloseCalls, isEmpty);
    callGate.complete();
    expect(await inflight, {'ok': true});
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay close',
    );
    await f.close();
  });

  test('tcp ineligibility is recorded with the reason', () async {
    final g = _Fleet(gatewayP2P: false);
    await g.start();
    await _until(() => g.client.linkFailures.containsKey('A'), reason: 'g');
    expect(g.client.linkFailures['A'], (
      kind: 'tcp',
      reason: 'the gateway does not support direct links',
    ));
    await g.close();

    // An update that drops the endpoints replaces the stale dial failure.
    final f = _Fleet(reachable: false);
    await f.start();
    await _until(
      () =>
          f.client.linkFailures['A']?.reason.startsWith('cannot reach') ??
          false,
      reason: 'dial failure',
    );
    f.gw.pushNotification('node.event', {
      'type': 'updated',
      'node': {
        'id': 'A',
        'label': 'A-box',
        'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
        'online': true,
        'capabilities': {'p2p': true},
        'p2p_endpoints': <String>[],
      },
    });
    await _until(
      () =>
          f.client.linkFailures['A']?.reason ==
          'the node announces no direct endpoints',
      reason: 'latest reason',
    );
    await f.close();
  });

  test('terminal input held for a failed reattach is dropped', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    Future<Object?>? input;
    f.reply = (m, chan) {
      if (_directChan.hasMatch(chan) && m == 'terminal.open') {
        input = f.client
            .call('terminal.input', {'term_id': 't1', 'data': 'x'})
            .then<Object?>((r) => r, onError: (Object e) => e);
        throw RpcError(-32000, 'no such terminal');
      }
      return null;
    };
    await f.start();
    await f.client.call('terminal.open', {
      'term_id': 't1',
      'session_id': 'A:s1',
      'cols': 80,
      'rows': 24,
    });

    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(await input, isA<StateError>());
    expect(
      f.node.requests.where(
        (r) => r.method == 'terminal.input' && _directChan.hasMatch(r.chanId),
      ),
      isEmpty,
    );
    await f.close();
  });

  test('a roster key change does not move the direct pin', () async {
    final f = _Fleet(reachable: false);
    await f.start();
    await _until(() => f.dials.length == 1, reason: 'first attempt');
    // The gateway now claims another key for the open node.
    final forged = await generateKeyPair();
    f.gw.pushNotification('node.event', {
      'type': 'online',
      'node': {
        'id': 'A',
        'label': 'A-box',
        'identity_pubkey': base64.encode(forged.publicKey),
        'online': true,
        'capabilities': {'p2p': true},
        'p2p_endpoints': [_endpoint],
      },
    });
    await _settle();
    f.reachable = true;
    f.client.retryUpgradesNow();
    // The handshake is pinned to the key A was opened with, so it succeeds.
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.client.linkFailures, isEmpty);
    await f.close();
  });

  for (final plaintext in [false, true]) {
    final mode = plaintext ? 'plaintext' : 'e2ee';
    test('$mode: an endpoint serving another node is refused', () async {
      final f = _Fleet(plaintext: plaintext);
      f.onDial = () async => f.node.identifyId = 'B';
      await f.start();
      await _until(
        () => f.client.linkFailures.containsKey('A'),
        reason: 'failure recorded',
      );
      expect(f.client.linkFailures['A'], (
        kind: 'tcp',
        reason: 'endpoint $_endpoint served node "B", expected "A"',
      ));
      expect(f.directs.single.closed, isTrue);
      expect(f.paths, [(nodeId: 'A', via: 'gateway')]);
      expect(f.client.nodeVias, {'A': 'gateway'});
      await f.close();
    });
  }

  test('e2ee: an endpoint reporting another identity key is refused', () async {
    final f = _Fleet();
    final other = await generateKeyPair();
    f.onDial = () async => f.node.identifyPub = base64.encode(other.publicKey);
    await f.start();
    await _until(
      () => f.client.linkFailures.containsKey('A'),
      reason: 'failure recorded',
    );
    expect(f.client.linkFailures['A']?.reason, contains('identity key'));
    expect(f.directs.single.closed, isTrue);
    expect(f.client.nodeVias, {'A': 'gateway'});
    await f.close();
  });

  test('failure reasons tell unreachable from timed out', () async {
    final u = _Fleet(reachable: false);
    await u.start();
    await _until(() => u.client.linkFailures.containsKey('A'), reason: 'u');
    expect(
      u.client.linkFailures['A']?.reason,
      startsWith('cannot reach $_endpoint'),
    );
    // Cleared once the node is on a direct link.
    u.reachable = true;
    u.client.retryUpgradesNow();
    await _until(() => u.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(u.client.linkFailures, isEmpty);
    await u.close();

    final c = _Fleet(handshakeTimeout: const Duration(milliseconds: 200));
    c.onDial = () => Future<void>.delayed(const Duration(milliseconds: 400));
    await c.start();
    await _until(() => c.client.linkFailures.containsKey('A'), reason: 'c');
    expect(
      c.client.linkFailures['A']?.reason,
      'connecting to $_endpoint timed out; check the tailnet ACL and the port',
    );
    await c.close();

    final h = _Fleet(handshakeTimeout: const Duration(milliseconds: 200));
    // The relay handshake completes; the direct one is held.
    h.onDial = () async => h.node.handshakeGate = Completer<void>();
    await h.start();
    await _until(() => h.client.linkFailures.containsKey('A'), reason: 'h');
    expect(
      h.client.linkFailures['A']?.reason,
      'handshake with $_endpoint timed out; check the tailnet ACL and the port',
    );
    h.node.handshakeGate!.complete();
    await h.close();
  });

  test('a lost node forgets its failure', () async {
    final f = _Fleet(reachable: false);
    await f.start();
    await _until(() => f.client.linkFailures.containsKey('A'), reason: 'f');
    final changes = <String>[];
    f.client.linkFailureChanges.listen(changes.add);
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {'id': 'A', 'online': false},
    });
    await _until(() => f.client.linkFailures.isEmpty, reason: 'cleared');
    await _settle();
    expect(changes, ['A']);
    await f.close();
  });

  test('plaintext admission stops when the client closes', () async {
    final f = _Fleet(plaintext: true);
    f.onDial = () => f.client.close();
    await f.start();
    await _until(
      () => f.directs.isNotEmpty && f.directs.single.closed,
      reason: 'link closed',
    );
    expect(f.directs.single.sent, isEmpty);
    await f.gw.close();
  });
}
