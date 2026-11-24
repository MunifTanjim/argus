import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/workflow_repository.dart';
import '../models/entry.dart';
import '../models/session.dart';
import '../models/workflow.dart';
import '../state/gateway.dart';
import '../state/sessions.dart';
import '../state/tool_detail.dart';
import '../transport/connection.dart';
import 'item_detail_screen.dart';
import 'subagent_trace_screen.dart';
import 'theme.dart';
import 'top_bar.dart';

const _mono = TextStyle(fontFamily: monoFamily, fontSize: 12, height: 1.3);

/// How often a live page refetches while its run is running. The session's
/// running workflows carry only counts, so they miss agent state changes, and
/// they list main-session runs only.
const workflowPollEvery = Duration(seconds: 2);

/// A Workflow run's phases and agents.
class WorkflowScreen extends ConsumerStatefulWidget {
  const WorkflowScreen({
    super.key,
    required this.parentRef,
    required this.runId,
  });

  /// The transcript that launched the run; its [ToolDetailRef.agentId] is the
  /// subagent trace it was launched from (null = the main transcript).
  final ToolDetailRef parentRef;
  final String runId;

  @override
  ConsumerState<WorkflowScreen> createState() => _WorkflowScreenState();
}

class _WorkflowScreenState extends ConsumerState<WorkflowScreen> {
  WorkflowView? _view;
  Object? _error;
  Timer? _poll;
  int _fetches = 0;

  /// Starts as [WorkflowScreen.parentRef]. Switches to a history ref when the
  /// live session ends, because the node no longer serves it live.
  late ToolDetailRef _ref = widget.parentRef;
  String? get _sessionId => _ref.sessionId;
  bool get _polls => !_ref.isHistory;

  @override
  void initState() {
    super.initState();
    _fetch();
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  Future<void> _fetch() async {
    final n = ++_fetches;
    _poll?.cancel();
    final repo = ref.read(workflowRepositoryProvider);
    final res = await repo.fetch(_ref, widget.runId);
    // A later fetch, or a closed page, supersedes this one.
    if (!mounted || n != _fetches) return;
    // The page keeps the last view; report the failed refetch over it.
    if (res case Error(error: final e) when _view != null) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(SnackBar(content: Text('workflow: $e')));
    }
    setState(() {
      switch (res) {
        case Ok(value: final v):
          _view = v;
          _error = null;
        case Error(error: final e):
          _error = e;
      }
    });
    if (res is Ok && _polls && _view!.ref.status == 'running') {
      _poll = Timer(workflowPollEvery, _fetch);
    }
  }

  /// Opens the tool detail of the Workflow call that launched the run. Its
  /// input holds the script.
  void _openScript(String toolId) => Navigator.of(context).push(
    MaterialPageRoute(
      builder: (_) => ItemDetailScreen(
        item: Entry(
          id: 'script:$toolId',
          kind: EntryKind.tool,
          toolName: 'Workflow',
          toolId: toolId,
        ),
        detailRef: _ref,
      ),
    ),
  );

  /// Rereads a run still shown running from the ended session's transcript.
  /// A run that its agent process left behind then reads stopped.
  void _sessionRemoved(Session s) {
    _poll?.cancel();
    final node = s.nodeId ?? '';
    final path = s.transcriptPath ?? '';
    if (node.isEmpty || path.isEmpty) return;
    _ref = ToolDetailRef.history(
      nodeId: node,
      transcriptPath: path,
      agentId: widget.parentRef.agentId,
      agent: s.agent,
    );
    if (_view == null || _view!.ref.status == 'running') _fetch();
  }

  /// The run's progress on the session, null once it is no longer running.
  (int, int)? _progress(Session? s) {
    for (final w in s?.workflows ?? const <RunningWorkflow>[]) {
      if (w.runId == widget.runId) return (w.done, w.total);
    }
    return null;
  }

  @override
  Widget build(BuildContext context) {
    if (!_ref.isHistory) {
      ref.listen<ConnState>(connStateProvider, (prev, next) {
        if (next == ConnState.connected && prev != ConnState.connected) {
          _fetch();
        }
      });
      ref.listen<bool?>(
        sessionsProvider.select((m) => m[_sessionId]?.offline),
        (prev, next) {
          if (next == false && prev != false) _fetch();
        },
      );
      ref.listen<Session?>(sessionsProvider.select((m) => m[_sessionId]), (
        prev,
        next,
      ) {
        if (next == null) {
          if (prev != null) _sessionRemoved(prev);
          return;
        }
        if (_progress(next) != _progress(prev)) _fetch();
      });
    }

    final v = _view;
    final name = (v?.ref.name ?? '').isNotEmpty ? v!.ref.name : 'Workflow';
    final status = v?.ref.status ?? '';
    return Scaffold(
      appBar: TopBar(
        title: Text(status.isEmpty ? name : '$name · $status'),
        actions: [
          if ((v?.ref.toolId ?? '').isNotEmpty)
            IconButton(
              icon: const Icon(Icons.code),
              tooltip: 'Script',
              onPressed: () => _openScript(v!.ref.toolId),
            ),
        ],
      ),
      body: SafeArea(
        top: false, // AppBar insets top; bottom clears the system nav bar.
        child: v != null
            ? _phases(context, v)
            : _error != null
            ? Center(child: Text('Failed to load workflow: $_error'))
            : const Center(child: CircularProgressIndicator()),
      ),
    );
  }

  Widget _phases(BuildContext context, WorkflowView v) {
    final rows = <Widget>[];
    for (var i = 0; i < v.phases.length; i++) {
      final p = v.phases[i];
      if (p.title.isNotEmpty || v.phases.length > 1) {
        rows.add(_PhaseHeader(p.title.isNotEmpty ? p.title : 'Phase ${i + 1}'));
      }
      for (final a in p.agents) {
        rows.add(
          _AgentRow(
            agent: a,
            onTap: a.hasTrace ? () => _openTrace(context, a) : null,
          ),
        );
      }
    }
    return ListView(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      children: rows,
    );
  }

  void _openTrace(BuildContext context, WorkflowAgent a) {
    Navigator.of(context).push(
      MaterialPageRoute(
        builder: (_) => SubagentTraceScreen(
          parentRef: _ref,
          item: Entry(
            id: a.id,
            kind: EntryKind.subagent,
            subagents: [
              Subagent(
                id: a.id,
                name: a.label,
                status: a.state,
                hasTrace: true,
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _PhaseHeader extends StatelessWidget {
  const _PhaseHeader(this.title);
  final String title;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.only(top: 10, bottom: 4),
    child: Row(
      children: [
        SizedBox(
          width: 16,
          child: Divider(color: context.tokens.line, height: 1),
        ),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8),
          child: Text(
            title,
            style: _mono.copyWith(color: context.tokens.textDim),
          ),
        ),
        Expanded(child: Divider(color: context.tokens.line, height: 1)),
      ],
    ),
  );
}

class _AgentRow extends StatelessWidget {
  const _AgentRow({required this.agent, this.onTap});
  final WorkflowAgent agent;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final label = agent.label.isNotEmpty ? agent.label : agent.id;
    final row = Padding(
      padding: const EdgeInsets.symmetric(vertical: 6),
      child: Row(
        children: [
          Icon(
            Icons.smart_toy_outlined,
            size: 14,
            color: context.tokens.accent,
          ),
          const SizedBox(width: 6),
          Flexible(
            child: Text(
              label,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: _mono.copyWith(
                color: context.tokens.accent,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
          if (agent.state.isNotEmpty) ...[
            const SizedBox(width: 8),
            Text(
              agent.state,
              style: _mono.copyWith(color: context.tokens.textSecondary),
            ),
          ],
          const Spacer(),
          if (onTap != null)
            Text(
              ' ›',
              style: _mono.copyWith(color: context.tokens.textDim),
            ),
        ],
      ),
    );
    return onTap == null ? row : InkWell(onTap: onTap, child: row);
  }
}
