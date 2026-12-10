import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msu_admin/models.dart';
import 'package:msu_admin/pages/egress_proxy_form.dart';

import 'egress_test_support.dart';

void main() {
  testWidgets('必填与端口错误本地校验，不发请求', (tester) async {
    var requests = 0;
    final client = egressClient((request) async {
      requests++;
      return egressJson(const {});
    });
    await pumpEgress(
      tester,
      EgressProxyForm(client: client, onDone: (_) {}),
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-port')),
      '70000',
    );
    await tester.tap(find.text('创建'));
    await tester.pump();
    expect(find.text('名称不能为空'), findsOneWidget);
    expect(find.text('主机不能为空'), findsOneWidget);
    expect(find.text('端口须为 1–65535 的整数'), findsOneWidget);
    expect(requests, 0);
  });

  testWidgets('固定代理提交完整字段', (tester) async {
    http.Request? saved;
    final client = egressClient((request) async {
      if (request.method == 'POST' && request.url.path == '/admin/egress/proxies') {
        saved = request;
        return egressJson({
          'proxy': fixedProfile(name: '东京固定', host: 'proxy.example'),
        });
      }
      return egressJson(const {});
    });
    final done = <bool>[];
    await pumpEgress(
      tester,
      EgressProxyForm(client: client, onDone: done.add),
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-name')),
      '东京固定',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-host')),
      'proxy.example',
    );
    await tester.enterText(find.byKey(const ValueKey('egress-proxy-port')), '11080');
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-username')),
      'alice',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-proxy-password')),
      'secret',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    final body = jsonDecode(saved!.body) as Map<String, dynamic>;
    expect(body['kind'], 'fixed');
    expect(body['scheme'], 'http');
    expect(body['host'], 'proxy.example');
    expect(body['port'], 11080);
    expect(body['username'], 'alice');
    expect(body['password'], 'secret');
    expect(done, [true]);
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('编辑时留空密码提交 null 表示不变', (tester) async {
    http.Request? saved;
    final client = egressClient((request) async {
      saved = request;
      return egressJson({'proxy': fixedProfile()});
    });
    await pumpEgress(
      tester,
      EgressProxyForm(
        client: client,
        editing: ProxyProfile.fromJson(fixedProfile()),
        onDone: (_) {},
      ),
    );
    expect(find.byKey(const ValueKey('egress-proxy-password')), findsOneWidget);
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(saved!.method, 'PUT');
    expect((jsonDecode(saved!.body) as Map<String, dynamic>)['password'], isNull);
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('Proxy 导入返回列表并可选择协议回填全部字段', (tester) async {
    http.Request? imported;
    http.Request? saved;
    final client = egressClient((request) async {
      if (request.url.path == '/admin/egress/proxy-import') {
        imported = request;
        return egressJson({
          'egresses': [
            {
              'id': 'remote-1',
              'name': '东京 · node-a',
              'endpoint': {
                'http_url': 'http://alice:secret@proxy.example:18080',
                'socks5_url': 'socks5h://alice:secret@proxy.example:11080',
              },
            },
          ],
        });
      }
      saved = request;
      return egressJson({'proxy': fixedProfile()});
    });
    await pumpEgress(
      tester,
      EgressProxyForm(client: client, onDone: (_) {}),
    );
    await tester.tap(find.byKey(const ValueKey('egress-proxy-import')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('egress-import-address')),
      'http://127.0.0.1:8190',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-import-key')),
      'proxy-admin',
    );
    await tester.tap(find.byKey(const ValueKey('egress-import-load')));
    await tester.pumpAndSettle();
    expect(imported!.method, 'POST');
    expect(imported!.headers['authorization'], 'Bearer adm');
    expect(jsonDecode(imported!.body), {
      'address': 'http://127.0.0.1:8190',
      'key': 'proxy-admin',
    });
    expect(find.byKey(const ValueKey('egress-import-option-remote-1')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('egress-import-scheme')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('SOCKS5H').last);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('egress-import-confirm')));
    await tester.pumpAndSettle();

    String value(String key) => tester
        .widget<TextFormField>(find.byKey(ValueKey(key)))
        .controller!
        .text;
    expect(value('egress-proxy-name'), '东京 · node-a');
    expect(value('egress-proxy-host'), 'proxy.example');
    expect(value('egress-proxy-port'), '11080');
    expect(value('egress-proxy-username'), 'alice');
    expect(value('egress-proxy-password'), 'secret');
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    final body = jsonDecode(saved!.body) as Map<String, dynamic>;
    expect(body['scheme'], 'socks5h');
    expect(body['host'], 'proxy.example');
    expect(body['port'], 11080);
    expect(body['password'], 'secret');
    await tester.pump(const Duration(seconds: 3));
  });

  testWidgets('Proxy 服务不可达时导入对话框显示错误且可重试', (tester) async {
    final client = egressClient((request) async {
      throw http.ClientException('connection refused');
    });
    await pumpEgress(
      tester,
      EgressProxyForm(client: client, onDone: (_) {}),
    );
    await tester.tap(find.byKey(const ValueKey('egress-proxy-import')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('egress-import-address')),
      'http://127.0.0.1:8190',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-import-key')),
      'proxy-admin',
    );
    await tester.tap(find.byKey(const ValueKey('egress-import-load')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('egress-import-error')), findsOneWidget);
    expect(find.textContaining('无法连接服务'), findsOneWidget);
  });

  testWidgets('导入后取消会触发未保存变更确认', (tester) async {
    final client = egressClient((request) async {
      return egressJson({
        'egresses': [
          {
            'id': 'remote-1',
            'name': '东京 · node-a',
            'endpoint': {
              'http_url': 'http://alice:secret@proxy.example:18080',
              'socks5_url': 'socks5h://alice:secret@proxy.example:11080',
            },
          },
        ],
      });
    });
    await pumpEgress(
      tester,
      EgressProxyForm(client: client, onDone: (_) {}),
    );
    await tester.tap(find.byKey(const ValueKey('egress-proxy-import')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('egress-import-address')),
      'http://127.0.0.1:8190',
    );
    await tester.enterText(
      find.byKey(const ValueKey('egress-import-key')),
      'proxy-admin',
    );
    await tester.tap(find.byKey(const ValueKey('egress-import-load')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('egress-import-confirm')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存的修改'), findsOneWidget);
  });
}
