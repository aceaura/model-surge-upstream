import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msu_admin/models.dart';
import 'package:msu_admin/pages/egress_proxy_form.dart';
import 'package:msu_admin/ui/styled_dropdown.dart';
import 'package:msu_admin/ui/unsaved_changes.dart';

import 'egress_test_support.dart';

Future<List<String>> pumpProxyForm(
  WidgetTester tester, {
  ProxyProfile? editing,
  String kind = 'fixed',
  UnsavedChangesController? unsaved,
  ValueChanged<bool>? onDone,
}) async {
  final writes = <String>[];
  final client = egressClient((request) async {
    if (request.method != 'GET') writes.add(request.body);
    if (request.url.path == '/admin/egress/proxy-test') {
      return egressJson({'ok': true, 'latency_ms': 63, 'error': ''});
    }
    if (request.url.path.endsWith('/nodes')) {
      return egressJson({
        'nodes': [
          {'name': '香港 01', 'type': 'Shadowsocks'},
          {'name': '日本 02', 'type': 'Trojan'},
        ],
      });
    }
    return egressJson({
      'proxy': editing == null
          ? egressProfileJson(
              kind: kind,
              name: kind == 'fixed' ? '办公专线' : '香港 01',
            )
          : egressProfileJson(
              id: editing.id,
              kind: editing.kind,
              name: editing.name,
            ),
    });
  });
  final form = EgressProxyForm(
    client: client,
    subscriptions: [
      ProxySubscription.fromJson(egressSubscriptionJson()),
    ],
    kind: kind,
    editing: editing,
    onDone: onDone ?? (_) {},
  );
  await pumpEgress(
    tester,
    UnsavedChangesScope(
      controller: unsaved ?? UnsavedChangesController(),
      child: form,
    ),
  );
  return writes;
}

Future<void> tapVisible(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('固定代理编辑回填，密码省略保留、输入替换、空串清除', (tester) async {
    final editing = ProxyProfile.fromJson(egressProfileJson());
    final writes = await pumpProxyForm(tester, editing: editing);
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-proxy-name')),
      ).controller!.text,
      '办公专线',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-proxy-host')),
      ).controller!.text,
      'host.docker.internal',
    );
    expect(find.text('************'), findsOneWidget);

    for (var i = 0; i < 3; i++) {
      if (i == 1) {
        await tester.enterText(
          find.byKey(const ValueKey('egress-proxy-password')),
          'new-secret',
        );
      }
      if (i == 2) {
        await tapVisible(
          tester,
          find.byKey(const ValueKey('egress-proxy-clear-password')),
        );
      }
      await tapVisible(tester, find.widgetWithText(FilledButton, '保存'));
    }
    final bodies = writes
        .map((body) => jsonDecode(body) as Map<String, dynamic>)
        .toList();
    expect(bodies, hasLength(3));
    expect(bodies[0].containsKey('password'), isFalse);
    expect(bodies[1]['password'], 'new-secret');
    expect(bodies[2]['password'], '');
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('草稿测试只调用 proxy-test，结果就地显示且不保存', (tester) async {
    final writes = await pumpProxyForm(tester);
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-name')),
      '测试专线',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-host')),
      '127.0.0.1',
    );
    await tapVisible(tester, find.byKey(const ValueKey('egress-draft-test')));

    expect(writes, hasLength(1));
    final request = jsonDecode(writes.single) as Map<String, dynamic>;
    expect(request['draft']['name'], '测试专线');
    expect(request['draft']['host'], '127.0.0.1');
    expect(find.text('连接成功 · 63 ms'), findsOneWidget);
    expect(find.text('测试当前草稿，不会保存表单'), findsNothing);
  });

  testWidgets('未保存修改取消时接统一守卫，放弃后离开', (tester) async {
    final unsaved = UnsavedChangesController();
    bool? done;
    await pumpProxyForm(
      tester,
      unsaved: unsaved,
      onDone: (saved) => done = saved,
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-name')),
      '未保存名称',
    );
    await tapVisible(tester, find.widgetWithText(TextButton, '取消'));
    expect(find.text('有未保存的修改'), findsOneWidget);
    await tester.tap(find.text('放弃修改'));
    await tester.pumpAndSettle();
    expect(done, isFalse);
  });

  testWidgets('名称、端口、主机与仅密码校验在提交前拦截', (tester) async {
    final writes = await pumpProxyForm(tester);
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-host')),
      'http://proxy.local',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-port')),
      '0',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-password')),
      'secret',
    );
    await tapVisible(tester, find.widgetWithText(FilledButton, '创建'));

    expect(writes, isEmpty);
    expect(find.text('名称不能为空'), findsOneWidget);
    expect(find.text('端口须为 1–65535 的整数'), findsOneWidget);
    expect(find.text('主机不能包含路径或 userinfo'), findsOneWidget);
    expect(find.text('密码须配合用户名使用'), findsOneWidget);
  });

  testWidgets('订阅节点选择后默认命名，编辑时所属订阅禁用', (tester) async {
    final writes = await pumpProxyForm(tester, kind: 'subscription');
    await tapVisible(tester, find.byKey(const ValueKey('egress-node-picker-open')));
    expect(find.text('选择订阅节点'), findsOneWidget);
    await tester.tap(find.text('香港 01').last);
    await tester.pumpAndSettle();
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-proxy-name')),
      ).controller!.text,
      '香港 01',
    );
    await tapVisible(tester, find.widgetWithText(FilledButton, '创建'));
    final body = jsonDecode(writes.single) as Map<String, dynamic>;
    expect(body['kind'], 'subscription');
    expect(body['subscription_id'], 'sub_1');
    expect(body['node_name'], '香港 01');
    expect(body['name'], '香港 01');
    await tester.pump(const Duration(seconds: 3));

    final editing = ProxyProfile.fromJson(
      egressProfileJson(kind: 'subscription', name: '香港 01'),
    );
    await pumpProxyForm(tester, editing: editing);
    final dropdown = tester.widget<StyledDropdown>(
      find.descendant(
        of: find.byKey(const ValueKey('egress-proxy-subscription')),
        matching: find.byType(StyledDropdown),
      ),
    );
    expect(dropdown.enabled, isFalse);
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-proxy-name')),
      ).controller!.text,
      '香港 01',
    );
  });
}
