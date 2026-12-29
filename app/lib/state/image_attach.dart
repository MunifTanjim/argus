import 'dart:typed_data';

/// The largest image the node accepts.
const maxImageBytes = 8 << 20;

const _base = 0xE000;

/// The highest image number. Markers use a small span of the private-use
/// area, clear of characters keyboards type (U+F8FF is the Apple logo).
const maxImageNumber = 0x3FF;
const _last = _base + maxImageNumber;

/// Image n's marker in a draft: one private-use character, so the field treats
/// it as one unit and draws a pill in its place.
String imageChar(int n) => String.fromCharCode(_base + n);

/// The image number of [codeUnit], or null if it is not an image marker.
int? imageNumber(int codeUnit) =>
    codeUnit > _base && codeUnit <= _last ? codeUnit - _base : null;

/// The numbers in [known] whose marker is in [text], in the order their markers
/// first appear.
List<int> usedImages(String text, Set<int> known) {
  final used = <int>[];
  for (final u in text.codeUnits) {
    final n = imageNumber(u);
    if (n != null && known.contains(n) && !used.contains(n)) used.add(n);
  }
  return used;
}

/// [text] with each marker of [used] replaced by `[Image #k]`, k being its
/// 1-based position in [used], the numbering the agent gives the attachments.
/// Other markers are removed.
String buildWireText(String text, List<int> used) {
  final out = StringBuffer();
  for (final u in text.codeUnits) {
    final n = imageNumber(u);
    if (n == null) {
      out.writeCharCode(u);
      continue;
    }
    final k = used.indexOf(n);
    if (k >= 0) out.write('[Image #${k + 1}]');
  }
  return out.toString();
}

final _wireMarkerRe = RegExp(r'\[Image #([0-9]+)\]');

/// A typed agent marker in [text] that the numbering of [usedCount] images
/// would also produce, or null.
String? collidingMarker(String text, int usedCount) {
  for (final m in _wireMarkerRe.allMatches(text)) {
    final k = int.tryParse(m.group(1)!);
    if (k != null && k >= 1 && k <= usedCount) return m.group(0);
  }
  return null;
}

/// [text] without the markers of images not in [known].
String stripOrphans(String text, Set<int> known) => String.fromCharCodes(
  text.codeUnits.where((u) {
    final n = imageNumber(u);
    return n == null || known.contains(n);
  }),
);

bool _startsWith(Uint8List b, List<int> prefix, [int at = 0]) {
  if (b.length < at + prefix.length) return false;
  for (var i = 0; i < prefix.length; i++) {
    if (b[at + i] != prefix[i]) return false;
  }
  return true;
}

/// Why the node would reject [bytes], or null if it takes them.
String? imageTypeError(Uint8List bytes) {
  if (bytes.isEmpty) return 'empty image';
  if (bytes.length > maxImageBytes) return 'image is over 8 MiB';
  final ok =
      _startsWith(bytes, const [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]) ||
      _startsWith(bytes, const [0xFF, 0xD8, 0xFF]) ||
      _startsWith(bytes, 'GIF87a'.codeUnits) ||
      _startsWith(bytes, 'GIF89a'.codeUnits) ||
      (_startsWith(bytes, 'RIFF'.codeUnits) &&
          _startsWith(bytes, 'WEBP'.codeUnits, 8));
  return ok ? null : 'not a PNG, JPEG, GIF, or WebP image';
}
