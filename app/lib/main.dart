import 'dart:async';

import 'package:firebase_core/firebase_core.dart';
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'data/transcript_disk_cache.dart';
import 'pairing/gateway_store.dart';
import 'pairing/legacy_migration.dart';
import 'push/fcm_source.dart';
import 'push/unifiedpush_background.dart';
import 'state/appearance.dart';
import 'state/gateway.dart';
import 'state/profiles.dart';
import 'state/push.dart';
import 'state/theme_provider.dart';
import 'transport/connection.dart';
import 'ui/home_shell.dart';
import 'ui/node_ssh_prompter.dart';
import 'ui/profiles_screen.dart';
import 'ui/route_observer.dart';
import 'ui/sign_out.dart';
import 'ui/system_navigation_bar_style.dart';
import 'ui/theme/scaled_text_scaler.dart';
import 'ui/unsupported_server_screen.dart';

Future<void> main(List<String> args) async {
  WidgetsFlutterBinding.ensureInitialized();
  if (defaultTargetPlatform == TargetPlatform.android) {
    // Firebase.initializeApp needs google-services.json; a missing/invalid config
    // is swallowed so FCM stays inactive while everything else works.
    try {
      await Firebase.initializeApp();
      FirebaseMessaging.onBackgroundMessage(firebaseMessagingBackgroundHandler);
      initFcmListeners();
    } catch (e) {
      debugPrint('Firebase init failed: $e');
    }
  }
  if (defaultTargetPlatform == TargetPlatform.android) {
    // Register UnifiedPush callbacks here so they also run in the headless
    // background isolate (started with --unifiedpush-bg) when the app is killed,
    // letting an incoming push raise a notification.
    await initUnifiedPush();
    if (args.contains('--unifiedpush-bg')) return;
  }
  _registerAssetLicenses();
  runApp(ProviderScope(
    overrides: [
      nodeSshPrompterProvider
          .overrideWithValue(DialogNodeSshPrompter(_navigatorKey)),
    ],
    child: const ArgusApp(),
  ));
}

final _navigatorKey = GlobalKey<NavigatorState>();

void _registerAssetLicenses() {
  LicenseRegistry.addLicense(() async* {
    yield LicenseEntryWithLineBreaks(
      const ['JetBrainsMono Nerd Font'],
      await rootBundle.loadString('assets/fonts/LICENSE-JetBrainsMono'),
    );
    yield LicenseEntryWithLineBreaks(
      const ['Noto Sans Symbols 2'],
      await rootBundle.loadString('assets/fonts/LICENSE-NotoSansSymbols2'),
    );
  });
}

class ArgusApp extends ConsumerStatefulWidget {
  const ArgusApp({super.key});

  @override
  ConsumerState<ArgusApp> createState() => _ArgusAppState();
}

class _ArgusAppState extends ConsumerState<ArgusApp>
    with WidgetsBindingObserver {
  bool _loaded = false;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    final restored = migrateLegacyOnce(const FlutterSecureKv()).then((_) async {
      final creds = await restoreActiveCredentials(
        ref.read(profileStoreProvider),
        ref.read(keyLibraryStoreProvider),
        ref.read(sshKeyStoreProvider),
      );
      if (creds != null) {
        ref.read(credentialsProvider.notifier).state = creds;
      }
    });
    // Show the first screen only after both credentials and appearance prefs
    // are ready, so it never flashes the default theme.
    Future.wait([
      restored,
      ref.read(appearancePrefsProvider.notifier).loaded,
    ]).whenComplete(() async {
      // Let the loaded theme land on a frame of its own first, so the first
      // screen starts on it instead of animating from the default.
      await WidgetsBinding.instance.endOfFrame;
      if (mounted) setState(() => _loaded = true);
    });
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.paused) {
      unawaited(ref.read(transcriptDiskCacheProvider).flush());
    }
    // Timers are frozen while backgrounded, so a pending backoff retry won't
    // fire on its own. On resume, kick a stuck connection back to life now
    // instead of waiting it out (a healthy link is left alone — keepalive
    // verifies it). A healthy link retries its nodes' direct links at once.
    if (state != AppLifecycleState.resumed) return;
    noteAppResumed();
    final mgr = ref.read(gatewayProvider);
    if (mgr == null) return;
    if (mgr.state != ConnState.connected) {
      mgr.reconnectNow();
    } else {
      resumeDirectLinks(mgr.client);
      // A link that survived is not attached again, so push renews a lease
      // that came due and retries failed nodes here.
      unawaited(ref.read(pushControllerProvider).onResume());
    }
  }

  @override
  Widget build(BuildContext context) {
    final creds = ref.watch(credentialsProvider);
    // Materialize the gateway connection whenever credentials exist.
    ref.watch(gatewayProvider);
    // Materialize push: starts a backend, requests permission, wires tap routing.
    ref.watch(pushControllerProvider);
    popToRootOnSignOut(ref, _navigatorKey);

    final t = ref.watch(argusThemeProvider);

    return MaterialApp(
      title: 'argus',
      navigatorKey: _navigatorKey,
      theme: t.light,
      darkTheme: t.dark,
      themeMode: t.mode,
      themeAnimationDuration: _loaded ? kThemeAnimationDuration : Duration.zero,
      // Always wrap, so changing the text size keeps the same widget tree
      // (and the navigator's focus scope) instead of rebuilding it.
      builder: (ctx, child) {
        final os = MediaQuery.textScalerOf(ctx);
        return MediaQuery(
          data: MediaQuery.of(ctx).copyWith(
            textScaler: t.textScale == 1.0
                ? os
                : ScaledTextScaler(os, t.textScale),
          ),
          child: SystemNavigationBarStyle(child: child!),
        );
      },
      navigatorObservers: [appRouteObserver],
      home: !_loaded
          ? const Scaffold(body: Center(child: CircularProgressIndicator()))
          : creds == null
              ? const ProfilesScreen()
              : const ServerGate(child: HomeShell()),
    );
  }
}
