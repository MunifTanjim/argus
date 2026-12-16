import 'dart:async';

import 'package:argus/data/dictation_engine.dart';
import 'package:argus/pairing/gateway_store.dart';

/// A [SecureKv] held in memory.
class MemKv implements SecureKv {
  final _m = <String, String>{};
  @override
  Future<String?> read(String key) async => _m[key];
  @override
  Future<void> write(String key, String value) async => _m[key] = value;
  @override
  Future<void> delete(String key) async => _m.remove(key);
}

/// Records until stopped, then hears nothing.
class SilentEngine implements DictationEngine {
  final _events = StreamController<DictationEvent>();
  @override
  bool get live => false;
  @override
  Stream<DictationEvent> get events => _events.stream;
  @override
  Stream<double>? levels(Duration interval) => const Stream.empty();
  @override
  Future<void> start() async {}
  @override
  Future<void> stop() async => _events.add(const DictationDone());
  @override
  Future<void> dispose() async => _events.close();
}
