import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/pages/accounts_page.dart';
import 'package:msu_admin/theme.dart';

/// 列表数据固定一条账号;account-test 的响应由 testResult 参数注入。
ApiClient fakeClient(Map<String, dynamic> testResult, {Map<String, dynamic>? account}) => ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path.startsWith('/admin/account-test/')) {
          payload = testResult;
        } else if (path == '/admin/accounts') {
          payload = {
            'accounts': [
              account ??
                  {
                    'name': 'ds-1',
                    'provider_id': 'deepseek.global.api.standard',
                    'credential': {'api_key': 'sk-***'},
                    'base_url': 'https://api.deepseek.com',
                    'headers': <String, dynamic>{},
                    'enabled': true,
                  }
            ]
          };
        } else if (path == '/admin/providers') {
          // 空列表:行副标题回退到账号 base_url,额度摘要不出现。
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );

Future<void> pumpPage(WidgetTester tester, Map<String, dynamic> testResult,
    {Map<String, dynamic>? account}) async {
  tester.view.physicalSize = const Size(1400, 1000);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(
      body: AccountsPage(
        client: fakeClient(testResult, account: account),
        onOpenSettings: () {},
        onOpenModels: (_) {},
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

Future<List<Map<String, dynamic>>> pumpTogglePage(
  WidgetTester tester, {
  required bool enabled,
  required int modelCount,
  String proxyId = '',
}) async {
  final updates = <Map<String, dynamic>>[];
  var currentEnabled = enabled;
  Map<String, dynamic> account() => {
        'name': 'ds-1',
        'provider_id': 'deepseek.global.api.standard',
        'credential': {'api_key': 'sk-***'},
        'base_url': 'https://api.deepseek.com',
        'headers': <String, dynamic>{},
        'enabled': currentEnabled,
        'proxy_id': proxyId,
      };
  final client = ApiClient(
    baseUrl: 'http://127.0.0.1:8080',
    adminKey: 'adm',
    httpClient: MockClient((request) async {
      final path = request.url.path;
      final Map<String, dynamic> payload;
      if (path == '/admin/accounts/ds-1' && request.method == 'GET') {
        payload = {'account': account(), 'model_count': modelCount};
      } else if (path == '/admin/accounts/ds-1' && request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        updates.add(body);
        currentEnabled = body['enabled'] as bool;
        payload = {'account': account()};
      } else if (path == '/admin/accounts') {
        payload = {'accounts': [account()]};
      } else if (path == '/admin/providers') {
        payload = {'providers': <dynamic>[]};
      } else {
        payload = {};
      }
      return http.Response(jsonEncode(payload), 200,
          headers: {'content-type': 'application/json'});
    }),
  );
  tester.view.physicalSize = const Size(1400, 1000);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(
      body: AccountsPage(
        client: client,
        onOpenSettings: () {},
        onOpenModels: (_) {},
      ),
    ),
  ));
  await tester.pumpAndSettle();
  return updates;
}

void main() {
  for (final status in ['ready', 'test_failed']) {
    for (final scheme in ['http', 'socks5']) {
      testWidgets('账号行 $scheme 出口标签只显示协议名与 $status 状态色', (tester) async {
        await pumpPage(tester, const {}, account: {
          'name': 'ds-1',
          'provider_id': 'deepseek.global.api.standard',
          'credential': {'api_key': 'sk-***'},
          'base_url': 'https://api.deepseek.com',
          'headers': <String, dynamic>{},
          'enabled': true,
          'proxy_id': 'px_1',
          'egress': {
            'name': '办公线',
            'kind': 'fixed',
            'summary': '$scheme 127.0.0.1:17890',
            'status': status,
          },
        });

        final tag = tester.widget<Text>(find.text(scheme));
        expect(tag.style?.color,
            status == 'ready' ? tester.element(find.byType(AccountsPage)).tokens.primary : tester.element(find.byType(AccountsPage)).tokens.danger);
        expect(tag.overflow, TextOverflow.ellipsis);
        expect(find.textContaining('127.0.0.1:17890'), findsNothing);
      });
    }
  }

  testWidgets('窄卡片额度与操作换行且无 overflow', (tester) async {
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final Map<String, dynamic> payload;
        if (request.url.path == '/admin/accounts') {
          payload = {
            'accounts': [
              {
                'name': 'ds-1',
                'provider_id': 'deepseek.global.api.standard',
                'credential': {'api_key': 'sk-***'},
                'base_url': 'https://api.deepseek.com',
                'headers': <String, dynamic>{},
                'enabled': true,
                'proxy_id': 'px_1',
                'egress': {
                  'name': '办公线',
                  'kind': 'fixed',
                  'summary': 'http 127.0.0.1:17890',
                  'status': 'ready',
                },
              }
            ]
          };
        } else if (request.url.path == '/admin/providers') {
          payload = {
            'providers': [
              {
                'id': 'deepseek.global.api.standard',
                'quota_queryable': true,
              }
            ]
          };
        } else if (request.url.path == '/admin/accounts/ds-1/quota') {
          payload = {
            'account': 'ds-1',
            'queryable': true,
            'meters': [
              for (final label in ['5小时', '7天', '本月'])
                {
                  'kind': 'usage',
                  'unit': 'percent',
                  'label': label,
                  'used': 16.0,
                  'total': 100.0,
                  'remaining': 84.0,
                  'reset_at': DateTime.now()
                      .add(const Duration(days: 6, hours: 18))
                      .toUtc()
                      .toIso8601String(),
                }
            ],
          };
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );
    tester.view.physicalSize = const Size(700, 900);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppDarkTheme(),
      home: Scaffold(
        body: AccountsPage(
          client: client,
          onOpenSettings: () {},
          onOpenModels: (_) {},
        ),
      ),
    ));
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    expect(find.text('http'), findsOneWidget);
    expect(find.byIcon(Icons.edit_outlined), findsOneWidget);
  });

  testWidgets('眼睛开关只隐藏本页停用账号,再点击恢复且不写服务端', (tester) async {
    var writes = 0;
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        if (request.method != 'GET') writes++;
        final Map<String, dynamic> payload;
        if (request.url.path == '/admin/accounts') {
          payload = {
            'accounts': [
              for (final (name, enabled) in [
                ('enabled-1', true),
                ('disabled-1', false),
              ])
                {
                  'name': name,
                  'provider_id': 'deepseek.global.api.standard',
                  'credential': {'api_key': 'sk-***'},
                  'base_url': 'https://api.deepseek.com',
                  'headers': <String, dynamic>{},
                  'enabled': enabled,
                },
            ],
          };
        } else if (request.url.path == '/admin/providers') {
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AccountsPage(
          client: client,
          onOpenSettings: () {},
          onOpenModels: (_) {},
        ),
      ),
    ));
    await tester.pumpAndSettle();

    expect(find.text('enabled-1'), findsOneWidget);
    expect(find.text('disabled-1'), findsOneWidget);
    await tester.tap(find.byKey(const Key('toggle-disabled-accounts')));
    await tester.pump();
    expect(find.text('enabled-1'), findsOneWidget);
    expect(find.text('disabled-1'), findsNothing);
    expect(find.byType(ReorderableDragStartListener), findsNothing);

    await tester.tap(find.byKey(const Key('toggle-disabled-accounts')));
    await tester.pump();
    expect(find.text('disabled-1'), findsOneWidget);
    expect(writes, 0);
  });

  testWidgets('拖拽柄行首常驻,拖拽换序乐观换行并落库全量新顺序', (tester) async {
    final captured = <String>[];
    // 有状态桩:reorder 落库后的重拉按新顺序供数,贴近真实服务端。
    var serverOrder = ['a-1', 'b-1', 'c-1'];
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path == '/admin/accounts/reorder') {
          captured.add(request.body);
          serverOrder =
              (jsonDecode(request.body)['names'] as List).cast<String>();
          payload = {'ok': true};
        } else if (path == '/admin/accounts') {
          payload = {
            'accounts': [
              for (final n in serverOrder)
                {
                  'name': n,
                  'provider_id': 'deepseek.global.api.standard',
                  'credential': {'api_key': 'sk-***'},
                  'base_url': 'https://api.deepseek.com',
                  'headers': <String, dynamic>{},
                  'enabled': true,
                }
            ]
          };
        } else if (path == '/admin/providers') {
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );

    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AccountsPage(
          client: client,
          onOpenSettings: () {},
          onOpenModels: (_) {},
        ),
      ),
    ));
    await tester.pumpAndSettle();

    double yOf(String name) => tester.getCenter(find.text(name)).dy;
    expect(yOf('a-1') < yOf('b-1'), isTrue);
    expect(yOf('b-1') < yOf('c-1'), isTrue);
    // 行首拖拽柄:每行一个
    expect(find.byType(ReorderableDragStartListener), findsNWidgets(3));

    // 命中区不再是 18px 小图标:28 宽、撑满行高
    final grip =
        tester.getSize(find.byType(ReorderableDragStartListener).first);
    expect(grip.width, 28);
    expect(grip.height, greaterThan(40));

    // 拖 a-1 的柄越过两行落到底部
    final gesture = await tester.startGesture(
        tester.getCenter(find.byType(ReorderableDragStartListener).first));
    await gesture.moveBy(const Offset(0, 260));
    await tester.pump();
    // 拖起时悬浮层垫透明 Material:不再垫白底(卡片下方白边回归)
    expect(
        find.byWidgetPredicate(
            (w) => w is Material && w.type == MaterialType.transparency),
        findsWidgets);
    await gesture.up();
    await tester.pumpAndSettle();

    expect(captured, hasLength(1));
    expect(jsonDecode(captured.single), {
      'names': ['b-1', 'c-1', 'a-1']
    });
    expect(yOf('b-1') < yOf('c-1'), isTrue);
    expect(yOf('c-1') < yOf('a-1'), isTrue);

    // 外部(API/他端)改序后,激活重拉必须服从服务器序:落库成功的乐观序
    // 已放手,不能反过来盖住服务器。
    serverOrder = ['c-1', 'a-1', 'b-1'];
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AccountsPage(
          client: client,
          onOpenSettings: () {},
          onOpenModels: (_) {},
          active: true,
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(yOf('c-1') < yOf('a-1'), isTrue);
    expect(yOf('a-1') < yOf('b-1'), isTrue);
  });

  testWidgets('落库后重拉途中列表不闪 loading:旧数据继续渲染,新数据到达顺序不跳',
      (tester) async {
    // 第二次 GET /admin/accounts(落库后的重拉)用 Completer 卡住,
    // 断言途中不整页 loading、行序保持乐观序。
    var serverOrder = ['a-1', 'b-1', 'c-1'];
    var accountsCalls = 0;
    var gate = Completer<void>();
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path == '/admin/accounts/reorder') {
          serverOrder =
              (jsonDecode(request.body)['names'] as List).cast<String>();
          payload = {'ok': true};
        } else if (path == '/admin/accounts') {
          accountsCalls++;
          if (accountsCalls > 1) await gate.future;
          payload = {
            'accounts': [
              for (final n in serverOrder)
                {
                  'name': n,
                  'provider_id': 'deepseek.global.api.standard',
                  'credential': {'api_key': 'sk-***'},
                  'base_url': 'https://api.deepseek.com',
                  'headers': <String, dynamic>{},
                  'enabled': true,
                }
            ]
          };
        } else if (path == '/admin/providers') {
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );

    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AccountsPage(
          client: client,
          onOpenSettings: () {},
          onOpenModels: (_) {},
        ),
      ),
    ));
    await tester.pumpAndSettle();

    double yOf(String name) => tester.getCenter(find.text(name)).dy;

    final gesture = await tester.startGesture(
        tester.getCenter(find.byType(ReorderableDragStartListener).first));
    await gesture.moveBy(const Offset(0, 260));
    await tester.pump();
    await gesture.up();
    // 落库 POST 立即应答,_reload 发出的第二次 GET 被 gate 卡住:途中状态
    await tester.pump();
    await tester.pump();

    // 不整页 loading(修复前 FutureBuilder 回到等待态,列表被 spinner 替换)
    expect(find.byType(CircularProgressIndicator), findsNothing);
    // 行仍在,且保持乐观序
    expect(yOf('b-1') < yOf('c-1'), isTrue);
    expect(yOf('c-1') < yOf('a-1'), isTrue);

    // 放行重拉:服务器序已是手动序,放手 _order 后顺序不跳
    gate.complete();
    await tester.pumpAndSettle();
    expect(find.byType(CircularProgressIndicator), findsNothing);
    expect(yOf('b-1') < yOf('c-1'), isTrue);
    expect(yOf('c-1') < yOf('a-1'), isTrue);
  });

  testWidgets('搜索过滤态禁拖:行首不出现拖拽柄', (tester) async {
    await pumpPage(tester, {});
    await tester.enterText(find.byType(TextField).first, 'ds');
    await tester.pumpAndSettle();
    expect(find.text('ds-1'), findsOneWidget);
    expect(find.byType(ReorderableDragStartListener), findsNothing);
  });

  testWidgets('账号行检测按钮排第三位,成功结果走顶部提示框报时延', (tester) async {
    await pumpPage(tester, {'ok': true, 'status_code': 200, 'latency_ms': 123});

    final btn = find.byTooltip('检测连通性');
    expect(btn, findsOneWidget);
    expect(find.byTooltip('编辑'), findsOneWidget);
    expect(find.byTooltip('拷贝'), findsOneWidget);
    expect(find.byTooltip('模型'), findsOneWidget);
    expect(find.byTooltip('删除'), findsOneWidget);
    // 排位锁 CC Switch 式:编辑 < 拷贝 < 检测 < 模型 < 删除。
    double xOf(String tooltip) => tester.getCenter(find.byTooltip(tooltip)).dx;
    expect(xOf('编辑') < xOf('拷贝'), isTrue);
    expect(xOf('拷贝') < xOf('检测连通性'), isTrue);
    expect(xOf('检测连通性') < xOf('模型'), isTrue);
    expect(xOf('模型') < xOf('删除'), isTrue);

    await tester.tap(btn);
    await tester.pumpAndSettle();
    expect(find.textContaining('账号 ds-1 连通 · HTTP 200 · 123 ms'),
        findsOneWidget);

    // 冲刷提示框的 2.4s 驻留定时器与滑出动画,避免遗留 Timer。
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('检测失败提示框带原因', (tester) async {
    await pumpPage(tester, {
      'ok': false,
      'status_code': 0,
      'latency_ms': 87,
      'error': '上游不可达：connection refused',
    });

    await tester.tap(find.byTooltip('检测连通性'));
    await tester.pumpAndSettle();
    expect(find.textContaining('检测失败'), findsOneWidget);
    expect(find.textContaining('上游不可达'), findsOneWidget);

    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('检测中转圈与操作按钮同尺寸,相邻控件不位移', (tester) async {
    final gate = Completer<void>();
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path.startsWith('/admin/account-test/')) {
          await gate.future;
          payload = {'ok': true, 'status_code': 200, 'latency_ms': 1};
        } else if (path == '/admin/accounts') {
          payload = {
            'accounts': [
              {
                'name': 'ds-1',
                'provider_id': 'deepseek.global.api.standard',
                'credential': {'api_key': 'sk-***'},
                'base_url': 'https://api.deepseek.com',
                'headers': <String, dynamic>{},
                'enabled': true,
              }
            ]
          };
        } else if (path == '/admin/providers') {
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AccountsPage(
          client: client,
          onOpenSettings: () {},
          onOpenModels: (_) {},
        ),
      ),
    ));
    await tester.pumpAndSettle();

    final copyRect = tester.getRect(find.byTooltip('拷贝'));
    final modelsRect = tester.getRect(find.byTooltip('模型'));
    await tester.tap(find.byTooltip('检测连通性'));
    await tester.pump();

    expect(find.byType(CircularProgressIndicator), findsOneWidget);
    expect(tester.getSize(find.byTooltip('检测连通性')),
        tester.getSize(find.byTooltip('拷贝')),
        reason: '转圈占位必须与 IconButton 同尺寸,否则相邻文字抖动');
    expect(tester.getRect(find.byTooltip('拷贝')), copyRect);
    expect(tester.getRect(find.byTooltip('模型')), modelsRect);

    gate.complete();
    await tester.pumpAndSettle();
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('重新激活(active false→true)重新拉取列表,切页回来能看到后配的额度脚本',
      (tester) async {
    // 页在 IndexedStack 里常驻:外面给账号配了额度脚本后切回账号页,
    // 必须重拉列表,否则行内额度永不出现。
    var accountsCalls = 0;
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        if (path == '/admin/accounts' && request.method == 'GET') {
          accountsCalls++;
        }
        final Map<String, dynamic> payload;
        if (path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
        } else if (path == '/admin/providers') {
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }),
    );

    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    Widget host(bool active) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: AccountsPage(
              client: client,
              onOpenSettings: () {},
              onOpenModels: (_) {},
              active: active,
            ),
          ),
        );

    await tester.pumpWidget(host(false));
    await tester.pumpAndSettle();
    expect(accountsCalls, 1); // 首载一次

    await tester.pumpWidget(host(false));
    await tester.pumpAndSettle();
    expect(accountsCalls, 1); // 保持后台不重拉

    await tester.pumpWidget(host(true));
    await tester.pumpAndSettle();
    expect(accountsCalls, 2); // 激活沿重拉一次
  });

  for (final inUse in [false, true]) {
    testWidgets('删除账号后清理代理，共享引用保留=$inUse', (tester) async {
      var accountDeleted = false;
      var proxyDeletes = 0;
      final accountJson = {
        'name': 'ds-1',
        'provider_id': 'deepseek.global.api.standard',
        'credential': {'kind': 'api_key', 'api_key': 'k'},
        'base_url': 'https://ds.example.com',
        'headers': <String, dynamic>{},
        'enabled': true,
        'proxy_id': 'px_1',
      };
      final client = ApiClient(
        baseUrl: 'http://127.0.0.1:8080',
        adminKey: 'adm',
        httpClient: MockClient((request) async {
          final path = request.url.path;
          if (path == '/admin/accounts' && request.method == 'GET') {
            return http.Response(
              jsonEncode({'accounts': accountDeleted ? [] : [accountJson]}),
              200,
              headers: {'content-type': 'application/json'},
            );
          }
          if (path == '/admin/providers') {
            return http.Response(
              jsonEncode({'providers': []}),
              200,
              headers: {'content-type': 'application/json'},
            );
          }
          if (path == '/admin/accounts/ds-1' && request.method == 'GET') {
            return http.Response(
              jsonEncode({'account': accountJson, 'model_count': 0}),
              200,
              headers: {'content-type': 'application/json'},
            );
          }
          if (path == '/admin/accounts/ds-1' && request.method == 'DELETE') {
            accountDeleted = true;
            return http.Response(
              jsonEncode({'deleted_models': []}),
              200,
              headers: {'content-type': 'application/json'},
            );
          }
          if (path == '/admin/egress/proxies/px_1' &&
              request.method == 'DELETE') {
            proxyDeletes++;
            if (inUse) {
              return http.Response(
                jsonEncode({
                  'error': {
                    'code': 'in_use',
                    'message': 'proxy profile is in use',
                    'refs': ['other'],
                  },
                }),
                409,
                headers: {'content-type': 'application/json'},
              );
            }
            return http.Response('', 204);
          }
          return http.Response('not found', 404);
        }),
      );
      tester.view.physicalSize = const Size(1400, 1000);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: AccountsPage(
            client: client,
            onOpenSettings: () {},
            onOpenModels: (_) {},
          ),
        ),
      ));
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('删除'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('确认删除'));
      await tester.pumpAndSettle();
      expect(accountDeleted, isTrue);
      expect(proxyDeletes, 1);
      expect(find.textContaining('已删除账号 ds-1'), findsOneWidget);
      await tester.pump(const Duration(seconds: 3));
    });
  }

  testWidgets('停用账号选择仅关闭账号时保留模型状态', (tester) async {
    final updates = await pumpTogglePage(tester, enabled: true, modelCount: 2);
    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('该账号关联 2 个模型，是否同时关闭全部模型？'), findsOneWidget);
    await tester.tap(find.text('仅关闭账号'));
    await tester.pumpAndSettle();
    expect(updates, hasLength(1));
    expect(updates.single['enabled'], isFalse);
    expect(updates.single.containsKey('update_models'), isFalse);
  });

  testWidgets('停用账号确认后同时关闭全部模型', (tester) async {
    final updates = await pumpTogglePage(tester, enabled: true, modelCount: 2);
    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.text('同时关闭'));
    await tester.pumpAndSettle();
    expect(updates, hasLength(1));
    expect(updates.single['enabled'], isFalse);
    expect(updates.single['update_models'], isTrue);
  });

  testWidgets('启用账号确认后同时打开全部模型', (tester) async {
    final updates = await pumpTogglePage(tester, enabled: false, modelCount: 2);
    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('该账号关联 2 个模型，是否同时打开全部模型？'), findsOneWidget);
    await tester.tap(find.text('同时打开'));
    await tester.pumpAndSettle();
    expect(updates, hasLength(1));
    expect(updates.single['enabled'], isTrue);
    expect(updates.single['update_models'], isTrue);
  });

  testWidgets('启用账号选择仅打开账号时保留模型状态', (tester) async {
    final updates = await pumpTogglePage(tester, enabled: false, modelCount: 2);
    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.text('仅打开账号'));
    await tester.pumpAndSettle();
    expect(updates, hasLength(1));
    expect(updates.single['enabled'], isTrue);
    expect(updates.single.containsKey('update_models'), isFalse);
  });

  testWidgets('账号联动确认框右上角 X 取消本次启停', (tester) async {
    final updates = await pumpTogglePage(tester, enabled: false, modelCount: 2);
    await tester.tap(find.byType(Switch));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(const ValueKey('dialog-close')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('dialog-close')));
    await tester.pumpAndSettle();
    expect(find.text('该账号关联 2 个模型，是否同时打开全部模型？'), findsNothing);
    expect(updates, isEmpty, reason: 'X 等同取消,账号保持原状不提交');
  });

  testWidgets('启用无模型账号不弹框且保留代理绑定', (tester) async {
    final updates = await pumpTogglePage(
      tester,
      enabled: false,
      modelCount: 0,
      proxyId: 'px_1',
    );
    await tester.tap(find.byType(Switch));
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    expect(updates, hasLength(1));
    expect(updates.single['enabled'], isTrue);
    expect(updates.single.containsKey('update_models'), isFalse);
    expect(updates.single['proxy_id'], 'px_1');
  });
}
