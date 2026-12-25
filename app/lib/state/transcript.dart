import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_riverpod/misc.dart' show KeepAliveLink;

import '../models/entry.dart';
import '../util/id.dart';

/// Mirrors internal/tui/transcript_stream.go applyDelta.
/// Returns [entries] itself when [d] changes none of them, so listeners can
/// skip work by identity.
List<Entry> applyDelta(List<Entry> entries, TranscriptDelta d) {
  if (d.entries.isEmpty && d.fromIndex >= entries.length) return entries;
  final from = d.fromIndex > entries.length ? entries.length : d.fromIndex;
  return [...entries.sublist(0, from), ...d.entries];
}

String newSubId() => newHexId();

class TranscriptState {
  final String? subId;
  final List<Entry> entries;
  final List<QueuedPrompt> queue;
  final Object? error;

  /// Whether the initial snapshot has arrived. Distinguishes "still loading"
  /// from "loaded but empty"; stays true across reconnects so re-subscribing
  /// doesn't flash a spinner over already-cached entries.
  final bool loaded;

  /// Entries came from the disk cache and the node hasn't confirmed them yet.
  final bool fromDisk;

  /// A subscription's catch-up is pending.
  final bool syncing;

  /// Syncing over entries already on screen.
  bool get showSyncing => syncing && loaded;

  const TranscriptState(
      {this.subId,
      this.entries = const [],
      this.queue = const [],
      this.error,
      this.loaded = false,
      this.fromDisk = false,
      this.syncing = false});

  TranscriptState copyWith({
    String? subId,
    List<Entry>? entries,
    List<QueuedPrompt>? queue,
    Object? error,
    bool clearError = false,
    bool? loaded,
    bool? fromDisk,
    bool? syncing,
  }) =>
      TranscriptState(
        subId: subId ?? this.subId,
        entries: entries ?? this.entries,
        queue: queue ?? this.queue,
        error: clearError ? null : (error ?? this.error),
        loaded: loaded ?? this.loaded,
        fromDisk: fromDisk ?? this.fromDisk,
        syncing: syncing ?? this.syncing,
      );
}

/// How many session transcripts stay in memory with no screen on them.
const transcriptsKeptInMemory = 25;

/// Holds the keep-alive links of the most recently used transcript stores.
/// When a store falls out, its link closes, and Riverpod disposes the store
/// once nothing listens to it.
class TranscriptKeepAlive {
  TranscriptKeepAlive([this.capacity = transcriptsKeptInMemory]);

  final int capacity;
  final _links = <String, KeepAliveLink>{}; // oldest first

  /// Marks [key] as the most recently used, with [link] when it has none.
  void touch(String key, KeepAliveLink Function() link) {
    _links[key] = _links.remove(key) ?? link();
    while (_links.length > capacity) {
      final oldest = _links.keys.first;
      _links.remove(oldest)!.close();
    }
  }

  void forget(String key) => _links.remove(key)?.close();
}

final transcriptKeepAliveProvider =
    Provider<TranscriptKeepAlive>((ref) => TranscriptKeepAlive());

class TranscriptNotifier extends Notifier<TranscriptState> {
  TranscriptNotifier(this.key);

  /// This store's place in [TranscriptKeepAlive].
  final String key;

  @override
  TranscriptState build() {
    final keepAlive = ref.read(transcriptKeepAliveProvider);
    ref.onDispose(() => keepAlive.forget(key));
    keepAlive.touch(key, ref.keepAlive);
    return const TranscriptState();
  }

  void _touch() =>
      ref.read(transcriptKeepAliveProvider).touch(key, ref.keepAlive);

  int _streams = 0;

  /// A screen streams live deltas into this store.
  bool get streaming => _streams > 0;

  void attach() => _streams++;

  void detach() => _streams--;

  bool _prefetching = false;

  /// A prefetch of this store waits on its catch-up.
  bool get prefetching => _prefetching;

  void beginPrefetch() => _prefetching = true;

  void endPrefetch() => _prefetching = false;

  bool _resend = false;

  /// The next subscribe asks the node for all entries. The next delta that
  /// this store takes clears it.
  void requestResend() => _resend = true;

  /// Entries the node may assume we hold: none for disk-restored entries,
  /// since the first catch-up replaces them, and none after [requestResend].
  int get haveEntries =>
      state.fromDisk || _resend ? 0 : state.entries.length;

  /// Shows disk-cached entries until the node's catch-up arrives. Also after
  /// a subscribe error that came first: the error stays.
  void restore(List<Entry> entries) {
    if (!ref.mounted ||
        state.loaded ||
        state.entries.isNotEmpty ||
        entries.isEmpty) {
      return;
    }
    state = state.copyWith(
        entries: entries,
        loaded: true,
        fromDisk: true,
        syncing: state.error == null);
  }

  /// Each subscribe also marks this store as the most recently used.
  void setSubId(String id) {
    _touch();
    state = state.copyWith(subId: id, clearError: true, syncing: true);
  }

  /// A reply can arrive after the memory limit disposed this store.
  void applyDelta(TranscriptDelta d) {
    if (!ref.mounted || d.subId != state.subId) return;
    _resend = false;
    state = state.copyWith(
        entries: applyDelta_(state.entries, d),
        queue: d.queue,
        clearError: true,
        loaded: true,
        fromDisk: false,
        syncing: false);
  }

  /// Ignores the error of a subscription that a newer subscribe replaced.
  void setError(String subId, Object? e) {
    if (!ref.mounted || subId != state.subId) return;
    state = state.copyWith(error: e, syncing: false);
  }

  void reset() => state = const TranscriptState();
}

// Internal alias so the method name doesn't shadow the top-level function.
List<Entry> applyDelta_(List<Entry> entries, TranscriptDelta d) =>
    applyDelta(entries, d);
