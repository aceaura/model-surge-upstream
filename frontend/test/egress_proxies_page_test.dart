import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msu_admin/pages/egress_proxies_page.dart';
import 'package:msu_admin/theme.dart';

import 'egress_test_support.dart';

void main() {
  testWidgets('列表加载失败展示可达性错误和设置入口', (tester) async {
    var opened = false;
    await pumpEgress(
      tester,
      EgressProxiesPage(
        client: egressClient((request) async {
          throw http.ClientException('connection refused');
        }),
        onOpenSettings: () => opened = true,
      ),
    );
    expect(find.text('请求失败'), findsOneWidget);
    expect(find.textContaining('无法连接服务'), findsOneWidget);
    await tester.tap(find.text('打开设置'));
    expect(opened, isTrue);
  });

  testWidgets('固定代理列表不请求或展示订阅与节点', (tester) async {
    final paths = <String>[];
    final client = egressClient((request) async {
      paths.add(request.url.path);
      return egressJson({
        'proxies': [
          fixedProfile(
            name: '香港固定',
            lastTest: {'ok': true, 'latency_ms': 42},
            accountCount: 2,
          ),
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(client: client, onOpenSettings: () {}),
    );
    expect(paths, ['/admin/egress/proxies']);
    expect(find.text('香港固定'), findsOneWidget);
    expect(find.text('固定代理'), findsOneWidget);
    expect(find.text('42 ms'), findsOneWidget);
    expect(find.text('引用账号 2 个'), findsOneWidget);
    expect(find.text('代理订阅'), findsNothing);
    expect(find.textContaining('节点'), findsNothing);
    expect(find.textContaining('Mihomo'), findsNothing);
  });

  testWidgets('删除被引用代理展示服务端账号引用', (tester) async {
    final client = egressClient((request) async {
      if (request.method == 'DELETE') {
        return egressJson({
          'error': {
            'code': 'in_use',
            'message': '出口代理仍被 1 个账号引用',
            'refs': ['deepseek-a'],
          },
        }, 409);
      }
      return egressJson({'proxies': [fixedProfile(accountCount: 1)]});
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(find.byKey(const ValueKey('egress-delete-fixed-1')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('删除'));
    await tester.pumpAndSettle();
    expect(find.text('无法删除 香港固定'), findsOneWidget);
    expect(find.text('• deepseek-a'), findsOneWidget);
  });

  testWidgets('重新激活页面会重新加载固定代理', (tester) async {
    var loads = 0;
    final client = egressClient((request) async {
      loads++;
      return egressJson({'proxies': const []});
    });
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    Widget page(bool active) => MaterialApp(
      theme: buildAppTheme(),
      home: EgressProxiesPage(
        client: client,
        active: active,
        onOpenSettings: () {},
      ),
    );
    await tester.pumpWidget(page(false));
    await tester.pumpAndSettle();
    expect(loads, 1);
    await tester.pumpWidget(page(true));
    await tester.pumpAndSettle();
    expect(loads, 2);
  });

  testWidgets('添加入口打开固定代理表单并提供 Proxy 导入', (tester) async {
    final client = egressClient((request) async {
      return egressJson({'proxies': const []});
    });
    await pumpEgress(
      tester,
      EgressProxiesPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(find.text('添加固定代理').first);
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('egress-proxy-name')), findsOneWidget);
    expect(find.byKey(const ValueKey('egress-proxy-import')), findsOneWidget);
    expect(find.text('从订阅添加'), findsNothing);
  });
}
