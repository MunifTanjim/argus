import 'dart:convert';

import 'package:flutter/material.dart';

import '../models/entry.dart';
import 'code_block.dart';
import 'theme.dart';
import 'tool_detail_common.dart';

String _str(Object? v) => v is String ? v : '';

Widget claudeTaskCreateDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  final subject = _str(m['subject']);
  if (subject.isEmpty && (it.toolInput ?? '').isNotEmpty) {
    return toolGeneric(it, t);
  }
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
    toolHeader(subject, t),
    if (_str(m['activeForm']).isNotEmpty)
      Padding(
        padding: const EdgeInsets.only(top: 2),
        child: Text(_str(m['activeForm']),
            style: codeMono.copyWith(color: t.textDim)),
      ),
    if (_str(m['description']).isNotEmpty)
      Padding(
        padding: const EdgeInsets.only(top: 4),
        child: Text(_str(m['description']),
            style: codeMono.copyWith(color: t.text)),
      ),
  ]);
}

Widget claudeTaskUpdateDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  final taskId = _str(m['taskId']);
  final rows = <Widget>[];
  if (taskId.isNotEmpty) {
    rows.add(toolHeader('Task $taskId', t));
  }
  for (final e in m.entries) {
    if (e.key == 'taskId') continue;
    rows.add(RichText(
      text: TextSpan(style: codeMono, children: [
        TextSpan(
            text: '${e.key}: ',
            style: codeMono.copyWith(color: t.textDim)),
        TextSpan(
            text: e.value is String ? e.value as String : jsonEncode(e.value),
            style: codeMono.copyWith(color: t.text)),
      ]),
    ));
  }
  if (rows.isEmpty) return toolGeneric(it, t);
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: rows);
}

/// A Workflow call's script as JavaScript. A call by script path or saved
/// name shows that instead. Args follow as JSON.
Widget claudeWorkflowDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  final script = _str(m['script']);
  final path = _str(m['scriptPath']);
  final name = _str(m['name']);
  final args = m['args'];
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
    if (script.isNotEmpty)
      codeBlock(script, lang: 'javascript')
    else if (path.isNotEmpty)
      toolHeader(path, t)
    else if (name.isNotEmpty)
      toolHeader(name, t)
    else if ((it.toolInput ?? '').isNotEmpty)
      codeBlock(it.toolInput!, lang: 'json'),
    if (args != null) ...[
      toolLabel('Args', t),
      codeBlock(jsonEncode(args), lang: 'json'),
    ],
    if ((it.result ?? '').isNotEmpty)
      toolResult(it, codeBlock(it.result!), t),
  ]);
}

/// The `message` of a JSON result such as `{"success":true,"message":"..."}`,
/// else the result itself.
String resultMessage(String result) {
  final message = toolResultField(result, 'message');
  return message is String && message.isNotEmpty ? message : result;
}

/// [head] as a bold line, then the result. With no head it falls back to the
/// generic body, so an unknown input shape stays visible.
Widget _headed(Entry it, ArgusTokens t, String head, String result) {
  if (head.isEmpty) return toolGeneric(it, t);
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
    toolHeader(head, t),
    toolResultCode(it, t, text: result, wrap: true),
  ]);
}

Widget claudeSendMessageDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  final to = _str(m['to']), summary = _str(m['summary']);
  final message = _str(m['message']);
  if (to.isEmpty && message.isEmpty) return toolGeneric(it, t);
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
    if (to.isNotEmpty) toolHeadline('To: ', to, t),
    if (summary.isNotEmpty) toolComment(summary, t),
    if (message.isNotEmpty) ...[toolLabel('Message', t), appMarkdown(message)],
    toolResultCode(it, t, text: resultMessage(it.result ?? ''), wrap: true),
  ]);
}

Widget claudeSubagentHandbackDetail(Entry it, ArgusTokens t) {
  final message = _str(toolInput(it)['message']);
  if (message.isEmpty) return toolGeneric(it, t);
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
    appMarkdown(message),
    toolResultCode(it, t, text: resultMessage(it.result ?? ''), wrap: true),
  ]);
}

Widget claudeToolSearchDetail(Entry it, ArgusTokens t) =>
    _headed(it, t, _str(toolInput(it)['query']), it.result ?? '');

Widget claudeTaskStopDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  final id = _str(m['task_id'] ?? m['shell_id']);
  return _headed(
      it, t, id.isEmpty ? '' : 'Task $id', resultMessage(it.result ?? ''));
}

Widget claudeScheduleWakeupDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  if (m['stop'] == true) {
    return _headed(it, t, 'Stop the loop', it.result ?? '');
  }
  final delay = m['delaySeconds'];
  if (delay is! num || delay <= 0) return toolGeneric(it, t);
  final reason = _str(m['reason']), prompt = _str(m['prompt']);
  return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
    toolHeader(
        'Wake in ${delay.toInt()}s${reason.isEmpty ? '' : ': $reason'}', t),
    if (prompt.isNotEmpty) toolComment(prompt, t),
    toolResultCode(it, t, wrap: true),
  ]);
}

Widget claudeEnterWorktreeDetail(Entry it, ArgusTokens t) {
  final m = toolInput(it);
  final path = _str(m['path']);
  return _headed(
      it, t, path.isNotEmpty ? path : _str(m['name']), it.result ?? '');
}

Widget claudeExitWorktreeDetail(Entry it, ArgusTokens t) {
  final action = _str(toolInput(it)['action']);
  return _headed(
      it, t, action.isEmpty ? '' : 'Action: $action', it.result ?? '');
}

/// Only the result, for a tool with no input.
Widget resultOnlyDetail(Entry it, ArgusTokens t) {
  final result = it.result ?? '';
  if (result.isEmpty) return toolGeneric(it, t);
  return codeBlock(result, wrap: true);
}
