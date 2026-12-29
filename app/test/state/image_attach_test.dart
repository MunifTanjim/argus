import 'dart:typed_data';

import 'package:argus/state/image_attach.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  final a = imageChar(1), b = imageChar(2);

  test('imageChar and imageNumber round-trip', () {
    expect(imageChar(1).codeUnits, [0xE001]);
    expect(imageNumber(0xE001), 1);
    expect(imageNumber(0xE000), isNull);
    expect(imageNumber('a'.codeUnitAt(0)), isNull);
    // The Apple logo, which iOS and macOS keyboards can type.
    expect(imageNumber(0xF8FF), isNull);
    expect(imageNumber(0xE3FF), 0x3FF);
    expect(imageNumber(0xE400), isNull);
  });

  test('usedImages keeps first-appearance order', () {
    expect(usedImages('x${b}y$a', {1, 2}), [2, 1]);
  });

  test('usedImages skips unknown numbers', () {
    expect(usedImages('x${imageChar(7)}$a', {1}), [1]);
  });

  test('a repeated image counts once and keeps its number', () {
    final used = usedImages('$a and $a', {1});
    expect(used, [1]);
    expect(buildWireText('$a and $a', used), '[Image #1] and [Image #1]');
  });

  test('buildWireText numbers by position, not by n', () {
    expect(buildWireText('p $b q $a', [2, 1]), 'p [Image #1] q [Image #2]');
  });

  test('unknown image chars are dropped from the wire text', () {
    expect(buildWireText('p ${imageChar(9)}', const []), 'p ');
  });

  test('collidingMarker finds typed markers in range only', () {
    expect(collidingMarker('see [Image #1]', 1), '[Image #1]');
    expect(collidingMarker('see [Image #2]', 1), isNull);
    expect(collidingMarker('see [Image#1]', 1), isNull);
  });

  test('stripOrphans', () {
    expect(
      stripOrphans('a${imageChar(1)}b${imageChar(3)}', {1}),
      'a${imageChar(1)}b',
    );
  });

  test('imageTypeError accepts PNG, JPEG, GIF, and WebP', () {
    expect(
      imageTypeError(
        Uint8List.fromList([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0]),
      ),
      isNull,
    );
    expect(imageTypeError(Uint8List.fromList([0xFF, 0xD8, 0xFF, 0xE0])), isNull);
    expect(imageTypeError(Uint8List.fromList('GIF89a'.codeUnits)), isNull);
    expect(imageTypeError(Uint8List.fromList('GIF87a'.codeUnits)), isNull);
    expect(
      imageTypeError(
        Uint8List.fromList([...'RIFF'.codeUnits, 0, 0, 0, 0, ...'WEBP'.codeUnits]),
      ),
      isNull,
    );
  });

  test('imageTypeError rejects empty, other types, and oversize', () {
    expect(imageTypeError(Uint8List(0)), 'empty image');
    expect(
      imageTypeError(Uint8List.fromList([0, 0, 0, 0x18, ...'ftypheic'.codeUnits])),
      'not a PNG, JPEG, GIF, or WebP image',
    );
    expect(
      imageTypeError(Uint8List(maxImageBytes + 1)..setAll(0, [0xFF, 0xD8, 0xFF])),
      'image is over 8 MiB',
    );
  });
}
