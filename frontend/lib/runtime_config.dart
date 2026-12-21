import 'runtime_config_stub.dart'
    if (dart.library.io) 'runtime_config_io.dart'
    if (dart.library.js_interop) 'runtime_config_web.dart';

/// 启动时注入的应用服务器配置。
/// Web 读 window.MSP_CONFIG(env.js);桌面读进程环境变量
/// MSP_SERVER_URL / MSP_ADMIN_KEY;未配置时为空。
/// 字段非空即视为"启动 env 强制写死":登录页免填该字段;
/// 地址(同源可空)与密钥均已知时跳过登录界面。
class MspRuntimeConfig {
  const MspRuntimeConfig({this.serverUrl = '', this.adminKey = ''});

  final String serverUrl;
  final String adminKey;

  bool get lockedUrl => serverUrl.isNotEmpty;
  bool get lockedKey => adminKey.isNotEmpty;

  static const empty = MspRuntimeConfig();

  static MspRuntimeConfig platform() => readPlatformConfig();
}
