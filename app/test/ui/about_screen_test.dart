import 'package:argus/ui/about_screen.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

/// Height of Android's system buttons, in logical pixels. The test view has a
/// device pixel ratio of 3.
const _buttonsInset = 48.0;

void main() {
  testWidgets('the licenses stay clear of the system buttons', (tester) async {
    tester.view.padding = const FakeViewPadding(bottom: _buttonsInset * 3);
    addTearDown(tester.view.reset);
    await tester.pumpWidget(const MaterialApp(home: AboutScreen()));
    await tester.tap(find.text('Open Source Licenses'));
    await tester.pumpAndSettle();
    final screen = tester.view.physicalSize / tester.view.devicePixelRatio;
    expect(find.byType(LicensePage), findsOneWidget);
    expect(
      tester.getRect(find.byType(LicensePage)).bottom,
      screen.height - _buttonsInset,
    );
  });
}
