import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/foundation.dart' show listEquals;
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/image_source.dart';
import '../data/session_repository.dart';
import '../models/enums.dart';
import '../models/session.dart';
import '../state/draft_images.dart';
import '../state/grouping.dart';
import '../state/image_attach.dart';
import '../state/prompt_drafts.dart';
import '../state/respond_view_model.dart';
import 'image_pill.dart';
import 'interaction_panel.dart';
import 'model_popover.dart';
import 'prompt_completion.dart';
import 'text_measure.dart';
import 'theme.dart';
import 'usage_format.dart';
import 'voice_input_field.dart';

String interactionLabel(Interaction ix) => switch (ix.kind) {
  InteractionKind.permission =>
    (ix.toolName ?? '').isNotEmpty
        ? 'Permission: ${ix.toolName}'
        : 'Permission',
  InteractionKind.plan => 'Plan review',
  InteractionKind.question => 'Question',
  InteractionKind.idle => 'Reply',
  InteractionKind.terminal =>
    (ix.title ?? '').isNotEmpty ? ix.title! : 'Terminal dialog',
  InteractionKind.unknown => 'Respond',
};

String respondElsewhereLabel(FrontendKind f) =>
    f == FrontendKind.vscode ? 'Respond in VSCode' : 'Respond in your terminal';

/// "12s", "3m 04s", "1h 02m".
String formatElapsed(Duration d) {
  final s = d.inSeconds < 0 ? 0 : d.inSeconds;
  String two(int n) => n.toString().padLeft(2, '0');
  if (s < 60) return '${s}s';
  if (s < 3600) return '${s ~/ 60}m ${two(s % 60)}s';
  return '${s ~/ 3600}h ${two(s ~/ 60 % 60)}m';
}

/// A new prompt gets fresh panel state and opens expanded.
Object _promptKey(Interaction? ix) => ix == null
    ? 0
    : (
        ix.kind,
        ix.requestId,
        ix.toolName,
        ix.toolInput,
        ix.plan,
        ix.questions.map((q) => q.question).join('\u0000'),
      );

/// The status line's text: the pending prompt, or what the session is doing;
/// null while it waits for a prompt.
String? composerStatus(Session s, DateTime now) {
  if (s.interactionPending) return interactionLabel(s.interaction!);
  switch (s.status) {
    case SessionStatus.working:
      final since = s.statusSince;
      return since == null
          ? 'Working…'
          : 'Working… ${formatElapsed(now.difference(since))}';
    case SessionStatus.starting:
      return 'Starting…';
    default:
      return null;
  }
}

typedef ModelPart = (String, Color);

/// The model chip's lines, longest first: every part; then the usage without
/// its percentage; then without the cost, the usage, the effort, and the
/// model, in that order. The chip shows the first line that fits.
List<List<ModelPart>> modelLines(Summary? s, ArgusTokens t) {
  if (s == null) return const [[]];
  final model = (s.modelName ?? '').isNotEmpty
      ? (s.modelName!, modelColor(s.modelColor, t))
      : null;
  final effort =
      (s.effort ?? '').isNotEmpty ? (s.effort!, t.textDim) : null;
  // The usage, and the usage without its percentage.
  ModelPart? usage;
  ModelPart? short;
  if (s.hasContext) {
    final pct = fmtPct(s.contextPct);
    final color = contextColor(s.contextPct, t);
    if (s.showsTokens) {
      final tokens = fmtTokens(s.tokens);
      usage = ('$tokens ($pct)', color);
      short = (tokens, color);
    } else {
      usage = short = (pct, color);
    }
  } else if (s.tokens > 0) {
    usage = short = (fmtTokens(s.tokens), t.textDim);
  }
  final cost = s.hasCost ? (fmtCost(s.costUsd), t.textDim) : null;
  final lines = [
    [?model, ?effort, ?usage, ?cost],
    [?model, ?effort, ?short, ?cost],
    [?model, ?effort, ?short],
    [?model, ?effort],
    [?model],
    <ModelPart>[],
  ];
  // Unknown parts make some steps the same; keep each line once.
  return [
    for (final (i, l) in lines.indexed)
      if (i == 0 || !listEquals(l, lines[i - 1])) l,
  ];
}

/// The space around the composer's box, and around the resume bar that takes
/// its place in a history transcript: 8 px on every side. At the bottom, the
/// system inset (home indicator, gesture bar) replaces it when larger, so the
/// screen's SafeArea leaves the bottom to the dock.
class Dock extends StatelessWidget {
  const Dock({super.key, required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) => SafeArea(
    top: false,
    minimum: const EdgeInsets.all(8),
    child: child,
  );
}

/// The space between the composer box's edge and its text and buttons, on
/// every side.
const _boxInset = 12.0;

/// The toolbar row's padding that puts a button in a toolbarSlot at
/// _boxInset from the box's edge.
const _toolbarEdge = _boxInset - (toolbarSlot - toolbarButtonSize) / 2;

/// The text's font size before text scaling.
const _fontSize = 16.0;

/// The cursor's height before text scaling: a little taller than the letters.
const _cursorHeight = _fontSize * 1.125;
const _chipPad = 8.0;
const _chipPadV = 2.0;

// The completion menu's least distance from the top of the screen.
const _menuMargin = 8.0;

/// The completion menu while the cursor ends a word that starts with
/// [trigger]. [dismissed] hides it until the cursor leaves that word.
class _Menu {
  _Menu(this.trigger, this.query);
  final String trigger;
  String query;
  bool dismissed = false;
  int selected = 0;
  List<PromptMatch> matches = const [];
}

/// The composer box: a status strip, then the input and the toolbar, or the
/// pending prompt or a notice in their place.
class SessionComposer extends ConsumerStatefulWidget {
  const SessionComposer({
    super.key,
    required this.session,
    this.inputNotice,
    this.onSent,
  });

  final Session session;

  final VoidCallback? onSent;

  /// Shown in place of the input when argus cannot send to the session.
  final String? inputNotice;

  @override
  ConsumerState<SessionComposer> createState() => _SessionComposerState();
}

class _SessionComposerState extends ConsumerState<SessionComposer> {
  late final RespondViewModel _vm;
  late final _text = AttachTextController(
    images: () => ref.read(draftImagesProvider.notifier).of(_sid).images,
    onPillTap: _onPillTap,
  );
  late final _focus = FocusNode(onKeyEvent: _menuKey);
  final _portal = OverlayPortalController();

  /// The model details popover, opened by a tap on the chip.
  final _meta = OverlayPortalController();
  final _metaLink = LayerLink();
  final _metaGroup = Object();
  Timer? _tick;

  /// Completion items by session id, then trigger.
  final _completions = <String, Map<String, List<PromptCompletion>>>{};
  _Menu? _menu;
  int _completeSeq = 0;
  bool _collapsed = false;

  /// The panel's height cap set by dragging the status line; null until then.
  double? _panelHeight;

  final _panelKey = GlobalKey();

  _RenderPanelBox? get _panelBox =>
      _panelKey.currentContext?.findRenderObject() as _RenderPanelBox?;

  /// The height of the panel's fixed parts, as last laid out.
  double get _panelMin => _panelBox?.minHeight ?? 0;

  bool _collapses(double height) => height <= _panelMin / 2;

  String get _sid => widget.session.id;

  @override
  void initState() {
    super.initState();
    _vm = RespondViewModel(ref.read(sessionRepositoryProvider));
    _vm.sendInput.addListener(_refresh);
    _loadDraft();
    _text.addListener(_syncMenu);
    _focus.addListener(_refresh);
    _syncTick();
  }

  @override
  void didUpdateWidget(SessionComposer old) {
    super.didUpdateWidget(old);
    if (_promptKey(old.session.interaction) !=
        _promptKey(widget.session.interaction)) {
      _collapsed = false;
      _panelHeight = null;
    }
    if (old.session.id != _sid) {
      _completeSeq++;
      _menu = null;
      if (_meta.isShowing) _meta.hide();
      _loadDraft();
    }
    _syncTick();
  }

  void _refresh() {
    if (mounted) setState(() {});
  }

  /// Loads the session's draft without image markers the store no longer
  /// holds, then shows any notice left by a send that finished while away.
  void _loadDraft() {
    _reloadField();
    final sid = _sid;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted && sid == _sid) _showNotices();
    });
  }

  /// Sets the field to the stored draft without image markers the store no
  /// longer holds. The stored draft keeps them until the next edit, as a
  /// provider can't change during initState.
  void _reloadField() {
    final known = ref
        .read(draftImagesProvider.notifier)
        .of(_sid)
        .images
        .keys
        .toSet();
    final clean = stripOrphans(
      ref.read(promptDraftsProvider.notifier).get(_sid),
      known,
    );
    if (_text.text == clean) return;
    _text.value = TextEditingValue(
      text: clean,
      selection: TextSelection.collapsed(offset: clean.length),
    );
  }

  void _snack(String msg) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));

  void _showNotices() {
    final n = ref.read(draftImagesProvider.notifier).takeNotices(_sid);
    final msg = n.error != null ? 'Failed: ${n.error}' : n.warning;
    if (msg != null) _snack(msg);
  }

  ImageSendPhase? get _phase =>
      ref.read(draftImagesProvider.notifier).of(_sid).phase;

  bool _picking = false;

  Future<void> _pickImages() async {
    if (_picking) return;
    final sid = _sid;
    final List<Uint8List> picked;
    _picking = true;
    try {
      picked = await ref.read(pickImagesProvider)();
    } catch (e) {
      if (mounted) _snack("Couldn't open the photo picker: $e");
      return;
    } finally {
      _picking = false;
    }
    if (!mounted || sid != _sid || picked.isEmpty) return;
    final store = ref.read(draftImagesProvider.notifier);
    final buf = StringBuffer();
    try {
      for (final b in picked) {
        buf.write(imageChar(store.add(sid, b)));
      }
    } on StateError catch (e) {
      // The store is full; keep the images that fit.
      _snack(e.message);
    }
    final chars = buf.toString();
    if (chars.isEmpty) return;
    final v = _text.value;
    final sel = v.selection.isValid
        ? v.selection
        : TextSelection.collapsed(offset: v.text.length);
    final text = v.text.replaceRange(sel.start, sel.end, chars);
    _text.value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: sel.start + chars.length),
    );
    _onChanged(_text.text);
  }

  Future<void> _onPillTap(int n) async {
    final store = ref.read(draftImagesProvider.notifier);
    final im = store.of(_sid).images[n];
    if (im == null || _phase != null) return;
    final action = await showModalBottomSheet<String>(
      context: context,
      builder: (context) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (im.error != null)
              ListTile(
                leading: Icon(Icons.error_outline, color: context.tokens.error),
                title: Text(im.error!),
              ),
            if (im.canRetry)
              ListTile(
                leading: const Icon(Icons.refresh),
                title: const Text('Retry'),
                onTap: () => Navigator.pop(context, 'retry'),
              ),
            ListTile(
              leading: const Icon(Icons.delete_outline),
              title: const Text('Remove'),
              onTap: () => Navigator.pop(context, 'remove'),
            ),
          ],
        ),
      ),
    );
    if (!mounted) return;
    if (action == 'retry') {
      store.retry(_sid, n);
    } else if (action == 'remove') {
      store.remove(_sid, n);
      final v = _text.value;
      final ch = imageChar(n);
      final at = v.selection.isValid ? v.selection.baseOffset : v.text.length;
      final before = ch.allMatches(v.text.substring(0, at)).length;
      final text = v.text.replaceAll(ch, '');
      _text.value = TextEditingValue(
        text: text,
        selection: TextSelection.collapsed(offset: at - before),
      );
      _onChanged(text);
    }
  }

  void _syncTick() {
    final working = widget.session.status == SessionStatus.working;
    if (working && _tick == null) {
      _tick = Timer.periodic(const Duration(seconds: 1), (_) => _refresh());
    } else if (!working) {
      _tick?.cancel();
      _tick = null;
    }
  }

  @override
  void dispose() {
    _tick?.cancel();
    _vm.sendInput.removeListener(_refresh);
    _vm.dispose();
    _text.dispose();
    _focus.dispose();
    super.dispose();
  }

  bool get _canSend =>
      widget.session.canPrompt &&
      !_vm.running &&
      _phase == null &&
      _text.text.trim().isNotEmpty;

  Future<void> _send() async {
    if (!_canSend) return;
    final t = _text.text.trim();
    _completions.remove(_sid);
    _completeSeq++;
    _menu = null;
    final store = ref.read(draftImagesProvider.notifier);
    if (usedImages(t, store.of(_sid).images.keys.toSet()).isNotEmpty) {
      return _sendWithImages(t);
    }
    // Markers of images the draft no longer holds (undo, paste) never go out.
    final clean = buildWireText(t, const []).trim();
    if (clean.isEmpty) return;
    await _vm.sendInput.execute((sessionId: _sid, text: clean));
    if (!mounted) return;
    switch (_vm.sendInput.result) {
      case Ok():
        widget.onSent?.call();
        if (_text.text.trim() == t) {
          _text.clear();
          ref.read(promptDraftsProvider.notifier).clear(_sid);
          // Images whose pills were deleted go with the sent draft.
          ref.read(draftImagesProvider.notifier).dropImages(_sid);
        }
      case Error(:final error):
        _snack('Failed: $error');
      case null:
        break;
    }
  }

  /// Sends through the draft image store, which finishes the send even if
  /// this composer goes away. The end of a send, seen by whichever composer
  /// shows the session then, reloads the field and shows the result (see
  /// [_afterImageSend]); only a send refused before it started is shown here.
  Future<void> _sendWithImages(String t) async {
    final sid = _sid;
    final r = await ref.read(draftImagesProvider.notifier).send(sid, t);
    if (!mounted || sid != _sid) return;
    switch (r) {
      case Ok():
        widget.onSent?.call();
      case Error(error: final ImageSendRefused e):
        _snack('Failed: $e');
      case Error():
        break;
    }
  }

  /// A send with images ended: the store cleared the draft or kept it, so the
  /// field reloads from it, and its result shows.
  void _afterImageSend() {
    if (!mounted) return;
    _reloadField();
    _showNotices();
  }

  void _onChanged(String v) {
    ref.read(promptDraftsProvider.notifier).set(_sid, v);
    setState(() {});
  }

  String? get _before {
    final at = _text.selection.baseOffset;
    return at < 0 || at > _text.text.length
        ? null
        : _text.text.substring(0, at);
  }

  List<PromptMatch> get _matches {
    final m = _menu;
    if (m == null || m.dismissed || !_focus.hasFocus) return const [];
    return m.matches;
  }

  List<PromptMatch> _matchFor(String trigger, String query) =>
      matchCompletions(_completions[_sid]?[trigger] ?? const [], query);

  // Entering a trigger word with no cached items asks the agent for them; a
  // later fetch supersedes it.
  void _syncMenu() {
    final before = _before;
    final q = before == null
        ? null
        : completionQuery(promptTriggers(widget.session.agent), before);
    final m = _menu;
    if (q == null) {
      if (m != null) setState(() => _menu = null);
      return;
    }
    if (m != null && m.trigger == q.trigger) {
      if (m.query != q.query) {
        setState(
          () => m
            ..query = q.query
            ..selected = 0
            ..matches = _matchFor(q.trigger, q.query),
        );
      }
      return;
    }
    setState(
      () =>
          _menu = _Menu(q.trigger, q.query)
            ..matches = _matchFor(q.trigger, q.query),
    );
    if (_completions[_sid]?.containsKey(q.trigger) ?? false) return;
    final seq = ++_completeSeq;
    ref.read(sessionRepositoryProvider).completePrompt(_sid, q.trigger).then((
      r,
    ) {
      if (!mounted || seq != _completeSeq) return;
      if (r case Ok(:final value) when value.isNotEmpty) {
        setState(() {
          (_completions[_sid] ??= {})[q.trigger] = value;
          final m = _menu;
          if (m != null && m.trigger == q.trigger) {
            m.matches = _matchFor(m.trigger, m.query);
          }
        });
      }
    });
  }

  // Keeps the text after the cursor and leaves the cursor after the name.
  void _select(PromptCompletion item) {
    final m = _menu;
    final before = _before;
    if (m == null || before == null) return;
    final after = _text.text.substring(before.length);
    final head = applyCompletion(before, m.trigger, m.query, item.name);
    _menu = null;
    _text.value = TextEditingValue(
      text: head + after,
      selection: TextSelection.collapsed(offset: head.length),
    );
    _onChanged(_text.text);
  }

  KeyEventResult _menuKey(FocusNode _, KeyEvent e) {
    final items = _matches;
    if (items.isEmpty || e is KeyUpEvent) return KeyEventResult.ignored;
    final m = _menu!;
    final n = items.length;
    final ctrl = HardwareKeyboard.instance.isControlPressed;
    final k = e.logicalKey;
    if (k == LogicalKeyboardKey.arrowDown ||
        ctrl && k == LogicalKeyboardKey.keyN) {
      setState(() => m.selected = (m.selected + 1) % n);
    } else if (k == LogicalKeyboardKey.arrowUp ||
        ctrl && k == LogicalKeyboardKey.keyP) {
      setState(() => m.selected = (m.selected - 1 + n) % n);
    } else if (k == LogicalKeyboardKey.enter ||
        k == LogicalKeyboardKey.numpadEnter ||
        k == LogicalKeyboardKey.tab) {
      _select(items[m.selected].item);
    } else if (k == LogicalKeyboardKey.escape) {
      setState(() => m.dismissed = true);
    } else {
      return KeyEventResult.ignored;
    }
    return KeyEventResult.handled;
  }

  // Dragging the status line resizes the panel: up to the full height, down
  // to its fixed parts, and past half of those it collapses. A drag past the
  // top or past short content reverses at once.
  void _dragStart(DragStartDetails _) {
    _panelHeight = _collapsed ? 0 : _panelBox?.size.height ?? 0;
  }

  void _dragUpdate(DragUpdateDetails d) {
    final box = _panelBox;
    // A new prompt mid-drag reset the height: go on from where it is.
    var h = _panelHeight ?? box?.size.height ?? 0;
    if (box != null) h = math.min(h, box.size.height);
    h = math.max(0.0, h - d.delta.dy);
    _panelHeight = h;
    final collapsed = _collapses(h);
    if (collapsed != _collapsed) {
      setState(() => _collapsed = collapsed);
    } else {
      // Only the cap changed: lay the panel out again without rebuilding it.
      box?.cap = h;
    }
  }

  void _toggle() => setState(() {
    _collapsed = !_collapsed;
    if (_collapses(_panelHeight ?? _panelMin)) _panelHeight = null;
  });

  @override
  Widget build(BuildContext context) {
    ref.listen(draftImagesProvider.select((m) => m[_sid]?.phase), (prev, next) {
      // Outside the provider's notification, so the store may change.
      if (prev != null && next == null) scheduleMicrotask(_afterImageSend);
    });
    // Only an open menu keeps the overlay child. Under another route, such as
    // the live screen, the composer does not lay out again when the overlay
    // resizes for the keyboard, and the stale overlay child fails an assert.
    // The controller cannot change during build, so it changes after the frame.
    final menuOpen =
        _matches.isNotEmpty && (ModalRoute.of(context)?.isCurrent ?? true);
    if (menuOpen != _portal.isShowing) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (!mounted || menuOpen == _portal.isShowing) return;
        menuOpen ? _portal.show() : _portal.hide();
      });
    }
    return LayoutBuilder(builder: (context, box) => _build(box.maxHeight));
  }

  Widget _build(double maxHeight) {
    final t = context.tokens;
    final s = widget.session;
    final phase = ref.watch(draftImagesProvider.select((m) => m[_sid]?.phase));
    // Redraw pills as their uploads change.
    ref.watch(draftImagesProvider.select((m) => m[_sid]?.images));
    final notice = widget.inputNotice;
    final pending = s.interactionPending;
    final showPanel = pending && notice == null;
    // A pending prompt waits on the user, so the box stands out; collapsed,
    // the status strip stands out more.
    final alert = showPanel && _collapsed;
    final blocked = showPanel && !_collapsed;
    final label =
        (showPanel ? null : _phaseLabel(phase)) ??
        composerStatus(s, DateTime.now());
    Widget? strip;
    if (label != null) {
      strip = _strip(
        label,
        bg: alert
            ? t.blockedSurface
            : blocked
            ? t.canvas
            : t.surfaceRaised,
        color: showPanel ? t.blocked : t.textDim,
        trailing: showPanel
            ? IconButton(
                tooltip: _collapsed ? 'Expand' : 'Collapse',
                visualDensity: VisualDensity.compact,
                color: t.blocked,
                icon: Icon(_collapsed ? Icons.expand_less : Icons.expand_more),
                onPressed: _toggle,
              )
            : null,
      );
      if (showPanel) {
        strip = GestureDetector(
          behavior: HitTestBehavior.opaque,
          onTap: _collapsed ? _toggle : null,
          onVerticalDragStart: _dragStart,
          onVerticalDragUpdate: _dragUpdate,
          child: strip,
        );
      }
    }
    final Widget body;
    if (notice != null) {
      body = _notice(notice);
    } else if (pending) {
      // Hidden, not removed, when collapsed, so the answers so far are kept.
      body = Flexible(
        child: Visibility(
          visible: !_collapsed,
          maintainState: true,
          child: _PanelBox(
            key: _panelKey,
            cap: _panelHeight ?? maxHeight * 0.6,
            child: InteractionPanel(
              key: ValueKey(_promptKey(s.interaction)),
              session: s,
            ),
          ),
        ),
      );
    } else {
      // Always expanded: the input, then the toolbar with the model and
      // Send, even while the field is empty. With voice on, the mic shares
      // Send's slot and the recorder takes the model's place.
      body = VoiceInputField(
        controller: _text,
        onChanged: _onChanged,
        send: VoiceSend(
          onSend: _canSend ? _send : null,
          blockedTooltip: _blockedReason(s, phase),
        ),
        builder: (status, slot) => AnimatedSize(
          duration: const Duration(milliseconds: 150),
          curve: Curves.easeOut,
          alignment: Alignment.topCenter,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              _input(),
              _toolbar(s, status, slot),
            ],
          ),
        ),
      );
    }
    final radius = BorderRadius.circular(t.radiusLarge);
    return Material(
      color: t.canvas,
      child: Dock(
        child: OverlayPortal.overlayChildLayoutBuilder(
          controller: _portal,
          overlayChildBuilder: _menuOverlay,
          // In front, so the opaque status strip does not hide the top edge.
          // The Material behind gives the box its canvas color.
          child: DecoratedBox(
            key: const Key('composer-box'),
            position: DecorationPosition.foreground,
            decoration: BoxDecoration(
              borderRadius: radius,
              border: Border.all(
                color: alert
                    ? t.blockedBorder
                    : blocked
                    ? t.blocked
                    : t.line,
              ),
            ),
            child: ClipRRect(
              borderRadius: radius,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [?strip, body],
              ),
            ),
          ),
        ),
      ),
    );
  }

  /// The top of the box: what the session is doing, or the pending prompt.
  Widget _strip(
    String label, {
    required Color bg,
    required Color color,
    Widget? trailing,
  }) => Container(
    key: const Key('composer-status'),
    height: trailing == null ? 28 : 36,
    color: bg,
    padding: EdgeInsets.only(left: 12, right: trailing == null ? 12 : 0),
    child: Row(
      children: [
        Expanded(
          child: Text(
            label,
            maxLines: 1,
            softWrap: false,
            overflow: TextOverflow.ellipsis,
            // A pending prompt reads left to right; plain status sits right.
            textAlign: trailing == null ? TextAlign.right : TextAlign.left,
            style: mono.copyWith(color: color, fontSize: 11),
          ),
        ),
        ?trailing,
      ],
    ),
  );

  // The toolbar's row starts right below the text.
  Widget _input() => TextField(
    controller: _text,
    focusNode: _focus,
    // At the full line height, the cursor's top comes close to the box's
    // edge. At the text's size, it is centered on the line, about as far from
    // the edge as the buttons are from the bottom.
    style: const TextStyle(fontSize: _fontSize),
    cursorHeight: MediaQuery.textScalerOf(context).scale(_cursorHeight),
    readOnly: _phase != null,
    minLines: 1,
    maxLines: 6,
    textCapitalization: TextCapitalization.sentences,
    onChanged: _onChanged,
    decoration: const InputDecoration(
      hintText: 'Reply',
      border: InputBorder.none,
      enabledBorder: InputBorder.none,
      focusedBorder: InputBorder.none,
      isDense: true,
      contentPadding: EdgeInsets.fromLTRB(_boxInset, _boxInset, _boxInset, 0),
    ),
  );

  static final _chipStyle = mono.copyWith(fontSize: 11);

  /// The model chip, or the recorder's [status], at the left; the [slot] with
  /// Send, or the mic, at the right. The buttons, and the chip when it comes
  /// first, are _boxInset from the box's edges, as the text is.
  Widget _toolbar(Session s, Widget? status, Widget? slot) {
    return Padding(
      padding: const EdgeInsets.only(right: _toolbarEdge, bottom: _toolbarEdge),
      child: SizedBox(
        height: toolbarSlot,
        child: Row(
          children: [
            if (status == null && s.canAttachImage)
              // Mirrors the Send slot at the right edge.
              Padding(
                padding: const EdgeInsets.only(left: _toolbarEdge),
                child: toolbarSlotted(
                  toolbarButton(
                    Icons.add,
                    tooltip: 'Attach image',
                    tonal: true,
                    onPressed: _phase == null ? _pickImages : null,
                  ),
                ),
              ),
            Expanded(
              child:
                  status ??
                  Padding(
                    padding: EdgeInsets.only(
                      left: s.canAttachImage ? 0 : _boxInset,
                    ),
                    child: Align(
                      key: const Key('model-chip-slot'),
                      alignment: Alignment.centerLeft,
                      child: _modelChip(s),
                    ),
                  ),
            ),
            ?slot,
          ],
        ),
      ),
    );
  }

  // The model chip's last fit: typing and the elapsed tick rebuild the
  // composer, and the chip need not be measured again.
  ({List<ModelPart> parts, double width, TextScaler scaler, List<ModelPart> line})?
      _chipFit;

  /// The first of [lines] that fits in [maxWidth]; the last line is empty.
  List<ModelPart> _chipLine(
      BuildContext context, List<List<ModelPart>> lines, double maxWidth) {
    final scaler = MediaQuery.textScalerOf(context);
    final fit = _chipFit;
    if (fit != null &&
        fit.width == maxWidth &&
        fit.scaler == scaler &&
        listEquals(fit.parts, lines.first)) {
      return fit.line;
    }
    final t = context.tokens;
    final line = lines.firstWhere(
      (l) =>
          l.isEmpty ||
          measureText(context, metaSpan(l, t), _chipStyle).width +
                  2 * _chipPad +
                  2 <=
              maxWidth,
    );
    _chipFit =
        (parts: lines.first, width: maxWidth, scaler: scaler, line: line);
    return line;
  }

  /// Model, effort, usage, and cost. To fit without truncating, it drops the
  /// usage's percentage, then the cost, the usage, the effort, and the model
  /// (see modelLines).
  Widget _modelChip(Session s) {
    final t = context.tokens;
    final lines = modelLines(s.summary, t);
    // Measured and drawn with the same style, so a part drops only when it
    // does not fit.
    final style = _chipStyle;
    return LayoutBuilder(
      builder: (context, c) {
        final line = _chipLine(context, lines, c.maxWidth);
        if (line.isEmpty) return const SizedBox.shrink();
        final chip = Container(
          key: const Key('model-chip'),
          padding: const EdgeInsets.symmetric(
            horizontal: _chipPad,
            vertical: _chipPadV,
          ),
          decoration: BoxDecoration(
            border: Border.all(color: t.line),
            borderRadius: BorderRadius.circular(t.radius),
          ),
          child: Text.rich(
            metaSpan(line, t),
            maxLines: 1,
            softWrap: false,
            style: style,
          ),
        );
        final summary = s.summary;
        if (summary == null) return chip;
        // The chip and the popover are one tap region, so a tap on the chip
        // toggles and a tap anywhere else closes.
        return TapRegion(
          groupId: _metaGroup,
          onTapOutside: (_) {
            if (_meta.isShowing) _meta.hide();
          },
          child: OverlayPortal(
            controller: _meta,
            overlayChildBuilder: (_) => CompositedTransformFollower(
              link: _metaLink,
              targetAnchor: Alignment.topLeft,
              followerAnchor: Alignment.bottomLeft,
              offset: const Offset(0, -6),
              child: Align(
                alignment: Alignment.bottomLeft,
                child: TapRegion(
                  groupId: _metaGroup,
                  child: ModelPopover(summary: summary),
                ),
              ),
            ),
            child: CompositedTransformTarget(
              link: _metaLink,
              child: GestureDetector(
                behavior: HitTestBehavior.opaque,
                onTap: _meta.toggle,
                child: chip,
              ),
            ),
          ),
        );
      },
    );
  }

  /// Why Send is blocked, or null while it is not.
  String? _blockedReason(Session s, ImageSendPhase? phase) =>
      _phaseLabel(phase) ?? (s.canPrompt ? null : 'Wait for idle to send');

  static String? _phaseLabel(ImageSendPhase? phase) => switch (phase) {
    ImageSendPhase.waiting => 'waiting for image…',
    ImageSendPhase.sending => 'sending…',
    null => null,
  };

  // Over the transcript, above the composer box, so nothing resizes.
  Widget _menuOverlay(BuildContext context, OverlayChildLayoutInfo info) {
    final items = _matches;
    if (items.isEmpty) return const SizedBox.shrink();
    final top = MatrixUtils.transformPoint(
      info.childPaintTransform,
      Offset.zero,
    );
    final room = top.dy - 4 - _menuMargin;
    if (room <= 0) return const SizedBox.shrink();
    return Stack(
      children: [
        Positioned(
          left: top.dx,
          bottom: info.overlaySize.height - top.dy + 4,
          width: info.childSize.width,
          // Part of the field's tap region, so a click on a row keeps its focus.
          child: TextFieldTapRegion(
            child: PromptMenu(
              items: items,
              selected: _menu!.selected,
              maxHeight: room,
              onSelect: _select,
            ),
          ),
        ),
      ],
    );
  }

  Widget _notice(String text) => Padding(
    padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          text,
          style: TextStyle(
            color: context.tokens.textSecondary,
            fontWeight: FontWeight.bold,
          ),
        ),
        const SizedBox(height: 2),
        Text(
          "argus can't send input to this session",
          style: TextStyle(color: context.tokens.textSecondary, fontSize: 12),
        ),
      ],
    ),
  );
}

/// Lays the panel out at most [cap] tall but never shorter than its minimum
/// intrinsic height, so its fixed parts always fit.
class _PanelBox extends SingleChildRenderObjectWidget {
  const _PanelBox({super.key, required this.cap, required Widget super.child});

  final double cap;

  @override
  _RenderPanelBox createRenderObject(BuildContext context) =>
      _RenderPanelBox(cap);

  @override
  void updateRenderObject(BuildContext context, _RenderPanelBox r) =>
      r.cap = cap;
}

class _RenderPanelBox extends RenderProxyBox {
  _RenderPanelBox(this._cap);

  double _cap;
  set cap(double v) {
    if (v == _cap) return;
    _cap = v;
    markNeedsLayout();
  }

  double minHeight = 0;

  BoxConstraints _capped(BoxConstraints c, double min) =>
      c.copyWith(maxHeight: c.constrainHeight(math.max(_cap, min)));

  @override
  Size computeDryLayout(BoxConstraints constraints) => constraints.constrain(
    child!.getDryLayout(
      _capped(constraints, child!.getMinIntrinsicHeight(constraints.maxWidth)),
    ),
  );

  @override
  void performLayout() {
    minHeight = child!.getMinIntrinsicHeight(constraints.maxWidth);
    child!.layout(_capped(constraints, minHeight), parentUsesSize: true);
    size = constraints.constrain(child!.size);
  }
}
