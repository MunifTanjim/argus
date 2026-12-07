import 'package:argus/state/appearance.dart';
import 'package:argus/ui/system_navigation_bar_style.dart';
import 'package:argus/ui/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

ThemeData _theme(ArgusPalette palette) =>
    buildArgusTheme(palette: palette, prefs: const AppearancePrefs());

/// An Android phone with a row of system buttons.
Future<void> _pump(WidgetTester tester, ThemeData theme) async {
  tester.view.padding = const FakeViewPadding(top: 72, bottom: 144);
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: theme,
      builder: (_, child) => SystemNavigationBarStyle(child: child!),
      home: Scaffold(appBar: AppBar(), body: const SizedBox()),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  for (final (name, palette) in [
    ('dark', gruvboxDark),
    ('light', gruvboxLight),
  ]) {
    testWidgets('the system navigation bar follows a $name theme', (
      tester,
    ) async {
      final theme = _theme(palette);
      final canvas = theme.extension<ArgusTokens>()!.canvas;
      await _pump(tester, theme);
      final style = SystemChrome.latestStyle!;
      expect(style.systemNavigationBarColor, canvas);
      expect(
        style.systemNavigationBarIconBrightness,
        palette.brightness == Brightness.dark
            ? Brightness.light
            : Brightness.dark,
      );
      expect(style.systemNavigationBarContrastEnforced, isFalse);
      // The app bar still styles the status bar.
      expect(style.statusBarIconBrightness, isNotNull);
    }, variant: TargetPlatformVariant.only(TargetPlatform.android));
  }

  testWidgets('the system navigation bar follows a change of theme', (
    tester,
  ) async {
    await _pump(tester, _theme(gruvboxDark));
    final light = _theme(gruvboxLight);
    await _pump(tester, light);
    expect(
      SystemChrome.latestStyle!.systemNavigationBarColor,
      light.extension<ArgusTokens>()!.canvas,
    );
  }, variant: TargetPlatformVariant.only(TargetPlatform.android));
}
