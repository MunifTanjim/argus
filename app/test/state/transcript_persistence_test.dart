import 'dart:io';

import 'package:argus/data/transcript_disk_cache.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/state/transcript.dart';
import 'package:argus/state/transcript_controller.dart';
import 'package:argus/state/transcript_persistence.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

class _FakeCache extends TranscriptDiskCache {
  _FakeCache() : super(() async => Directory.systemTemp);
  final loads = <(String, String?)>[];
  final saves = <(String, String?, List<Entry>)>[];
  List<Entry>? result;

  @override
  Future<List<Entry>?> load(String key, {String? agentSessionId}) async {
    loads.add((key, agentSessionId));
    return result;
  }

  @override
  void save(
    String key, {
    String? agentSessionId,
    required List<Entry> entries,
  }) {
    saves.add((key, agentSessionId, entries));
  }
}

Entry _e(String id) => Entry(id: id, kind: EntryKind.text, text: id);

TranscriptState _st(
  List<Entry> entries, {
  bool loaded = true,
  bool fromDisk = false,
  bool syncing = false,
}) => TranscriptState(
  entries: entries,
  loaded: loaded,
  fromDisk: fromDisk,
  syncing: syncing,
);

void main() {
  test('restoreTranscript passes the current agent session id', () async {
    final cache = _FakeCache()..result = [_e('a')];
    final c = ProviderContainer();
    addTearDown(c.dispose);
    await restoreTranscript(
      cache,
      c.read(transcriptProvider('k').notifier),
      diskKey: 'sid',
      agentSessionId: 'agent-1',
    );
    expect(cache.loads, [('sid', 'agent-1')]);
    final st = c.read(transcriptProvider('k'));
    expect(st.entries.map((e) => e.id), ['a']);
    expect(st.fromDisk, isTrue);
  });

  test('persistTranscript skips restored and syncing states', () {
    final cache = _FakeCache();
    final es = [_e('a')];
    persistTranscript(
      cache,
      null,
      _st(es, fromDisk: true, syncing: true),
      diskKey: 'sid',
    );
    persistTranscript(cache, null, _st(es, syncing: true), diskKey: 'sid');
    persistTranscript(cache, null, _st(es, fromDisk: true), diskKey: 'sid');
    persistTranscript(cache, null, _st(es, loaded: false), diskKey: 'sid');
    expect(cache.saves, isEmpty);
  });

  test('persistTranscript saves a synced state once per change', () {
    final cache = _FakeCache();
    final es = [_e('a')];
    final s1 = _st(es);
    persistTranscript(
      cache,
      _st([_e('a')], syncing: true),
      s1,
      diskKey: 'sid',
      agentSessionId: 'ag',
    );
    persistTranscript(cache, s1, s1.copyWith(queue: const []), diskKey: 'sid');
    expect(cache.saves.length, 1);
    expect(cache.saves.single.$1, 'sid');
    expect(cache.saves.single.$2, 'ag');
    persistTranscript(cache, s1, _st([_e('a'), _e('b')]), diskKey: 'sid');
    expect(cache.saves.length, 2);
  });
}
