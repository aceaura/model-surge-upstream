import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

Future<void> bootstrapWindow(String title) async {
  await windowManager.ensureInitialized();
  await windowManager.waitUntilReadyToShow(
    WindowOptions(
      size: const Size(1180, 760),
      minimumSize: const Size(900, 600),
      title: title,
      titleBarStyle: TitleBarStyle.normal,
    ),
    () async {
      await windowManager.show();
      await windowManager.focus();
    },
  );
}
