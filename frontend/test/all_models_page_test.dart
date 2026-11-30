import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/models.dart';
import 'package:msu_admin/pages/all_models_page.dart';
import 'package:msu_admin/theme.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// 列表数据固定一条模型;model-test 的响应由 testResult 参数注入。
ApiClient fakeClient(Map<String, dynamic> testResult) => ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path.startsWith('/admin/model-test/')) {
          payload = testResult;
        } else if (path == '/admin/models') {
          payload = {
            'models': [
              {
                'id': 'ds-1/v4',
                'account': 'ds-1',
                'native_model': 'deepseek-v4.1-flash',
                'protocol': 'chat_completions',
                'defaults': <String, dynamic>{},
                'overrides': <String, dynamic>{},
                'enabled': true,
              }
            ]
          };
        } else if (path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
        } else if (path == '/admin/providers') {
          payload = {'providers': <dynamic>[]};
        } else {
          payload = {};
        }
        return http.Response(jsonEncode(payload), 200,
            headers: {'content-type': 'application/json'});
      }),
    );

Future<void> pumpPage(WidgetTester tester, Map<String, dynamic> testResult,
    {void Function(UpstreamModel)? onOpenUsage}) async {
  tester.view.physicalSize = const Size(1400, 1000);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(
      body: AllModelsPage(
        client: fakeClient(testResult),
        onOpenSettings: () {},
        onOpenUsage: onOpenUsage,
      ),
    ),
  ));
  await tester.pumpAndSettle();
}

void main() {
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('眼睛过滤写入用户配置,重建后恢复隐藏或显示且不写服务端', (tester) async {
    var writes = 0;
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        if (request.method != 'GET') writes++;
        final Map<String, dynamic> payload;
        if (request.url.path == '/admin/models') {
          payload = {
            'models': [
              for (final (id, enabled) in [
                ('ds-1/enabled', true),
                ('ds-1/disabled', false),
              ])
                {
                  'id': id,
                  'account': 'ds-1',
                  'native_model': 'deepseek-v4.1-flash',
                  'protocol': 'chat_completions',
                  'defaults': <String, dynamic>{},
                  'overrides': <String, dynamic>{},
                  'enabled': enabled,
                },
            ],
          };
        } else if (request.url.path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
        } else if (request.url.path == '/admin/providers') {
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
    Widget host() => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: AllModelsPage(client: client, onOpenSettings: () {}),
          ),
        );
    await tester.pumpWidget(host());
    await tester.pumpAndSettle();

    expect(find.text('ds-1/enabled'), findsOneWidget);
    expect(find.text('ds-1/disabled'), findsOneWidget);
    await tester.tap(find.byKey(const Key('toggle-disabled-models')));
    await tester.pump();
    expect(find.text('ds-1/enabled'), findsOneWidget);
    expect(find.text('ds-1/disabled'), findsNothing);
    expect(find.byType(ReorderableDragStartListener), findsNothing);
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getBool('msu.models.hide_disabled'), isTrue);

    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump();
    await tester.pumpWidget(host());
    await tester.pumpAndSettle();
    expect(find.text('ds-1/disabled'), findsNothing);
    expect(find.byTooltip('显示已停用模型'), findsOneWidget);

    await tester.tap(find.byKey(const Key('toggle-disabled-models')));
    await tester.pump();
    expect(find.text('ds-1/disabled'), findsOneWidget);
    expect(prefs.getBool('msu.models.hide_disabled'), isFalse);

    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump();
    await tester.pumpWidget(host());
    await tester.pumpAndSettle();
    expect(find.text('ds-1/disabled'), findsOneWidget);
    expect(find.byTooltip('隐藏已停用模型'), findsOneWidget);
    expect(writes, 0);
  });

  testWidgets('拖拽柄行首常驻,拖拽换序乐观换行并落库全量新顺序', (tester) async {
    final captured = <String>[];
    // 有状态桩:reorder 落库后的重拉按新顺序供数,贴近真实服务端。
    var serverOrder = ['a-1/m1', 'b-1/m2', 'c-1/m3'];
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path == '/admin/models/reorder') {
          captured.add(request.body);
          serverOrder =
              (jsonDecode(request.body)['ids'] as List).cast<String>();
          payload = {'ok': true};
        } else if (path == '/admin/models') {
          payload = {
            'models': [
              for (final id in serverOrder)
                {
                  'id': id,
                  'account': id.split('/').first,
                  'native_model': 'native-$id',
                  'protocol': 'chat_completions',
                  'defaults': <String, dynamic>{},
                  'overrides': <String, dynamic>{},
                  'enabled': true,
                }
            ]
          };
        } else if (path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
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
        body: AllModelsPage(client: client, onOpenSettings: () {}),
      ),
    ));
    await tester.pumpAndSettle();

    double yOf(String id) => tester.getCenter(find.text(id)).dy;
    expect(yOf('a-1/m1') < yOf('b-1/m2'), isTrue);
    expect(yOf('b-1/m2') < yOf('c-1/m3'), isTrue);
    expect(find.byType(ReorderableDragStartListener), findsNWidgets(3));

    // 命中区不再是 18px 小图标:28 宽、撑满行高
    final grip =
        tester.getSize(find.byType(ReorderableDragStartListener).first);
    expect(grip.width, 28);
    expect(grip.height, greaterThan(40));

    await tester.drag(
        find.byType(ReorderableDragStartListener).first, const Offset(0, 260));
    await tester.pumpAndSettle();

    expect(captured, hasLength(1));
    expect(jsonDecode(captured.single), {
      'ids': ['b-1/m2', 'c-1/m3', 'a-1/m1']
    });
    expect(yOf('b-1/m2') < yOf('c-1/m3'), isTrue);
    expect(yOf('c-1/m3') < yOf('a-1/m1'), isTrue);

    // 外部(API/他端)改序后,激活重拉必须服从服务器序:落库成功的乐观序
    // 已放手,不能反过来盖住服务器。
    serverOrder = ['c-1/m3', 'a-1/m1', 'b-1/m2'];
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AllModelsPage(
          client: client,
          onOpenSettings: () {},
          active: true,
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(yOf('c-1/m3') < yOf('a-1/m1'), isTrue);
    expect(yOf('a-1/m1') < yOf('b-1/m2'), isTrue);
  });

  testWidgets('落库后重拉途中列表不闪 loading:旧数据继续渲染,新数据到达顺序不跳',
      (tester) async {
    // 第二次 GET /admin/models(落库后的重拉)用 Completer 卡住,
    // 断言途中不整页 loading、行序保持乐观序。
    var serverOrder = ['a-1/m1', 'b-1/m2', 'c-1/m3'];
    var modelsCalls = 0;
    final gate = Completer<void>();
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        final Map<String, dynamic> payload;
        if (path == '/admin/models/reorder') {
          serverOrder =
              (jsonDecode(request.body)['ids'] as List).cast<String>();
          payload = {'ok': true};
        } else if (path == '/admin/models') {
          modelsCalls++;
          if (modelsCalls > 1) await gate.future;
          payload = {
            'models': [
              for (final id in serverOrder)
                {
                  'id': id,
                  'account': id.split('/').first,
                  'native_model': 'native-$id',
                  'protocol': 'chat_completions',
                  'defaults': <String, dynamic>{},
                  'overrides': <String, dynamic>{},
                  'enabled': true,
                }
            ]
          };
        } else if (path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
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
        body: AllModelsPage(client: client, onOpenSettings: () {}),
      ),
    ));
    await tester.pumpAndSettle();

    double yOf(String id) => tester.getCenter(find.text(id)).dy;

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
    expect(yOf('b-1/m2') < yOf('c-1/m3'), isTrue);
    expect(yOf('c-1/m3') < yOf('a-1/m1'), isTrue);

    // 放行重拉:服务器序已是手动序,放手 _order 后顺序不跳
    gate.complete();
    await tester.pumpAndSettle();
    expect(find.byType(CircularProgressIndicator), findsNothing);
    expect(yOf('b-1/m2') < yOf('c-1/m3'), isTrue);
    expect(yOf('c-1/m3') < yOf('a-1/m1'), isTrue);
  });

  testWidgets('模型行有检测连通性按钮,成功结果走 snackbar 报时延', (tester) async {
    await pumpPage(tester, {'ok': true, 'status_code': 200, 'latency_ms': 123});

    final btn = find.byTooltip('检测连通性');
    expect(btn, findsOneWidget);
    // 编辑/拷贝/删除三个原按钮仍在。
    expect(find.byTooltip('编辑'), findsOneWidget);
    expect(find.byTooltip('拷贝'), findsOneWidget);
    expect(find.byTooltip('删除'), findsOneWidget);
    // 排位锁第三(CC Switch 式):编辑 < 拷贝 < 检测 < 删除。
    double xOf(String tooltip) => tester.getCenter(find.byTooltip(tooltip)).dx;
    expect(xOf('编辑') < xOf('拷贝'), isTrue);
    expect(xOf('拷贝') < xOf('检测连通性'), isTrue);
    expect(xOf('检测连通性') < xOf('删除'), isTrue);

    await tester.tap(btn);
    await tester.pumpAndSettle();
    expect(find.textContaining('ds-1/v4 连通正常 · HTTP 200 · 123 ms'),
        findsOneWidget);

    // 冲刷提示框的 2.4s 驻留定时器与滑出动画,避免遗留 Timer。
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('第四位统计按钮:排位锁在检测与删除之间,点击上抛模型', (tester) async {
    UpstreamModel? opened;
    await pumpPage(tester, {'ok': true, 'status_code': 200, 'latency_ms': 1},
        onOpenUsage: (m) => opened = m);

    expect(find.byTooltip('统计'), findsOneWidget);
    // 排位(CC Switch 式):编辑 < 拷贝 < 检测 < 统计 < 删除。
    double xOf(String tooltip) => tester.getCenter(find.byTooltip(tooltip)).dx;
    expect(xOf('编辑') < xOf('拷贝'), isTrue);
    expect(xOf('拷贝') < xOf('检测连通性'), isTrue);
    expect(xOf('检测连通性') < xOf('统计'), isTrue);
    expect(xOf('统计') < xOf('删除'), isTrue);

    await tester.tap(find.byTooltip('统计'));
    expect(opened?.id, 'ds-1/v4');
  });

  testWidgets('检测失败提示框带状态码与上游说明', (tester) async {
    await pumpPage(tester, {
      'ok': false,
      'status_code': 401,
      'latency_ms': 87,
      'error': '上游返回 HTTP 401：bad key',
    });

    await tester.tap(find.byTooltip('检测连通性'));
    await tester.pumpAndSettle();
    // 多行提示按 \n 拆成两排:首排带状态码,次排带上游说明。
    expect(find.textContaining('检测失败：HTTP 401'), findsOneWidget);
    expect(find.textContaining('上游返回 HTTP 401：bad key'), findsOneWidget);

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
        if (path.startsWith('/admin/model-test/')) {
          await gate.future;
          payload = {'ok': true, 'status_code': 200, 'latency_ms': 1};
        } else if (path == '/admin/models') {
          payload = {
            'models': [
              {
                'id': 'ds-1/v4',
                'account': 'ds-1',
                'native_model': 'deepseek-v4.1-flash',
                'protocol': 'chat_completions',
                'defaults': <String, dynamic>{},
                'overrides': <String, dynamic>{},
                'enabled': true,
              }
            ]
          };
        } else if (path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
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
        body: AllModelsPage(client: client, onOpenSettings: () {}),
      ),
    ));
    await tester.pumpAndSettle();

    final copyRect = tester.getRect(find.byTooltip('拷贝'));
    final deleteRect = tester.getRect(find.byTooltip('删除'));
    await tester.tap(find.byTooltip('检测连通性'));
    await tester.pump();

    expect(find.byType(CircularProgressIndicator), findsOneWidget);
    expect(tester.getSize(find.byTooltip('检测连通性')),
        tester.getSize(find.byTooltip('拷贝')),
        reason: '转圈占位必须与 IconButton 同尺寸,否则相邻文字抖动');
    expect(tester.getRect(find.byTooltip('拷贝')), copyRect);
    expect(tester.getRect(find.byTooltip('删除')), deleteRect);

    gate.complete();
    await tester.pumpAndSettle();
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('重新激活(active false→true)重新拉取列表,切页回来能看到别处的删改',
      (tester) async {
    // 页在 IndexedStack 里常驻:删账号级联删模型后切回模型页,
    // 必须重拉列表,否则已删模型还挂在列表里。
    var modelsCalls = 0;
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final path = request.url.path;
        if (path == '/admin/models' && request.method == 'GET') {
          modelsCalls++;
        }
        final Map<String, dynamic> payload;
        if (path == '/admin/models') {
          payload = {'models': <dynamic>[]};
        } else if (path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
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
    Widget host(bool active) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: AllModelsPage(
                client: client, onOpenSettings: () {}, active: active),
          ),
        );

    await tester.pumpWidget(host(false));
    await tester.pumpAndSettle();
    expect(modelsCalls, 1); // 首载一次

    await tester.pumpWidget(host(false));
    await tester.pumpAndSettle();
    expect(modelsCalls, 1); // 保持后台不重拉

    await tester.pumpWidget(host(true));
    await tester.pumpAndSettle();
    expect(modelsCalls, 2); // 激活沿重拉一次
  });

  testWidgets('重试强度仅在非默认时标记:关闭与4次可见,默认3次不占位', (
    tester,
  ) async {
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        final Map<String, dynamic> payload;
        if (request.url.path == '/admin/models') {
          payload = {
            'models': [
              for (final (id, attempts) in [('a-1/default', 3), ('a-1/off', 1), ('a-1/four', 4)])
                {
                  'id': id,
                  'account': 'a-1',
                  'native_model': 'native',
                  'protocol': 'chat_completions',
                  'defaults': <String, dynamic>{},
                  'overrides': <String, dynamic>{},
                  'retry_max_attempts': attempts,
                  'enabled': true,
                },
            ],
          };
        } else if (request.url.path == '/admin/accounts') {
          payload = {'accounts': <dynamic>[]};
        } else if (request.url.path == '/admin/providers') {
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
        body: AllModelsPage(client: client, onOpenSettings: () {}),
      ),
    ));
    await tester.pumpAndSettle();

    expect(find.textContaining('已关闭重试'), findsOneWidget);
    expect(find.textContaining('最多尝试 4 次'), findsOneWidget);
    expect(find.textContaining('最多尝试 3 次'), findsNothing);
    expect(find.textContaining('账号 a-1'), findsNWidgets(3));
  });
}
