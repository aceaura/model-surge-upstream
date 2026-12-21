/// 服务地址与管理密钥的本机持久化。
library;

import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

class Settings {
  const Settings({
    required this.baseUrl,
    required this.adminKey,
    this.rememberMe = true,
  });

  final String baseUrl;
  final String adminKey;
  final bool rememberMe;

  bool get complete => adminKey.isNotEmpty && (kIsWeb || baseUrl.isNotEmpty);

  static const empty = Settings(baseUrl: '', adminKey: '');
}

class SettingsStore {
  static const _baseUrlKey = 'msu.base_url';
  static const _adminKeyKey = 'msu.admin_key';

  Future<Settings> load() async {
    final prefs = await SharedPreferences.getInstance();
    return Settings(
      baseUrl: prefs.getString(_baseUrlKey) ?? '',
      adminKey: prefs.getString(_adminKeyKey) ?? '',
    );
  }

  Future<void> save(Settings settings) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_baseUrlKey, settings.baseUrl);
    await prefs.setString(_adminKeyKey, settings.adminKey);
  }

  Future<void> clear() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(_baseUrlKey);
    await prefs.remove(_adminKeyKey);
  }
}

/// mask 用于界面显示密钥：短值全掩，长值保留前后各 4 位。
/// 与服务端脱敏规则一致，避免同一密钥在两处显示不同。
String mask(String value) {
  if (value.isEmpty) return '';
  if (value.length <= 8) return '***';
  return '${value.substring(0, 4)}***${value.substring(value.length - 4)}';
}
