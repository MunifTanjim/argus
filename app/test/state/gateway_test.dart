import 'dart:async';
import 'dart:convert';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/session.dart';
import 'package:argus/data/client_identity_store.dart';
import 'package:argus/data/trust_chain_store.dart';
import 'package:argus/pairing/gateway_store.dart';
import 'package:argus/pairing/pairing_uri.dart';
import 'package:argus/pairing/profile_store.dart';
import 'package:argus/push/push_controller.dart';
import 'package:argus/state/gateway.dart';
import 'package:argus/state/profiles.dart';
import 'package:argus/state/push.dart';
import 'package:argus/state/sessions.dart';
import 'package:argus/state/transcript_controller.dart';
import 'package:argus/transport/connection.dart';
import 'package:argus/transport/gateway_client.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:argus/transport/rpc_client.dart';
import 'package:argus/transport/ssh_hostkey_store.dart';
import 'package:argus/transport/ssh_key_store.dart';

const _s1 =
    '{"id":"mac:%1","agent":"t","status":"working","source":"hooked","tmux":{"server":"argus","pane_id":"%1","session_name":"s","window_index":0,"current_path":"/p"},"node_label":"mac"}';

class _MemKv implements SecureKv {
  final _m = <String, String>{};
  @override
  Future<String?> read(String k) async => _m[k];
  @override
  Future<void> write(String k, String v) async => _m[k] = v;
  @override
  Future<void> delete(String k) async => _m.remove(k);
}

// Minimal PushController that avoids platform-channel calls in init().
class _FakePushController extends PushController {
  /// Holds the unregister open until completed.
  Completer<void>? unregisterGate;
  var unregisters = 0;

  @override
  Future<void> init() async {}
  @override
  void attach(GatewayClient client) {}
  @override
  Future<void> unregisterFromCurrentGateway({
    Duration timeout = pushUnregisterTimeout,
  }) {
    unregisters++;
    return unregisterGate?.future ?? Future.value();
  }
}

ProviderContainer _container(_FakePushController push) {
  final kv = _MemKv();
  return ProviderContainer(
    overrides: [
      sshKeyStoreProvider.overrideWithValue(SshKeyStore(kv)),
      hostKeyStoreProvider.overrideWithValue(HostKeyStore(kv)),
      clientIdentityStoreProvider.overrideWithValue(ClientIdentityStore(kv)),
      trustChainStoreProvider.overrideWithValue(TrustChainStore(kv)),
      profileStoreProvider.overrideWithValue(ProfileStore(kv)),
      pushControllerProvider.overrideWithValue(push),
    ],
  );
}

void main() {
  test('loadSessions populates the store from sessions.list', () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);

    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(sessionsProvider.notifier);

    final fut = loadSessions(client, store);
    final id = (jsonDecode(sent.single.trim()) as Map)['id'] as String;
    incoming.add(
      RpcMessage.fromJson(
        jsonDecode('{"jsonrpc":"2.0","id":"$id","result":[$_s1]}'),
      ),
    );
    await fut;

    expect(container.read(sessionsProvider).containsKey('mac:%1'), isTrue);
  });

  test('dispatchEvent applies session.event, ignores others', () {
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(sessionsProvider.notifier);

    dispatchEvent(
      RpcMessage.fromJson(
        jsonDecode(
          '{"jsonrpc":"2.0","method":"session.event","params":{"type":"added","session":$_s1}}',
        ),
      ),
      store,
    );
    expect(container.read(sessionsProvider).containsKey('mac:%1'), isTrue);

    dispatchEvent(
      RpcMessage.fromJson(
        jsonDecode('{"jsonrpc":"2.0","method":"transcript.delta","params":{}}'),
      ),
      store,
    );
    expect(container.read(sessionsProvider).length, 1);
  });

  test(
    'gatewayProvider onDispose defers provider resets; no Riverpod assertion',
    () async {
      final kv = _MemKv();
      final container = ProviderContainer(
        overrides: [
          sshKeyStoreProvider.overrideWithValue(SshKeyStore(kv)),
          hostKeyStoreProvider.overrideWithValue(HostKeyStore(kv)),
          clientIdentityStoreProvider.overrideWithValue(
            ClientIdentityStore(kv),
          ),
          trustChainStoreProvider.overrideWithValue(TrustChainStore(kv)),
          profileStoreProvider.overrideWithValue(ProfileStore(kv)),
          pushControllerProvider.overrideWithValue(_FakePushController()),
        ],
      );
      addTearDown(container.dispose);

      // SSH URL + empty keyStore → connectForCredentials throws StateError
      // immediately; ConnectionManager catches it and stays in reconnecting —
      // no real I/O required.
      container
          .read(credentialsProvider.notifier)
          .state = const GatewayCredentials(
        'ssh://gw.example.ts.net',
        'tok',
        e2eEnabled: false,
      );

      container.read(gatewayProvider);

      await Future.microtask(() {});

      container
          .read(sessionsProvider.notifier)
          .replaceAll(parseSessions([jsonDecode(_s1)]));
      container.read(equivocationProvider.notifier).state = true;

      expect(container.read(sessionsProvider), isNotEmpty);
      expect(container.read(equivocationProvider), isTrue);
      expect(
        container.read(sessionsLoadingProvider),
        isTrue,
        reason: 'sessions are not known while the first dial is under way',
      );

      // Disconnect: setting credentials to null rebuilds gatewayProvider
      // (returning null) and disposes the old instance, triggering onDispose.
      container.read(credentialsProvider.notifier).state = null;

      // onDispose defers the resets to a microtask; pump it.
      await Future.microtask(() {});

      expect(
        container.read(sessionsProvider),
        isEmpty,
        reason: 'sessions must be cleared after gateway dispose',
      );
      expect(
        container.read(equivocationProvider),
        isFalse,
        reason: 'equivocation must be reset after gateway dispose',
      );
      expect(
        container.read(sessionsLoadingProvider),
        isFalse,
        reason: 'loading must be reset after gateway dispose',
      );
    },
  );
  test('a disconnect closes the link only after the push unregister went out',
      () async {
    final push = _FakePushController()..unregisterGate = Completer<void>();
    final container = _container(push);
    addTearDown(container.dispose);
    // SSH URL + empty keyStore: the dial fails at once and the manager keeps
    // retrying, with no real I/O.
    container.read(credentialsProvider.notifier).state =
        const GatewayCredentials('ssh://gw.example.ts.net', 'tok', e2eEnabled: false);
    final manager = container.read(gatewayProvider)!;
    await Future.microtask(() {});

    container.read(credentialsProvider.notifier).state = null;
    container.read(gatewayProvider);
    await pumpEventQueue();

    expect(push.unregisters, 1);
    expect(manager.state, isNot(ConnState.disconnected),
        reason: 'the link stays open while the unregister is out');

    push.unregisterGate!.complete();
    await pumpEventQueue();

    expect(manager.state, ConnState.disconnected);
  });

  group('awaitsNewInput', () {
    Session s(String status, {String? kind, String? req}) =>
        Session.fromJson(jsonDecode(_s1) as Map<String, dynamic>
          ..['status'] = status
          ..['interaction'] = kind == null
              ? null
              : {'kind': kind, 'request_id': ?req});

    test('a change to awaiting input', () {
      expect(awaitsNewInput(s('working'), s('awaiting_input', kind: 'idle')),
          isTrue);
      expect(
          awaitsNewInput(
              s('working'), s('awaiting_input', kind: 'permission', req: 'r1')),
          isTrue);
    });

    test('a new decision while awaiting input', () {
      final asked = s('awaiting_input', kind: 'question', req: 'r1');
      expect(awaitsNewInput(asked, s('awaiting_input', kind: 'question', req: 'r2')),
          isTrue);
      expect(awaitsNewInput(s('awaiting_input', kind: 'terminal'), asked), isTrue);
    });

    test('no change, another status, or no previous session', () {
      final asked = s('awaiting_input', kind: 'question', req: 'r1');
      expect(awaitsNewInput(asked, s('awaiting_input', kind: 'question', req: 'r1')),
          isFalse);
      expect(awaitsNewInput(asked, s('working')), isFalse);
      expect(awaitsNewInput(null, asked), isFalse);
    });
  });

  test('dispatchEvent reports a session that changed to awaiting input', () {
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(sessionsProvider.notifier);
    final awaiting = <String>[];
    void send(String status) => dispatchEvent(
          RpcMessage.fromJson(jsonDecode(
              '{"jsonrpc":"2.0","method":"session.event","params":{"type":"updated","session":${_s1.replaceFirst('"working"', '"$status"')}}}')),
          store,
          onAwaiting: (s) => awaiting.add(s.id),
        );

    send('working');
    send('awaiting_input');
    send('awaiting_input');
    expect(awaiting, ['mac:%1']);
  });

  test('prefetchAwaitingSession fills the store of the transcript key',
      () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final s = Session.fromJson(jsonDecode(_s1) as Map<String, dynamic>
      ..['status'] = 'awaiting_input'
      ..['agent_session_id'] = 'agent-1');

    prefetchAwaitingSession(
        client, (key) => container.read(transcriptProvider(key).notifier), s);
    final req = jsonDecode(sent.single.trim()) as Map;
    expect(req['method'], 'transcript.subscribe');
    expect((req['params'] as Map)['session_id'], 'mac:%1');
    final sub = (req['params'] as Map)['sub_id'] as String;
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"${req['id']}","result":{"sub_id":"$sub","from_index":0,"entries":[{"id":"c1","kind":"user","text":"hi"}]}}')));
    await pumpEventQueue();

    expect(container.read(transcriptProvider('agent-1')).entries.single.id,
        'c1');
  });
}
