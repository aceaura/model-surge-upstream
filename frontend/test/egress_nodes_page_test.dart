import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msu_admin/models.dart';
import 'package:msu_admin/pages/egress_nodes_page.dart';
import 'package:msu_admin/theme.dart';

import 'egress_test_support.dart';

void main() {
  testWidgets('搜索慢响应后到不会覆盖最新查询结果', (tester) async {
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final slow = Completer<http.Response>();
    final latest = Completer<http.Response>();
    final queries = <String>[];
    final client = egressClient((request) {
      final query = request.url.queryParameters['q'] ?? '';
      queries.add(query);
      if (query.isEmpty) return slow.future;
      return latest.future;
    });
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: EgressNodesPage(
            client: client,
            subscription: ProxySubscription.fromJson(egressSubscriptionJson()),
            onBack: () {},
          ),
        ),
      ),
    );
    await tester.pump();
    await tester.enterText(
      find.byKey(const ValueKey('egress-nodes-search')),
      '香港',
    );
    await tester.pump(const Duration(milliseconds: 301));
    expect(queries, ['', '香港']);

    latest.complete(
      egressJson({
        'nodes': [
          {'name': '香港 01', 'type': 'Shadowsocks'},
        ],
      }),
    );
    await tester.pump();
    await tester.pump();
    expect(find.text('香港 01'), findsOneWidget);

    slow.complete(
      egressJson({
        'nodes': [
          {'name': '旧结果节点', 'type': 'Trojan'},
        ],
      }),
    );
    await tester.pump();
    await tester.pump();
    expect(find.text('香港 01'), findsOneWidget);
    expect(find.text('旧结果节点'), findsNothing);
  });

  testWidgets('协议筛选选项来自节点集合并传递 type 查询', (tester) async {
    final types = <String>[];
    final client = egressClient((request) async {
      final type = request.url.queryParameters['type'] ?? '';
      types.add(type);
      if (type == 'Trojan') {
        return egressJson({
          'nodes': [
            {'name': '日本 02', 'type': 'Trojan'},
          ],
        });
      }
      return egressJson({
        'nodes': [
          {'name': '香港 01', 'type': 'Shadowsocks'},
          {'name': '日本 02', 'type': 'Trojan'},
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressNodesPage(
        client: client,
        subscription: ProxySubscription.fromJson(egressSubscriptionJson()),
        onBack: () {},
      ),
    );
    await tester.tap(find.byKey(const ValueKey('egress-nodes-type')));
    await tester.pumpAndSettle();
    expect(find.text('Shadowsocks'), findsNWidgets(2));
    expect(find.text('Trojan'), findsNWidgets(2));
    await tester.tap(find.text('Trojan').last);
    await tester.pumpAndSettle();

    expect(types, ['', 'Trojan']);
    expect(find.text('香港 01'), findsNothing);
    expect(find.text('日本 02'), findsOneWidget);
  });

  testWidgets('已添加态与命名对话框保存后更新当前行', (tester) async {
    String? createBody;
    final client = egressClient((request) async {
      if (request.method == 'POST') {
        createBody = request.body;
        return egressJson({
          'proxy': egressProfileJson(
            id: 'px_new',
            kind: 'subscription',
            name: '日本 02',
          ),
        });
      }
      return egressJson({
        'nodes': [
          {
            'name': '香港 01',
            'type': 'Shadowsocks',
            'added': true,
            'proxy_id': 'px_old',
            'proxy_name': '香港 01',
          },
          {'name': '日本 02', 'type': 'Trojan', 'added': false},
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressNodesPage(
        client: client,
        subscription: ProxySubscription.fromJson(egressSubscriptionJson()),
        onBack: () {},
      ),
    );
    expect(find.text('已添加'), findsOneWidget);
    expect(find.text('添加为代理'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('egress-node-add-日本 02')));
    await tester.pumpAndSettle();
    expect(find.text('添加为出口代理'), findsOneWidget);
    expect(
      tester.widget<TextField>(
        find.byKey(const ValueKey('egress-node-proxy-name')),
      ).controller!.text,
      '日本 02',
    );
    await tester.tap(find.widgetWithText(FilledButton, '创建'));
    await tester.pumpAndSettle();

    final body = jsonDecode(createBody!) as Map<String, dynamic>;
    expect(body['kind'], 'subscription');
    expect(body['subscription_id'], 'sub_1');
    expect(body['node_name'], '日本 02');
    expect(body['name'], '日本 02');
    expect(find.text('已添加'), findsNWidgets(2));
    expect(find.text('添加为代理'), findsNothing);
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('200 节点使用惰性列表并可滚动到末项', (tester) async {
    final client = egressClient((request) async {
      return egressJson({
        'nodes': [
          for (var i = 0; i < 200; i++)
            {
              'name': 'Node-${i.toString().padLeft(3, '0')}',
              'type': i.isEven ? 'Shadowsocks' : 'Trojan',
            },
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressNodesPage(
        client: client,
        subscription: ProxySubscription.fromJson(egressSubscriptionJson()),
        onBack: () {},
      ),
    );
    expect(find.text('Node-000'), findsOneWidget);
    expect(find.text('Node-199'), findsNothing);
    expect(find.byKey(const ValueKey('egress-nodes-list')), findsOneWidget);

    await tester.scrollUntilVisible(
      find.text('Node-199'),
      600,
      scrollable: find.byType(Scrollable).last,
    );
    await tester.pumpAndSettle();
    expect(find.text('Node-199'), findsOneWidget);
  });

  testWidgets('节点超时显示超时与重试，测速可见节点更新延迟', (tester) async {
    var delayCalls = 0;
    final client = egressClient((request) async {
      if (request.url.path.endsWith('/delay')) {
        delayCalls++;
        return egressJson({
          'results': {
            '香港 01': {'latency_ms': 120},
            '日本 02': {'timeout': true, 'error': 'timeout'},
          },
        });
      }
      return egressJson({
        'nodes': [
          {'name': '香港 01', 'type': 'Shadowsocks'},
          {'name': '日本 02', 'type': 'Trojan'},
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressNodesPage(
        client: client,
        subscription: ProxySubscription.fromJson(egressSubscriptionJson()),
        onBack: () {},
      ),
    );
    await tester.tap(find.byKey(const ValueKey('egress-nodes-delay-visible')));
    await tester.pumpAndSettle();
    expect(delayCalls, 1);
    expect(find.text('120 ms'), findsOneWidget);
    expect(find.text('超时'), findsOneWidget);
    expect(find.text('重试'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('egress-node-delay-日本 02')));
    await tester.pumpAndSettle();
    expect(delayCalls, 2);
  });
}
