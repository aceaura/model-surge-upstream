import 'dart:io';

import 'runtime_config.dart';

/// 桌面端启动环境变量预置:MSU_SERVER_URL / MSU_ADMIN_KEY。
/// 未设置时为空配置,登录行为与既往完全一致。
MspRuntimeConfig readPlatformConfig() {
  final env = Platform.environment;
  return MspRuntimeConfig(
    serverUrl: env['MSU_SERVER_URL']?.trim() ?? '',
    adminKey: env['MSU_ADMIN_KEY']?.trim() ?? '',
  );
}
