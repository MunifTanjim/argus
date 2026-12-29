// app/test/state/control_test.dart
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/core/result.dart';
import 'package:argus/state/compat.dart';
import 'package:argus/state/grouping.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:argus/transport/rpc_client.dart';
import 'package:argus/state/control.dart';

import '../support/fake_gateway_client.dart';

class _StubService extends SessionService {
  _StubService(this.onInfo) : super(() => null);
  final ServerInfo Function() onInfo;
  @override
  Future<Result<ServerInfo>> serverInfo() async => Result.ok(onInfo());
}

void main() {
  test('respond calls sessions.respond with params', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).respond({'session_id': 's', 'behavior': 'allow'});
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.respond"'));
    expect(frames.single, contains('"behavior":"allow"'));
  });

  test('sendInput calls sessions.input with submit+prepare', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).sendInput('s', 'hi');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.input"'));
    expect(frames.single, contains('"submit":true'));
    expect(frames.single, contains('"prepare":true'));
  });

  test('null client surfaces Error instead of silently no-op', () async {
    expect(await SessionService(() => null).respond({'x': 1}), isA<Error<void>>());
    expect(await SessionService(() => null).sendInput('s', 'hi'),
        isA<Error<void>>());
  });

  test('sendKeys emits sessions.key with keys', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).sendKeys('s', ['Enter', 'Tab']);
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.key"'));
    expect(frames.single, contains('"keys":["Enter","Tab"]'));
  });

  test('sendRaw emits sessions.input with submit:false and prepare:false',
      () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).sendRaw('s', 'hello');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.input"'));
    expect(frames.single, contains('"submit":false'));
    expect(frames.single, contains('"prepare":false'));
  });

  test('capture emits sessions.capture and returns Ok with the fed screen',
      () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);

    String idOf(String frame) {
      final Map<String, dynamic> json =
          // ignore: avoid_dynamic_calls
          (jsonDecode(frame.trim()) as Map<String, dynamic>);
      return json['id'] as String;
    }

    final fut = SessionService(() => client).capture('s');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.capture"'));
    final id = idOf(frames.single);
    incoming.add(RpcMessage.fromJson(
        jsonDecode('{"jsonrpc":"2.0","id":"$id","result":{"screen":"X"}}')));
    final result = await fut;
    expect(result, isA<Ok<String>>());
    expect((result as Ok<String>).value, 'X');
  });

  test('null client: capture returns Error', () async {
    expect(await SessionService(() => null).capture('s'), isA<Error<String>>());
  });

  test('null client: sendKeys returns Error', () async {
    expect(await SessionService(() => null).sendKeys('s', ['Enter']),
        isA<Error<void>>());
  });

  test('null client: sendRaw returns Error', () async {
    expect(
        await SessionService(() => null).sendRaw('s', 'hi'), isA<Error<void>>());
  });

  // --- spawn/kill tests ---

  test('spawn(prompt only) emits sessions.spawn with prompt and no optional keys',
      () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).spawn(prompt: 'do the thing');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.spawn"'));
    expect(frames.single, contains('"prompt":"do the thing"'));
    expect(frames.single, isNot(contains('"node_id"')));
    expect(frames.single, isNot(contains('"cwd"')));
  });

  test('spawn with no prompt sends no prompt key', () async {
    final frames = <String>[];
    final client = RpcClient(
        incoming: StreamController<RpcMessage>().stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).spawn(prompt: '');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.spawn"'));
    expect(frames.single, isNot(contains('"prompt"')));
  });

  test('spawn with all args includes prompt, node_id, cwd', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client)
        .spawn(nodeId: 'n', cwd: '/p', prompt: 'do the thing');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.spawn"'));
    expect(frames.single, contains('"prompt":"do the thing"'));
    expect(frames.single, contains('"node_id":"n"'));
    expect(frames.single, contains('"cwd":"/p"'));
  });

  test('spawn sends model only when set', () async {
    Future<String> frameFor({String? model}) async {
      final frames = <String>[];
      final client = RpcClient(
          incoming: StreamController<RpcMessage>().stream,
          sendFrame: frames.add);
      // ignore: unawaited_futures
      SessionService(() => client).spawn(model: model, prompt: 'p');
      await Future<void>.delayed(Duration.zero);
      return frames.single;
    }

    expect(await frameFor(), isNot(contains('"model"')));
    expect(await frameFor(model: ''), isNot(contains('"model"')));
    expect(await frameFor(model: 'sonnet'), contains('"model":"sonnet"'));
  });

  test('spawn sends name only when set', () async {
    Future<String> frameFor({String? name}) async {
      final frames = <String>[];
      final client = RpcClient(
          incoming: StreamController<RpcMessage>().stream,
          sendFrame: frames.add);
      // ignore: unawaited_futures
      SessionService(() => client).spawn(name: name, prompt: 'p');
      await Future<void>.delayed(Duration.zero);
      return frames.single;
    }

    expect(await frameFor(), isNot(contains('"name"')));
    expect(await frameFor(name: ''), isNot(contains('"name"')));
    expect(await frameFor(name: 'reviewer'), contains('"name":"reviewer"'));
  });

  test('listModels sends agent and node and parses the models', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client = RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    final fut = SessionService(() => client).listModels('n', 'claude');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"agent.model.list"'));
    expect(frames.single, contains('"agent":"claude"'));
    expect(frames.single, contains('"node_id":"n"'));
    final id = (jsonDecode(frames.single.trim()) as Map)['id'];
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"models":[{"id":"opus","name":"Opus"}]}}')));
    final models = (await fut as Ok<List<ModelInfo>>).value;
    expect(models.single.id, 'opus');
    expect(models.single.name, 'Opus');
  });

  test('listModels maps method-not-found to an empty list', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client = RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    final fut = SessionService(() => client).listModels(null, 'claude');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, isNot(contains('"node_id"')));
    final id = (jsonDecode(frames.single.trim()) as Map)['id'];
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","error":{"code":-32601,"message":"nope"}}')));
    expect((await fut as Ok<List<ModelInfo>>).value, isEmpty);
  });

  test('completePrompt sends the session and trigger and parses the items',
      () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client = RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    final fut = SessionService(() => client).completePrompt('s', '/');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"session.prompt.complete"'));
    expect(frames.single, contains('"session_id":"s"'));
    expect(frames.single, contains('"trigger":"/"'));
    final id = (jsonDecode(frames.single.trim()) as Map)['id'];
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"items":[{"name":"compact","description":"Compact it"}]}}')));
    final items = (await fut as Ok<List<PromptCompletion>>).value;
    expect(items.single.name, 'compact');
    expect(items.single.description, 'Compact it');
  });

  test('completePrompt maps method-not-found to an empty list', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client = RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    final fut = SessionService(() => client).completePrompt('s', '/');
    await Future<void>.delayed(Duration.zero);
    final id = (jsonDecode(frames.single.trim()) as Map)['id'];
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","error":{"code":-32601,"message":"nope"}}')));
    expect((await fut as Ok<List<PromptCompletion>>).value, isEmpty);
  });

  test('nodes derives from server.info and parses id/label', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);

    String idOf(String frame) =>
        (jsonDecode(frame.trim()) as Map<String, dynamic>)['id'] as String;

    final fut = SessionService(() => client).nodes();
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"server.info"'));
    final id = idOf(frames.single);
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"version":"1.0","nodes":[{"id":"n1","label":"Box One","capabilities":{"spawn_session":false}},{"id":"n2","label":"","capabilities":{"spawn_session":true,"terminal":true,"host_wakelock":true}}]}}')));

    final result = await fut;
    final nodes = (result as Ok<List<NodeRef>>).value;
    expect(nodes, hasLength(2));
    expect(nodes[0].id, 'n1');
    expect(nodes[0].label, 'Box One');
    // capabilities.spawn_session is parsed onto the NodeRef.
    expect(nodes[0].spawnSupported, isFalse);
    // Empty label falls back to the id.
    expect(nodes[1].id, 'n2');
    expect(nodes[1].label, 'n2');
    expect(nodes[1].spawnSupported, isTrue);
    // capabilities.terminal is parsed too; a missing key means no terminals.
    expect(nodes[0].terminalSupported, isFalse);
    expect(nodes[1].terminalSupported, isTrue);
    // A missing host_wakelock key means no wakelock.
    expect(nodes[0].hostWakelockSupported, isFalse);
    expect(nodes[1].hostWakelockSupported, isTrue);
  });

  test('serverInfo emits server.info and parses version + nodes', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);

    String idOf(String frame) =>
        (jsonDecode(frame.trim()) as Map<String, dynamic>)['id'] as String;

    final fut = SessionService(() => client).serverInfo();
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"server.info"'));
    final id = idOf(frames.single);
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"version":"1.2.3","nodes":[{"id":"n1","label":"Box","version":"1.2.3","capabilities":{"spawn_session":true}}]}}')));

    final info = (await fut as Ok<ServerInfo>).value;
    expect(info.version, '1.2.3');
    expect(info.nodes, hasLength(1));
    expect(info.nodes[0].label, 'Box');
    expect(info.nodes[0].version, '1.2.3');
    expect(info.nodes[0].spawnSupported, isTrue);
  });

  test('serverInfo flags nodes below the minimum version and drops their capabilities',
      () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);

    final fut = SessionService(() => client).serverInfo();
    await Future<void>.delayed(Duration.zero);
    final id = (jsonDecode(frames.single.trim()) as Map<String, dynamic>)['id'];
    const caps = '{"spawn_session":true,"terminal":true,"host_wakelock":true}';
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"version":"$minServerVersion","nodes":['
        '{"id":"old","version":"0.1.1","capabilities":$caps},'
        '{"id":"new","version":"$minNodeVersion","capabilities":$caps}]}}')));

    final nodes = (await fut as Ok<ServerInfo>).value.nodes;
    expect(nodes[0].outdated, isTrue);
    expect(nodes[0].spawnSupported, isFalse);
    expect(nodes[0].terminalSupported, isFalse);
    expect(nodes[0].hostWakelockSupported, isFalse);
    expect(nodes[1].outdated, isFalse);
    expect(nodes[1].spawnSupported, isTrue);
  });

  test('null client: nodes returns Error', () async {
    expect(await SessionService(() => null).nodes(), isA<Error>());
  });

  test('serverInfoProvider refetches when the roster revision bumps', () async {
    var calls = 0;
    final container = ProviderContainer(overrides: [
      sessionServiceProvider.overrideWithValue(
        _StubService(() {
          calls++;
          return const ServerInfo(version: '1', nodes: []);
        }),
      ),
    ]);
    addTearDown(container.dispose);
    final sub = container.listen(serverInfoProvider, (_, __) {});
    addTearDown(sub.close);

    await container.read(serverInfoProvider.future);
    expect(calls, 1);

    container.read(rosterRevisionProvider.notifier).state++;
    await Future<void>.delayed(Duration.zero);
    await container.read(serverInfoProvider.future);
    expect(calls, 2, reason: 'a roster change must trigger a server.info refetch');
  });

  test('kill emits sessions.kill with session_id', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);
    // ignore: unawaited_futures
    SessionService(() => client).kill('s');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"sessions.kill"'));
    expect(frames.single, contains('"session_id":"s"'));
  });

  test('null client: spawn returns Error carrying StateError', () async {
    final result = await SessionService(() => null).spawn(prompt: 'x');
    expect(result, isA<Error<void>>());
    expect((result as Error<void>).error, isA<StateError>());
  });

  test('null client: kill returns Error carrying StateError', () async {
    final result = await SessionService(() => null).kill('s');
    expect(result, isA<Error<void>>());
    expect((result as Error<void>).error, isA<StateError>());
  });

  test('rename emits session.rename and returns whether it applied', () async {
    final frames = <String>[];
    final incoming = StreamController<RpcMessage>();
    final client =
        RpcClient(incoming: incoming.stream, sendFrame: frames.add);

    final fut = SessionService(() => client).rename('s', 'New');
    await Future<void>.delayed(Duration.zero);
    expect(frames.single, contains('"method":"session.rename"'));
    expect(frames.single, contains('"session_id":"s"'));
    expect(frames.single, contains('"name":"New"'));
    final id =
        (jsonDecode(frames.single.trim()) as Map<String, dynamic>)['id'];
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"name":"New","applied":true}}')));
    final result = await fut;
    expect(result, isA<Ok<bool>>());
    expect((result as Ok<bool>).value, isTrue);
  });

  test('null client: rename returns Error carrying StateError', () async {
    final result = await SessionService(() => null).rename('s', 'New');
    expect(result, isA<Error<bool>>());
    expect((result as Error<bool>).error, isA<StateError>());
  });

  test('reconnect: after swap, respond uses new client not old', () async {
    final framesA = <String>[];
    final framesB = <String>[];
    final incomingA = StreamController<RpcMessage>();
    final incomingB = StreamController<RpcMessage>();
    final clientA =
        RpcClient(incoming: incomingA.stream, sendFrame: framesA.add);
    final clientB =
        RpcClient(incoming: incomingB.stream, sendFrame: framesB.add);

    // Mutable variable simulating the manager's internal _client field.
    RpcClient? current = clientA;
    final control = SessionService(() => current);

    // First call goes through clientA.
    // ignore: unawaited_futures
    control.respond({'session_id': 's', 'behavior': 'allow'});
    await Future<void>.delayed(Duration.zero);
    expect(framesA.length, 1);
    expect(framesB, isEmpty);

    // Simulate reconnect: swap to clientB.
    current = clientB;

    // Second call must go through clientB, not clientA.
    // ignore: unawaited_futures
    control.respond({'session_id': 's', 'behavior': 'deny'});
    await Future<void>.delayed(Duration.zero);
    expect(framesA.length, 1, reason: 'clientA must not receive a second frame');
    expect(framesB.length, 1, reason: 'clientB must receive the frame');
    expect(framesB.single, contains('"method":"sessions.respond"'));
    expect(framesB.single, contains('"behavior":"deny"'));
  });

  group('image attachments', () {
    final bytes = Uint8List.fromList([0x89, 0x50]);

    test('uploadFile sends file.upload and returns the id', () async {
      final c = FakeGatewayClient((m, p) async => {'id': 'u1'});
      final r = await SessionService(() => c).uploadFile('n:%1', bytes);
      expect((r as Ok<String>).value, 'u1');
      final (method, params) = c.calls.single;
      expect(method, 'file.upload');
      expect(params, {'session_id': 'n:%1', 'data': bytes});
    });

    test('sendInputWithImages sends attachments and returns the warning',
        () async {
      final c = FakeGatewayClient(
          (m, p) async => {'warning': 'only 0 of 1 images'});
      final r = await SessionService(() => c)
          .sendInputWithImages('n:%1', 'a [Image #1]', ['u1']);
      expect((r as Ok<String?>).value, 'only 0 of 1 images');
      final (method, params) = c.calls.single;
      expect(method, 'sessions.input');
      expect(params, {
        'session_id': 'n:%1',
        'text': 'a [Image #1]',
        'submit': true,
        'prepare': false,
        'attachments': ['u1'],
      });
    });

    test('sendInputWithImages returns no warning for a null result',
        () async {
      final c = FakeGatewayClient((m, p) async => null);
      final r = await SessionService(() => c)
          .sendInputWithImages('n:%1', 'a [Image #1]', ['u1']);
      expect((r as Ok<String?>).value, isNull);
    });

    test('an rpc error comes back as Error with the RpcError', () async {
      final c = FakeGatewayClient(
          (m, p) async => throw const RpcError(4040, 'unknown upload'));
      final r = await SessionService(() => c)
          .sendInputWithImages('n:%1', 'a [Image #1]', ['u1']);
      final e = (r as Error).error as RpcError;
      expect(e.code, 4040);
    });
  });
}
