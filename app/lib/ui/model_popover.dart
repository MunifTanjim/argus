import 'package:flutter/material.dart';

import '../models/session.dart';
import 'prompt_completion.dart';
import 'theme.dart';
import 'usage_format.dart';

/// Every part of the model chip, labeled: model, effort, context, and cost.
/// A part shows only when known, by the chip's own rules (see modelLines).
class ModelPopover extends StatelessWidget {
  const ModelPopover({super.key, required this.summary});

  final Summary summary;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final s = summary;
    final style = mono.copyWith(fontSize: 11, color: t.text);
    final label = style.copyWith(color: t.textDim);

    Widget row(String name, String value, {Color? color}) => Padding(
      padding: const EdgeInsets.symmetric(vertical: 2),
      child: Row(
        children: [
          Text(name, style: label),
          const SizedBox(width: 16),
          Expanded(
            child: Text(
              value,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              textAlign: TextAlign.right,
              style: color == null ? style : style.copyWith(color: color),
            ),
          ),
        ],
      ),
    );

    final model = s.modelName ?? '';
    final effort = s.effort ?? '';
    final ctxColor = contextColor(s.contextPct, t);
    return MenuCard(
      key: const Key('model-popover'),
      child: Container(
        width: 220,
        padding: const EdgeInsets.fromLTRB(10, 6, 10, 8),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (model.isNotEmpty)
              row('model', model, color: modelColor(s.modelColor, t)),
            if (effort.isNotEmpty) row('effort', effort),
            if (s.hasContext) ...[
              row(
                'context',
                s.showsTokens
                    ? '${fmtTokens(s.tokens)} · ${fmtPct(s.contextPct)}'
                    : fmtPct(s.contextPct),
                color: ctxColor,
              ),
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: ClipRRect(
                  borderRadius: BorderRadius.circular(2),
                  child: LinearProgressIndicator(
                    value: (s.contextPct / 100).clamp(0.0, 1.0),
                    minHeight: 4,
                    color: ctxColor,
                    backgroundColor: t.line,
                  ),
                ),
              ),
            ] else if (s.tokens > 0)
              row('tokens', fmtTokens(s.tokens)),
            if (s.hasCost) row('cost', fmtCost(s.costUsd)),
          ],
        ),
      ),
    );
  }
}
