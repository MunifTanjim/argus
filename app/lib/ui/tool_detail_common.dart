import 'dart:convert';

import 'package:flutter/material.dart';

import '../models/entry.dart';
import 'code_block.dart';
import 'theme.dart';

/// Helpers shared by the per-agent tool detail renderers.

/// The entry's tool input as a JSON object; empty when it is not one.
Map<String, dynamic> toolInput(Entry it) {
  try {
    return jsonDecode(it.toolInput ?? '') as Map<String, dynamic>;
  } catch (_) {
    return const {};
  }
}

/// A section label, such as "Result", in the error color when [error].
Widget toolLabel(String text, ArgusTokens t, {bool error = false}) => Padding(
      padding: const EdgeInsets.only(top: 8, bottom: 4),
      child: Text(text,
          style: TextStyle(
              color: error ? t.error : t.textSecondary,
              fontWeight: FontWeight.w700,
              fontSize: 13)),
    );

/// The tool result under its "Result" label, or "Error" in the error color;
/// nothing when [body] is null.
Widget toolResult(Entry it, Widget? body, ArgusTokens t) => body == null
    ? const SizedBox.shrink()
    : Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      toolLabel(it.resultIsError ? 'Error' : 'Result', t,
          error: it.resultIsError),
      body,
    ]);

/// The result as a code block under its label; nothing when it is empty.
/// [text] replaces the raw result, for example with a cleaned-up message.
Widget toolResultCode(Entry it, ArgusTokens t,
    {String? text, bool wrap = false, String? lang}) {
  final body = text ?? it.result ?? '';
  if (body.isEmpty) return const SizedBox.shrink();
  return toolResult(it, codeBlock(body, wrap: wrap, lang: lang), t);
}

/// [head], then the result under its label when there is one.
Widget toolWithResult(
        List<Widget> head, Entry it, Widget? body, ArgusTokens t) =>
    Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [...head, toolResult(it, body, t)],
    );

/// The [key] field of a JSON object result; null when absent or not JSON.
Object? toolResultField(String? result, String key) {
  if (result == null || result.isEmpty) return null;
  try {
    final m = jsonDecode(result);
    if (m is Map<String, dynamic>) return m[key];
  } catch (_) {}
  return null;
}

/// The raw tool input and result as code, for a tool with no renderer.
/// [resultText] cleans the result text before it is shown.
Widget toolGeneric(Entry it, ArgusTokens t,
        {String? resultLang, String Function(String)? resultText}) =>
    Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      if ((it.toolInput ?? '').isNotEmpty) ...[
        toolLabel('Input', t),
        codeBlock(it.toolInput!),
      ],
      if ((it.result ?? '').isNotEmpty)
        toolResult(
            it,
            codeBlock(resultText?.call(it.result!) ?? it.result!,
                lang: resultLang),
            t),
    ]);

/// The bold mono style of a tool's header line.
TextStyle toolHeaderStyle(ArgusTokens t) =>
    codeMono.copyWith(color: t.textSecondary, fontWeight: FontWeight.w700);

/// A bold mono line, such as a command or a path.
Widget toolHeader(String text, ArgusTokens t) =>
    Text(text, style: toolHeaderStyle(t));

/// A bold [lead], then [rest], then an optional dim `(dim)`.
Widget toolHeadline(String lead, String rest, ArgusTokens t, [String? dim]) =>
    RichText(
      text: TextSpan(style: codeMono, children: [
        TextSpan(text: lead, style: toolHeaderStyle(t)),
        TextSpan(text: rest, style: codeMono.copyWith(color: t.text)),
        if (dim != null)
          TextSpan(text: '  ($dim)', style: codeMono.copyWith(color: t.textDim)),
      ]),
    );

/// A dim mono `# text` line.
Widget toolComment(String text, ArgusTokens t) =>
    Text('# $text', style: codeMono.copyWith(color: t.textDim));

/// `key: value` lines with the key dim; other lines as they are.
Widget kvDump(String s, ArgusTokens t) {
  final rows = <Widget>[];
  for (final raw in s.split('\n')) {
    final line = raw.trimRight();
    if (line.trim().isEmpty) continue;
    final idx = line.indexOf(':');
    if (idx > 0) {
      rows.add(RichText(
        text: TextSpan(style: codeMono, children: [
          TextSpan(
              text: line.substring(0, idx + 1),
              style: codeMono.copyWith(color: t.textDim)),
          TextSpan(
              text: line.substring(idx + 1),
              style: codeMono.copyWith(color: t.text)),
        ]),
      ));
    } else {
      rows.add(Text(line, style: codeMono.copyWith(color: t.text)));
    }
  }
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: rows);
}
