import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/history_repository.dart';
import '../data/transcript_disk_cache.dart';
import '../data/transcript_repository.dart';
import '../models/entry.dart';
import '../state/gateway.dart';
import '../state/sessions.dart';
import '../state/tool_detail.dart';
import '../state/transcript.dart';
import '../state/transcript_persistence.dart';
import '../state/transcript_controller.dart';
import '../transport/connection.dart';
import 'connection_banner.dart';
import 'top_bar.dart';
import 'transcript_feed.dart';

class SubagentTraceScreen extends ConsumerStatefulWidget {
  const SubagentTraceScreen(
      {super.key, required this.parentRef, required this.item});

  /// The transcript this subagent was spawned from; the trace's tool bodies are
  /// fetched against it scoped to the subagent ([ToolDetailRef.forAgent]).
  final ToolDetailRef parentRef;
  final Entry item;

  @override
  ConsumerState<SubagentTraceScreen> createState() =>
      _SubagentTraceScreenState();
}

class _SubagentTraceScreenState extends ConsumerState<SubagentTraceScreen> {
  TranscriptSubscription? _sub;
  Future<Result<List<Entry>>>? _histFuture;

  bool get _inline => widget.item.soleSubagent?.trace.isNotEmpty ?? false;
  String? get _agentId => widget.item.soleSubagent?.id;
  String? get _sessionId => widget.parentRef.sessionId;
  bool get _isHistory => widget.parentRef.isHistory;
  String get _key => '${_sessionId ?? ''}/${_agentId ?? ''}';
  ToolDetailRef get _traceRef => widget.parentRef.forAgent(_agentId);

  @override
  void initState() {
    super.initState();
    if (_inline || (_agentId?.isEmpty ?? true)) return;
    if (_isHistory) {
      _histFuture = ref.read(historyRepositoryProvider).transcript(
            nodeId: widget.parentRef.nodeId,
            transcriptPath: widget.parentRef.transcriptPath!,
            agentId: _agentId,
          );
    } else if (_sessionId?.isNotEmpty ?? false) {
      WidgetsBinding.instance.addPostFrameCallback((_) => _open());
    }
  }

  String? get _liveAgentSessionId =>
      ref.read(sessionsProvider)[_sessionId]?.agentSessionId;

  bool get _persists =>
      !_inline &&
      !_isHistory &&
      (_sessionId?.isNotEmpty ?? false) &&
      (_agentId?.isNotEmpty ?? false);

  void _open() {
    _sub?.dispose();
    unawaited(restoreTranscript(
      ref.read(transcriptDiskCacheProvider),
      ref.read(transcriptProvider(_key).notifier),
      diskKey: _key,
      agentSessionId: _liveAgentSessionId,
    ));
    _sub = ref.read(transcriptRepositoryProvider).open(
          sessionId: _sessionId!,
          agentId: _agentId,
          store: ref.read(transcriptProvider(_key).notifier),
        );
  }

  @override
  void dispose() {
    _sub?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final sub = widget.item.soleSubagent;
    final title = (sub?.name.isNotEmpty ?? false)
        ? sub!.name
        : (sub?.type ?? 'Subagent');

    if (_inline) {
      return Scaffold(
        appBar: TopBar(title: Text(title)),
        body: SafeArea(
          top: false, // AppBar insets top; bottom clears the system nav bar.
          child: TranscriptFeed(
              detailRef: _traceRef,
              entries: widget.item.soleSubagent?.trace ?? const [],
              stickToBottom: false), // inlined trace is complete; read top-down
        ),
      );
    }

    if (_isHistory) {
      return Scaffold(
        appBar: TopBar(title: Text(title)),
        body: SafeArea(
          top: false, // AppBar insets top; bottom clears the system nav bar.
          child: FutureBuilder<Result<List<Entry>>>(
            future: _histFuture,
            builder: (context, snap) {
              final data = snap.data;
              if (data == null) {
                return const Center(child: CircularProgressIndicator());
              }
              return switch (data) {
                Ok(value: final entries) => TranscriptFeed(
                    detailRef: _traceRef,
                    entries: entries,
                    stickToBottom: false),
                Error(error: final e) =>
                  Center(child: Text('Failed to load trace: $e')),
              };
            },
          ),
        ),
      );
    }

    // Re-open on reconnect (new RpcClient ⇒ stale sub_id).
    ref.listen<ConnState>(connStateProvider, (prev, next) {
      if (next == ConnState.connected && prev != ConnState.connected) {
        _open();
      }
    });
    // Re-open when the session comes back online: a restarted node drops its
    // subscriptions while this connection stays up, and after a gateway restart
    // the session is re-listed only once its node returns.
    ref.listen<bool?>(
      sessionsProvider.select((m) => m[_sessionId]?.offline),
      (prev, next) {
        if (next == false && prev != false) _open();
      },
    );

    final st = ref.watch(transcriptProvider(_key));
    ref.listen<TranscriptState>(transcriptProvider(_key), (prev, next) {
      if (!_persists) return;
      persistTranscript(
        ref.read(transcriptDiskCacheProvider),
        prev,
        next,
        diskKey: _key,
        agentSessionId: _liveAgentSessionId,
      );
    });
    final conn = ref.watch(connStateProvider);
    final connError = ref.watch(connErrorProvider);

    return Scaffold(
      appBar: TopBar(title: Text(title)),
      body: SafeArea(
        top: false, // AppBar insets top; bottom clears the system nav bar.
        child: Column(
          children: [
            ConnectionBanner(
                state: conn,
                message: connError,
                syncing: st.syncing && st.loaded,
                transcriptError: st.error),
            Expanded(
                child: TranscriptFeed(detailRef: _traceRef, entries: st.entries)),
          ],
        ),
      ),
    );
  }
}
