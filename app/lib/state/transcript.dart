import 'package:flutter_riverpod/flutter_riverpod.dart';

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

class TranscriptNotifier extends Notifier<TranscriptState> {
  @override
  TranscriptState build() => const TranscriptState();

  /// Public reads for the controller, which lives outside the notifier and so
  /// cannot touch the protected [state] directly.
  String? get currentSubId => state.subId;

  /// Entries the node may assume we hold: none for disk-restored entries,
  /// since the first catch-up replaces them.
  int get haveEntries => state.fromDisk ? 0 : state.entries.length;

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

  void setSubId(String id) =>
      state = state.copyWith(subId: id, clearError: true, syncing: true);

  void applyDelta(TranscriptDelta d) {
    if (d.subId != state.subId) return;
    state = state.copyWith(
        entries: applyDelta_(state.entries, d),
        queue: d.queue,
        clearError: true,
        loaded: true,
        fromDisk: false,
        syncing: false);
  }

  void setError(Object? e) =>
      state = state.copyWith(error: e, syncing: false);

  void reset() => state = const TranscriptState();
}

// Internal alias so the method name doesn't shadow the top-level function.
List<Entry> applyDelta_(List<Entry> entries, TranscriptDelta d) =>
    applyDelta(entries, d);
