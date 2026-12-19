import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:argus/e2e/e2e.dart';

import 'loopback.dart';

Uint8List _json(Object? v) => Uint8List.fromList(utf8.encode(jsonEncode(v)));

Map<String, dynamic> _descriptor(
  String id,
  KeyPair kp, {
  required bool online,
}) => {
  'id': id,
  'label': '$id-box',
  'identity_pubkey': base64.encode(kp.publicKey),
  'online': online,
};

Future<Set<Object?>> _sessionIds(E2EClient client) async {
  final list = (await client.call('sessions.list')) as List;
  return {for (final s in list) (s as Map)['id']};
}

Future<void> _pollUntil(
  bool Function() done, {
  Duration timeout = const Duration(seconds: 3),
}) async {
  final deadline = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(deadline)) {
    if (done()) return;
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
}

typedef _TwoNode = ({
  MultiNodeLoopbackLink lnk,
  E2EClient client,
  LoopbackNode b,
  Set<String> offline,
});

/// Connects a client to a two-node link (A serves s1, B serves s2). When
/// [bOffline] is set, B starts offline so its relay.open is skipped at connect.
Future<_TwoNode> _connectTwoNode({bool bOffline = false}) async {
  final a = LoopbackNode('A', await generateKeyPair(), (m, p) => _json([
        {'id': 's1'},
      ]));
  final b = LoopbackNode('B', await generateKeyPair(), (m, p) => _json([
        {'id': 's2'},
      ]));
  final offline = bOffline ? {'B'} : <String>{};
  final lnk = MultiNodeLoopbackLink({'A': a, 'B': b}, offline: offline);
  final client = E2EClient(lnk.incoming, lnk.send, await generateKeyPair());
  await client.connect();
  return (lnk: lnk, client: client, b: b, offline: offline);
}

void _pushRoster(
  MultiNodeLoopbackLink lnk,
  String type,
  LoopbackNode node, {
  required bool online,
}) {
  lnk.pushNotification('node.event', {
    'type': type,
    'node': _descriptor(node.id, node.keyPair, online: online),
  });
}

/// Brings the offline B online, waits for its channel, and returns its chan id.
Future<String> _bringBOnline(_TwoNode f) async {
  f.offline.remove('B');
  _pushRoster(f.lnk, 'online', f.b, online: true);
  await _pollUntil(() => f.client.connectedNodeIds.contains('B'));
  return f.lnk.handshakeChans.last;
}

/// How many relay.open calls the client made for [nodeId].
int _opensOf(_TwoNode f, String nodeId) =>
    f.lnk.relayOpenCalls.where((id) => id == nodeId).length;

void main() {
  test(
    'a node that comes online after connect is adopted and its sessions appear',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      expect(await _sessionIds(f.client), {'A:s1'}); // B skipped: offline

      f.offline.remove('B'); // B reconnects: relay.open now succeeds
      _pushRoster(f.lnk, 'online', f.b, online: true);

      await _pollUntil(() => f.client.connectedNodeIds.contains('B'));
      expect(await _sessionIds(f.client), {'A:s1', 'B:s2'});
      await f.client.close();
    },
  );

  test(
    'nodeOpened emits a node that opens after connect, and callNodeById '
    'reaches that node alone',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      final opened = <String>[];
      final sub = f.client.nodeOpened.listen(opened.add);

      await _bringBOnline(f);
      await _pollUntil(() => opened.contains('B'));

      // A can show too: connect opens channels in the background.
      expect(opened.where((id) => id == 'B'), hasLength(1));
      expect(await f.client.fanoutNodeIds(), unorderedEquals(['A', 'B']));
      expect(await f.client.callNodeById('B', 'sessions.list'), [
        {'id': 's2'},
      ]);
      await sub.cancel();
      await f.client.close();
    },
  );

  test(
    'a roster node.event is surfaced on the notifications stream',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      final seen = <String>[];
      final sub = f.client.notifications.listen((m) => seen.add(m.method ?? ''));

      f.offline.remove('B');
      _pushRoster(f.lnk, 'online', f.b, online: true);

      await _pollUntil(() => seen.contains('node.event'));
      expect(seen, contains('node.event'));
      await sub.cancel();
      await f.client.close();
    },
  );

  test(
    'the online node.event arrives after the new node\'s channel is open',
    () async {
      Uint8List projects(String id) => _json({
            'projects': [
              {'id': id, 'name': id, 'workspaces': []},
            ],
          });
      final a = LoopbackNode('A', await generateKeyPair(), (m, p) => projects('pa'));
      final b = LoopbackNode('B', await generateKeyPair(), (m, p) => projects('pb'));
      final offline = {'B'};
      final lnk = MultiNodeLoopbackLink({'A': a, 'B': b}, offline: offline);
      final client = E2EClient(lnk.incoming, lnk.send, await generateKeyPair());
      await client.connect();

      final ids = Completer<Set<Object?>>();
      final sub = client.notifications.listen((m) async {
        if (m.method != 'node.event' || ids.isCompleted) return;
        final r = await client.call('project.list') as Map;
        ids.complete({for (final p in r['projects'] as List) (p as Map)['id']});
      });

      offline.remove('B');
      _pushRoster(lnk, 'online', b, online: true);

      expect(await ids.future.timeout(const Duration(seconds: 3)), {'A:pa', 'B:pb'});
      await sub.cancel();
      await client.close();
    },
  );

  test(
    'a node that redials mid-handshake is reopened on its new uplink',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      // B's first uplink dies after relay.open: its handshake never answers.
      f.b.handshakeGate = Completer<void>();
      f.offline.remove('B');
      _pushRoster(f.lnk, 'online', f.b, online: true);
      await _pollUntil(() => f.lnk.handshakeChans.contains('chan-1'));
      expect(f.lnk.handshakeChans, contains('chan-1'));

      // B redials: the gateway reports the old uplink offline, the new online.
      f.b.handshakeGate = null;
      _pushRoster(f.lnk, 'offline', f.b, online: false);
      _pushRoster(f.lnk, 'online', f.b, online: true);

      // Well under the handshake timeout that the stalled open would wait out.
      await _pollUntil(
        () => f.client.connectedNodeIds.contains('B'),
        timeout: const Duration(seconds: 2),
      );
      expect(f.client.connectedNodeIds, contains('B'));
      expect(await _sessionIds(f.client), {'A:s1', 'B:s2'});
      // The stalled channel is released on the gateway.
      await _pollUntil(() => f.lnk.relayCloseCalls.isNotEmpty);
      expect(f.lnk.relayCloseCalls, ['chan-1']);
      await f.client.close();
    },
  );

  test(
    'a channel the gateway drops mid-handshake is reopened',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      f.b.handshakeGate = Completer<void>();
      f.offline.remove('B');
      _pushRoster(f.lnk, 'online', f.b, online: true);
      await _pollUntil(() => f.lnk.handshakeChans.isNotEmpty);
      final stalled = f.lnk.handshakeChans.last;

      f.b.handshakeGate = null;
      f.lnk.pushNotification('relay.closed', {'chan_id': stalled});

      // Well under the handshake timeout that the stalled open would wait out.
      await _pollUntil(
        () => f.client.connectedNodeIds.contains('B'),
        timeout: const Duration(seconds: 2),
      );
      expect(f.client.connectedNodeIds, contains('B'));
      expect(_opensOf(f, 'B'), 2);
      expect(await _sessionIds(f.client), {'A:s1', 'B:s2'});
      await f.client.close();
    },
  );

  test(
    'an established channel the gateway drops is reopened',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      final first = await _bringBOnline(f);

      // No roster event: the channel overflowed or failed a write.
      f.lnk.pushNotification('relay.closed', {'chan_id': first});
      await _pollUntil(
        () => _opensOf(f, 'B') == 2,
      );
      await _pollUntil(() => f.client.connectedNodeIds.contains('B'));
      expect(_opensOf(f, 'B'), 2);
      expect(f.lnk.handshakeChans.last, isNot(first));
      expect(f.client.connectedNodeIds, contains('B'));
      expect(await _sessionIds(f.client), {'A:s1', 'B:s2'});
      await f.client.close();
    },
  );

  test(
    'a channel the gateway drops during node.identify is reopened at once',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      f.b.dropRequests = true; // node.identify never answers
      final first = await _bringBOnline(f);

      f.b.dropRequests = false;
      f.lnk.pushNotification('relay.closed', {'chan_id': first});
      // Well under the call timeout that the pending node.identify would wait out.
      await _pollUntil(
        () => _opensOf(f, 'B') == 2,
        timeout: const Duration(seconds: 2),
      );
      expect(_opensOf(f, 'B'), 2);
      await _pollUntil(() => f.client.connectedNodeIds.contains('B'));
      expect(await _sessionIds(f.client), {'A:s1', 'B:s2'});
      await f.client.close();
    },
  );

  test(
    'the app gets an online node.event once a dropped channel is reopened',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      final chan = await _bringBOnline(f);
      final events = <Object?>[];
      final sub = f.client.notifications.listen((m) {
        if (m.method == 'node.event') events.add(m.params);
      });

      f.lnk.pushNotification('relay.closed', {'chan_id': chan});
      await _pollUntil(() => events.isNotEmpty);
      expect(events, hasLength(1));
      final ev = events.single as Map;
      expect(ev['type'], 'online');
      expect((ev['node'] as Map)['id'], 'B');
      expect(_opensOf(f, 'B'), 2);
      await sub.cancel();
      await f.client.close();
    },
  );

  test(
    'relay.closed for a channel the client released does not reopen it',
    () async {
      final f = await _connectTwoNode(bOffline: true);
      f.b.handshakeGate = Completer<void>();
      f.offline.remove('B');
      _pushRoster(f.lnk, 'online', f.b, online: true);
      await _pollUntil(() => f.lnk.handshakeChans.isNotEmpty);
      final stalled = f.lnk.handshakeChans.last;

      // B goes offline: the client gives up the handshake and releases it.
      _pushRoster(f.lnk, 'offline', f.b, online: false);
      await _pollUntil(() => f.lnk.relayCloseCalls.isNotEmpty);
      expect(f.lnk.relayCloseCalls, [stalled]);

      // The gateway answers relay.close with relay.closed for the same chan id.
      f.lnk.pushNotification('relay.closed', {'chan_id': stalled});
      await Future<void>.delayed(const Duration(milliseconds: 200));
      expect(_opensOf(f, 'B'), 1);
      await f.client.close();
    },
  );

  test('a second drop soon after a reopen waits out the backoff', () async {
    final f = await _connectTwoNode(bOffline: true);
    final first = await _bringBOnline(f);

    // The first drop reopens at once.
    f.lnk.pushNotification('relay.closed', {'chan_id': first});
    await _pollUntil(() => _opensOf(f, 'B') == 2);
    await _pollUntil(() => f.client.connectedNodeIds.contains('B'));
    expect(f.client.connectedNodeIds, contains('B'));
    final second = f.lnk.handshakeChans.last;
    expect(second, isNot(first));

    f.lnk.pushNotification('relay.closed', {'chan_id': second});
    await Future<void>.delayed(E2EClient.reopenBackoffMin ~/ 2);
    expect(_opensOf(f, 'B'), 2);
    await _pollUntil(() => f.client.connectedNodeIds.contains('B'));
    expect(_opensOf(f, 'B'), 3);
    expect(f.client.connectedNodeIds, contains('B'));
    await f.client.close();
  });

  test('a node whose channel keeps dropping is reopened later each time', () async {
    final f = await _connectTwoNode();
    final t0 = DateTime.utc(2026);
    const min = E2EClient.reopenBackoffMin;
    var now = t0;
    Duration next(Duration after) {
      now = now.add(after);
      final d = f.client.reopenDelay('B', now);
      now = now.add(d);
      return d;
    }

    expect(next(Duration.zero), Duration.zero);
    expect(next(const Duration(seconds: 1)), min);
    expect(next(const Duration(seconds: 1)), min * 2);
    expect(next(const Duration(seconds: 1)), min * 4);
    for (var i = 0; i < 10; i++) {
      next(const Duration(seconds: 1));
    }
    expect(next(const Duration(seconds: 1)), E2EClient.reopenBackoffMax);
    // A channel that stays up resets the backoff.
    expect(next(E2EClient.reopenBackoffReset), Duration.zero);
    expect(f.client.reopenDelay('A', now), Duration.zero);
    await f.client.close();
  });

  test(
    'a node that goes offline after connect is dropped and its sessions disappear',
    () async {
      final f = await _connectTwoNode();
      expect(await _sessionIds(f.client), {'A:s1', 'B:s2'});

      _pushRoster(f.lnk, 'offline', f.b, online: false);

      await _pollUntil(() => !f.client.connectedNodeIds.contains('B'));
      expect(await _sessionIds(f.client), {'A:s1'});
      expect(f.client.connectedNodeIds.contains('B'), isFalse);
      await f.client.close();
    },
  );
}
