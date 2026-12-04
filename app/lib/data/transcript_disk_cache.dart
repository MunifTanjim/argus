import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:isolate';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:path_provider/path_provider.dart';

import '../models/entry.dart';

const _version = 1;

class _Pending {
  _Pending(this.agentSessionId, this.entries);
  final String? agentSessionId;
  final List<Entry> entries;
}

/// Persists transcripts to disk, keyed by argus session id (plus
/// `/<agentId>` for subagent traces), so they can be shown before the node
/// answers.
class TranscriptDiskCache {
  TranscriptDiskCache(
    this._dir, {
    this.debounce = const Duration(seconds: 1),
    this.keep = 50,
  });

  final Future<Directory> Function() _dir;
  final Duration debounce;
  final int keep;

  final _pending = <String, _Pending>{};
  final _timers = <String, Timer>{};
  final _writes = <String, Future<void>>{};

  static String _fileName(String key) =>
      '${base64Url.encode(utf8.encode(key)).replaceAll('=', '')}.json';

  Future<File> _file(String key) async =>
      File('${(await _dir()).path}/${_fileName(key)}');

  Future<List<Entry>?> load(String key, {String? agentSessionId}) async {
    final File file;
    try {
      file = await _file(key);
      if (!await file.exists()) return null;
    } on FileSystemException {
      return null;
    }
    try {
      final text = await file.readAsString();
      final doc = await Isolate.run(() {
        final j = jsonDecode(text) as Map<String, dynamic>;
        if (j['version'] != _version) return null;
        return (
          (j['agentSessionId'] as String?) ?? '',
          [
            for (final e in j['entries'] as List)
              Entry.fromJson(e as Map<String, dynamic>),
          ],
        );
      });
      if (doc == null) {
        await _delete(file);
        return null;
      }
      final (stored, entries) = doc;
      final want = agentSessionId ?? '';
      if (stored.isNotEmpty && want.isNotEmpty && stored != want) return null;
      return entries;
    } on FileSystemException {
      return null;
    } catch (_) {
      await _delete(file);
      return null;
    }
  }

  void save(
    String key, {
    String? agentSessionId,
    required List<Entry> entries,
  }) {
    _pending[key] = _Pending(agentSessionId, entries);
    _timers[key]?.cancel();
    _timers[key] = Timer(debounce, () => _writePending(key));
  }

  Future<void> flush() async {
    for (final t in _timers.values) {
      t.cancel();
    }
    _timers.clear();
    await Future.wait([
      for (final k in _pending.keys.toList()) _writePending(k),
    ]);
    await Future.wait(_writes.values);
  }

  Future<void> _writePending(String key) {
    final prev = _writes[key] ?? Future<void>.value();
    final next = prev.then((_) => _write(key));
    _writes[key] = next;
    return next.whenComplete(() {
      if (identical(_writes[key], next)) _writes.remove(key);
    });
  }

  Future<void> _write(String key) async {
    final p = _pending.remove(key);
    if (p == null) return;
    try {
      final dir = await _dir();
      final file = File('${dir.path}/${_fileName(key)}');
      final tmp = File('${file.path}.tmp');
      final agent = p.agentSessionId ?? '';
      final data = await Isolate.run(() {
        final doc = {
          'version': _version,
          'agentSessionId': agent,
          'entries': [for (final e in p.entries) e.toJson()],
        };
        return utf8.encode(jsonEncode(doc));
      });
      await tmp.writeAsBytes(data, flush: true);
      await tmp.rename(file.path);
      await _evict(dir);
    } catch (_) {
      // The cache is best-effort.
    }
  }

  Future<void> _evict(Directory dir) async {
    final files = <(File, DateTime)>[];
    await for (final e in dir.list()) {
      if (e is File && e.path.endsWith('.json.tmp')) {
        // Only stale ones: another key's write may be in flight.
        final age = DateTime.now().difference((await e.stat()).modified);
        if (age > const Duration(minutes: 1)) await _delete(e);
      } else if (e is File && e.path.endsWith('.json')) {
        files.add((e, (await e.stat()).modified));
      }
    }
    if (files.length <= keep) return;
    files.sort((a, b) => b.$2.compareTo(a.$2));
    for (final (f, _) in files.skip(keep)) {
      await _delete(f);
    }
  }

  Future<void> _delete(File f) async {
    try {
      await f.delete();
    } on FileSystemException {
      // Already gone.
    }
  }
}

final transcriptDiskCacheProvider = Provider<TranscriptDiskCache>(
  (ref) => TranscriptDiskCache(() async {
    final base = await getApplicationSupportDirectory();
    return Directory('${base.path}/transcripts').create(recursive: true);
  }),
);
