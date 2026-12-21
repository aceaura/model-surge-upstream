import 'dart:typed_data';

import 'image_source.dart';

Future<PendingImage?> runImageCompression(
  PendingImage source,
  PendingImage? Function(Uint8List) compress,
) async => compress(source.bytes);
