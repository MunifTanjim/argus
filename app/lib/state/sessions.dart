import 'dart:async';

import 'package:flutter/foundation.dart' show visibleForTesting;
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../models/registry_event.dart';
import '../models/session.dart';
import 'draft_images.dart';
import 'prompt_drafts.dart';

List<Session> parseSessions(Object? raw) => (raw as List? ?? const [])
    .map((e) => Session.fromJson(e as Map<String, dynamic>))
    .toList();

Map<String, Session> applyEvent(Map<String, Session> prev, RegistryEvent ev) {
  final next = Map<String, Session>.of(prev);
  if (ev.type == RegistryEventType.removed) {
    next.remove(ev.session.id);
  } else {
    next[ev.session.id] = ev.session;
  }
  return next;
}

/// Whether a session view should open its streams again: [next] is online
/// and was missing or offline before. A node that lost a session's streams
/// marks it offline until it is listed again.
bool sessionCameOnline(Session? prev, Session next) =>
    !next.offline && (prev == null || prev.offline);

class SessionsNotifier extends Notifier<Map<String, Session>> {
  /// How long a lost node's sessions stay offline before the ones its node
  /// has not sent again are dropped. Mirrors Go defaultOfflineGrace.
  static Duration offlineGrace = const Duration(seconds: 30);

  /// The pending sweep of each lost node's offline sessions.
  final _sweeps = <String, Timer>{};

  /// How many node sweeps are pending.
  @visibleForTesting
  int get pendingSweeps => _sweeps.length;

  @override
  Map<String, Session> build() {
    ref.onDispose(_cancelSweeps);
    return const {};
  }

  void _cancelSweeps() {
    for (final t in _sweeps.values) {
      t.cancel();
    }
    _sweeps.clear();
  }

  Session? session(String id) => state[id];

  void _pruneDrafts() {
    ref.read(promptDraftsProvider.notifier).retain(state.keys);
    ref.read(draftImagesProvider.notifier).retain(state.keys);
  }

  void replaceAll(Iterable<Session> sessions) {
    state = {for (final s in sessions) s.id: s};
    _pruneDrafts();
  }

  void clear() {
    _cancelSweeps();
    state = const {};
    _pruneDrafts();
  }

  /// Replaces only [nodeId]'s slice: drops that node's current sessions, then
  /// inserts [sessions]. Other nodes' sessions are untouched — enables progressive
  /// per-node loading without blanking the list.
  void mergeNode(String nodeId, Iterable<Session> sessions) {
    final next = <String, Session>{
      for (final e in state.entries)
        if (e.value.nodeId != nodeId) e.key: e.value,
    };
    for (final s in sessions) next[s.id] = s;
    state = next;
    _pruneDrafts();
  }

  /// Drops sessions whose origin node is not in [nodeIds] — clears sessions from
  /// nodes no longer connected, without touching the rest.
  void retainNodes(Set<String> nodeIds) {
    state = <String, Session>{
      for (final e in state.entries)
        if (e.value.nodeId != null && nodeIds.contains(e.value.nodeId))
          e.key: e.value,
    };
    _pruneDrafts();
  }

  /// Marks [nodeId]'s sessions offline, as when the node lost them; listing
  /// or sending them again brings them back online. The ones still offline
  /// after [offlineGrace] are dropped. Mirrors Go markOfflineLocked.
  void markNodeOffline(String nodeId) {
    _sweeps.remove(nodeId)?.cancel();
    if (!state.values.any((s) => s.nodeId == nodeId)) return;
    _sweeps[nodeId] = Timer(offlineGrace, () => _sweepNode(nodeId));
    if (!state.values.any((s) => s.nodeId == nodeId && !s.offline)) return;
    state = {
      for (final e in state.entries)
        e.key: e.value.nodeId == nodeId && !e.value.offline
            ? e.value.asOffline()
            : e.value,
    };
  }

  /// Drops [nodeId]'s sessions still offline. A session its node sent again
  /// is online and stays. Mirrors Go sweepOfflineNode.
  void _sweepNode(String nodeId) {
    _sweeps.remove(nodeId);
    if (!state.values.any((s) => s.nodeId == nodeId && s.offline)) return;
    state = {
      for (final e in state.entries)
        if (!(e.value.nodeId == nodeId && e.value.offline)) e.key: e.value,
    };
    _pruneDrafts();
  }

  /// Drops [nodeId]'s sessions at once, as when the node left the roster.
  void removeNode(String nodeId) {
    _sweeps.remove(nodeId)?.cancel();
    if (!state.values.any((s) => s.nodeId == nodeId)) return;
    state = {
      for (final e in state.entries)
        if (e.value.nodeId != nodeId) e.key: e.value,
    };
    _pruneDrafts();
  }

  void apply(RegistryEvent ev) {
    state = applyEvent(state, ev);
    _pruneDrafts();
  }

  void remove(String id) {
    if (!state.containsKey(id)) return;
    final next = Map<String, Session>.of(state)..remove(id);
    state = next;
    _pruneDrafts();
  }

  void put(Session s) {
    state = Map<String, Session>.of(state)..[s.id] = s;
  }
}

final sessionsProvider =
    NotifierProvider<SessionsNotifier, Map<String, Session>>(
      SessionsNotifier.new,
    );
