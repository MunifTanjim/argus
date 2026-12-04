import 'package:argus/transport/connection.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:argus/ui/connection_banner.dart';
import 'package:argus/ui/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

Widget _app(ConnState state, {bool syncing = false, Object? error}) =>
    MaterialApp(
      theme: buildArgusTheme(),
      home: Scaffold(
        body: ConnectionBanner(
          state: state,
          syncing: syncing,
          transcriptError: error,
        ),
      ),
    );

void main() {
  testWidgets('shows Connecting immediately', (tester) async {
    await tester.pumpWidget(_app(ConnState.connecting));
    expect(find.text('Connecting…'), findsOneWidget);
  });

  testWidgets(
    'connected and syncing shows nothing before 300ms, Syncing… after',
    (tester) async {
      await tester.pumpWidget(_app(ConnState.connected, syncing: true));
      await tester.pump(const Duration(milliseconds: 299));
      expect(find.byType(Text), findsNothing);
      await tester.pump(const Duration(milliseconds: 1));
      expect(find.text('Syncing…'), findsOneWidget);
    },
  );

  testWidgets('hides when syncing ends', (tester) async {
    await tester.pumpWidget(_app(ConnState.connected, syncing: true));
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('Syncing…'), findsOneWidget);
    await tester.pumpWidget(_app(ConnState.connected));
    expect(find.byType(Text), findsNothing);
  });

  testWidgets(
    'connected with transcriptError shows it immediately in failed styling',
    (tester) async {
      await tester.pumpWidget(
        _app(ConnState.connected, error: const RpcError(-32000, 'boom')),
      );
      final text = find.text('Transcript unavailable: boom');
      expect(text, findsOneWidget);
      final tokens = tester.element(text).tokens;
      expect(tester.widget<Text>(text).style!.color, tokens.error);
      expect(
        tester.widget<Container>(find.byType(Container)).color,
        tokens.errorSurface,
      );
    },
  );

  testWidgets('connecting with transcriptError shows Connecting…', (
    tester,
  ) async {
    await tester.pumpWidget(_app(ConnState.connecting, error: 'boom'));
    expect(find.text('Connecting…'), findsOneWidget);
    expect(find.textContaining('Transcript unavailable'), findsNothing);
  });

  testWidgets('transcriptError wins over syncing', (tester) async {
    await tester.pumpWidget(
      _app(ConnState.connected, syncing: true, error: 'boom'),
    );
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('Transcript unavailable: boom'), findsOneWidget);
    expect(find.text('Syncing…'), findsNothing);
  });
}
