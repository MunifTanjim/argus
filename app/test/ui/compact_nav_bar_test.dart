import 'dart:io';

import 'package:argus/ui/compact_nav_bar.dart';
import 'package:argus/ui/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

const _destinations = [
  NavItem(icon: Icons.forum_outlined, label: 'Sessions'),
  NavItem(icon: Icons.difference_outlined, label: 'Changes'),
  NavItem(
    icon: Icons.folder_outlined,
    selectedIcon: Icons.folder,
    label: 'Files',
  ),
  NavItem(icon: Icons.terminal, label: 'Terminals'),
];

/// A phone with a home indicator.
Future<void> _pump(
  WidgetTester tester, {
  int selected = 0,
  ValueChanged<int>? onSelected,
  double textScale = 1,
  double width = 390,
  ThemeData? theme,
}) async {
  tester.view.physicalSize = Size(width, 844);
  tester.view.devicePixelRatio = 1;
  tester.view.padding = const FakeViewPadding(bottom: 34);
  tester.view.viewPadding = const FakeViewPadding(bottom: 34);
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: (theme ?? ThemeData()).copyWith(platform: TargetPlatform.iOS),
      builder: (context, child) => MediaQuery(
        data: MediaQuery.of(
          context,
        ).copyWith(textScaler: TextScaler.linear(textScale)),
        child: child!,
      ),
      home: Scaffold(
        bottomNavigationBar: CompactNavBar(
          selectedIndex: selected,
          onDestinationSelected: onSelected ?? (_) {},
          destinations: _destinations,
        ),
      ),
    ),
  );
}

bool _cut(WidgetTester tester, String label) =>
    tester.renderObject<RenderParagraph>(find.text(label)).didExceedMaxLines;

void main() {
  // The real label font: the test font is far wider.
  setUpAll(() async {
    final bytes = File(
      'assets/fonts/JetBrainsMonoNerdFontMono-Regular.ttf',
    ).readAsBytesSync();
    await (FontLoader(
      monoFamily,
    )..addFont(Future.value(ByteData.sublistView(bytes)))).load();
  });

  testWidgets('it spans the screen, shorter than a navigation bar', (
    tester,
  ) async {
    await _pump(tester);
    final bar = tester.getRect(find.byType(CompactNavBar));
    expect(bar.left, 0);
    expect(bar.right, 390);
    expect(bar.bottom, 844);
    // A NavigationBar takes its 80 and the whole inset.
    expect(bar.height, lessThan(80));
  });

  testWidgets('every destination shows its label', (tester) async {
    await _pump(tester, selected: 1);
    for (final d in _destinations) {
      expect(find.text(d.label), findsOneWidget);
    }
  });

  testWidgets('only the icon and label mark the selected destination', (
    tester,
  ) async {
    final theme = buildArgusTheme();
    final t = theme.extension<ArgusTokens>()!;
    await _pump(tester, selected: 2, theme: theme);
    Color? label(String text) =>
        tester.widget<Text>(find.text(text)).style!.color;
    expect(label('Files'), t.accent);
    expect(label('Sessions'), t.textDim);
    expect(tester.widget<Icon>(find.byIcon(Icons.folder)).color, t.accent);
    expect(find.byIcon(Icons.folder_outlined), findsNothing);
    // Without a solid form the icon stays.
    expect(find.byIcon(Icons.forum_outlined), findsOneWidget);
  });

  testWidgets('tapping a destination reports it', (tester) async {
    int? tapped;
    await _pump(tester, onSelected: (i) => tapped = i);
    await tester.tap(find.text('Files'));
    expect(tapped, 2);
  });

  testWidgets('the tabs stop spreading on a wide screen', (tester) async {
    await _pump(tester, width: 1200);
    expect(tester.getRect(find.byType(CompactNavBar)).width, 1200);
    expect(tester.getRect(find.byType(Row).last).width, lessThanOrEqualTo(480));
  });

  testWidgets('labels fit on a narrow phone', (tester) async {
    await _pump(tester, width: 320);
    expect(_cut(tester, 'Terminals'), isFalse);
  });

  testWidgets('a large text size does not overflow', (tester) async {
    await _pump(tester, selected: 3, textScale: 3);
    expect(tester.takeException(), isNull);
  });
}
