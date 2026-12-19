import 'dart:async';

import 'package:flutter/foundation.dart' show defaultTargetPlatform, TargetPlatform;
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../e2e/aggregate.dart' show pushGoneCode;
import '../push/pause_preference_store.dart' show pauseIndefinite;
import '../push/push_controller.dart';
import '../push/pushport_config.dart';
import '../state/push.dart';
import '../transport/jsonrpc.dart';
import 'duration_sheet.dart';
import 'responsive.dart';
import 'theme.dart';
import 'top_bar.dart';

/// Push notifications settings: the active backend, a test button, a provider
/// picker, and (when UnifiedPush is active) a distributor picker.
class PushSettingsScreen extends ConsumerStatefulWidget {
  const PushSettingsScreen({super.key});

  @override
  ConsumerState<PushSettingsScreen> createState() => _PushSettingsScreenState();
}

class _PushSettingsScreenState extends ConsumerState<PushSettingsScreen> {
  List<String> _distributors = [];
  String? _currentDistributor;
  String? _activeProvider;
  bool _loading = true;
  bool? _registered;
  String? _pausedUntil;
  String? _providerError;
  StreamSubscription<String>? _failureSub;
  StreamSubscription<bool?>? _regSub;
  StreamSubscription<String?>? _providerErrorSub;

  PushController get _controller => ref.read(pushControllerProvider);

  bool get _showDistributorPicker => _activeProvider == 'unifiedpush';

  @override
  void initState() {
    super.initState();
    _registered = _controller.lastRegistration;
    _activeProvider = _controller.activeBackend;
    _pausedUntil = _controller.pausedUntil;
    _providerError = _controller.providerError;
    _failureSub = _controller.pushFailures.listen((reason) {
      if (mounted) _toast('UnifiedPush registration failed: $reason');
    });
    _regSub = _controller.registrations.listen((ok) {
      if (!mounted) return;
      final was = _registered;
      setState(() => _registered = ok);
      // Once per failure, not on every retry.
      if (ok == false && was != false) {
        _toast('A node did not take the registration — retrying');
      }
    });
    _providerErrorSub = _controller.providerErrors.listen((error) {
      if (mounted) setState(() => _providerError = error);
    });
    _load();
  }

  @override
  void dispose() {
    _failureSub?.cancel();
    _regSub?.cancel();
    _providerErrorSub?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    List<String> distributors = [];
    String? current;
    if (defaultTargetPlatform == TargetPlatform.android) {
      distributors = await _controller.distributors();
      current = await _controller.currentDistributor();
    }
    await _controller.refreshServerInfo();
    if (!mounted) return;
    setState(() {
      _distributors = distributors;
      _currentDistributor = current ?? _currentDistributor;
      _activeProvider = _controller.activeBackend;
      _loading = false;
    });
  }

  @override
  Widget build(BuildContext context) {
    final active = _controller.activeBackend;
    return Scaffold(
      appBar: const TopBar(title: Text('Push Notifications')),
      body: SafeArea(
        top: false,
        child: _loading
            ? const Center(child: CircularProgressIndicator())
            : CenteredBody(
                child: ListView(
                  padding: const EdgeInsets.all(16),
                  children: [
                    _registrationStatus(),
                    if (_providerError != null) _providerErrorRow(_providerError!),
                    const SizedBox(height: 8),
                    OutlinedButton.icon(
                      onPressed: active == null ? null : _sendTest,
                      icon: const Icon(Icons.notifications_active_outlined),
                      label: const Text('Send test notification'),
                    ),
                    const SizedBox(height: 16),
                    _header('Pause'),
                    ..._pauseBody(),
                    const SizedBox(height: 16),
                    _header('Provider'),
                    ..._providerBody(),
                    if (_showDistributorPicker) ...[
                      const SizedBox(height: 16),
                      _header('Distributor'),
                      ..._distributorBody(),
                    ],
                  ],
                ),
              ),
      ),
    );
  }

  Widget _registrationStatus() {
    final red = context.tokens.error;
    final (icon, color, label) = switch (_registered) {
      true => (
        Icons.check_circle_outline,
        context.tokens.accent,
        'Registered with gateway',
      ),
      false => (Icons.error_outline, red, 'Not registered on every node — retrying'),
      null => (Icons.hourglass_empty, context.tokens.textDim, 'Registration pending'),
    };
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(icon, size: 14, color: color),
        const SizedBox(width: 4),
        Text(label, style: TextStyle(color: color, fontSize: 12)),
      ],
    );
  }

  /// The selected provider stays selected when it fails; this row says why it
  /// cannot deliver and starts it again on request.
  Widget _providerErrorRow(String error) => Padding(
    padding: const EdgeInsets.only(top: 4),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Expanded(
          child: Text(
            error,
            style: TextStyle(color: context.tokens.error, fontSize: 12),
          ),
        ),
        TextButton(onPressed: _retryProvider, child: const Text('Retry')),
      ],
    ),
  );

  Future<void> _retryProvider() async {
    await _controller.retryProvider().catchError((_) {});
    await _load();
  }

  Widget _header(String title) => Padding(
    padding: const EdgeInsets.only(bottom: 8),
    child: Text(
      title.toUpperCase(),
      style: TextStyle(
        color: context.tokens.accent,
        fontSize: 12,
        fontWeight: FontWeight.w700,
      ),
    ),
  );

  List<Widget> _providerBody() {
    final options = defaultTargetPlatform == TargetPlatform.iOS
        ? [
            if (PushPortConfig.isConfigured && _controller.pushPortAvailable)
              ('pushport/apns', 'PushPort / APNs', 'Apple Push Notification service with on-device decrypt'),
          ]
        : [
            ('unifiedpush', 'UnifiedPush', 'Default — uses distributor apps on the device'),
            if (PushPortConfig.isConfigured && _controller.pushPortAvailable)
              ('pushport/fcm', 'PushPort / FCM', 'Firebase Cloud Messaging with on-device decrypt'),
          ];
    return [
      RadioGroup<String>(
        groupValue: _activeProvider,
        onChanged: _selectProvider,
        child: Column(
          children: [
            for (final (value, label, subtitle) in options)
              RadioListTile<String>(
                contentPadding: EdgeInsets.zero,
                value: value,
                title: Text(label),
                subtitle: Text(
                  subtitle,
                  style: TextStyle(color: context.tokens.textDim, fontSize: 11),
                ),
              ),
          ],
        ),
      ),
    ];
  }

  List<Widget> _distributorBody() {
    if (_distributors.isEmpty) {
      return [
        Text(
          'No distributor detected. On devices with Google Play services the '
          'app\'s built-in distributor should appear automatically; otherwise '
          'install a UnifiedPush distributor (e.g. ntfy).',
          style: TextStyle(color: context.tokens.text, fontSize: 13),
        ),
      ];
    }
    return [
      Text(
        'Pick the distributor to deliver push:',
        style: TextStyle(color: context.tokens.text, fontSize: 13),
      ),
      const SizedBox(height: 4),
      RadioGroup<String>(
        groupValue: _currentDistributor,
        onChanged: _selectDistributor,
        child: Column(
          children: [
            for (final d in _distributors)
              RadioListTile<String>(
                contentPadding: EdgeInsets.zero,
                value: d,
                title: Text(_distributorLabel(d)),
                subtitle: Text(
                  d,
                  style: TextStyle(color: context.tokens.textDim, fontSize: 11),
                ),
              ),
          ],
        ),
      ),
    ];
  }

  String _distributorLabel(String pkg) =>
      pkg == appPackageName ? 'Embedded FCM' : pkg.split('.').last;

  List<Widget> _pauseBody() {
    final paused = _pausedUntil != null;
    return [
      SwitchListTile(
        contentPadding: EdgeInsets.zero,
        value: paused,
        title: const Text('Pause notifications'),
        subtitle: Text(
          paused ? _pauseStatusLabel() : 'This device receives push notifications.',
          style: TextStyle(color: context.tokens.textDim, fontSize: 11),
        ),
        onChanged: _onPauseToggle,
      ),
    ];
  }

  String _pauseStatusLabel() {
    final until = _pausedUntil;
    if (until == null) return '';
    if (until == pauseIndefinite) return 'Paused until you turn it back on.';
    final dt = DateTime.tryParse(until)?.toLocal();
    if (dt == null) return 'Paused.';
    final hh = dt.hour.toString().padLeft(2, '0');
    final mm = dt.minute.toString().padLeft(2, '0');
    return 'Paused until $hh:$mm.';
  }

  Future<void> _onPauseToggle(bool on) async {
    if (!on) {
      await _applyPause(null);
      return;
    }
    final choice = await pickUntil(
      context,
      indefiniteLabel: 'Until I turn it back on',
      indefinite: pauseIndefinite,
    );
    if (choice == null) return; // dismissed — leave notifications enabled
    await _applyPause(choice);
  }

  Future<void> _applyPause(String? pausedUntil) async {
    try {
      await _controller.setPause(pausedUntil);
    } catch (_) {
      // The preference is persisted locally and re-applies on the next register,
      // so still reflect it and warn that the live update did not reach a node.
      if (mounted) _toast('Saved — a node did not take it yet; it retries');
    }
    if (!mounted) return;
    setState(() => _pausedUntil = _controller.pausedUntil);
  }

  Future<void> _sendTest() async {
    try {
      await _controller.sendTest();
      if (mounted) _toast('Test notification sent — check your notifications');
      return;
    } on RpcError catch (e) {
      if (e.code == pushGoneCode) {
        await _recoverGoneAndRetry();
        return;
      }
    } catch (_) {}
    await _reregisterAndRetry();
  }

  Future<void> _recoverGoneAndRetry() async {
    if (mounted) _toast('Push endpoint expired — refreshing…');
    final ok = await _controller.reregister(force: true);
    if (!mounted) return;
    if (!ok) {
      _toast(
        "Could not refresh the push endpoint. Clear the app's data or "
        'reinstall to mint a new push token, then try again.',
      );
      return;
    }
    await _sendTestThenToast(
      onSuccess: 'Refreshed and sent test — check your notifications',
      onFailure: 'Refreshed, but the test still failed — the push token may be '
          "dead. Clear the app's data or reinstall to mint a new one.",
    );
  }

  Future<void> _reregisterAndRetry() async {
    if (mounted) _toast('Re-registering with the gateway…');
    final ok = await _controller.reregister();
    if (!mounted) return;
    if (!ok) {
      _toast('Re-registration failed — check the connection and distributor');
      return;
    }
    await _sendTestThenToast(
      onSuccess: 'Re-registered and sent test — check your notifications',
      onFailure: 'Re-registered, but test still failed — try again in a moment',
    );
  }

  Future<void> _sendTestThenToast({
    required String onSuccess,
    required String onFailure,
  }) async {
    try {
      await _controller.sendTest();
      if (mounted) _toast(onSuccess);
    } catch (e) {
      if (mounted) _toast('$onFailure ($e)');
    }
  }

  /// The selection stays when the provider fails to start: the error row
  /// explains it and offers a retry.
  Future<void> _selectProvider(String? name) async {
    if (name == null) return;
    setState(() => _activeProvider = name);
    try {
      await _controller.useProvider(name);
      if (mounted) _toast('Using $name for push');
    } catch (e) {
      if (mounted) _toast('$name failed to start: $e');
    }
    await _load();
  }

  Future<void> _selectDistributor(String? d) async {
    if (d == null) return;
    setState(() => _currentDistributor = d);
    try {
      await _controller.useDistributor(d);
      if (mounted) _toast('Using ${_distributorLabel(d)} for push');
    } catch (e) {
      if (mounted) _toast('${_distributorLabel(d)} failed to start: $e');
    }
    await _load();
  }

  void _toast(String msg) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));
}
