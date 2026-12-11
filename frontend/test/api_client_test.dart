import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/models.dart';

ApiClient clientReturning(
  int status,
  String body, {
  void Function(http.Request)? inspect,
}) {
  final mock = MockClient((request) async {
    inspect?.call(request);
    return http.Response(
      body,
      status,
      headers: {'content-type': 'application/json'},
    );
  });
  return ApiClient(
    baseUrl: 'http://127.0.0.1:8080',
    adminKey: 'adm',
    httpClient: mock,
  );
}

void main() {
  test(
    'upstream models uses account endpoint and parses selectable IDs',
    () async {
      Uri? seen;
      final client = clientReturning(
        200,
        jsonEncode({
          'account': '团队 + test',
          'queryable': true,
          'models': [
            {
              'id': 'qwen3.8-max',
              'display_name': '千问 Max',
              'efforts': ['high'],
            },
            {'id': 'qwen3-coder-plus'},
          ],
          'at': '2026-10-07T10:00:00Z',
        }),
        inspect: (request) {
          seen = request.url;
          expect(request.method, 'GET');
          expect(request.headers['Authorization'], 'Bearer adm');
        },
      );
      final report = await client.listUpstreamModels('团队 + test');
      expect(seen!.pathSegments, [
        'admin',
        'accounts',
        '团队 + test',
        'upstream-models',
      ]);
      expect(seen!.query, isEmpty);
      expect(report.queryable, isTrue);
      expect(report.models.map((e) => e.id), [
        'qwen3.8-max',
        'qwen3-coder-plus',
      ]);
      expect(report.models.first.displayName, '千问 Max');
      expect(report.models.last.displayName, isEmpty);
    },
  );

  test(
    'upstream model listing preserves unsupported and empty states',
    () async {
      for (final queryable in [false, true]) {
        final client = clientReturning(
          200,
          jsonEncode({'queryable': queryable, 'models': []}),
        );
        final report = await client.listUpstreamModels('kimi-1');
        expect(report.queryable, queryable);
        expect(report.models, isEmpty);
      }
    },
  );

  test(
    'upstream model errors preserve HTTP authentication and server message',
    () async {
      final unauthorized = clientReturning(401, '{}');
      expect(
        unauthorized.listUpstreamModels('kimi-1'),
        throwsA(isA<UnauthorizedException>()),
      );
      final unavailable = clientReturning(
        502,
        jsonEncode({
          'error': {
            'code': 'upstream_unavailable',
            'message': '上游模型列表获取失败',
            'status': 502,
          },
        }),
      );
      expect(
        unavailable.listUpstreamModels('kimi-1'),
        throwsA(
          isA<ValidationException>().having(
            (e) => e.message,
            'message',
            '上游模型列表获取失败',
          ),
        ),
      );
    },
  );

  test('proxy import sends credentials and parses revealed endpoints', () async {
    Uri? uri;
    String? body;
    final client = clientReturning(200, jsonEncode({
      'egresses': [{
        'id': 'remote-1',
        'name': '东京节点',
        'endpoint': {
          'http_url': 'http://alice:secret@proxy.example:18080',
          'socks5_url': 'socks5h://alice:secret@proxy.example:11080',
        },
      }],
    }), inspect: (r) {
      uri = r.url;
      body = r.body;
    });
    final result = await client.importEgressProxies(
      address: 'http://127.0.0.1:8190',
      key: 'proxy-admin',
    );
    expect(uri!.path, '/admin/egress/proxy-import');
    expect(jsonDecode(body!), {
      'address': 'http://127.0.0.1:8190',
      'key': 'proxy-admin',
    });
    expect(result.single.id, 'remote-1');
    expect(result.single.endpoint.httpUrl, contains('18080'));
    final selection = result.single.selection('socks5')!;
    expect(selection.scheme, 'socks5');
    expect(selection.host, 'proxy.example');
    expect(selection.port, 11080);
    expect(selection.username, 'alice');
    expect(selection.password, 'secret');
  });

  test('unauthorized maps to UnauthorizedException', () async {
    final client = clientReturning(401, '{"error":{"code":"unauthorized"}}');
    expect(client.listAccounts(), throwsA(isA<UnauthorizedException>()));
  });

  test('validation error carries the server message and code', () async {
    final client = clientReturning(400, jsonEncode({
      'error': {
        'code': 'invalid_protocol',
        'message': 'provider "kimi" does not support protocol "responses"',
        'status': 400,
      }
    }));
    try {
      await client.listAccounts();
      fail('expected ValidationException');
    } on ValidationException catch (e) {
      expect(e.code, 'invalid_protocol');
      expect(e.message, contains('does not support protocol'));
      expect(e.status, 400);
    }
  });

  test('unreachable service maps to UnreachableException with the address',
      () async {
    final mock = MockClient((_) async => throw const HttpExceptionStub());
    final client = ApiClient(
        baseUrl: 'http://127.0.0.1:9', adminKey: 'adm', httpClient: mock);
    try {
      await client.listAccounts();
      fail('expected UnreachableException');
    } on UnreachableException catch (e) {
      expect(e.baseUrl, 'http://127.0.0.1:9');
      expect(e.message, contains('http://127.0.0.1:9'));
    }
  });

  test('non-json error body still yields a validation error', () async {
    final client = clientReturning(500, '<html>oops</html>');
    expect(client.listAccounts(), throwsA(isA<ValidationException>()));
  });

  test('admin key is sent as a bearer token', () async {
    String? auth;
    final client = clientReturning(200, '{"accounts":[]}',
        inspect: (r) => auth = r.headers['Authorization']);
    await client.listAccounts();
    expect(auth, 'Bearer adm');
  });

  test('trailing slash in base url does not double up', () async {
    Uri? seen;
    final mock = MockClient((request) async {
      seen = request.url;
      return http.Response('{"accounts":[]}', 200);
    });
    final client = ApiClient(
        baseUrl: 'http://127.0.0.1:8080/', adminKey: 'adm', httpClient: mock);
    await client.listAccounts();
    expect(seen!.path, '/admin/accounts');
  });

  test('204 responses decode as empty', () async {
    final client = clientReturning(204, '');
    await client.deleteModel('kimi-1/k2');
  });

  test('account parsing keeps the masked key only', () async {
    final client = clientReturning(200, jsonEncode({
      'accounts': [
        {
          'name': 'kimi-1',
          'provider_id': 'kimi.global.subscribe.coding',
          'credential': {'kind': 'api_key', 'api_key': 'sk-l***efgh'},
          'base_url': '',
          'headers': {'x-trace': 'on'},
          'enabled': true,
        }
      ]
    }));
    final accounts = await client.listAccounts();
    expect(accounts.single.maskedApiKey, 'sk-l***efgh');
    expect(accounts.single.headers['x-trace'], 'on');
    expect(accounts.single.enabled, isTrue);
  });

  test('provider without a quota block is not queryable', () async {
    final client = clientReturning(200, jsonEncode({
      'providers': [
        {
          'id': 'anthropic.global.api.standard',
          'display_name': 'Anthropic',
          'website': 'https://www.anthropic.com',
          'base_url': 'https://api.anthropic.com',
          'protocols': ['anthropic'],
          'auth': 'anthropic_key',
          'credential': 'api_key',
          'billing': 'paygo',
          'region': 'Global',
        },
        {
          'id': 'deepseek.global.api.standard',
          'display_name': 'DeepSeek',
          'website': 'https://platform.deepseek.com',
          'base_url': 'https://api.deepseek.com',
          'protocols': ['anthropic', 'chat_completions'],
          'auth': 'bearer',
          'credential': 'api_key',
          'quota_queryable': true,
        },
      ]
    }));
    final providers = await client.listProviders();
    expect(providers.first.quotaQueryable, isFalse);
    expect(providers.first.billing, 'paygo');
    expect(providers.first.billingLabel, '按量计费');
    expect(providers.first.region, 'Global');
    expect(providers.first.regionLabel, '全球');
    expect(providers.last.quotaQueryable, isTrue);
  });

  test('update omits the api key when it is blank', () async {
    Map<String, dynamic>? sent;
    final mock = MockClient((request) async {
      sent = jsonDecode(request.body) as Map<String, dynamic>;
      return http.Response(
          jsonEncode({'account': {'name': 'kimi-1', 'enabled': false}}), 200);
    });
    final client = ApiClient(
        baseUrl: 'http://127.0.0.1:8080', adminKey: 'adm', httpClient: mock);
    await client.updateAccount(name: 'kimi-1', apiKey: '', enabled: false);
    expect(sent!.containsKey('api_key'), isFalse,
        reason: 'blank key must not overwrite the stored credential');
    expect(sent!['enabled'], isFalse);
  });

  test('update only sends update_models after explicit confirmation', () async {
    final sent = <Map<String, dynamic>>[];
    final mock = MockClient((request) async {
      sent.add(jsonDecode(request.body) as Map<String, dynamic>);
      return http.Response(
          jsonEncode({'account': {'name': 'kimi-1', 'enabled': true}}), 200);
    });
    final client = ApiClient(
        baseUrl: 'http://127.0.0.1:8080', adminKey: 'adm', httpClient: mock);
    await client.updateAccount(name: 'kimi-1', enabled: true);
    await client.updateAccount(
        name: 'kimi-1', enabled: true, updateModels: true);
    expect(sent[0].containsKey('update_models'), isFalse);
    expect(sent[1]['update_models'], isTrue);
  });

  test('quota report parses the not-queryable shape', () async {
    final client = clientReturning(200,
        jsonEncode({'account': 'kimi-1', 'queryable': false, 'meters': []}));
    final report = await client.queryQuota('kimi-1');
    expect(report.queryable, isFalse);
    expect(report.meters, isEmpty);
  });

  test('quota report parses every meter', () async {
    final client = clientReturning(
        200,
        jsonEncode({
          'account': 'ds-1',
          'queryable': true,
          'meters': [
            {
              'kind': 'balance',
              'unit': 'currency',
              'currency': 'CNY',
              'label': 'CNY',
              'remaining': 12.34,
              'reset': 'prepaid',
            },
            {
              'kind': 'usage',
              'unit': 'currency',
              'used': 42,
              'reset': 'monthly',
              'reset_at': '2026-10-01T00:00:00Z',
            },
            {
              'kind': 'rate_limit',
              'unit': 'tokens',
              'label': 'tokens',
              'remaining': 9000,
              'total': 10000,
            },
          ],
        }));
    final report = await client.queryQuota('ds-1');
    expect(report.meters, hasLength(3));
    expect(report.meters[0].title, '余额·CNY');
    expect(report.meters[0].amount(report.meters[0].remaining), '12.34 CNY');
    expect(report.meters[1].used, 42);
    expect(report.meters[1].resetAt, isNotNull);
    expect(report.meters[2].unit, 'tokens');
    expect(report.meters[2].amount(report.meters[2].total), '10000.0 token');
  });

  test('testModel hits the multi-segment id path and parses the result',
      () async {
    String? gotPath;
    String? gotMethod;
    final client = clientReturning(
      200,
      '{"ok":false,"status_code":401,"latency_ms":87,"error":"上游返回 HTTP 401"}',
      inspect: (req) {
        gotPath = req.url.path;
        gotMethod = req.method;
      },
    );
    final res = await client.testModel('ds-1/v4');
    expect(gotMethod, 'POST');
    expect(gotPath, '/admin/model-test/ds-1/v4'); // id 含 /,不编码
    expect(res.ok, isFalse);
    expect(res.statusCode, 401);
    expect(res.latencyMs, 87);
    expect(res.error, contains('401'));
  });

  test('testAccount hits the account-test path and parses the result',
      () async {
    String? gotPath;
    String? gotMethod;
    final client = clientReturning(
      200,
      '{"ok":true,"status_code":403,"latency_ms":41}',
      inspect: (req) {
        gotPath = req.url.path;
        gotMethod = req.method;
      },
    );
    final res = await client.testAccount('team/a');
    expect(gotMethod, 'POST');
    expect(gotPath, '/admin/account-test/team/a'); // name 含 /,不编码
    // ok 与状态码由服务端判定,客户端原样透传(此处是无模型退回可达性的形态)。
    expect(res.ok, isTrue);
    expect(res.statusCode, 403);
    expect(res.latencyMs, 41);
  });

  test('sendChatMessage encodes images and omits the field when empty',
      () async {
    Map<String, dynamic>? withImages;
    final c1 = clientReturning(200, '{"messages":[]}',
        inspect: (req) =>
            withImages = jsonDecode(utf8.decode(req.bodyBytes)));
    await c1.sendChatMessage('s1',
        modelId: 'm', content: '看图', images: const [
          ChatAttachment(mime: 'image/png', data: 'aGVsbG8='),
        ]);
    expect(withImages, {
      'model_id': 'm',
      'content': '看图',
      'images': [
        {'mime': 'image/png', 'data': 'aGVsbG8='},
      ],
    });

    // 无图请求体保持旧形态：不带 images 键。
    Map<String, dynamic>? plain;
    final c2 = clientReturning(200, '{"messages":[]}',
        inspect: (req) => plain = jsonDecode(utf8.decode(req.bodyBytes)));
    await c2.sendChatMessage('s1', modelId: 'm', content: '纯文本');
    expect(plain, {'model_id': 'm', 'content': '纯文本'});
  });

  test('ChatMessage parses attachments, defaulting to empty list', () async {
    final client = clientReturning(200, jsonEncode({
      'messages': [
        {
          'id': 1,
          'role': 'user',
          'content': '看图',
          'attachments': [
            {'mime': 'image/png', 'data': 'aGVsbG8='},
          ],
          'created_at': '2026-10-01T08:00:00Z',
        },
        {'id': 2, 'role': 'assistant', 'content': '看到了'},
      ],
    }));
    final msgs = await client.sendChatMessage('s1', modelId: 'm', content: 'x');
    expect(msgs[0].attachments.single.mime, 'image/png');
    expect(msgs[0].attachments.single.data, 'aGVsbG8=');
    expect(msgs[1].attachments, isEmpty, reason: '老响应无 attachments 字段');
  });
  test('egress fixed proxy update preserves or explicitly clears password', () async {
    final sent = <Map<String, dynamic>>[];
    final client = clientReturning(
      200,
      jsonEncode({
        'proxy': {'id': 'px_1', 'name': '办公专线', 'kind': 'fixed'},
      }),
      inspect: (request) =>
          sent.add(jsonDecode(request.body) as Map<String, dynamic>),
    );
    await client.updateEgressProxy(
      'px_1',
      kind: 'fixed',
      name: '办公专线',
      host: 'host.docker.internal',
      port: 7890,
    );
    await client.updateEgressProxy(
      'px_1',
      kind: 'fixed',
      name: '办公专线',
      host: 'host.docker.internal',
      port: 7890,
      password: '',
    );
    expect(sent[0].containsKey('password'), isFalse);
    expect(sent[1].containsKey('password'), isTrue);
    expect(sent[1]['password'], '');
    expect(sent[1]['kind'], 'fixed');
    expect(sent[1]['port'], 7890);
  });

  test('egress draft test and node query follow the admin contract', () async {
    final requests = <http.Request>[];
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:8080',
      adminKey: 'adm',
      httpClient: MockClient((request) async {
        requests.add(request);
        if (request.url.path.endsWith('/proxy-test')) {
          return http.Response(
            '{"ok":true,"latency_ms":42,"error":""}',
            200,
          );
        }
        return http.Response(
          jsonEncode({
            'nodes': [
              {'name': '香港 01', 'type': 'Shadowsocks', 'added': false},
            ],
          }),
          200,
          headers: {'content-type': 'application/json; charset=utf-8'},
        );
      }),
    );
    final test = await client.testEgressProxyDraft(
      draft: const {
        'kind': 'fixed',
        'name': 'draft',
        'scheme': 'socks5h',
        'host': 'proxy.local',
        'port': 1080,
        'password': '',
      },
      fallbackId: 'px_1',
    );
    expect(test.ok, isTrue);
    expect(test.latencyMs, 42);
    final draftBody =
        jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect(draftBody['fallback_id'], 'px_1');
    expect(draftBody['draft'], isA<Map<String, dynamic>>());

  });

  test('egress delete conflict parses refs as InUseException', () async {
    final client = clientReturning(
      409,
      jsonEncode({
        'error': {
          'code': 'in_use',
          'message': '出口代理仍被引用',
          'refs': ['kimi-1', '团队/备用'],
        },
      }),
    );
    try {
      await client.deleteEgressProxy('px_1');
      fail('expected InUseException');
    } on InUseException catch (e) {
      expect(e.status, 409);
      expect(e.code, 'in_use');
      expect(e.refs, ['kimi-1', '团队/备用']);
    }
  });

  test('account egress view round-trips proxy_id without secrets', () {
    final account = Account.fromJson(const {
      'name': 'kimi-1',
      'provider_id': 'kimi',
      'enabled': true,
      'proxy_id': 'px_1',
      'egress': {
        'name': '香港固定',
        'kind': 'fixed',
        'summary': 'socks5h://127.0.0.1:1080',
        'status': 'test_failed',
      },
    });
    expect(account.proxyId, 'px_1');
    expect(account.egress!.summary, 'socks5h://127.0.0.1:1080');
    expect(account.egress!.status, 'test_failed');
    expect(account.toJson()['proxy_id'], 'px_1');
    expect(account.toJson().containsKey('password'), isFalse);
    expect(account.toJson().containsKey('url'), isFalse);
  });
}

/// HttpExceptionStub 模拟传输层失败。
class HttpExceptionStub implements Exception {
  const HttpExceptionStub();
}
