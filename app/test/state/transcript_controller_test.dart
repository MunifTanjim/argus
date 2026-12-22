import 'dart:async';
import 'dart:convert';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:argus/transport/rpc_client.dart';
import 'package:argus/state/transcript_controller.dart';

const _chunk = '{"id":"c1","kind":"user","text":"hi"}';

void main() {
  test('subscribeTranscript seeds the store from the catch-up delta', () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);

    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);

    final fut = subscribeTranscript(client, store,
        sessionId: 'sess', subId: 'sub1');
    final req = jsonDecode(sent.single.trim()) as Map;
    expect(req['method'], 'transcript.subscribe');
    expect((req['params'] as Map)['session_id'], 'sess');
    final id = req['id'] as String;
    final sub = (req['params'] as Map)['sub_id'] as String;

    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"sub_id":"$sub","from_index":0,"entries":[$_chunk]}}')));
    await fut;

    expect(container.read(transcriptProvider('sess')).entries.single.id, 'c1');
  });

  test('subscribe sends have_entries 0 after a restore', () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);

    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);
    store.restore([
      const Entry(id: 'a', kind: EntryKind.user, text: 'a'),
      const Entry(id: 'b', kind: EntryKind.user, text: 'b'),
    ]);

    final fut = subscribeTranscript(client, store,
        sessionId: 'sess', subId: 'sub1');
    final req = jsonDecode(sent.single.trim()) as Map;
    expect((req['params'] as Map)['have_entries'], 0);
    final id = req['id'] as String;
    final sub = (req['params'] as Map)['sub_id'] as String;
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"$id","result":{"sub_id":"$sub","from_index":0,"entries":[$_chunk]}}')));
    await fut;
  });

  test('dispatchDelta applies a matching push, ignores other methods', () {
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);
    store.setSubId('sub1');

    dispatchDelta(
        RpcMessage.fromJson(jsonDecode(
            '{"jsonrpc":"2.0","method":"transcript.delta","params":{"sub_id":"sub1","from_index":0,"entries":[$_chunk]}}')),
        store);
    expect(container.read(transcriptProvider('sess')).entries.length, 1);

    dispatchDelta(
        RpcMessage.fromJson(jsonDecode(
            '{"jsonrpc":"2.0","method":"session.event","params":{}}')),
        store);
    expect(container.read(transcriptProvider('sess')).entries.length, 1);
  });
  test('prefetchTranscript applies one catch-up, then unsubscribes', () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);

    final fut = prefetchTranscript(client, store, sessionId: 'sess');
    final req = jsonDecode(sent.single.trim()) as Map;
    final sub = (req['params'] as Map)['sub_id'] as String;
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"${req['id']}","result":{"sub_id":"$sub","from_index":0,"entries":[$_chunk]}}')));
    await fut;

    expect(container.read(transcriptProvider('sess')).entries.single.id, 'c1');
    final unsub = jsonDecode(sent.last.trim()) as Map;
    expect(unsub['method'], 'transcript.unsubscribe');
    expect((unsub['params'] as Map)['sub_id'], sub);
  });

  test('prefetchTranscript skips a store a screen streams into', () async {
    final sent = <String>[];
    final client = RpcClient(
        incoming: const Stream<RpcMessage>.empty(), sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);

    final controller =
        TranscriptController(client: client, store: store, sessionId: 'sess')
          ..start();
    sent.clear();
    await prefetchTranscript(client, store, sessionId: 'sess');
    expect(sent, isEmpty);

    controller.dispose();
    expect(store.streaming, isFalse);
  });

  test('prefetchTranscript runs once at a time per store', () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);

    final first = prefetchTranscript(client, store, sessionId: 'sess');
    await prefetchTranscript(client, store, sessionId: 'sess');
    expect(sent, hasLength(1), reason: 'a prefetch is in flight');

    final req = jsonDecode(sent.single.trim()) as Map;
    final sub = (req['params'] as Map)['sub_id'] as String;
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"${req['id']}","result":{"sub_id":"$sub","from_index":0,"entries":[$_chunk]}}')));
    await first;
    sent.clear();

    unawaited(prefetchTranscript(client, store, sessionId: 'sess'));
    expect(jsonDecode(sent.single.trim())['method'], 'transcript.subscribe',
        reason: 'the first prefetch finished');
  });

  test('a screen that opens during a prefetch keeps its own catch-up',
      () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);
    Map request(int i) => jsonDecode(sent[i].trim()) as Map;
    void reply(Map req, String entryId) => incoming.add(RpcMessage.fromJson(
        jsonDecode('{"jsonrpc":"2.0","id":"${req['id']}","result":{"sub_id":'
            '"${(req['params'] as Map)['sub_id']}","from_index":0,"entries":'
            '[{"id":"$entryId","kind":"user","text":"hi"}]}}')));

    final prefetch = prefetchTranscript(client, store, sessionId: 'sess');
    final controller =
        TranscriptController(client: client, store: store, sessionId: 'sess')
          ..start();
    addTearDown(controller.dispose);
    final prefetchReq = request(0), screenReq = request(1);

    reply(screenReq, 'screen');
    await pumpEventQueue();
    reply(prefetchReq, 'prefetch');
    await prefetch;

    expect(container.read(transcriptProvider('sess')).entries.single.id,
        'screen');
  });

  test('a failed prefetch leaves the error off an open screen', () async {
    final incoming = StreamController<RpcMessage>();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);
    Map request(int i) => jsonDecode(sent[i].trim()) as Map;

    final prefetch = prefetchTranscript(client, store, sessionId: 'sess');
    final controller =
        TranscriptController(client: client, store: store, sessionId: 'sess')
          ..start();
    addTearDown(controller.dispose);
    final prefetchReq = request(0), screenReq = request(1);

    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"${screenReq['id']}","result":{"sub_id":'
        '"${(screenReq['params'] as Map)['sub_id']}","from_index":0,'
        '"entries":[{"id":"screen","kind":"user","text":"hi"}]}}')));
    await pumpEventQueue();
    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","id":"${prefetchReq['id']}","error":'
        '{"code":-32000,"message":"node offline"}}')));
    await prefetch;

    final state = container.read(transcriptProvider('sess'));
    expect(state.error, isNull);
    expect(state.entries.single.id, 'screen');
  });

  test('a screen that closes after its replacement opened keeps the new stream',
      () async {
    final incoming = StreamController<RpcMessage>.broadcast();
    final sent = <String>[];
    final client = RpcClient(incoming: incoming.stream, sendFrame: sent.add);
    addTearDown(client.close);
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final store = container.read(transcriptProvider('sess').notifier);
    String subOf(int i) =>
        ((jsonDecode(sent[i].trim()) as Map)['params'] as Map)['sub_id']
            as String;

    final old =
        TranscriptController(client: client, store: store, sessionId: 'sess')
          ..start();
    final replacement =
        TranscriptController(client: client, store: store, sessionId: 'sess')
          ..start();
    addTearDown(replacement.dispose);
    final oldSub = subOf(0), newSub = subOf(1);
    sent.clear();

    old.dispose();
    final unsub = jsonDecode(sent.single.trim()) as Map;
    expect(unsub['method'], 'transcript.unsubscribe');
    expect((unsub['params'] as Map)['sub_id'], oldSub);
    expect(store.streaming, isTrue);

    incoming.add(RpcMessage.fromJson(jsonDecode(
        '{"jsonrpc":"2.0","method":"transcript.delta","params":{"sub_id":'
        '"$newSub","from_index":0,"entries":[$_chunk]}}')));
    await pumpEventQueue();
    expect(container.read(transcriptProvider('sess')).entries.single.id, 'c1');
  });
}
