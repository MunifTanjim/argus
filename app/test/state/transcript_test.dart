import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/models/entry.dart';
import 'package:argus/state/transcript.dart';
import 'package:argus/state/transcript_controller.dart';

final _provider =
    NotifierProvider<TranscriptNotifier, TranscriptState>(() => TranscriptNotifier('k'));

Entry _c(String id) => Entry(id: id, kind: EntryKind.user, text: id);
TranscriptDelta _d(String sub, int from, List<String> ids) =>
    TranscriptDelta(subId: sub, fromIndex: from, entries: ids.map(_c).toList());

void main() {
  test('applyDelta appends from index, clamps overflow', () {
    var chunks = applyDelta(const [], _d('s', 0, ['a', 'b']));
    expect(chunks.map((c) => c.id), ['a', 'b']);

    chunks = applyDelta(chunks, _d('s', 1, ['B', 'c'])); // replace from idx 1
    expect(chunks.map((c) => c.id), ['a', 'B', 'c']);

    chunks = applyDelta(chunks, _d('s', 99, ['d'])); // overflow clamps to end
    expect(chunks.map((c) => c.id), ['a', 'B', 'c', 'd']);
  });

  test('newSubId is 16 hex chars and unique', () {
    final a = newSubId();
    final b = newSubId();
    expect(a, matches(RegExp(r'^[0-9a-f]{16}$')));
    expect(a == b, isFalse);
  });

  test('notifier applies only matching sub_id', () {
    final c = ProviderContainer();
    addTearDown(c.dispose);
    final n = c.read(_provider.notifier);

    n.setSubId('s1');
    n.applyDelta(_d('s1', 0, ['a']));
    expect(c.read(_provider).entries.map((x) => x.id), ['a']);

    n.applyDelta(_d('OTHER', 0, ['x'])); // ignored
    expect(c.read(_provider).entries.map((x) => x.id), ['a']);
  });

  test('loaded flips true on the first matching delta, even when empty', () {
    final c = ProviderContainer();
    addTearDown(c.dispose);
    final n = c.read(_provider.notifier);

    expect(c.read(_provider).loaded, isFalse);
    n.setSubId('s1');
    expect(c.read(_provider).loaded, isFalse); // subscribing, snapshot not in

    n.applyDelta(_d('s1', 0, const [])); // empty snapshot still counts as loaded
    expect(c.read(_provider).loaded, isTrue);
    expect(c.read(_provider).entries, isEmpty);
  });

  test('provider family isolates chunks per key (pre/post-clear)', () {
    final c = ProviderContainer();
    addTearDown(c.dispose);

    final pre = c.read(transcriptProvider('c0').notifier);
    pre.setSubId('s1');
    pre.applyDelta(_d('s1', 0, ['old0', 'old1']));
    expect(c.read(transcriptProvider('c0')).entries.map((x) => x.id),
        ['old0', 'old1']);

    // New agent session id after /clear ⇒ different key ⇒ empty store.
    expect(c.read(transcriptProvider('c1')).entries, isEmpty);
  });

  test('loaded survives a re-subscribe (reconnect), no spinner flash', () {
    final c = ProviderContainer();
    addTearDown(c.dispose);
    final n = c.read(_provider.notifier);

    n.setSubId('s1');
    n.applyDelta(_d('s1', 0, ['a']));
    expect(c.read(_provider).loaded, isTrue);

    n.setSubId('s2'); // reconnect picks a new sub id
    expect(c.read(_provider).loaded, isTrue);
  });

  test('a delta replaces the queue only when it carries one', () {
    final container = ProviderContainer();
    addTearDown(container.dispose);
    final n = container.read(transcriptProvider('k').notifier);
    n.setSubId('x');
    n.applyDelta(TranscriptDelta.fromJson({
      'sub_id': 'x',
      'from_index': 0,
      'entries': [],
      'queue': [
        {'text': 'steer'}
      ],
    }));
    expect(container.read(transcriptProvider('k')).queue.map((p) => p.text),
        ['steer']);
    n.applyDelta(TranscriptDelta.fromJson(
        {'sub_id': 'x', 'from_index': 0, 'entries': []}));
    expect(container.read(transcriptProvider('k')).queue.map((p) => p.text),
        ['steer']);
    n.applyDelta(TranscriptDelta.fromJson(
        {'sub_id': 'x', 'from_index': 0, 'entries': [], 'queue': []}));
    expect(container.read(transcriptProvider('k')).queue, isEmpty);
  });

  group('disk restore', () {
    late ProviderContainer c;
    late TranscriptNotifier n;
    setUp(() {
      c = ProviderContainer();
      addTearDown(c.dispose);
      n = c.read(_provider.notifier);
    });

    test('restore after the provider is invalidated does not throw', () {
      c.invalidate(_provider);
      expect(() => n.restore([_c('a')]), returnsNormally);
    });

    test('restore fills an empty store as loaded, from disk and syncing', () {
      n.restore([_c('a'), _c('b')]);
      final s = c.read(_provider);
      expect(s.entries.map((x) => x.id), ['a', 'b']);
      expect(s.loaded, isTrue);
      expect(s.fromDisk, isTrue);
      expect(s.syncing, isTrue);
    });

    test('restore after a snapshot is a no-op', () {
      n.setSubId('s1');
      n.applyDelta(_d('s1', 0, ['a']));
      n.restore([_c('x'), _c('y')]);
      final s = c.read(_provider);
      expect(s.entries.map((x) => x.id), ['a']);
      expect(s.fromDisk, isFalse);
    });

    test('restore after a subscribe error shows entries and keeps the error',
        () {
      n.setSubId('s1');
      n.setError('s1', 'boom');
      n.restore([_c('x')]);
      final s = c.read(_provider);
      expect(s.entries.single.id, 'x');
      expect(s.fromDisk, isTrue);
      expect(s.error, 'boom');
      expect(s.syncing, isFalse);
      expect(n.haveEntries, 0);
    });

    test('haveEntries is 0 for restored entries and the count once synced', () {
      n.restore([_c('a'), _c('b'), _c('c')]);
      expect(n.haveEntries, 0);
      n.setSubId('s1');
      n.applyDelta(_d('s1', 0, ['a', 'b']));
      expect(n.haveEntries, 2);
      n.setSubId('s2');
      expect(n.haveEntries, 2);
    });

    test('requestResend asks for all entries until the next delta', () {
      n.setSubId('s1');
      n.applyDelta(_d('s1', 0, ['a', 'b']));
      n.requestResend();
      expect(n.haveEntries, 0);
      n.setSubId('s2');
      n.setError('s2', 'boom');
      expect(n.haveEntries, 0, reason: 'a failed subscribe keeps the resend');
      expect(c.read(_provider).entries, hasLength(2));
      n.setSubId('s3');
      n.applyDelta(_d('s3', 0, ['a', 'b', 'c']));
      expect(n.haveEntries, 3);
    });

    test('setError stops syncing', () {
      n.setSubId('s1');
      expect(c.read(_provider).syncing, isTrue);
      n.setError('s1', 'boom');
      expect(c.read(_provider).syncing, isFalse);
    });

    test('setError ignores a replaced subscription', () {
      n.setSubId('s1');
      n.setSubId('s2');
      n.applyDelta(_d('s2', 0, ['a']));
      n.setError('s1', 'boom');
      final s = c.read(_provider);
      expect(s.error, isNull);
      expect(s.entries.single.id, 'a');
    });
  });
  group('memory limit', () {
    ProviderContainer container() {
      final c = ProviderContainer(overrides: [
        transcriptKeepAliveProvider.overrideWithValue(TranscriptKeepAlive(2)),
      ]);
      addTearDown(c.dispose);
      return c;
    }

    void fill(ProviderContainer c, String key) {
      final n = c.read(transcriptProvider(key).notifier);
      n.setSubId('s');
      n.applyDelta(_d('s', 0, [key]));
    }

    test('keeps only the most recently used stores', () async {
      final c = container();
      fill(c, 'a');
      fill(c, 'b');
      fill(c, 'c');
      await c.pump();

      expect(c.exists(transcriptProvider('a')), isFalse);
      expect(c.read(transcriptProvider('b')).entries.single.id, 'b');
      expect(c.read(transcriptProvider('c')).entries.single.id, 'c');
    });

    test('a subscribe makes a store the most recently used', () async {
      final c = container();
      fill(c, 'a');
      fill(c, 'b');
      c.read(transcriptProvider('a').notifier).setSubId('s2');
      fill(c, 'c');
      await c.pump();

      expect(c.exists(transcriptProvider('b')), isFalse);
      expect(c.read(transcriptProvider('a')).entries.single.id, 'a');
    });

    test('a listened store outlives its eviction', () async {
      final c = container();
      final sub = c.listen(transcriptProvider('a'), (_, _) {});
      fill(c, 'a');
      fill(c, 'b');
      fill(c, 'c');
      await c.pump();
      expect(c.read(transcriptProvider('a')).entries.single.id, 'a');

      sub.close();
      await c.pump();
      expect(c.exists(transcriptProvider('a')), isFalse);
    });
  });
}
