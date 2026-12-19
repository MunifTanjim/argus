import 'dart:async';

import 'package:flutter/foundation.dart' show debugPrint, defaultTargetPlatform, TargetPlatform;
import 'package:meta/meta.dart';

import '../e2e/aggregate.dart' show pushGoneCode;
import '../pairing/gateway_store.dart';
import '../transport/connection.dart' show expBackoff;
import '../transport/gateway_client.dart';
import '../transport/jsonrpc.dart' show RpcError;
import 'apns_provider.dart';
import 'apns_source.dart';
import 'device_id.dart';
import 'fcm_source.dart';
import 'pause_preference_store.dart';
import 'notifications.dart';
import 'push_provider.dart';
import 'push_target_store.dart';
import 'pushport_client.dart';
import 'pushport_config.dart';
import 'pushport_fcm_provider.dart';
import 'register.dart';
import 'unifiedpush_background.dart';
import 'unifiedpush_provider.dart';

/// The mobile app's Android applicationId — also the package of its embedded FCM
/// distributor, preferred by default when no distributor has been chosen.
const appPackageName = 'dev.muniftanjim.argus';

/// What the app last told one node: the target it registered and the pause.
typedef _NodePush = ({PushTarget target, String? pausedUntil});

/// How long a profile switch or disconnect waits for the old nodes to drop the
/// device before it closes the link.
const pushUnregisterTimeout = Duration(seconds: 3);

/// The longest wait between retries for nodes that failed to register.
const pushRetryMaxDelay = Duration(seconds: 60);

/// Coordinates push end to end across backends: UnifiedPush (always) and the
/// PushPort/FCM provider (when [PushPortConfig.isConfigured]). Keeps [_active] as
/// the provider the user selected, keeps every node's registration in step with
/// the device [target] and pause, and surfaces tapped notifications as session
/// ids.
///
/// Each node keeps its own registration, so the state is tracked per node: a
/// node that fails retries with backoff, a node that opens later registers when
/// it opens, and a node that reports the endpoint gone makes the provider mint a
/// fresh one.
class PushController {
  PushController({
    UnifiedPushProvider? unifiedPush,
    @visibleForTesting
    List<PushProvider>? extraProviders,
    DeviceIdStore? deviceIdStore,
    PushTargetStore? targetStore,
    PausePreferenceStore? pauseStore,
    SecureKv? providerKv,
    void Function(String sessionId)? onSessionTap,
    @visibleForTesting
    String? testDeviceId,
    @visibleForTesting
    Duration retryBaseDelay = const Duration(seconds: 2),
    @visibleForTesting
    Duration unregisterTimeout = pushUnregisterTimeout,
  })  : _unifiedPush = unifiedPush ?? UnifiedPushProvider(),
        _deviceIdStore = deviceIdStore ?? DeviceIdStore(const FlutterSecureKv()),
        _targetStore = targetStore ?? PushTargetStore(const FlutterSecureKv()),
        _pauseStore = pauseStore ?? PausePreferenceStore(const FlutterSecureKv()),
        _providerKv = providerKv ?? const FlutterSecureKv(),
        // ignore: prefer_initializing_formals — private field, public named param.
        _onSessionTap = onSessionTap,
        // ignore: prefer_initializing_formals — private field, public named param.
        _retryBaseDelay = retryBaseDelay,
        // ignore: prefer_initializing_formals — private field, public named param.
        _unregisterTimeout = unregisterTimeout {
    _deviceId = testDeviceId;
    _buildProviders(extraProviders);
  }

  final UnifiedPushProvider _unifiedPush;
  final DeviceIdStore _deviceIdStore;
  final PushTargetStore _targetStore;
  final PausePreferenceStore _pauseStore;
  final SecureKv _providerKv;
  static const _kProviderKey = 'push_provider';
  final void Function(String sessionId)? _onSessionTap;
  final Duration _retryBaseDelay;
  final Duration _unregisterTimeout;
  final _registrations = StreamController<bool?>.broadcast();
  final _providerErrors = StreamController<String?>.broadcast();
  late final Map<String, PushProvider> _providers;
  bool? _lastRegistration;
  String? _providerError;
  Future<void> _pushGate = Future.value(); // serializes register vs setPause on the wire
  final _applied = <String, _NodePush>{}; // per node, on the current connection
  final _refused = <String>{}; // nodes that do not take push, on the current connection
  GatewayClient? _attached; // the connection whose attach sync has started, for nodeOpened
  Timer? _retryTimer;
  int _retryAttempt = 0;
  StreamSubscription<String>? _nodeOpenedSub;
  Future<void> _ready = Future.value(); // init, which attach waits for
  Future<void>? _pendingUnregister; // the old connection's unregister
  Future<bool>? _forceInFlight;
  Future<void>? _starting; // the running start of _active
  final _goneRecovered = <PushTarget>{}; // gone targets already replaced once

  PushProvider? _active;
  PushTarget? _target;
  GatewayClient? _client;
  String? _deviceId;
  String? _selectedDistributor;
  String? _pausedUntil;
  StreamSubscription<String>? _tapSub;
  StreamSubscription<String>? _apnsTapSub;
  bool _pushPortAvailable = false;

  void _buildProviders(List<PushProvider>? extra) {
    final all = <PushProvider>[_unifiedPush];
    if (extra != null) {
      all.addAll(extra);
    } else if (PushPortConfig.isConfigured) {
      final ppClient = PushPortClient(
        baseUrl: PushPortConfig.baseUrl,
        appId: PushPortConfig.appId,
      );
      if (defaultTargetPlatform == TargetPlatform.iOS) {
        all.add(ApnsProvider(
          client: ppClient,
          getApnsToken: apnsToken,
          writeKeys: writeWebPushKeysToKeychain,
        ));
      } else {
        all.add(PushPortFcmProvider(
          client: ppClient,
          getFcmToken: fcmToken,
          incomingEncrypted: fcmEncryptedMessages,
          incomingEncryptedOpens: fcmEncryptedOpens,
        ));
      }
    }
    _providers = {for (final p in all) p.name: p};
  }

  String? _defaultProviderName() {
    if (defaultTargetPlatform == TargetPlatform.iOS &&
        _providers.containsKey('pushport/apns')) {
      return 'pushport/apns';
    }
    return null;
  }

  @visibleForTesting
  List<String> get providerNames => _providers.keys.toList();

  @visibleForTesting
  String? get defaultProviderNameForTest => _defaultProviderName();

  PushTarget? get target => _target;

  /// The currently active backend's name, or null.
  String? get activeBackend => _active?.name;

  /// UnifiedPush registration failures (FailedReason name), for the UI to explain
  /// why no endpoint was produced.
  Stream<String> get pushFailures => unifiedPushFailures;

  /// Whether every node holds the current registration after each attempt:
  /// false while a node still fails (it retries), null with no node connected.
  Stream<bool?> get registrations => _registrations.stream;

  /// The most recent registration result, or null if none has been attempted yet.
  bool? get lastRegistration => _lastRegistration;

  /// Why the selected provider cannot deliver, or null when it works.
  String? get providerError => _providerError;

  /// Changes to [providerError].
  Stream<String?> get providerErrors => _providerErrors.stream;

  /// Whether the connected gateway has a PushPort token configured.
  bool get pushPortAvailable => _pushPortAvailable;

  /// The current pause preference (an RFC3339 time or [pauseIndefinite]), or null
  /// when notifications are enabled. An elapsed timestamp normalizes to null, so
  /// callers never see a pause the server already resumed.
  String? get pausedUntil {
    final until = _pausedUntil;
    if (until == null || until == pauseIndefinite) return until;
    final expiry = DateTime.tryParse(until);
    if (expiry != null && !DateTime.now().toUtc().isBefore(expiry.toUtc())) {
      return null;
    }
    return until;
  }

  /// Sets up local notifications, permission, tap routing, and starts UnifiedPush
  /// (defaulting to the embedded distributor when present). [attach] waits for
  /// it, so a connection that comes up first does not register without a device
  /// id. A failure shows as [providerError].
  Future<void> init() => _ready = _init().catchError((Object e) {
        debugPrint('push: init failed: $e');
        _setProviderError('Push setup failed: $e');
      });

  Future<void> _init() async {
    _deviceId ??= await _deviceIdStore.getOrCreate();
    await Future.wait([loadStoredTarget(), loadPausePreference()]);
    _unifiedPush.preferredDistributor = appPackageName;

    await PushNotifications.instance.init();
    await PushNotifications.instance.requestPermission();
    _tapSub = PushNotifications.instance.taps.listen(_emitTap);
    final launchId = await PushNotifications.instance.launchSessionId();
    if (launchId != null) _emitTap(launchId);

    if (defaultTargetPlatform == TargetPlatform.iOS) {
      _apnsTapSub = apnsSessionTaps.listen(_emitTap);
      final apnsLaunch = await apnsLaunchSessionId();
      if (apnsLaunch != null) _emitTap(apnsLaunch);
    }

    await activateInitialProvider();
  }

  /// Activates the persisted provider choice, falling back to UnifiedPush.
  /// Called from [init] on startup so a prior selection survives a restart.
  /// PushPort providers are deferred to [_onAttached], which activates them only
  /// after the gateway confirms PushPort is configured.
  @visibleForTesting
  Future<void> activateInitialProvider() async {
    final saved = await _providerKv.read(_kProviderKey);
    final savedProvider = saved != null ? _providers[saved] : null;
    if (savedProvider != null) {
      if (_isPushPortProvider(savedProvider)) return;
      await _activateQuietly(savedProvider);
      return;
    }
    if (_defaultProviderName() != null) return;
    if (await _unifiedPush.isAvailable()) {
      await _activateQuietly(_unifiedPush);
    }
  }

  /// A target whose lease lapsed while the app was closed is dropped: it can
  /// never deliver, and registering it would report success over a dead
  /// endpoint.
  @visibleForTesting
  Future<void> loadStoredTarget() async {
    final stored = await _targetStore.load();
    if (stored == null) return;
    if (stored.lease.hasExpired()) {
      await _targetStore.clear();
      return;
    }
    _target = stored.target;
  }

  bool _isPushPortProvider(PushProvider? p) =>
      p != null && p.name.startsWith('pushport/');

  /// Asks the gateway to send a test notification to this device's registered
  /// target. Throws if not connected or no target is registered yet.
  Future<void> sendTest() async {
    final client = _client;
    if (client == null) throw StateError('Not connected to the gateway');
    if (_target == null) {
      throw StateError('No push target yet — pick a distributor in settings');
    }
    await client.call('push.test', {'device_id': _deviceId});
  }

  /// Forces a fresh registration on every node to recover from a stale or
  /// missing one. Pass [force] when the endpoint is permanently gone: the
  /// provider then mints a new one. Concurrent forced calls share one refresh.
  Future<bool> reregister({bool force = false}) async {
    if (force) {
      return _forceInFlight ??=
          _forceRefresh().whenComplete(() => _forceInFlight = null);
    }
    await _active?.refresh();
    return await _sync(forceAll: true) ?? false;
  }

  Future<bool> _forceRefresh() async {
    await _targetStore.clear();
    _target = null;
    if (_active == _unifiedPush) {
      // UP: force-unregister first so the dead endpoint can't be re-emitted.
      final fresh = await _unifiedPush.forceFreshTarget();
      if (fresh == null) return false;
      _target = fresh;
      await _targetStore.save(fresh);
    } else {
      // Relay providers: a restart also rebuilds the message listeners, which
      // a plain refresh leaves alone.
      final provider = _active;
      if (provider != null) {
        await provider.stop();
        await _activateQuietly(provider);
      }
    }
    return await _sync(forceAll: true) ?? false;
  }

  /// Installed UnifiedPush distributor apps detected on the device.
  Future<List<String>> distributors() => _unifiedPush.availableDistributors();

  /// The selected UnifiedPush distributor.
  Future<String?> currentDistributor() async =>
      (await _unifiedPush.savedDistributor()) ?? _selectedDistributor;

  /// Selects a UnifiedPush distributor and (re)registers it as the active
  /// backend. The choice is saved, so a reconnect does not switch back to a
  /// PushPort provider.
  Future<void> useDistributor(String distributor) async {
    _selectedDistributor = distributor;
    final client = _client;
    if (client != null && _unifiedPush.vapidPubKey == null) {
      await _fetchVapidKey(client);
    }
    await _unifiedPush.chooseDistributor(distributor);
    await _providerKv.write(_kProviderKey, _unifiedPush.name);
    final old = _active;
    if (old != null && old != _unifiedPush) await _leave(old);
    await _activate(_unifiedPush);
    await _unifiedPush.register();
  }

  /// Switches to the named provider. The choice is saved before the provider
  /// starts, so it stands even when the start fails: the failure shows as
  /// [providerError] and the next attach (or [retryProvider]) tries the same
  /// provider again. Never falls back to another provider. Throws if the name is
  /// not among the available providers, or when the start fails.
  Future<void> useProvider(String name) async {
    final provider = _providers[name];
    if (provider == null) throw ArgumentError('Unknown provider: $name');
    if (_active == provider && _providerError == null) return;
    await _providerKv.write(_kProviderKey, name);
    final old = _active;
    if (old != null) await _leave(old);
    await _activate(provider);
  }

  /// Starts the selected provider again after it failed.
  Future<void> retryProvider() async {
    final provider = _active ?? await _desiredPushPortProvider();
    if (provider == null) return;
    if (_isPushPortProvider(provider) && !_pushPortAvailable) {
      await refreshServerInfo();
      if (!_pushPortAvailable) {
        _setProviderError(_noPushPortMessage(provider));
        return;
      }
    }
    await _active?.stop();
    await _activate(provider);
  }

  /// Stops [old] and drops its endpoint, which no longer delivers, from the
  /// device and from every node. Waits at most the unregister timeout for the
  /// nodes.
  Future<void> _leave(PushProvider old) async {
    await old.stop();
    _active = null;
    _target = null;
    await _targetStore.clear();
    final client = _client;
    final deviceId = _deviceId;
    if (client == null || deviceId == null) return;
    await _serializePushOp(() async {
      _applied.clear();
      await unregisterFromGateway(client, deviceId);
    }).timeout(_unregisterTimeout, onTimeout: () {});
  }

  /// Registers the current target once connected, and fetches the gateway's VAPID
  /// key (for the embedded FCM distributor).
  void attach(GatewayClient client) {
    _client = client;
    _detachNodes();
    if (client is NodeFanout) {
      // A node that opens after this point (it joined, or came back) gets the
      // registration and the pause it missed.
      _nodeOpenedSub = client.nodeOpened.listen((id) {
        // Before the attach sync starts, that sync picks the node up.
        if (_attached == client) unawaited(_sync(force: {id}));
      });
    }
    _onAttached(client);
  }

  Future<void> _onAttached(GatewayClient client) async {
    await _ready;
    // Same node through two profiles: the old unregister must land first.
    final pending = _pendingUnregister;
    if (pending != null) await pending;
    if (client != _client) return;
    await Future.wait([_fetchVapidKey(client), refreshServerInfo()]);
    await _syncPushPortActivation();
    final selected = _active;
    if (selected != null && _providerError != null && !_isPushPortProvider(selected)) {
      await _activateQuietly(selected);
    }
    await _renewIfExpiring();
    _attached = client;
    await _sync();
    final provider = _active;
    if (_target == null && provider != null) await _refreshQuietly(provider);
  }

  Future<void> _syncPushPortActivation() async {
    if (!_providers.values.any(_isPushPortProvider)) return;
    final desired = await _desiredPushPortProvider();
    if (_pushPortAvailable) {
      if (desired == null) return;
      final starting = _starting;
      if (_active == desired && starting != null) {
        // Already starting, for example from useProvider: do not start twice.
        await starting.catchError((_) {});
        return;
      }
      if (_active == desired && _providerError == null) return;
      // A failed start keeps the selection; the next attach tries it again.
      await _activateQuietly(desired);
      return;
    }
    if (desired != null) _setProviderError(_noPushPortMessage(desired));
    if (!_isPushPortProvider(_active)) return;
    await _leave(_active!);
  }

  static const _goneMessage =
      'The push endpoint is gone and the provider gave no new one. '
      'Re-register from Push settings.';

  String _noPushPortMessage(PushProvider p) =>
      'This gateway has no PushPort token, so ${p.name} cannot deliver.';

  /// Inside the renewal lead the old endpoint still delivers, so a failed
  /// renewal keeps it. Past expiry it delivers nothing, so it is dropped rather
  /// than registered.
  ///
  /// Renewal is connect-scoped: no timer watches the lease. A suspended app drops
  /// its link and renews on the next attach.
  Future<void> _renewIfExpiring() async {
    final provider = _active;
    if (provider == null || !provider.lease.needsRenewal()) return;
    await _refreshQuietly(provider);
    if (!provider.lease.hasExpired()) return;
    _target = null;
    await _targetStore.clear();
  }

  /// A backend that cannot produce an endpoint right now must not abort the
  /// attach. The next connect tries again.
  Future<void> _refreshQuietly(PushProvider provider) async {
    try {
      await provider.refresh();
    } catch (e) {
      debugPrint('push: refresh failed for ${provider.name}: $e');
    }
  }

  Future<PushProvider?> _desiredPushPortProvider() async {
    final saved = await _providerKv.read(_kProviderKey);
    if (saved != null) {
      final p = _providers[saved];
      return _isPushPortProvider(p) ? p : null;
    }
    final defaultName = _defaultProviderName();
    return defaultName != null ? _providers[defaultName] : null;
  }

  /// Tells every node of the current connection to stop pushing to this
  /// device, then detaches. Completes when the nodes answered, or after
  /// [timeout], so the caller can close the link only after the unregister went
  /// out. The next [attach] waits for it too.
  Future<void> unregisterFromCurrentGateway({
    Duration timeout = pushUnregisterTimeout,
  }) {
    final client = _client;
    final deviceId = _deviceId;
    _client = null;
    _detachNodes();
    if (client == null || deviceId == null) return Future.value();
    late final Future<void> done;
    // Queued behind a register still running on the old link, so it cannot
    // overtake it.
    done = _serializePushOp(() => unregisterFromGateway(client, deviceId))
        .timeout(timeout, onTimeout: () {})
        .whenComplete(() {
      if (identical(_pendingUnregister, done)) _pendingUnregister = null;
    });
    _pendingUnregister = done;
    return done;
  }

  /// Timers do not run while the app is in the background, and a link that
  /// survived is not attached again. So on resume, renew a lease that came due
  /// and retry the nodes that still fail.
  Future<void> onResume() async {
    if (_client == null) return;
    await _renewIfExpiring();
    await _sync();
  }

  /// Forgets the per-node state of the current connection.
  void _detachNodes() {
    _nodeOpenedSub?.cancel();
    _nodeOpenedSub = null;
    _retryTimer?.cancel();
    _retryTimer = null;
    _retryAttempt = 0;
    _applied.clear();
    _refused.clear();
    _attached = null;
  }

  Future<void> dispose() async {
    _detachNodes();
    await _tapSub?.cancel();
    await _apnsTapSub?.cancel();
    await _registrations.close();
    await _providerErrors.close();
  }

  /// Fetches `server.info` to update [pushPortAvailable]. Fail-closed: if the
  /// call throws, [pushPortAvailable] is set to false.
  Future<void> refreshServerInfo() async {
    final client = _client;
    if (client == null) return;
    try {
      final res = await client.call('server.info');
      _pushPortAvailable = (res is Map) && res['pushPortConfigured'] == true;
    } catch (_) {
      _pushPortAvailable = false;
    }
  }

  Future<void> _fetchVapidKey(GatewayClient client) async {
    String? key;
    try {
      final res = await client.call('push.vapidKey');
      key = (res is Map) ? res['key'] as String? : null;
    } catch (_) {
      return;
    }
    if (key == null || key.isEmpty) return;
    final changed = _unifiedPush.vapidPubKey != key;
    _unifiedPush.vapidPubKey = key;
    if (changed && _active == _unifiedPush) await _unifiedPush.reregister();
  }

  /// Starts [provider] as the selected one. A failure keeps the selection and
  /// shows as [providerError], then rethrows.
  Future<void> _activate(PushProvider provider) async {
    _active = provider;
    final start = provider.start(
      onTarget: _setTarget,
      onMessage: PushNotifications.instance.show,
      onOpen: (m) {
        final id = m.sessionId;
        if (id != null) _emitTap(id);
      },
    );
    _starting = start;
    try {
      await start;
    } catch (e) {
      _setProviderError('${provider.name} failed to start: $e');
      rethrow;
    } finally {
      if (identical(_starting, start)) _starting = null;
    }
    _setProviderError(null);
  }

  Future<void> _activateQuietly(PushProvider provider) async {
    try {
      await _activate(provider);
    } catch (e) {
      debugPrint('push: ${provider.name} failed to start: $e');
    }
  }

  void _setProviderError(String? error) {
    if (_providerError == error) return;
    _providerError = error;
    if (!_providerErrors.isClosed) _providerErrors.add(error);
  }

  void _setTarget(PushTarget t) {
    _target = t;
    _targetStore.save(t, lease: _active?.lease ?? PushLease.none);
    unawaited(_sync());
  }

  void _emitTap(String sessionId) => _onSessionTap?.call(sessionId);

  Future<List<String>> _nodeIds(GatewayClient client) async =>
      client is NodeFanout ? await client.fanoutNodeIds() : const [''];

  /// A client without per-node channels counts as one node, keyed ''.
  PushCall _callFor(GatewayClient client, String nodeId) => client is NodeFanout
      ? (method, params) => client.callNodeById(nodeId, method, params)
      : client.call;

  /// Brings every node to the current target and pause. A node registers when
  /// it is in [force] (or [forceAll]) or holds another target, and only gets a
  /// setPause when the pause alone changed. Failed nodes retry with backoff. A
  /// node that reports the endpoint gone makes the provider mint a fresh one. A
  /// node that does not take push ([_isRefusal]) is skipped until it opens again
  /// or a forced sync. Returns whether every other node holds the current
  /// state (false when no node takes push), or null with no node connected (a
  /// node registers when it opens).
  Future<bool?> _sync({Set<String> force = const {}, bool forceAll = false}) =>
      _serializePushOp(() => _syncNow(force: force, forceAll: forceAll));

  Future<bool?> _syncNow({required Set<String> force, required bool forceAll}) async {
    final client = _client;
    final deviceId = _deviceId;
    final target = _target;
    if (client == null || deviceId == null || target == null) return false;
    final pause = _pausedUntil;
    List<String> nodes;
    try {
      nodes = await _nodeIds(client);
    } catch (_) {
      nodes = const [];
    }
    if (client != _client) return false;
    var failed = false, gone = false, called = false;
    await Future.wait(nodes.map((node) async {
      final forced = forceAll || force.contains(node);
      if (!forced && _refused.contains(node)) return;
      final had = _applied[node];
      final register = forced || had?.target != target;
      if (!register && had!.pausedUntil == pause) return;
      called = true;
      final call = _callFor(client, node);
      try {
        if (register) {
          await registerDevice(call, deviceId, target, pausedUntil: pause);
        } else {
          await setPauseOnGateway(call, deviceId, pause);
        }
        if (client != _client) return;
        _applied[node] = (target: target, pausedUntil: pause);
        _refused.remove(node);
      } catch (e) {
        if (e is RpcError && e.code == pushGoneCode) {
          gone = true;
          return;
        }
        if (client != _client) return;
        if (e is RpcError && _isRefusal(e)) {
          debugPrint('push: node $node does not take push: $e');
          _refused.add(node);
          _applied.remove(node);
          return;
        }
        failed = true;
        // A setPause can fail because the node lost the record: register
        // again on the retry.
        if (!register) _applied.remove(node);
      }
    }));
    if (client != _client) return false;
    if (failed) {
      _scheduleRetry();
    } else {
      _retryTimer?.cancel();
      _retryAttempt = 0;
    }
    if (gone) _recoverGone(target);
    final ok = nodes.isEmpty ? null : !failed && !gone && !nodes.every(_refused.contains);
    if (ok == true && _providerError == _goneMessage) _setProviderError(null);
    if (called || ok != _lastRegistration) {
      _lastRegistration = ok;
      if (!_registrations.isClosed) _registrations.add(ok);
    }
    return ok;
  }

  /// A node answers -32600 when it has no push store, and -32601 when it has no
  /// push handler. A retry cannot change either answer.
  static bool _isRefusal(RpcError e) => e.code == -32600 || e.isMethodNotFound;

  /// Backoff: 2 s, 4 s, 8 s and up to [pushRetryMaxDelay], reset on success.
  void _scheduleRetry() {
    _retryTimer?.cancel();
    final delay = expBackoff(_retryAttempt, _retryBaseDelay, pushRetryMaxDelay);
    _retryAttempt++;
    _retryTimer = Timer(delay, () => unawaited(_sync()));
  }

  /// A node marked [target] gone, so it refuses the endpoint: mint a fresh one.
  /// Once per target, so a provider that hands back the same dead endpoint
  /// stops here and reports it in place of a loop.
  void _recoverGone(PushTarget target) {
    final inFlight = _forceInFlight;
    if (inFlight != null) {
      // The running refresh minted this target; try again once it ends.
      unawaited(inFlight.then((_) => _recoverGone(target), onError: (_) {}));
      return;
    }
    // A report for a target already replaced needs nothing.
    if (_target != target) return;
    if (!_goneRecovered.add(target)) {
      _setProviderError(_goneMessage);
      return;
    }
    unawaited(reregister(force: true).then(
      (ok) {
        if (!ok) _setProviderError(_goneMessage);
      },
      onError: (Object e) {
        debugPrint('push: refresh of a gone endpoint failed: $e');
        _setProviderError(_goneMessage);
      },
    ));
  }

  /// Runs [op] after any in-flight register/setPause completes, so a pause toggled
  /// during a register's retry loop is applied after it, not clobbered by the
  /// register's stale snapshot. [op] reads [_pausedUntil] when it runs, so the last
  /// preference wins.
  Future<T> _serializePushOp<T>(Future<T> Function() op) {
    final result = _pushGate.then((_) => op());
    _pushGate = result.then((_) {}, onError: (_) {});
    return result;
  }

  /// Loads the persisted pause preference so a prior pause survives a restart.
  @visibleForTesting
  Future<void> loadPausePreference() async {
    _pausedUntil = await _pauseStore.load();
  }

  /// [pausedUntil] is an RFC3339 time (or [pauseIndefinite]); null re-enables.
  /// Persists the preference and, when connected, tells every node so the pause
  /// holds while the app is closed. Throws when a node did not take it; that
  /// node retries with backoff, and a node that opens later gets it too.
  Future<void> setPause(String? pausedUntil) async {
    _pausedUntil = (pausedUntil != null && pausedUntil.isNotEmpty) ? pausedUntil : null;
    if (_pausedUntil == null) {
      await _pauseStore.clear();
    } else {
      await _pauseStore.save(_pausedUntil!);
    }
    final client = _client;
    final deviceId = _deviceId;
    if (client == null || deviceId == null) return;
    if (_target == null) {
      // No endpoint to register: a best-effort update of what the nodes hold.
      await _serializePushOp(
        () => setPauseOnGateway(client.call, deviceId, _pausedUntil),
      );
      return;
    }
    if (await _sync() == false) {
      throw StateError('A node did not take the pause; it retries');
    }
  }
}
