import 'dart:isolate';
import 'dart:typed_data';

import 'image_source.dart';

Future<PendingImage?> runImageCompression(
  PendingImage source,
  PendingImage? Function(Uint8List) compress,
) {
  return Isolate.run(() => compress(source.bytes));
}
