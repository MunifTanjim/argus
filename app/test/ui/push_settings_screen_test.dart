import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/e2e/aggregate.dart' show pushGoneCode;
import 'package:argus/push/push_controller.dart';
import 'package:argus/state/push.dart';
import 'package:argus/transport/gateway_client.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:argus/ui/push_settings_screen.dart';

/// A PushController with scripted answers and no platform calls.
class _FakePush extends PushController {
  bool? registered;
  String? error;
  final regs = StreamController<bool?>.broadcast(sync: true);
  final errors = StreamController<String?>.broadcast(sync: true);

  /// Answers to sendTest, in order. A null entry succeeds.
  final testResults = <Object?>[];
  var tests = 0;
  bool reregisterOk = true;
  final reregisters = <bool>[]; // the force flag of each call
  var retries = 0;

  @override
  Future<void> init() async {}
  @override
  void attach(GatewayClient client) {}
  @override
  String? get activeBackend => 'unifiedpush';
  @override
  bool? get lastRegistration => registered;
  @override
  Stream<bool?> get registrations => regs.stream;
  @override
  String? get providerError => error;
  @override
  Stream<String?> get providerErrors => errors.stream;
  @override
  Stream<String> get pushFailures => const Stream.empty();
  @override
  String? get pausedUntil => null;
  @override
  bool get pushPortAvailable => false;
  @override
  Future<List<String>> distributors() async => const [];
  @override
  Future<String?> currentDistributor() async => null;
  @override
  Future<void> refreshServerInfo() async {}

  @override
  Future<void> sendTest() async {
    final r = tests < testResults.length ? testResults[tests] : null;
    tests++;
    if (r != null) throw r;
  }

  @override
  Future<bool> reregister({bool force = false}) async {
    reregisters.add(force);
    return reregisterOk;
  }

  @override
  Future<void> retryProvider() async => retries++;
}

Future<void> _pump(WidgetTester tester, _FakePush push) async {
  await tester.pumpWidget(ProviderScope(
    overrides: [pushControllerProvider.overrideWithValue(push)],
    child: const MaterialApp(home: PushSettingsScreen()),
  ));
  await tester.pumpAndSettle();
}

Future<void> _sendTest(WidgetTester tester) async {
  await tester.tap(find.text('Send test notification'));
  await tester.pump();
  await tester.pump();
}

/// Snack bars show one at a time: wait for the queue to reach [finder].
Future<void> _expectToast(WidgetTester tester, Finder finder) async {
  for (var i = 0; i < 30 && finder.evaluate().isEmpty; i++) {
    await tester.pump(const Duration(milliseconds: 500));
  }
  expect(finder, findsOneWidget);
}

void main() {
  testWidgets('the status follows the registration of every node', (tester) async {
    final push = _FakePush();
    await _pump(tester, push);
    expect(find.text('Registration pending'), findsOneWidget);

    push.regs.add(false);
    await tester.pump();
    expect(find.text('Not registered on every node — retrying'), findsOneWidget);

    push.regs.add(true);
    await tester.pump();
    expect(find.text('Registered with gateway'), findsOneWidget);
  });

  testWidgets('a provider error shows with Retry, which starts the provider again',
      (tester) async {
    final push = _FakePush()..error = 'pushport/fcm failed to start: boom';
    await _pump(tester, push);
    expect(find.text('pushport/fcm failed to start: boom'), findsOneWidget);

    await tester.tap(find.text('Retry'));
    await tester.pumpAndSettle();
    expect(push.retries, 1);

    push.errors.add(null);
    await tester.pump();
    expect(find.text('pushport/fcm failed to start: boom'), findsNothing);
    expect(find.text('Retry'), findsNothing);
  });

  testWidgets('a test to a gone endpoint mints a fresh one and sends again',
      (tester) async {
    final push = _FakePush()
      ..testResults.add(const RpcError(pushGoneCode, 'push: target gone'));
    await _pump(tester, push);

    await _sendTest(tester);

    expect(push.reregisters, [true]);
    expect(push.tests, 2);
    await _expectToast(
        tester, find.text('Refreshed and sent test — check your notifications'));
  });

  testWidgets('a gone endpoint that cannot be refreshed says so', (tester) async {
    final push = _FakePush()
      ..testResults.add(const RpcError(pushGoneCode, 'push: target gone'))
      ..reregisterOk = false;
    await _pump(tester, push);

    await _sendTest(tester);

    expect(push.reregisters, [true]);
    expect(push.tests, 1);
    await _expectToast(tester, find.textContaining('Could not refresh the push endpoint'));
  });

  testWidgets('another test failure registers again without a fresh endpoint',
      (tester) async {
    final push = _FakePush()..testResults.add(const RpcError(-32603, 'boom'));
    await _pump(tester, push);

    await _sendTest(tester);

    expect(push.reregisters, [false]);
    expect(push.tests, 2);
    await _expectToast(
        tester, find.text('Re-registered and sent test — check your notifications'));
  });
}
