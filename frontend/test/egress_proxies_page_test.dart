import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msu_admin/pages/egress_proxies_page.dart';
import 'package:msu_admin/theme.dart';

import 'egress_test_support.dart';

void main() {
  testWidgets('出口代理列表渲染类型、摘要、状态、引用数与长名称省略', (tester) async {
    const longName = '这是一个用于验证出口代理列表在窄空间中保持单行省略的超长节点名称';
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxies') {
        return egressJson({
          'proxies': [
            egressProfileJson(
              lastTest: const {'ok': true, 'latency_ms': 152},
              accountCount: 2,
            ),
            egressProfileJson(
              id: 'px_2',
              name: longName,
              kind: 'subscription',
              status: 'node_missing',
            ),
          ],
        });
      }
      return egressJson({'subscriptions': [egressSubscriptionJson()]});
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(client: client, onOpenSettings: () {}),
    );

    expect(find.text('办公专线'), findsOneWidget);
    expect(find.text('固定代理'), findsOneWidget);
    expect(find.text('订阅节点'), findsOneWidget);
    expect(find.text('152 ms'), findsOneWidget);
    expect(find.text('节点失效'), findsOneWidget);
    expect(find.text('引用账号 2 个'), findsOneWidget);
    final name = tester.widget<Text>(find.text(longName));
    expect(name.maxLines, 1);
    expect(name.overflow, TextOverflow.ellipsis);
    expect(tester.takeException(), isNull);
  });

  testWidgets('空态提供两个添加入口，无订阅时引导前往订阅页', (tester) async {
    var openedSubscriptions = false;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxies') {
        return egressJson({'proxies': []});
      }
      return egressJson({'subscriptions': []});
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(
        client: client,
        onOpenSettings: () {},
        onOpenSubscriptions: () => openedSubscriptions = true,
      ),
    );
    expect(find.text('从订阅添加'), findsNWidgets(2));
    expect(find.text('添加手动代理'), findsNWidgets(2));

    await tester.tap(find.text('从订阅添加').first);
    await tester.pumpAndSettle();
    expect(find.text('先添加代理订阅'), findsOneWidget);
    await tester.tap(find.text('前往代理订阅'));
    await tester.pumpAndSettle();
    expect(openedSubscriptions, isTrue);
  });

  testWidgets('加载失败在 active 沿自动重拉并恢复列表', (tester) async {
    var proxyLoads = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxies') {
        proxyLoads++;
        if (proxyLoads == 1) {
          return egressJson({
            'error': {'code': 'unknown', 'message': '后端尚未就绪'},
          }, 500);
        }
        return egressJson({'proxies': [egressProfileJson()]});
      }
      return egressJson({'subscriptions': []});
    });
    Widget page(bool active) => EgressProxiesPage(
      client: client,
      onOpenSettings: () {},
      active: active,
    );
    await pumpEgress(tester, page(false));
    expect(find.text('请求失败'), findsOneWidget);

    await tester.pumpWidget(
      MaterialApp(theme: buildAppTheme(), home: Scaffold(body: page(true))),
    );
    await tester.pumpAndSettle();
    expect(proxyLoads, 2);
    expect(find.text('办公专线'), findsOneWidget);
    expect(find.text('请求失败'), findsNothing);
  });

  testWidgets('已有列表后 active 刷新失败显示错误且可重试恢复', (tester) async {
    var proxyLoads = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxies') {
        proxyLoads++;
        if (proxyLoads == 2) {
          return egressJson({
            'error': {'code': 'unknown', 'message': '刷新失败'},
          }, 500);
        }
        return egressJson({'proxies': [egressProfileJson()]});
      }
      return egressJson({'subscriptions': []});
    });
    Widget page(bool active) => EgressProxiesPage(
      client: client,
      onOpenSettings: () {},
      active: active,
    );
    await pumpEgress(tester, page(true));
    expect(find.text('办公专线'), findsOneWidget);

    await tester.pumpWidget(
      MaterialApp(theme: buildAppTheme(), home: Scaffold(body: page(false))),
    );
    await tester.pumpWidget(
      MaterialApp(theme: buildAppTheme(), home: Scaffold(body: page(true))),
    );
    await tester.pumpAndSettle();
    expect(proxyLoads, 2);
    expect(find.text('请求失败'), findsOneWidget);
    expect(find.text('办公专线'), findsNothing);

    await tester.tap(find.text('重试'));
    await tester.pumpAndSettle();
    expect(find.text('办公专线'), findsOneWidget);
    expect(find.text('请求失败'), findsNothing);
  });

  testWidgets('删除被引用代理显示账号 refs 且不删除', (tester) async {
    var deleteCalls = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxies' &&
          request.method == 'GET') {
        return egressJson({
          'proxies': [egressProfileJson(accountCount: 2)],
        });
      }
      if (request.url.path == '/admin/egress/subscriptions') {
        return egressJson({'subscriptions': []});
      }
      if (request.method == 'DELETE') {
        deleteCalls++;
        return egressJson({
          'error': {
            'code': 'in_use',
            'message': '出口代理仍被账号引用',
            'refs': ['kimi-1', '团队备用'],
          },
        }, 409);
      }
      return egressJson(const {});
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(find.byKey(const ValueKey('egress-delete-px_1')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '删除'));
    await tester.pumpAndSettle();

    expect(deleteCalls, 1);
    expect(find.text('无法删除 办公专线'), findsOneWidget);
    expect(find.text('• kimi-1'), findsOneWidget);
    expect(find.text('• 团队备用'), findsOneWidget);
    expect(find.text('办公专线'), findsOneWidget);
  });

  testWidgets('行内测试调用保存代理测试接口并刷新结果', (tester) async {
    var testCalls = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxies/px_1/test') {
        testCalls++;
        return egressJson({'ok': true, 'latency_ms': 88, 'error': ''});
      }
      if (request.url.path == '/admin/egress/proxies') {
        return egressJson({'proxies': [egressProfileJson()]});
      }
      return egressJson({'subscriptions': []});
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(find.byKey(const ValueKey('egress-test-px_1')));
    await tester.pumpAndSettle();
    expect(testCalls, 1);
    expect(find.textContaining('连接成功 · 88 ms'), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
  });
}
