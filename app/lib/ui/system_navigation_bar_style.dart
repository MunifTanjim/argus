import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'theme.dart';

/// Colours Android's own navigation bar after the app's theme. Left unset, the
/// system picks its look, which can be white under a dark theme.
class SystemNavigationBarStyle extends StatelessWidget {
  const SystemNavigationBarStyle({super.key, required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) {
    final canvas = context.tokens.canvas;
    return AnnotatedRegion<SystemUiOverlayStyle>(
      // Only the navigation bar: each app bar styles the status bar.
      value: SystemUiOverlayStyle(
        systemNavigationBarColor: canvas,
        systemNavigationBarDividerColor: canvas,
        systemNavigationBarIconBrightness:
            Theme.of(context).brightness == Brightness.dark
            ? Brightness.light
            : Brightness.dark,
        // Android 15 and later ignore the colour: the page shows through, once
        // the system stops laying its own backing over it.
        systemNavigationBarContrastEnforced: false,
      ),
      child: child,
    );
  }
}
