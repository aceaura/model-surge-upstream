import 'dart:io';

Future<String?> findLanAddress({
  required bool Function(String) isVirtualInterface,
  required int Function(String) scoreAddress,
}) async {
  final ifs = await NetworkInterface.list(type: InternetAddressType.IPv4);
  String? best;
  var bestScore = 0;
  for (final i in ifs) {
    if (isVirtualInterface(i.name)) continue;
    for (final a in i.addresses) {
      if (a.isLoopback) continue;
      final score = scoreAddress(a.address);
      if (score > bestScore) {
        best = a.address;
        bestScore = score;
      }
    }
  }
  return best;
}
