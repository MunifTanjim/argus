import 'package:flutter_riverpod/flutter_riverpod.dart';

/// In-memory idle-reply drafts, keyed by session id. A draft survives closing
/// and reopening the respond sheet, and is dropped on send or app restart.
class PromptDraftsNotifier extends Notifier<Map<String, String>> {
  @override
  Map<String, String> build() => const {};

  String get(String sessionId) => state[sessionId] ?? '';

  void set(String sessionId, String text) {
    if (text.isEmpty) {
      clear(sessionId);
      return;
    }
    state = {...state, sessionId: text};
  }

  void clear(String sessionId) {
    if (!state.containsKey(sessionId)) return;
    state = {...state}..remove(sessionId);
  }

  /// Drops drafts whose session id is not in [liveIds], so the store does not
  /// retain text for sessions that left the registry.
  void retain(Iterable<String> liveIds) => state = retainKeys(state, liveIds);
}

/// [m] without the keys not in [liveIds]; [m] itself when none go, so a
/// notifier that sets it does not notify.
Map<String, V> retainKeys<V>(Map<String, V> m, Iterable<String> liveIds) {
  if (m.isEmpty) return m;
  final live = liveIds.toSet();
  final next = {
    for (final e in m.entries)
      if (live.contains(e.key)) e.key: e.value,
  };
  return next.length == m.length ? m : next;
}

final promptDraftsProvider =
    NotifierProvider<PromptDraftsNotifier, Map<String, String>>(
  PromptDraftsNotifier.new,
);
