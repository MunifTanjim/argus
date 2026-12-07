import 'dart:math';

import 'package:flutter/material.dart';

import 'theme.dart';

class NavItem {
  const NavItem({
    required this.icon,
    required this.label,
    IconData? selectedIcon,
  }) : selectedIcon = selectedIcon ?? icon;

  final IconData icon;

  /// The solid form of [icon], for an icon that has one.
  final IconData selectedIcon;
  final String label;
}

/// Above and below the tabs.
const _gap = 6.0;

/// Keeps the outer tabs clear of a phone's rounded screen corners.
const _sideGap = 12.0;

/// How far the bar's content reaches into the iOS home indicator's inset.
const _homeIndicatorOverlap = 12.0;

/// On a wide screen the tabs stop spreading here.
const _maxWidth = 480.0;

/// Labels grow with the text size only this far. A label still too wide for its
/// share of the width shrinks to fit.
const _maxTextScale = 1.3;

/// A bottom bar of tabs across the whole screen, shorter than a
/// [NavigationBar]. The selected tab is in the accent colour.
class CompactNavBar extends StatelessWidget {
  const CompactNavBar({
    super.key,
    required this.selectedIndex,
    required this.onDestinationSelected,
    required this.destinations,
  });

  final int selectedIndex;
  final ValueChanged<int> onDestinationSelected;
  final List<NavItem> destinations;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final inset = MediaQuery.paddingOf(context).bottom;
    // The tabs carry their own gap below them. Elsewhere than iOS the inset can
    // be a row of system buttons, so the tabs stay clear of it.
    final bottom = Theme.of(context).platform == TargetPlatform.iOS
        ? max(0.0, inset - _homeIndicatorOverlap - _gap)
        : inset;
    final count = destinations.length;
    final l10n = MaterialLocalizations.of(context);
    return Material(
      color: t.canvas,
      // As the app bar's edge, mirrored.
      shape: Border(top: BorderSide(color: t.line)),
      // Only the side insets, as of a landscape notch.
      child: SafeArea(
        top: false,
        bottom: false,
        child: Padding(
          // The tabs take the gaps above and below them, so a tap anywhere
          // between the top edge and the inset reaches a tab.
          padding: EdgeInsets.fromLTRB(_sideGap, 0, _sideGap, bottom),
          child: Center(
            heightFactor: 1,
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: _maxWidth),
              child: MediaQuery.withClampedTextScaling(
                maxScaleFactor: _maxTextScale,
                child: Row(
                  children: [
                    for (final (i, d) in destinations.indexed)
                      Expanded(
                        child: _Item(
                          destination: d,
                          selected: i == selectedIndex,
                          position: l10n.tabLabel(
                            tabIndex: i + 1,
                            tabCount: count,
                          ),
                          onTap: () => onDestinationSelected(i),
                        ),
                      ),
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _Item extends StatelessWidget {
  const _Item({
    required this.destination,
    required this.selected,
    required this.position,
    required this.onTap,
  });

  final NavItem destination;
  final bool selected;

  /// "Tab 2 of 4", for screen readers.
  final String position;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final color = selected ? t.accent : t.textDim;
    return Semantics(
      button: true,
      selected: selected,
      hint: position,
      child: InkWell(
        borderRadius: BorderRadius.circular(t.radius),
        onTap: onTap,
        child: ConstrainedBox(
          constraints: const BoxConstraints(
            minHeight: kMinInteractiveDimension + 2 * _gap,
          ),
          child: Padding(
            padding: const EdgeInsets.symmetric(
              horizontal: 2,
              vertical: 4 + _gap,
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              mainAxisAlignment: MainAxisAlignment.center,
              children: [
                Icon(
                  selected ? destination.selectedIcon : destination.icon,
                  color: color,
                  size: 22,
                ),
                const SizedBox(height: 2),
                FittedBox(
                  fit: BoxFit.scaleDown,
                  child: Text(
                    destination.label,
                    maxLines: 1,
                    style: mono.copyWith(
                      fontWeight: selected ? FontWeight.w600 : FontWeight.w400,
                      color: color,
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
