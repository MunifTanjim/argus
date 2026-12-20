import 'package:argus/ui/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

ArgusPalette _withOverrides(ArgusPalette p, PaletteOverrides o) => ArgusPalette(
  name: p.name,
  brightness: p.brightness,
  bg0: p.bg0,
  bg1: p.bg1,
  bg2: p.bg2,
  fg0: p.fg0,
  fg1: p.fg1,
  dim: p.dim,
  red: p.red,
  orange: p.orange,
  yellow: p.yellow,
  green: p.green,
  aqua: p.aqua,
  blue: p.blue,
  purple: p.purple,
  ansi: p.ansi,
  terminalFg: p.terminalFg,
  terminalBg: p.terminalBg,
  overrides: o,
);

/// Every color token, by name.
Map<String, Color> _colors(ArgusTokens t) => {
  'canvas': t.canvas,
  'surface': t.surface,
  'surfaceRaised': t.surfaceRaised,
  'line': t.line,
  'text': t.text,
  'textSecondary': t.textSecondary,
  'textDim': t.textDim,
  'accent': t.accent,
  'onAccent': t.onAccent,
  'link': t.link,
  'notice': t.notice,
  'error': t.error,
  'errorSurface': t.errorSurface,
  'destructive': t.destructive,
  'blocked': t.blocked,
  'blockedSurface': t.blockedSurface,
  'blockedBorder': t.blockedBorder,
  'waiting': t.waiting,
  'waitingSurface': t.waitingSurface,
  'waitingBorder': t.waitingBorder,
  'working': t.working,
  'idle': t.idle,
  'dead': t.dead,
  'diffAdd': t.diffAdd,
  'diffAddSurface': t.diffAddSurface,
  'diffRemove': t.diffRemove,
  'diffRemoveSurface': t.diffRemoveSurface,
  'diffHunk': t.diffHunk,
  'terminalFg': t.terminalFg,
  'terminalBg': t.terminalBg,
  'terminalCursor': t.terminalCursor,
  'terminalSelection': t.terminalSelection,
  'keycapFill': t.keycapFill,
  'keycapBorder': t.keycapBorder,
  'keycapText': t.keycapText,
  'keycapArmed': t.keycapArmed,
  'keycapArmedText': t.keycapArmedText,
  'scrim': t.scrim,
  'success': t.success,
  'warning': t.warning,
  'alert': t.alert,
  'busy': t.busy,
  'workingBadge': t.workingBadge,
  'taskCompleted': t.taskCompleted,
  'taskInProgress': t.taskInProgress,
  'toolRead': t.toolRead,
  'toolEdit': t.toolEdit,
  'toolWrite': t.toolWrite,
  'toolShell': t.toolShell,
  'toolSearch': t.toolSearch,
  'changeAdded': t.changeAdded,
  'changeModified': t.changeModified,
  'changeDeleted': t.changeDeleted,
  'changeRenamed': t.changeRenamed,
  'changeUntracked': t.changeUntracked,
  'commitHash': t.commitHash,
  'syntaxComment': t.syntaxComment,
  'syntaxTag': t.syntaxTag,
  'syntaxKeyword': t.syntaxKeyword,
  'syntaxString': t.syntaxString,
  'syntaxNumber': t.syntaxNumber,
  'syntaxTitle': t.syntaxTitle,
  'syntaxBuiltIn': t.syntaxBuiltIn,
  'syntaxFunction': t.syntaxFunction,
  'syntaxVariable': t.syntaxVariable,
  'syntaxMeta': t.syntaxMeta,
  'inlineCode': t.inlineCode,
};

void main() {
  test('gruvbox dark tokens keep the original palette values', () {
    final t = ArgusTokens.from(gruvboxDark);
    expect(t.canvas, const Color(0xFF1d2021));
    expect(t.surface, const Color(0xFF282828));
    expect(t.surfaceRaised, const Color(0xFF3c3836));
    expect(t.line, const Color(0xFF3c3836));
    expect(t.text, const Color(0xFFebdbb2));
    expect(t.textSecondary, const Color(0xFFd5c4a1));
    expect(t.textDim, const Color(0xFF928374));
    expect(t.accent, const Color(0xFF8ec07c));
    expect(t.link, const Color(0xFF83a598));
    expect(t.notice, const Color(0xFFfabd2f));
    expect(t.error, const Color(0xFFfb4934));
    expect(t.errorSurface, const Color(0xFF3c1f1d));
    expect(t.destructive, const Color(0xFFfb4934));
    expect(t.blocked, const Color(0xFFfabd2f));
    expect(t.blockedSurface, const Color(0xFF32281d));
    expect(t.blockedBorder, const Color(0xFF7c5f1e));
    expect(t.waiting, const Color(0xFF83a598));
    expect(t.waitingSurface, const Color(0xFF1f2b2c));
    expect(t.waitingBorder, const Color(0xFF45707a));
    expect(t.working, const Color(0xFFb8bb26));
    expect(t.idle, const Color(0xFF928374));
    expect(t.dead, const Color(0xFFfb4934));
    expect(t.diffAdd, const Color(0xFFb8bb26));
    expect(t.diffAddSurface, const Color(0xFFb8bb26).withValues(alpha: 0.10));
    expect(t.diffRemove, const Color(0xFFfb4934));
    expect(
      t.diffRemoveSurface,
      const Color(0xFFfb4934).withValues(alpha: 0.10),
    );
    expect(t.diffHunk, const Color(0xFF83a598));
    expect(t.terminalFg, const Color(0xFFebdbb2));
    expect(t.terminalBg, const Color(0xFF1d2021));
    expect(t.terminalCursor, const Color(0x80ebdbb2));
    expect(t.terminalSelection, const Color(0x40ebdbb2));
    expect(t.keycapFill, t.surfaceRaised);
    expect(t.keycapBorder, t.line);
    expect(t.keycapText, t.textSecondary);
    expect(t.keycapArmed, t.accent);
    expect(t.keycapArmedText, t.canvas);
    expect(t.scrim, const Color(0x8A000000));
    expect(t.success, const Color(0xFFb8bb26));
    expect(t.warning, const Color(0xFFfabd2f));
    expect(t.alert, const Color(0xFFfe8019));
    expect(t.busy, const Color(0xFFd79921));
    expect(t.workingBadge, const Color(0xFF689d6a));
    expect(t.taskCompleted, const Color(0xFF8ec07c));
    expect(t.taskInProgress, const Color(0xFFfe8019));
    expect(t.toolRead, const Color(0xFF83a598));
    expect(t.toolEdit, const Color(0xFFfabd2f));
    expect(t.toolWrite, const Color(0xFFb8bb26));
    expect(t.toolShell, const Color(0xFFfe8019));
    expect(t.toolSearch, const Color(0xFFd3869b));
    expect(t.changeAdded, const Color(0xFFb8bb26));
    expect(t.changeModified, const Color(0xFFd79921));
    expect(t.changeDeleted, const Color(0xFFfb4934));
    expect(t.changeRenamed, const Color(0xFFd3869b));
    expect(t.changeUntracked, const Color(0xFF83a598));
    expect(t.commitHash, const Color(0xFFd79921));
    expect(t.syntaxComment, const Color(0xFF665c54));
    expect(t.syntaxTag, const Color(0xFFbdae93));
    expect(t.syntaxKeyword, const Color(0xFFd3869b));
    expect(t.syntaxString, const Color(0xFFb8bb26));
    expect(t.syntaxNumber, const Color(0xFFfe8019));
    expect(t.syntaxTitle, const Color(0xFFfabd2f));
    expect(t.syntaxBuiltIn, const Color(0xFF8ec07c));
    expect(t.syntaxFunction, const Color(0xFF83a598));
    expect(t.syntaxVariable, const Color(0xFFfb4934));
    expect(t.syntaxMeta, const Color(0xFFd65d0e));
    expect(t.ansi, hasLength(16));
    expect(t.ansi.first, const Color(0xFF282828));
    expect(t.ansi[1], const Color(0xFFcc241d));
    expect(t.ansi[2], const Color(0xFF98971a));
    expect(t.ansi[8], const Color(0xFF928374));
    expect(t.ansi[9], const Color(0xFFfb4934));
    expect(t.ansi.last, const Color(0xFFebdbb2));
    expect(t.radius, 6);
    expect(t.statusStyle, StatusStyle.stripe);
  });

  test('an override replaces only its token', () {
    const x = Color(0xFF123456);
    final base = ArgusTokens.from(
      _withOverrides(gruvboxDark, const PaletteOverrides()),
    );
    final t = ArgusTokens.from(
      _withOverrides(gruvboxDark, const PaletteOverrides(accent: x)),
    );
    expect(base.accent, isNot(x));
    expect(t.accent, x);
    expect(t.canvas, base.canvas);
    expect(t.blockedSurface, base.blockedSurface);
    expect(t.error, base.error);
  });

  test('without overrides tokens derive from the base colors', () {
    final t = ArgusTokens.from(
      _withOverrides(gruvboxDark, const PaletteOverrides()),
    );
    expect(t.canvas, gruvboxDark.bg0);
    expect(t.blocked, gruvboxDark.yellow);
    expect(t.keycapFill, t.surfaceRaised);
    expect(t.keycapArmed, t.accent);
    expect(t.blockedSurface, isNot(gruvboxDark.bg0));
  });

  // Captured from ArgusTokens.from(gruvboxLight) before the scoped override
  // keys, so a palette without overrides keeps today's values.
  const gruvboxLightColors = {
    'canvas': 0xfff9f5d7,
    'surface': 0xfffbf1c7,
    'surfaceRaised': 0xffebdbb2,
    'line': 0xffebdbb2,
    'text': 0xff3c3836,
    'textSecondary': 0xff504945,
    'textDim': 0xff928374,
    'accent': 0xff427b58,
    'onAccent': 0xfff9f5d7,
    'link': 0xff076678,
    'notice': 0xffb57614,
    'error': 0xff9d0006,
    'errorSurface': 0xffeed8be,
    'destructive': 0xff9d0006,
    'blocked': 0xffb57614,
    'blockedSurface': 0xfff2e8c3,
    'blockedBorder': 0xffdabc7f,
    'waiting': 0xff076678,
    'waitingSurface': 0xffe1e7ce,
    'waitingBorder': 0xff8cb5ac,
    'working': 0xff79740e,
    'idle': 0xff928374,
    'dead': 0xff9d0006,
    'diffAdd': 0xff79740e,
    'diffAddSurface': 0x1a79740e,
    'diffRemove': 0xff9d0006,
    'diffRemoveSurface': 0x1a9d0006,
    'diffHunk': 0xff076678,
    'terminalFg': 0xff3c3836,
    'terminalBg': 0xfff9f5d7,
    'terminalCursor': 0x803c3836,
    'terminalSelection': 0x403c3836,
    'keycapFill': 0xffebdbb2,
    'keycapBorder': 0xffebdbb2,
    'keycapText': 0xff504945,
    'keycapArmed': 0xff427b58,
    'keycapArmedText': 0xfff9f5d7,
    'scrim': 0x8a000000,
    'success': 0xff79740e,
    'warning': 0xffb57614,
    'alert': 0xffaf3a03,
    'busy': 0xffb57614,
    'workingBadge': 0xff79740e,
    'taskCompleted': 0xff427b58,
    'taskInProgress': 0xffaf3a03,
    'toolRead': 0xff076678,
    'toolEdit': 0xffb57614,
    'toolWrite': 0xff79740e,
    'toolShell': 0xffaf3a03,
    'toolSearch': 0xff8f3f71,
    'changeAdded': 0xff79740e,
    'changeModified': 0xffb57614,
    'changeDeleted': 0xff9d0006,
    'changeRenamed': 0xff8f3f71,
    'changeUntracked': 0xff076678,
    'commitHash': 0xffb57614,
    'syntaxComment': 0xff928374,
    'syntaxTag': 0xff504945,
    'syntaxKeyword': 0xff8f3f71,
    'syntaxString': 0xff79740e,
    'syntaxNumber': 0xffaf3a03,
    'syntaxTitle': 0xffb57614,
    'syntaxBuiltIn': 0xff427b58,
    'syntaxFunction': 0xff076678,
    'syntaxVariable': 0xff9d0006,
    'syntaxMeta': 0xffaf3a03,
    'inlineCode': 0xff67620c,
  };

  test('light palette tokens without overrides keep today\'s values', () {
    final got = _colors(ArgusTokens.from(gruvboxLight));
    expect(got.keys, gruvboxLightColors.keys);
    for (final e in gruvboxLightColors.entries) {
      expect(got[e.key]!.toARGB32(), e.value, reason: e.key);
    }
  });

  test('session card background defaults to the surface', () {
    final t = ArgusTokens.from(gruvboxDark);
    expect(t.sessionCardBackground, t.surface);
  });

  test('scoped overrides replace their tokens', () {
    const surface = Color(0xFF111111);
    const notice = Color(0xFF222222);
    const diffAdded = Color(0xFF333333);
    const cursor = Color(0xFF444444);
    const card = Color(0xFF555555);
    const keycap = Color(0xFF666666);
    final t = ArgusTokens.from(
      _withOverrides(
        gruvboxDark,
        const PaletteOverrides(
          surface: surface,
          notice: notice,
          diffAddSurface: diffAdded,
          terminalCursor: cursor,
          sessionCardBackground: card,
          keycapFill: keycap,
        ),
      ),
    );
    expect(t.surface, surface);
    expect(t.notice, notice);
    expect(t.diffAddSurface, diffAdded.withValues(alpha: 0.10));
    expect(t.terminalCursor, cursor.withAlpha(0x80));
    expect(t.sessionCardBackground, card);
    expect(t.keycapFill, keycap);
  });

  test('every palette override reaches its token', () {
    // Distinct colors catch a field read into the wrong token.
    Color c(int i) => Color(0xFF000000 | (i * 0x030507));
    final o = PaletteOverrides(
      canvas: c(1),
      surface: c(2),
      surfaceRaised: c(3),
      line: c(4),
      text: c(5),
      textSecondary: c(6),
      textDim: c(7),
      scrim: c(8),
      accent: c(9),
      onAccent: c(10),
      link: c(11),
      notice: c(12),
      success: c(13),
      warning: c(14),
      alert: c(15),
      error: c(16),
      errorSurface: c(17),
      destructive: c(18),
      busy: c(19),
      waiting: c(20),
      waitingSurface: c(21),
      waitingBorder: c(22),
      blocked: c(23),
      blockedSurface: c(24),
      blockedBorder: c(25),
      working: c(26),
      workingBadge: c(27),
      idle: c(28),
      dead: c(29),
      taskCompleted: c(30),
      taskInProgress: c(31),
      toolRead: c(32),
      toolEdit: c(33),
      toolWrite: c(34),
      toolShell: c(35),
      toolSearch: c(36),
      diffAdd: c(37),
      diffAddSurface: c(38),
      diffRemove: c(39),
      diffRemoveSurface: c(40),
      diffHunk: c(41),
      changeAdded: c(42),
      changeModified: c(43),
      changeDeleted: c(44),
      changeRenamed: c(45),
      changeUntracked: c(46),
      commitHash: c(47),
      syntaxComment: c(48),
      syntaxTag: c(49),
      syntaxKeyword: c(50),
      syntaxString: c(51),
      syntaxNumber: c(52),
      syntaxTitle: c(53),
      syntaxBuiltIn: c(54),
      syntaxFunction: c(55),
      syntaxVariable: c(56),
      syntaxMeta: c(57),
      inlineCode: c(58),
      keycapFill: c(59),
      keycapBorder: c(60),
      keycapText: c(61),
      keycapArmed: c(62),
      keycapArmedText: c(63),
      terminalCursor: c(64),
      terminalSelection: c(65),
      sessionCardBackground: c(66),
    );
    final t = ArgusTokens.from(_withOverrides(gruvboxDark, o));
    final got = {..._colors(t), 'sessionCardBackground': t.sessionCardBackground};
    final want = <String, Color>{
      'canvas': c(1),
      'surface': c(2),
      'surfaceRaised': c(3),
      'line': c(4),
      'text': c(5),
      'textSecondary': c(6),
      'textDim': c(7),
      'scrim': c(8),
      'accent': c(9),
      'onAccent': c(10),
      'link': c(11),
      'notice': c(12),
      'success': c(13),
      'warning': c(14),
      'alert': c(15),
      'error': c(16),
      'errorSurface': c(17),
      'destructive': c(18),
      'busy': c(19),
      'waiting': c(20),
      'waitingSurface': c(21),
      'waitingBorder': c(22),
      'blocked': c(23),
      'blockedSurface': c(24),
      'blockedBorder': c(25),
      'working': c(26),
      'workingBadge': c(27),
      'idle': c(28),
      'dead': c(29),
      'taskCompleted': c(30),
      'taskInProgress': c(31),
      'toolRead': c(32),
      'toolEdit': c(33),
      'toolWrite': c(34),
      'toolShell': c(35),
      'toolSearch': c(36),
      'diffAdd': c(37),
      'diffAddSurface': c(38),
      'diffRemove': c(39),
      'diffRemoveSurface': c(40),
      'diffHunk': c(41),
      'changeAdded': c(42),
      'changeModified': c(43),
      'changeDeleted': c(44),
      'changeRenamed': c(45),
      'changeUntracked': c(46),
      'commitHash': c(47),
      'syntaxComment': c(48),
      'syntaxTag': c(49),
      'syntaxKeyword': c(50),
      'syntaxString': c(51),
      'syntaxNumber': c(52),
      'syntaxTitle': c(53),
      'syntaxBuiltIn': c(54),
      'syntaxFunction': c(55),
      'syntaxVariable': c(56),
      'syntaxMeta': c(57),
      'inlineCode': c(58),
      'keycapFill': c(59),
      'keycapBorder': c(60),
      'keycapText': c(61),
      'keycapArmed': c(62),
      'keycapArmedText': c(63),
      'terminalCursor': c(64),
      'terminalSelection': c(65),
      'sessionCardBackground': c(66),
    };
    // Opacity keys keep the default alpha of their token.
    for (final (name, alpha) in [
      ('diffAddSurface', 0.10),
      ('diffRemoveSurface', 0.10),
    ]) {
      want[name] = want[name]!.withValues(alpha: alpha);
    }
    for (final (name, alpha) in [
      ('terminalCursor', 0x80),
      ('terminalSelection', 0x40),
      ('scrim', 0x8A),
    ]) {
      want[name] = want[name]!.withAlpha(alpha);
    }
    for (final name in want.keys) {
      expect(got[name], want[name], reason: name);
    }
  });

  test('overrides of opacity keys keep the default alpha', () {
    const x = Color(0xFF123456);
    final t = ArgusTokens.from(
      _withOverrides(
        gruvboxDark,
        const PaletteOverrides(
          diffAddSurface: x,
          diffRemoveSurface: x,
          terminalCursor: x,
          terminalSelection: x,
          scrim: x,
        ),
      ),
    );
    expect(t.diffAddSurface, x.withValues(alpha: 0.10));
    expect(t.diffRemoveSurface, x.withValues(alpha: 0.10));
    expect(t.terminalCursor, x.withAlpha(0x80));
    expect(t.terminalSelection, x.withAlpha(0x40));
    expect(t.scrim, x.withAlpha(0x8A));
  });

  test('calc keys derive from the resolved roles and overrides are used as is', () {
    const raised = Color(0xFF808080);
    final base = ArgusTokens.from(gruvboxDark);
    final t = ArgusTokens.from(
      _withOverrides(gruvboxDark, const PaletteOverrides(surfaceRaised: raised)),
    );
    expect(t.keycapFill, raised);
    expect(t.inlineCode, isNot(base.inlineCode));
    const x = Color(0xFF010203);
    final o = ArgusTokens.from(
      _withOverrides(
        gruvboxLight,
        const PaletteOverrides(
          waiting: x,
          error: x,
          onAccent: x,
          inlineCode: x,
        ),
      ),
    );
    expect(o.waiting, x);
    expect(o.error, x);
    expect(o.onAccent, x);
    expect(o.keycapArmedText, x);
    expect(o.inlineCode, x);
  });

  test('a canvas override feeds the derived colors', () {
    const canvas = Color(0xFFFFFFFF);
    final t = ArgusTokens.from(
      _withOverrides(gruvboxDark, const PaletteOverrides(canvas: canvas)),
    );
    expect(t.canvas, canvas);
    expect(t.onAccent, isNot(ArgusTokens.from(gruvboxDark).onAccent));
  });

  test('accent argument wins over every palette accent override', () {
    const x = Color(0xFF654321);
    final t = ArgusTokens.from(
      _withOverrides(
        gruvboxDark,
        const PaletteOverrides(accent: Color(0xFF111111)),
      ),
      accent: x,
    );
    expect(t.accent, x);
    expect(t.keycapArmed, x);
    expect(t.keycapArmedText, moreReadableOn(x, t.canvas, t.text));
    expect(ArgusTokens.from(gruvboxDark, accent: x).accent, x);
  });

  test('copyWith replaces only the given fields', () {
    const x = Color(0xFF123456);
    final base = ArgusTokens.fallback;
    final t = base.copyWith(error: x, radius: 2);
    expect(t.error, x);
    expect(t.radius, 2);
    expect(t.canvas, base.canvas);
    expect(t.statusStyle, base.statusStyle);
  });

  test('lerp mixes colors and switches non-color fields at half', () {
    final a = ArgusTokens.fallback;
    final b = a.copyWith(
      canvas: const Color(0xFFFFFFFF),
      statusStyle: StatusStyle.dot,
      radius: 12,
    );
    final low = a.lerp(b, 0.25);
    expect(low.canvas, Color.lerp(a.canvas, b.canvas, 0.25));
    expect(low.statusStyle, StatusStyle.stripe);
    expect(low.radius, 6);
    final high = a.lerp(b, 0.5);
    expect(high.statusStyle, StatusStyle.dot);
    expect(high.radius, 12);
  });

  test('brand colors keep today\'s hex values', () {
    final t = ArgusTokens.fallback;
    expect(agentBrandColor('claude'), const Color(0xFFfe8019));
    expect(agentBrandColor('codex'), const Color(0xFFb8bb26));
    expect(agentBrandColor('antigravity'), const Color(0xFF83a598));
    expect(agentBrandColor('opencode'), const Color(0xFFebdbb2));
    expect(agentBrandColor('pi'), const Color(0xFFb294bb));
    expect(agentBrandColor('other'), const Color(0xFF928374));
    expect(teamBrandColor('blue', t), const Color(0xFF83a598));
    expect(teamBrandColor('pink', t), const Color(0xFFf7a1b0));
    final custom = t.copyWith(accent: const Color(0xFF123456));
    expect(teamBrandColor(null, custom), custom.accent);
    expect(teamBrandColor('mauve', custom), custom.accent);
  });

  test('theme carries the tokens and keeps today\'s colors', () {
    final theme = buildArgusTheme();
    final t = theme.extension<ArgusTokens>()!;
    expect(t.canvas, ArgusTokens.fallback.canvas);
    expect(theme.scaffoldBackgroundColor, ArgusTokens.fallback.canvas);
    expect(theme.colorScheme.primary, ArgusTokens.fallback.accent);
    expect(theme.colorScheme.surface, ArgusTokens.fallback.surface);
    expect(theme.colorScheme.onSurface, ArgusTokens.fallback.text);
  });

  testWidgets('context.tokens falls back without the extension', (
    tester,
  ) async {
    late ArgusTokens got;
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) {
            got = context.tokens;
            return const SizedBox();
          },
        ),
      ),
    );
    expect(identical(got, ArgusTokens.fallback), isTrue);
  });

  group('labels on colored fills pick the more readable of canvas and text', () {
    final palettes = [
      for (final id in ArgusPaletteId.values)
        for (final b in Brightness.values) paletteFor(id, b),
    ];
    for (final p in palettes) {
      test('${p.name} ${p.brightness.name}', () {
        final t = ArgusTokens.from(p);
        for (final (fill, on) in [
          (t.accent, t.onAccent),
          (t.keycapArmed, t.keycapArmedText),
        ]) {
          final got = contrastRatio(on, fill);
          expect(got, greaterThanOrEqualTo(contrastRatio(t.canvas, fill)));
          expect(got, greaterThanOrEqualTo(contrastRatio(t.text, fill)));
        }
      });
    }
  });

  test('nord light labels use text on the accent fill', () {
    final t = ArgusTokens.from(nordLight);
    expect(t.onAccent, t.text);
  });

  testWidgets('context.tokens reads the theme extension', (tester) async {
    final custom = ArgusTokens.from(gruvboxDark, radius: 2);
    late ArgusTokens got;
    await tester.pumpWidget(
      MaterialApp(
        theme: buildArgusTheme().copyWith(extensions: [custom]),
        home: Builder(
          builder: (context) {
            got = context.tokens;
            return const SizedBox();
          },
        ),
      ),
    );
    expect(identical(got, custom), isTrue);
  });

  // The TUI ports ArgusTokens.from to Go, and these values are the ones
  // TestCuratedGruvboxDark and TestCuratedLightMarksMatchApp in
  // internal/tui/tokens_curated_test.go hold. Keep both in step.
  test('gruvbox dark tokens the TUI ports', () {
    final t = ArgusTokens.from(gruvboxDark);
    expect(t.surface, const Color(0xFF282828));
    expect(t.surfaceRaised, const Color(0xFF3c3836));
    expect(t.line, const Color(0xFF3c3836));
    expect(t.text, const Color(0xFFebdbb2));
    expect(t.textSecondary, const Color(0xFFd5c4a1));
    expect(t.textDim, const Color(0xFF928374));
    expect(t.idle, const Color(0xFF928374));
    expect(t.accent, const Color(0xFF8ec07c));
    expect(t.waiting, const Color(0xFF83a598));
    expect(t.working, const Color(0xFFb8bb26));
    expect(t.blocked, const Color(0xFFfabd2f));
    expect(t.error, const Color(0xFFfb4934));
    expect(t.link, const Color(0xFF83a598));
    expect(t.toolShell, const Color(0xFFfe8019));
    expect(t.syntaxTitle, const Color(0xFFfabd2f));
  });

  test('light marks the TUI ports', () {
    const want = {
      ArgusPaletteId.gruvbox: [0xFF076678, 0xFF79740e, 0xFFb57614, 0xFF9d0006],
      ArgusPaletteId.catppuccin: [
        0xFF1e66f5,
        0xFF3d9829,
        0xFFb97618,
        0xFFd20f39,
      ],
      ArgusPaletteId.tokyoNight: [
        0xFF2074e8,
        0xFF587539,
        0xFF8c6c3e,
        0xFFeb0b4c,
      ],
      ArgusPaletteId.nord: [0xFF5e81ac, 0xFF6d8e50, 0xFFad7d1e, 0xFFbf616a],
      ArgusPaletteId.solarized: [
        0xFF268bd2,
        0xFF7a8c00,
        0xFFa87f00,
        0xFFdc322f,
      ],
      ArgusPaletteId.kanagawa: [0xFF4d699b, 0xFF6b844b, 0xFF77713f, 0xFFc84053],
    };
    for (final MapEntry(key: id, value: w) in want.entries) {
      final t = ArgusTokens.from(paletteFor(id, Brightness.light));
      expect(t.waiting, Color(w[0]), reason: '$id waiting');
      expect(t.working, Color(w[1]), reason: '$id working');
      expect(t.blocked, Color(w[2]), reason: '$id blocked');
      expect(t.error, Color(w[3]), reason: '$id error');
    }
  });
}
