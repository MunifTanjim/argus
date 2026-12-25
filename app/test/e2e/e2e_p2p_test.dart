import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:argus/e2e/e2e.dart';
import 'package:argus/state/gateway.dart' show resumeDirectLinks;
import 'package:argus/transport/connection.dart' show RpcLink;
import 'package:argus/transport/jsonrpc.dart' show RpcError, RpcMessage;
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
  void Function(String method, Uint8List params)? onRequest;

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
      onRequest?.call(m, p);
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

typedef _Event = ({String method, Object? params});

bool _isDirect(String chanId) => _directChan.hasMatch(chanId);

/// The methods [f]'s node received on the channels [where] accepts, in order.
List<String> _methodsOn(_Fleet f, bool Function(String chanId) where) => [
  for (final r in f.node.requests)
    if (where(r.chanId)) r.method,
];

Map<String, Object?> _openParams(String term) => {
  'term_id': term,
  'session_id': 'A:s1',
  'cols': 80,
  'rows': 24,
};

Map<String, Object?> _subParams(String sub) => {
  'sub_id': sub,
  'session_id': 'A:s1',
  'have_entries': 0,
};

Object? _subReply(String method, String chanId) =>
    method == 'transcript.subscribe'
    ? {'sub_id': 's', 'from_index': 0, 'entries': <Object?>[]}
    : null;

List<int> _deltaBody(String sub, int from) => utf8.encode(
  jsonEncode({'sub_id': sub, 'from_index': from, 'entries': <Object?>[]}),
);

/// Sends a delta through the node session [chanId] took last.
void _delta(_Fleet f, String sub, int from, {String? chanId}) =>
    f.node.emitNotification(
      'transcript.delta',
      _deltaBody(sub, from),
      chanId: chanId,
    );

/// The from_index of each delivered delta for [sub], in order.
List<int> _deltas(List<_Event> events, String sub) => [
  for (final e in events)
    if (e.method == 'transcript.delta' && (e.params as Map)['sub_id'] == sub)
      (e.params as Map)['from_index'] as int,
];

const _sessionEvent = {
  'type': 'updated',
  'session': {'id': 's1', 'status': 'idle'},
};

/// Gap helpers for [f]: unsubscribes wait on [frees] while [holdFrees] is
/// set, and [extraHold] holds other requests.
class _GapFleet {
  _GapFleet(this.f) {
    f.beforeConnect = (c) {
      c.aggregatedEvents.listen((e) {
        if (e.method == 'session.event') sessionEvents++;
      });
      c.sessionReconciles.listen(reconciles.add);
      f.node.hold = (m, chan) {
        if (holdFrees && m == 'transcript.unsubscribe') {
          final c = Completer<void>();
          frees.add(c);
          return c.future;
        }
        return extraHold?.call(m, chan);
      };
    };
  }

  final _Fleet f;
  bool holdFrees = false;
  final frees = <Completer<void>>[];
  Future<void>? Function(String method, String chanId)? extraHold;
  int sessionEvents = 0;
  final reconciles = <NodeSessions>[];
  int listsBefore = 0;

  int lists() =>
      f.node.requests.where((r) => r.method == 'sessions.list').length;

  /// Has the node skip notifications on [chanId]'s session.
  void gap(String chanId) {
    holdFrees = true;
    f.node.emitAfterLoss(chanId, 4, 'transcript.delta', _deltaBody('s1', 9));
  }

  /// Subscribes s1, then skips notifications with the unsubscribe that
  /// follows held.
  Future<void> gapWithFreeHeld() async {
    await f.client.call('transcript.subscribe', _subParams('s1'));
    await _settle();
    sessionEvents = 0;
    listsBefore = lists();
    gap('chan-0');
    await _until(() => frees.isNotEmpty, reason: 'unsubscribe sent');
  }
}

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

  test('relay.closed for the replaced relay keeps the node on tcp', () async {
    final f = _Fleet();
    final dial = Completer<void>();
    f.onDial = () => dial.future;
    await f.start();
    // A call left pending on the relay keeps it open past the switch.
    f.node.silent.add('host.info');
    Object? failed;
    unawaited(
      f.client
          .call('host.info', {'node_id': 'A'})
          .then<void>((_) {}, onError: (Object e) => failed = e),
    );
    await _until(
      () => f.node.requests.any((r) => r.method == 'host.info'),
      reason: 'pending relay call',
    );
    dial.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(failed, isNull);

    f.gw.pushNotification('relay.closed', {'chan_id': 'chan-0'});
    // The gateway's reply comes after the notice, so the notice is handled.
    await f.client.call('ping');
    expect(failed, isNotNull, reason: 'call on the dropped relay');
    expect(f.paths, [(nodeId: 'A', via: 'gateway'), (nodeId: 'A', via: 'tcp')]);
    expect(f.client.nodeVias, {'A': 'tcp'});
    expect(f.gw.relayOpenCalls, ['A']);
    expect(f.gw.relayCloseCalls, isEmpty);
    final list = await f.client.call('sessions.list') as List;
    expect((list.single as Map)['id'], 'A:s1');
    await f.close();
  });

  test('relay.closed for the standby relay fails the fallback', () async {
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');

    f.node.silent.add('node.identify');
    f.reachable = false;
    await f.directs.single.drop();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'node.identify' && r.chanId == 'chan-1',
      ),
      reason: 'identify on the standby relay',
    );

    f.gw.pushNotification('relay.closed', {'chan_id': 'chan-1'});
    // Fails now, not at the call timeout.
    await _until(() => f.paths.length == 3, reason: 'fallback failed');
    expect(f.paths.last, (nodeId: 'A', via: ''));
    expect(f.client.nodeVias, isEmpty);
    await f.client.call('ping');
    expect(f.gw.relayCloseCalls, isNot(contains('chan-1')));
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

  group('relay fallback retries', () {
    late Duration min, max;
    setUp(() {
      min = E2EClient.fallbackRetryMin;
      max = E2EClient.fallbackRetryMax;
      E2EClient.fallbackRetryMin = const Duration(milliseconds: 20);
      E2EClient.fallbackRetryMax = const Duration(milliseconds: 40);
    });
    tearDown(() {
      E2EClient.fallbackRetryMin = min;
      E2EClient.fallbackRetryMax = max;
    });

    test('retries the relay after a failed fallback', () async {
      final f = _Fleet();
      await f.start();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      f.gw.failRelayOpens = 1 << 30;
      await f.directs.single.drop();
      // The node has no link while the relay is retried.
      await _until(() => f.paths.last.via == '', reason: 'no link');
      await _until(
        () => f.gw.relayOpenCalls.length >= 3,
        reason: 'relay retried',
      );
      expect(f.client.nodeVias, isEmpty);
      f.gw.failRelayOpens = 0;
      await _until(
        () => f.paths.last.via == 'gateway',
        reason: 'back on the relay',
      );
      expect(f.paths, [
        (nodeId: 'A', via: 'gateway'),
        (nodeId: 'A', via: 'tcp'),
        (nodeId: 'A', via: ''),
        (nodeId: 'A', via: 'gateway'),
      ]);
      expect(f.client.nodeVias, {'A': 'gateway'});
      final list = await f.client.call('sessions.list') as List;
      expect((list.single as Map)['id'], 'A:s1');
      await f.close();
    });

    // Go's fallBack ignores roster resets: news of the node neither restarts
    // nor stretches the relay retry wait.
    test('roster updates do not stretch the relay retry wait', () async {
      E2EClient.fallbackRetryMin = const Duration(milliseconds: 300);
      E2EClient.fallbackRetryMax = const Duration(seconds: 10);
      final f = _Fleet();
      await f.start();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      f.gw.failRelayOpens = 1;
      await f.directs.single.drop();
      await _until(
        () => f.gw.relayOpenCalls.length == 2,
        reason: 'first fallback failed',
      );
      final sw = Stopwatch()..start();
      for (var i = 0; i < 4; i++) {
        f.gw.pushNotification('node.event', {
          'type': 'updated',
          'node': {
            'id': 'A',
            'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
            'online': true,
            'capabilities': {'p2p': true},
            'p2p_endpoints': [_endpoint],
          },
        });
        await Future<void>.delayed(const Duration(milliseconds: 50));
      }
      await _until(
        () => f.paths.last.via == 'gateway',
        reason: 'back on the relay',
      );
      expect(sw.elapsed, lessThan(const Duration(milliseconds: 700)));
      await f.close();
    });

    test('stops retrying once the node goes offline', () async {
      final f = _Fleet();
      await f.start();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      f.gw.failRelayOpens = 1 << 30;
      await f.directs.single.drop();
      await _until(
        () => f.gw.relayOpenCalls.length >= 3,
        reason: 'relay retried',
      );
      f.gw.pushNotification('node.event', {
        'type': 'offline',
        'node': {
          'id': 'A',
          'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
          'online': false,
        },
      });
      await _until(() => f.paths.last.via == '', reason: 'lost path');
      await _settle();
      final opens = f.gw.relayOpenCalls.length;
      await _settle();
      expect(f.gw.relayOpenCalls, hasLength(opens));
      await f.close();
    });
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

  test(
    'an endpoint update during identify waits for the resume token',
    () async {
      const moved = 'ws://node-a.tailnet:7100/p2p';
      final f = _Fleet();
      final identifyGate = Completer<void>();
      f.beforeConnect = (_) => f.node.hold = (m, chan) =>
          m == 'node.identify' && chan == 'chan-0' ? identifyGate.future : null;
      await f.start();
      f.gw.pushNotification('node.event', {
        'type': 'updated',
        'node': {
          'id': 'A',
          'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
          'online': true,
          'capabilities': {'p2p': true},
          'p2p_endpoints': [moved],
        },
      });
      await _settle();
      expect(f.dials, isEmpty, reason: 'upgrade began before identify replied');
      identifyGate.complete();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      expect(f.node.resumes.map((r) => r['token']), ['tok-1']);
      await f.close();
    },
  );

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

  test('node.identify is the first frame before a waiting call', () async {
    final f = _Fleet(reachable: false);
    await f.start();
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
    final before = f.node.requests.length;
    final handshake = f.node.handshakeGate = Completer<void>();
    f.gw.pushNotification('node.event', {
      'type': 'online',
      'node': {...node, 'online': true},
    });
    await _until(
      () => f.client.openingNodeIds.contains('A'),
      reason: 'reopening',
    );
    final call = f.client.call('host.info', {'node_id': 'A'});
    await _settle();
    handshake.complete();
    expect(await call, {'ok': true});
    final after = [for (final r in f.node.requests.skip(before)) r.method];
    expect(after.first, 'node.identify');
    expect(after, contains('host.info'));
    await f.close();
  });

  test('tcp ineligibility is recorded with the reason', () async {
    final g = _Fleet(gatewayP2P: false);
    await g.start();
    await _until(() => g.client.linkFailures.containsKey('A'), reason: 'g');
    expect(g.client.linkFailures['A'], (
      kind: 'tcp',
      reason: 'the gateway does not support direct links',
      hostKey: null,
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
        hostKey: null,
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
  test('switch resumes the session', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final events = <_Event>[];
    f.beforeConnect = (c) => c.aggregatedEvents.listen(events.add);
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    await f.client.call('terminal.open', _openParams('t1'));
    _delta(f, 's1', 1, chanId: 'chan-0');
    await _until(() => _deltas(events, 's1').length == 1, reason: 'delta');

    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    // The relay's token, from its identify; the delta was its first note.
    expect(f.node.resumes, [
      {'token': 'tok-1', 'last_seq': 1},
    ]);
    _delta(f, 's1', 2);
    await _until(() => _deltas(events, 's1').length == 2, reason: 'delta');
    expect(_deltas(events, 's1'), [1, 2]);
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      {'ok': true},
    );
    final direct = _methodsOn(f, _isDirect);
    expect(direct, isNot(contains('terminal.open')));
    expect(direct, isNot(contains('transcript.subscribe')));
    expect(direct.last, 'terminal.input');
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay close',
    );
    expect(f.node.ends, 0, reason: 'a retired link does not end the session');
    await f.close();
  });

  test('switch keeps long call', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final callGate = Completer<void>();
    await f.start();
    f.node.hold = (m, chan) =>
        m == 'host.info' && chan == 'chan-0' ? callGate.future : null;
    final slow = f.client.call('host.info', {'node_id': 'A'});
    await _until(
      () => f.node.requests.any((r) => r.method == 'host.info'),
      reason: 'call reached the node',
    );
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    // No settle deadline closes the relay while the call runs; it closes
    // once the call finishes.
    await Future<void>.delayed(const Duration(seconds: 1));
    expect(f.gw.relayCloseCalls, isEmpty);
    callGate.complete();
    expect(await slow, {'ok': true});
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay close',
    );
    await f.close();
  });

  test('terminal output streams whole across a switch', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final events = <_Event>[];
    f.beforeConnect = (c) => c.aggregatedEvents.listen(events.add);
    await f.start();
    await f.client.call('terminal.open', _openParams('t1'));
    final resumeGate = Completer<void>();
    f.node.hold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    final sent = StringBuffer();
    final ticker = Timer.periodic(const Duration(milliseconds: 1), (_) {
      final chunk = '${sent.length},';
      sent.write(chunk);
      f.node.emitNotification(
        'terminal.output',
        utf8.encode(jsonEncode({'term_id': 't1', 'data': chunk})),
        chanId: 'chan-0',
      );
    });
    String got() => [
      for (final e in events)
        if (e.method == 'terminal.output' &&
            (e.params as Map)['term_id'] == 't1')
          (e.params as Map)['data'] as String,
    ].join();
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    await Future<void>.delayed(const Duration(milliseconds: 100));
    resumeGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await Future<void>.delayed(const Duration(milliseconds: 100));
    ticker.cancel();
    await _until(() => got().length >= sent.length, reason: 'output');
    await _settle();
    expect(got(), sent.toString());
    await f.close();
  });

  test('a held open fails when the node is lost', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    await f.start();
    final resumeGate = Completer<void>();
    f.node.hold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    final sub = f.client.call('transcript.subscribe', _subParams('s2'));
    var settled = false;
    unawaited(
      sub.then((_) {}, onError: (_) {}).whenComplete(() => settled = true),
    );
    await _settle();
    expect(settled, isFalse, reason: 'subscribe ran during the switch');
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {
        'id': 'A',
        'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
        'online': false,
      },
    });
    await expectLater(
      sub,
      throwsA(anything),
    ).timeout(const Duration(seconds: 2));
    expect(
      f.node.requests.where((r) => r.method == 'transcript.subscribe'),
      isEmpty,
    );
    resumeGate.complete();
    await f.close();
  });

  test('subscribe during switch has no gap', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final events = <_Event>[];
    f.beforeConnect = (c) => c.aggregatedEvents.listen(events.add);
    await f.start();
    final resumeGate = Completer<void>();
    f.node.hold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    // The node's session sends deltas throughout the switch.
    var n = 0;
    final ticker = Timer.periodic(
      const Duration(milliseconds: 5),
      (_) => _delta(f, 's1', ++n, chanId: 'chan-0'),
    );
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    final sub = f.client.call('transcript.subscribe', _subParams('s2'));
    await _settle();
    expect(
      f.node.requests.where((r) => r.method == 'transcript.subscribe'),
      isEmpty,
      reason: 'subscribe sent during the switch',
    );
    resumeGate.complete();
    expect(await sub, isA<Map<String, dynamic>>());
    final direct = _methodsOn(f, _isDirect);
    expect(
      direct,
      containsAllInOrder(['channel.resume', 'transcript.subscribe']),
    );
    await _settle();
    ticker.cancel();
    await _until(() => _deltas(events, 's1').length >= n, reason: 'deltas');
    await _settle();
    expect(_deltas(events, 's1'), [for (var i = 1; i <= n; i++) i]);
    await f.close();
  });

  test('late old-link frame dropped', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final events = <_Event>[];
    f.beforeConnect = (c) => c.aggregatedEvents.listen(events.add);
    final callGate = Completer<void>();
    await f.start();
    // A call in flight keeps the relay open after the switch.
    f.node.hold = (m, chan) =>
        m == 'host.info' && chan == 'chan-0' ? callGate.future : null;
    final slow = f.client.call('host.info', {'node_id': 'A'});
    await _until(
      () => f.node.requests.any((r) => r.method == 'host.info'),
      reason: 'call reached the node',
    );
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.node.resumes, hasLength(1));
    _delta(f, 's1', 7);
    await _until(() => _deltas(events, 's1').isNotEmpty, reason: 'delta');
    final seq = f.node.sessionSeq(f.node.lastChanId!);
    // Numbered like the one delivered, then past it: the retired link
    // delivers neither.
    f.node.sendNote('chan-0', 'transcript.delta', seq, _deltaBody('s1', 7));
    f.node.sendNote('chan-0', 'transcript.delta', seq + 1, _deltaBody('s1', 8));
    await _settle();
    expect(_deltas(events, 's1'), [7]);
    callGate.complete();
    expect(await slow, {'ok': true});
    await f.close();
  });

  test('input not lost across switch', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    await f.start();
    await f.client.call('terminal.open', _openParams('t1'));
    final resumeGate = Completer<void>();
    f.node.hold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    var typing = true;
    var n = 0;
    final typed = () async {
      while (typing) {
        await f.client.call('terminal.input', {'term_id': 't1', 'data': '$n'});
        n++;
        await Future<void>.delayed(const Duration(milliseconds: 2));
      }
    }();
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    await Future<void>.delayed(const Duration(milliseconds: 100));
    resumeGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await Future<void>.delayed(const Duration(milliseconds: 100));
    typing = false;
    await typed;

    final inputs = [
      for (final r in f.node.requests)
        if (r.method == 'terminal.input')
          (
            chan: r.chanId,
            data: (jsonDecode(utf8.decode(r.params)) as Map)['data'],
          ),
    ];
    expect(inputs.map((i) => i.data), [for (var i = 0; i < n; i++) '$i']);
    expect(inputs.any((i) => i.chan == 'chan-0'), isTrue);
    expect(inputs.any((i) => _isDirect(i.chan)), isTrue);
    await f.close();
  });

  test('failed resume takes node loss', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final events = <_Event>[];
    final reconciles = <NodeSessions>[];
    f.beforeConnect = (c) {
      c.aggregatedEvents.listen(events.add);
      c.sessionReconciles.listen(reconciles.add);
    };
    await f.start();
    f.node.refuseResume = true;
    await f.client.call('transcript.subscribe', _subParams('s1'));
    await f.client.call('terminal.open', _openParams('t1'));

    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(
      f.node.requests.where((r) => r.method == 'channel.resume'),
      hasLength(1),
    );
    expect(
      events.any(
        (e) =>
            e.method == 'terminal.exited' &&
            (e.params as Map)['term_id'] == 't1' &&
            (e.params as Map)['reason'] == 'detached',
      ),
      isTrue,
    );
    expect(reconciles, hasLength(1));
    expect(reconciles.single.nodeId, 'A');
    expect(reconciles.single.sessions.map((s) => s['id']), ['A:s1']);
    await _until(() => f.node.ends == 1, reason: 'old session ended');
    expect(_methodsOn(f, (c) => c == 'chan-0'), contains('channel.end'));
    await expectLater(
      f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      throwsA(isA<RpcError>()),
    );
    // The new link's own session carries on.
    _delta(f, 's9', 1);
    await _until(() => _deltas(events, 's9').isNotEmpty, reason: 'delta');
    expect(_deltas(events, 's9'), [1]);
    await f.close();
  });

  test('a seq gap takes node loss and lists sessions again', () async {
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final events = <_Event>[];
    final reconciles = <NodeSessions>[];
    f.beforeConnect = (c) {
      c.aggregatedEvents.listen(events.add);
      c.sessionReconciles.listen(reconciles.add);
    };
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    await f.client.call('terminal.open', _openParams('t1'));
    int lists() =>
        f.node.requests.where((r) => r.method == 'sessions.list').length;
    final listsBefore = lists();
    final seq = f.node.sessionSeq('chan-0');
    f.node.sendNote('chan-0', 'transcript.delta', seq + 5, _deltaBody('s1', 9));
    await _until(() => reconciles.isNotEmpty, reason: 'reconcile');
    expect(lists(), listsBefore + 1);
    expect(reconciles.single.sessions.map((s) => s['id']), ['A:s1']);
    expect(_deltas(events, 's1'), isEmpty);
    expect(
      events.any(
        (e) =>
            e.method == 'terminal.exited' &&
            (e.params as Map)['term_id'] == 't1' &&
            (e.params as Map)['reason'] == 'detached',
      ),
      isTrue,
    );
    // Later notifications go through.
    f.node.sendNote('chan-0', 'transcript.delta', seq + 6, _deltaBody('s9', 1));
    await _until(() => _deltas(events, 's9').isNotEmpty, reason: 'delta');
    await f.close();
  });

  test('a seq gap ends the dropped handles on the node', () async {
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    final openGate = Completer<void>();
    f.node.hold = (m, chan) => m == 'terminal.open' ? openGate.future : null;
    final open = f.client.call('terminal.open', _openParams('t1'));
    await _until(
      () => f.node.requests.any((r) => r.method == 'terminal.open'),
      reason: 'open reached the node',
    );
    final seq = f.node.sessionSeq('chan-0');
    f.node.sendNote('chan-0', 'transcript.delta', seq + 5, _deltaBody('s1', 9));
    List<Object?> paramsOf(String method) => [
      for (final r in f.node.requests)
        if (r.method == method) jsonDecode(utf8.decode(r.params)),
    ];
    await _until(
      () => paramsOf('transcript.unsubscribe').isNotEmpty,
      reason: 'unsubscribe',
    );
    expect(paramsOf('transcript.unsubscribe'), [
      {'sub_id': 's1'},
    ]);
    expect(paramsOf('terminal.close'), isEmpty);
    openGate.complete();
    await expectLater(open, throwsA(anything));
    await _until(() => paramsOf('terminal.close').isNotEmpty, reason: 'close');
    expect(paramsOf('terminal.close'), [
      {'term_id': 't1'},
    ]);
    await f.close();
  });

  test(
    'a session event streamed right behind the handshake is delivered',
    () async {
      final f = _Fleet(gatewayP2P: false);
      final events = <_Event>[];
      f.beforeConnect = (c) {
        f.node.snapshotEvent = _json(_sessionEvent);
        c.aggregatedEvents.listen(events.add);
      };
      await f.start();
      await _until(
        () => events.any((e) => e.method == 'session.event'),
        reason: 'snapshot delivered',
      );
      await f.close();
    },
  );

  test('a seq gap holds notifications until its list replies', () async {
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final g = _GapFleet(f);
    await f.start();
    await g.gapWithFreeHeld();
    f.node.emitNotification('session.event', _json(_sessionEvent));
    await _settle();
    expect(g.sessionEvents, 0, reason: 'session event while a free is held');
    expect(g.reconciles, isEmpty, reason: 'listed while a free is held');
    expect(g.lists(), g.listsBefore);
    g.frees.removeAt(0).complete();
    await _until(() => g.reconciles.isNotEmpty, reason: 'reconcile');
    expect(g.sessionEvents, 0, reason: 'the list covers held session events');
    await f.close();
  });

  test('a seq gap lists once an open in flight has been freed', () async {
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final g = _GapFleet(f);
    final subGate = Completer<void>();
    g.extraHold = (m, chan) =>
        m == 'transcript.subscribe' ? subGate.future : null;
    await f.start();
    final sub = f.client.call('transcript.subscribe', _subParams('s1'));
    await _until(
      () => f.node.requests.any((r) => r.method == 'transcript.subscribe'),
      reason: 'subscribe sent',
    );
    g.listsBefore = g.lists();
    g.gap('chan-0');
    await _settle();
    subGate.complete();
    await expectLater(sub, throwsA(anything));
    await _until(() => g.frees.isNotEmpty, reason: 'unsubscribe sent');
    await _settle();
    expect(g.lists(), g.listsBefore, reason: 'listed before the free replied');
    g.frees.removeAt(0).complete();
    await _until(() => g.lists() == g.listsBefore + 1, reason: 'listed');
    await f.close();
  });

  test('a switch waits for a seq gap to recover', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final g = _GapFleet(f);
    await f.start();
    await g.gapWithFreeHeld();
    dialGate.complete();
    await _until(() => f.directs.isNotEmpty, reason: 'dialed');
    await _settle();
    await _settle();
    expect(
      f.node.requests.where((r) => r.method == 'channel.resume'),
      isEmpty,
      reason: 'resume sent while the gap\'s unsubscribe is in flight',
    );
    f.node.emitNotification('session.event', _json(_sessionEvent));
    await _settle();
    expect(g.sessionEvents, 0, reason: 'session event while a free is held');
    g.frees.removeAt(0).complete();
    await _until(() => g.reconciles.isNotEmpty, reason: 'reconcile');
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await f.close();
  });

  test('a seq gap during a switch keeps the new link holding', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final g = _GapFleet(f);
    final resumeGate = Completer<void>();
    g.extraHold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    g.gap('chan-0');
    await _until(() => g.frees.isNotEmpty, reason: 'unsubscribe sent');
    final relayLists = _methodsOn(
      f,
      (c) => c == 'chan-0',
    ).where((m) => m == 'sessions.list').length;
    resumeGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    f.node.emitNotification('session.event', _json(_sessionEvent));
    await _settle();
    expect(g.sessionEvents, 0, reason: 'session event while a free is held');
    g.frees.removeAt(0).complete();
    await _until(() => g.reconciles.isNotEmpty, reason: 'reconcile');
    expect(
      _methodsOn(f, _isDirect),
      contains('sessions.list'),
      reason: 'listed on the new link',
    );
    expect(
      _methodsOn(
        f,
        (c) => c == 'chan-0',
      ).where((m) => m == 'sessions.list').length,
      relayLists,
      reason: 'listed on the retired relay',
    );
    await f.close();
  });

  test('a seq gap lists only once a switch in progress settles', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final g = _GapFleet(f);
    final resumeGate = Completer<void>();
    g.extraHold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    final relayLists = _methodsOn(
      f,
      (c) => c == 'chan-0',
    ).where((m) => m == 'sessions.list').length;
    g.gap('chan-0');
    await _until(() => g.frees.isNotEmpty, reason: 'unsubscribe sent');
    g.frees.removeAt(0).complete();
    await _settle();
    expect(
      _methodsOn(
        f,
        (c) => c == 'chan-0',
      ).where((m) => m == 'sessions.list').length,
      relayLists,
      reason: 'listed on the old link while the switch was in progress',
    );
    resumeGate.complete();
    await _until(() => g.reconciles.isNotEmpty, reason: 'reconcile');
    expect(_methodsOn(f, _isDirect), contains('sessions.list'));
    await f.close();
  });

  test('a node lost during a seq gap drops what it held', () async {
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final g = _GapFleet(f);
    await f.start();
    await g.gapWithFreeHeld();
    f.node.emitNotification('session.event', _json(_sessionEvent));
    await _settle();
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {'id': 'A', 'online': false},
    });
    await _until(() => f.client.connectedNodeIds.isEmpty, reason: 'lost');
    g.frees.removeAt(0).complete();
    await _settle();
    await _settle();
    expect(g.sessionEvents, 0, reason: 'a lost node brought a session back');
    await f.close();
  });

  test('a second seq gap keeps the hold until its own list', () async {
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final g = _GapFleet(f);
    final lists = <Completer<void>>[];
    g.extraHold = (m, chan) {
      if (m != 'sessions.list') return null;
      final c = Completer<void>();
      lists.add(c);
      return c.future;
    };
    await f.start();
    await g.gapWithFreeHeld();
    await f.client.call('transcript.subscribe', _subParams('s2'));
    g.frees.removeAt(0).complete();
    await _until(() => lists.length == 1, reason: 'first list sent');
    g.gap('chan-0');
    await _until(() => g.frees.isNotEmpty, reason: 'second unsubscribe');
    lists[0].complete();
    await _settle();
    expect(g.reconciles, isEmpty, reason: 'the first gap\'s list reconciled');
    f.node.emitNotification('session.event', _json(_sessionEvent));
    await _settle();
    expect(g.sessionEvents, 0, reason: 'released before the second list');
    g.frees.removeAt(0).complete();
    await _until(() => lists.length == 2, reason: 'second list sent');
    lists[1].complete();
    await _until(() => g.reconciles.length == 1, reason: 'reconcile');
    await f.close();
  });

  test('a seq gap hold past its cap reopens the node', () async {
    final cap = E2EClient.maxHeldBytes;
    E2EClient.maxHeldBytes = 1 << 10;
    addTearDown(() => E2EClient.maxHeldBytes = cap);
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final g = _GapFleet(f);
    await f.start();
    await g.gapWithFreeHeld();
    for (var i = 0; i < 20; i++) {
      _delta(f, 's' * 100, i);
    }
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay closed',
    );
    await _until(() => f.gw.relayOpenCalls.length == 2, reason: 'reopened');
    await f.close();
  });

  test('a standby hold past its cap drops the link and its switch', () async {
    final cap = E2EClient.maxHeldBytes;
    E2EClient.maxHeldBytes = 1 << 10;
    addTearDown(() => E2EClient.maxHeldBytes = cap);
    final f = _Fleet();
    final resumeGate = Completer<void>();
    addTearDown(() {
      if (!resumeGate.isCompleted) resumeGate.complete();
    });
    f.beforeConnect = (_) {
      f.node.hold = (m, chan) =>
          m == 'channel.resume' ? resumeGate.future : null;
    };
    await f.start();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    final direct = f.node.requests
        .lastWhere((r) => r.method == 'channel.resume')
        .chanId;
    for (var i = 0; i < 20; i++) {
      _delta(f, 's' * 100, i, chanId: direct);
    }
    // Well before the resume call would time out.
    await _until(
      () => f.gw.relayOpenCalls.length == 2,
      timeout: const Duration(seconds: 2),
      reason: 'reopened',
    );
    await f.close();
  });

  test('a refused resume\'s list leaves a later gap\'s hold on', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final events = <_Event>[];
    final lists = <Completer<void>>[];
    f.beforeConnect = (c) {
      c.aggregatedEvents.listen(events.add);
      f.node.hold = (m, chan) {
        if (m != 'sessions.list' || !_isDirect(chan)) return null;
        final h = Completer<void>();
        lists.add(h);
        return h.future;
      };
    };
    E2EClient.beforeListFresh = () async {
      final direct = f.node.lastChanId!;
      f.node.emitAfterLoss(direct, 4, 'transcript.delta', _deltaBody('s8', 1));
      await _until(() => lists.length == 1, reason: 'gap listed');
      _delta(f, 's9', 1, chanId: direct);
      await _settle();
    };
    addTearDown(() => E2EClient.beforeListFresh = null);
    await f.start();
    f.node.refuseResume = true;
    dialGate.complete();
    await _until(() => lists.length == 2, reason: 'refused resume listed');
    lists[1].complete();
    await _settle();
    expect(
      _deltas(events, 's9'),
      isEmpty,
      reason: 'the refused resume\'s list released the gap\'s hold',
    );
    lists[0].complete();
    await _until(() => _deltas(events, 's9').isNotEmpty, reason: 'delta');
    await f.close();
  });

  test('a failed gap list delivers what a retired link held', () async {
    final f = _Fleet(callTimeout: const Duration(seconds: 1));
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final g = _GapFleet(f);
    final resumeGate = Completer<void>();
    final never = Completer<void>();
    g.extraHold = (m, chan) {
      if (m == 'channel.resume') return resumeGate.future;
      if (m == 'sessions.list' && _isDirect(chan)) return never.future;
      return null;
    };
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    g.gap('chan-0');
    await _until(() => g.frees.isNotEmpty, reason: 'unsubscribe sent');
    f.node.emitNotification(
      'session.event',
      _json(_sessionEvent),
      chanId: 'chan-0',
    );
    await _settle();
    resumeGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    g.frees.removeAt(0).complete();
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay retired',
    );
    expect(g.sessionEvents, 0);
    await _until(
      () => g.sessionEvents == 1,
      timeout: const Duration(seconds: 5),
      reason: 'held session event delivered after the list failed',
    );
    await f.close();
  });

  test('a hold cap counts each note, not only its params', () async {
    final cap = E2EClient.maxHeldBytes;
    E2EClient.maxHeldBytes = 1 << 10;
    addTearDown(() => E2EClient.maxHeldBytes = cap);
    final f = _Fleet(gatewayP2P: false);
    f.reply = _subReply;
    final g = _GapFleet(f);
    await f.start();
    await g.gapWithFreeHeld();
    for (var i = 0; i < 100; i++) {
      f.node.emitNotification('tasks.changed', _json({}));
    }
    await _until(() => f.gw.relayOpenCalls.length == 2, reason: 'reopened');
    await f.close();
  });

  test(
    'a standby overflow a resume dropped does not reopen the node',
    () async {
      final cap = E2EClient.maxHeldBytes;
      E2EClient.maxHeldBytes = 1 << 10;
      addTearDown(() => E2EClient.maxHeldBytes = cap);
      final overflowGate = Completer<void>();
      E2EClient.beforeHoldOverflowed = () => overflowGate.future;
      addTearDown(() {
        if (!overflowGate.isCompleted) overflowGate.complete();
        E2EClient.beforeHoldOverflowed = null;
      });
      final f = _Fleet();
      final resumeGate = Completer<void>();
      f.beforeConnect = (_) {
        f.node.hold = (m, chan) =>
            m == 'channel.resume' ? resumeGate.future : null;
      };
      await f.start();
      await _until(
        () => f.node.requests.any((r) => r.method == 'channel.resume'),
        reason: 'resume sent',
      );
      final direct = f.node.requests
          .lastWhere((r) => r.method == 'channel.resume')
          .chanId;
      for (var i = 0; i < 20; i++) {
        _delta(f, 's' * 100, i, chanId: direct);
      }
      await _settle();
      resumeGate.complete();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      overflowGate.complete();
      await _settle();
      expect(f.gw.relayOpenCalls, hasLength(1), reason: 'node reopened');
      await f.close();
    },
  );

  test(
    'a standby overflow a refused resume listed does not reopen the node',
    () async {
      final cap = E2EClient.maxHeldBytes;
      E2EClient.maxHeldBytes = 1 << 10;
      addTearDown(() => E2EClient.maxHeldBytes = cap);
      final overflowGate = Completer<void>();
      E2EClient.beforeHoldOverflowed = () => overflowGate.future;
      addTearDown(() {
        if (!overflowGate.isCompleted) overflowGate.complete();
        E2EClient.beforeHoldOverflowed = null;
      });
      final f = _Fleet();
      final resumeGate = Completer<void>();
      f.beforeConnect = (_) {
        f.node.refuseResume = true;
        f.node.hold = (m, chan) =>
            m == 'channel.resume' ? resumeGate.future : null;
      };
      await f.start();
      await _until(
        () => f.node.requests.any((r) => r.method == 'channel.resume'),
        reason: 'resume sent',
      );
      final direct = f.node.requests
          .lastWhere((r) => r.method == 'channel.resume')
          .chanId;
      for (var i = 0; i < 20; i++) {
        _delta(f, 's' * 100, i, chanId: direct);
      }
      await _settle();
      resumeGate.complete();
      await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
      await _until(
        () => f.node.requests.any(
          (r) => r.method == 'sessions.list' && r.chanId == direct,
        ),
        reason: 'refused resume listed',
      );
      overflowGate.complete();
      await _settle();
      expect(f.gw.relayOpenCalls, hasLength(1), reason: 'node reopened');
      await f.close();
    },
  );

  test('a gap hold overflow across a resume reopens the node', () async {
    final cap = E2EClient.maxHeldBytes;
    E2EClient.maxHeldBytes = 1 << 10;
    addTearDown(() => E2EClient.maxHeldBytes = cap);
    final overflowGate = Completer<void>();
    E2EClient.beforeHoldOverflowed = () => overflowGate.future;
    addTearDown(() {
      if (!overflowGate.isCompleted) overflowGate.complete();
      E2EClient.beforeHoldOverflowed = null;
    });
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final g = _GapFleet(f);
    final resumeGate = Completer<void>();
    g.extraHold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    await f.start();
    await f.client.call('transcript.subscribe', _subParams('s1'));
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    g.gap('chan-0');
    await _until(() => g.frees.isNotEmpty, reason: 'unsubscribe sent');
    for (var i = 0; i < 20; i++) {
      _delta(f, 's' * 100, i, chanId: 'chan-0');
    }
    await _settle();
    resumeGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    overflowGate.complete();
    await _until(() => f.gw.relayOpenCalls.length == 2, reason: 'reopened');
    await f.close();
  });

  test(
    'an overflow handled after the gap list still reopens the node',
    () async {
      final cap = E2EClient.maxHeldBytes;
      E2EClient.maxHeldBytes = 1 << 10;
      addTearDown(() => E2EClient.maxHeldBytes = cap);
      final overflowGate = Completer<void>();
      E2EClient.beforeHoldOverflowed = () => overflowGate.future;
      addTearDown(() {
        if (!overflowGate.isCompleted) overflowGate.complete();
        E2EClient.beforeHoldOverflowed = null;
      });
      final f = _Fleet(gatewayP2P: false);
      f.reply = _subReply;
      final g = _GapFleet(f);
      await f.start();
      await g.gapWithFreeHeld();
      for (var i = 0; i < 20; i++) {
        _delta(f, 's' * 100, i, chanId: 'chan-0');
      }
      await _settle();
      g.frees.removeAt(0).complete();
      await _until(() => g.reconciles.isNotEmpty, reason: 'reconcile');
      overflowGate.complete();
      await _until(() => f.gw.relayOpenCalls.length == 2, reason: 'reopened');
      await f.close();
    },
  );

  test('a lost node drops what a refused resume\'s link held', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    var sessionEvents = 0;
    final listGate = Completer<void>();
    addTearDown(() {
      if (!listGate.isCompleted) listGate.complete();
    });
    f.beforeConnect = (c) {
      c.aggregatedEvents.listen((e) {
        if (e.method == 'session.event') sessionEvents++;
      });
      f.node.hold = (m, chan) =>
          m == 'sessions.list' && _isDirect(chan) ? listGate.future : null;
    };
    await f.start();
    f.node.refuseResume = true;
    dialGate.complete();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'sessions.list' && _isDirect(r.chanId),
      ),
      reason: 'refused resume listed',
    );
    await _settle();
    final before = sessionEvents;
    f.node.emitNotification('session.event', _json(_sessionEvent));
    await _settle();
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {'id': 'A', 'online': false},
    });
    await _until(() => f.client.connectedNodeIds.isEmpty, reason: 'lost');
    await _settle();
    expect(
      sessionEvents,
      before,
      reason: 'a lost node\'s held session event was delivered',
    );
    await f.close();
  });

  test('a held open is sent on the new link after a refused resume', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    await f.start();
    f.node.refuseResume = true;
    final resumeGate = Completer<void>();
    f.node.hold = (m, chan) => m == 'channel.resume' ? resumeGate.future : null;
    dialGate.complete();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume sent',
    );
    final sub = f.client.call('transcript.subscribe', _subParams('s1'));
    final open = f.client.call('terminal.open', _openParams('t1'));
    await _settle();
    resumeGate.complete();
    expect(await sub, isA<Map<String, dynamic>>());
    expect(await open, {'ok': true});
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final direct = _methodsOn(f, _isDirect);
    expect(
      direct,
      containsAllInOrder(['channel.resume', 'transcript.subscribe']),
    );
    expect(direct, contains('terminal.open'));
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      {'ok': true},
    );
    await f.close();
  });

  test('a refused resume releases held opens at settle', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final events = <_Event>[];
    f.beforeConnect = (c) => c.aggregatedEvents.listen(events.add);
    await f.start();
    f.node.refuseResume = true;
    final listGate = Completer<void>();
    f.node.hold = (m, chan) =>
        m == 'sessions.list' && _isDirect(chan) ? listGate.future : null;
    dialGate.complete();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'sessions.list' && _isDirect(r.chanId),
      ),
      reason: 'sessions.list on the new link',
    );
    final direct = f.node.requests.last.chanId;
    _delta(f, 's9', 1, chanId: direct);
    final sub = await f.client
        .call('transcript.subscribe', _subParams('s1'))
        .timeout(const Duration(seconds: 1));
    expect(sub, isA<Map<String, dynamic>>());
    await _settle();
    // The new link's notifications still wait for the list.
    expect(_deltas(events, 's9'), isEmpty);
    listGate.complete();
    await _until(() => _deltas(events, 's9').isNotEmpty, reason: 'delta');
    expect(_deltas(events, 's9'), [1]);
    await f.close();
  });

  group('list reload', () {
    /// The synthetic online node.event telling the app to reload its lists.
    Future<RpcMessage> reload(_Fleet f) => f.client.notifications.firstWhere(
      (m) => m.method == 'node.event' && (m.params as Map)['type'] == 'online',
    );

    test('a seq gap tells the app to reload its lists', () async {
      final f = _Fleet(gatewayP2P: false);
      final reconciles = <NodeSessions>[];
      f.beforeConnect = (c) => c.sessionReconciles.listen(reconciles.add);
      await f.start();
      final reloaded = reload(f);
      final seq = f.node.sessionSeq('chan-0');
      f.node.sendNote('chan-0', 'project.changed', seq + 5, utf8.encode('{}'));
      await reloaded;
      expect(reconciles, hasLength(1), reason: 'reload after the reconcile');
      await f.close();
    });

    test('a refused resume tells the app to reload its lists', () async {
      final f = _Fleet();
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      await f.start();
      f.node.refuseResume = true;
      final reloaded = reload(f);
      dialGate.complete();
      await reloaded;
      await f.close();
    });
  });

  // Go reports the new path when it installs the link; so does Dart, not
  // after a refused resume's list.
  test('a refused resume reports the new path at install', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    await f.start();
    f.node.refuseResume = true;
    final listGate = Completer<void>();
    f.node.hold = (m, chan) =>
        m == 'sessions.list' && _isDirect(chan) ? listGate.future : null;
    final tcp = f.client.nodePaths.firstWhere((p) => p.via == 'tcp');
    dialGate.complete();
    await tcp.timeout(const Duration(seconds: 5));
    listGate.complete();
    await f.close();
  });

  /// The input_seq of each input request [f]'s node received, with its
  /// method, target and channel, in order.
  List<(String, Object?, Object?, bool)> inputSeqs(_Fleet f) => [
    for (final r in f.node.requests)
      if (inputMethods.contains(r.method))
        if (jsonDecode(utf8.decode(r.params)) case final Map p)
          (
            r.method,
            p['term_id'] ?? p['session_id'],
            p['input_seq'],
            _isDirect(r.chanId),
          ),
  ];

  test('input carries input_seq across a resume', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    await f.start();
    await f.client.call('terminal.open', _openParams('t1'));
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'a'});
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'b'});
    await f.client.call('sessions.input', {'session_id': 'A:s1', 'text': 'x'});
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.node.resumes, hasLength(1));
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'c'});
    await f.client.call('sessions.key', {'session_id': 'A:s1', 'key': 'Enter'});
    expect(inputSeqs(f), [
      ('terminal.input', 't1', 1, false),
      ('terminal.input', 't1', 2, false),
      ('sessions.input', 's1', 1, false),
      ('terminal.input', 't1', 3, true),
      ('sessions.key', 's1', 2, true),
    ]);
    await f.close();
  });

  test('input carries no input_seq without a resume token', () async {
    final f = _Fleet(gatewayP2P: false);
    f.beforeConnect = (_) => f.node.resumeCapable = false;
    await f.start();
    await f.client.call('terminal.open', _openParams('t1'));
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'a'});
    await f.client.call('sessions.key', {'session_id': 'A:s1', 'key': 'Enter'});
    expect(inputSeqs(f), [
      ('terminal.input', 't1', null, false),
      ('sessions.key', 's1', null, false),
    ]);
    await f.close();
  });

  /// The last_input_seq of each terminal.close [f]'s node received, with its
  /// term id and channel, in order.
  List<(Object?, Object?, bool)> closeSeqs(_Fleet f) => [
    for (final r in f.node.requests)
      if (r.method == 'terminal.close')
        if (jsonDecode(utf8.decode(r.params)) case final Map p)
          (p['term_id'], p['last_input_seq'], _isDirect(r.chanId)),
  ];

  test('close carries the last input_seq across a resume', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    await f.start();
    await f.client.call('terminal.open', _openParams('t1'));
    await f.client.call('terminal.open', _openParams('t2'));
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'a'});
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'b'});
    dialGate.complete();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(f.node.resumes, hasLength(1));
    await f.client.call('terminal.close', {'term_id': 't1'});
    await f.client.call('terminal.close', {'term_id': 't2'});
    expect(closeSeqs(f), [('t1', 2, true), ('t2', null, true)]);
    await f.close();
  });

  test('close carries no last input_seq without a resume token', () async {
    final f = _Fleet(gatewayP2P: false);
    f.beforeConnect = (_) => f.node.resumeCapable = false;
    await f.start();
    await f.client.call('terminal.open', _openParams('t1'));
    await f.client.call('terminal.input', {'term_id': 't1', 'data': 'a'});
    await f.client.call('terminal.close', {'term_id': 't1'});
    expect(closeSeqs(f), [('t1', null, false)]);
    await f.close();
  });

  // After a refused resume the node does not order input across the old and
  // the new session, so input on the new link waits for the old link's.
  test(
    'input after a refused resume waits for the old link\'s input',
    () async {
      final f = _Fleet();
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      final handled = <Object?>[];
      f.onRequest = (m, p) {
        if (m == 'sessions.input') {
          handled.add((jsonDecode(utf8.decode(p)) as Map)['text']);
        }
      };
      await f.start();
      f.node.refuseResume = true;
      final relayInput = Completer<void>();
      final inputSent = Completer<void>();
      f.node.hold = (m, chan) {
        if (m != 'sessions.input' || chan != 'chan-0') return null;
        inputSent.complete();
        return relayInput.future;
      };
      final a = f.client.call('sessions.input', {
        'session_id': 'A:s1',
        'text': 'a',
      });
      await inputSent.future;
      final tcp = f.client.nodePaths.firstWhere((p) => p.via == 'tcp');
      dialGate.complete();
      await tcp;
      final later = [
        for (final t in ['b', 'c', 'd'])
          f.client.call('sessions.input', {'session_id': 'A:s1', 'text': t}),
      ];
      await _settle();
      expect(
        _methodsOn(f, _isDirect),
        isNot(contains('sessions.input')),
        reason: 'input sent on the new link before the old link\'s replied',
      );
      relayInput.complete();
      await Future.wait([a, ...later]);
      expect(handled, ['a', 'b', 'c', 'd']);
      // Only the first input after the switch waited.
      await f.client.call('sessions.input', {
        'session_id': 'A:s1',
        'text': 'e',
      });
      expect(handled.last, 'e');
      await f.close();
    },
  );

  test('a stalled input closes the old link after a refused resume', () async {
    final f = _Fleet(callTimeout: const Duration(milliseconds: 300));
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    bool? oldOpenAtB;
    f.onRequest = (m, p) {
      if (m == 'sessions.input' &&
          (jsonDecode(utf8.decode(p)) as Map)['text'] == 'b') {
        oldOpenAtB = !f.gw.relayCloseCalls.contains('chan-0');
      }
    };
    await f.start();
    f.node.refuseResume = true;
    final never = Completer<void>();
    final inputSent = Completer<void>();
    final upgradeSent = Completer<void>();
    f.node.hold = (m, chan) {
      if (chan != 'chan-0') return null;
      if (m == 'sessions.input') {
        inputSent.complete();
        return never.future;
      }
      if (m == 'server.upgrade') {
        upgradeSent.complete();
        return never.future;
      }
      return null;
    };
    final a = f.client.call('sessions.input', {
      'session_id': 'A:s1',
      'text': 'a',
    });
    await inputSent.future;
    // A long call keeps the old link's calls pending past the input's
    // timeout, so the link would not close on its own.
    final long = f.client
        .call('server.upgrade', {'node_id': 'A'})
        .then((_) => 'replied', onError: (Object _) => 'failed');
    await upgradeSent.future;
    final tcp = f.client.nodePaths.firstWhere((p) => p.via == 'tcp');
    dialGate.complete();
    await tcp;
    final b = f.client.call('sessions.input', {
      'session_id': 'A:s1',
      'text': 'b',
    });
    await expectLater(a, throwsA(isA<TimeoutException>()));
    await b;
    expect(
      oldOpenAtB,
      isFalse,
      reason: 'input sent on the new link while the old link was open',
    );
    expect(await long, 'failed', reason: 'call on the closed old link');
    await f.close();
  });

  test(
    'an input timed out before a refused resume closes the old link',
    () async {
      final f = _Fleet(callTimeout: const Duration(milliseconds: 300));
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      bool? oldOpenAtB;
      f.onRequest = (m, p) {
        if (m == 'sessions.input' &&
            (jsonDecode(utf8.decode(p)) as Map)['text'] == 'b') {
          oldOpenAtB = !f.gw.relayCloseCalls.contains('chan-0');
        }
      };
      await f.start();
      f.node.refuseResume = true;
      final never = Completer<void>();
      final inputSent = Completer<void>();
      final upgradeSent = Completer<void>();
      f.node.hold = (m, chan) {
        if (chan != 'chan-0') return null;
        if (m == 'sessions.input') {
          inputSent.complete();
          return never.future;
        }
        if (m == 'server.upgrade') {
          upgradeSent.complete();
          return never.future;
        }
        return null;
      };
      final a = f.client.call('sessions.input', {
        'session_id': 'A:s1',
        'text': 'a',
      });
      await inputSent.future;
      // A long call keeps the old link open past the input's timeout.
      final long = f.client
          .call('server.upgrade', {'node_id': 'A'})
          .then((_) => 'replied', onError: (Object _) => 'failed');
      await upgradeSent.future;
      await expectLater(a, throwsA(isA<TimeoutException>()));
      final tcp = f.client.nodePaths.firstWhere((p) => p.via == 'tcp');
      dialGate.complete();
      await tcp;
      await f.client.call('sessions.input', {
        'session_id': 'A:s1',
        'text': 'b',
      });
      expect(
        oldOpenAtB,
        isFalse,
        reason: 'input sent on the new link while the old link was open',
      );
      expect(await long, 'failed', reason: 'call on the closed old link');
      await f.close();
    },
  );

  test('input after a refused resume keeps its arrival order', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final handled = <Object?>[];
    f.onRequest = (m, p) {
      if (m == 'sessions.input') {
        handled.add((jsonDecode(utf8.decode(p)) as Map)['text']);
      }
    };
    await f.start();
    f.node.refuseResume = true;
    final relayInput = Completer<void>();
    final inputSent = Completer<void>();
    f.node.hold = (m, chan) {
      if (m != 'sessions.input' || chan != 'chan-0') return null;
      inputSent.complete();
      return relayInput.future;
    };
    Future<Object?> input(String text) =>
        f.client.call('sessions.input', {'session_id': 'A:s1', 'text': text});
    final a = input('a');
    await inputSent.future;
    final tcp = f.client.nodePaths.firstWhere((p) => p.via == 'tcp');
    dialGate.complete();
    await tcp;
    final waiting = [input('b'), input('c')];
    await _settle();
    // Made once the old input replied, before the waiting input goes.
    final late = a.then((_) => input('d'));
    relayInput.complete();
    await Future.wait([...waiting, late]);
    expect(handled, ['a', 'b', 'c', 'd']);
    await f.close();
  });

  test(
    'a node lost during a refused resume\'s wait closes the old link',
    () async {
      final f = _Fleet();
      final dialGate = Completer<void>();
      f.onDial = () => dialGate.future;
      await f.start();
      f.node.refuseResume = true;
      final never = Completer<void>();
      final inputSent = Completer<void>();
      f.node.hold = (m, chan) {
        if (m != 'sessions.input' || chan != 'chan-0') return null;
        inputSent.complete();
        return never.future;
      };
      final a = f.client
          .call('sessions.input', {'session_id': 'A:s1', 'text': 'a'})
          .then((_) => 'replied', onError: (Object _) => 'failed');
      await inputSent.future;
      final tcp = f.client.nodePaths.firstWhere((p) => p.via == 'tcp');
      dialGate.complete();
      await tcp;
      f.gw.pushNotification('node.event', {
        'type': 'offline',
        'node': {'id': 'A', 'online': false},
      });
      await _until(() => f.client.connectedNodeIds.isEmpty, reason: 'lost');
      await _until(
        () => f.gw.relayCloseCalls.contains('chan-0'),
        reason: 'old link still open after the node was lost',
      );
      expect(await a, 'failed', reason: 'input on the closed old link');
      await f.close();
    },
  );

  test('upgrade backoff caps at 10 minutes', () {
    expect(retry, const Duration(seconds: 60));
    expect(E2EClient.p2pRetryMax, const Duration(minutes: 10));
    final b = RetryBackoff(
      const Duration(minutes: 1),
      const Duration(minutes: 10),
    );
    expect(
      [for (var i = 0; i < 7; i++) b.next().inMinutes],
      [1, 2, 4, 8, 10, 10, 10],
    );
    b.restart();
    expect(b.next(), const Duration(minutes: 1));
  });

  test('upgrade backoff restarts on a roster update', () async {
    E2EClient.p2pRetryInterval = const Duration(milliseconds: 200);
    final f = _Fleet(reachable: false);
    final clock = Stopwatch()..start();
    await f.start();
    // Dials at 0, 200 and 600 ms; the next would wait 800 ms.
    await _until(() => f.dials.length == 2, reason: 'two attempts');
    final second = clock.elapsed;
    await _until(() => f.dials.length == 3, reason: 'three attempts');
    expect(
      clock.elapsed - second,
      greaterThan(const Duration(milliseconds: 300)),
      reason: 'the wait doubles',
    );
    final sw = Stopwatch()..start();
    f.gw.pushNotification('node.event', {
      'type': 'updated',
      'node': {
        'id': 'A',
        'label': 'A-box',
        'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
        'online': true,
        'capabilities': {'p2p': true},
        'p2p_endpoints': [_endpoint],
      },
    });
    await _until(() => f.dials.length == 4, reason: 'fourth attempt');
    expect(sw.elapsed, lessThan(const Duration(milliseconds: 600)));
    await f.close();
  });

  test('close ends sessions', () async {
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final direct = f.node.lastChanId!;
    await f.client.close();
    expect(
      _methodsOn(f, (c) => c == direct).where((m) => m == 'channel.end'),
      hasLength(1),
    );
    expect(f.node.ends, 1);
    await f.gw.close();

    // A node that never answers does not hold the close up for long.
    final mute = _Fleet();
    await mute.start();
    await _until(() => mute.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    mute.node.hold = (m, _) =>
        m == 'channel.end' ? Completer<void>().future : null;
    final sw = Stopwatch()..start();
    await mute.client.close();
    expect(sw.elapsed, lessThan(const Duration(milliseconds: 1500)));
    expect(
      mute.node.requests.where((r) => r.method == 'channel.end'),
      isNotEmpty,
    );
    await mute.gw.close();
  });

  test('one missed keepalive keeps direct link', () async {
    expect(E2EClient.p2pKeepaliveFailures, 2);
    final interval = E2EClient.p2pKeepaliveInterval;
    final timeout = E2EClient.p2pKeepaliveTimeout;
    addTearDown(() {
      E2EClient.p2pKeepaliveInterval = interval;
      E2EClient.p2pKeepaliveTimeout = timeout;
    });
    E2EClient.p2pKeepaliveInterval = const Duration(milliseconds: 50);
    E2EClient.p2pKeepaliveTimeout = const Duration(milliseconds: 30);
    final f = _Fleet();
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final d = f.directs.single;
    final before = d.pongs;
    d.mutePings = 1;
    await _until(
      () => d.mutePings == 0 && d.pongs > before + 1,
      reason: 'answered after the miss',
    );
    expect(d.closed, isFalse);
    expect(f.client.nodeVias, {'A': 'tcp'});
    d.mutePings = 2;
    await _until(() => d.closed, reason: 'two misses close the link');
    await f.close();
  });

  test('a link that drops during the switch reopens the node', () async {
    final f = _Fleet();
    final gate = Completer<void>();
    f.beforeConnect = (_) =>
        f.node.hold = (m, chan) => m == 'channel.resume' ? gate.future : null;
    await f.start();
    await _until(
      () => f.node.requests.any((r) => r.method == 'channel.resume'),
      reason: 'resume on the direct link',
    );
    f.reachable = false;
    await f.directs.single.drop();
    await _until(() => f.paths.length == 3, reason: 'reopened');
    gate.complete();
    await _settle();
    // The node may have moved the session: the relay is not trusted on.
    expect(f.paths, [
      (nodeId: 'A', via: 'gateway'),
      (nodeId: 'A', via: ''),
      (nodeId: 'A', via: 'gateway'),
    ]);
    expect(f.client.nodeVias, {'A': 'gateway'});
    await f.close();
  });

  test('a terminal open in flight delays the resume', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    f.reply = _subReply;
    final openGate = Completer<void>();
    await f.start();
    f.node.hold = (m, chan) =>
        m == 'terminal.open' && chan == 'chan-0' ? openGate.future : null;
    final open = f.client.call('terminal.open', _openParams('t1'));
    await _until(
      () => f.node.requests.any((r) => r.method == 'terminal.open'),
      reason: 'open reached the node',
    );
    dialGate.complete();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'node.identify' && _isDirect(r.chanId),
      ),
      reason: 'direct link up',
    );
    // Held by the switch, past the open's reply too, until the resume.
    final sub = f.client.call('transcript.subscribe', _subParams('s1'));
    await _settle();
    expect(f.node.requests.where((r) => r.method == 'channel.resume'), isEmpty);
    openGate.complete();
    expect(await open, {'ok': true});
    expect(await sub, isA<Map<String, dynamic>>());
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    expect(
      _methodsOn(f, (c) => c == 'chan-0'),
      isNot(contains('transcript.subscribe')),
    );
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      {'ok': true},
    );
    final direct = _methodsOn(f, _isDirect);
    expect(direct, isNot(contains('terminal.open')));
    expect(
      direct,
      containsAllInOrder([
        'channel.resume',
        'transcript.subscribe',
        'terminal.input',
      ]),
    );
    await _until(
      () => f.gw.relayCloseCalls.contains('chan-0'),
      reason: 'relay close',
    );
    await f.close();
  });

  test('a switch released by node loss does not resume', () async {
    final f = _Fleet();
    final dialGate = Completer<void>();
    f.onDial = () => dialGate.future;
    final openGate = Completer<void>();
    await f.start();
    f.node.hold = (m, chan) =>
        m == 'terminal.open' && chan == 'chan-0' ? openGate.future : null;
    final open = f.client.call('terminal.open', _openParams('t1'));
    await _until(
      () => f.node.requests.any((r) => r.method == 'terminal.open'),
      reason: 'open reached the node',
    );
    dialGate.complete();
    await _until(
      () => f.node.requests.any(
        (r) => r.method == 'node.identify' && _isDirect(r.chanId),
      ),
      reason: 'direct link up',
    );
    await _settle();
    f.gw.pushNotification('node.event', {
      'type': 'offline',
      'node': {
        'id': 'A',
        'identity_pubkey': base64.encode(f.node.keyPair.publicKey),
        'online': false,
      },
    });
    await expectLater(open, throwsA(anything));
    await _until(() => f.directs.single.closed, reason: 'new link closed');
    await _settle();
    expect(f.node.requests.where((r) => r.method == 'channel.resume'), isEmpty);
    openGate.complete();
    await f.close();
  });

  for (final (open, close, params) in [
    ('terminal.open', 'terminal.close', _openParams('t1')),
    ('transcript.subscribe', 'transcript.unsubscribe', _subParams('t1')),
  ]) {
    test(
      'a handle closed while its $open is in flight is not opened again',
      () async {
        final f = _Fleet();
        final dialGate = Completer<void>();
        f.onDial = () => dialGate.future;
        f.reply = _subReply;
        final openGate = Completer<void>();
        await f.start();
        f.node.hold = (m, chan) =>
            m == open && chan == 'chan-0' ? openGate.future : null;
        final opening = f.client.call(open, params);
        await _until(
          () => f.node.requests.any((r) => r.method == open),
          reason: 'open reached the node',
        );
        dialGate.complete();
        await _until(
          () => f.node.requests.any(
            (r) => r.method == 'node.identify' && _isDirect(r.chanId),
          ),
          reason: 'direct link up',
        );
        await f.client.call(close, {'term_id': 't1', 'sub_id': 't1'});
        openGate.complete();
        await opening;
        await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
        await _settle();
        expect(
          _methodsOn(f, (c) => c == 'chan-0'),
          containsAllInOrder([open, close]),
        );
        final direct = _methodsOn(f, _isDirect);
        expect(direct, isNot(contains(open)));
        expect(direct, isNot(contains(close)));
        await f.close();
      },
    );
  }

  test('a fallback resumes on the relay', () async {
    final f = _Fleet();
    final events = <_Event>[];
    f.beforeConnect = (c) => c.aggregatedEvents.listen(events.add);
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    await f.client.call('terminal.open', _openParams('t1'));
    await f.directs.single.drop();
    await _until(() => f.paths.length == 3, reason: 'fallback path');
    expect(f.paths.last, (nodeId: 'A', via: 'gateway'));
    expect(f.node.resumes, hasLength(2));
    expect(
      await f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      {'ok': true},
    );
    expect(
      _methodsOn(f, (c) => c == 'chan-1'),
      isNot(contains('terminal.open')),
    );
    expect(events.where((e) => e.method == 'terminal.exited'), isEmpty);
    await f.close();
  });

  test('opens on a dropped link fail', () async {
    final f = _Fleet();
    f.reply = _subReply;
    await f.start();
    await _until(() => f.paths.any((p) => p.via == 'tcp'), reason: 'tcp');
    final gate = Completer<void>();
    f.node.hold = (m, chan) =>
        (m == 'terminal.open' || m == 'transcript.subscribe') && _isDirect(chan)
        ? gate.future
        : null;
    Future<Object?> settled(Future<Object?> f) =>
        f.then<Object?>((r) => r, onError: (Object e) => e);
    final open = settled(f.client.call('terminal.open', _openParams('t1')));
    final sub = settled(
      f.client.call('transcript.subscribe', _subParams('s1')),
    );
    await _until(
      () =>
          _methodsOn(f, _isDirect)
              .where((m) => m == 'terminal.open' || m == 'transcript.subscribe')
              .length ==
          2,
      reason: 'opens reached the node',
    );
    await f.directs.single.drop();
    expect(await open, isA<StateError>());
    expect(await sub, isA<StateError>());
    await _until(() => f.paths.length == 3, reason: 'fallback path');
    await expectLater(
      f.client.call('terminal.input', {'term_id': 't1', 'data': 'x'}),
      throwsA(isA<RpcError>()),
    );
    gate.complete();
    await _settle();
    final relay = _methodsOn(f, (c) => c == 'chan-1');
    expect(relay, isNot(contains('terminal.open')));
    expect(relay, isNot(contains('transcript.subscribe')));
    await f.close();
  });
}
