import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msu_admin/pages/egress_subscriptions_page.dart';
import 'package:msu_admin/theme.dart';

import 'egress_test_support.dart';

void main() {
  for (final sample in [
    (state: 'disabled', version: '', error: ''),
    (state: 'starting', version: 'v1.19.34', error: ''),
    (state: 'error', version: '', error: '核心进程退出: exit status 1'),
  ]) {
    testWidgets('核心状态卡渲染 ${sample.state} 状态', (tester) async {
      final client = egressClient((request) async {
        if (request.url.path == '/admin/egress/status') {
          return egressJson({
            'state': sample.state,
            'version': sample.version,
            'last_error': sample.error,
          });
        }
        return egressJson({'subscriptions': []});
      });
      await pumpEgress(
        tester,
        EgressSubscriptionsPage(client: client, onOpenSettings: () {}),
      );
      expect(find.text('仅本应用使用 · 未修改系统代理'), findsOneWidget);
      if (sample.state == 'disabled') {
        expect(find.text('Mihomo 核心 · 未启用'), findsOneWidget);
        expect(find.text('添加订阅后自动启动'), findsOneWidget);
      }
      if (sample.state == 'starting') {
        expect(find.text('Mihomo 核心 · 启动中'), findsOneWidget);
        expect(find.text('v1.19.34'), findsOneWidget);
      }
      if (sample.state == 'error') {
        expect(find.text('Mihomo 核心 · 错误'), findsOneWidget);
        expect(find.text(sample.error), findsOneWidget);
      }
    });
  }

  testWidgets('订阅卡片显示节点、自动更新、掩码 URL 与琥珀失败提示', (tester) async {
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/status') {
        return egressJson({'state': 'ready', 'version': 'v1.19.34'});
      }
      return egressJson({
        'subscriptions': [
          egressSubscriptionJson(
            nodeCount: 128,
            intervalMinutes: 60,
            lastError: '拉取失败: HTTP 403',
          ),
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressSubscriptionsPage(client: client, onOpenSettings: () {}),
    );
    expect(find.text('主订阅'), findsOneWidget);
    expect(find.text('节点 128 个'), findsOneWidget);
    expect(find.text('自动更新 · 每 60 分钟'), findsOneWidget);
    expect(
      find.text('订阅 URL  ************  ·  sub.example.com'),
      findsOneWidget,
    );
    expect(find.textContaining('拉取失败: HTTP 403'), findsOneWidget);
    expect(find.textContaining('保留上次节点'), findsOneWidget);
    expect(find.text('Mihomo 核心 · 就绪'), findsOneWidget);
  });

  testWidgets('更新按钮调用 refresh 并提示最新节点数', (tester) async {
    var refreshCalls = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/status') {
        return egressJson({'state': 'ready', 'version': 'v1.19.34'});
      }
      if (request.url.path.endsWith('/refresh')) {
        refreshCalls++;
        return egressJson({'subscription': egressSubscriptionJson(nodeCount: 9)});
      }
      return egressJson({'subscriptions': [egressSubscriptionJson()]});
    });
    await pumpEgress(
      tester,
      EgressSubscriptionsPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(
      find.byKey(const ValueKey('egress-subscription-refresh-sub_1')),
    );
    await tester.pumpAndSettle();
    expect(refreshCalls, 1);
    expect(find.textContaining('已更新 · 9 个节点'), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('删除被引用订阅显示引用代理列表', (tester) async {
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/status') {
        return egressJson({'state': 'ready'});
      }
      if (request.method == 'DELETE') {
        return egressJson({
          'error': {
            'code': 'in_use',
            'message': '订阅仍被订阅代理引用',
            'refs': ['香港 01', '日本 02'],
          },
        }, 409);
      }
      return egressJson({'subscriptions': [egressSubscriptionJson()]});
    });
    await pumpEgress(
      tester,
      EgressSubscriptionsPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(
      find.byKey(const ValueKey('egress-subscription-delete-sub_1')),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, '删除'));
    await tester.pumpAndSettle();
    expect(find.text('无法删除 主订阅'), findsOneWidget);
    expect(find.text('• 香港 01'), findsOneWidget);
    expect(find.text('• 日本 02'), findsOneWidget);
  });

  testWidgets('已有订阅后 active 刷新失败显示错误且可重试恢复', (tester) async {
    var listCalls = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/status') {
        return egressJson({'state': 'ready', 'version': 'v1.19.34'});
      }
      listCalls++;
      if (listCalls == 2) {
        return egressJson({
          'error': {'code': 'unknown', 'message': '刷新失败'},
        }, 500);
      }
      return egressJson({'subscriptions': [egressSubscriptionJson()]});
    });
    Widget page(bool active) =>
        EgressSubscriptionsPage(client: client, onOpenSettings: () {}, active: active);
    await pumpEgress(tester, page(true));
    expect(find.text('主订阅'), findsOneWidget);

    await tester.pumpWidget(
      MaterialApp(theme: buildAppTheme(), home: Scaffold(body: page(false))),
    );
    await tester.pumpWidget(
      MaterialApp(theme: buildAppTheme(), home: Scaffold(body: page(true))),
    );
    await tester.pumpAndSettle();
    expect(listCalls, 2);
    expect(find.text('请求失败'), findsOneWidget);
    expect(find.text('主订阅'), findsNothing);

    await tester.tap(find.text('重试'));
    await tester.pumpAndSettle();
    expect(find.text('主订阅'), findsOneWidget);
    expect(find.text('请求失败'), findsNothing);
  });

  testWidgets('空态和加载错误均可恢复', (tester) async {
    var listCalls = 0;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/status') {
        return egressJson({'state': 'disabled'});
      }
      listCalls++;
      if (listCalls == 1) {
        return egressJson({
          'error': {'code': 'unknown', 'message': '暂时不可用'},
        }, 500);
      }
      return egressJson({'subscriptions': []});
    });
    await pumpEgress(
      tester,
      EgressSubscriptionsPage(client: client, onOpenSettings: () {}),
    );
    expect(find.text('请求失败'), findsOneWidget);
    await tester.tap(find.text('重试'));
    await tester.pumpAndSettle();
    expect(find.textContaining('还没有代理订阅'), findsOneWidget);
    expect(find.text('添加订阅'), findsNWidgets(2));
  });
}
