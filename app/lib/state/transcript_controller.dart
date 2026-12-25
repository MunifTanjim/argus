import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../e2e/aggregate.dart' show splitCompositeId;
import '../e2e/e2e_client.dart' show followNodeSwitches;
import '../models/entry.dart';
import '../transport/jsonrpc.dart';
import '../transport/gateway_client.dart';
import 'transcript.dart';

// Keyed by transcriptKey. The controller drives subscribe/dispatch externally, so
// each key gets its own TranscriptNotifier. Only the most recently used ones
// stay in memory once no screen listens (TranscriptKeepAlive).
final transcriptProvider = NotifierProvider.autoDispose
    .family<TranscriptNotifier, TranscriptState, String>(TranscriptNotifier.new);

/// The [transcriptProvider] key of a session: its agent session id, which
/// changes on /clear, else the argus id.
String transcriptKey(String sessionId, String? agentSessionId) =>
    (agentSessionId != null && agentSessionId.isNotEmpty)
        ? agentSessionId
        : sessionId;

/// Opens (or re-opens) a subscription and seeds the store with the catch-up
/// delta. Sends have_entries = current cached length (0 for disk-restored
/// entries) so the server can send a minimal catch-up after a reconnect.
Future<void> subscribeTranscript(
  GatewayClient client,
  TranscriptNotifier store, {
  required String sessionId,
  String? agentId,
  required String subId,
}) async {
  store.setSubId(subId);
  try {
    final result = await client.call('transcript.subscribe', {
      'sub_id': subId,
      'session_id': sessionId,
      if (agentId != null && agentId.isNotEmpty) 'agent_id': agentId,
      'have_entries': store.haveEntries,
    });
    store.applyDelta(TranscriptDelta.fromJson(result as Map<String, dynamic>));
  } catch (e) {
    store.setError(subId, e);
  }
}

/// Brings [store] up to date with one catch-up and no live stream, so the
/// session opens with current entries. Skips a store that a screen streams
/// into already or that a prefetch waits on.
Future<void> prefetchTranscript(
  GatewayClient client,
  TranscriptNotifier store, {
  required String sessionId,
}) async {
  if (store.streaming || store.prefetching) return;
  store.beginPrefetch();
  try {
    final sub = newSubId();
    await subscribeTranscript(client, store, sessionId: sessionId, subId: sub);
    unsubscribeTranscript(client, sub);
  } finally {
    store.endPrefetch();
  }
}

/// Closes subscription [sub]; best-effort, ignoring failures on a
/// possibly-dead link.
void unsubscribeTranscript(GatewayClient client, String sub) => unawaited(
    client.call('transcript.unsubscribe', {'sub_id': sub}).catchError(
        (_) => null));

/// Routes a server push to the store. The store filters by sub_id.
void dispatchDelta(RpcMessage m, TranscriptNotifier store) {
  if (m.method != 'transcript.delta') return;
  store.applyDelta(TranscriptDelta.fromJson(m.params as Map<String, dynamic>));
}

/// An open transcript subscription that the UI disposes on teardown. Lets
/// screens hold the handle without depending on the concrete controller.
abstract class TranscriptSubscription {
  void dispose();
}

/// Owns the imperative lifecycle for one open session's transcript: notification
/// listener, (re)subscribe, and unsubscribe. The detail screen creates one of
/// these in its State and disposes it on teardown.
class TranscriptController implements TranscriptSubscription {
  TranscriptController({
    required this.client,
    required this.store,
    required this.sessionId,
    this.agentId,
  });

  final GatewayClient client;
  final TranscriptNotifier store;
  final String sessionId;
  final String? agentId;

  StreamSubscription<RpcMessage>? _sub;
  StreamSubscription<Object?>? _switchSub;

  // This controller's own subscription. A screen that replaces this one can
  // subscribe the same store before this one is disposed, so the store's
  // current sub id can belong to the replacement.
  String _subId = newSubId();

  void start() {
    store.attach();
    _sub = client.notifications.listen((m) => dispatchDelta(m, store));
    // The node drops the old link's subscriptions when it moves to another.
    _switchSub = followNodeSwitches(
      client,
      splitCompositeId(sessionId).$1,
      _resubscribe,
    );
    subscribeTranscript(client, store,
        sessionId: sessionId, agentId: agentId, subId: _subId);
  }

  // A fresh sub id, so the unsubscribe of the dropped one cannot close it.
  void _resubscribe() {
    unsubscribeTranscript(client, _subId);
    _subId = newSubId();
    subscribeTranscript(client, store,
        sessionId: sessionId, agentId: agentId, subId: _subId);
  }

  @override
  void dispose() {
    store.detach();
    _sub?.cancel();
    _switchSub?.cancel();
    unsubscribeTranscript(client, _subId);
  }
}
