import 'dart:math';

import 'package:flutter/material.dart';

import '../models/entry.dart';
import '../state/tool_detail.dart';
import 'code_block.dart';
import 'group_sheet.dart' show showMessageSheet;
import 'history_format.dart';
import 'item_detail_screen.dart';
import 'item_row.dart';
import 'markdown_table.dart' show stripInlineMarkdown;
import 'subagent_trace_screen.dart';
import 'text_measure.dart';
import 'theme.dart';
import 'timeline_tile.dart';
import 'tool_registry.dart';
import 'usage_format.dart';
import 'workflow_screen.dart';

const _mono = TextStyle(fontFamily: monoFamily, fontSize: 11, height: 1.3);
TextStyle _monoDim(ArgusTokens t) => _mono.copyWith(color: t.textDim);

// Matches the TUI duration format.
String _fmtDuration(int ms) {
  final secs = ms / 1000;
  if (secs >= 60) return '${secs ~/ 60}m ${secs.toInt() % 60}s';
  if (secs >= 10) return '${secs.round()}s';
  return '${secs.toStringAsFixed(1)}s';
}

/// [ts] as local "09:03:05"; [ts] itself when it does not parse.
String _clockTime(String? ts) {
  if (ts == null) return '';
  final dt = DateTime.tryParse(ts)?.toLocal();
  return dt == null ? ts : clockTime(dt, seconds: true);
}

/// Returns null when [e] has nothing deeper to show. [showItem] shows the
/// detail of a tool that may have one.
VoidCallback? drillFor(
  BuildContext context,
  Entry e,
  ToolDetailRef ref, {
  required ValueChanged<Entry> showItem,
}) {
  final wf = e.workflow;
  if (wf != null && wf.runId.isNotEmpty && !wf.remote) {
    return () => Navigator.of(context).push(
      MaterialPageRoute(
        builder: (_) => WorkflowScreen(parentRef: ref, runId: wf.runId),
      ),
    );
  }
  if (e.kind == EntryKind.tool ||
      e.kind == EntryKind.skill ||
      isAgentRefTool(e.toolName)) {
    return mayHaveDetail(e) ? () => showItem(e) : null;
  }
  final sub = e.soleSubagent;
  if (e.kind == EntryKind.subagent &&
      sub != null &&
      !sub.isTeammate &&
      (sub.hasTrace || sub.id.isNotEmpty)) {
    return () => Navigator.of(context).push(
      MaterialPageRoute(
        builder: (_) => SubagentTraceScreen(parentRef: ref, item: e),
      ),
    );
  }
  return null;
}

class EntryRow extends StatelessWidget {
  const EntryRow({
    super.key,
    required this.detailRef,
    required this.entry,
    this.expanded = false,
    this.onToggle,
    this.showModel = true,
    required this.showItem,
    this.timeline,
  });

  final ToolDetailRef detailRef;
  final Entry entry;
  final bool expanded;
  final VoidCallback? onToggle;

  /// For a turn footer: false hides a model that did not change.
  final bool showModel;

  /// See [drillFor].
  final ValueChanged<Entry> showItem;

  /// When set, a tool or thinking row is a step of a timeline. Other kinds
  /// ignore it.
  final TimelineSlot? timeline;

  @override
  Widget build(BuildContext context) {
    final e = entry;
    switch (e.kind) {
      case EntryKind.user:
        if (e.argusMessages.isNotEmpty) {
          return _ArgusCard(entry: e, expanded: expanded, onToggle: onToggle);
        }
        return _UserBand(entry: e, expanded: expanded, onToggle: onToggle);
      case EntryKind.text:
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 4),
          child: appMarkdown(e.text ?? ''),
        );
      case EntryKind.thinking:
        return _ThinkingRow(
          entry: e,
          expanded: expanded,
          onToggle: onToggle,
          timeline: timeline,
          showItem: showItem,
        );
      case EntryKind.turnEnd:
        return _TurnEndDivider(entry: e, showModel: showModel);
      case EntryKind.system:
        return _EventCard(
          title: 'System',
          entry: e,
          expanded: expanded,
          onToggle: onToggle,
          preview: e.label,
        );
      case EntryKind.shell:
        return _EventCard(
          title: 'Shell',
          entry: e,
          expanded: expanded,
          onToggle: onToggle,
          command: e.text ?? '',
        );
      case EntryKind.compact:
        return _CompactDivider(summary: e.summary);
      case EntryKind.subagent
          when e.isTeammate && !(e.soleSubagent?.idle ?? false):
        return _TeammateMessage(entry: e);
      case EntryKind.tool:
      case EntryKind.skill:
      case EntryKind.subagent:
        return ItemRow(
          item: e,
          agent: detailRef.agent,
          onTap: drillFor(context, e, detailRef, showItem: showItem),
          timeline: timeline,
        );
      case EntryKind.unknown:
        return const SizedBox.shrink();
    }
  }
}

class _UserBand extends StatelessWidget {
  const _UserBand({
    required this.entry,
    required this.expanded,
    required this.onToggle,
  });
  final Entry entry;
  final bool expanded;
  final VoidCallback? onToggle;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return _YouBand(
      key: const ValueKey('user-band'),
      icon: Icons.person,
      iconColor: t.accent,
      nameColor: t.text,
      trailing: _clockTime(entry.timestamp),
      decoration: BoxDecoration(color: t.surface),
      body: _Foldable(
        text: entry.text ?? '',
        expanded: expanded,
        onToggle: onToggle,
      ),
    );
  }
}

/// A prompt the session will receive after its turn: laid out as a user
/// message, but outlined and dim.
class QueuedPromptBand extends StatelessWidget {
  const QueuedPromptBand({super.key, required this.prompt});
  final QueuedPrompt prompt;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return _YouBand(
      key: const ValueKey('queued-band'),
      icon: Icons.schedule,
      iconColor: t.textDim,
      nameColor: t.textSecondary,
      trailing: 'Queued',
      decoration: BoxDecoration(
        border: Border.all(color: t.line),
        borderRadius: BorderRadius.circular(t.radius),
      ),
      body: Text(
        prompt.text,
        maxLines: _Foldable._maxLines,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(color: t.textSecondary, fontSize: 14),
      ),
    );
  }
}

/// The layout of a prompt from the user: a "You" header over [body].
class _YouBand extends StatelessWidget {
  const _YouBand({
    super.key,
    required this.icon,
    required this.iconColor,
    required this.nameColor,
    required this.trailing,
    required this.decoration,
    required this.body,
  });
  final IconData icon;
  final Color iconColor;
  final Color nameColor;
  final String trailing;
  final BoxDecoration decoration;
  final Widget body;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(top: 12, bottom: 4),
      child: Container(
        constraints: const BoxConstraints(minWidth: double.infinity),
        decoration: decoration,
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(icon, size: 14, color: iconColor),
                const SizedBox(width: 6),
                Text(
                  'You',
                  style: _mono.copyWith(
                    color: nameColor,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const Spacer(),
                Text(trailing, style: _monoDim(t)),
              ],
            ),
            const SizedBox(height: 4),
            body,
          ],
        ),
      ),
    );
  }
}

typedef _ArgusKind = ({String verb, Color color, bool markdown});

/// Follows the argus-ui Claude Code plugin: messages draw their body as
/// markdown, notices keep their lines (tool input) as written. The verb names
/// what the heading's sender did, as the TUI does.
_ArgusKind _argusKind(String kind, ArgusTokens t) => switch (kind) {
  'text' => (verb: 'sent a message', color: t.accent, markdown: true),
  'task' => (verb: 'sent a task', color: t.link, markdown: true),
  'reply' => (verb: 'sent a reply', color: t.accent, markdown: true),
  'interaction' => (verb: 'needs input', color: t.notice, markdown: false),
  'turn_ended' => (
    verb: 'finished its turn',
    color: t.textDim,
    markdown: false,
  ),
  'interaction_ended' => (
    verb: 'closed a prompt',
    color: t.textDim,
    markdown: false,
  ),
  _ => (verb: 'sent a $kind', color: t.textDim, markdown: false),
};

final _wordRe = RegExp(r'[\p{L}\p{N}]', unicode: true);

/// The first line of [text] that has a letter or a digit, without markdown
/// marks: the preview of a folded message. With [markdown] unset, the line is
/// the first non-blank line as written.
String _preview(String text, {bool markdown = true}) {
  final lines = text.split('\n').map((l) => l.trim());
  if (!markdown) {
    return lines.firstWhere((l) => l.isNotEmpty, orElse: () => '');
  }
  for (var l in lines) {
    if (l.startsWith('```') || l.startsWith('~~~')) continue;
    l = stripInlineMarkdown(stripMdBlockMarks(l)).trim();
    if (_wordRe.hasMatch(l)) return l;
  }
  return '';
}

// Each folded message's preview, kept per message: the feed rebuilds on every
// session update, and a message does not change.
final _previews = Expando<String>();

String _previewOf(Object key, String text, {bool markdown = true}) =>
    _previews[key] ??= _preview(text, markdown: markdown);

/// A one-line heading: [icon], then [words] cut with an ellipsis at the end,
/// then [trailing] at the right edge. The words are one text, so the trailing
/// marks stay at the edge however short the words are.
Widget _headline({
  required Widget icon,
  required List<InlineSpan> words,
  List<Widget> trailing = const [],
  TextStyle style = _mono,
}) => Row(
  children: [
    icon,
    const SizedBox(width: 6),
    Expanded(
      child: Text.rich(
        TextSpan(children: words),
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: style,
      ),
    ),
    ...trailing,
  ],
);

/// A user entry whose prompt argus delivered: one framed card per message.
/// Folded, each card is one line: who, what they did, and a preview of the
/// body. A tap on the cards opens them all.
class _ArgusCard extends StatelessWidget {
  const _ArgusCard({
    required this.entry,
    required this.expanded,
    required this.onToggle,
  });
  final Entry entry;
  final bool expanded;
  final VoidCallback? onToggle;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final msgs = entry.argusMessages;
    return Padding(
      key: const ValueKey('argus-card'),
      padding: const EdgeInsets.only(top: 12, bottom: 4),
      child: Semantics(
        button: onToggle != null,
        expanded: onToggle != null ? expanded : null,
        child: InkWell(
          onTap: onToggle,
          borderRadius: BorderRadius.circular(t.radius),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (msgs.length > 1)
                Padding(
                  padding: const EdgeInsets.only(bottom: 4),
                  child: Text(
                    'argus · ${msgs.length} messages',
                    style: _monoDim(t),
                  ),
                ),
              for (var i = 0; i < msgs.length; i++)
                _argusMessage(msgs[i], t, first: i == 0),
            ],
          ),
        ),
      ),
    );
  }

  Widget _argusMessage(ArgusMessage m, ArgusTokens t, {required bool first}) {
    final k = _argusKind(m.kind, t);
    final name = m.child ?? m.from ?? '';
    final session = m.child != null ? m.childSession : m.session;
    final preview =
        expanded ? '' : _previewOf(m, m.body, markdown: k.markdown);
    return Container(
      key: ValueKey('argus-message:${m.id}'),
      margin: const EdgeInsets.only(bottom: 6),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      constraints: const BoxConstraints(minWidth: double.infinity),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: k.color),
        borderRadius: BorderRadius.circular(t.radius),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          _headline(
            icon: Icon(
              name == 'owner' ? Icons.person : Icons.forum_outlined,
              size: 14,
              color: k.color,
            ),
            words: [
              TextSpan(
                text: name,
                style: TextStyle(color: t.text, fontWeight: FontWeight.w600),
              ),
              TextSpan(
                text: ' ${k.verb}',
                style: TextStyle(color: t.textSecondary),
              ),
              if (expanded)
                TextSpan(
                  text: [
                    if (session != null && session.isNotEmpty) session,
                    m.id,
                  ].map((w) => ' $w').join(),
                  style: TextStyle(color: t.textDim),
                )
              else if (preview.isNotEmpty)
                TextSpan(
                  text: '  ·  $preview',
                  style: TextStyle(color: t.textDim),
                ),
            ],
            trailing: [
              if (first) ...[
                const SizedBox(width: 6),
                Text(_clockTime(entry.timestamp), style: _monoDim(t)),
                if (onToggle != null) ...[
                  const SizedBox(width: 4),
                  Icon(
                    expanded ? Icons.expand_less : Icons.expand_more,
                    size: 16,
                    color: t.textDim,
                  ),
                ],
              ],
            ],
          ),
          if (expanded) ...[
            const SizedBox(height: 4),
            k.markdown
                ? appMarkdown(m.body)
                : Text(
                    m.body,
                    style: _mono.copyWith(color: t.text, fontSize: 12),
                  ),
          ],
        ],
      ),
    );
  }
}

/// [text] that folds to its first lines behind Show more / Show less when it
/// is long; drawn as markdown.
class _Foldable extends StatelessWidget {
  const _Foldable({
    required this.text,
    required this.expanded,
    required this.onToggle,
  });
  final String text;
  final bool expanded;
  final VoidCallback? onToggle;
  static const _maxLines = 10;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final lineCount = '\n'.allMatches(text).length + 1;
    final long = lineCount > _maxLines || text.length > 600;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (long && !expanded)
          Text(
            text.split('\n').take(_maxLines).join('\n'),
            maxLines: _maxLines,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(color: t.text, fontSize: 14),
          )
        else
          appMarkdown(text),
        if (long)
          GestureDetector(
            onTap: onToggle,
            child: Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(
                expanded ? 'Show less' : 'Show more',
                style: _mono.copyWith(color: t.accent),
              ),
            ),
          ),
      ],
    );
  }
}

class _ThinkingRow extends StatelessWidget {
  const _ThinkingRow({
    required this.entry,
    required this.expanded,
    required this.onToggle,
    required this.showItem,
    this.timeline,
  });
  final Entry entry;
  final bool expanded;
  final VoidCallback? onToggle;

  /// When set, the row is a timeline step: it shows the text's first line and
  /// a tap passes the entry to [showItem] instead of expanding in place.
  final TimelineSlot? timeline;
  final ValueChanged<Entry> showItem;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final text = (entry.text ?? '').trim();
    final style = activityMono.copyWith(color: t.textDim);
    final slot = timeline;
    if (slot != null) {
      final nl = text.indexOf('\n');
      final first = (nl < 0 ? text : text.substring(0, nl)).trim();
      return TimelineTile(
        slot: slot,
        onTap: text.isEmpty ? null : () => showItem(entry),
        icon: Icon(Icons.lightbulb, size: 16, color: t.textDim),
        subtitle: first.isEmpty ? null : first,
        child: Row(
          children: [
            Text('Thinking', style: style),
            if (entry.signature) Text(' 🔒', style: style),
          ],
        ),
      );
    }
    final row = Padding(
      padding: const EdgeInsets.symmetric(vertical: 3),
      child: Row(
        children: [
          Icon(Icons.lightbulb, size: 14, color: t.textDim),
          const SizedBox(width: 6),
          Text('Thinking', style: style),
          if (entry.signature) Text(' 🔒', style: style),
        ],
      ),
    );
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        if (text.isEmpty) row else InkWell(onTap: onToggle, child: row),
        if (expanded)
          Padding(
            padding: const EdgeInsets.only(left: 20, bottom: 4),
            child: Text(text, style: style),
          ),
      ],
    );
  }
}

/// An agent message: a teammate's, or a subagent's report, as one line: the
/// name, the sender's summary or "sent a message", and a preview of the body
/// when there is no summary. A tap opens the body in a sheet.
class _TeammateMessage extends StatelessWidget {
  const _TeammateMessage({required this.entry});
  final Entry entry;

  @override
  Widget build(BuildContext context) {
    final tm = entry.soleSubagent!;
    final t = context.tokens;
    final tc = readableOn(teamBrandColor(tm.color, t), t);
    final name = tm.name.isNotEmpty ? tm.name : 'teammate';
    final text = entry.text ?? '';
    final hasBody = text.trim().isNotEmpty;
    final summary = tm.summary.trim().split('\n').first.trim();
    final preview = summary.isNotEmpty ? '' : _previewOf(entry, text);
    final head = _headline(
      icon: Icon(Icons.forum_outlined, size: 14, color: tc),
      words: [
        TextSpan(
          text: name,
          style: TextStyle(color: tc, fontWeight: FontWeight.w600),
        ),
        if (hasBody) ...[
          TextSpan(
            text: ' ${summary.isNotEmpty ? summary : 'sent a message'}',
            style: TextStyle(color: t.textSecondary),
          ),
          if (preview.isNotEmpty)
            TextSpan(
              text: '  ·  $preview',
              style: TextStyle(color: t.textDim),
            ),
        ],
      ],
      // Sized like the tool rows around it. It opens a sheet, so it ends in
      // their open mark.
      style: activityMono,
      trailing: [
        if (hasBody) Text(' ›', style: activityMono.copyWith(color: t.textDim)),
      ],
    );
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: InkWell(
        onTap: hasBody
            ? () => showMessageSheet(context, title: name, body: text)
            : null,
        borderRadius: BorderRadius.circular(t.radiusSmall),
        child: head,
      ),
    );
  }
}

// Each turn footer's time and its width, kept per entry: the feed rebuilds
// on every session update, and an entry does not change. Made again on a new
// day or text scale.
final _stamps =
    Expando<({DateTime day, TextScaler scaler, String? time, double width})>();

({String? time, double width}) _stampOf(
    BuildContext context, Entry e, TextStyle style) {
  final now = DateTime.now();
  final day = DateTime(now.year, now.month, now.day);
  final scaler = MediaQuery.textScalerOf(context);
  final hit = _stamps[e];
  if (hit != null && hit.day == day && hit.scaler == scaler) {
    return (time: hit.time, width: hit.width);
  }
  final dt = DateTime.tryParse(e.timestamp ?? '')?.toLocal();
  final time = dt == null ? null : turnStamp(dt, now);
  final width = time == null
      ? 0.0
      : measureText(context, TextSpan(text: time, style: style)).width;
  _stamps[e] = (day: day, scaler: scaler, time: time, width: width);
  return (time: time, width: width);
}

class _TurnEndDivider extends StatelessWidget {
  const _TurnEndDivider({required this.entry, this.showModel = true});
  final Entry entry;

  /// False when the model is the same as the previous turn's.
  final bool showModel;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final e = entry;
    // How the turn went, all dim: the run folds above already count thinking
    // and tools, and the header shows the model and context.
    final parts = [
      if (e.interrupted) 'interrupted',
      if (showModel && (e.modelName?.isNotEmpty ?? false)) e.modelName!,
      if (e.durationMs > 0) _fmtDuration(e.durationMs),
      if (e.hasContext) fmtContextPct(e.contextPct),
    ];

    // [lead]: the short rule at each end; [gap]: space around the text.
    const lead = 16.0, gap = 8.0;
    const rule = Divider(height: 1);
    final timeStyle = _monoDim(t);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 8, horizontal: 4),
      // The stats at the left, the time at the right, a rule between that
      // fills all the rest.
      child: LayoutBuilder(
        builder: (context, c) {
          final stamp = _stampOf(context, e, timeStyle);
          final time = stamp.time;
          final timeWidth =
              time == null ? 0.0 : stamp.width + 2 * gap + lead;
          // The stats wrap rather than overflow a narrow screen, and always
          // leave some rule.
          final statsMax = c.maxWidth - lead - 2 * gap - timeWidth - lead;
          return Row(
            children: [
              const SizedBox(width: lead, child: rule),
              if (parts.isNotEmpty) ...[
                const SizedBox(width: gap),
                ConstrainedBox(
                  constraints: BoxConstraints(maxWidth: max(0, statsMax)),
                  // The no-break space keeps a separator from starting a line.
                  child: Text.rich(TextSpan(style: timeStyle, children: [
                    metaSpan([for (final p in parts) (p, t.textDim)], t,
                        sep: '\u00A0· '),
                  ])),
                ),
                const SizedBox(width: gap),
              ],
              const Expanded(child: rule),
              if (time != null) ...[
                const SizedBox(width: gap),
                Text(time, style: timeStyle),
                const SizedBox(width: gap),
                const SizedBox(width: lead, child: rule),
              ],
            ],
          );
        },
      ),
    );
  }
}

/// A system or shell event: a header that expands to its detail. [command]
/// is the shell command line; [preview] follows the timestamp (e.g. "Recap").
class _EventCard extends StatelessWidget {
  const _EventCard({
    required this.title,
    required this.entry,
    required this.expanded,
    required this.onToggle,
    this.preview,
    this.command,
  });
  final String title;
  final Entry entry;
  final bool expanded;
  final VoidCallback? onToggle;
  final String? preview;
  final String? command;
  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final c = entry;
    final err = c.isError;
    final hasDetail = c.detail != null && c.detail!.isNotEmpty;

    final header = Row(
      children: [
        Icon(
          Icons.terminal,
          size: 13,
          color: err ? t.error : t.textDim,
        ),
        const SizedBox(width: 6),
        Text(
          title,
          style: _mono.copyWith(
            color: err ? t.error : t.textSecondary,
          ),
        ),
        Text('  ·  ${_clockTime(c.timestamp)}', style: _monoDim(t)),
        if (preview != null && preview!.isNotEmpty)
          Text('  ${preview!}', style: _monoDim(t)),
      ],
    );

    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: InkWell(
        onTap: hasDetail ? onToggle : null,
        borderRadius: BorderRadius.circular(t.radius),
        child: Container(
          width: double.infinity,
          padding: const EdgeInsets.all(12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              header,
              if (command != null)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(
                    '\$ ${command!}',
                    style: _mono.copyWith(color: t.text),
                  ),
                ),
              if (hasDetail && expanded)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(c.detail!, style: _monoDim(t)),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

class _CompactDivider extends StatelessWidget {
  const _CompactDivider({required this.summary});
  final String? summary;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final text = (summary == null || summary!.isEmpty)
        ? 'Context compressed'
        : summary!;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 10, horizontal: 4),
      child: Row(
        children: [
          const Expanded(child: Divider(height: 1)),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10),
            child: Text(text, style: _monoDim(t)),
          ),
          const Expanded(child: Divider(height: 1)),
        ],
      ),
    );
  }
}
