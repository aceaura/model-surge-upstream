import 'dart:math';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:image/image.dart' as img;
import 'package:msu_admin/attachments/image_compressor.dart';
import 'package:msu_admin/attachments/image_source.dart';

/// 随机噪点图：PNG 几乎压不动，字节数≈原始像素量，用来稳定造超限图。
Uint8List _noisePng(int w, int h, {bool alpha = false}) {
  final rnd = Random(7);
  final image = img.Image(width: w, height: h, numChannels: alpha ? 4 : 3);
  for (var y = 0; y < h; y++) {
    for (var x = 0; x < w; x++) {
      if (alpha) {
        image.setPixelRgba(x, y, rnd.nextInt(256), rnd.nextInt(256),
            rnd.nextInt(256), rnd.nextInt(256));
      } else {
        image.setPixelRgb(x, y, rnd.nextInt(256), rnd.nextInt(256), rnd.nextInt(256));
      }
    }
  }
  return img.encodePng(image);
}

void main() {
  test('oversize PNG compresses to JPEG within limit, dimensions kept', () async {
    final big = _noisePng(1500, 1150);
    expect(big.length, greaterThan(maxImageBytes), reason: '夹具本身必须超限');

    final out = await compressOversize(PendingImage(mime: 'image/png', bytes: big));
    expect(out, isNotNull);
    expect(out!.mime, 'image/jpeg');
    expect(out.bytes.length, lessThanOrEqualTo(maxImageBytes));
    final decoded = img.decodeImage(out.bytes);
    expect(decoded, isNotNull);
    expect(decoded!.width, 1500, reason: '首档保尺寸');
    expect(decoded.height, 1150);
  });

  test('oversize RGBA PNG goes through white-flatten path', () async {
    final big = _noisePng(1200, 1000, alpha: true);
    expect(big.length, greaterThan(maxImageBytes));

    final out = await compressOversize(PendingImage(mime: 'image/png', bytes: big));
    expect(out, isNotNull);
    expect(out!.mime, 'image/jpeg');
    expect(out.bytes.length, lessThanOrEqualTo(maxImageBytes));
    expect(img.decodeImage(out.bytes), isNotNull);
  });

  test('undecodable bytes return null (caller rejects)', () async {
    final junk = Uint8List.fromList(List.filled(maxImageBytes + 1, 0x41));
    final out = await compressOversize(PendingImage(mime: 'image/png', bytes: junk));
    expect(out, isNull);
  });
}