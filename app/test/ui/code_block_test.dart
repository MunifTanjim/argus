import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:argus/ui/code_block.dart';

void main() {
  test('extractMarkdown anchors a prose line, restoring its markers', () {
    const src =
        '# Title\n\nSome **bold** and a [link](http://x).\n\nTail para.';
    expect(extractMarkdown(src, 'Some bold and a link.'),
        'Some **bold** and a [link](http://x).');
  });

  test('extractMarkdown expands a table hit to the whole table', () {
    const src = 'before\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nafter';
    // Cells serialize without pipes ("a b"), so the selection still anchors.
    expect(extractMarkdown(src, 'a b'), '| a | b |\n|---|---|\n| 1 | 2 |');
  });

  test('extractMarkdown expands a fenced-code hit to include the fences', () {
    const src = 'p\n\n```dart\nvoid main() {}\n```\n\nq';
    expect(
        extractMarkdown(src, 'void main() {}'), '```dart\nvoid main() {}\n```');
  });

  test('extractMarkdown spans multiple lines from lead to tail', () {
    const src = 'one\ntwo\nthree\nfour';
    expect(extractMarkdown(src, 'two three'), 'two\nthree');
  });

  test('extractMarkdown anchors to the first occurrence, not across duplicates',
      () {
    expect(extractMarkdown('alpha\nbeta\nalpha\ngamma', 'alpha'), 'alpha');
  });

  test('extractMarkdown expands a table data-row hit to the whole table', () {
    const src = 'before\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nafter';
    expect(extractMarkdown(src, '1 2'), '| a | b |\n|---|---|\n| 1 | 2 |');
  });

  test('extractMarkdown restores markers across every spanned line', () {
    const src = 'A **bold** word.\nAnother *italic* one.';
    expect(extractMarkdown(src, 'A bold word. Another italic one.'), src);
  });

  test('extractMarkdown keeps inline-code markers, anchoring past them', () {
    // Anchors the second line only if `|` inside inline code survives.
    const src = 'First line.\nCall `foo(a|b)` now.';
    expect(extractMarkdown(src, 'First line. Call foo(a|b) now.'), src);
  });

  test('extractMarkdown returns null when unanchorable', () {
    const src = 'hello world';
    expect(extractMarkdown(src, ''), isNull);
    expect(extractMarkdown(src, 'nothing like this at all zzz'), isNull);
    expect(extractMarkdown(src, null), isNull);
  });

  test('safeFence is at least 3 and longer than any inner run', () {
    expect(safeFence('plain text'), '```');
    expect(safeFence('has ``` fence'), '````');
    expect(safeFence('nested ```` four'), '`````');
  });

  testWidgets('codeBlock renders the body text', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('hello world', lang: 'bash'))));
    expect(find.textContaining('hello world'), findsOneWidget);
  });

  testWidgets('empty body shows an (empty) marker', (tester) async {
    await tester.pumpWidget(MaterialApp(home: Scaffold(body: codeBlock(''))));
    expect(find.text('(empty)'), findsOneWidget);
  });

  testWidgets('header shows the language label', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('echo hi', lang: 'sh'))));
    expect(find.text('bash'), findsOneWidget); // sh aliases to bash
  });

  testWidgets('copy button copies the body and shows a snackbar',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('the code', lang: 'bash'))));
    await tester.tap(find.byIcon(Icons.copy));
    await tester.pump();
    expect(find.text('Copied'), findsOneWidget);
  });

  testWidgets('wrap toggle switches horizontal scrolling on and off',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('a very long line', lang: 'bash'))));
    // Default: no wrap → the body scrolls horizontally.
    expect(find.byType(SingleChildScrollView), findsOneWidget);
    await tester.tap(find.byIcon(Icons.wrap_text));
    await tester.pump();
    expect(find.byType(SingleChildScrollView), findsNothing);
  });

  testWidgets('wrap: true starts wrapped (no horizontal scroll)',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: codeBlock('a very long line', lang: 'bash', wrap: true))));
    expect(find.byType(SingleChildScrollView), findsNothing);
    await tester.tap(find.byIcon(Icons.wrap_text)); // still toggleable
    await tester.pump();
    expect(find.byType(SingleChildScrollView), findsOneWidget);
  });

  testWidgets('highlight toggle switches to plain and back', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('final x = 1;', lang: 'dart'))));
    expect(find.byTooltip('Disable highlight'), findsOneWidget);
    await tester.tap(find.byIcon(Icons.format_color_reset));
    await tester.pump();
    expect(find.byTooltip('Enable highlight'), findsOneWidget);
    expect(find.textContaining('final x = 1;'), findsOneWidget); // text kept
  });

  testWidgets('line-number toggle shows a gutter numbered per line',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('one\ntwo\nthree', lang: 'text'))));
    expect(find.text('1'), findsNothing); // off by default
    await tester.tap(find.byIcon(Icons.format_list_numbered));
    await tester.pump();
    expect(find.text('1'), findsOneWidget);
    expect(find.text('2'), findsOneWidget);
    expect(find.text('3'), findsOneWidget);
  });

  testWidgets('lineNumberToggle: false hides the gutter button',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: codeBlock('one\ntwo', lang: 'text',
                lineNumberToggle: false))));
    expect(find.byIcon(Icons.format_list_numbered), findsNothing);
    expect(find.byIcon(Icons.wrap_text), findsOneWidget); // others remain
  });

  testWidgets('copyToClipboard shows a Copied snackbar', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: Builder(
                builder: (ctx) => TextButton(
                      onPressed: () => copyToClipboard(ctx, 'x'),
                      child: const Text('tap'),
                    )))));
    await tester.tap(find.text('tap'));
    await tester.pump();
    expect(find.text('Copied'), findsOneWidget);
  });

  testWidgets('standalone codeBlock is wrapped in a SelectionArea',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(body: codeBlock('selectable code', lang: 'bash'))));
    expect(find.byType(SelectionArea), findsOneWidget);
  });

  testWidgets('appMarkdown wraps prose in a SelectionArea', (tester) async {
    await tester.pumpWidget(
        MaterialApp(home: Scaffold(body: appMarkdown('some **prose** here'))));
    expect(find.byType(SelectionArea), findsOneWidget);
  });

  testWidgets('fenced code inside markdown does not nest a SelectionArea',
      (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: appMarkdown('intro text\n\n```bash\necho hi\n```\n'))));
    // Exactly one: the outer appMarkdown area. The nested code block must use
    // selectable:false, so it adds no SelectionArea of its own.
    expect(find.byType(SelectionArea), findsOneWidget);
  });

  testWidgets('Copy Markdown of a select-all copies the whole message',
      (tester) async {
    const md = '''# Title

Intro paragraph with **bold** and `code`.

- first item
- second item
  - nested

1. one
2. two

```dart
void main() {}
```

> quoted text

| a | b |
|---|---|
| 1 | 2 |

---

Final paragraph [link](http://x.y).''';
    // Rendered blocks join with no separator, so matching must not rely on
    // whitespace between source lines.
    expect(await _copyMarkdownOfAll(tester, md), md);
  });

  testWidgets('Copy Markdown continues past a table rendered as records',
      (tester) async {
    const md = '''Before para.

| name | description | owner | status | notes | extra | more |
|---|---|---|---|---|---|---|
| alpha component | handles the long running ingestion pipeline end to end | someone else | active and healthy | lots of text here to widen it | yet more filler text | and some more |

After para.''';
    expect(await _copyMarkdownOfAll(tester, md), md);
  });

  group('Copy Markdown of a select-all copies a code block whole', () {
    const cases = {
      'no language': '```\nplain words here\n```',
      'aliased language': '```sh\necho hi\n```',
      'empty block': '```dart\n```',
      'code with markdown markers': '```python\n# a comment\n'
          'def __init__(self, *args):\n    return a | b > c\n```',
      'json body': '```json\n{"a_b": 1}\n```',
      'table rows inside code': '```\n| not | a table |\n| x | y |\n```',
    };
    for (final MapEntry(key: name, value: block) in cases.entries) {
      testWidgets(name, (tester) async {
        final md = 'Before.\n\n$block\n\nAfter.';
        expect(await _copyMarkdownOfAll(tester, md), md);
      });
    }
  });

  testWidgets('Copy Markdown of a select-all spans two code blocks',
      (tester) async {
    const md = 'Top.\n\n```\nfirst()\n```\n\nMiddle.\n\n'
        '```js\nsecond()\n```\n\nBottom.';
    expect(await _copyMarkdownOfAll(tester, md), md);
  });

  testWidgets('Copy Markdown resumes after a table at the right line',
      (tester) async {
    // "1" also appears in a cell, so resuming at its first hit drops "zz".
    const md = 'Hi.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n1\n\nzz';
    expect(await _copyMarkdownOfAll(tester, md), md);
  });

  group('Copy Markdown of a partial selection', () {
    const md = 'Intro paragraph that is long enough here.\n\n'
        '```dart\nvoid main() {}\n```\n\nOutro para.\n\n'
        '| a | b |\n|---|---|\n| 1 | 2 |\n\nTail.';

    /// The rendered text from [from] through [to], as a drag would select.
    Future<String> slice(WidgetTester tester, String from, String to) async {
      final all = (await _renderedText(tester, md))!;
      final i = all.indexOf(from);
      final j = all.indexOf(to, i);
      expect(i, isNonNegative, reason: 'rendered: $all');
      expect(j, isNonNegative, reason: 'rendered: $all');
      return all.substring(i, j + to.length);
    }

    testWidgets('starting late in a line, across a code block',
        (tester) async {
      final sel = await slice(tester, 'that is long', 'Outro');
      expect(
          extractMarkdown(md, sel),
          'Intro paragraph that is long enough here.\n\n'
          '```dart\nvoid main() {}\n```\n\nOutro para.');
    });

    testWidgets('starting inside a code block', (tester) async {
      final sel = await slice(tester, 'main()', 'Outro para.');
      expect(extractMarkdown(md, sel),
          '```dart\nvoid main() {}\n```\n\nOutro para.');
    });

    testWidgets('ending inside a code block', (tester) async {
      final sel = await slice(tester, 'Intro', 'void');
      expect(extractMarkdown(md, sel),
          'Intro paragraph that is long enough here.\n\n'
          '```dart\nvoid main() {}\n```');
    });

    testWidgets('ending inside a table', (tester) async {
      final sel = await slice(tester, 'Outro', 'b');
      expect(extractMarkdown(md, sel),
          'Outro para.\n\n| a | b |\n|---|---|\n| 1 | 2 |');
    });
  });

  group('Copy Markdown of a selection that starts inside a table', () {
    const grid =
        '| key | value |\n|---|---|\n| apple | red |\n| pear | green |';
    const stacked = '| name | description | owner | status | notes |\n'
        '|---|---|---|---|---|\n'
        '| alpha component | handles the long running ingestion pipeline '
        'end to end | someone else | active and healthy | lots of text |\n'
        '| beta part | a **second** record with more words in it | another '
        'person | paused for now | short |';

    Future<void> check(WidgetTester tester, String table, String from,
        {required bool stacks}) async {
      final md = 'Before.\n\n$table\n\nAfter para.';
      final all = (await _renderedText(tester, md))!;
      // Stacked records render each cell as "label: value".
      expect(all.contains('owner:'), stacks, reason: 'rendered: $all');
      final i = all.indexOf(from);
      expect(i, isNonNegative, reason: 'rendered: $all');
      expect(extractMarkdown(md, all.substring(i)), '$table\n\nAfter para.');
      final j = all.indexOf('After');
      expect(extractMarkdown(md, all.substring(i, j)), table);
    }

    testWidgets('grid layout', (tester) async {
      await check(tester, grid, 'red', stacks: false);
    });

    testWidgets('stacked layout, mid-record', (tester) async {
      await check(tester, stacked, 'long running', stacks: true);
    });

    testWidgets('stacked layout, on a label', (tester) async {
      await check(tester, stacked, 'status:', stacks: true);
    });

    testWidgets('stacked layout, in the last record', (tester) async {
      await check(tester, stacked, 'second record', stacks: true);
    });
  });

  testWidgets('tapping a markdown link opens the actions sheet', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: appMarkdown('see [docs](https://argus.muniftanjim.dev)'))));
    await tester.tapOnText(find.textRange.ofSubstring('docs'));
    await tester.pumpAndSettle();

    expect(find.text('https://argus.muniftanjim.dev'), findsOneWidget);
    expect(find.text('Open link'), findsOneWidget);
    expect(find.text('Copy link'), findsOneWidget);
  });

  testWidgets('Open link in the sheet calls openExternalUrl', (tester) async {
    final tapped = <String>[];
    final original = openExternalUrl;
    openExternalUrl = (url) async => tapped.add(url);
    addTearDown(() => openExternalUrl = original);

    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: appMarkdown('see [docs](https://argus.muniftanjim.dev)'))));
    await tester.tapOnText(find.textRange.ofSubstring('docs'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Open link'));
    await tester.pumpAndSettle();

    expect(tapped, ['https://argus.muniftanjim.dev']);
  });

  testWidgets('Copy link in the sheet copies the url to the clipboard',
      (tester) async {
    final copied = <String>[];
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform, (call) async {
      if (call.method == 'Clipboard.setData') {
        copied.add((call.arguments as Map)['text'] as String);
      }
      return null;
    });
    addTearDown(() => tester.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null));

    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: appMarkdown('see [docs](https://argus.muniftanjim.dev)'))));
    await tester.tapOnText(find.textRange.ofSubstring('docs'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Copy link'));
    await tester.pumpAndSettle();

    expect(copied, ['https://argus.muniftanjim.dev']);
  });

  testWidgets('tapping a bare URL opens it like a markdown link',
      (tester) async {
    final tapped = <String>[];
    final original = openExternalUrl;
    openExternalUrl = (url) async => tapped.add(url);
    addTearDown(() => openExternalUrl = original);

    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: appMarkdown('see https://argus.muniftanjim.dev/docs.'))));
    await tester
        .tapOnText(find.textRange.ofSubstring('https://argus.muniftanjim.dev/docs'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Open link'));
    await tester.pumpAndSettle();

    expect(tapped, ['https://argus.muniftanjim.dev/docs']);
  });

  testWidgets('a URL inside inline code is not linked', (tester) async {
    await tester.pumpWidget(MaterialApp(
        home: Scaffold(
            body: appMarkdown('run `curl https://argus.muniftanjim.dev`'))));
    await tester.tapOnText(find.textRange.ofSubstring('argus.muniftanjim.dev'));
    await tester.pumpAndSettle();

    expect(find.text('Open link'), findsNothing);
  });
}

/// Renders [md] via [appMarkdown], selects everything, taps "Copy Markdown"
/// and returns what landed on the clipboard.
Future<String?> _copyMarkdownOfAll(WidgetTester tester, String md) =>
    _selectAllAndTap(tester, md, 'Copy Markdown');

/// The rendered text of [md], as native Copy of a select-all puts it on the
/// clipboard.
Future<String?> _renderedText(WidgetTester tester, String md) =>
    _selectAllAndTap(tester, md, 'Copy');

Future<String?> _selectAllAndTap(
    WidgetTester tester, String md, String action) async {
  String? clip;
  final messenger = tester.binding.defaultBinaryMessenger;
  messenger.setMockMethodCallHandler(SystemChannels.platform, (call) async {
    if (call.method == 'Clipboard.setData') {
      clip = (call.arguments as Map)['text'] as String?;
    }
    return null;
  });
  addTearDown(
      () => messenger.setMockMethodCallHandler(SystemChannels.platform, null));
  await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: SingleChildScrollView(child: appMarkdown(md)))));
  await tester.longPress(find.byType(RichText).first);
  await tester.pumpAndSettle();
  await tester.tap(find.text('Select all'));
  await tester.pumpAndSettle();
  await tester.tap(find.text(action));
  await tester.pump();
  return clip;
}
