import 'package:flutter/material.dart';

import '../state/draft_images.dart';
import '../state/image_attach.dart';
import 'theme.dart';

/// A text controller that draws each image marker (see [imageChar]) as an
/// [ImagePill]. A [WidgetSpan] takes exactly one character, so the cursor,
/// selection, and backspace treat a pill as one unit.
class AttachTextController extends TextEditingController {
  AttachTextController({required this.images, required this.onPillTap});

  /// The session's draft images, read on each build.
  final Map<int, DraftImage> Function() images;
  final void Function(int n) onPillTap;

  // The last span and its inputs. A new WidgetSpan child always compares as
  // changed, so building again on each frame would lay out the field again.
  TextSpan? _span;
  (TextEditingValue, TextStyle?, bool, Map<int, DraftImage>)? _spanKey;

  @override
  TextSpan buildTextSpan({
    required BuildContext context,
    TextStyle? style,
    required bool withComposing,
  }) {
    final imgs = images();
    final key = (value, style, withComposing, imgs);
    if (_span != null &&
        _spanKey!.$1 == key.$1 &&
        _spanKey!.$2 == key.$2 &&
        _spanKey!.$3 == key.$3 &&
        identical(_spanKey!.$4, key.$4)) {
      return _span!;
    }
    _spanKey = key;
    return _span = _build(style, withComposing, imgs);
  }

  TextSpan _build(
    TextStyle? style,
    bool withComposing,
    Map<int, DraftImage> imgs,
  ) {
    final text = value.text;
    final composing = value.composing;
    final underline = withComposing &&
        value.isComposingRangeValid &&
        !composing.isCollapsed;
    final children = <InlineSpan>[];
    final run = StringBuffer();
    var runStart = 0;

    void flush(int end) {
      if (run.isEmpty) return;
      final s = run.toString();
      run.clear();
      if (!underline || end <= composing.start || runStart >= composing.end) {
        children.add(TextSpan(text: s));
      } else {
        // Split the run at the composing range's edges.
        final a = (composing.start - runStart).clamp(0, s.length);
        final b = (composing.end - runStart).clamp(0, s.length);
        if (a > 0) children.add(TextSpan(text: s.substring(0, a)));
        children.add(
          TextSpan(
            text: s.substring(a, b),
            style: const TextStyle(decoration: TextDecoration.underline),
          ),
        );
        if (b < s.length) children.add(TextSpan(text: s.substring(b)));
      }
    }

    for (var i = 0; i < text.length; i++) {
      final u = text.codeUnitAt(i);
      final n = imageNumber(u);
      if (n == null) {
        if (run.isEmpty) runStart = i;
        run.writeCharCode(u);
        continue;
      }
      flush(i);
      final im = imgs[n];
      children.add(
        im == null
            // An image the draft no longer holds; one character, drawn empty.
            ? const TextSpan(text: '\u200B')
            : WidgetSpan(
                alignment: PlaceholderAlignment.middle,
                child: ImagePill(image: im, onTap: () => onPillTap(n)),
              ),
      );
    }
    flush(text.length);
    return TextSpan(style: style, children: children);
  }
}

/// An attached image in the draft: a thumbnail, with a spinner while it
/// uploads and ✗ when it failed.
class ImagePill extends StatefulWidget {
  const ImagePill({super.key, required this.image, required this.onTap});

  final DraftImage image;
  final VoidCallback onTap;

  @override
  State<ImagePill> createState() => _ImagePillState();
}

class _ImagePillState extends State<ImagePill> {
  ResizeImage? _thumb;

  // The image cache keys a thumbnail by its source, which holds the full
  // bytes; evict it so a dropped image's bytes are not kept.
  void _evict() {
    _thumb?.evict();
    _thumb = null;
  }

  @override
  void didUpdateWidget(ImagePill old) {
    super.didUpdateWidget(old);
    if (!identical(old.image.bytes, widget.image.bytes)) _evict();
  }

  @override
  void dispose() {
    _evict();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final image = widget.image;
    final failed = image.state == DraftImageState.failed;
    final width = (18 * MediaQuery.devicePixelRatioOf(context)).round();
    if (_thumb?.width != width) {
      _evict();
      _thumb = ResizeImage(MemoryImage(image.bytes), width: width);
    }
    return GestureDetector(
      behavior: HitTestBehavior.opaque,
      onTap: widget.onTap,
      child: Container(
        margin: const EdgeInsets.symmetric(horizontal: 2),
        padding: const EdgeInsets.fromLTRB(2, 2, 4, 2),
        decoration: BoxDecoration(
          color: t.surfaceRaised,
          border: Border.all(color: failed ? t.error : t.line),
          borderRadius: BorderRadius.circular(t.radiusSmall),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            ClipRRect(
              borderRadius: BorderRadius.circular(t.radiusSmall / 2),
              child: Image(
                image: _thumb!,
                width: 18,
                height: 14,
                fit: BoxFit.cover,
                gaplessPlayback: true,
                errorBuilder: (_, _, _) =>
                    SizedBox(width: 18, height: 14, child: ColoredBox(color: t.line)),
              ),
            ),
            if (image.state == DraftImageState.uploading) ...[
              const SizedBox(width: 4),
              const SizedBox(
                width: 10,
                height: 10,
                child: CircularProgressIndicator(strokeWidth: 1.5),
              ),
            ] else if (failed) ...[
              const SizedBox(width: 2),
              Icon(Icons.close, size: 12, color: t.error),
            ],
          ],
        ),
      ),
    );
  }
}
