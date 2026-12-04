import 'package:flutter/material.dart';

import 'theme.dart';
import 'top_bar.dart';

/// Read-only when [onTap] is null.
class PickerField extends StatelessWidget {
  const PickerField({
    super.key,
    required this.label,
    required this.value,
    this.detail,
    this.valueColor,
    this.onTap,
  });

  final String label;
  final String value;
  final String? detail;
  final Color? valueColor;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.only(bottom: 16),
    child: InkWell(
      onTap: onTap,
      child: InputDecorator(
        decoration: InputDecoration(
          labelText: label,
          suffixIcon: onTap == null ? null : const Icon(Icons.chevron_right),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(value, style: TextStyle(color: valueColor)),
            if (detail != null && detail!.isNotEmpty)
              Text(
                detail!,
                style: TextStyle(color: context.tokens.textDim, fontSize: 12),
              ),
          ],
        ),
      ),
    ),
  );
}

class Choice {
  const Choice({
    required this.value,
    required this.title,
    this.subtitle,
    this.trailing,
    this.color,
    this.enabled = true,
  });

  final String value;
  final String title;
  final String? subtitle;
  final String? trailing;
  final Color? color;
  final bool enabled;
}

/// A full-page list of choices; pops with the picked value. Shows a filter
/// over title and subtitle when [filterHint] is set; [footer] is never
/// filtered out.
class ChoiceScreen extends StatefulWidget {
  const ChoiceScreen({
    super.key,
    required this.title,
    required this.choices,
    this.selected,
    this.filterHint,
    this.footer,
  });

  final String title;
  final List<Choice> choices;
  final String? selected;
  final String? filterHint;
  final Choice? footer;

  @override
  State<ChoiceScreen> createState() => _ChoiceScreenState();
}

class _ChoiceScreenState extends State<ChoiceScreen> {
  var _filter = '';

  bool _matches(Choice c) {
    final q = _filter.trim().toLowerCase();
    if (q.isEmpty) return true;
    return c.title.toLowerCase().contains(q) ||
        (c.subtitle ?? '').toLowerCase().contains(q);
  }

  Widget _tile(Choice c) => ListTile(
    enabled: c.enabled,
    title: Text(c.title, style: TextStyle(color: c.color)),
    subtitle: c.subtitle == null ? null : Text(c.subtitle!),
    trailing: Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (c.trailing != null && c.trailing!.isNotEmpty)
          Text(
            c.trailing!,
            style: TextStyle(color: context.tokens.textDim, fontSize: 12),
          ),
        if (c.value == widget.selected)
          const Padding(
            padding: EdgeInsets.only(left: 8),
            child: Icon(Icons.check, size: 20),
          ),
      ],
    ),
    onTap: c.enabled ? () => Navigator.of(context).pop(c.value) : null,
  );

  @override
  Widget build(BuildContext context) {
    final shown = widget.choices.where(_matches).toList();
    final footer = widget.footer;
    return Scaffold(
      appBar: TopBar(title: Text(widget.title)),
      body: SafeArea(
        top: false,
        child: Column(
          children: [
            if (widget.filterHint != null)
              Padding(
                padding: const EdgeInsets.all(8),
                child: TextField(
                  key: const Key('spawn-filter'),
                  decoration: InputDecoration(
                    hintText: widget.filterHint,
                    prefixIcon: const Icon(Icons.search),
                  ),
                  onChanged: (v) => setState(() => _filter = v),
                ),
              ),
            Expanded(
              child: ListView(
                children: [
                  for (final c in shown) _tile(c),
                  if (footer != null) _tile(footer),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Pushes a [ChoiceScreen]; completes with the picked value, or null.
Future<String?> pickChoice(
  BuildContext context, {
  required String title,
  required List<Choice> choices,
  String? selected,
  String? filterHint,
  Choice? footer,
}) => Navigator.of(context).push<String>(
  MaterialPageRoute(
    builder: (_) => ChoiceScreen(
      title: title,
      choices: choices,
      selected: selected,
      filterHint: filterHint,
      footer: footer,
    ),
  ),
);
