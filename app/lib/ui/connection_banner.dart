import 'dart:async';

import 'package:flutter/material.dart';

import '../transport/connection.dart';
import '../transport/jsonrpc.dart';
import 'theme.dart';

const _syncingDelay = Duration(milliseconds: 300);

String transcriptErrorText(Object error) =>
    'Transcript unavailable: ${error is RpcError ? error.message : error}';

/// Connection status strip. While connected it stays hidden, except for
/// [transcriptError] (shown immediately) or a "Syncing…" label once [syncing]
/// has lasted 300ms.
class ConnectionBanner extends StatefulWidget {
  const ConnectionBanner({
    super.key,
    required this.state,
    this.message,
    this.syncing = false,
    this.transcriptError,
  });

  final ConnState state;
  final String? message;
  final bool syncing;
  final Object? transcriptError;

  @override
  State<ConnectionBanner> createState() => _ConnectionBannerState();
}

class _ConnectionBannerState extends State<ConnectionBanner> {
  Timer? _timer;
  bool _syncingShown = false;

  @override
  void initState() {
    super.initState();
    if (widget.syncing) _startTimer();
  }

  @override
  void didUpdateWidget(ConnectionBanner old) {
    super.didUpdateWidget(old);
    if (widget.syncing == old.syncing) return;
    if (widget.syncing) {
      _startTimer();
    } else {
      _timer?.cancel();
      _syncingShown = false;
    }
  }

  void _startTimer() {
    _timer = Timer(_syncingDelay, () {
      if (mounted) setState(() => _syncingShown = true);
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final connected = widget.state == ConnState.connected;
    final error = widget.transcriptError;
    if (connected && error == null && !(widget.syncing && _syncingShown)) {
      return const SizedBox.shrink();
    }
    final t = context.tokens;
    final failed =
        widget.state == ConnState.failed || (connected && error != null);
    final text = switch (widget.state) {
      ConnState.connected when error != null => transcriptErrorText(error),
      ConnState.connecting => 'Connecting…',
      ConnState.reconnecting => 'Reconnecting…',
      ConnState.disconnected => 'Disconnected',
      ConnState.connected => 'Syncing…',
      ConnState.failed => widget.message ?? 'Connection failed',
    };
    return Container(
      width: double.infinity,
      color: failed ? t.errorSurface : t.blockedSurface,
      padding: const EdgeInsets.symmetric(vertical: 6, horizontal: 12),
      child: Text(
        text,
        style: TextStyle(
          color: failed ? t.error : t.textSecondary,
          fontSize: 12,
        ),
      ),
    );
  }
}
