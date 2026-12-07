import 'dart:math' as math;

import 'package:flutter/material.dart';

import 'theme.dart';

/// Where a row sits in a timeline: the first row draws no line above its icon,
/// the last none below.
class TimelineSlot {
  const TimelineSlot({this.first = false, this.last = false});

  final bool first;
  final bool last;
}

/// The style of a tile's second line, under the name.
const timelineSubtitle = TextStyle(
  fontFamily: monoFamily,
  fontSize: 12,
  height: 1.3,
);

/// The space between a tile's name and its second line.
const timelineSubtitleGap = 2.0;

const _iconColumn = 24.0;
const _iconSize = 16.0;
const _padY = 7.0;

// The line stops this far from the icon's center, so it breaks at each icon.
const _iconGap = 11.0;

/// One row of a timeline: [icon] on a thin vertical line, [child] beside it
/// with [subtitle] under it. Each row paints its own part of the line, so a
/// list of tiles forms one line from the first icon to the last.
class TimelineTile extends StatelessWidget {
  const TimelineTile({
    super.key,
    required this.icon,
    required this.child,
    required this.slot,
    this.subtitle,
    this.onTap,
  });

  final Widget icon;

  /// The name, one line in the activity mono style.
  final Widget child;
  final String? subtitle;
  final TimelineSlot slot;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    // The first text line of [child], in the activity mono style.
    final lineHeight =
        MediaQuery.textScalerOf(context).scale(activityMono.fontSize!) *
        activityMono.height!;
    // Never shorter than the icon, so the icon stays in its box at small text.
    final iconBox = math.max(lineHeight, _iconSize);
    final iconCenter = _padY + iconBox / 2;
    Widget rail(Key key, {double? top, double? bottom, double? height}) =>
        Positioned(
          key: key,
          left: (_iconColumn - 1) / 2,
          width: 1,
          top: top,
          bottom: bottom,
          height: height,
          child: ColoredBox(color: t.line),
        );
    final tile = Stack(
      children: [
        if (!slot.first)
          rail(
            const Key('rail-above'),
            top: 0,
            height: (iconCenter - _iconGap).clamp(0, double.infinity),
          ),
        if (!slot.last)
          rail(const Key('rail-below'), top: iconCenter + _iconGap, bottom: 0),
        Padding(
          padding: const EdgeInsets.symmetric(vertical: _padY),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              SizedBox(
                width: _iconColumn,
                height: iconBox,
                child: Center(child: icon),
              ),
              const SizedBox(width: 12),
              // A blank second line holds a tile without a subtitle two lines
              // tall, so the icons sit evenly apart.
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    child,
                    const SizedBox(height: timelineSubtitleGap),
                    Text(
                      subtitle ?? ' ',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: timelineSubtitle.copyWith(color: t.textDim),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ],
    );
    if (onTap == null) return tile;
    return InkWell(onTap: onTap, child: tile);
  }
}
