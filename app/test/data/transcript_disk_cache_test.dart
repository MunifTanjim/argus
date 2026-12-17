import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

import 'package:argus/data/transcript_disk_cache.dart';
import 'package:argus/models/entry.dart';

Entry _e(String id, String text) =>
    Entry(id: id, kind: EntryKind.text, text: text);

void main() {
  late Directory dir;
  late TranscriptDiskCache cache;

  setUp(() async {
    dir = await Directory.systemTemp.createTemp('transcript_cache_test');
    cache = TranscriptDiskCache(() async => dir);
  });

  tearDown(() => dir.delete(recursive: true));

  String fileFor(String key) =>
      '${dir.path}/${base64Url.encode(utf8.encode(key)).replaceAll('=', '')}.json';

  test('save then load returns the entries', () async {
    cache.save('k', agentSessionId: 'a', entries: [_e('1', 'hi')]);
    await cache.flush();
    final got = await cache.load('k', agentSessionId: 'a');
    expect(got, isNotNull);
    expect(got!.single.id, '1');
    expect(got.single.text, 'hi');
  });

  test('load ignores a file saved under another agent session', () async {
    cache.save('k', agentSessionId: 'a', entries: [_e('1', 'hi')]);
    await cache.flush();
    expect(await cache.load('k', agentSessionId: 'b'), isNull);
    expect(await cache.load('k'), isNotNull);
    expect(await cache.load('k', agentSessionId: ''), isNotNull);
  });

  test('load deletes a file with an unknown version', () async {
    final f = File(fileFor('k'));
    await f.writeAsString(
      jsonEncode({'version': 3, 'agentSessionId': '', 'entries': []}),
    );
    expect(await cache.load('k'), isNull);
    expect(f.existsSync(), isFalse);
  });

  test('the disk cache drops files from before groups', () async {
    final f = File(fileFor('k'));
    await f.writeAsString(
      jsonEncode({
        'version': 1,
        'agentSessionId': '',
        'entries': [
          {'id': '1', 'kind': 'text', 'text': 'hi'},
        ],
      }),
    );
    expect(await cache.load('k'), isNull);
  });

  test('load deletes a corrupt file', () async {
    final f = File(fileFor('k'));
    await f.writeAsString('{"vers');
    expect(await cache.load('k'), isNull);
    expect(f.existsSync(), isFalse);
  });

  test('saves within the debounce window write once, last wins', () async {
    cache.save('k', entries: [_e('1', 'first')]);
    cache.save('k', entries: [_e('2', 'second')]);
    await cache.flush();
    final got = await cache.load('k');
    expect(got!.single.text, 'second');
  });

  test('saves that keep coming are written by the max wait', () async {
    cache = TranscriptDiskCache(() async => dir,
        debounce: const Duration(seconds: 30),
        maxWait: const Duration(milliseconds: 250));
    for (var i = 0; i < 8; i++) {
      cache.save('k', entries: [_e('$i', 'v$i')]);
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    // The debounce cannot fire inside this test, so only the max wait writes.
    // Poll because the write runs in an isolate and can be slow on CI.
    final deadline = DateTime.now().add(const Duration(seconds: 10));
    while (await cache.load('k') == null && DateTime.now().isBefore(deadline)) {
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    expect(await cache.load('k'), isNotNull);
    await cache.flush();
    expect((await cache.load('k'))!.single.text, 'v7');
  });

  test('load returns null when the directory lookup throws', () async {
    final broken = TranscriptDiskCache(() async => throw StateError('no dir'));
    expect(await broken.load('k'), isNull);
  });

  test('keeps only the most recent files', () async {
    final c = TranscriptDiskCache(() async => dir, keep: 2);
    final base = DateTime.now();
    var i = 0;
    for (final k in ['a', 'b']) {
      c.save(k, entries: [_e('1', k)]);
      await c.flush();
      await File(
        fileFor(k),
      ).setLastModified(base.subtract(Duration(minutes: 10 - i++)));
    }
    final stale = File('${fileFor('x')}.tmp')..writeAsStringSync('partial');
    await stale.setLastModified(base.subtract(const Duration(minutes: 2)));
    final fresh = File('${fileFor('y')}.tmp')..writeAsStringSync('partial');
    c.save('c', entries: [_e('1', 'c')]);
    await c.flush();
    expect(stale.existsSync(), isFalse);
    expect(fresh.existsSync(), isTrue);
    expect(File(fileFor('a')).existsSync(), isFalse);
    expect(File(fileFor('b')).existsSync(), isTrue);
    expect(File(fileFor('c')).existsSync(), isTrue);
  });

  test('no temp files remain after a save', () async {
    cache.save('k', entries: [_e('1', 'hi')]);
    await cache.flush();
    final names = dir.listSync().map((e) => e.path.split('/').last).toList();
    expect(names.where((n) => n.endsWith('.tmp')), isEmpty);
    expect(names, hasLength(1));
  });
}
