import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:image_picker/image_picker.dart';

/// Opens the system photo picker and returns the bytes of each picked image,
/// or an empty list when the user cancels.
typedef PickImages = Future<List<Uint8List>> Function();

// Images over 2048 px are scaled down and re-encoded at quality 85, which keeps
// uploads under the node's 8 MiB limit; Claude scales images to about 1568 px
// anyway. The bytes are checked again with imageTypeError before upload.
// TODO(device-check): record what the picker returns for PNG, GIF, and HEIC.
final pickImagesProvider = Provider<PickImages>(
  (ref) => () async {
    final files = await ImagePicker().pickMultiImage(
      maxWidth: 2048,
      maxHeight: 2048,
      imageQuality: 85,
    );
    return Future.wait([for (final f in files) f.readAsBytes()]);
  },
);
