import 'dart:async';
import 'dart:typed_data';

import 'package:argus/core/result.dart';
import 'package:argus/data/session_repository.dart';
import 'package:argus/state/draft_images.dart';
import 'package:argus/state/image_attach.dart';
import 'package:argus/state/prompt_drafts.dart';
import 'package:argus/transport/jsonrpc.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import '../support/fake_session_repository.dart';
import '../support/tiny_png.dart';

const sid = 'n:%1';

class _Repo extends FakeSessionRepository with RecordingImageRepo {}

ProviderContainer _container(_Repo repo) {
  final c = ProviderContainer(
    overrides: [sessionRepositoryProvider.overrideWithValue(repo)],
  );
  addTearDown(c.dispose);
  return c;
}

Future<void> _settle() => Future<void>.delayed(Duration.zero);

void main() {
  test('add starts an upload and becomes ready with the id', () async {
    final repo = _Repo();
    final c = _container(repo);
    final n = c.read(draftImagesProvider.notifier).add(sid, tinyPng);
    expect(n, 1);
    expect(c.read(draftImagesProvider)[sid]!.images[1]!.state,
        DraftImageState.uploading);
    await _settle();
    final im = c.read(draftImagesProvider)[sid]!.images[1]!;
    expect(im.state, DraftImageState.ready);
    expect(im.uploadId, 'u1');
  });

  test('a non-image or oversize pick fails without upload', () async {
    final repo = _Repo();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    final heic = nt.add(
        sid, Uint8List.fromList([0, 0, 0, 0x18, ...'ftypheic'.codeUnits]));
    final big = nt.add(
        sid, Uint8List(maxImageBytes + 1)..setAll(0, [0xFF, 0xD8, 0xFF]));
    await _settle();
    final imgs = c.read(draftImagesProvider)[sid]!.images;
    expect(imgs[heic]!.state, DraftImageState.failed);
    expect(imgs[heic]!.error, 'not a PNG, JPEG, GIF, or WebP image');
    expect(imgs[big]!.state, DraftImageState.failed);
    expect(imgs[big]!.error, 'image is over 8 MiB');
    expect(repo.uploads, isEmpty);
  });

  test('a failed upload marks the image failed with the error', () async {
    final repo = _Repo()..uploadResult = Result.error(Exception('offline'));
    final c = _container(repo);
    c.read(draftImagesProvider.notifier).add(sid, tinyPng);
    await _settle();
    final im = c.read(draftImagesProvider)[sid]!.images[1]!;
    expect(im.state, DraftImageState.failed);
    expect(im.error, contains('offline'));
  });

  test('send waits for an upload in progress', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    final sent = nt.send(sid, 'look ${imageChar(1)}');
    await _settle();
    expect(repo.imageSends, isEmpty);
    expect(c.read(draftImagesProvider)[sid]!.phase, ImageSendPhase.waiting);
    repo.hold!.complete();
    final r = await sent;
    expect(r, isA<Ok<String?>>());
    final (id, text, ids) = repo.imageSends.single;
    expect(id, sid);
    expect(text, 'look [Image #1]');
    expect(ids, ['u1']);
  });

  test('send stops on a failed upload', () async {
    final repo = _Repo()..uploadResult = Result.error(Exception('offline'));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    final r = await nt.send(sid, 'look ${imageChar(1)}');
    expect((r as Error).error.toString(), contains('offline'));
    expect(repo.imageSends, isEmpty);
    expect(c.read(draftImagesProvider)[sid]!.phase, isNull);
  });

  test('4040 re-uploads and retries once', () async {
    final repo = _Repo()
      ..sendResults.add(const Result.error(RpcError(4040, 'unknown upload')));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    final r = await nt.send(sid, 'look ${imageChar(1)}');
    expect(r, isA<Ok<String?>>());
    expect(repo.uploads.length, 2);
    expect(repo.imageSends.map((s) => s.$3), [
      ['u1'],
      ['u2'],
    ]);
  });

  test('a second 4040 fails and marks images stale', () async {
    final repo = _Repo()
      ..sendResults.addAll([
        const Result.error(RpcError(4040, 'unknown upload')),
        const Result.error(RpcError(4040, 'unknown upload')),
      ]);
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    final r = await nt.send(sid, 'look ${imageChar(1)}');
    expect(r, isA<Error<String?>>());
    expect(repo.imageSends.length, 2);
    final st = c.read(draftImagesProvider)[sid]!;
    expect(st.images[1]!.state, DraftImageState.stale);
    expect(st.phase, isNull);
  });

  test('another failure marks images stale and the next send uploads again',
      () async {
    final repo = _Repo()
      ..sendResults.add(const Result.error(RpcError(-32600, 'session is busy')));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    final first = await nt.send(sid, 'look ${imageChar(1)}');
    expect((first as Error).error.toString(), contains('busy'));
    expect(c.read(draftImagesProvider)[sid]!.images[1]!.state,
        DraftImageState.stale);
    expect(c.read(draftImagesProvider)[sid]!.sendError, contains('busy'));
    final second = await nt.send(sid, 'look ${imageChar(1)}');
    expect(second, isA<Ok<String?>>());
    expect(repo.uploads.length, 2);
    expect(repo.imageSends.last.$3, ['u2']);
  });

  test('success clears the images and the text draft', () async {
    final repo = _Repo()..sendResults.add(const Result.ok('only 0 of 1'));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    final text = 'look ${imageChar(1)}';
    c.read(promptDraftsProvider.notifier).set(sid, text);
    nt.add(sid, tinyPng);
    final r = await nt.send(sid, text);
    expect((r as Ok<String?>).value, 'only 0 of 1');
    expect(nt.of(sid).images, isEmpty);
    expect(c.read(promptDraftsProvider.notifier).get(sid), '');
    expect(nt.takeNotices(sid).warning, 'only 0 of 1');
    expect(nt.takeNotices(sid).warning, isNull);
  });

  test('send completes after the composer is disposed', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    c.read(promptDraftsProvider.notifier).set(sid, 'x ${imageChar(1)}');
    nt.add(sid, tinyPng);
    // The caller drops the future, as a disposed composer does.
    unawaited(nt.send(sid, 'x ${imageChar(1)}'));
    repo.hold!.complete();
    await _settle();
    await _settle();
    expect(repo.imageSends.single.$2, 'x [Image #1]');
    expect(nt.of(sid).images, isEmpty);
    expect(c.read(promptDraftsProvider.notifier).get(sid), '');
  });

  test('colliding typed marker blocks the send', () async {
    final repo = _Repo();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    final r = await nt.send(sid, '[Image #1] vs ${imageChar(1)}');
    expect((r as Error).error.toString(), contains('[Image #1]'));
    expect(repo.imageSends, isEmpty);
  });

  test('a second send while one is in progress is refused', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    final first = nt.send(sid, 'a ${imageChar(1)}');
    final second = await nt.send(sid, 'a ${imageChar(1)}');
    expect((second as Error).error.toString(), contains('in progress'));
    repo.hold!.complete();
    await first;
    expect(repo.imageSends.length, 1);
  });

  test('retry uploads a failed image again', () async {
    final repo = _Repo()..uploadResult = Result.error(Exception('offline'));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    repo.uploadResult = null;
    nt.retry(sid, 1);
    await _settle();
    expect(nt.of(sid).images[1]!.state, DraftImageState.ready);
    expect(nt.of(sid).images[1]!.uploadId, 'u2');
  });

  test('remove during an upload does not bring the image back', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    nt.remove(sid, 1);
    repo.hold!.complete();
    await _settle();
    expect(nt.of(sid).images, isEmpty);
  });

  test('numbers keep growing after a remove', () {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    nt.remove(sid, 1);
    expect(nt.add(sid, tinyPng), 2);
  });

  test('retain drops sessions that left', () {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    nt.add('n:%2', tinyPng);
    nt.retain(['n:%2']);
    expect(c.read(draftImagesProvider).keys, ['n:%2']);
  });

  test('send clears the phase if the images vanish mid-send', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    final sent = nt.send(sid, 'a ${imageChar(1)}');
    nt.retain(const []);
    repo.hold!.complete();
    final r = await sent;
    expect(r, isA<Error<String?>>());
    expect(nt.of(sid).phase, isNull);
    expect(repo.imageSends, isEmpty);
  });

  test('an upload failure while waiting is stored as sendError', () async {
    final repo = _Repo()
      ..hold = Completer<void>()
      ..uploadResult = Result.error(Exception('offline'));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    final sent = nt.send(sid, 'a ${imageChar(1)}');
    repo.hold!.complete();
    await sent;
    expect(nt.takeNotices(sid).error, contains('offline'));
  });

  test('refusals before the send starts are ImageSendRefused', () async {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    final r = await nt.send(sid, '[Image #1] ${imageChar(1)}');
    expect((r as Error).error, isA<ImageSendRefused>());
    expect(nt.takeNotices(sid).error, isNull);
  });

  test('numbers keep growing after a successful send', () async {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await nt.send(sid, 'a ${imageChar(1)}');
    expect(nt.add(sid, tinyPng), 2);
  });

  test('numbers wrap past the marker range and skip numbers in use', () {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    for (var i = 0; i < maxImageNumber; i++) {
      nt.add(sid, tinyPng);
    }
    for (var n = 2; n <= maxImageNumber; n++) {
      nt.remove(sid, n);
    }
    // 1 is still in the draft, so the next number after the last is 2.
    expect(nt.add(sid, tinyPng), 2);
    expect(imageNumber(imageChar(2).codeUnitAt(0)), 2);
  });

  test('image numbers are unique across sessions', () {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    expect(nt.add('n:%1', tinyPng), 1);
    expect(nt.add('n:%2', tinyPng), 2);
    // A marker pasted from n:%1 names no image of n:%2.
    expect(usedImages(imageChar(1), nt.of('n:%2').images.keys.toSet()), isEmpty);
  });

  test('success keeps text added to the draft during the send', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    final drafts = c.read(promptDraftsProvider.notifier);
    nt.add(sid, tinyPng);
    final text = 'look ${imageChar(1)}';
    drafts.set(sid, text);
    final sent = nt.send(sid, text);
    // Dictation writes to the field while the send waits.
    drafts.set(sid, '$text and more');
    repo.hold!.complete();
    await sent;
    expect(drafts.get(sid), 'look  and more');
  });

  test('a client error does not mark images stale', () async {
    final repo = _Repo()
      ..sendResults.add(Result.error(StateError('not connected')));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    await nt.send(sid, 'a ${imageChar(1)}');
    expect(nt.of(sid).images[1]!.state, DraftImageState.ready);
    expect(nt.of(sid).images[1]!.uploadId, 'u1');
  });

  test('a failed image refuses the send before waiting for others', () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, Uint8List.fromList([1, 2, 3]));
    nt.add(sid, tinyPng);
    final r = await nt.send(sid, '${imageChar(1)} ${imageChar(2)}');
    final e = (r as Error).error;
    expect(e, isA<ImageSendRefused>());
    expect(e.toString(), 'not a PNG, JPEG, GIF, or WebP image');
    expect(nt.of(sid).phase, isNull);
    expect(nt.of(sid).images[2]!.state, DraftImageState.uploading);
    repo.hold!.complete();
  });

  test('the phase is waiting during the 4040 re-upload', () async {
    final repo = _Repo()
      ..holdFrom = 2
      ..hold = Completer<void>()
      ..sendResults.add(const Result.error(RpcError(4040, 'unknown upload')));
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    await _settle();
    final sent = nt.send(sid, 'a ${imageChar(1)}');
    await _settle();
    await _settle();
    expect(repo.uploads.length, 2);
    expect(nt.of(sid).phase, ImageSendPhase.waiting);
    repo.hold!.complete();
    expect(await sent, isA<Ok<String?>>());
  });

  test('a send for a session pruned mid-send does not bring it back',
      () async {
    final repo = _Repo()..hold = Completer<void>();
    final c = _container(repo);
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    final sent = nt.send(sid, 'a ${imageChar(1)}');
    nt.retain(const []);
    repo.hold!.complete();
    await sent;
    expect(c.read(draftImagesProvider).containsKey(sid), isFalse);
  });

  test('dropImages drops the images and keeps the numbering', () {
    final c = _container(_Repo());
    final nt = c.read(draftImagesProvider.notifier);
    nt.add(sid, tinyPng);
    nt.dropImages(sid);
    expect(nt.of(sid).images, isEmpty);
    expect(nt.add(sid, tinyPng), 2);
  });
}
