import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/models.dart';
import 'package:msu_admin/pages/egress_subscription_form.dart';
import 'package:msu_admin/ui/unsaved_changes.dart';

import 'egress_test_support.dart';

Future<void> pumpSubscriptionForm(
  WidgetTester tester, {
  ProxySubscription? editing,
  ApiClient? client,
  UnsavedChangesController? unsaved,
  ValueChanged<bool>? onDone,
}) {
  return pumpEgress(
    tester,
    UnsavedChangesScope(
      controller: unsaved ?? UnsavedChangesController(),
      child: EgressSubscriptionForm(
        client:
            client ??
            egressClient(
              (_) async => egressJson({
                'subscription': egressSubscriptionJson(),
              }),
            ),
        editing: editing,
        onDone: onDone ?? (_) {},
      ),
    ),
  );
}

Future<void> tapSubscriptionButton(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('自动更新 Switch 关闭禁用间隔但保留已填值', (tester) async {
    await pumpSubscriptionForm(tester);
    final interval = find.byKey(
      const ValueKey('egress-subscription-interval'),
    );
    await tester.enterText(interval, '720');
    await tester.tap(
      find.byKey(const ValueKey('egress-subscription-auto-update')),
    );
    await tester.pumpAndSettle();
    TextFormField field = tester.widget(interval);
    expect(field.enabled, isFalse);
    expect(field.controller!.text, '720');

    await tester.tap(
      find.byKey(const ValueKey('egress-subscription-auto-update')),
    );
    await tester.pumpAndSettle();
    field = tester.widget(interval);
    expect(field.enabled, isTrue);
    expect(field.controller!.text, '720');
  });

  testWidgets('编辑 URL 默认纯星号，留空提交省略 url 字段', (tester) async {
    String? body;
    final client = egressClient((request) async {
      body = request.body;
      return egressJson({'subscription': egressSubscriptionJson()});
    });
    await pumpSubscriptionForm(
      tester,
      editing: ProxySubscription.fromJson(egressSubscriptionJson()),
      client: client,
    );
    final url = tester.widget<TextFormField>(
      find.byKey(const ValueKey('egress-subscription-url')),
    );
    expect(
      tester.widget<EditableText>(
        find.descendant(
          of: find.byKey(const ValueKey('egress-subscription-url')),
          matching: find.byType(EditableText),
        ),
      ).obscureText,
      isTrue,
    );
    expect(url.controller!.text, isEmpty);
    expect(find.text('************'), findsOneWidget);

    await tapSubscriptionButton(tester, find.widgetWithText(FilledButton, '保存'));
    final sent = jsonDecode(body!) as Map<String, dynamic>;
    expect(sent.containsKey('url'), isFalse);
    expect(sent['auto_update'], isTrue);
    expect(sent['interval_minutes'], 1440);
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('拉取失败显示后端原因并保留全部输入', (tester) async {
    final client = egressClient((request) async {
      return egressJson({
        'error': {
          'code': 'invalid_request',
          'message': '拉取失败: HTTP 403；原订阅未修改',
        },
      }, 400);
    });
    await pumpSubscriptionForm(tester, client: client);
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-name')),
      '失败订阅',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-url')),
      'https://user:token@example.com/private/path',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-interval')),
      '60',
    );
    await tapSubscriptionButton(tester, find.widgetWithText(FilledButton, '创建'));

    expect(find.textContaining('拉取失败: HTTP 403'), findsOneWidget);
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-subscription-name')),
      ).controller!.text,
      '失败订阅',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-subscription-url')),
      ).controller!.text,
      'https://user:token@example.com/private/path',
    );
    expect(
      tester.widget<TextFormField>(
        find.byKey(const ValueKey('egress-subscription-interval')),
      ).controller!.text,
      '60',
    );
  });

  testWidgets('订阅表单未保存修改接入统一 dirty 守卫', (tester) async {
    final unsaved = UnsavedChangesController();
    bool? done;
    await pumpSubscriptionForm(
      tester,
      unsaved: unsaved,
      onDone: (saved) => done = saved,
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-name')),
      '未保存订阅',
    );
    await tapSubscriptionButton(tester, find.widgetWithText(TextButton, '取消'));
    expect(find.text('有未保存的修改'), findsOneWidget);
    await tester.tap(find.text('放弃修改'));
    await tester.pumpAndSettle();
    expect(done, isFalse);
  });

  testWidgets('间隔校验限定 30–10080 分钟', (tester) async {
    var writes = 0;
    final client = egressClient((request) async {
      writes++;
      return egressJson({'subscription': egressSubscriptionJson()});
    });
    await pumpSubscriptionForm(tester, client: client);
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-name')),
      '订阅',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-url')),
      'https://example.com/sub',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-subscription-interval')),
      '29',
    );
    await tapSubscriptionButton(tester, find.widgetWithText(FilledButton, '创建'));
    expect(writes, 0);
    expect(find.text('更新间隔须为 30–10080 分钟'), findsOneWidget);
  });
}
