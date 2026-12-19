import 'dart:async';

import 'package:argus/e2e/aggregate.dart' show pushGoneCode;
import 'package:argus/pairing/gateway_store.dart';
import 'package:argus/push/device_id.dart';
import 'package:argus/push/pause_preference_store.dart';
import 'package:argus/push/push_controller.dart';
import 'package:argus/push/push_message.dart';
import 'package:argus/push/push_provider.dart';
import 'package:argus/push/push_target_store.dart';
import 'package:argus/push/unifiedpush_provider.dart';
import 'package:argus/transport/gateway_client.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:flutter_test/flutter_test.dart';

import 'push_test_support.dart';

class _MemKv implements SecureKv {
  final m = <String, String>{};
  @override
  Future<String?> read(String key) async => m[key];
  @override
  Future<void> write(String key, String value) async => m[key] = value;
  @override
  Future<void> delete(String key) async => m.remove(key);
}

typedef _Call = ({String node, String method, Map<String, dynamic> params});

/// A gateway client with per-node channels. [fail] makes a node's calls throw;
/// [rpcErrors] makes a node's calls answer that error; [goneEndpoints] makes
/// push.register answer [pushGoneCode] for an endpoint.
class _NodesClient implements GatewayClient, NodeFanout {
  _NodesClient(this.nodes);

  final List<String> nodes;
  final calls = <_Call>[];
  final gatewayCalls = <String>[];
  final fail = <String>{};
  final rpcErrors = <String, RpcError>{};
  final goneEndpoints = <String>{};
  Completer<void>? unregisterGate;
  final _opened = StreamController<String>.broadcast();

  void open(String node) {
    nodes.add(node);
    _opened.add(node);
  }

  List<String> methodsOn(String node) =>
      [for (final c in calls) if (c.node == node) c.method];

  List<_Call> registersOn(String node) => [
        for (final c in calls)
          if (c.node == node && c.method == 'push.register') c
      ];

  @override
  Future<List<String>> fanoutNodeIds() async => List.of(nodes);

  @override
  Future<Object?> callNodeById(String nodeId, String method, [Object? params]) async {
    final p = (params as Map).cast<String, dynamic>();
    calls.add((node: nodeId, method: method, params: p));
    if (fail.contains(nodeId)) throw StateError('node $nodeId down');
    final rpcError = rpcErrors[nodeId];
    if (rpcError != null) throw rpcError;
    if (method == 'push.register' && goneEndpoints.contains(p['endpoint'])) {
      throw const RpcError(pushGoneCode, 'gone');
    }
    return null;
  }

  @override
  Stream<String> get nodeOpened => _opened.stream;

  @override
  Future<Object?> call(String method, [Object? params]) async {
    gatewayCalls.add(method);
    if (method == 'server.info') return {'pushPortConfigured': true};
    if (method == 'push.unregister') {
      final gate = unregisterGate;
      if (gate != null) await gate.future;
      for (final n in nodes) {
        calls.add((node: n, method: method, params: (params as Map).cast()));
      }
    }
    return null;
  }

  @override
  Stream<RpcMessage> get notifications => const Stream.empty();

  @override
  FutureOr<void> close() {}
}

class _FakeUnifiedPush extends UnifiedPushProvider {
  String? chosen;
  @override
  Future<bool> isAvailable() async => false;
  @override
  Future<String?> savedDistributor() async => chosen;
  @override
  Future<void> chooseDistributor(String distributor) async => chosen = distributor;
  @override
  Future<void> start({
    required void Function(PushTarget) onTarget,
    required void Function(PushMessage) onMessage,
    required void Function(PushMessage) onOpen,
  }) async =>
      onTarget(const PushTarget('https://up.example/ep'));
  @override
  Future<void> register() async {}
  @override
  Future<void> stop() async {}
}

/// Mints `<base>/1`, `<base>/2`, ... on each start or refresh.
class _Provider implements PushProvider {
  _Provider(this.name, this.base);

  @override
  final String name;
  final String base;
  int mints = 0;
  int startCount = 0;
  int stopCount = 0;
  Object? startError;
  bool repeatEndpoint = false; // hand back the same endpoint on every mint
  void Function(PushTarget)? _onTarget;

  @override
  PushLease lease = PushLease.none;

  @override
  Future<bool> isAvailable() async => true;

  void _mint() {
    if (!repeatEndpoint || mints == 0) mints++;
    _onTarget?.call(PushTarget('$base/$mints'));
  }

  @override
  Future<void> start({
    required void Function(PushTarget) onTarget,
    required void Function(PushMessage) onMessage,
    required void Function(PushMessage) onOpen,
  }) async {
    startCount++;
    final error = startError;
    if (error != null) throw error;
    _onTarget = onTarget;
    _mint();
  }

  @override
  Future<void> refresh() async {
    lease = PushLease.granted(unixIn(const Duration(hours: 24)));
    _mint();
  }

  @override
  Future<void> stop() async {
    stopCount++;
    _onTarget = null;
  }
}

({PushController controller, _MemKv kv}) _make(
  List<PushProvider> providers, {
  _FakeUnifiedPush? unifiedPush,
  _MemKv? pauseKv,
  Duration unregisterTimeout = pushUnregisterTimeout,
}) {
  final kv = _MemKv();
  final controller = PushController(
    unifiedPush: unifiedPush ?? _FakeUnifiedPush(),
    extraProviders: providers,
    deviceIdStore: DeviceIdStore(kv),
    targetStore: PushTargetStore(kv),
    pauseStore: PausePreferenceStore(pauseKv ?? _MemKv()),
    providerKv: kv,
    testDeviceId: 'dev',
    retryBaseDelay: const Duration(milliseconds: 10),
    unregisterTimeout: unregisterTimeout,
  );
  return (controller: controller, kv: kv);
}

Future<void> _settle([Duration d = Duration.zero]) => Future<void>.delayed(d);

void main() {
  test('registers on every node and retries the node that failed', () async {
    final client = _NodesClient(['A', 'B'])..fail.add('B');
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();

    expect(client.registersOn('A'), hasLength(1));
    expect(client.registersOn('B'), isNotEmpty);
    expect(controller.lastRegistration, isFalse,
        reason: 'B failed, so not every node holds the registration');

    final tries = client.registersOn('B').length;
    client.fail.remove('B');
    await _settle(const Duration(milliseconds: 100));

    expect(client.registersOn('B').length, greaterThan(tries),
        reason: 'B retried on its own');
    expect(client.registersOn('A'), hasLength(1), reason: 'A already holds it');
    expect(controller.lastRegistration, isTrue);
    await controller.dispose();
  });

  test('a node that opens later gets the registration and the current pause',
      () async {
    final client = _NodesClient(['A']);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();
    await controller.setPause(pauseIndefinite);

    client.open('B');
    await _settle();

    final reg = client.registersOn('B').single;
    expect(reg.params['endpoint'], 'https://pp/ep/1');
    expect(reg.params['paused_until'], pauseIndefinite);
    await controller.dispose();
  });

  test('a pause change reaches each node as setPause, not a new register',
      () async {
    final client = _NodesClient(['A', 'B']);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();
    client.calls.clear();

    await controller.setPause(pauseIndefinite);

    expect(client.methodsOn('A'), ['push.setPause']);
    expect(client.methodsOn('B'), ['push.setPause']);
    await controller.dispose();
  });

  test('a node that refuses a gone endpoint makes the provider mint a fresh one',
      () async {
    final client = _NodesClient(['A'])..goneEndpoints.add('https://pp/ep/1');
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();
    await _settle();

    expect(controller.target, const PushTarget('https://pp/ep/2'));
    expect(client.registersOn('A').last.params['endpoint'], 'https://pp/ep/2');
    expect(controller.lastRegistration, isTrue);
    expect(controller.providerError, isNull);
    await controller.dispose();
  });

  test('a provider that hands back the same gone endpoint stops with an error',
      () async {
    final client = _NodesClient(['A'])..goneEndpoints.add('https://pp/ep/1');
    final p = _Provider('pushport/fcm', 'https://pp/ep')..repeatEndpoint = true;
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle(const Duration(milliseconds: 50));

    final registers = client.registersOn('A').length;
    await _settle(const Duration(milliseconds: 100));

    expect(client.registersOn('A').length, registers, reason: 'no loop');
    expect(controller.providerError, contains('gone'));
    expect(controller.lastRegistration, isFalse);
    await controller.dispose();
  });

  test('a provider that fails to start stays selected and retries on attach',
      () async {
    final client = _NodesClient(['A']);
    final p = _Provider('pushport/fcm', 'https://pp/ep')
      ..startError = Exception('subscribe failed');
    final (:controller, :kv) = _make([p]);
    controller.attach(client);
    await _settle();

    await expectLater(controller.useProvider('pushport/fcm'), throwsException);

    expect(controller.activeBackend, 'pushport/fcm');
    expect(kv.m['push_provider'], 'pushport/fcm');
    expect(controller.providerError, contains('subscribe failed'));
    expect(controller.target, isNull);

    p.startError = null;
    controller.attach(client);
    await _settle();

    expect(controller.providerError, isNull);
    expect(controller.activeBackend, 'pushport/fcm');
    expect(client.registersOn('A').last.params['endpoint'], 'https://pp/ep/1');
    await controller.dispose();
  });

  test('a switch drops the old endpoint from the device and the nodes',
      () async {
    final client = _NodesClient(['A']);
    final fcm = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([fcm]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();
    client.calls.clear();

    fcm.startError = Exception('down');
    await expectLater(controller.useProvider('pushport/fcm'), completes,
        reason: 'already active and healthy, so nothing to do');

    final up = _FakeUnifiedPush();
    final (controller: c2, kv: kv2) = _make([fcm], unifiedPush: up);
    fcm.startError = null;
    c2.attach(client);
    await c2.useProvider('pushport/fcm');
    await _settle();
    client.calls.clear();

    await c2.useDistributor('org.example.distributor');
    await _settle();

    expect(client.methodsOn('A').first, 'push.unregister');
    expect(client.registersOn('A').single.params['endpoint'],
        'https://up.example/ep');
    expect(kv2.m['push_provider'], 'unifiedpush',
        reason: 'a reconnect must not switch back to PushPort');
    await controller.dispose();
    await c2.dispose();
  });

  test('a gateway without PushPort reports why the selection cannot deliver',
      () async {
    final client = _NodesClient(['A']);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, :kv) = _make([p]);
    kv.m['push_provider'] = 'pushport/fcm';
    final noPushPort = _NoPushPortClient(client);

    controller.attach(noPushPort);
    await _settle();

    expect(p.startCount, 0);
    expect(controller.providerError, contains('no PushPort token'));
    await controller.dispose();
  });

  test('attach waits for the previous connection to unregister', () async {
    final old = _NodesClient(['A'])..unregisterGate = Completer<void>();
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(old);
    await controller.useProvider('pushport/fcm');
    await _settle();

    final unregister = controller.unregisterFromCurrentGateway();
    final next = _NodesClient(['A']);
    controller.attach(next);
    await _settle();
    expect(next.registersOn('A'), isEmpty,
        reason: 'the old unregister has not landed yet');

    old.unregisterGate!.complete();
    await unregister;
    await _settle();
    expect(next.registersOn('A'), hasLength(1));
    await controller.dispose();
  });

  test('a hung unregister gives up after the timeout', () async {
    final old = _NodesClient(['A'])..unregisterGate = Completer<void>();
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(old);
    await controller.useProvider('pushport/fcm');
    await _settle();

    await expectLater(
      controller
          .unregisterFromCurrentGateway(timeout: const Duration(milliseconds: 10)),
      completes,
    );
    await controller.dispose();
  });

  test('onResume renews a lease that came due while the link stayed up',
      () async {
    final client = _NodesClient(['A']);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();

    p.lease = PushLease(expiresAt: unixIn(const Duration(hours: 1)), renewAt: 1);
    await controller.onResume();
    await _settle();

    expect(controller.target, const PushTarget('https://pp/ep/2'));
    expect(client.registersOn('A').last.params['endpoint'], 'https://pp/ep/2');
    await controller.dispose();
  });

  test('a pause with no node connected does not throw', () async {
    final client = _NodesClient([]);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();

    await expectLater(controller.setPause(pauseIndefinite), completes);
    await controller.dispose();
  });

  test('a node that lost its record registers again after a failed setPause',
      () async {
    final client = _NodesClient(['A']);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();

    client.rpcErrors['A'] =
        const RpcError(-32603, 'push: no registration for device');
    await expectLater(controller.setPause(pauseIndefinite), throwsStateError);
    client.rpcErrors.remove('A');
    await _settle(const Duration(milliseconds: 50));

    final last = client.calls.last;
    expect(last.method, 'push.register');
    expect(last.params['paused_until'], pauseIndefinite);
    await controller.dispose();
  });

  test('a node that does not take push is not retried', () async {
    final client = _NodesClient(['A', 'B'])
      ..rpcErrors['B'] =
          const RpcError(-32600, 'push notifications not enabled on this node');
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle(const Duration(milliseconds: 100));

    expect(client.registersOn('B'), hasLength(1), reason: 'no retry');
    expect(controller.lastRegistration, isTrue, reason: 'A holds it');

    await controller.setPause(pauseIndefinite);
    expect(client.methodsOn('B'), ['push.register'], reason: 'B is skipped');

    client.rpcErrors.remove('B');
    client.nodes.remove('B');
    client.open('B');
    await _settle();
    expect(client.registersOn('B'), hasLength(2),
        reason: 'a node that opens again gets another try');
    await controller.dispose();
  });

  test('with no node that takes push the registration is not reported done',
      () async {
    final client = _NodesClient(['A'])
      ..rpcErrors['A'] = const RpcError(-32601, 'method not found');
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle(const Duration(milliseconds: 50));

    expect(client.registersOn('A'), hasLength(1));
    expect(controller.lastRegistration, isFalse);
    await controller.dispose();
  });

  test('a switch gives up on a hung unregister after the timeout', () async {
    final client = _NodesClient(['A']);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p],
        unregisterTimeout: const Duration(milliseconds: 10));
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();

    client.unregisterGate = Completer<void>();
    await expectLater(
      controller.useDistributor('org.example.distributor')
          .timeout(const Duration(seconds: 1)),
      completes,
    );
    expect(controller.activeBackend, 'unifiedpush');
    client.unregisterGate!.complete();
    await controller.dispose();
  });

  test('a node that opens during attach waits for the lease renewal',
      () async {
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(_NodesClient(['A']));
    await controller.useProvider('pushport/fcm');
    await _settle();
    p.lease = PushLease(expiresAt: unixIn(const Duration(hours: 1)), renewAt: 1);

    final next = _NodesClient(['A']);
    controller.attach(next);
    next.open('B');
    await _settle();
    await _settle();

    expect(next.registersOn('B').map((c) => c.params['endpoint']),
        ['https://pp/ep/2'],
        reason: 'B gets only the renewed endpoint');
    await controller.dispose();
  });

  test('with no node connected the registration stays pending', () async {
    final client = _NodesClient([]);
    final p = _Provider('pushport/fcm', 'https://pp/ep');
    final (:controller, kv: _) = _make([p]);
    controller.attach(client);
    await controller.useProvider('pushport/fcm');
    await _settle();

    expect(controller.lastRegistration, isNull);
    expect(client.gatewayCalls, isNot(contains('push.register')));

    client.open('A');
    await _settle();
    expect(client.registersOn('A'), hasLength(1));
    expect(controller.lastRegistration, isTrue);
    await controller.dispose();
  });
}

/// Wraps a client so server.info reports no PushPort token.
class _NoPushPortClient implements GatewayClient, NodeFanout {
  _NoPushPortClient(this.inner);
  final _NodesClient inner;

  @override
  Future<Object?> call(String method, [Object? params]) async {
    if (method == 'server.info') return {'pushPortConfigured': false};
    return inner.call(method, params);
  }

  @override
  Future<Object?> callNodeById(String nodeId, String method, [Object? params]) =>
      inner.callNodeById(nodeId, method, params);

  @override
  Future<List<String>> fanoutNodeIds() => inner.fanoutNodeIds();

  @override
  Stream<String> get nodeOpened => inner.nodeOpened;

  @override
  Stream<RpcMessage> get notifications => const Stream.empty();

  @override
  FutureOr<void> close() {}
}
