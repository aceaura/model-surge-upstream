import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msu_admin/main.dart';
import 'package:msu_admin/settings_store.dart';
import 'package:msu_admin/theme.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'egress_test_support.dart';

class _TestSettingsStore extends SettingsStore {
  @override
  Future<Settings> load() async => const Settings(
    baseUrl: 'http://127.0.0.1:8080',
    adminKey: 'adm',
  );

  @override
  Future<void> save(Settings settings) async {}
}

void main() {
  testWidgets('侧栏网络分组包含出口代理与代理订阅并可点击切页', (tester) async {
    SharedPreferences.setMockInitialValues(const {});
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = egressClient((request) async {
      final path = request.url.path;
      if (path == '/admin/accounts') return egressJson({'accounts': []});
      if (path == '/admin/providers') return egressJson({'providers': []});
      if (path == '/admin/models') return egressJson({'models': []});
      if (path == '/admin/chat/sessions') return egressJson({'sessions': []});
      if (path == '/admin/logs') {
        return egressJson({'entries': [], 'next': 0});
      }
      if (path == '/admin/proxy-settings') {
        return egressJson({
          'settings': {'api_key': 'k', 'port': 12344, 'lan_open': false},
        });
      }
      if (path == '/admin/egress/proxies') {
        return egressJson({'proxies': []});
      }
      if (path == '/admin/egress/subscriptions') {
        return egressJson({'subscriptions': []});
      }
      if (path == '/admin/egress/status') {
        return egressJson({'state': 'disabled', 'version': ''});
      }
      if (path == '/admin/usage/summary') {
        return egressJson({
          'requests': 0,
          'success': 0,
          'input_tokens': 0,
          'output_tokens': 0,
          'cache_read_tokens': 0,
          'cache_write_tokens': 0,
          'real_total_tokens': 0,
          'cache_hit_rate': 0,
        });
      }
      if (path == '/admin/usage/trend') {
        return egressJson({'granularity': 'hour', 'buckets': []});
      }
      if (path == '/admin/usage/logs') {
        return egressJson({'logs': [], 'total': 0});
      }
      if (path == '/admin/usage/accounts') {
        return egressJson({'accounts': []});
      }
      if (path == '/admin/usage/models') {
        return egressJson({'models': []});
      }
      return egressJson(const {});
    });
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _TestSettingsStore(), client: client),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('管理'), findsOneWidget);
    expect(find.text('网络'), findsOneWidget);
    expect(find.text('系统'), findsOneWidget);
    expect(find.text('出口代理'), findsOneWidget);
    expect(find.text('代理订阅'), findsOneWidget);

    await tester.tap(find.text('出口代理'));
    await tester.pumpAndSettle();
    expect(find.text('出口代理'), findsNWidgets(2));
    expect(find.textContaining('为每个上游账号选择独立出口'), findsOneWidget);

    await tester.tap(find.text('代理订阅'));
    await tester.pumpAndSettle();
    expect(find.text('Mihomo 核心 · 未启用'), findsOneWidget);
    expect(find.text('仅本应用使用 · 未修改系统代理'), findsOneWidget);

    await tester.tap(find.text('设置'));
    await tester.pumpAndSettle();
    expect(find.text('代理服务'), findsOneWidget);
  });
}
