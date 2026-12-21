import 'dart:js_interop';

import 'runtime_config.dart';

extension type _JsConfig(JSObject _) implements JSObject {
  external String? get serverUrl;
  external String? get adminKey;
}

@JS('MSP_CONFIG')
external _JsConfig? get _config;

MspRuntimeConfig readPlatformConfig() {
  final config = _config;
  if (config == null) return MspRuntimeConfig.empty;
  return MspRuntimeConfig(
    serverUrl: config.serverUrl ?? '',
    adminKey: config.adminKey ?? '',
  );
}
