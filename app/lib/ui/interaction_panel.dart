import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/command.dart';
import '../core/result.dart';
import '../data/session_repository.dart';
import '../models/entry.dart';
import '../models/enums.dart';
import '../models/session.dart';
import '../state/decision_options.dart';
import '../state/respond_params.dart';
import '../state/respond_view_model.dart';
import 'code_block.dart';
import 'live_screen_screen.dart';
import 'theme.dart';
import 'tool_detail.dart';
import 'tool_registry.dart';

/// The pending permission, plan or question of [session], answered inline.
class InteractionPanel extends ConsumerStatefulWidget {
  const InteractionPanel({super.key, required this.session});
  final Session session;

  @override
  ConsumerState<InteractionPanel> createState() => _InteractionPanelState();
}

class _InteractionPanelState extends ConsumerState<InteractionPanel> {
  late final RespondViewModel _vm;
  bool _denying = false;
  final _text = TextEditingController();
  List<QuestionDraft>? _drafts;

  @override
  void initState() {
    super.initState();
    _vm = RespondViewModel(ref.read(sessionRepositoryProvider));
    _vm.respond.addListener(_onCommand);
  }

  void _onCommand() {
    if (mounted) setState(() {}); // reflect running state on the buttons
  }

  List<QuestionDraft> _ensureDrafts(int n) {
    final d = _drafts;
    if (d != null && d.length == n) return d;
    return _drafts = List.generate(n, (_) => QuestionDraft());
  }

  @override
  void dispose() {
    _vm.respond.removeListener(_onCommand);
    _vm.dispose();
    _text.dispose();
    super.dispose();
  }

  String get _sid => widget.session.id;
  bool get _busy => _vm.running;

  Future<void> _respond(Map<String, dynamic> params) =>
      _finish(_vm.respond, () => _vm.respond.execute(params));

  Future<void> _finish(
    Command<void> cmd,
    Future<void> Function() exec,
  ) async {
    await exec();
    if (!mounted) return;
    switch (cmd.result) {
      case Ok():
        setState(() => _denying = false);
        _text.clear();
      case Error(:final error):
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text('Failed: $error')));
      case null:
        break;
    }
  }

  @override
  Widget build(BuildContext context) {
    final ix = widget.session.interaction;
    if (ix == null) return const SizedBox.shrink();
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: _body(ix),
      ),
    );
  }

  List<Widget> _body(Interaction ix) {
    switch (ix.kind) {
      case InteractionKind.permission:
        return _serverDecision(ix, 'permission');
      case InteractionKind.plan:
        return _serverDecision(ix, 'plan');
      case InteractionKind.idle:
        return const [];
      case InteractionKind.question:
        return _questions(ix);
      case InteractionKind.terminal:
        return _terminalDialog(ix);
      case InteractionKind.unknown:
        return [const Text('Unsupported interaction')];
    }
  }

  /// Renders a dialog the agent shows in its own terminal, which argus cannot
  /// answer: what it is, and a way to the Live Screen to answer it there.
  List<Widget> _terminalDialog(Interaction ix) {
    final t = context.tokens;
    final s = widget.session;
    return [
      Text((ix.title ?? '').isNotEmpty ? ix.title! : 'Terminal dialog',
          style: TextStyle(
              color: t.textSecondary, fontWeight: FontWeight.w700)),
      if ((ix.message ?? '').isNotEmpty) ...[
        const SizedBox(height: 8),
        Text(ix.message!),
      ],
      if (s.canOpenTerminal) ...[
        const SizedBox(height: 8),
        Align(
          alignment: Alignment.centerRight,
          child: TextButton.icon(
            icon: const Icon(Icons.terminal),
            label: const Text('Open Live Screen'),
            onPressed: () => Navigator.of(context).push(MaterialPageRoute(
                builder: (_) => LiveScreenScreen(session: s))),
          ),
        ),
      ],
    ];
  }

  /// Renders server-built decision options: one button per option, the reject
  /// choice opens a free-text field prompted by its placeholder. The client only
  /// echoes the chosen value back.
  List<Widget> _serverDecision(Interaction ix, String kind) {
    final t = context.tokens;
    final tool = ix.toolName ?? '';
    final display = toolMeta(widget.session.agent, tool)?.display ?? '';
    final toolLabel = display.isEmpty ? tool : display;
    final heading = (ix.title ?? '').isNotEmpty
        ? ix.title!
        : kind == 'plan'
            ? 'Plan review'
            : (tool.isEmpty
                ? 'Permission requested'
                : 'Permission requested · $toolLabel');

    final detail = <Widget>[
      Text(heading,
          style: TextStyle(
              color: t.textSecondary, fontWeight: FontWeight.w700)),
    ];
    if ((ix.message ?? '').isNotEmpty) {
      detail.add(const SizedBox(height: 8));
      detail.add(appMarkdown(ix.message!));
    }
    // Reuse the transcript's per-tool renderers (Bash → "$ cmd", Edit → diff, …)
    // so the prompt shows the same formatted detail as the TUI instead of raw
    // JSON. A synthetic tool item is all toolDetailBody needs.
    if ((ix.toolInput ?? '').isNotEmpty) {
      detail.add(const SizedBox(height: 8));
      detail.add(toolDetailBody(
          Entry(
            id: '',
            kind: EntryKind.tool,
            toolName: ix.toolName,
            toolInput: ix.toolInput,
          ),
          t,
          agent: widget.session.agent));
    }
    if ((ix.plan ?? '').isNotEmpty) {
      detail.add(const SizedBox(height: 8));
      detail.add(appMarkdown(ix.plan!));
    }

    final reject = ix.options.firstWhere(
      (o) => o.reject,
      orElse: () =>
          const DecisionOption(label: 'Reject', value: 'deny', reject: true),
    );

    final options = effectiveOptions(ix);

    Widget optionButton(DecisionOption o, bool primary) {
      void onTap() {
        if (o.reject) {
          setState(() => _denying = true);
        } else {
          _respond(oneTapRespond(widget.session, o));
        }
      }

      final label = Text(o.label);
      return Padding(
        padding: const EdgeInsets.only(bottom: 8),
        child: primary
            ? FilledButton(onPressed: _busy ? null : onTap, child: label)
            : OutlinedButton(onPressed: _busy ? null : onTap, child: label),
      );
    }

    return [
      _scrollBody(detail),
      const SizedBox(height: 16),
      if (!_denying)
        for (var i = 0; i < options.length; i++)
          optionButton(options[i], i == 0)
      else ...[
        TextField(
          controller: _text,
          autofocus: true,
          minLines: 1,
          maxLines: 4,
          decoration: InputDecoration(
            hintText: reject.placeholder.isNotEmpty
                ? reject.placeholder
                : 'Reason (optional)',
          ),
        ),
        const SizedBox(height: 12),
        FilledButton(
          onPressed: _busy
              ? null
              : () => _respond(
                  optionRespond(
                    sessionId: _sid,
                    kind: kind,
                    value: reject.value,
                    reason: _text.text,
                    requestId: ix.requestId,
                  ),
                ),
          child: const Text('Send'),
        ),
      ],
      if (_busy)
        const Padding(
          padding: EdgeInsets.only(top: 12),
          child: LinearProgressIndicator(),
        ),
    ];
  }

  /// Asks whether to submit with unanswered questions, as Codex does.
  Future<bool> _confirmUnanswered(int count) async {
    final noun = count == 1 ? 'question' : 'questions';
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Submit with unanswered questions?'),
        content: Text('$count unanswered $noun'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Go back'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Proceed'),
          ),
        ],
      ),
    );
    return ok ?? false;
  }

  List<Widget> _questions(Interaction ix) {
    final qs = ix.questions;
    final drafts = _ensureDrafts(qs.length);
    final canSubmit = questionRespond(
          sessionId: _sid,
          questions: qs,
          drafts: drafts,
          allowUnanswered: ix.allowUnanswered,
        ) !=
        null;
    return [
      _scrollBody([
        for (var qi = 0; qi < qs.length; qi++) ...[
          if (qi > 0) const Divider(height: 16),
          _questionCard(qs[qi], drafts[qi]),
        ],
      ]),
      const SizedBox(height: 12),
      FilledButton(
        onPressed: (_busy || !canSubmit)
            ? null
            : () async {
                final p = questionRespond(
                  sessionId: _sid,
                  questions: qs,
                  drafts: drafts,
                  allowUnanswered: ix.allowUnanswered,
                  requestId: ix.requestId,
                );
                if (p == null) return;
                final unanswered = unansweredCount(qs, drafts);
                if (ix.allowUnanswered &&
                    unanswered > 0 &&
                    !await _confirmUnanswered(unanswered)) {
                  return;
                }
                if (mounted) _respond(p);
              },
        child: const Text('Submit'),
      ),
      const SizedBox(height: 8),
      if (ix.cancelInterrupts)
        OutlinedButton(
          onPressed:
              _busy
                  ? null
                  : () => _respond(interruptRespond(
                      sessionId: _sid, requestId: ix.requestId)),
          child: const Text('Interrupt'),
        )
      else
        OutlinedButton(
          onPressed: _busy
              ? null
              : () => _respond(
                  clarifyRespond(
                      sessionId: _sid,
                      questions: qs,
                      drafts: drafts,
                      requestId: ix.requestId),
                ),
          child: const Text('Chat about this'),
        ),
      if (_busy)
        const Padding(
          padding: EdgeInsets.only(top: 12),
          child: LinearProgressIndicator(),
        ),
    ];
  }

  Widget _questionCard(QuestionSpec q, QuestionDraft d) {
    final oi = otherIndex(q);
    final rows = <Widget>[];
    if ((q.header ?? '').isNotEmpty) {
      rows.add(
        Align(
          alignment: Alignment.centerLeft,
          // An outlined label, not a Chip: a Chip paints a surface-colored
          // Material under its label, a box inside the composer box.
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
            decoration: BoxDecoration(
              border: Border.all(color: context.tokens.line),
              borderRadius: BorderRadius.circular(context.tokens.radius),
            ),
            child: Text(
              q.header!,
              style: Theme.of(context)
                  .textTheme
                  .labelLarge
                  ?.copyWith(color: context.tokens.textSecondary),
            ),
          ),
        ),
      );
    }
    if ((q.question ?? '').isNotEmpty) {
      rows.add(
        Padding(
          padding: const EdgeInsets.symmetric(vertical: 8),
          child: Text(q.question!),
        ),
      );
    }
    final labels = q.allowNotes ? [...q.options] : [...q.options, otherLabel];
    // Per-option metadata is valid only for real options; the synthetic
    // otherLabel row carries neither a description nor a preview.
    String? desc(int i) {
      if (i >= q.optionDescriptions.length) return null;
      final s = q.optionDescriptions[i];
      return s.isEmpty ? null : s;
    }

    String? preview(int i) {
      if (i >= q.optionPreviews.length) return null;
      final s = q.optionPreviews[i];
      return s.isEmpty ? null : s;
    }

    if (q.multiSelect) {
      for (var i = 0; i < labels.length; i++) {
        rows.add(
          CheckboxListTile(
            contentPadding: EdgeInsets.zero,
            controlAffinity: ListTileControlAffinity.leading,
            title: Text(labels[i]),
            subtitle: desc(i) != null ? Text(desc(i)!) : null,
            value: d.toggles.contains(i),
            onChanged: (_) => setState(() {
              d.toggles.contains(i) ? d.toggles.remove(i) : d.toggles.add(i);
            }),
          ),
        );
      }
    } else {
      rows.add(
        RadioGroup<int>(
          groupValue: d.chosen,
          onChanged: (v) => setState(() => d.chosen = v ?? -1),
          child: Column(
            children: [
              for (var i = 0; i < labels.length; i++) ...[
                RadioListTile<int>(
                  contentPadding: EdgeInsets.zero,
                  title: Text(labels[i]),
                  subtitle: desc(i) != null ? Text(desc(i)!) : null,
                  value: i,
                ),
                if (preview(i) != null)
                  Padding(
                    padding: const EdgeInsets.only(left: 16, bottom: 8),
                    child: codeBlock(preview(i)!),
                  ),
              ],
            ],
          ),
        ),
      );
    }
    // oi is -1 when the question takes notes: there is no custom row to show.
    final showCustom =
        oi >= 0 && (q.multiSelect ? d.toggles.contains(oi) : d.chosen == oi);
    if (showCustom) {
      rows.add(
        TextField(
          autofocus: true,
          decoration: const InputDecoration(labelText: 'Your answer'),
          onChanged: (v) => setState(() => d.custom = v),
        ),
      );
    }
    if (q.allowNotes) {
      if (d.noteOpen) {
        rows.add(
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: TextField(
              autofocus: true,
              decoration: InputDecoration(
                labelText: 'Note',
                suffixIcon: IconButton(
                  tooltip: 'Remove note',
                  icon: const Icon(Icons.close),
                  onPressed: () => setState(() {
                    d.note = '';
                    d.noteOpen = false;
                  }),
                ),
              ),
              onChanged: (v) => setState(() => d.note = v),
            ),
          ),
        );
      } else {
        rows.add(
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              icon: const Icon(Icons.edit_note),
              label: const Text('Add note'),
              onPressed: () => setState(() => d.noteOpen = true),
            ),
          ),
        );
      }
    }
    // On the panel itself, not in a card: the composer box around the panel
    // already frames it.
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: rows,
      ),
    );
  }
}

/// The prompt's scrolling part; the fixed parts around it set the panel's
/// minimum height.
Widget _scrollBody(List<Widget> children) => Flexible(
      child: _Scrolling(
        child: SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: children,
          ),
        ),
      ),
    );

/// A scroll area fits any height, so its minimum intrinsic height is zero and
/// the panel's is just its fixed parts.
class _Scrolling extends SingleChildRenderObjectWidget {
  const _Scrolling({required Widget super.child});

  @override
  RenderObject createRenderObject(BuildContext context) => _RenderScrolling();
}

class _RenderScrolling extends RenderProxyBox {
  @override
  double computeMinIntrinsicHeight(double width) => 0;
}
