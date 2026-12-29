import 'dart:async';
import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/result.dart';
import '../data/session_repository.dart';
import '../transport/jsonrpc.dart';
import 'image_attach.dart';
import 'prompt_drafts.dart';

/// The node's error code for an upload id it does not hold (it restarted, or
/// the upload expired).
const _codeUnknownUpload = 4040;

enum DraftImageState {
  uploading,
  ready,

  /// The bytes are kept but the upload id is spent; the next send uploads
  /// again.
  stale,
  failed,
}

/// An image attached to a session's draft as the marker `imageChar(n)`. Its
/// bytes stay in memory so a spent upload can be redone.
class DraftImage {
  const DraftImage({
    required this.n,
    required this.bytes,
    required this.state,
    this.uploadId,
    this.error,
  });

  final int n;
  final Uint8List bytes;
  final DraftImageState state;
  final String? uploadId;
  final String? error;

  /// A failed or spent upload of bytes the node would take.
  bool get canRetry =>
      (state == DraftImageState.failed || state == DraftImageState.stale) &&
      imageTypeError(bytes) == null;

  /// Why the image can't be sent, if it failed.
  String? get failure =>
      state == DraftImageState.failed ? error ?? 'upload failed' : null;
}

enum ImageSendPhase { waiting, sending }

/// A session's draft images and the state of its image send.
class SessionImages {
  const SessionImages({
    this.images = const {},
    this.phase,
    this.sendError,
    this.sendWarning,
  });

  final Map<int, DraftImage> images;

  /// Non-null while a send is in progress.
  final ImageSendPhase? phase;

  /// The last failed send, kept for a composer that was away.
  final String? sendError;

  /// The node's warning from the last send.
  final String? sendWarning;

  SessionImages _with({
    Map<int, DraftImage>? images,
    ImageSendPhase? Function()? phase,
    String? Function()? sendError,
    String? Function()? sendWarning,
  }) => SessionImages(
    images: images ?? this.images,
    phase: phase == null ? this.phase : phase(),
    sendError: sendError == null ? this.sendError : sendError(),
    sendWarning: sendWarning == null ? this.sendWarning : sendWarning(),
  );
}

/// An image send refused or failed, with a message for the user.
class ImageSendError implements Exception {
  const ImageSendError(this.message);
  final String message;

  @override
  String toString() => message;
}

/// A send refused before it started; the store keeps no notice for it.
class ImageSendRefused extends ImageSendError {
  const ImageSendRefused(super.message);
}

String _describe(Object e) => e is RpcError ? e.message : '$e';

/// Draft images by session id, in memory. The image send runs here, not in
/// the composer, so it finishes when the composer goes away.
class DraftImagesNotifier extends Notifier<Map<String, SessionImages>> {
  final _uploads = <(String, int), Future<void>>{};

  /// The number the last added image took, in any session. Numbers are unique
  /// across sessions and not reused until they wrap at maxImageNumber, so a
  /// marker pasted from another session, or brought back by undo, can't name
  /// another image.
  int _lastN = 0;

  @override
  Map<String, SessionImages> build() => const {};

  SessionImages of(String sessionId) =>
      state[sessionId] ?? const SessionImages();

  void _put(String sessionId, SessionImages s) =>
      state = {...state, sessionId: s};

  void _update(
    String sessionId,
    int n,
    DraftImage Function(DraftImage) f,
  ) {
    final s = state[sessionId];
    final im = s?.images[n];
    if (s == null || im == null) return;
    _put(sessionId, s._with(images: {...s.images, n: f(im)}));
  }

  DraftImage _as(
    DraftImage im,
    DraftImageState st, {
    String? uploadId,
    String? error,
  }) => DraftImage(
    n: im.n,
    bytes: im.bytes,
    state: st,
    uploadId: uploadId,
    error: error,
  );

  /// Gives the image the next number, checks its type and size, and starts
  /// its upload if the node would take it. Returns the number.
  int add(String sessionId, Uint8List bytes) {
    final s = of(sessionId);
    final inUse = {for (final e in state.values) ...e.images.keys};
    if (inUse.length >= maxImageNumber) {
      throw StateError('drafts hold at most $maxImageNumber images');
    }
    var n = _lastN;
    do {
      n = n % maxImageNumber + 1;
    } while (inUse.contains(n));
    _lastN = n;
    final err = imageTypeError(bytes);
    final im = DraftImage(
      n: n,
      bytes: bytes,
      state: err == null ? DraftImageState.uploading : DraftImageState.failed,
      error: err,
    );
    _put(sessionId, s._with(images: {...s.images, n: im}));
    if (err == null) _upload(sessionId, n);
    return n;
  }

  Future<void> _upload(String sessionId, int n) {
    final im = state[sessionId]?.images[n];
    if (im == null) return Future.value();
    _update(sessionId, n, (i) => _as(i, DraftImageState.uploading));
    final key = (sessionId, n);
    late final Future<void> f;
    f = () async {
      final r = await ref
          .read(sessionRepositoryProvider)
          .uploadImage(sessionId, im.bytes);
      // Removed, or the draft was cleared and n now names another image.
      final cur = state[sessionId]?.images[n];
      if (cur == null || !identical(cur.bytes, im.bytes)) return;
      switch (r) {
        case Ok(:final value):
          _update(
            sessionId,
            n,
            (i) => _as(i, DraftImageState.ready, uploadId: value),
          );
        case Error(:final error):
          _update(
            sessionId,
            n,
            (i) => _as(i, DraftImageState.failed, error: _describe(error)),
          );
      }
    }();
    _uploads[key] = f;
    f.whenComplete(() {
      if (identical(_uploads[key], f)) _uploads.remove(key);
    });
    return f;
  }

  /// Uploads a failed or stale image again.
  void retry(String sessionId, int n) {
    if (state[sessionId]?.images[n]?.canRetry ?? false) _upload(sessionId, n);
  }

  void remove(String sessionId, int n) {
    final s = state[sessionId];
    if (s == null || !s.images.containsKey(n)) return;
    _put(sessionId, s._with(images: {...s.images}..remove(n)));
  }

  /// Drops the session's images, as a sent draft does.
  void dropImages(String sessionId) {
    final s = state[sessionId];
    if (s == null || s.images.isEmpty) return;
    _put(sessionId, s._with(images: const {}));
  }

  /// Drops sessions whose id is not in [liveIds].
  void retain(Iterable<String> liveIds) => state = retainKeys(state, liveIds);

  /// Sets the phase of a session still in the store; a session pruned mid-send
  /// is not brought back.
  void _setPhase(String sessionId, ImageSendPhase? phase) {
    final s = state[sessionId];
    if (s != null) _put(sessionId, s._with(phase: () => phase));
  }

  Future<void> _awaitUploads(String sessionId, List<int> used) => Future.wait([
    for (final n in used) ?_uploads[(sessionId, n)],
  ]);

  /// Sends [text] with the images whose markers it holds. Waits for uploads in
  /// progress; on an unknown upload id, uploads again and retries once. A
  /// failure after the send starts is also kept as the session's sendError,
  /// for a composer that was away.
  Future<Result<String?>> send(String sessionId, String text) async {
    if (of(sessionId).phase != null) {
      return const Result.error(ImageSendRefused('a send is in progress'));
    }
    final images = of(sessionId).images;
    final used = usedImages(text, images.keys.toSet());
    final hit = collidingMarker(text, used.length);
    if (hit != null) {
      return Result.error(
        ImageSendRefused('"$hit" in the text would be read as an image marker'),
      );
    }
    // An image that already failed fails the send now, before waiting for
    // the others, as the TUI does.
    for (final n in used) {
      if (images[n]!.failure case final f?) {
        return Result.error(ImageSendRefused(f));
      }
    }
    _setPhase(sessionId, ImageSendPhase.waiting);
    Result<String?> r;
    try {
      r = await _send(sessionId, text, used);
    } catch (e) {
      r = Result.error(e);
    }
    // Pruned mid-send (the session left the registry): nothing to update.
    if (!state.containsKey(sessionId)) return r;
    switch (r) {
      case Ok(:final value):
        _put(sessionId, SessionImages(sendWarning: value));
        // Text that reached the draft during the send (dictation) stays,
        // without the sent images' markers.
        final drafts = ref.read(promptDraftsProvider.notifier);
        final now = drafts.get(sessionId);
        if (now.trim() == text.trim()) {
          drafts.clear(sessionId);
        } else {
          drafts.set(sessionId, stripOrphans(now, const {}));
        }
      case Error(:final error):
        // Only an attempt the node answered can have spent the uploads; a
        // send that never reached it leaves them usable.
        final spent = error is RpcError;
        final s = of(sessionId);
        _put(
          sessionId,
          s._with(
            images: {
              for (final e in s.images.entries)
                e.key:
                    spent &&
                        used.contains(e.key) &&
                        e.value.state != DraftImageState.failed
                    ? _as(e.value, DraftImageState.stale)
                    : e.value,
            },
            phase: () => null,
            sendError: () => _describe(error),
          ),
        );
    }
    return r;
  }

  Future<Result<String?>> _send(
    String sessionId,
    String text,
    List<int> used,
  ) async {
    for (final n in used) {
      if (of(sessionId).images[n]?.state == DraftImageState.stale) {
        _upload(sessionId, n);
      }
    }
    await _awaitUploads(sessionId, used);
    if (_unusable(sessionId, used) case final err?) return Result.error(err);

    _setPhase(sessionId, ImageSendPhase.sending);
    final repo = ref.read(sessionRepositoryProvider);
    final wire = buildWireText(text, used);
    List<String> ids() => [
      for (final n in used) of(sessionId).images[n]!.uploadId!,
    ];
    final r = await repo.sendInputWithImages(sessionId, wire, ids());
    if (r case Error(error: RpcError(code: _codeUnknownUpload))) {
      _setPhase(sessionId, ImageSendPhase.waiting);
      await Future.wait([for (final n in used) _upload(sessionId, n)]);
      if (_unusable(sessionId, used) case final err?) return Result.error(err);
      _setPhase(sessionId, ImageSendPhase.sending);
      return repo.sendInputWithImages(sessionId, wire, ids());
    }
    return r;
  }

  /// Why the used images can't be sent now: one failed, or one is gone or has
  /// no upload id (the draft was dropped mid-send).
  ImageSendError? _unusable(String sessionId, List<int> used) {
    final imgs = of(sessionId).images;
    for (final n in used) {
      final im = imgs[n];
      if (im == null) return const ImageSendError('an image was removed');
      if (im.failure case final f?) return ImageSendError(f);
      if (im.uploadId == null) return const ImageSendError('upload failed');
    }
    return null;
  }

  /// Returns and clears the session's last send error and warning.
  ({String? error, String? warning}) takeNotices(String sessionId) {
    final s = state[sessionId];
    if (s == null) return (error: null, warning: null);
    final notices = (error: s.sendError, warning: s.sendWarning);
    if (notices.error != null || notices.warning != null) {
      _put(
        sessionId,
        s._with(sendError: () => null, sendWarning: () => null),
      );
    }
    return notices;
  }
}

final draftImagesProvider =
    NotifierProvider<DraftImagesNotifier, Map<String, SessionImages>>(
      DraftImagesNotifier.new,
    );
