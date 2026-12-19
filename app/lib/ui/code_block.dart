import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:re_highlight/languages/all.dart';
import 'package:re_highlight/re_highlight.dart';

import 'external_url.dart';
import 'markdown_table.dart';
import 'theme.dart';

export 'external_url.dart' show openExternalUrl;

/// A backtick fence guaranteed longer than any backtick run inside [body], so an
/// embedded ``` cannot terminate the fenced block early.
String safeFence(String body) {
  var longest = 0, run = 0;
  for (final cu in body.codeUnits) {
    if (cu == 0x60) {
      run++;
      if (run > longest) longest = run;
    } else {
      run = 0;
    }
  }
  final n = longest + 1 > 3 ? longest + 1 : 3;
  return '`' * n;
}

/// Renders markdown with syntax-highlighted code blocks. Fenced code renders
/// with `selectable: false` to avoid a forbidden nested SelectionArea. The
/// toolbar's "Copy Markdown" action copies raw source since native Copy yields
/// rendered text with the markup stripped.
Widget appMarkdown(String data) => _SelectableMarkdown(data);

// The mono face has a taller x-height and ascent than the body font: at the
// package's 0.94 the code reads larger, and its chip (1.32 em tall) fills the
// 20 px line, touching chips on the next line. Colors match the TUI.
InlineCodeStyle _inlineCode(ArgusTokens t) => InlineCodeStyle(
  fontFamily: monoFamily,
  fontSizeFactor: 0.86,
  color: t.inlineCode,
  backgroundColor: t.surfaceRaised,
  borderWidth: 0,
  padding: const EdgeInsets.symmetric(horizontal: 3),
);

class _SelectableMarkdown extends StatefulWidget {
  const _SelectableMarkdown(this.data);
  final String data;
  @override
  State<_SelectableMarkdown> createState() => _SelectableMarkdownState();
}

class _SelectableMarkdownState extends State<_SelectableMarkdown> {
  // Mutated without setState — read only when "Copy Markdown" fires.
  String? _selected;

  @override
  Widget build(BuildContext context) => SelectionArea(
        onSelectionChanged: (c) => _selected = c?.plainText,
        contextMenuBuilder: (_, state) =>
            AdaptiveTextSelectionToolbar.buttonItems(
          anchors: state.contextMenuAnchors,
          buttonItems: [
            ...state.contextMenuButtonItems,
            ContextMenuButtonItem(
              label: 'Copy Markdown',
              onPressed: () {
                final md = extractMarkdown(widget.data, _selected);
                if (md == null) {
                  _showSnack(context, "Couldn't copy markdown source");
                } else {
                  copyToClipboard(context, md);
                }
                state.hideToolbar();
                state.clearSelection();
              },
            ),
          ],
        ),
        child: Builder(
          builder: (context) => GptMarkdown(
            widget.data,
            onLinkTap: (url, title) => showLinkActions(context, url),
            tableBuilder: markdownTable,
            inlineCodeStyle: _inlineCode(context.tokens),
            codeBuilder: (context, name, code, closed) =>
                codeView(code, lang: name, selectable: false),
          ),
        ),
      );
}

/// Maps a rendered [selected] range back to the source lines it spans, returned
/// verbatim; null when it can't be anchored. The render is flattened text with
/// markup stripped, so matching is line-granular, not char-precise.
///
/// Matching is coarse: wide table selections fall back to the whole block.
/// Per-line reconstruction would tighten it, if that ever matters.
String? extractMarkdown(String source, String? selected) {
  final sel = _collapse(selected ?? '');
  if (sel.isEmpty) return null;
  final lines = source.split('\n');
  final range = _inferMarkdownRange(lines, sel);
  if (range == null) return null;
  return lines.sublist(range.$1, range.$2 + 1).join('\n');
}

final _wsRe = RegExp(r'\s+');
final _blockquoteRe = RegExp(r'^\s*(>\s?)+');
final _headingRe = RegExp(r'^\s*#{1,6}\s+');
final _listMarkerRe = RegExp(r'^\s*([-*+]|\d+[.)])\s+');
final _taskBoxRe = RegExp(r'^\s*\[[ xX]\]\s+');
final _linkRe = RegExp(r'!?\[([^\]]*)\]\([^)]*\)');
final _fenceRe = RegExp(r'^\s*(`{3,}|~{3,})');
final _inlineCodeRe = RegExp(r'`[^`]+`');
// Table separator rows, thematic breaks and setext underlines: no rendered text.
final _ruleRe = RegExp(r'^[\s|:*_=-]+$');

/// Drops all whitespace: rendered blocks join with no separator between them
/// (a paragraph's last word runs straight into the next list item), so spacing
/// can't be matched reliably.
String _collapse(String s) => s.replaceAll(_wsRe, '').toLowerCase();

/// A source [line] without its block markers (quote, heading, list item, task
/// box); empty for a rule or a table separator, which render no text. Inline
/// markers stay.
String stripMdBlockMarks(String line) {
  if (_ruleRe.hasMatch(line)) return '';
  return line
      .replaceFirst(_blockquoteRe, '')
      .replaceFirst(_headingRe, '')
      .replaceFirst(_listMarkerRe, '')
      .replaceFirst(_taskBoxRe, '');
}

/// Strips markdown markers from a source [line] so it reads like its rendered
/// text. Inline-code spans are left intact (backticks aside): their `* _ |`
/// render literally, so stripping them would break the match.
String _normalizeMdLine(String line) =>
    _normalizeInline(stripMdBlockMarks(line));

/// Strips inline markers from [s] and collapses it.
String _normalizeInline(String s) {
  final out = StringBuffer();
  var i = 0;
  for (final m in _inlineCodeRe.allMatches(s)) {
    out.write(_stripInlineMarkers(s.substring(i, m.start)));
    out.write(m[0]!.substring(1, m[0]!.length - 1));
    i = m.end;
  }
  out.write(_stripInlineMarkers(s.substring(i)));
  return _collapse(out.toString());
}

String _stripInlineMarkers(String s) => s
    .replaceAllMapped(_linkRe, (m) => m[1] ?? '')
    .replaceAll('**', '')
    .replaceAll('__', '')
    .replaceAll('~~', '')
    .replaceAll('*', '')
    .replaceAll('_', '')
    .replaceAll('`', '')
    .replaceAll('|', ' ');

/// A source span that renders as one piece of text: a markdown line, a whole
/// pipe table, or a whole fenced code block.
class _Unit {
  const _Unit(this.lo, this.hi, this.texts, {this.opaque = false});
  final int lo, hi; // inclusive source line range
  // Collapsed rendered text, one per layout it can render in (a table renders
  // as a grid or as stacked records).
  final List<String> texts;
  // Rendered text that can differ from [texts] (a code block's label), so a
  // mismatch skips the unit instead of ending the walk.
  final bool opaque;
  bool get isEmpty => texts.every((t) => t.isEmpty);
}

List<_Unit> _units(List<String> lines) {
  final fences = {for (final (lo, hi) in _fenceRanges(lines)) lo: hi};
  bool isRow(int k) => lines[k].trimLeft().startsWith('|');
  final out = <_Unit>[];
  var i = 0;
  while (i < lines.length) {
    if (fences[i] case final hi?) {
      out.add(_Unit(i, hi, [_fenceText(lines, i, hi)], opaque: true));
      i = hi + 1;
      continue;
    }
    var t = i;
    while (t < lines.length && isRow(t)) {
      t++;
    }
    if (t - i >= 2) {
      final rows = lines.sublist(i, t);
      final grid = [for (final r in rows) _normalizeMdLine(r)].join();
      final stacked = _stackedText(rows);
      out.add(_Unit(i, t - 1, [grid, ?stacked], opaque: true));
      i = t;
      continue;
    }
    out.add(_Unit(i, i, [_normalizeMdLine(lines[i])]));
    i++;
  }
  return out;
}

final _cellSepRe = RegExp(r'(?<!\\)\|');

/// The cells of a pipe table [row], untrimmed.
List<String> _cells(String row) {
  var s = row.trim();
  if (s.startsWith('|')) s = s.substring(1);
  if (s.endsWith('|') && !s.endsWith(r'\|')) s = s.substring(0, s.length - 1);
  return s.split(_cellSepRe);
}

/// The collapsed text [markdownTable] renders for a table of [rows] in its
/// stacked layout ("label: value" per non-empty cell), or null when the table
/// never stacks.
String? _stackedText(List<String> rows) {
  final header = _cells(rows.first);
  final cols = header.lastIndexWhere((c) => c.trim().isNotEmpty) + 1;
  final body = [
    for (final r in rows.skip(1))
      if (!_ruleRe.hasMatch(r)) _cells(r)
  ];
  if (cols < 2 || body.isEmpty) return null;
  final out = StringBuffer();
  for (final r in body) {
    for (var c = 0; c < cols && c < r.length; c++) {
      final v = r[c].trim();
      if (v.isEmpty) continue;
      out.write('${stackedLabel(header[c], c + 1)}:');
      out.write(_normalizeInline(v));
    }
  }
  return _collapse(out.toString());
}

/// The collapsed text [codeView] renders for the fence at [lo]..[hi]: the
/// header label, then the body verbatim (code is not markdown).
String _fenceText(List<String> lines, int lo, int hi) {
  final closed = hi > lo && _fenceRe.hasMatch(lines[hi]);
  final body = lines.sublist(lo + 1, closed ? hi : hi + 1).join('\n');
  if (body.trim().isEmpty) return _collapse(_emptyCodeMarker);
  final lang = lines[lo].replaceFirst(_fenceRe, '').trim();
  final pretty = _prettyJson(body);
  String? detected;
  if (pretty == null && _alias(lang) == null) {
    try {
      detected = _highlight.highlightAuto(body, _candidates(lang)).language;
    } catch (_) {}
  }
  final label = _codeLabel(lang, pretty != null, detected);
  return _collapse(label + (pretty ?? body));
}

/// Anchors [sel] to an inclusive source line range, or null when unmatched.
///
/// Every unit whose text ends with the start of [sel] is a candidate start.
/// From each, the walk consumes [sel] unit by unit. The candidate that consumes
/// the most wins, the earliest on a tie. Staying contiguous is what keeps it
/// from jumping to a distant duplicate line.
(int, int)? _inferMarkdownRange(List<String> lines, String sel) {
  final units = _units(lines);
  final memo = <(int, int), (int, int)>{};

  // From unit [u] at [off] chars into [sel]: the last unit the rest of [sel]
  // covers (-1 for none) and the chars of [sel] consumed by then.
  late final (int, int) Function(int, int) walk;

  // [u] is opaque and its rendered text did not match: take it whole and
  // resume where the next unit's text appears in the rest of [sel].
  (int, int) skip(int u, int off) {
    var v = u + 1;
    while (v < units.length && units[v].isEmpty) {
      v++;
    }
    if (v == units.length) return (u, sel.length);
    bool hitAt(String t, int at) {
      if (t.isEmpty) return false;
      final tail = sel.length - at;
      return sel.startsWith(t, at) ||
          (tail < t.length &&
              tail >= (t.length < 8 ? t.length : 8) &&
              t.startsWith(sel.substring(at)));
    }

    (int, int)? best;
    for (var at = off; at < sel.length; at++) {
      if (!units[v].texts.any((t) => hitAt(t, at))) continue;
      // A short line can also appear inside the skipped unit, so keep the
      // resume point that lets the walk get furthest.
      final r = walk(v, at);
      if (best == null || r.$2 > best.$2) best = r;
    }
    return best ?? (u, sel.length); // the selection ends inside [u]
  }

  walk = (u, off) {
    if (off >= sel.length || u >= units.length) return (-1, off);
    final key = (u, off);
    if (memo[key] case final r?) return r;
    final x = units[u];
    if (x.isEmpty && !x.opaque) return memo[key] = walk(u + 1, off);
    final rest = sel.substring(off);
    (int, int)? r;
    for (final t in x.texts) {
      if (t.isEmpty) continue;
      final (int, int) c;
      if (sel.startsWith(t, off)) {
        final next = walk(u + 1, off + t.length);
        c = (next.$1 < 0 ? u : next.$1, next.$2);
      } else if (t.startsWith(rest)) {
        c = (u, sel.length); // the selection ends partway through [u]
      } else {
        continue;
      }
      if (r == null || c.$2 > r.$2) r = c;
    }
    r ??= x.opaque ? skip(u, off) : (-1, off);
    return memo[key] = r;
  };

  var best = (-1, -1, -1); // (start unit, end unit, chars consumed)
  for (var i = 0; i < units.length; i++) {
    for (final t in units[i].texts) {
      if (t.isEmpty) continue;
      final p = _overlapAt(t, sel);
      if (p < 0) continue;
      final overlap = t.length - p;
      var (end, off) = (i, sel.length);
      if (overlap < sel.length) {
        final r = walk(i + 1, overlap);
        (end, off) = (r.$1 < 0 ? i : r.$1, r.$2);
      }
      // A short overlap that does not explain the whole selection is chance.
      if (off < sel.length && overlap < (sel.length < 8 ? sel.length : 8)) {
        continue;
      }
      if (off > best.$3) best = (i, end, off);
    }
  }
  if (best.$1 < 0) return null;
  return (units[best.$1].lo, units[best.$2].hi);
}

/// The first index in [t] from which [t] and [sel] agree for the length of the
/// shorter one: a suffix of [t] that starts [sel], or [sel] inside [t]. -1 when
/// none.
int _overlapAt(String t, String sel) {
  for (var p = 0; p < t.length; p++) {
    final ok = t.length - p >= sel.length
        ? t.startsWith(sel, p)
        : sel.startsWith(t.substring(p));
    if (ok) return p;
  }
  return -1;
}

/// Inclusive line ranges of fenced code blocks (``` or ~~~, 3+). An unclosed
/// fence runs to the last line.
List<(int, int)> _fenceRanges(List<String> lines) {
  final out = <(int, int)>[];
  int? open;
  for (var i = 0; i < lines.length; i++) {
    if (!_fenceRe.hasMatch(lines[i])) continue;
    if (open == null) {
      open = i;
    } else {
      out.add((open, i));
      open = null;
    }
  }
  if (open != null) out.add((open, lines.length - 1));
  return out;
}

/// Renders [body] as a standalone code block (see [codeView]).
Widget codeBlock(String body,
        {String? lang,
        bool lineNumberToggle = true,
        bool wrap = false}) =>
    codeView(body,
        lang: lang, lineNumberToggle: lineNumberToggle, wrap: wrap);

/// Renders [body] as a syntax-highlighted code block via re_highlight
/// (highlight.js grammars). JSON is pretty-printed first. A thin header carries
/// the language label plus line-number, wrap, and copy buttons.
///
/// Set [lineNumberToggle] false for content that already carries its own line
/// numbers (e.g. the Read tool's `cat -n` output). [wrap] sets the initial line
/// wrap state (still user-toggleable). [selectable] controls whether the content
/// region is wrapped in a [SelectionArea]; set to `false` when an ancestor
/// [SelectionArea] already covers this block (e.g. inside [appMarkdown]).
Widget codeView(String body,
    {String? lang,
    bool lineNumberToggle = true,
    bool wrap = false,
    bool selectable = true,
    bool lineNumbers = false,
    bool prettyJson = true}) {
  // Show the box with a dim marker so an empty block still reads as "a block that
  // was empty" rather than a missing render.
  if (body.trim().isEmpty) {
    return _EmptyCodeBlock(selectable: selectable);
  }
  return _CodeBlock(
      body: body,
      lang: lang,
      lineNumberToggle: lineNumberToggle,
      wrap: wrap,
      selectable: selectable,
      lineNumbers: lineNumbers,
      prettyJson: prettyJson);
}

const _emptyCodeMarker = '(empty)';

/// The header label of a code block. [extractMarkdown] matches it too.
String _codeLabel(String? lang, bool isJson, String? detected) =>
    (isJson ? 'json' : _alias(lang)) ?? detected ?? 'text';

class _EmptyCodeBlock extends StatelessWidget {
  const _EmptyCodeBlock({required this.selectable});
  final bool selectable;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return _container(
        Text(_emptyCodeMarker,
            style: _codeMono(t).copyWith(color: t.textDim)),
        t,
        selectable: selectable);
  }
}

class _CodeBlock extends StatefulWidget {
  const _CodeBlock(
      {required this.body,
      this.lang,
      this.lineNumberToggle = true,
      this.wrap = false,
      this.selectable = true,
      required this.lineNumbers,
      required this.prettyJson});

  final String body;
  final String? lang;
  final bool lineNumberToggle;
  final bool wrap;
  final bool selectable;
  final bool lineNumbers;
  final bool prettyJson;

  @override
  State<_CodeBlock> createState() => _CodeBlockState();
}

class _CodeBlockState extends State<_CodeBlock> {
  late bool _wrap = widget.wrap;
  late bool _lineNumbers = widget.lineNumbers;
  bool _plain = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final codeMono = _codeMono(t);
    final pretty = widget.prettyJson ? _prettyJson(widget.body) : null;
    final source = pretty ?? widget.body;
    // An unknown fence language (or any highlighter hiccup) must not break the
    // block — fall back to plain monospace.
    TextSpan span;
    String? detected;
    if (_plain) {
      span = TextSpan(text: source, style: codeMono);
    } else {
      try {
        final result = _highlight.highlightAuto(
            source, _candidates(pretty != null ? 'json' : widget.lang));
        detected = result.language;
        final renderer = TextSpanRenderer(codeMono, _codeTheme(t));
        result.render(renderer);
        span = renderer.span ?? TextSpan(text: source, style: codeMono);
      } catch (_) {
        span = TextSpan(text: source, style: codeMono);
      }
    }
    final label = _codeLabel(widget.lang, pretty != null, detected);

    // Without a gutter, the whole block is one paragraph. With one, each logical
    // line becomes its own row so its number stays aligned even when wrapped.
    final Widget content = _lineNumbers
        ? _numbered(_spanLines(span))
        : Text.rich(span, softWrap: _wrap);
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.symmetric(vertical: 4),
      decoration: BoxDecoration(
        color: t.canvas,
        borderRadius: BorderRadius.circular(t.radius),
        border: Border.all(color: t.line),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _header(label, t),
          Padding(
            padding: const EdgeInsets.all(10),
            child: widget.selectable
                ? SelectionArea(child: _scrollable(content))
                : _scrollable(content),
          ),
        ],
      ),
    );
  }

  Widget _scrollable(Widget content) => _wrap
      ? content
      : SingleChildScrollView(
          scrollDirection: Axis.horizontal, child: content);

  Widget _numbered(List<List<CodeRun>> lines) {
    final t = context.tokens;
    final gutterWidth = lines.length.toString().length * 9.0;
    final gutter = _codeMono(t).copyWith(color: t.textDim);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        for (var i = 0; i < lines.length; i++)
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              SizedBox(
                width: gutterWidth,
                child: Text('${i + 1}',
                    textAlign: TextAlign.right,
                    style: gutter),
              ),
              const SizedBox(width: 8),
              // In wrap mode the line needs a bounded width to wrap into; when
              // scrolling it must keep its intrinsic (overflowing) width.
              _wrap ? Expanded(child: _lineText(lines[i])) : _lineText(lines[i]),
            ],
          ),
      ],
    );
  }

  Widget _lineText(List<CodeRun> runs) => Text.rich(
        TextSpan(
          style: _codeMono(context.tokens),
          // A blank line still needs a glyph so its row keeps the line height.
          children: runs.isEmpty
              ? const [TextSpan(text: ' ')]
              : [for (final r in runs) TextSpan(text: r.text, style: r.style)],
        ),
        softWrap: _wrap,
      );

  Widget _header(String label, ArgusTokens t) => Container(
        padding: const EdgeInsets.only(left: 10, right: 2),
        decoration: BoxDecoration(
          border: Border(bottom: BorderSide(color: t.line)),
        ),
        child: Row(
          children: [
            Expanded(
              child: Text(label,
                  style:
                      _codeMono(t).copyWith(color: t.textDim, fontSize: 11)),
            ),
            if (widget.lineNumberToggle)
              codeBarButton(
                t,
                icon: Icons.format_list_numbered,
                active: _lineNumbers,
                tooltip:
                    _lineNumbers ? 'Hide line numbers' : 'Show line numbers',
                onTap: () => setState(() => _lineNumbers = !_lineNumbers),
              ),
            codeBarButton(
              t,
              icon: Icons.format_color_reset,
              active: _plain,
              tooltip: _plain ? 'Enable highlight' : 'Disable highlight',
              onTap: () => setState(() => _plain = !_plain),
            ),
            codeBarButton(
              t,
              icon: Icons.wrap_text,
              active: _wrap,
              tooltip: _wrap ? 'Disable wrap' : 'Wrap lines',
              onTap: () => setState(() => _wrap = !_wrap),
            ),
            codeBarButton(
              t,
              icon: Icons.copy,
              tooltip: 'Copy',
              onTap: () => copyToClipboard(context, widget.body),
            ),
          ],
        ),
      );
}

/// A styled text run within one line, from the flattened highlight tree.
class CodeRun {
  const CodeRun(this.text, this.style);
  final String text;
  final TextStyle? style;
}

/// Highlights [source] into per-line styled runs aligned to `source.split('\n')`,
/// falling back to one unstyled run per line on any highlighter error.
List<List<CodeRun>> highlightLines(String source, ArgusTokens t,
    {String? lang}) {
  List<List<CodeRun>> plain() => [
        for (final l in source.split('\n')) [if (l.isNotEmpty) CodeRun(l, null)]
      ];
  if (source.isEmpty) return const <List<CodeRun>>[];
  try {
    final result = _highlight.highlightAuto(source, _candidates(lang));
    final renderer = TextSpanRenderer(_codeMono(t), _codeTheme(t));
    result.render(renderer);
    final span = renderer.span;
    if (span == null) return plain();
    return _spanLines(span);
  } catch (_) {
    return plain();
  }
}

/// Flattens a highlighted [span] tree into per-line runs so a line-number gutter
/// can align to each logical line. Text renders before children within a span,
/// so the walk order matches on-screen order.
List<List<CodeRun>> _spanLines(InlineSpan span) {
  final lines = <List<CodeRun>>[<CodeRun>[]];
  void walk(InlineSpan s, TextStyle? inherited) {
    if (s is! TextSpan) return;
    final style = inherited == null ? s.style : inherited.merge(s.style);
    final text = s.text;
    if (text != null) {
      final parts = text.split('\n');
      for (var i = 0; i < parts.length; i++) {
        if (i > 0) lines.add(<CodeRun>[]);
        if (parts[i].isNotEmpty) lines.last.add(CodeRun(parts[i], style));
      }
    }
    for (final c in s.children ?? const <InlineSpan>[]) {
      walk(c, style);
    }
  }

  walk(span, null);
  return lines;
}

/// Compact icon button for code/diff header bars and inline copy affordances.
Widget codeBarButton(
  ArgusTokens t, {
  required IconData icon,
  required String tooltip,
  required VoidCallback onTap,
  bool active = false,
}) =>
    IconButton(
      icon: Icon(icon, size: 16),
      color: active ? t.accent : t.textDim,
      tooltip: tooltip,
      visualDensity: VisualDensity.compact,
      padding: const EdgeInsets.all(6),
      constraints: const BoxConstraints(),
      onPressed: onTap,
    );

/// Presents a bottom sheet offering to open [url] externally or copy it, so a
/// tapped link isn't launched without confirmation.
void showLinkActions(BuildContext context, String url) {
  showModalBottomSheet<void>(
    context: context,
    useRootNavigator: true,
    builder: (sheetCtx) {
      ListTile action(IconData icon, String label, VoidCallback onTap) =>
          ListTile(
            leading: Icon(icon),
            title: Text(label),
            onTap: () {
              Navigator.pop(sheetCtx);
              onTap();
            },
          );
      return SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
              child: Text(url,
                  style: TextStyle(color: sheetCtx.tokens.textDim, fontSize: 13),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis),
            ),
            action(Icons.open_in_new, 'Open link', () => openExternalUrl(url)),
            action(Icons.copy, 'Copy link', () => copyToClipboard(context, url)),
          ],
        ),
      );
    },
  );
}

/// Copies [text] to the clipboard and shows a brief confirmation snackbar when a
/// messenger is available.
void copyToClipboard(BuildContext context, String text) {
  Clipboard.setData(ClipboardData(text: text));
  _showSnack(context, 'Copied');
}

/// Shows a brief snackbar with [message] when a messenger is available.
void _showSnack(BuildContext context, String message) {
  ScaffoldMessenger.maybeOf(context)?.showSnackBar(SnackBar(
    content: Text(message),
    duration: const Duration(seconds: 1),
  ));
}

Widget _container(Widget child, ArgusTokens t, {bool selectable = true}) {
  final inner =
      SingleChildScrollView(scrollDirection: Axis.horizontal, child: child);
  return Container(
    width: double.infinity,
    margin: const EdgeInsets.symmetric(vertical: 4),
    padding: const EdgeInsets.all(10),
    decoration: BoxDecoration(
      color: t.canvas,
      borderRadius: BorderRadius.circular(t.radius),
      border: Border.all(color: t.line),
    ),
    child: selectable ? SelectionArea(child: inner) : inner,
  );
}

// Shared highlighter with all highlight.js grammars registered.
final Highlight _highlight = Highlight()
  ..registerLanguages(builtinAllLanguages);

/// Maps each highlight scope to a token, with the gruvbox-dark theme's
/// grouping of scopes by color.
// Kept per tokens object: a highlight builds the theme once per call, and the
// tokens change only with the appearance.
final _codeThemes = Expando<Map<String, TextStyle>>();
final _codeMonos = Expando<TextStyle>();

Map<String, TextStyle> _codeTheme(ArgusTokens t) =>
    _codeThemes[t] ??= _buildCodeTheme(t);

Map<String, TextStyle> _buildCodeTheme(ArgusTokens t) {
  TextStyle c(Color color) => TextStyle(color: color);
  return {
    'comment': c(t.syntaxComment),
    'tag': c(t.syntaxTag),
    'subst': c(t.textSecondary),
    'punctuation': c(t.textSecondary),
    'operator': c(t.textSecondary),
    'bullet': c(t.syntaxVariable),
    'variable': c(t.syntaxVariable),
    'template-variable': c(t.syntaxVariable),
    'selector-tag': c(t.syntaxVariable),
    'name': c(t.syntaxVariable),
    'deletion': c(t.syntaxVariable),
    'symbol': c(t.syntaxNumber),
    'number': c(t.syntaxNumber),
    'link': c(t.syntaxNumber),
    'attr': c(t.syntaxNumber),
    'variable.constant_': c(t.syntaxNumber),
    'literal': c(t.syntaxNumber),
    'title': c(t.syntaxTitle),
    'class-title': c(t.syntaxTitle),
    'title.class_': c(t.syntaxTitle),
    'strong': TextStyle(fontWeight: FontWeight.bold, color: t.syntaxTitle),
    'code': c(t.syntaxString),
    'addition': c(t.syntaxString),
    'title.class_.inherited__': c(t.syntaxString),
    'string': c(t.syntaxString),
    'built_in': c(t.syntaxBuiltIn),
    'doctag': c(t.syntaxBuiltIn),
    'quote': c(t.syntaxBuiltIn),
    'keyword.hljs-atrule': c(t.syntaxBuiltIn),
    'regexp': c(t.syntaxBuiltIn),
    'function-title': c(t.syntaxFunction),
    'attribute': c(t.syntaxFunction),
    '.ruby-property': c(t.syntaxFunction),
    'title.function_': c(t.syntaxFunction),
    'section': c(t.syntaxFunction),
    'type': c(t.syntaxKeyword),
    'template-tag': c(t.syntaxKeyword),
    '.diff-meta': c(t.syntaxKeyword),
    'keyword': c(t.syntaxKeyword),
    'emphasis': TextStyle(color: t.syntaxKeyword, fontStyle: FontStyle.italic),
    'meta': c(t.syntaxMeta),
    'meta-keyword':
        TextStyle(color: t.syntaxMeta, fontWeight: FontWeight.bold),
    'meta-string': c(t.syntaxMeta),
  };
}

TextStyle _codeMono(ArgusTokens t) =>
    _codeMonos[t] ??= codeMono.copyWith(color: t.text);

/// Candidate languages for highlightAuto. A known fence language narrows it to
/// one grammar; otherwise a small set covering the languages we see most.
List<String> _candidates(String? lang) {
  final l = _alias(lang);
  if (l != null) return [l];
  return const [
    'json',
    'dart',
    'go',
    'bash',
    'yaml',
    'javascript',
    'typescript',
    'python',
  ];
}

String? _alias(String? name) {
  final n = name?.trim().toLowerCase();
  if (n == null || n.isEmpty) return null;
  switch (n) {
    case 'sh':
    case 'shell':
    case 'console':
    case 'zsh':
      return 'bash';
    case 'js':
    case 'jsx':
    case 'mjs':
    case 'cjs':
      return 'javascript';
    case 'ts':
    case 'tsx':
      return 'typescript';
    case 'yml':
      return 'yaml';
    case 'py':
    case 'pyi':
      return 'python';
    case 'rs':
      return 'rust';
    case 'md':
    case 'markdown':
      return 'markdown';
    case 'toml':
    case 'cfg':
      return 'ini';
    case 'html':
    case 'htm':
    case 'svg':
      return 'xml';
    case 'kt':
    case 'kts':
      return 'kotlin';
    case 'h':
      return 'c';
    case 'cc':
    case 'cxx':
    case 'hpp':
    case 'hh':
      return 'cpp';
    case 'cs':
      return 'csharp';
    case 'rb':
      return 'ruby';
    case 'pl':
    case 'pm':
      return 'perl';
    case 'ex':
    case 'exs':
      return 'elixir';
    case 'erl':
      return 'erlang';
    case 'clj':
      return 'clojure';
    case 'hs':
      return 'haskell';
    case 'ml':
      return 'ocaml';
    case 'proto':
      return 'protobuf';
    case 'gql':
      return 'graphql';
    default:
      return n;
  }
}

/// Highlight grammar for a file [path], keyed on its extension (or the bare
/// filename for extensionless files like `Dockerfile`). Null when unresolved.
String? langFromPath(String? path) {
  final p = path?.trim();
  if (p == null || p.isEmpty) return null;
  final base = p.split('/').last.split('\\').last;
  final dot = base.lastIndexOf('.');
  final key = dot > 0 ? base.substring(dot + 1) : base;
  return _alias(key);
}

/// Returns [body] re-indented as JSON when it parses as a JSON object/array,
/// else null. Bare scalars are left as-is so ordinary output isn't mistaken for
/// JSON.
String? _prettyJson(String body) {
  final t = body.trim();
  if (t.isEmpty) return null;
  final first = t.codeUnitAt(0);
  if (first != 0x7B /* { */ && first != 0x5B /* [ */) return null;
  try {
    return const JsonEncoder.withIndent('  ').convert(jsonDecode(t));
  } catch (_) {
    return null;
  }
}
