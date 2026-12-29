import 'dart:async';

import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import '../data/dictation_engine.dart';
import '../state/voice.dart';
import 'theme.dart';

/// Dictation for [controller], laid out by the host through [builder].
///
/// The host draws its field and a toolbar row. While a run is on, [builder]
/// receives the recorder status for the row's left part. It also receives the
/// slot for the row's right edge: the mic, or the host's Send when [send] is
/// set and the field has text. When voice input is off, the status is null,
/// and the slot is the host's Send, or null without [send].
class VoiceInputField extends ConsumerWidget {
  const VoiceInputField({
    super.key,
    required this.controller,
    required this.builder,
    this.send,
    this.onChanged,
  });

  final TextEditingController controller;
  final VoiceToolbarBuilder builder;

  /// The host's Send, which shares the slot with the mic. Null keeps the slot
  /// a mic.
  final VoiceSend? send;

  /// Mirrors the field's own `onChanged`. Dictation bypasses the keyboard, so
  /// fields that track their text separately (drafts, validation) need telling.
  final ValueChanged<String>? onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) =>
      ref.watch(voicePrefsProvider.select((p) => p.enabled))
          ? _Dictation(
              controller: controller,
              builder: builder,
              send: send,
              onChanged: onChanged,
            )
          : builder(null, send == null ? null : _PlainSend(send!));
}

/// Builds the host's input and toolbar. [status] replaces the host's left
/// toolbar content while it is not null. [slot] goes at the row's right edge;
/// it is null when voice input is off and the host has no Send.
typedef VoiceToolbarBuilder = Widget Function(Widget? status, Widget? slot);

/// One IconButton slot: the width of the toolbar's right edge, and the
/// toolbar row's height.
const toolbarSlot = 48.0;

/// The size of a [toolbarButton].
const toolbarButtonSize = 32.0;

/// [child] centered in a toolbarSlot square, as Send is.
Widget toolbarSlotted(Widget child) =>
    SizedBox.square(dimension: toolbarSlot, child: Center(child: child));

/// The layout for a host with no toolbar of its own: [field], then a row
/// with the status at the left and the slot at the right. The row is left out
/// while voice input is off.
VoiceToolbarBuilder voiceFieldWithToolbar(Widget field) =>
    (status, slot) => Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        field,
        if (slot != null)
          SizedBox(
            height: toolbarSlot,
            child: Row(
              children: [
                Expanded(child: status ?? const SizedBox()),
                slot,
              ],
            ),
          ),
      ],
    );

/// The toolbar's round filled button: the host's Send, the idle mic that
/// shares its slot, and a tonal one for a host's secondary action.
IconButton toolbarButton(
  IconData icon, {
  required VoidCallback? onPressed,
  WidgetStatesController? statesController,
  String? tooltip,
  bool tonal = false,
}) =>
    (tonal ? IconButton.filledTonal : IconButton.filled)(
      iconSize: 18,
      padding: EdgeInsets.zero,
      constraints: const BoxConstraints.tightFor(
        width: toolbarButtonSize,
        height: toolbarButtonSize,
      ),
      icon: Icon(icon),
      onPressed: onPressed,
      statesController: statesController,
      tooltip: tooltip,
    );

/// A host's Send in the voice slot. A tap calls [onSend], or shows
/// [blockedTooltip] when [onSend] is null. A hold records.
class VoiceSend {
  const VoiceSend({required this.onSend, this.blockedTooltip});

  /// Null while sending is blocked.
  final VoidCallback? onSend;

  /// Why Send is blocked: shown on a tap, and read out by screen readers.
  /// Null shows nothing.
  final String? blockedTooltip;
}

/// The host's Send while voice input is off. While sending is blocked, a tap
/// on the disabled button says why.
class _PlainSend extends StatelessWidget {
  const _PlainSend(this.send);

  final VoiceSend send;

  @override
  Widget build(BuildContext context) {
    final blocked = send.blockedTooltip;
    return toolbarSlotted(
      Tooltip(
        message: blocked ?? 'Send',
        triggerMode: blocked == null
            ? TooltipTriggerMode.longPress
            : TooltipTriggerMode.tap,
        child: toolbarButton(Icons.send, onPressed: send.onSend),
      ),
    );
  }
}

enum _Phase { idle, starting, recording, transcribing, message }

/// Dictates into the field at the cursor. A live engine updates the text while
/// the user speaks, and OpenRouter drops it in once transcribed. It never
/// sends: the user reads and edits the transcript, then presses Send.
///
/// A press on the mic records. A release before a second leaves the run on
/// hands-free. Later, speech heard during the hold makes it push-to-talk,
/// which stops. No speech leaves it hands-free, but after 3 seconds a release
/// stops too: a silent hold is not a mistake to keep recording, and quiet
/// speech under the level threshold still reaches the transcript.
class _Dictation extends ConsumerStatefulWidget {
  const _Dictation({
    required this.controller,
    required this.builder,
    required this.send,
    this.onChanged,
  });

  final TextEditingController controller;
  final VoiceToolbarBuilder builder;
  final VoiceSend? send;
  final ValueChanged<String>? onChanged;

  @override
  ConsumerState<_Dictation> createState() => _DictationState();
}

class _DictationState extends ConsumerState<_Dictation> {
  /// Drives the clock readout, the meter and the hold limits. 200ms is fast
  /// enough to look live and slow enough not to churn the widget tree.
  static const _tick = Duration(milliseconds: 200);

  /// Enough level history to fill the meter across a tablet-width row.
  static const _maxLevels = 200;

  /// A release before this is a tap: the run goes on hands-free.
  static const _tapLimit = Duration(seconds: 1);

  /// A silent hold past this stops on release, as push-to-talk does.
  static const _silentLimit = Duration(seconds: 3);

  /// A level at or above this, on [_speechReadings] readings in a row, is
  /// speech. One loud click is not.
  static const _speechLevel = 0.35;
  static const _speechReadings = 2;

  DictationEngine? _engine;
  StreamSubscription<DictationEvent>? _events;
  _Phase _phase = _Phase.idle;
  String _message = '';
  bool _messageIsError = true;
  ({String label, VoidCallback onPressed})? _messageAction;

  /// The pointer holding the mic, or null when no finger is on it.
  int? _holdPointer;

  /// Whether the run has heard speech, and the loud readings in a row so far.
  bool _heard = false;
  int _loud = 0;

  /// Recording ticks so far. The hold limits count them, not the clock, so
  /// they follow the same time as the rest of the framework.
  int _ticks = 0;

  /// A tap on the stop button of a hands-free recording.
  int? _stopPointer;

  /// A finger on Send: a release sends, and a hold past
  /// [kLongPressTimeout] starts a recording.
  int? _sendPointer;
  Offset _sendStart = Offset.zero;
  Timer? _sendHoldTimer;
  final _sendTip = GlobalKey<TooltipState>();

  /// Hides the blocked-Send tooltip, as a tap-triggered tooltip does.
  Timer? _tipTimer;

  /// The field's text as last seen, to tell an edit from a cursor move.
  String _text = '';

  /// The slot's hover and keyboard focus. The slot's button only paints, so
  /// these are fed to it, and redraw it without the host.
  final _states = WidgetStatesController();

  /// The field before the run's first text, and the field as the run last
  /// wrote it. Each new text is spliced into [_base], so a live engine's
  /// revisions replace each other instead of piling up.
  TextEditingValue? _base;
  TextEditingValue? _written;

  final _clock = Stopwatch();
  Timer? _ticker;
  StreamSubscription<double>? _levelSub;
  bool _metered = false;
  final _levels = <double>[]; // rolling window, newest last
  Duration _clipLength = Duration.zero; // kept for the transcribing label

  @override
  void initState() {
    super.initState();
    _text = widget.controller.text;
    widget.controller.addListener(_onFieldChanged);
  }

  @override
  void didUpdateWidget(_Dictation old) {
    super.didUpdateWidget(old);
    if (old.controller != widget.controller) {
      old.controller.removeListener(_onFieldChanged);
      widget.controller.addListener(_onFieldChanged);
      _text = widget.controller.text;
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_onFieldChanged);
    _cancelSendPress();
    _tipTimer?.cancel();
    // Also stops an in-flight run, so leaving the sheet mid-dictation does not
    // leave the mic hot.
    _endRun();
    _states.dispose();
    super.dispose();
  }

  bool get _live => _engine?.live ?? false;

  /// Whether the field has text, which turns the mic into Send.
  bool get _hasText => _text.trim().isNotEmpty;

  /// The toolbar slot is Send: the field has text and no run is on.
  /// A hold is not Send either.
  bool get _sendMode =>
      widget.send != null &&
      _hasText &&
      _holdPointer == null &&
      (_phase == _Phase.idle || _phase == _Phase.message);

  /// A press or a run start is in progress, and the slot takes no new one.
  bool get _busy =>
      _holdPointer != null ||
      _sendPointer != null ||
      _stopPointer != null ||
      _phase == _Phase.starting;

  bool get _pastTap => _tick * _ticks >= _tapLimit;
  bool get _pastSilent => _tick * _ticks >= _silentLimit;

  void _cancelSendPress() {
    _sendHoldTimer?.cancel();
    _sendHoldTimer = null;
    _sendPointer = null;
  }

  void _stopMeters() {
    _clock.stop();
    _ticker?.cancel();
    _ticker = null;
    _levelSub?.cancel();
    _levelSub = null;
  }

  void _endRun() {
    _stopMeters();
    _events?.cancel();
    _events = null;
    _engine?.dispose();
    _engine = null;
    _base = null;
    _written = null;
  }

  /// [held] is true when a finger on the mic started this run, and false for
  /// a tap with no release to end it: a screen reader, or the keyboard.
  Future<void> _start({required bool held}) async {
    _endRun();
    final engine = _engine = ref.read(dictationEngineProvider)();
    _events = engine.events.listen(_onEvent);
    _heard = false;
    _loud = 0;
    _ticks = 0;
    setState(() => _phase = _Phase.starting);
    try {
      await engine.start();
      if (!identical(engine, _engine)) return;
      _levels.clear();
      _clock
        ..reset()
        ..start();
      _ticker = Timer.periodic(_tick, (_) => _rehint(() => _ticks++));
      // Amplitude is best effort. If the platform withholds it the meter stays
      // flat, but the clock still proves the recording is live.
      _levelSub = engine.levels(_tick)?.listen(_onLevel, onError: (_) {});
      _metered = _levelSub != null;
      if (mounted) setState(() => _phase = _Phase.recording);
      // The finger lifted while the engine was starting, for example during
      // the first-use permission prompt.
      if (held && _holdPointer == null) _release();
    } catch (e) {
      if (!identical(engine, _engine)) return;
      // Denied, another app holding the mic, or no recognizer on this
      // platform. The next press can retry.
      _endRun();
      _showMessage(switch (e) {
        DictationDenied(:final message) => message,
        PlatformException(:final message, :final code) => message ?? code,
        _ => '$e',
      });
    }
  }

  void _onLevel(double level) {
    _levels.add(level);
    if (_levels.length > _maxLevels) _levels.removeAt(0);
    _loud = level >= _speechLevel ? _loud + 1 : 0;
    if (_loud >= _speechReadings) _hear();
  }

  void _hear() {
    if (!_heard) _rehint(() => _heard = true);
  }

  /// What a release does now, by the same rule as [_release].
  String get _holdHint =>
      _stopsOnRelease ? 'Release to stop' : 'Release for hands-free';

  bool get _stopsOnRelease => _pastTap && (_heard || _pastSilent);

  /// Applies [change] and redraws, with a click under a holding finger when
  /// the hint changes.
  void _rehint(VoidCallback change) {
    final before = _holdHint;
    change();
    if (!mounted) return;
    if (_holdPointer != null && _holdHint != before) {
      HapticFeedback.selectionClick();
    }
    setState(() {});
  }

  void _onEvent(DictationEvent e) {
    if (_phase != _Phase.recording && _phase != _Phase.transcribing) return;
    switch (e) {
      case DictationText(:final text):
        _write(text.trim());
      case DictationDone():
        final heard = _written != null && _written!.text != _base!.text;
        _endRun();
        if (heard) {
          setState(() => _phase = _Phase.idle);
        } else {
          _showMessage('No speech detected');
        }
      case DictationFailed(:final error):
        _endRun();
        final packs = ref.read(speechPacksProvider);
        _showMessage(
          '$error',
          action: error is SpeechPackMissing && packs.available
              ? (
                  label: 'Download',
                  onPressed: () => _downloadPack(error.language),
                )
              : null,
        );
    }
  }

  /// The base is taken at the first text, not at the start, so typing during
  /// an OpenRouter recording is kept.
  void _write(String text) {
    final base = _base ??= widget.controller.value;
    final value = text.isEmpty ? base : insertAtCursor(base, text);
    _written = value;
    if (text.isNotEmpty && _phase == _Phase.recording) _hear();
    widget.controller.value = value;
    widget.onChanged?.call(value.text);
  }

  void _onFieldChanged() {
    final text = widget.controller.text;
    if (text == _text) return; // the cursor moved
    final hadText = _hasText;
    _text = text;
    // Send is gone from under the finger.
    if (!_hasText) _cancelSendPress();
    // Typing over a live run would be overwritten by its next text, so an
    // edit ends the run and keeps what the field holds.
    final written = _written;
    final edited = written != null && text != written.text;
    if (edited) _endRun();
    // An edit also moves past a message, which hides the host's own status.
    final toIdle = edited || _phase == _Phase.message;
    if (toIdle || _hasText != hadText) {
      setState(() {
        if (toIdle) _phase = _Phase.idle;
      });
    }
  }

  /// Ends the run and takes its text back out of the field. A transcription in
  /// flight is already billed; this only stops its text from landing.
  void _discard() {
    final base = _base;
    final written = _written;
    _endRun();
    setState(() => _phase = _Phase.idle);
    if (base != null &&
        written != null &&
        widget.controller.text == written.text) {
      widget.controller.value = base;
      widget.onChanged?.call(base.text);
    }
  }

  Future<void> _stop() async {
    final engine = _engine;
    if (engine == null) return;
    _clipLength = _clock.elapsed;
    _stopMeters();
    setState(() => _phase = _Phase.transcribing);
    try {
      await engine.stop();
    } catch (e) {
      if (!mounted || !identical(engine, _engine)) return;
      _endRun();
      _showMessage('$e');
    }
  }

  Future<void> _downloadPack(String language) async {
    _showMessage('Requesting the speech pack…', error: false);
    final result = await ref.read(speechPacksProvider).download(language);
    _showMessage(
      packDownloadMessage(result),
      error: result != PackDownload.started,
    );
  }

  /// Shown in the toolbar status rather than a snackbar: the hosts are modal, and
  /// the root ScaffoldMessenger shows snackbars on the page beneath them.
  void _showMessage(
    String msg, {
    bool error = true,
    ({String label, VoidCallback onPressed})? action,
  }) {
    if (!mounted) return;
    setState(() {
      _phase = _Phase.message;
      _message = msg;
      _messageIsError = error;
      _messageAction = action;
    });
  }

  void _dismissMessage() => setState(() => _phase = _Phase.idle);

  void _onPointerDown(PointerDownEvent e) {
    // Only the primary mouse button presses the slot, as on a button.
    if (e.kind == PointerDeviceKind.mouse && e.buttons != kPrimaryButton) {
      return;
    }
    if (_busy) return;
    switch (_phase) {
      case _Phase.idle || _Phase.message when _sendMode:
        _sendPointer = e.pointer;
        _sendStart = e.position;
        _sendHoldTimer = Timer(kLongPressTimeout, () {
          final pointer = _sendPointer;
          _cancelSendPress();
          if (pointer != null && mounted) _hold(pointer);
        });
      case _Phase.idle || _Phase.message:
        _hold(e.pointer);
      case _Phase.recording:
        _stopPointer = e.pointer;
      case _Phase.starting || _Phase.transcribing:
        break;
    }
  }

  void _hold(int pointer) {
    setState(() => _holdPointer = pointer);
    HapticFeedback.lightImpact();
    _start(held: true);
  }

  // Only a finger on Send moves anything: past the slop, it is not a tap.
  void _onPointerMove(PointerMoveEvent e) {
    if (e.pointer != _sendPointer) return;
    if ((e.position - _sendStart).distance > kTouchSlop) _cancelSendPress();
  }

  void _onPointerUp(PointerUpEvent e) {
    // The hit test is fixed at the press, so a finger that held the slot
    // while the host went away still lifts here.
    if (!mounted) return;
    if (e.pointer == _sendPointer) {
      _cancelSendPress();
      _tapSend();
      return;
    }
    if (e.pointer == _stopPointer) {
      _stopPointer = null;
      if (_phase == _Phase.recording) _stop();
      return;
    }
    if (e.pointer != _holdPointer) return;
    setState(() => _holdPointer = null);
    // Still starting: _start sees the cleared pointer and releases then.
    if (_phase == _Phase.recording) _release();
  }

  void _onPointerCancel(PointerCancelEvent e) {
    if (!mounted) return;
    if (e.pointer == _sendPointer) _cancelSendPress();
    if (e.pointer == _stopPointer) _stopPointer = null;
    if (e.pointer != _holdPointer) return;
    setState(() => _holdPointer = null);
    // Still starting: a first-use permission prompt can cancel the finger,
    // so _start sees no finger and leaves the run hands-free.
    if (_phase == _Phase.recording) _discard();
  }

  /// Ends a hold: push-to-talk and a long hold stop, anything else goes on
  /// hands-free.
  void _release() {
    if (_stopsOnRelease) _stop();
  }

  /// A tap on Send: sends, or says why it cannot.
  void _tapSend() {
    if (widget.send?.onSend case final send?) {
      send();
    } else if (_sendTip.currentState?.ensureTooltipVisible() ?? false) {
      _tipTimer?.cancel();
      _tipTimer = Timer(
        TooltipTheme.of(context).showDuration ??
            const Duration(milliseconds: 1500),
        Tooltip.dismissAllToolTips,
      );
    }
  }

  /// A tap with no finger to hold: a screen reader, or Space or Enter on the
  /// focused slot.
  void _tap() {
    if (_busy) return;
    if (_sendMode) {
      _tapSend();
    } else {
      _toggleRun();
    }
  }

  void _toggleRun() {
    switch (_phase) {
      case _Phase.idle || _Phase.message:
        _start(held: false);
      case _Phase.recording:
        _stop();
      case _Phase.starting || _Phase.transcribing:
        break;
    }
  }

  /// Discards the run, or dismisses the message.
  Widget _trash() => IconButton(
    key: const Key('voice-cancel'),
    constraints: const BoxConstraints.tightFor(width: toolbarSlot, height: toolbarSlot),
    padding: EdgeInsets.zero,
    icon: const Icon(Icons.delete_outline, size: 20),
    tooltip: switch (_phase) {
      _Phase.recording => 'Discard recording',
      _Phase.message => 'Dismiss',
      _ => 'Discard transcript',
    },
    onPressed: _phase == _Phase.message ? _dismissMessage : _discard,
  );

  /// The slot's look for the phase. It only paints: the Listener around it
  /// takes the input, and [_states] gives it hover and focus.
  Widget _slotButton({
    required bool holding,
    required bool blocked,
    required Color error,
  }) {
    return IgnorePointer(
      child: ExcludeFocus(
        child: switch (_phase) {
          _Phase.idle || _Phase.message || _Phase.starting =>
            toolbarButton(
              _sendMode ? Icons.send : Icons.mic_none,
              onPressed: blocked ? null : () {},
              statesController: _states,
            ),
          _Phase.recording => IconButton(
              statesController: _states,
              onPressed: () {},
              icon: Icon(
                holding ? Icons.mic : Icons.stop_circle,
                color: error,
              ),
            ),
          _Phase.transcribing => IconButton(
              statesController: _states,
              onPressed: null,
              icon: const SizedBox(
                width: 20,
                height: 20,
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
            ),
        },
      ),
    );
  }

  Widget? _status({required bool holding, required Color error}) {
    final dim = TextStyle(color: context.tokens.textDim, fontSize: 12);
    return switch (_phase) {
      _Phase.idle || _Phase.starting => null,
      _Phase.recording => Row(
          children: [
            Text(
              formatClock(_clock.elapsed),
              key: const Key('voice-clock'),
              style: const TextStyle(fontFamily: monoFamily, fontSize: 12),
            ),
            const SizedBox(width: 10),
            Expanded(
              child: _metered ? LevelMeter(levels: _levels) : const SizedBox(),
            ),
            if (holding) ...[
              const SizedBox(width: 10),
              Text(
                _holdHint,
                key: const Key('voice-release-hint'),
                style: dim,
              ),
            ],
          ],
        ),
      _Phase.transcribing => Text(
          _live
              ? 'Finishing…'
              : 'Transcribing ${formatClock(_clipLength)} of audio…',
          key: const Key('voice-status'),
          style: dim,
        ),
      _Phase.message => Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Flexible(
              child: Text(
                _message,
                key: const Key('voice-message'),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: _messageIsError
                    ? TextStyle(color: error, fontSize: 12)
                    : dim,
              ),
            ),
            if (_messageAction case final action?)
              TextButton(
                key: const Key('voice-message-action'),
                style: TextButton.styleFrom(
                  padding: const EdgeInsets.symmetric(horizontal: 8),
                  minimumSize: const Size(0, 24),
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  textStyle: const TextStyle(fontSize: 12),
                ),
                onPressed: action.onPressed,
                child: Text(action.label),
              ),
          ],
        ),
    };
  }

  @override
  Widget build(BuildContext context) {
    final error = Theme.of(context).colorScheme.error;
    final holding = _phase == _Phase.recording && _holdPointer != null;
    final blocked = _sendMode && widget.send!.onSend == null;
    final tip = blocked ? widget.send!.blockedTooltip : null;
    final inert = _phase == _Phase.transcribing;

    // One Listener whatever the phase, so the pointer that started a recording
    // keeps reporting to it after the icon changes underneath.
    final primary = Semantics(
      key: const Key('voice-input'),
      button: true,
      excludeSemantics: true,
      label: switch (_phase) {
        _Phase.recording => _live ? 'Stop' : 'Stop and transcribe',
        _Phase.transcribing => 'Transcribing',
        _ when _sendMode => 'Send',
        _ => 'Dictate',
      },
      onTap: inert || blocked ? null : _tap,
      onLongPress: _sendMode ? _toggleRun : null,
      hint: tip,
      child: FocusableActionDetector(
        enabled: !inert,
        mouseCursor: inert ? MouseCursor.defer : SystemMouseCursors.click,
        onShowFocusHighlight: (v) => _states.update(WidgetState.focused, v),
        onShowHoverHighlight: (v) => _states.update(WidgetState.hovered, v),
        actions: {
          ActivateIntent: CallbackAction<ActivateIntent>(
            onInvoke: (_) {
              _tap();
              return null;
            },
          ),
        },
        child: Listener(
          behavior: HitTestBehavior.opaque,
          onPointerDown: _onPointerDown,
          onPointerMove: _onPointerMove,
          onPointerUp: _onPointerUp,
          onPointerCancel: _onPointerCancel,
          // Claims the gesture arena at once, so a scrollable around the field
          // does not take a move of the holding finger as a scroll.
          child: RawGestureDetector(
            behavior: HitTestBehavior.opaque,
            excludeFromSemantics: true,
            gestures: {
              EagerGestureRecognizer:
                  GestureRecognizerFactoryWithHandlers<EagerGestureRecognizer>(
                EagerGestureRecognizer.new,
                (_) {},
              ),
            },
            child: toolbarSlotted(
              _slotButton(holding: holding, blocked: blocked, error: error),
            ),
          ),
        ),
      ),
    );

    final status = _status(holding: holding, error: error);
    return widget.builder(
      status == null
          ? null
          : Row(
              key: const Key('voice-toolbar-status'),
              children: [
                // The holding finger has no trash: release decides the run. A
                // pulsing dot keeps its place, so the clock does not move.
                if (!holding)
                  _trash()
                else
                  toolbarSlotted(_PulseDot(color: error)),
                Expanded(
                  child: Align(alignment: Alignment.centerLeft, child: status),
                ),
              ],
            ),
      SizedBox(
        width: toolbarSlot,
        height: toolbarSlot,
        // The tooltip comes last, so its coming and going leaves the primary
        // in place, with any finger that holds it.
        child: Stack(
          children: [
            Positioned.fill(child: primary),
            // Out of the hit test: a hover does not show it, and it does not
            // take part in the gesture.
            if (tip != null)
              Positioned.fill(
                child: IgnorePointer(
                  child: Tooltip(
                    key: _sendTip,
                    message: tip,
                    triggerMode: TooltipTriggerMode.manual,
                    excludeFromSemantics: true,
                    child: const SizedBox.expand(),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

String packDownloadMessage(PackDownload result) => switch (result) {
      PackDownload.started =>
        'Downloading the speech pack. Try again when it finishes.',
      PackDownload.unsupported =>
        'This device cannot download speech packs.',
      PackDownload.failed => 'The speech pack download failed.',
    };

/// The recording sign while a finger holds: a red dot that fades in and out.
class _PulseDot extends StatefulWidget {
  const _PulseDot({required this.color});

  final Color color;

  @override
  State<_PulseDot> createState() => _PulseDotState();
}

class _PulseDotState extends State<_PulseDot>
    with SingleTickerProviderStateMixin {
  late final _pulse = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 600),
    lowerBound: 0.25,
  )..repeat(reverse: true);

  @override
  void dispose() {
    _pulse.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => FadeTransition(
    key: const Key('voice-hold-dot'),
    opacity: _pulse,
    child: Container(
      width: 10,
      height: 10,
      decoration: BoxDecoration(shape: BoxShape.circle, color: widget.color),
    ),
  );
}

/// `m:ss`, the readout on the recording clock.
String formatClock(Duration d) =>
    '${d.inMinutes}:${(d.inSeconds % 60).toString().padLeft(2, '0')}';

/// The recent level history as a row of bars, newest on the right. Shows as
/// many bars as fit the width it is given.
class LevelMeter extends StatelessWidget {
  const LevelMeter({super.key, required this.levels});

  final List<double> levels;

  // A painter rather than a LayoutBuilder, which throws under a parent that
  // asks for intrinsic sizes.
  @override
  Widget build(BuildContext context) => CustomPaint(
        size: const Size.fromHeight(16),
        painter: _MeterPainter(levels, context.tokens.textSecondary),
      );
}

class _MeterPainter extends CustomPainter {
  _MeterPainter(this.levels, this.color);

  final List<double> levels;
  final Color color;

  static const _barWidth = 3.0;
  static const _barPitch = 5.0;

  @override
  void paint(Canvas canvas, Size size) {
    final barCount = (size.width / _barPitch).floor();
    final shown = levels.length > barCount
        ? levels.sublist(levels.length - barCount)
        : levels;
    // Left-pad so the bars scroll in from the right as audio arrives.
    final pad = barCount - shown.length;
    final paint = Paint()..color = color;
    for (var i = 0; i < barCount; i++) {
      final h = 2 + (size.height - 2) * (i < pad ? 0.0 : shown[i - pad]);
      canvas.drawRRect(
        RRect.fromRectAndRadius(
          Rect.fromLTWH(
            i * _barPitch + 1,
            (size.height - h) / 2,
            _barWidth,
            h,
          ),
          const Radius.circular(1.5),
        ),
        paint,
      );
    }
  }

  // The level list is mutated in place, so there is no old value to compare.
  @override
  bool shouldRepaint(_MeterPainter oldDelegate) => true;
}

/// Splices [text] into [value] at the cursor, replacing any selection, and
/// leaves the cursor directly after it. Pads with a space on either side that
/// would otherwise run into a neighbouring word, so dictating into the middle
/// of a sentence does not produce "onetwo".
TextEditingValue insertAtCursor(TextEditingValue value, String text) {
  final base = value.text;
  // An untouched field reports offset -1; append in that case.
  final start = value.selection.start < 0 ? base.length : value.selection.start;
  final end = value.selection.end < 0 ? base.length : value.selection.end;
  final before = start > 0 && !_space(base[start - 1]) ? ' ' : '';
  final after = end < base.length && !_space(base[end]) ? ' ' : '';
  return TextEditingValue(
    text: base.replaceRange(start, end, '$before$text$after'),
    selection:
        TextSelection.collapsed(offset: start + before.length + text.length),
  );
}

bool _space(String ch) => ' \n\t'.contains(ch);
