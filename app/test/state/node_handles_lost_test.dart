import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:argus/e2e/e2e.dart' hide Session;
import 'package:argus/models/session.dart';
import 'package:argus/state/gateway.dart';
import 'package:argus/state/sessions.dart';
import 'package:argus/transport/connection.dart' show RpcLink;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import '../e2e/loopback.dart';

Uint8List _json(Object? v) => Uint8List.fromList(utf8.encode(jsonEncode(v)));

const _endpoint = 'ws://node-a.tailnet:7000/p2p';

const _session = {
  'id': 's1',
  'agent': 'claude',
  'status': 'idle',
  'source': 'hooked',
  'tmux': {
    'server': 'argus',
    'pane_id': '%1',
    'session_name': 's',
    'window_index': 0,
    'current_path': '/p',
  },
};

Future<void> _until(bool Function() done, String reason) async {
  final deadline = DateTime.now().add(const Duration(seconds: 3));
  while (!done()) {
    if (DateTime.now().isAfter(deadline)) fail('timed out: $reason');
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
}

/// A node on a loopback gateway, its client bound to a session store, and
/// what a session view on A:s1 would do: open its streams each time the
/// session comes online.
class _View {
  late final LoopbackNode node;
  late final MultiNodeLoopbackLink gw;
  late final E2EClient client;
  final container = ProviderContainer();
  final dialGate = Completer<void>();
  int reopens = 0;
  bool wentOffline = false;
  bool stopped = false;

  Future<void> start({bool direct = false}) async {
    node = LoopbackNode('A', await generateKeyPair(), (m, p) {
      if (m == 'sessions.list') return _json([_session]);
      if (m == 'transcript.subscribe') {
        return _json({'sub_id': 'x', 'from_index': 0, 'entries': <Object?>[]});
      }
      return _json({'ok': true});
    });
    gw = MultiNodeLoopbackLink(
      {'A': node},
      serverInfo: {
        'capabilities': {'p2p': direct},
      },
      p2pEndpoints: {
        if (direct) 'A': [_endpoint],
      },
    );
    Future<RpcLink> dial(String url, Duration timeout) async {
      await dialGate.future;
      return LoopbackDirectLink(node);
    }

    client = E2EClient(
      gw.incoming,
      gw.send,
      await generateKeyPair(),
      directDialer: direct ? dial : null,
    );
    final store = container.read(sessionsProvider.notifier);
    bindNodeLinks(
      client,
      store,
      vias: container.read(nodeViasProvider.notifier),
      failures: container.read(nodeLinkFailuresProvider.notifier),
      stopped: () => stopped,
    );
    await client.connect();
    await client.channelsSettled;
    container.listen<Session?>(sessionsProvider.select((m) => m['A:s1']), (
      prev,
      next,
    ) {
      if (next == null) return;
      if (next.offline) wentOffline = true;
      if (sessionCameOnline(prev, next)) reopens++;
    });
    await loadSessions(client, store);
    expect(reopens, 1);
    await client.call('transcript.subscribe', {
      'sub_id': 'x',
      'session_id': 'A:s1',
      'have_entries': 0,
    });
  }

  Future<void> expectReopened() async {
    await _until(() => reopens == 2, 'transcript reopened');
    expect(wentOffline, isTrue);
    expect(container.read(sessionsProvider)['A:s1']?.offline, isFalse);
  }

  Future<void> close() async {
    stopped = true;
    container.dispose();
    await client.close();
    await gw.close();
  }
}

void main() {
  late Duration retry;
  setUp(() {
    retry = E2EClient.p2pRetryInterval;
    E2EClient.p2pRetryInterval = const Duration(hours: 1);
  });
  tearDown(() => E2EClient.p2pRetryInterval = retry);

  // A node whose link lost a session's notifications drops the session's
  // transcript subscription; an open transcript must subscribe again, as it
  // does when the session comes back online.
  test('an open transcript reopens after a seq gap', () async {
    final v = _View();
    await v.start();
    final seq = v.node.sessionSeq('chan-0');
    v.node.sendNote(
      'chan-0',
      'transcript.delta',
      seq + 5,
      utf8.encode(
        jsonEncode({'sub_id': 'x', 'from_index': 9, 'entries': <Object?>[]}),
      ),
    );
    await v.expectReopened();
    await v.close();
  });

  group('roster loss', () {
    late Duration grace;
    setUp(() {
      grace = SessionsNotifier.offlineGrace;
      SessionsNotifier.offlineGrace = const Duration(milliseconds: 50);
    });
    tearDown(() => SessionsNotifier.offlineGrace = grace);

    void lose(_View v, String type) => v.gw.pushNotification('node.event', {
      'type': type,
      'node': {
        'id': 'A',
        'identity_pubkey': base64.encode(v.node.keyPair.publicKey),
        'online': false,
      },
    });

    test('a removed node\'s sessions are dropped at once', () async {
      // No sweep can be what drops them.
      SessionsNotifier.offlineGrace = const Duration(hours: 1);
      final v = _View();
      await v.start();
      lose(v, 'removed');
      await _until(
        () => v.container.read(sessionsProvider).isEmpty,
        'sessions dropped',
      );
      await v.close();
    });

    test('an offline node\'s sessions are swept after the grace', () async {
      final v = _View();
      await v.start();
      lose(v, 'offline');
      await _until(() => v.wentOffline, 'sessions offline');
      expect(v.container.read(sessionsProvider)['A:s1'], isNotNull);
      await _until(
        () => v.container.read(sessionsProvider).isEmpty,
        'offline sessions swept',
      );
      await v.close();
    });
  });

  // A profile switch stops the old client only after the push unregister,
  // so its late switch must not write into the next profile's state.
  test('a stopped client leaves app state alone', () async {
    final v = _View();
    await v.start(direct: true);
    final vias = v.container.read(nodeViasProvider);
    v.stopped = true;
    v.node.refuseResume = true;
    final lost = v.client.nodeHandlesLost.first;
    final reconciled = v.client.sessionReconciles.first;
    final path = v.client.nodePaths.first;
    v.dialGate.complete();
    await Future.wait([lost, reconciled, path]);
    expect(v.wentOffline, isFalse);
    expect(v.reopens, 1);
    expect(v.container.read(nodeViasProvider), vias);
    await v.close();
  });

  test('an open transcript reopens after a refused resume', () async {
    final v = _View();
    await v.start(direct: true);
    v.node.refuseResume = true;
    v.dialGate.complete();
    await v.expectReopened();
    await v.close();
  });
}
