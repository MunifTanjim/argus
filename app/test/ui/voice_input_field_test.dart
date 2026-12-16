import 'dart:async';

import 'package:argus/data/dictation_engine.dart';
import 'package:argus/pairing/gateway_store.dart';
import 'package:argus/state/voice.dart';
import 'package:argus/ui/voice_input_field.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

class _MemKv implements SecureKv {
  final _m = <String, String>{};
  @override
  Future<String?> read(String key) async => _m[key];
  @override
  Future<void> write(String key, String value) async => _m[key] = value;
  @override
  Future<void> delete(String key) async => _m.remove(key);
}

/// Records the calls of every engine it builds, one engine per run.
class _Engines {
  _Engines({
    this.live = false,
    this.denied = false,
    this.startError,
    this.transcript = '',
    this.hang = false,
    this.gate,
  });

  /// Start waits for this, like a first-use permission prompt.
  final Completer<void>? gate;

  final bool live;

  /// Stop never finishes, so the field stays in the transcribing phase.
  final bool hang;
  final bool denied;
  final Object? startError;

  /// What the engine reports on stop.
  final String transcript;
  final calls = <String>[];
  _FakeEngine? last;

  _FakeEngine build() => last = _FakeEngine(this);
}

class _FakeEngine implements DictationEngine {
  _FakeEngine(this._owner);

  final _Engines _owner;
  final _events = StreamController<DictationEvent>();
  final _levels = StreamController<double>.broadcast();

  void emit(DictationEvent e) => _events.add(e);

  /// One mic level reading, from 0 to 1.
  void emitLevel(double level) => _levels.add(level);

  @override
  bool get live => _owner.live;
  @override
  Stream<DictationEvent> get events => _events.stream;
  @override
  Stream<double>? levels(Duration interval) => live ? null : _levels.stream;
  @override
  Future<void> start() async {
    if (_owner.denied) {
      throw const DictationDenied('Microphone permission denied');
    }
    if (_owner.startError case final e?) throw e;
    _owner.calls.add('start');
    await _owner.gate?.future;
  }

  @override
  Future<void> stop() async {
    _owner.calls.add('stop');
    if (_owner.hang) return;
    emit(DictationText(_owner.transcript));
    emit(const DictationDone());
  }

  @override
  Future<void> dispose() async {
    _owner.calls.add('dispose');
    await _events.close();
    await _levels.close();
  }
}

class _FakePacks extends Fake implements SpeechPacks {
  _FakePacks({this.available = true});

  @override
  final bool available;
  final downloads = <String>[];

  @override
  Future<PackDownload> download(String language) async {
    downloads.add(language);
    return PackDownload.started;
  }
}

/// Renders the field the way the session composer does: the input, then a
/// toolbar row with the chip, or the recorder status, and the slot.
Widget _toolbarHost(
  VoiceStore store,
  TextEditingController c, {
  _Engines? engines,
  _FakePacks? packs,
  VoiceSend? send,
  ScrollController? scroll,
}) {
  final field = VoiceInputField(
    controller: c,
    send: send,
    builder: (status, slot) => Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        TextField(key: _field, controller: c),
        SizedBox(
          height: 48,
          child: Row(
            children: [
              Expanded(child: status ?? const Text('chip')),
              ?slot,
            ],
          ),
        ),
      ],
    ),
  );
  return ProviderScope(
    overrides: [
      voiceStoreProvider.overrideWithValue(store),
      dictationEngineProvider.overrideWithValue((engines ?? _Engines()).build),
      speechPacksProvider.overrideWithValue(packs ?? _FakePacks()),
    ],
    child: MaterialApp(
      home: Scaffold(
        body: scroll == null
            ? Align(alignment: Alignment.bottomCenter, child: field)
            : ListView(
                controller: scroll,
                children: [
                  const SizedBox(height: 300),
                  field,
                  const SizedBox(height: 2000),
                ],
              ),
      ),
    ),
  );
}

const _field = Key('field');
const _mic = Key('voice-input');

/// Pumps [_toolbarHost] with voice on, and returns its engines and field.
Future<(_Engines, TextEditingController)> _pump(
  WidgetTester tester, {
  _Engines? engines,
  String text = '',
  _FakePacks? packs,
  VoiceSend? send,
  VoiceStore? store,
  ScrollController? scroll,
}) async {
  final e = engines ?? _Engines();
  final c = TextEditingController(text: text);
  addTearDown(c.dispose);
  await tester.pumpWidget(_toolbarHost(
    store ?? await _enabled(),
    c,
    engines: e,
    packs: packs,
    send: send,
    scroll: scroll,
  ));
  await tester.pumpAndSettle();
  return (e, c);
}

/// Puts a finger on the slot and keeps it there for [hold].
Future<TestGesture> _press(WidgetTester tester,
    [Duration hold = Duration.zero]) async {
  final gesture = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
  await tester.pump(hold);
  return gesture;
}

Future<VoiceStore> _enabled() async {
  final store = VoiceStore(_MemKv());
  await store.setProvider(VoiceProvider.openrouter);
  await store.setApiKey('sk-or-v1-abc');
  return store;
}

TextEditingValue _at(String text, int offset) => TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: offset),
    );

void main() {
  group('insertAtCursor', () {
    test('appends to an untouched field, which reports offset -1', () {
      final v = insertAtCursor(const TextEditingValue(text: 'hi'), 'there');
      expect(v.text, 'hi there');
      expect(v.selection.baseOffset, 8);
    });

    test('inserts at the cursor, not at the end', () {
      final v = insertAtCursor(_at('ab cd', 3), 'XY');
      expect(v.text, 'ab XY cd');
      expect(v.selection.baseOffset, 5);
    });

    test('replaces the selection', () {
      const sel = TextEditingValue(
        text: 'keep drop keep',
        selection: TextSelection(baseOffset: 5, extentOffset: 9),
      );
      final v = insertAtCursor(sel, 'new');
      expect(v.text, 'keep new keep');
      expect(v.selection.baseOffset, 8);
    });

    test('pads only where it would run into a neighbouring word', () {
      expect(insertAtCursor(_at('one', 3), 'two').text, 'one two');
      expect(insertAtCursor(_at('one ', 4), 'two').text, 'one two');
      expect(insertAtCursor(_at('one\n', 4), 'two').text, 'one\ntwo');
      expect(insertAtCursor(_at('', 0), 'two').text, 'two');
      expect(insertAtCursor(_at('one two', 0), 'zero').text, 'zero one two');
      expect(insertAtCursor(_at(' two', 0), 'one').text, 'one two');
    });
  });

  group('the key gate', () {
    testWidgets('a provider with a saved key brings the mic back',
        (tester) async {
      final c = TextEditingController();
      addTearDown(c.dispose);
      await tester.pumpWidget(_toolbarHost(await _enabled(), c));
      await tester.pumpAndSettle();

      expect(find.byKey(_mic), findsOneWidget);
    });

    testWidgets('the System provider needs no key', (tester) async {
      final c = TextEditingController();
      addTearDown(c.dispose);
      final store = VoiceStore(_MemKv());
      await store.setProvider(VoiceProvider.system);
      await tester.pumpWidget(_toolbarHost(store, c));
      await tester.pumpAndSettle();

      expect(find.byKey(_mic), findsOneWidget);
    });

  });

  group('hold to record', () {
    Future<_Engines> pumpHost(WidgetTester tester,
            {bool live = false,
            Completer<void>? gate,
            String transcript = ''}) async =>
        (await _pump(tester,
                engines:
                    _Engines(live: live, gate: gate, transcript: transcript)))
            .$1;

    /// Two loud readings in a row, 200 ms apart.
    Future<void> speak(WidgetTester tester, _Engines engines) async {
      for (var i = 0; i < 2; i++) {
        engines.last!.emitLevel(0.5);
        await tester.pump(const Duration(milliseconds: 200));
      }
    }

    testWidgets('a tap starts a hands-free recording', (tester) async {
      final engines = await pumpHost(tester);
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);

      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
    });

    testWidgets('a hold with speech stops on release', (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      await speak(tester, engines);
      await tester.pump(const Duration(milliseconds: 700));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
    });

    testWidgets('a hold with no speech goes hands-free', (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      await tester.pump(const Duration(milliseconds: 1500));
      await hold.up();
      await tester.pump();
      expect(engines.calls, ['start']);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
      expect(find.byKey(const Key('voice-cancel')), findsOneWidget);
    });

    testWidgets('a long hold with no speech heard stops and transcribes',
        (tester) async {
      final engines = await pumpHost(tester, transcript: 'quiet words');
      final hold = await _press(tester);
      await tester.pump(const Duration(milliseconds: 3200));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
      expect(find.text('quiet words'), findsOneWidget);
    });

    testWidgets('a long silent hold with an empty transcript says so',
        (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      await tester.pump(const Duration(milliseconds: 3200));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
      expect(find.text('No speech detected'), findsOneWidget);
    });

    testWidgets('a long hold with speech still stops', (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      await speak(tester, engines);
      await tester.pump(const Duration(milliseconds: 3000));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
    });

    testWidgets('one loud reading is not speech', (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      engines.last!.emitLevel(0.5);
      await tester.pump(const Duration(milliseconds: 200));
      engines.last!.emitLevel(0.1);
      await tester.pump(const Duration(milliseconds: 1300));
      await hold.up();
      await tester.pump();
      expect(engines.calls, ['start']);
    });

    testWidgets('speech before a second still gives hands-free',
        (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      await speak(tester, engines);
      await tester.pump(const Duration(milliseconds: 400));
      await hold.up();
      await tester.pump();
      expect(engines.calls, ['start']);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    });

    testWidgets('live text during the hold counts as speech', (tester) async {
      final engines = await pumpHost(tester, live: true);
      final hold = await _press(tester);
      engines.last!.emit(const DictationText('hi'));
      await tester.pump(const Duration(milliseconds: 1200));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, contains('stop'));
    });

    testWidgets('the hint says what release does', (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      expect(find.text('Release for hands-free'), findsOneWidget);
      expect(find.byKey(const Key('voice-cancel')), findsNothing);
      await speak(tester, engines);
      // Speech, but under a second: release still gives hands-free.
      expect(find.text('Release for hands-free'), findsOneWidget);
      await tester.pump(const Duration(milliseconds: 700));
      expect(find.text('Release to stop'), findsOneWidget);
      await hold.cancel();
      await tester.pumpAndSettle();
    });

    testWidgets('a silent hold past 3 s says release stops',
        (tester) async {
      await pumpHost(tester);
      final hold = await _press(tester);
      await tester.pump(const Duration(milliseconds: 2900));
      expect(find.text('Release for hands-free'), findsOneWidget);
      await tester.pump(const Duration(milliseconds: 200));
      expect(find.text('Release to stop'), findsOneWidget);
      await hold.cancel();
      await tester.pumpAndSettle();
    });

    testWidgets('a live run that ends during the hold ignores the release',
        (tester) async {
      final engines = await pumpHost(tester, live: true);
      final hold = await _press(tester);
      engines.last!.emit(const DictationText('hi'));
      engines.last!.emit(const DictationDone());
      await tester.pump(const Duration(milliseconds: 1200));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'dispose']);
    });

    // A first-use permission prompt can cancel the finger while the engine
    // starts. Discarding then would drop the first recording after a grant.
    testWidgets('a cancel while starting keeps the run hands-free',
        (tester) async {
      final gate = Completer<void>();
      final engines = await pumpHost(tester, gate: gate);
      final hold = await _press(tester);
      await hold.cancel();
      gate.complete();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    });

    testWidgets('a finger that lifts while starting gives hands-free',
        (tester) async {
      final gate = Completer<void>();
      final engines = await pumpHost(tester, gate: gate);
      final hold = await _press(tester);
      await hold.up();
      gate.complete();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    });

    testWidgets('a pointer cancel during a hold discards', (tester) async {
      final engines = await pumpHost(tester);
      final hold = await _press(tester);
      await hold.cancel();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'dispose']);
    });

    testWidgets('holding the mic inside a scrollable does not scroll it',
        (tester) async {
      final scroll = ScrollController();
      addTearDown(scroll.dispose);
      final c = TextEditingController();
      addTearDown(c.dispose);
      final (engines, _) = await _pump(tester, scroll: scroll);

      final hold = await _press(tester);
      for (var i = 0; i < 10; i++) {
        await hold.moveBy(const Offset(0, -10));
        await tester.pump();
      }
      expect(scroll.offset, 0);
      await hold.up();
      await tester.pump();
      expect(engines.calls, ['start']);
    });

    testWidgets('the clock does not move when the trash appears',
        (tester) async {
      await pumpHost(tester);
      final hold = await _press(tester);
      final held = tester.getRect(find.byKey(const Key('voice-clock'))).left;
      // A pulsing dot holds the trash's place while the finger is down.
      final dot = find.byKey(const Key('voice-hold-dot'));
      expect(dot, findsOneWidget);
      expect(tester.getRect(dot).right, lessThanOrEqualTo(held));
      await hold.up(); // under a second: hands-free, the trash appears
      await tester.pump();
      expect(dot, findsNothing);
      expect(find.byKey(const Key('voice-cancel')), findsOneWidget);
      expect(tester.getRect(find.byKey(const Key('voice-clock'))).left, held);
    });

    testWidgets('the trash discards a hands-free recording', (tester) async {
      final engines = await pumpHost(tester);
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('voice-cancel')));
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'dispose']);
      expect(find.text('chip'), findsOneWidget);
    });

    testWidgets('leaving mid-recording turns the mic off', (tester) async {
      final engines = await pumpHost(tester);
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
      await tester.pumpWidget(const SizedBox());
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'dispose']);
    });

    testWidgets('leaving while the engine starts turns the mic off',
        (tester) async {
      final gate = Completer<void>();
      final engines = await pumpHost(tester, gate: gate);
      final hold = await _press(tester);
      await tester.pumpWidget(const SizedBox());
      gate.complete();
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'dispose']);
    });

    testWidgets('a right-click on the mic records nothing', (tester) async {
      final engines = await pumpHost(tester);
      await tester.tap(find.byKey(_mic),
          kind: PointerDeviceKind.mouse, buttons: kSecondaryMouseButton);
      await tester.pumpAndSettle();
      expect(engines.calls, isEmpty);
    });

    testWidgets('Space on the focused mic toggles recording', (tester) async {
      final engines = await pumpHost(tester);
      await tester.tap(find.byKey(_field));
      await tester.sendKeyEvent(LogicalKeyboardKey.tab);
      await tester.pump();
      final button = tester.widget<IconButton>(find.descendant(
          of: find.byKey(_mic), matching: find.byType(IconButton)));
      expect(button.statesController!.value, contains(WidgetState.focused));

      await tester.sendKeyEvent(LogicalKeyboardKey.space);
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
      await tester.sendKeyEvent(LogicalKeyboardKey.space);
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
    });

    testWidgets('a screen reader tap toggles recording', (tester) async {
      final engines = await pumpHost(tester);
      void semanticTap() =>
          tester.widget<Semantics>(find.byKey(_mic)).properties.onTap!();

      semanticTap();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
      expect(find.byKey(const Key('voice-cancel')), findsOneWidget);

      semanticTap();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'stop', 'dispose']);
    });
  });

  group('text', () {
    Future<(_Engines, TextEditingController)> pumpHost(
      WidgetTester tester, {
      bool live = false,
      String transcript = '',
      String text = '',
      _FakePacks? packs,
    }) =>
        _pump(tester,
            engines: _Engines(live: live, transcript: transcript),
            text: text,
            packs: packs);

    Future<TestGesture> holdMic(WidgetTester tester) =>
        _press(tester, const Duration(milliseconds: 1100));

    testWidgets('a transcript lands at the cursor after stop', (tester) async {
      final (_, c) = await pumpHost(tester, transcript: 'two', text: 'one');

      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();

      expect(c.text, 'one two');
      expect(find.byKey(const Key('voice-message')), findsNothing);
    });

    testWidgets('an empty transcript says no speech was heard',
        (tester) async {
      final (_, c) = await pumpHost(tester, text: 'one');

      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();

      expect(c.text, 'one');
      expect(find.text('No speech detected'), findsOneWidget);
    });

    testWidgets('live text replaces itself, and a pause ends the run',
        (tester) async {
      final (engines, c) = await pumpHost(tester, live: true, text: 'one');

      final hold = await holdMic(tester);
      engines.last!.emit(const DictationText('two'));
      await tester.pump();
      expect(c.text, 'one two');
      engines.last!.emit(const DictationText('two three'));
      await tester.pump();
      expect(c.text, 'one two three');
      // No meter for a live engine: the field shows the progress.
      expect(find.byType(LevelMeter), findsNothing);

      engines.last!.emit(const DictationDone());
      await tester.pumpAndSettle();
      expect(c.text, 'one two three');
      expect(find.byKey(const Key('voice-clock')), findsNothing);

      // The finger lifting after the run ended does nothing more.
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start', 'dispose']);
      expect(c.text, 'one two three');
    });

    testWidgets('the trash takes the live text back out', (tester) async {
      final (engines, c) = await pumpHost(tester, live: true, text: 'one');

      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      engines.last!.emit(const DictationText('two'));
      await tester.pump();
      expect(c.text, 'one two');

      await tester.tap(find.byKey(const Key('voice-cancel')));
      await tester.pumpAndSettle();

      expect(c.text, 'one');
      expect(engines.calls, ['start', 'dispose']);
    });

    testWidgets('typing during a live run ends it and keeps the typing',
        (tester) async {
      final (engines, c) = await pumpHost(tester, live: true);

      final hold = await holdMic(tester);
      engines.last!.emit(const DictationText('two'));
      await tester.pump();
      c.text = 'two!';
      await tester.pump();
      expect(engines.calls, ['start', 'dispose']);

      await hold.up();
      await tester.pumpAndSettle();
      expect(c.text, 'two!');
    });

    testWidgets('a failed run shows its error', (tester) async {
      final (engines, _) = await pumpHost(tester, live: true);

      final hold = await holdMic(tester);
      engines.last!.emit(const DictationFailed('recognizer busy'));
      await tester.pumpAndSettle();
      await hold.up();
      await tester.pumpAndSettle();

      expect(find.text('recognizer busy'), findsOneWidget);
      expect(find.byKey(const Key('voice-message-action')), findsNothing);
    });

    testWidgets('a missing speech pack offers its download', (tester) async {
      final packs = _FakePacks();
      final (engines, _) = await pumpHost(tester, live: true, packs: packs);

      final hold = await holdMic(tester);
      engines.last!.emit(const DictationFailed(SpeechPackMissing('bn-BD')));
      await tester.pumpAndSettle();
      await hold.up();
      await tester.pumpAndSettle();
      expect(
        find.text('Speech pack for bn-BD is not installed'),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const Key('voice-message-action')));
      await tester.pumpAndSettle();

      expect(packs.downloads, ['bn-BD']);
      expect(
        find.text('Downloading the speech pack. Try again when it finishes.'),
        findsOneWidget,
      );
      expect(find.byKey(const Key('voice-message-action')), findsNothing);
    });

    testWidgets('no download is offered where packs cannot be installed',
        (tester) async {
      final (engines, _) = await pumpHost(
        tester,
        live: true,
        packs: _FakePacks(available: false),
      );

      final hold = await holdMic(tester);
      engines.last!.emit(const DictationFailed(SpeechPackMissing('bn-BD')));
      await tester.pumpAndSettle();
      await hold.up();
      await tester.pumpAndSettle();

      expect(
        find.text('Speech pack for bn-BD is not installed'),
        findsOneWidget,
      );
      expect(find.byKey(const Key('voice-message-action')), findsNothing);
    });
  });

  group('errors', () {
    Future<void> pumpDenied(WidgetTester tester) async {
      await _pump(tester, engines: _Engines(denied: true));
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
    }

    testWidgets('a platform start error shows its message', (tester) async {
      await _pump(tester,
          engines: _Engines(
            startError: PlatformException(
                code: 'stt', message: 'Recognizer is not available.'),
          ));
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();

      final error = tester.widget<Text>(find.byKey(const Key('voice-message')));
      expect(error.data, 'Recognizer is not available.');
    });

    testWidgets('show in the status row, not in a snackbar', (tester) async {
      await pumpDenied(tester);

      expect(find.byType(SnackBar), findsNothing);
      final error = tester.widget<Text>(find.byKey(const Key('voice-message')));
      expect(error.data, 'Microphone permission denied');
      expect(find.byIcon(Icons.mic_none), findsOneWidget);
    });

    testWidgets('typing dismisses the error', (tester) async {
      await pumpDenied(tester);
      await tester.enterText(find.byKey(_field), 'hi');
      await tester.pump();
      expect(find.byKey(const Key('voice-message')), findsNothing);
      expect(find.text('chip'), findsOneWidget);
    });

    testWidgets('the trash can dismisses the error', (tester) async {
      await pumpDenied(tester);

      await tester.tap(find.byKey(const Key('voice-cancel')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('voice-message')), findsNothing);
      expect(find.byKey(const Key('voice-cancel')), findsNothing);
    });
  });

  group('toolbar mode', () {
    Future<(_Engines, TextEditingController, List<int>)> pumpBar(
      WidgetTester tester, {
      String text = '',
      bool live = false,
      bool hang = false,
      bool canSend = true,
      String? blockedSendTooltip,
      VoiceStore? store,
      Completer<void>? gate,
    }) async {
      final sent = <int>[];
      final (engines, c) = await _pump(
        tester,
        engines: _Engines(live: live, hang: hang, gate: gate),
        text: text,
        store: store,
        send: VoiceSend(
          onSend: canSend ? () => sent.add(1) : null,
          blockedTooltip: blockedSendTooltip,
        ),
      );
      return (engines, c, sent);
    }

    testWidgets('with no send, the slot stays the mic and records',
        (tester) async {
      final engines = _Engines();
      final c = TextEditingController(text: 'hi');
      addTearDown(c.dispose);
      await tester.pumpWidget(_toolbarHost(await _enabled(), c, engines: engines));
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.mic_none), findsOneWidget);
      expect(find.byIcon(Icons.send), findsNothing);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump();
      expect(engines.calls, ['start']);
      await hold.cancel();
      await tester.pumpAndSettle();
    });

    testWidgets('voice off gives no slot and no status', (tester) async {
      await pumpBar(tester, store: VoiceStore(_MemKv()));
      expect(find.text('chip'), findsOneWidget);
      expect(find.byKey(_mic), findsNothing);
    });

    testWidgets('empty field shows the mic, typed text shows Send',
        (tester) async {
      final (_, c, _) = await pumpBar(tester);
      expect(find.byIcon(Icons.mic_none), findsOneWidget);

      await tester.enterText(find.byKey(_field), 'hi');
      await tester.pump();
      expect(find.byIcon(Icons.send), findsOneWidget);
      expect(find.byIcon(Icons.mic_none), findsNothing);

      c.clear();
      await tester.pump();
      expect(find.byIcon(Icons.mic_none), findsOneWidget);
    });

    testWidgets('a tap on Send calls onSend and records nothing',
        (tester) async {
      final (engines, _, sent) = await pumpBar(tester, text: 'hi');
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      expect(sent, [1]);
      expect(engines.calls, isEmpty);
    });

    testWidgets('a right-click on Send sends nothing', (tester) async {
      final (engines, _, sent) = await pumpBar(tester, text: 'hi');
      await tester.tap(find.byKey(_mic),
          kind: PointerDeviceKind.mouse, buttons: kSecondaryMouseButton);
      await tester.pumpAndSettle();
      expect(sent, isEmpty);
      expect(engines.calls, isEmpty);
    });

    testWidgets('Tab reaches Send and Enter sends', (tester) async {
      final (engines, _, sent) = await pumpBar(tester, text: 'hi');
      await tester.tap(find.byKey(_field));
      await tester.sendKeyEvent(LogicalKeyboardKey.tab);
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.pumpAndSettle();
      expect(sent, [1]);
      expect(engines.calls, isEmpty);
    });

    testWidgets('sending clears a voice message', (tester) async {
      final (_, c, _) = await pumpBar(tester, text: 'hi');
      // A recording that ends with no text leaves a message.
      await tester.longPress(find.byKey(_mic));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      expect(find.text('No speech detected'), findsOneWidget);
      c.clear(); // the host clears the field once it sends
      await tester.pump();
      expect(find.byKey(const Key('voice-message')), findsNothing);
      expect(find.text('chip'), findsOneWidget);
    });

    testWidgets('an edit to text already there clears a voice message',
        (tester) async {
      final (_, c, _) = await pumpBar(tester, text: 'hi');
      await tester.longPress(find.byKey(_mic));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(_mic));
      await tester.pumpAndSettle();
      expect(find.text('No speech detected'), findsOneWidget);
      c.selection = const TextSelection.collapsed(offset: 0);
      await tester.pump();
      expect(find.text('No speech detected'), findsOneWidget);
      await tester.enterText(find.byKey(_field), 'hi there');
      await tester.pump();
      expect(find.byKey(const Key('voice-message')), findsNothing);
    });

    testWidgets('a tap on a disabled Send shows its tooltip, then hides it',
        (tester) async {
      await pumpBar(tester,
          text: 'hi',
          canSend: false,
          blockedSendTooltip: 'Wait for idle to send');
      await tester.tap(find.byKey(_mic));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.text('Wait for idle to send'), findsOneWidget);
      await tester.pump(const Duration(seconds: 2));
      await tester.pumpAndSettle();
      expect(find.text('Wait for idle to send'), findsNothing);
    });

    testWidgets('a disabled Send with no tooltip shows nothing on tap',
        (tester) async {
      await pumpBar(tester, text: 'hi', canSend: false);
      await tester.tap(find.byKey(_mic));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(Tooltip), findsNothing);
      expect(find.text('Send'), findsNothing);
    });

    testWidgets('a disabled Send tells screen readers why', (tester) async {
      final handle = tester.ensureSemantics();
      await pumpBar(tester,
          text: 'hi',
          canSend: false,
          blockedSendTooltip: 'Wait for idle to send');
      expect(tester.getSemantics(find.byKey(_mic)),
          containsSemantics(label: 'Send', hint: 'Wait for idle to send'));
      handle.dispose();
    });

    testWidgets('a mouse over the slot shows no tooltip', (tester) async {
      await pumpBar(tester,
          text: 'hi',
          canSend: false,
          blockedSendTooltip: 'Wait for idle to send');
      final mouse = await tester.createGesture(kind: PointerDeviceKind.mouse);
      addTearDown(mouse.removePointer);
      await mouse.addPointer(location: Offset.zero);
      await mouse.moveTo(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(seconds: 1));
      expect(find.text('Wait for idle to send'), findsNothing);
    });

    testWidgets('clearing the field while a finger is on Send cancels the press',
        (tester) async {
      final (engines, c, sent) = await pumpBar(tester, text: 'hi');
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      c.clear();
      await tester.pump(const Duration(milliseconds: 600));
      expect(engines.calls, isEmpty);
      await hold.up();
      await tester.pumpAndSettle();
      expect(sent, isEmpty);
      expect(engines.calls, isEmpty);
    });

    testWidgets('Send turns into the mic as soon as a Send hold starts',
        (tester) async {
      final gate = Completer<void>();
      final (engines, _, _) = await pumpBar(tester, text: 'hi', gate: gate);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(milliseconds: 600));
      expect(engines.calls, ['start']); // still starting
      expect(find.byIcon(Icons.send), findsNothing);
      gate.complete();
      await hold.cancel();
      await tester.pumpAndSettle();
    });

    testWidgets('Send does not come back while the engine starts',
        (tester) async {
      final gate = Completer<void>();
      final (engines, _, sent) =
          await pumpBar(tester, text: 'hi', gate: gate);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(milliseconds: 600)); // starting
      await hold.up();
      await tester.pump();
      expect(find.byIcon(Icons.send), findsNothing);
      await tester.tap(find.byKey(_mic));
      await tester.pump();
      expect(sent, isEmpty);
      gate.complete();
      await tester.pumpAndSettle();
      expect(engines.calls, ['start']);
    });

    testWidgets('a new controller sets the slot from its own text',
        (tester) async {
      await pumpBar(tester, text: 'hi');
      expect(find.byIcon(Icons.send), findsOneWidget);
      final empty = TextEditingController();
      addTearDown(empty.dispose);
      await tester.pumpWidget(
          _toolbarHost(await _enabled(), empty, send: VoiceSend(onSend: () {})));
      await tester.pump();
      expect(find.byIcon(Icons.mic_none), findsOneWidget);
    });

    testWidgets('a hold on Send records after the long-press timeout',
        (tester) async {
      final (engines, _, sent) = await pumpBar(tester, text: 'hi');
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(milliseconds: 400));
      expect(engines.calls, isEmpty);
      await tester.pump(const Duration(milliseconds: 200));
      expect(engines.calls, ['start']);
      await hold.up();
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
      expect(sent, isEmpty);
    });

    testWidgets('a hold on a disabled Send still records', (tester) async {
      final (engines, _, _) =
          await pumpBar(tester, text: 'hi', canSend: false);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(milliseconds: 600));
      expect(engines.calls, ['start']);
      await hold.up();
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    });

    testWidgets('a Send hold times from the recording start', (tester) async {
      final (engines, _, _) = await pumpBar(tester, text: 'hi');
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(milliseconds: 600)); // starts
      for (var i = 0; i < 2; i++) {
        engines.last!.emitLevel(0.5);
        await tester.pump(const Duration(milliseconds: 200));
      }
      await tester.pump(const Duration(milliseconds: 400));
      // 1.4 s on Send, but 0.9 s of it is recording: still under a second.
      await hold.up();
      await tester.pump();
      expect(engines.calls, ['start']);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
    });

    testWidgets('sliding off Send before the timeout does nothing',
        (tester) async {
      final (engines, _, sent) = await pumpBar(tester, text: 'hi');
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await hold.moveBy(const Offset(-40, 0));
      await tester.pump(const Duration(milliseconds: 600));
      await hold.up();
      await tester.pumpAndSettle();
      expect(engines.calls, isEmpty);
      expect(sent, isEmpty);
    });

    testWidgets('recording replaces the chip with the status', (tester) async {
      await pumpBar(tester);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump();
      expect(find.text('chip'), findsNothing);
      expect(find.byKey(const Key('voice-toolbar-status')), findsOneWidget);
      expect(find.text('Release for hands-free'), findsOneWidget);

      await hold.up();
      await tester.pump();
      expect(find.byKey(const Key('voice-cancel')), findsOneWidget);
      expect(find.byIcon(Icons.stop_circle), findsOneWidget);
      expect(tester.getRect(find.byKey(const Key('voice-cancel'))).right,
          lessThanOrEqualTo(
              tester.getRect(find.byKey(const Key('voice-clock'))).left));
      await tester.tap(find.byKey(const Key('voice-cancel')));
      await tester.pumpAndSettle();
      expect(find.text('chip'), findsOneWidget);
    });

    testWidgets('live text during a recording keeps the recording slot',
        (tester) async {
      final (engines, _, _) = await pumpBar(tester, live: true);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump();
      engines.last!.emit(const DictationText('hello'));
      await tester.pump();
      expect(find.byIcon(Icons.mic), findsOneWidget);
      expect(find.byIcon(Icons.send), findsNothing);
      await hold.cancel();
      await tester.pumpAndSettle();
    });

    testWidgets('a tap while transcribing sends nothing', (tester) async {
      final (engines, _, sent) = await pumpBar(tester, text: 'hi', hang: true);
      final hold = await tester.startGesture(tester.getCenter(find.byKey(_mic)));
      await tester.pump(const Duration(milliseconds: 600));
      await hold.up(); // hands-free
      await tester.pump();
      await tester.tap(find.byKey(_mic)); // stop
      await tester.pump();
      expect(engines.calls, ['start', 'stop']);
      expect(find.byKey(const Key('voice-status')), findsOneWidget);
      await tester.tap(find.byKey(_mic));
      await tester.pump();
      expect(sent, isEmpty);
    });

  });

  group('LevelMeter', () {
    // The spawn dialog is an AlertDialog, which sizes its content with
    // IntrinsicWidth.
    testWidgets('lays out inside IntrinsicWidth', (tester) async {
      await tester.pumpWidget(const MaterialApp(
        home: Scaffold(
          body: IntrinsicWidth(
            child: Row(children: [Expanded(child: LevelMeter(levels: [0.5]))]),
          ),
        ),
      ));
      expect(tester.takeException(), isNull);
    });

    testWidgets('fills the width it is given', (tester) async {
      await tester.pumpWidget(const MaterialApp(
        home: Scaffold(
          body: Center(
            child: SizedBox(width: 300, child: LevelMeter(levels: [0.5])),
          ),
        ),
      ));
      expect(tester.getSize(find.byType(LevelMeter)).width, 300);
    });
  });

  group('formatClock', () {
    test('reads as m:ss with a zero-padded seconds field', () {
      expect(formatClock(Duration.zero), '0:00');
      expect(formatClock(const Duration(seconds: 7)), '0:07');
      expect(formatClock(const Duration(seconds: 59)), '0:59');
      expect(formatClock(const Duration(seconds: 60)), '1:00');
      expect(formatClock(const Duration(minutes: 2, seconds: 5)), '2:05');
      expect(formatClock(const Duration(minutes: 12, seconds: 34)), '12:34');
    });
  });

  group('meterLevel', () {
    test('anchors silence at -45 dBFS and clips at 0', () {
      expect(meterLevel(0), 1.0);
      expect(meterLevel(-45), 0.0);
      expect(meterLevel(-22.5), closeTo(0.5, 0.001));
    });

    test('clamps readings outside the window', () {
      expect(meterLevel(-160), 0.0); // digital silence
      expect(meterLevel(5), 1.0); // over-driven
    });

    test('a non-finite reading is silence, not a crash', () {
      expect(meterLevel(double.negativeInfinity), 0.0);
      expect(meterLevel(double.nan), 0.0);
    });
  });
}
