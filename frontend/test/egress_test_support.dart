import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msu_admin/api_client.dart';
import 'package:msu_admin/models.dart';
import 'package:msu_admin/theme.dart';

ApiClient egressClient(Future<http.Response> Function(http.Request request) handler) {
  return ApiClient(
    baseUrl: 'http://127.0.0.1:8080',
    adminKey: 'adm',
    httpClient: MockClient(handler),
  );
}

http.Response egressJson(Object body, [int status = 200]) {
  return http.Response(
    jsonEncode(body),
    status,
    headers: {'content-type': 'application/json; charset=utf-8'},
  );
}

Map<String, dynamic> fixedProfile({
  String id = 'fixed-1',
  String name = '香港固定',
  String scheme = 'socks5h',
  String host = '127.0.0.1',
  int port = 1080,
  bool password = true,
  String status = 'untested',
  Map<String, dynamic>? lastTest,
  int accountCount = 0,
}) {
  return {
    'id': id,
    'kind': 'fixed',
    'name': name,
    'scheme': scheme,
    'host': host,
    'port': port,
    'username': 'alice',
    'password': password,
    'status': status,
    'last_test': lastTest,
    'account_count': accountCount,
  };
}

Future<void> pumpEgress(WidgetTester tester, Widget child) async {
  tester.view.physicalSize = const Size(1400, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: child));
  await tester.pumpAndSettle();
}

final importedEgress = ImportedProxyEgress(
  id: 'remote-1',
  name: '东京 · node-a',
  endpoint: const ProxyImportEndpoint(
    httpUrl: 'http://alice:secret@proxy.example:18080',
    socks5Url: 'socks5h://alice:secret@proxy.example:11080',
  ),
);
