/// 客户端与 backend 的唯一 HTTP 出口。
///
/// 三类失败分开建模，让界面能给出可操作提示而不是通用文案：
/// 服务不可达 / 管理密钥无效 / 服务端校验错误。
/// 本文件不打印任何日志——管理密钥会出现在请求头上。
library;

import 'dart:convert';

import 'package:http/http.dart' as http;

import 'models.dart';

sealed class ApiException implements Exception {
  const ApiException(this.message);
  final String message;
  @override
  String toString() => message;
}

/// 服务不可达。携带所用地址，便于运维者核对配置。
class UnreachableException extends ApiException {
  const UnreachableException(this.baseUrl, String message) : super(message);
  final String baseUrl;
}

/// 管理密钥无效。
class UnauthorizedException extends ApiException {
  const UnauthorizedException() : super('管理密钥无效');
}

/// 服务端校验类错误，message 直接取服务返回的说明。
class ValidationException extends ApiException {
  const ValidationException(this.code, super.message, this.status);
  final String code;
  final int status;
}

/// 删除被引用资源时的 409 冲突；refs 为账号名或订阅代理名。
class InUseException extends ValidationException {
  const InUseException(String message, this.refs) : super('in_use', message, 409);

  final List<String> refs;
}

class ApiClient {
  ApiClient({
    required this.baseUrl,
    required this.adminKey,
    http.Client? httpClient,
  }) : _http = httpClient ?? http.Client();

  final String baseUrl;
  final String adminKey;
  final http.Client _http;

  static const _timeout = Duration(seconds: 15);

  Map<String, String> get _headers => {
    'Authorization': 'Bearer $adminKey',
    'Content-Type': 'application/json',
  };

  Uri _uri(String path, [Map<String, String>? query]) {
    final root = baseUrl.endsWith('/')
        ? baseUrl.substring(0, baseUrl.length - 1)
        : baseUrl;
    return Uri.parse('$root$path').replace(queryParameters: query);
  }

  Future<Map<String, dynamic>> _send(
    String method,
    String path, {
    Map<String, String>? query,
    Map<String, dynamic>? body,
    Duration? timeout,
  }) async {
    final uri = _uri(path, query);
    final request = http.Request(method, uri)..headers.addAll(_headers);
    if (body != null) {
      request.body = jsonEncode(body);
    }

    http.Response response;
    try {
      final streamed = await _http.send(request).timeout(timeout ?? _timeout);
      response = await http.Response.fromStream(streamed);
    } catch (e) {
      throw UnreachableException(baseUrl, '无法连接服务：$baseUrl');
    }

    if (response.statusCode == 401) {
      throw const UnauthorizedException();
    }
    if (response.statusCode == 204) {
      return const {};
    }
    if (response.statusCode >= 200 && response.statusCode < 300) {
      if (response.body.isEmpty) return const {};
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _validationOf(response);
  }

  ValidationException _validationOf(http.Response response) {
    try {
      final decoded = jsonDecode(response.body) as Map<String, dynamic>;
      final error = decoded['error'] as Map<String, dynamic>;
      final code = error['code'] as String? ?? 'unknown';
      final message = error['message'] as String? ?? '请求失败';
      if (response.statusCode == 409 && code == 'in_use') {
        return InUseException(
          message,
          (error['refs'] as List<dynamic>? ?? const [])
              .map((e) => '$e')
              .toList(growable: false),
        );
      }
      return ValidationException(code, message, response.statusCode);
    } catch (_) {
      return ValidationException(
        'unknown',
        '请求失败（HTTP ${response.statusCode}）',
        response.statusCode,
      );
    }
  }

  Future<List<ProviderSpec>> listProviders() async {
    final body = await _send('GET', '/admin/providers');
    return (body['providers'] as List<dynamic>? ?? const [])
        .map((e) => ProviderSpec.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<List<Account>> listAccounts() async {
    final body = await _send('GET', '/admin/accounts');
    return (body['accounts'] as List<dynamic>? ?? const [])
        .map((e) => Account.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// 返回账号与其模型数，模型数用于删除确认文案。
  Future<(Account, int)> getAccount(String name) async {
    final body = await _send('GET', '/admin/accounts/$name');
    return (
      Account.fromJson(body['account'] as Map<String, dynamic>),
      body['model_count'] as int? ?? 0,
    );
  }

  /// 账号凭据明文揭示:密钥框「眼睛」专用通道。常规读取只有掩码视图,
  /// 完整值仅经此接口返回。
  Future<Map<String, dynamic>> fetchAccountCredential(String name) async {
    final body = await _send('GET', '/admin/accounts/$name/credential');
    return body['credential'] as Map<String, dynamic>? ?? {};
  }

  Future<Account> createAccount({
    required String name,
    required String providerId,
    required String apiKey,
    String? baseUrl,
    Map<String, String>? headers,
    Map<String, dynamic>? quotaSettings,
    bool enabled = true,
    Map<String, dynamic>? credential,
    bool verifyBailian = false,
    String? proxyId,
  }) async {
    final body = await _send(
      'POST',
      '/admin/accounts',
      body: {
        'name': name,
        'provider_id': providerId,
        // 完整 credential 对象(oauth_refresh 等)优先于 api_key 简写。
        if (credential != null) 'credential': credential else 'api_key': apiKey,
        'base_url': ?baseUrl,
        'headers': ?headers,
        'quota_settings': ?quotaSettings,
        'proxy_id': ?proxyId,
        'enabled': enabled,
        if (verifyBailian) 'verify_bailian': true,
      },
      // 新 AK/SK 的普通保存也会签发并验证三个额度端点。
      timeout: const Duration(seconds: 60),
    );
    return Account.fromJson(body['account'] as Map<String, dynamic>);
  }

  /// apiKey 为空表示保留服务端已存的凭据。
  /// credential(oauth 登录态)非空时整体替换凭据,优先于 apiKey。
  /// quotaSettings 为 null 表示保留原配置;传空 Map 表示清除。
  Future<Account> updateAccount({
    required String name,
    String? providerId,
    String? apiKey,
    String? baseUrl,
    Map<String, String>? headers,
    Map<String, dynamic>? quotaSettings,
    required bool enabled,
    Map<String, dynamic>? credential,
    bool updateModels = false,
    bool verifyBailian = false,
    String? proxyId,
  }) async {
    final body = await _send(
      'PUT',
      '/admin/accounts/$name',
      body: {
        'provider_id': ?providerId,
        if (credential != null)
          'credential': credential
        else if (apiKey != null && apiKey.isNotEmpty)
          'api_key': apiKey,
        'base_url': ?baseUrl,
        'headers': ?headers,
        'quota_settings': ?quotaSettings,
        'proxy_id': ?proxyId,
        'enabled': enabled,
        if (updateModels) 'update_models': true,
        if (verifyBailian) 'verify_bailian': true,
      },
      // 新 AK/SK 的普通保存也会签发并验证三个额度端点。
      timeout: const Duration(seconds: 60),
    );
    return Account.fromJson(body['account'] as Map<String, dynamic>);
  }

  Future<List<String>> deleteAccount(String name) async {
    final body = await _send('DELETE', '/admin/accounts/$name');
    return (body['deleted_models'] as List<dynamic>? ?? const [])
        .cast<String>();
  }

  /// 账号页拖拽排序落库:全量账号名的新顺序。
  Future<void> reorderAccounts(List<String> names) =>
      _send('POST', '/admin/accounts/reorder', body: {'names': names});

  /// 模型页拖拽排序落库:全量模型 id 的新顺序。
  Future<void> reorderModels(List<String> ids) =>
      _send('POST', '/admin/models/reorder', body: {'ids': ids});

  Future<List<UpstreamModel>> listModels({String? account}) async {
    final body = await _send(
      'GET',
      '/admin/models',
      query: account == null ? null : {'account': account},
    );
    return (body['models'] as List<dynamic>? ?? const [])
        .map((e) => UpstreamModel.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<UpstreamModelListing> listUpstreamModels(String account) async {
    final body = await _send(
      'GET',
      '/admin/accounts/${Uri.encodeComponent(account)}/upstream-models',
    );
    return UpstreamModelListing.fromJson(body);
  }

  Future<UpstreamModel> createModel({
    required String id,
    required String account,
    required String nativeModel,
    required String protocol,
    required Map<String, dynamic> defaults,
    required Map<String, dynamic> overrides,
    List<EffortEntry>? efforts,
    String? effortFormat,
    String? effortIn,
    String? effortOff,
    Map<String, int>? effortBudgets,
    bool effortEnabled = true,
    List<String>? strip,
    int retryMaxAttempts = 3,
    bool enabled = true,
  }) async {
    final body = await _send(
      'POST',
      '/admin/models',
      body: {
        'id': id,
        'account': account,
        'native_model': nativeModel,
        'protocol': protocol,
        'defaults': defaults,
        'overrides': overrides,
        // efforts 恒带键:数组=显式声明(空数组=不支持);null=自动仅存量兼容,表单不写。
        'efforts': efforts?.map((e) => e.toJson()).toList(),
        // 表单恒带键:空串=协议内置映射;非空=显式格式(服务端校验枚举)。
        'effort_format': ?effortFormat,
        // 双端转换:入口格式(空=auto)、关思考落定、预算覆盖(空=内置表)。
        'effort_in': ?effortIn,
        'effort_off': ?effortOff,
        'effort_budgets': ?effortBudgets,
        // 推理档转换总开关:恒带键,false=转发面不读不写不剥离。
        'effort_enabled': effortEnabled,
        // 清除配置:恒带键,点路径数组(空数组=不清除)。
        'strip': ?strip,
        'retry_max_attempts': retryMaxAttempts,
        'enabled': enabled,
      },
    );
    return UpstreamModel.fromJson(body['model'] as Map<String, dynamic>);
  }

  Future<UpstreamModel> updateModel({
    required String id,
    String? newId,
    String? account,
    String? nativeModel,
    String? protocol,
    Map<String, dynamic>? defaults,
    Map<String, dynamic>? overrides,
    List<EffortEntry>? efforts,
    String? effortFormat,
    String? effortIn,
    String? effortOff,
    Map<String, int>? effortBudgets,
    bool effortEnabled = true,
    List<String>? strip,
    int? retryMaxAttempts,
    required bool enabled,
  }) async {
    final body = await _send(
      'PUT',
      '/admin/models/$id',
      body: {
        // 改名:newId 非空且与路径 id 不同,服务端把主键改写为新标识。
        'id': ?newId,
        'account': ?account,
        'native_model': ?nativeModel,
        'protocol': ?protocol,
        'defaults': ?defaults,
        'overrides': ?overrides,
        // 表单总是知道目标形态(自动/显式),恒带键提交;null=恢复自动。
        'efforts': efforts?.map((e) => e.toJson()).toList(),
        'effort_format': ?effortFormat,
        'effort_in': ?effortIn,
        'effort_off': ?effortOff,
        'effort_budgets': ?effortBudgets,
        'effort_enabled': effortEnabled,
        // 表单恒带键:空数组=清空清除配置;缺省不带键=不改现状。
        'strip': ?strip,
        // 局部更新（如启停）省略保留；模型表单恒带当前值。
        'retry_max_attempts': ?retryMaxAttempts,
        'enabled': enabled,
      },
    );
    return UpstreamModel.fromJson(body['model'] as Map<String, dynamic>);
  }

  Future<void> deleteModel(String id) => _send('DELETE', '/admin/models/$id');

  /// 检测命名模型到真实上游的连通性。服务端恒回 200：链路/凭据失败是
  /// 检测结果而非请求错误。超时放宽到 15s（服务端探测上限 10s + 余量）。
  Future<ModelTestResult> testModel(String id) async {
    final body = await _send(
      'POST',
      '/admin/model-test/$id', // id 含 /，与 deleteModel 同款不编码
      timeout: const Duration(seconds: 15),
    );
    return ModelTestResult.fromJson(body);
  }

  /// 检测账号连通性：服务端取该账号下任一模型发模型级探针，判据与
  /// testModel 一致（带凭据、非 2xx 判失败）。账号下没有模型时退回根
  /// 地址可达性探测。服务端恒回 200：失败是检测结果而非请求错误。
  /// 超时同 testModel。
  Future<ModelTestResult> testAccount(String name) async {
    final body = await _send(
      'POST',
      '/admin/account-test/$name', // name 可含 /，与 testModel 同款不编码
      timeout: const Duration(seconds: 15),
    );
    return ModelTestResult.fromJson(body);
  }

  /// force=true 让服务端丢弃进程内额度缓存再查(行内刷新钮手动重查);
  /// 默认走缓存,自动轮询与首次加载不必每次都打上游。
  /// auto=true 标记这是定时轮询:账号空闲(窗口内无转发/对话请求)时
  /// 服务端直接回过缓存不打上游,直到下一次请求到达自动恢复。
  Future<QuotaReport> queryQuota(
    String account, {
    bool force = false,
    bool auto = false,
  }) async {
    final params = [if (force) 'refresh=1', if (auto) 'auto=1'];
    final qs = params.isEmpty ? '' : '?${params.join('&')}';
    final body = await _send('GET', '/admin/accounts/$account/quota$qs');
    return QuotaReport.fromJson(body);
  }

  // ── 每账号出口：命名代理、订阅与 Mihomo 节点 ──

  Future<EgressStatus> getEgressStatus() async {
    final body = await _send('GET', '/admin/egress/status');
    return EgressStatus.fromJson(body);
  }

  Future<List<ProxyProfile>> listEgressProxies() async {
    final body = await _send('GET', '/admin/egress/proxies');
    return (body['proxies'] as List<dynamic>? ?? const [])
        .map((e) => ProxyProfile.fromJson(e as Map<String, dynamic>))
        .toList(growable: false);
  }

  Future<ProxyProfile> getEgressProxy(String id) async {
    final body = await _send(
      'GET',
      '/admin/egress/proxies/${Uri.encodeComponent(id)}',
    );
    return ProxyProfile.fromJson(body['proxy'] as Map<String, dynamic>);
  }

  Future<ProxyProfile> createEgressProxy({
    required String kind,
    required String name,
    String scheme = 'http',
    String host = '',
    int port = 0,
    String username = '',
    String password = '',
    String subscriptionId = '',
    String nodeName = '',
  }) async {
    final body = await _send(
      'POST',
      '/admin/egress/proxies',
      body: {
        'kind': kind,
        'name': name,
        if (kind == 'fixed') ...{
          'scheme': scheme,
          'host': host,
          'port': port,
          'username': username,
          'password': password,
        } else ...{
          'subscription_id': subscriptionId,
          'node_name': nodeName,
        },
      },
      // 订阅代理创建需要校验并应用核心配置。
      timeout: const Duration(seconds: 60),
    );
    return ProxyProfile.fromJson(body['proxy'] as Map<String, dynamic>);
  }

  /// password 为 null 时省略字段并保留原密码；显式空串表示清除。
  Future<ProxyProfile> updateEgressProxy(
    String id, {
    required String kind,
    required String name,
    String scheme = 'http',
    String host = '',
    int port = 0,
    String username = '',
    String? password,
    String subscriptionId = '',
    String nodeName = '',
  }) async {
    final body = await _send(
      'PUT',
      '/admin/egress/proxies/${Uri.encodeComponent(id)}',
      body: {
        'kind': kind,
        'name': name,
        if (kind == 'fixed') ...{
          'scheme': scheme,
          'host': host,
          'port': port,
          'username': username,
          'password': ?password,
        } else ...{
          'subscription_id': subscriptionId,
          'node_name': nodeName,
        },
      },
      timeout: const Duration(seconds: 60),
    );
    return ProxyProfile.fromJson(body['proxy'] as Map<String, dynamic>);
  }

  Future<void> deleteEgressProxy(String id) => _send(
    'DELETE',
    '/admin/egress/proxies/${Uri.encodeComponent(id)}',
    timeout: const Duration(seconds: 60),
  );

  Future<ProxyTestResult> testEgressProxy(String id) async {
    final body = await _send(
      'POST',
      '/admin/egress/proxies/${Uri.encodeComponent(id)}/test',
      timeout: const Duration(seconds: 15),
    );
    return ProxyTestResult.fromJson(
      body['result'] as Map<String, dynamic>? ?? body,
    );
  }

  Future<ProxyTestResult> testEgressProxyDraft({
    required Map<String, dynamic> draft,
    String? fallbackId,
  }) async {
    final body = await _send(
      'POST',
      '/admin/egress/proxy-test',
      body: {'draft': draft, 'fallback_id': ?fallbackId},
      timeout: const Duration(seconds: 15),
    );
    return ProxyTestResult.fromJson(
      body['result'] as Map<String, dynamic>? ?? body,
    );
  }

  Future<List<ProxySubscription>> listEgressSubscriptions() async {
    final body = await _send('GET', '/admin/egress/subscriptions');
    return (body['subscriptions'] as List<dynamic>? ?? const [])
        .map((e) => ProxySubscription.fromJson(e as Map<String, dynamic>))
        .toList(growable: false);
  }

  Future<ProxySubscription> getEgressSubscription(String id) async {
    final body = await _send(
      'GET',
      '/admin/egress/subscriptions/${Uri.encodeComponent(id)}',
    );
    return ProxySubscription.fromJson(
      body['subscription'] as Map<String, dynamic>,
    );
  }

  Future<ProxySubscription> createEgressSubscription({
    required String name,
    required String url,
    required bool autoUpdate,
    required int intervalMinutes,
  }) async {
    final body = await _send(
      'POST',
      '/admin/egress/subscriptions',
      body: {
        'name': name,
        'url': url,
        'auto_update': autoUpdate,
        'interval_minutes': intervalMinutes,
      },
      timeout: const Duration(seconds: 60),
    );
    return ProxySubscription.fromJson(
      body['subscription'] as Map<String, dynamic>,
    );
  }

  /// url 为 null 时省略字段并保留完整订阅 URL；管理面不会回读原 URL。
  Future<ProxySubscription> updateEgressSubscription(
    String id, {
    required String name,
    String? url,
    required bool autoUpdate,
    required int intervalMinutes,
  }) async {
    final body = await _send(
      'PUT',
      '/admin/egress/subscriptions/${Uri.encodeComponent(id)}',
      body: {
        'name': name,
        'url': ?url,
        'auto_update': autoUpdate,
        'interval_minutes': intervalMinutes,
      },
      timeout: const Duration(seconds: 60),
    );
    return ProxySubscription.fromJson(
      body['subscription'] as Map<String, dynamic>,
    );
  }

  Future<void> deleteEgressSubscription(String id) => _send(
    'DELETE',
    '/admin/egress/subscriptions/${Uri.encodeComponent(id)}',
    timeout: const Duration(seconds: 60),
  );

  Future<ProxySubscription> refreshEgressSubscription(String id) async {
    final body = await _send(
      'POST',
      '/admin/egress/subscriptions/${Uri.encodeComponent(id)}/refresh',
      timeout: const Duration(seconds: 60),
    );
    final subscription = body['subscription'];
    if (subscription is Map<String, dynamic>) {
      return ProxySubscription.fromJson(subscription);
    }
    return ProxySubscription.fromJson(body);
  }

  Future<List<SubscriptionNode>> listEgressNodes(
    String subscriptionId, {
    String q = '',
    String type = '',
  }) async {
    final body = await _send(
      'GET',
      '/admin/egress/subscriptions/${Uri.encodeComponent(subscriptionId)}/nodes',
      query: {
        if (q.isNotEmpty) 'q': q,
        if (type.isNotEmpty) 'type': type,
      },
    );
    return (body['nodes'] as List<dynamic>? ?? const [])
        .map((e) => SubscriptionNode.fromJson(e as Map<String, dynamic>))
        .toList(growable: false);
  }

  Future<Map<String, SubscriptionDelayResult>> delayEgressNodes(
    String subscriptionId,
    List<String> names,
  ) async {
    final body = await _send(
      'POST',
      '/admin/egress/subscriptions/${Uri.encodeComponent(subscriptionId)}/delay',
      body: {'names': names},
      timeout: const Duration(seconds: 15),
    );
    final results = body['results'] ?? body['delays'];
    if (results is! Map<String, dynamic>) return const {};
    return results.map(
      (name, value) => MapEntry(
        name,
        SubscriptionDelayResult.fromJson(value as Map<String, dynamic>),
      ),
    );
  }

  Future<ProxySettings> getProxySettings() async {
    final body = await _send('GET', '/admin/proxy-settings');
    return ProxySettings.fromJson(body['settings'] as Map<String, dynamic>);
  }

  /// 全量替换代理转发面配置，服务端立即应用（重绑监听）。
  Future<ProxySettings> updateProxySettings({
    required String apiKey,
    required int port,
    required bool lanOpen,
  }) async {
    final body = await _send(
      'PUT',
      '/admin/proxy-settings',
      body: {'api_key': apiKey, 'port': port, 'lan_open': lanOpen},
    );
    return ProxySettings.fromJson(body['settings'] as Map<String, dynamic>);
  }

  /// 增量拉取进程日志：since 之后（不含）的条目 + 服务端当前尾 seq。
  Future<(List<LogEntry>, int)> fetchLogs(int since) async {
    final body = await _send('GET', '/admin/logs', query: {'since': '$since'});
    final entries = (body['entries'] as List<dynamic>? ?? const [])
        .map((e) => LogEntry.fromJson(e as Map<String, dynamic>))
        .toList();
    return (entries, body['next'] as int? ?? 0);
  }

  Future<void> clearLogs() => _send('DELETE', '/admin/logs');

  Future<List<ChatSession>> listChatSessions() async {
    final body = await _send('GET', '/admin/chat/sessions');
    return (body['sessions'] as List<dynamic>? ?? const [])
        .map((e) => ChatSession.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<ChatSession> createChatSession() async {
    final body = await _send('POST', '/admin/chat/sessions');
    return ChatSession.fromJson(body['session'] as Map<String, dynamic>);
  }

  /// 手工改会话标题：服务端去空白并限长，返回更新后的会话。
  Future<ChatSession> renameChatSession(String id, String title) async {
    final body = await _send(
      'PATCH',
      '/admin/chat/sessions/$id',
      body: {'title': title},
    );
    return ChatSession.fromJson(body['session'] as Map<String, dynamic>);
  }

  Future<void> deleteChatSession(String id) =>
      _send('DELETE', '/admin/chat/sessions/$id');

  Future<(ChatSession, List<ChatMessage>)> getChatMessages(String id) async {
    final body = await _send('GET', '/admin/chat/sessions/$id/messages');
    final msgs = (body['messages'] as List<dynamic>? ?? const [])
        .map((e) => ChatMessage.fromJson(e as Map<String, dynamic>))
        .toList();
    return (
      ChatSession.fromJson(body['session'] as Map<String, dynamic>),
      msgs,
    );
  }

  Future<void> clearChatMessages(String id) =>
      _send('DELETE', '/admin/chat/sessions/$id/messages');

  /// 发送一轮对话：用户消息落库 → 服务端带上游补全 → 返回整段消息。
  /// images 为内嵌图片附件（base64，纯图消息 content 可为空）。
  /// effort 为推理档（空=不下发，所选模型不支持档位时）。
  /// 超时放宽到 200s：长回复模型的整轮补全远超默认 15s。
  Future<List<ChatMessage>> sendChatMessage(
    String id, {
    required String modelId,
    required String content,
    String effort = '',
    List<ChatAttachment> images = const [],
  }) async {
    final body = await _send(
      'POST',
      '/admin/chat/sessions/$id/messages',
      body: {
        'model_id': modelId,
        'content': content,
        if (effort.isNotEmpty) 'effort': effort,
        if (images.isNotEmpty) 'images': images.map((e) => e.toJson()).toList(),
      },
      timeout: const Duration(seconds: 200),
    );
    return (body['messages'] as List<dynamic>? ?? const [])
        .map((e) => ChatMessage.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// 用量查询的公共过滤参数：时间区间 + 模型/账号/来源过滤。
  Map<String, String> _usageQuery({
    DateTime? start,
    DateTime? end,
    String? model,
    String? account,
    String? source,
    String? granularity,
    int? limit,
    int? offset,
  }) {
    final q = <String, String>{};
    if (start != null) q['start'] = start.toUtc().toIso8601String();
    if (end != null) q['end'] = end.toUtc().toIso8601String();
    if (model != null && model.isNotEmpty) q['model'] = model;
    if (account != null && account.isNotEmpty) q['account'] = account;
    if (source != null && source.isNotEmpty) q['source'] = source;
    if (granularity != null) q['granularity'] = granularity;
    if (limit != null) q['limit'] = '$limit';
    if (offset != null) q['offset'] = '$offset';
    return q;
  }

  /// 区间总指标：请求数/成功数/四桶/真实消耗/命中率。
  Future<UsageTotals> usageSummary({
    DateTime? start,
    DateTime? end,
    String? model,
    String? account,
    String? source,
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/summary',
      query: _usageQuery(
        start: start,
        end: end,
        model: model,
        account: account,
        source: source,
      ),
    );
    return UsageTotals.fromJson(body);
  }

  /// 趋势分桶。granularity 传 hour/day；不传由服务端按跨度自动。
  Future<(String, List<UsageBucket>)> usageTrend({
    DateTime? start,
    DateTime? end,
    String? model,
    String? account,
    String? source,
    String? granularity,
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/trend',
      query: _usageQuery(
        start: start,
        end: end,
        model: model,
        account: account,
        source: source,
        granularity: granularity,
      ),
    );
    final g = body['granularity'] as String? ?? 'hour';
    final buckets = (body['buckets'] as List<dynamic>? ?? const [])
        .map((e) => UsageBucket.fromJson(e as Map<String, dynamic>))
        .toList();
    return (g, buckets);
  }

  /// 按命名模型聚合。
  Future<List<UsageGroup>> usageModels({
    DateTime? start,
    DateTime? end,
    String? account,
    String? source,
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/models',
      query: _usageQuery(
        start: start,
        end: end,
        account: account,
        source: source,
      ),
    );
    return (body['models'] as List<dynamic>? ?? const [])
        .map((e) => UsageGroup.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// 按账号聚合。
  Future<List<UsageGroup>> usageAccounts({
    DateTime? start,
    DateTime? end,
    String? model,
    String? account,
    String? source,
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/accounts',
      query: _usageQuery(
        start: start,
        end: end,
        model: model,
        account: account,
        source: source,
      ),
    );
    return (body['accounts'] as List<dynamic>? ?? const [])
        .map((e) => UsageGroup.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// 请求明细分页。
  Future<(List<UsageLogRow>, int)> usageLogs({
    DateTime? start,
    DateTime? end,
    String? model,
    String? account,
    String? source,
    int limit = 50,
    int offset = 0,
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/logs',
      query: _usageQuery(
        start: start,
        end: end,
        model: model,
        account: account,
        source: source,
        limit: limit,
        offset: offset,
      ),
    );
    final logs = (body['logs'] as List<dynamic>? ?? const [])
        .map((e) => UsageLogRow.fromJson(e as Map<String, dynamic>))
        .toList();
    return (logs, (body['total'] as num?)?.toInt() ?? 0);
  }

  void close() => _http.close();
}
