import 'dart:math';
import 'dart:typed_data';

int _counter = 0;
final _rand = Random.secure();

/// A locally-unique id for a new profile/key record. Combines a microsecond
/// timestamp, a per-run counter, and a random suffix — the random part removes
/// the cross-run collision window two records created in the same microsecond
/// on separate runs would otherwise have.
String newId() {
  _counter++;
  final rand = _rand.nextInt(1 << 32).toRadixString(36);
  final ts = DateTime.now().microsecondsSinceEpoch.toRadixString(36);
  return '${ts}_${_counter}_$rand';
}

/// A cryptographically-random 16-hex-char id for a live stream.
String newHexId() {
  const hex = '0123456789abcdef';
  return List.generate(16, (_) => hex[_rand.nextInt(16)]).join();
}

/// [n] cryptographically-random bytes.
Uint8List randomBytes(int n) =>
    Uint8List.fromList([for (var i = 0; i < n; i++) _rand.nextInt(256)]);
