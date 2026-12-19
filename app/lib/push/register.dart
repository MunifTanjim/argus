import 'push_provider.dart';
import '../transport/gateway_client.dart';

/// Sends one push RPC to one place: a single node, or the whole gateway.
typedef PushCall = Future<Object?> Function(String method, Map<String, dynamic> params);

/// Registers [target] for [deviceId], keyed by the stable device id so
/// re-registration replaces the prior endpoint. One attempt: the controller
/// retries failed nodes with backoff.
///
/// [pausedUntil] carries the device's current pause preference so the node applies
/// it atomically at register time (no unpaused window on a first connect to a new
/// gateway). Empty or null means enabled.
Future<void> registerDevice(
  PushCall call,
  String deviceId,
  PushTarget target, {
  String? pausedUntil,
}) async {
  await call('push.register', {
    'device_id': deviceId,
    ...target.toParams(),
    if (pausedUntil != null && pausedUntil.isNotEmpty) 'paused_until': pausedUntil,
  });
}

/// Sets this device's pause state without re-registering. An empty
/// [pausedUntil] re-enables the device.
Future<void> setPauseOnGateway(
  PushCall call,
  String deviceId,
  String? pausedUntil,
) async {
  await call('push.setPause', {
    'device_id': deviceId,
    if (pausedUntil != null && pausedUntil.isNotEmpty) 'paused_until': pausedUntil,
  });
}

/// Best-effort: tell every node to forget this device's push target. Errors are
/// swallowed, since the connection may already be closing.
Future<void> unregisterFromGateway(GatewayClient client, String deviceId) async {
  try {
    await client.call('push.unregister', {'device_id': deviceId});
  } catch (_) {}
}
