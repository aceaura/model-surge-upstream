import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/main.dart';
import 'package:msu_admin/pages/autostart_section.dart';
import 'package:msu_admin/pages/settings_hub_page.dart';
import 'package:msu_admin/runtime_config.dart';
import 'package:msu_admin/settings_store.dart';
import 'package:msu_admin/theme.dart';

import 'egress_test_support.dart';

class MemorySettingsStore extends SettingsStore {
  MemorySettingsStore(this.value);

  Settings value;
  var clears = 0;

  @override
  Future<Settings> load() async => value;

  @override
  Future<void> save(Settings settings) async {
    value = settings;
  }

  @override
  Future<void> clear() async {
    clears++;
    value = Settings.empty;
  }
}

ApiClient get _shellClient => egressClient((request) async {
  final path = request.url.path;
  if (path == '/admin/providers') return egressJson({'providers': []});
  if (path == '/admin/accounts') return egressJson({'accounts': []});
  if (path == '/admin/models') return egressJson({'models': []});
  if (path == '/admin/chat/sessions') return egressJson({'sessions': []});
  if (path == '/admin/logs') return egressJson({'entries': [], 'next': 0});
  if (path == '/admin/proxy-settings') {
    return egressJson({
      'settings': {'api_key': 'k', 'port': 12345, 'lan_open': false},
    });
  }
  if (path == '/admin/egress/proxies') return egressJson({'proxies': []});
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
  if (path == '/admin/usage/accounts') return egressJson({'accounts': []});
  if (path == '/admin/usage/models') return egressJson({'models': []});
  return egressJson(const {});
});

Future<void> _pumpShell(
  WidgetTester tester,
  MemorySettingsStore store, {
  MspRuntimeConfig? runtimeConfig,
  bool settle = true,
}) async {
  tester.view.physicalSize = const Size(1400, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: AdminShell(
        store: store,
        client: _shellClient,
        connectionClientFactory: (_) => _shellClient,
        runtimeConfig: runtimeConfig,
      ),
    ),
  );
  if (settle) {
    await tester.pumpAndSettle();
  } else {
    // 主界面常驻轮询 Timer 使 pumpAndSettle 永不返回,改用固定帧推进。
    await _fixedPump(tester);
  }
}

Future<void> _fixedPump(WidgetTester tester) async {
  await tester.pump();
  await tester.pump(const Duration(seconds: 1));
  await tester.pump(const Duration(seconds: 1));
}

Future<void> _pumpSettingsHub(WidgetTester tester) async {
  await pumpEgress(
    tester,
    SettingsHubPage(
      client: _shellClient,
      initial: const Settings(baseUrl: '', adminKey: 'secret'),
      onSaved: (_) async {},
    ),
  );
}

void main() {
  testWidgets('onboarding shows the product logo and title', (tester) async {
    await _pumpShell(tester, MemorySettingsStore(Settings.empty));

    final logo = tester.widget<Image>(find.byType(Image));
    expect((logo.image as AssetImage).assetName, 'assets/logo.png');
    expect(logo.width, 56);
    expect(logo.height, 56);
    expect(find.text('ModelSurge Upstream 配置中心'), findsOneWidget);
    final removedText = kIsWeb
        ? '请输入管理密钥登录。同源部署留空服务地址；独立静态站需填写后端地址。'
        : '首次使用请先填写配置中心地址与管理密钥。';
    expect(find.text(removedText), findsNothing);
    expect(find.byKey(const ValueKey('settings-admin-key')), findsOneWidget);
  });

  group('startup-pinned config', () {
    testWidgets('url and key both pinned skip the sign-in form', (tester) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(
        tester,
        store,
        runtimeConfig: const MspRuntimeConfig(
          serverUrl: 'http://proxy.test:12344',
          adminKey: 'secret',
        ),
        settle: false,
      );

      expect(find.byKey(const ValueKey('nav-accounts')), findsOneWidget);
      expect(find.byKey(const ValueKey('settings-admin-key')), findsNothing);
      expect(find.byKey(const ValueKey('settings-connect')), findsNothing);
    });

    testWidgets('pinned url hides the address field and requires the key', (
      tester,
    ) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(
        tester,
        store,
        runtimeConfig: const MspRuntimeConfig(
          serverUrl: 'http://proxy.test:12344',
        ),
        settle: false,
      );

      expect(find.byKey(const ValueKey('settings-base-url')), findsNothing);
      expect(find.byKey(const ValueKey('settings-admin-key')), findsOneWidget);

      await tester.enterText(
        find.byKey(const ValueKey('settings-admin-key')),
        'secret',
      );
      await tester.tap(find.byKey(const ValueKey('settings-connect')));
      await _fixedPump(tester);

      expect(find.byKey(const ValueKey('nav-accounts')), findsOneWidget);
    });

    testWidgets('pinned key hides the key field and keeps the address field', (
      tester,
    ) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(
        tester,
        store,
        runtimeConfig: const MspRuntimeConfig(adminKey: 'secret'),
        settle: false,
      );

      expect(find.byKey(const ValueKey('settings-admin-key')), findsNothing);
      expect(find.byKey(const ValueKey('settings-base-url')), findsOneWidget);
    }, skip: kIsWeb);
  });

  group('web sign-in', () {
    testWidgets('pinned key with same-origin skips the sign-in form', (
      tester,
    ) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(
        tester,
        store,
        runtimeConfig: const MspRuntimeConfig(adminKey: 'secret'),
        settle: false,
      );

      expect(find.byKey(const ValueKey('nav-accounts')), findsOneWidget);
      expect(find.byKey(const ValueKey('settings-connect')), findsNothing);
    });

    testWidgets('empty base URL signs in same-origin without persisting', (
      tester,
    ) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(tester, store);

      expect(find.byKey(const ValueKey('settings-remember-me')), findsOneWidget);
      expect(
        find.byKey(const ValueKey('settings-remember-me-check')),
        findsNothing,
      );
      await tester.enterText(
        find.byKey(const ValueKey('settings-admin-key')),
        'secret',
      );
      await tester.tap(find.byKey(const ValueKey('settings-connect')));
      await tester.pumpAndSettle();

      expect(store.value.adminKey, isEmpty);
      expect(store.clears, 1);
      expect(find.byKey(const ValueKey('nav-accounts')), findsOneWidget);
    });

    testWidgets('pinned slash signs in same-origin without an address field', (
      tester,
    ) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(
        tester,
        store,
        runtimeConfig: const MspRuntimeConfig(serverUrl: '/'),
        settle: false,
      );

      expect(find.byKey(const ValueKey('settings-base-url')), findsNothing);
      await tester.enterText(
        find.byKey(const ValueKey('settings-admin-key')),
        'secret',
      );
      await tester.tap(find.byKey(const ValueKey('settings-connect')));
      await _fixedPump(tester);

      expect(find.text('请输入有效的 http:// 或 https:// 服务地址'), findsNothing);
      expect(find.byKey(const ValueKey('nav-accounts')), findsOneWidget);
    });

    testWidgets('remember me persists the admin key', (tester) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(tester, store);

      await tester.tap(find.byKey(const ValueKey('settings-remember-me')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('settings-remember-me-check')),
        findsOneWidget,
      );
      await tester.enterText(
        find.byKey(const ValueKey('settings-admin-key')),
        'secret',
      );
      await tester.tap(find.byKey(const ValueKey('settings-connect')));
      await tester.pumpAndSettle();

      expect(store.value.adminKey, 'secret');
      expect(store.clears, 0);
      expect(find.byKey(const ValueKey('nav-accounts')), findsOneWidget);
    });

    testWidgets('settings hub hides desktop autostart', (tester) async {
      await _pumpSettingsHub(tester);
      expect(find.byType(AutostartSection), findsNothing);
    });
  }, skip: !kIsWeb);

  group('desktop sign-in', () {
    testWidgets('no remember-me checkbox and empty base URL is rejected', (
      tester,
    ) async {
      final store = MemorySettingsStore(Settings.empty);
      await _pumpShell(tester, store);

      expect(find.byKey(const ValueKey('settings-remember-me')), findsNothing);
      await tester.enterText(
        find.byKey(const ValueKey('settings-admin-key')),
        'secret',
      );
      await tester.tap(find.byKey(const ValueKey('settings-connect')));
      await tester.pumpAndSettle();

      expect(find.text('请输入有效的 http:// 或 https:// 服务地址'), findsOneWidget);
      expect(store.value.adminKey, isEmpty);
      expect(find.byKey(const ValueKey('nav-accounts')), findsNothing);
    });

    testWidgets('settings hub keeps desktop autostart', (tester) async {
      await _pumpSettingsHub(tester);
      expect(find.byType(AutostartSection), findsOneWidget);
    });
  }, skip: kIsWeb);
}
