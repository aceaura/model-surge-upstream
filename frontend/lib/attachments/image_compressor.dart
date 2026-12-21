import 'dart:typed_data';

import 'package:image/image.dart' as img;

import 'image_compression_web.dart'
    if (dart.library.io) 'image_compression_io.dart';
import 'image_source.dart';

/// 超限图片自动转 JPEG 压缩（2026-12-01 用户定：粘贴/选图超 4 MB 不再直接
/// 拒，解码后按质量/尺寸阶梯逐档试，压进 maxImageBytes 即入队）。
/// 只有解不开码或压到最低档仍超限才返回 null（调用方按原规则拒收）。
/// IO 解码/编码是 CPU 重活，放 isolate 跑，不卡 UI 线程。
Future<PendingImage?> compressOversize(PendingImage source) {
  return runImageCompression(source, _compress);
}

/// 质量/尺寸阶梯：先保尺寸降质量，再逐步缩尺寸。截图类内容首档
/// （原尺寸 q85）通常就够；噪点类大图靠后续档位兜底。
const _attempts = <(double, int)>[
  (1.0, 85),
  (1.0, 70),
  (0.75, 70),
  (0.5, 70),
  (0.5, 55),
  (0.35, 55),
];

PendingImage? _compress(Uint8List bytes) {
  final decoded = img.decodeImage(bytes);
  if (decoded == null) return null;
  // JPEG 无 alpha 通道：透明底先合成白色，避免压出来黑底。
  final base = decoded.hasAlpha ? _flattenWhite(decoded) : decoded;
  for (final (scale, quality) in _attempts) {
    final frame = scale == 1.0
        ? base
        : img.copyResize(base,
            width: (base.width * scale).round().clamp(1, base.width),
            interpolation: img.Interpolation.average);
    final out = img.encodeJpg(frame, quality: quality);
    if (out.length <= maxImageBytes) {
      return PendingImage(mime: 'image/jpeg', bytes: out);
    }
  }
  return null;
}

img.Image _flattenWhite(img.Image src) {
  final dst = img.Image(width: src.width, height: src.height, numChannels: 3);
  img.fill(dst, color: img.ColorRgb8(255, 255, 255));
  img.compositeImage(dst, src);
  return dst;
}