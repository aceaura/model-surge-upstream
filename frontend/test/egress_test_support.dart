import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/theme.dart';

ApiClient egressClient(Future<http.Response> Function(http.Request) handler) {
  return ApiClient(
    baseUrl: 'http://127.0.0.1:8080',
    adminKey: 'adm',
    httpClient: MockClient(handler),
  );
}

http.Response egressJson(Object? body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: {'content-type': 'application/json; charset=utf-8'},
);

Map<String, dynamic> egressProfileJson({
  String id = 'px_1',
  String name = '办公专线',
  String kind = 'fixed',
  String status = 'ready',
  int accountCount = 0,
  Map<String, dynamic>? lastTest,
}) => {
  'id': id,
  'name': name,
  'kind': kind,
  if (kind == 'fixed') ...{
    'scheme': 'http',
    'host': 'host.docker.internal',
    'port': 7890,
    'username': 'operator',
    'has_password': true,
    'summary': 'http host.docker.internal:7890',
  } else ...{
    'subscription_id': 'sub_1',
    'subscription_name': '主订阅',
    'node_name': name,
    'node_type': 'Shadowsocks',
    'listen_port': 17890,
    'summary': '主订阅 · $name',
  },
  'status': status,
  'account_count': accountCount,
  'last_test': ?lastTest,
};

Map<String, dynamic> egressSubscriptionJson({
  String id = 'sub_1',
  String name = '主订阅',
  int nodeCount = 2,
  bool autoUpdate = true,
  int intervalMinutes = 1440,
  String lastError = '',
}) => {
  'id': id,
  'name': name,
  'has_url': true,
  'url_host': 'sub.example.com',
  'auto_update': autoUpdate,
  'interval_minutes': intervalMinutes,
  'node_count': nodeCount,
  'updated_ok_at': '2026-12-09T17:20:00Z',
  'last_error': lastError,
  if (lastError.isNotEmpty) 'last_error_at': '2026-12-10T01:20:00Z',
};

Future<void> pumpEgress(
  WidgetTester tester,
  Widget page, {
  Size size = const Size(1400, 1000),
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(theme: buildAppTheme(), home: Scaffold(body: page)),
  );
  await tester.pumpAndSettle();
}
