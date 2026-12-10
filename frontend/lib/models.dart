/// 与 backend 接口对应的数据类型。凭据字段只以脱敏形态出现在客户端。
library;

/// 推理档条目:name=显示名(对话页档位菜单),value=发上游的档位字符串。
/// value 不设固定词表——各家上游的私有档(如 ultra)也能声明。
class EffortEntry {
  const EffortEntry({required this.name, required this.value});

  final String name;
  final String value;

  factory EffortEntry.fromJson(Map<String, dynamic> json) => EffortEntry(
    name: json['name'] as String? ?? '',
    value: json['value'] as String? ?? '',
  );

  Map<String, dynamic> toJson() => {'name': name, 'value': value};
}

/// provider id 的厂商段:点式 id(厂商.区域.计费.服务)取首个 . 之前,
/// 供 Logo 映射与厂商级表单特判用。
String providerVendor(String id) => id.split('.').first;

/// 服务类型下拉显示名:'Standard' 占位标签译作"标准",真实类型名原样。
String planDisplayLabel(String plan) => plan == 'Standard' ? '标准' : plan;

class ProviderSpec {
  const ProviderSpec({
    required this.id,
    required this.displayName,
    required this.website,
    required this.baseUrl,
    required this.protocols,
    required this.auth,
    required this.credential,
    required this.billing,
    required this.region,
    required this.plan,
    required this.quotaQueryable,
  });

  final String id;
  final String displayName;
  final String website;
  final String baseUrl;
  final List<String> protocols;
  final String auth;
  final String credential;

  /// 计费模式:subscription=订阅,paygo=按量计费。
  final String billing;

  /// 计费模式的中文名,未识别值原样透传。
  String get billingLabel => switch (billing) {
    'subscription' => '订阅',
    'paygo' => '按量计费',
    _ => billing,
  };

  /// 服务区域:CN/Global 或厂商自定义分区,存储英文。
  final String region;

  /// 服务区域的中文名,未识别值原样透传。
  String get regionLabel => switch (region) {
    'CN' => '中国',
    'Global' => '全球',
    _ => region,
  };

  /// 服务类型:同厂商同计费同区域下的服务类型区分(如百炼 Token/Coding
  /// Plan)。'Standard' 是单一服务类型的占位标签;账号表单级联照常渲染
  /// (自动落定),提供商页分组不重复展示。
  final String plan;

  /// 有值得展示的服务类型(Standard 占位与空值都不展示)。
  bool get hasServiceType => plan.isNotEmpty && plan != 'Standard';

  String get typeLabel => hasServiceType
      ? '$billingLabel · $regionLabel · $plan'
      : '$billingLabel · $regionLabel';

  /// 提供商是否有内置额度查询(Go 实现按供应商整合在后端)。
  final bool quotaQueryable;

  factory ProviderSpec.fromJson(Map<String, dynamic> json) {
    return ProviderSpec(
      id: json['id'] as String,
      displayName: json['display_name'] as String? ?? '',
      website: json['website'] as String? ?? '',
      baseUrl: json['base_url'] as String? ?? '',
      protocols: (json['protocols'] as List<dynamic>? ?? const [])
          .cast<String>(),
      auth: json['auth'] as String? ?? '',
      credential: json['credential'] as String? ?? '',
      billing: json['billing'] as String? ?? '',
      region: json['region'] as String? ?? '',
      plan: json['plan'] as String? ?? '',
      quotaQueryable: json['quota_queryable'] as bool? ?? false,
    );
  }
}

/// 账号级额度查询配置:查询本身走提供商 Go 内置实现,这里承载总开关与
/// 两个调度间隔;间隔为 0 时走后端默认(不自动刷新,停刷间隔 5 分钟)。
class QuotaSettings {
  const QuotaSettings({
    this.enabled,
    this.autoIntervalMinutes = 0,
    this.stopIntervalMinutes = 0,
  });

  /// 实时额度查询总开关。null 表示未表态,按开启处理(老账号没这个字段)。
  final bool? enabled;

  final int autoIntervalMinutes;

  /// 账号无请求超过该间隔后自动刷新停打上游,下一次请求到达恢复;
  /// 0 走后端默认 5 分钟。
  final int stopIntervalMinutes;

  /// 与后端 QuotaEnabled 同口径:未表态按开启。
  bool get quotaEnabled => enabled ?? true;

  /// 与后端 Empty 同口径:开关未表态且两间隔均为 0 与未配置同义。
  bool get empty =>
      enabled == null && autoIntervalMinutes == 0 && stopIntervalMinutes == 0;

  factory QuotaSettings.fromJson(Map<String, dynamic> json) => QuotaSettings(
    enabled: json['enabled'] as bool?,
    autoIntervalMinutes: (json['auto_interval_minutes'] as num?)?.toInt() ?? 0,
    stopIntervalMinutes: (json['stop_interval_minutes'] as num?)?.toInt() ?? 0,
  );

  Map<String, dynamic> toJson() => {
    'enabled': ?enabled,
    'auto_interval_minutes': autoIntervalMinutes,
    'stop_interval_minutes': stopIntervalMinutes,
  };
}

class Account {
  const Account({
    required this.name,
    required this.providerId,
    required this.maskedApiKey,
    required this.baseUrl,
    required this.headers,
    required this.enabled,
    this.quotaSettings,
    this.credentialKind = 'api_key',
    this.maskedRefreshToken = '',
    this.accountId = '',
    this.needsReauth = false,
    this.maskedWebRefreshToken = '',
    this.profileArn = '',
    this.region = 'us-east-1',
    this.apiRegion = '',
    this.clientId = '',
    this.maskedClientSecret = '',
    this.maskedBailianAccessKeyId = '',
    this.maskedBailianAccessKeySecret = '',
    this.maskedConsoleAccessToken = '',
    this.consoleVerifiedAt,
    this.proxyId = '',
    this.egress,
  });

  final String name;
  final String providerId;

  /// 服务端已脱敏的密钥，仅供显示。
  final String maskedApiKey;
  final String baseUrl;
  final Map<String, String> headers;
  final bool enabled;

  /// 额度查询节奏配置;null 表示未配置(服务端空配置不回传)。
  final QuotaSettings? quotaSettings;

  /// 凭据形态:api_key / oauth_refresh / kiro_refresh(订阅登录态)。
  final String credentialKind;

  /// 服务端脱敏的 refresh_token,仅供显示。
  final String maskedRefreshToken;

  /// oauth_refresh 形态:账号标识(auth.json 的 tokens.account_id),明文。
  final String accountId;

  /// oauth_refresh 形态:登录态终态失效,需重新粘贴凭据。
  final bool needsReauth;

  /// kimi 会员月总额度的网页会话 refresh_token(服务端脱敏,仅供显示);
  /// 空串表示未配置,额度查询不出「本月」计量。
  final String maskedWebRefreshToken;

  /// Kiro 登录态:Profile 可由 Desktop 刷新回填;认证区与推理区分离。
  final String profileArn;
  final String region;
  final String apiRegion;
  final String clientId;

  /// 可选 SSO secret,服务端仅回纯星号。
  final String maskedClientSecret;

  /// 百炼额度凭据均为服务端纯星号掩码,只能展示是否已保存。
  final String maskedBailianAccessKeyId;
  final String maskedBailianAccessKeySecret;
  final String maskedConsoleAccessToken;
  final DateTime? consoleVerifiedAt;

  /// 空串表示直连；egress 为 null 时同样按直连展示。
  final String proxyId;
  final EgressSummary? egress;

  bool get bailianVerified =>
      maskedBailianAccessKeyId.isNotEmpty &&
      maskedBailianAccessKeySecret.isNotEmpty &&
      maskedConsoleAccessToken.isNotEmpty &&
      consoleVerifiedAt != null;

  factory Account.fromJson(Map<String, dynamic> json) {
    final credential = json['credential'] as Map<String, dynamic>? ?? const {};
    final headers = json['headers'] as Map<String, dynamic>? ?? const {};
    final settings = json['quota_settings'] as Map<String, dynamic>?;
    return Account(
      name: json['name'] as String,
      providerId: json['provider_id'] as String? ?? '',
      maskedApiKey: credential['api_key'] as String? ?? '',
      baseUrl: json['base_url'] as String? ?? '',
      headers: headers.map((k, v) => MapEntry(k, '$v')),
      enabled: json['enabled'] as bool? ?? false,
      quotaSettings: settings == null ? null : QuotaSettings.fromJson(settings),
      credentialKind: credential['kind'] as String? ?? 'api_key',
      maskedRefreshToken: credential['refresh_token'] as String? ?? '',
      accountId: credential['account_id'] as String? ?? '',
      needsReauth: json['needs_reauth'] as bool? ?? false,
      maskedWebRefreshToken: credential['web_refresh_token'] as String? ?? '',
      profileArn: credential['profile_arn'] as String? ?? '',
      region: credential['region'] as String? ?? 'us-east-1',
      apiRegion: credential['api_region'] as String? ?? '',
      clientId: credential['client_id'] as String? ?? '',
      maskedClientSecret: credential['client_secret'] as String? ?? '',
      maskedBailianAccessKeyId:
          credential['bailian_access_key_id'] as String? ?? '',
      maskedBailianAccessKeySecret:
          credential['bailian_access_key_secret'] as String? ?? '',
      maskedConsoleAccessToken:
          credential['console_access_token'] as String? ?? '',
      consoleVerifiedAt: DateTime.tryParse(
        credential['console_verified_at'] as String? ?? '',
      ),
      proxyId: json['proxy_id'] as String? ?? '',
      egress: json['egress'] is Map<String, dynamic>
          ? EgressSummary.fromJson(json['egress'] as Map<String, dynamic>)
          : null,
    );
  }

  /// 管理面视图的序列化形态；凭据仍只包含服务端返回的脱敏值。
  Map<String, dynamic> toJson() => {
    'name': name,
    'provider_id': providerId,
    'credential': {
      'kind': credentialKind,
      'api_key': maskedApiKey,
      'refresh_token': maskedRefreshToken,
      'account_id': accountId,
      'web_refresh_token': maskedWebRefreshToken,
      'profile_arn': profileArn,
      'region': region,
      'api_region': apiRegion,
      'client_id': clientId,
      'client_secret': maskedClientSecret,
      'bailian_access_key_id': maskedBailianAccessKeyId,
      'bailian_access_key_secret': maskedBailianAccessKeySecret,
      'console_access_token': maskedConsoleAccessToken,
      if (consoleVerifiedAt != null)
        'console_verified_at': consoleVerifiedAt!.toUtc().toIso8601String(),
    },
    'base_url': baseUrl,
    'headers': headers,
    'enabled': enabled,
    'needs_reauth': needsReauth,
    if (quotaSettings != null) 'quota_settings': quotaSettings!.toJson(),
    'proxy_id': proxyId,
    if (egress != null) 'egress': egress!.toJson(),
  };
}

/// 账号列表与表单共用的出口摘要，不包含代理凭据或订阅 URL。
class EgressSummary {
  const EgressSummary({
    required this.name,
    required this.kind,
    required this.summary,
    required this.status,
  });

  final String name;
  final String kind;
  final String summary;
  final String status;

  factory EgressSummary.fromJson(Map<String, dynamic> json) => EgressSummary(
    name: json['name'] as String? ?? '',
    kind: json['kind'] as String? ?? '',
    summary: json['summary'] as String? ?? '',
    status: json['status'] as String? ?? '',
  );

  Map<String, dynamic> toJson() => {
    'name': name,
    'kind': kind,
    'summary': summary,
    'status': status,
  };
}

class ProxyTestResult {
  const ProxyTestResult({
    required this.ok,
    required this.latencyMs,
    required this.error,
    this.at,
  });

  final bool ok;
  final int latencyMs;
  final String error;
  final DateTime? at;

  factory ProxyTestResult.fromJson(Map<String, dynamic> json) =>
      ProxyTestResult(
        ok: json['ok'] as bool? ?? false,
        latencyMs: (json['latency_ms'] as num?)?.toInt() ?? 0,
        error: json['error'] as String? ?? '',
        at: DateTime.tryParse(json['at'] as String? ?? ''),
      );
}

/// 命名出口代理的管理面视图；永远没有 password 字段。
class ProxyProfile {
  const ProxyProfile({
    required this.id,
    required this.name,
    required this.kind,
    this.scheme = '',
    this.host = '',
    this.port = 0,
    this.username = '',
    this.hasPassword = false,
    this.subscriptionId = '',
    this.subscriptionName = '',
    this.nodeName = '',
    this.nodeType = '',
    this.listenPort = 0,
    this.summary = '',
    this.status = 'untested',
    this.accountCount = 0,
    this.lastTest,
  });

  final String id;
  final String name;
  final String kind;
  final String scheme;
  final String host;
  final int port;
  final String username;
  final bool hasPassword;
  final String subscriptionId;
  final String subscriptionName;
  final String nodeName;
  final String nodeType;
  final int listenPort;
  final String summary;
  final String status;
  final int accountCount;
  final ProxyTestResult? lastTest;

  bool get isFixed => kind == 'fixed';
  bool get unavailable =>
      status == 'node_missing' ||
      status == 'core_unavailable' ||
      status == 'subscription_missing';

  factory ProxyProfile.fromJson(Map<String, dynamic> json) => ProxyProfile(
    id: json['id'] as String? ?? '',
    name: json['name'] as String? ?? '',
    kind: json['kind'] as String? ?? 'fixed',
    scheme: json['scheme'] as String? ?? '',
    host: json['host'] as String? ?? '',
    port: (json['port'] as num?)?.toInt() ?? 0,
    username: json['username'] as String? ?? '',
    hasPassword: json['has_password'] as bool? ?? false,
    subscriptionId: json['subscription_id'] as String? ?? '',
    subscriptionName: json['subscription_name'] as String? ?? '',
    nodeName: json['node_name'] as String? ?? '',
    nodeType: json['node_type'] as String? ?? json['type'] as String? ?? '',
    listenPort: (json['listen_port'] as num?)?.toInt() ?? 0,
    summary: json['summary'] as String? ?? '',
    status: json['status'] as String? ?? 'untested',
    accountCount: (json['account_count'] as num?)?.toInt() ?? 0,
    lastTest: json['last_test'] is Map<String, dynamic>
        ? ProxyTestResult.fromJson(json['last_test'] as Map<String, dynamic>)
        : null,
  );
}

class ProxySubscription {
  const ProxySubscription({
    required this.id,
    required this.name,
    this.hasUrl = false,
    this.urlHost = '',
    this.autoUpdate = true,
    this.intervalMinutes = 1440,
    this.nodeCount = 0,
    this.updatedOkAt,
    this.lastError = '',
    this.lastErrorAt,
  });

  final String id;
  final String name;
  final bool hasUrl;
  final String urlHost;
  final bool autoUpdate;
  final int intervalMinutes;
  final int nodeCount;
  final DateTime? updatedOkAt;
  final String lastError;
  final DateTime? lastErrorAt;

  factory ProxySubscription.fromJson(Map<String, dynamic> json) =>
      ProxySubscription(
        id: json['id'] as String? ?? '',
        name: json['name'] as String? ?? '',
        hasUrl: json['has_url'] as bool? ?? false,
        urlHost: json['url_host'] as String? ?? '',
        autoUpdate: json['auto_update'] as bool? ?? true,
        intervalMinutes:
            (json['interval_minutes'] as num?)?.toInt() ?? 1440,
        nodeCount: (json['node_count'] as num?)?.toInt() ?? 0,
        updatedOkAt: DateTime.tryParse(json['updated_ok_at'] as String? ?? ''),
        lastError: json['last_error'] as String? ?? '',
        lastErrorAt: DateTime.tryParse(json['last_error_at'] as String? ?? ''),
      );
}

class EgressStatus {
  const EgressStatus({
    required this.state,
    this.version = '',
    this.lastError = '',
    this.startedAt,
  });

  final String state;
  final String version;
  final String lastError;
  final DateTime? startedAt;

  factory EgressStatus.fromJson(Map<String, dynamic> json) => EgressStatus(
    state: json['state'] as String? ?? 'disabled',
    version: json['version'] as String? ?? '',
    lastError: json['last_error'] as String? ?? '',
    startedAt: DateTime.tryParse(json['started_at'] as String? ?? ''),
  );
}

class SubscriptionNode {
  const SubscriptionNode({
    required this.name,
    required this.type,
    this.latencyMs,
    this.added = false,
    this.addedProfileId = '',
    this.addedProfileName = '',
    this.timedOut = false,
    this.error = '',
  });

  final String name;
  final String type;
  final int? latencyMs;
  final bool added;
  final String addedProfileId;
  final String addedProfileName;
  final bool timedOut;
  final String error;

  SubscriptionNode copyWith({
    int? latencyMs,
    bool clearLatency = false,
    bool? added,
    String? addedProfileId,
    String? addedProfileName,
    bool? timedOut,
    String? error,
  }) => SubscriptionNode(
    name: name,
    type: type,
    latencyMs: clearLatency ? null : latencyMs ?? this.latencyMs,
    added: added ?? this.added,
    addedProfileId: addedProfileId ?? this.addedProfileId,
    addedProfileName: addedProfileName ?? this.addedProfileName,
    timedOut: timedOut ?? this.timedOut,
    error: error ?? this.error,
  );

  factory SubscriptionNode.fromJson(Map<String, dynamic> json) =>
      SubscriptionNode(
        name: json['name'] as String? ?? '',
        type: json['type'] as String? ?? json['node_type'] as String? ?? '',
        latencyMs: (json['latency_ms'] as num?)?.toInt(),
        added:
            json['added'] as bool? ??
            json['saved'] as bool? ??
            (json['proxy_id'] as String? ?? '').isNotEmpty,
        addedProfileId:
            json['proxy_id'] as String? ?? json['profile_id'] as String? ?? '',
        addedProfileName:
            json['proxy_name'] as String? ??
            json['profile_name'] as String? ??
            '',
        timedOut: json['timeout'] as bool? ?? json['timed_out'] as bool? ?? false,
        error: json['error'] as String? ?? '',
      );
}

class SubscriptionDelayResult {
  const SubscriptionDelayResult({
    this.latencyMs,
    this.timedOut = false,
    this.error = '',
  });

  final int? latencyMs;
  final bool timedOut;
  final String error;

  factory SubscriptionDelayResult.fromJson(Map<String, dynamic> json) =>
      SubscriptionDelayResult(
        latencyMs: (json['latency_ms'] as num?)?.toInt(),
        timedOut: json['timeout'] as bool? ?? json['timed_out'] as bool? ?? false,
        error: json['error'] as String? ?? '',
      );
}

class UpstreamModelOption {
  const UpstreamModelOption({required this.id, this.displayName = ''});

  final String id;
  final String displayName;

  factory UpstreamModelOption.fromJson(Map<String, dynamic> json) =>
      UpstreamModelOption(
        id: json['id'] as String,
        displayName: json['display_name'] as String? ?? '',
      );
}

class UpstreamModelListing {
  const UpstreamModelListing({required this.queryable, required this.models});

  final bool queryable;
  final List<UpstreamModelOption> models;

  factory UpstreamModelListing.fromJson(Map<String, dynamic> json) =>
      UpstreamModelListing(
        queryable: json['queryable'] as bool? ?? false,
        models: (json['models'] as List<dynamic>? ?? const [])
            .map((e) => UpstreamModelOption.fromJson(e as Map<String, dynamic>))
            .toList(growable: false),
      );
}

class UpstreamModel {
  const UpstreamModel({
    required this.id,
    required this.account,
    required this.nativeModel,
    required this.protocol,
    required this.defaults,
    required this.overrides,
    required this.enabled,
    this.efforts,
    this.effortsEffective = const [],
    this.effortFormat = '',
    this.effortIn = '',
    this.effortOff = '',
    this.effortBudgets = const {},
    this.effortEnabled = true,
    this.strip = const [],
    this.retryMaxAttempts = 3,
  });

  final String id;
  final String account;
  final String nativeModel;
  final String protocol;
  final Map<String, dynamic> defaults;
  final Map<String, dynamic> overrides;
  final bool enabled;

  /// 推理档支持列表的管理员覆盖:数组=显式声明的 [{name,value}] 条目
  /// (空数组即不支持)。null=自动(跟随上游声明)仅存量数据兼容,
  /// 表单只写显式数组。
  final List<EffortEntry>? efforts;

  /// 服务端算好的有效支持列表(存量自动模式=上游声明),空列表=不支持。
  final List<EffortEntry> effortsEffective;

  /// effort 写入格式:空=协议内置映射;非空=显式格式压过协议外形,
  /// 承接「协议外壳+自家字段」的厂商差异(如 kimi 顶层 reasoning_effort)。
  final String effortFormat;

  /// 下游格式(effort_in):空=auto=现状(对话页选档与 reasoning_level 数字档,
  /// 透传体不解析不剥离);非空=显式声明 harness 送进来的形态,转发面按它
  /// 把体里的 effort 字段读成规范档并剥离残留键。
  final String effortIn;

  /// 0 档在 anthropic 族上游的关思考落定:空=disabled 标准写法 /
  /// between_tools=Sonnet 5.5 顶替 disabled / omit=不写(上游思考恒开)。
  final String effortOff;

  /// 档位值→预算 token 覆盖(空=全内置映射 low=1024/medium=4000/high=10000/
  /// xhigh=20000/max=32000),预算类上游格式(anthropic_budget/gemini_budget)生效。
  final Map<String, int> effortBudgets;

  /// 推理档转换总开关:false=转发面不读不写不剥离,对话页选档不落笔。
  final bool effortEnabled;

  /// 清除配置:点路径列表(如 metadata.user_id),上行请求体定稿后按路径
  /// 整键删除字段(优先级高于 defaults/overrides 与协议整形),空=不清除。
  final List<String> strip;

  /// 瞬时故障最大尝试次数（含首次）：1=关闭重试，默认 3。
  final int retryMaxAttempts;

  factory UpstreamModel.fromJson(Map<String, dynamic> json) => UpstreamModel(
    id: json['id'] as String,
    account: json['account'] as String? ?? '',
    nativeModel: json['native_model'] as String? ?? '',
    protocol: json['protocol'] as String? ?? '',
    defaults: json['defaults'] as Map<String, dynamic>? ?? const {},
    overrides: json['overrides'] as Map<String, dynamic>? ?? const {},
    enabled: json['enabled'] as bool? ?? false,
    efforts: (json['efforts'] as List<dynamic>?)
        ?.map((e) => EffortEntry.fromJson(e as Map<String, dynamic>))
        .toList(),
    effortsEffective: (json['efforts_effective'] as List<dynamic>? ?? const [])
        .map((e) => EffortEntry.fromJson(e as Map<String, dynamic>))
        .toList(),
    effortFormat: json['effort_format'] as String? ?? '',
    effortIn: json['effort_in'] as String? ?? '',
    effortOff: json['effort_off'] as String? ?? '',
    effortBudgets: (json['effort_budgets'] as Map<String, dynamic>? ?? const {})
        .map((k, v) => MapEntry(k, (v as num).toInt())),
    effortEnabled: json['effort_enabled'] as bool? ?? true,
    strip: (json['strip'] as List<dynamic>? ?? const [])
        .map((e) => e as String)
        .toList(),
    retryMaxAttempts: json['retry_max_attempts'] as int? ?? 3,
  );
}

/// 一条计量项。上游额度语义不止一种：预付费看余量，后付费只有已用量，
/// 速率窗口下 requests 与 tokens 是两条独立计数。
class QuotaMeter {
  const QuotaMeter({
    required this.kind,
    required this.unit,
    this.label,
    this.currency,
    this.remaining,
    this.total,
    this.used,
    this.reset,
    this.resetAt,
    this.extra,
  });

  final String kind;
  final String unit;
  final String? label;
  final String? currency;
  final double? remaining;
  final double? total;
  final double? used;
  final String? reset;
  final DateTime? resetAt;

  /// 脚本提取器附带的自由文本(套餐说明、到期日等),原样透传。
  final String? extra;

  factory QuotaMeter.fromJson(Map<String, dynamic> json) => QuotaMeter(
    kind: json['kind'] as String? ?? '',
    unit: json['unit'] as String? ?? '',
    label: json['label'] as String?,
    currency: json['currency'] as String?,
    remaining: (json['remaining'] as num?)?.toDouble(),
    total: (json['total'] as num?)?.toDouble(),
    used: (json['used'] as num?)?.toDouble(),
    reset: json['reset'] as String?,
    resetAt: DateTime.tryParse(json['reset_at'] as String? ?? ''),
    extra: json['extra'] as String?,
  );

  static const _kindNames = {
    'balance': '余额',
    'usage': '用量',
    'rate_limit': '速率',
  };

  static const _unitNames = {
    'currency': '金额',
    'requests': '请求数',
    'tokens': 'token',
    'credits': '点数',
    'percent': '%',
  };

  String get title {
    final l = label;
    if (l != null && l.isNotEmpty) {
      return '${_kindNames[kind] ?? kind}·$l';
    }
    return '${_kindNames[kind] ?? kind}·${_unitNames[unit] ?? unit}';
  }

  String amount(double? value) {
    if (value == null) return '上游未提供';
    // 百分比紧贴数字(64%),其余单位空一格(12.34 CNY)
    if (unit == 'percent') return '${_trimNum(value)}%';
    final suffix = unit == 'currency'
        ? (currency ?? '')
        : (_unitNames[unit] ?? unit);
    return suffix.isEmpty ? '$value' : '$value $suffix';
  }

  /// 整数不显小数点(64 → "64",64.5 → "64.5")。
  static String _trimNum(double v) =>
      v == v.roundToDouble() ? '${v.round()}' : '$v';
}

class QuotaReport {
  const QuotaReport({
    required this.account,
    required this.queryable,
    required this.meters,
    this.at,
  });

  final String account;
  final bool queryable;
  final List<QuotaMeter> meters;

  /// 服务端查询时刻(行内"N 分钟前"的基准);老数据缺省为 null。
  final DateTime? at;

  factory QuotaReport.fromJson(Map<String, dynamic> json) => QuotaReport(
    account: json['account'] as String? ?? '',
    queryable: json['queryable'] as bool? ?? false,
    meters: (json['meters'] as List<dynamic>? ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(QuotaMeter.fromJson)
        .toList(growable: false),
    at: DateTime.tryParse(json['at'] as String? ?? ''),
  );
}

/// 代理转发面配置。与账号凭据不同，apiKey 从管理面读到的是真实值——
/// 持管理密钥者需要把它拷进第三方客户端，脱敏则无法使用。
class ProxySettings {
  const ProxySettings({
    required this.apiKey,
    required this.port,
    required this.lanOpen,
  });

  final String apiKey;
  final int port;

  /// 是否开放局域网访问：false 仅监听 127.0.0.1，true 监听全部接口。
  final bool lanOpen;

  factory ProxySettings.fromJson(Map<String, dynamic> json) => ProxySettings(
    apiKey: json['api_key'] as String? ?? '',
    port: json['port'] as int? ?? 12344,
    lanOpen: json['lan_open'] as bool? ?? false,
  );
}

/// 进程日志条目。seq 单调递增，客户端用它做增量轮询 cursor。
class LogEntry {
  const LogEntry({
    required this.seq,
    required this.at,
    required this.level,
    required this.source,
    required this.msg,
  });

  final int seq;
  final DateTime at;

  /// info / warn / error。
  final String level;
  final String source;
  final String msg;

  factory LogEntry.fromJson(Map<String, dynamic> json) => LogEntry(
    seq: json['seq'] as int? ?? 0,
    at: DateTime.tryParse(json['at'] as String? ?? '') ?? DateTime.now(),
    level: json['level'] as String? ?? 'info',
    source: json['source'] as String? ?? '',
    msg: json['msg'] as String? ?? '',
  );
}

/// 一次对话。modelId 是最近一次发送所用模型，供选择器回显。
class ChatSession {
  const ChatSession({
    required this.id,
    required this.title,
    required this.modelId,
    required this.updatedAt,
  });

  final String id;
  final String title;
  final String modelId;
  final DateTime updatedAt;

  factory ChatSession.fromJson(Map<String, dynamic> json) => ChatSession(
    id: json['id'] as String? ?? '',
    title: json['title'] as String? ?? '',
    modelId: json['model_id'] as String? ?? '',
    updatedAt:
        DateTime.tryParse(json['updated_at'] as String? ?? '') ??
        DateTime.now(),
  );
}

/// 消息内嵌的一张图片：mime 限 png/jpeg/webp/gif，
/// data 是不带 data: 前缀的 base64（服务端内嵌落库，随消息内联返回）。
class ChatAttachment {
  const ChatAttachment({required this.mime, required this.data});

  final String mime;
  final String data;

  factory ChatAttachment.fromJson(Map<String, dynamic> json) => ChatAttachment(
    mime: json['mime'] as String? ?? '',
    data: json['data'] as String? ?? '',
  );

  Map<String, dynamic> toJson() => {'mime': mime, 'data': data};
}

/// 一条对话消息。role 取 user / assistant。attachments 无图时为空列表。
class ChatMessage {
  const ChatMessage({
    required this.id,
    required this.role,
    required this.content,
    this.attachments = const [],
    required this.createdAt,
  });

  final int id;
  final String role;
  final String content;
  final List<ChatAttachment> attachments;
  final DateTime createdAt;

  factory ChatMessage.fromJson(Map<String, dynamic> json) => ChatMessage(
    id: json['id'] as int? ?? 0,
    role: json['role'] as String? ?? '',
    content: json['content'] as String? ?? '',
    attachments: (json['attachments'] as List<dynamic>? ?? const [])
        .map((e) => ChatAttachment.fromJson(e as Map<String, dynamic>))
        .toList(),
    createdAt:
        DateTime.tryParse(json['created_at'] as String? ?? '') ??
        DateTime.now(),
  );
}

/// 一组用量聚合值。input 是服务端归一后的净输入（已扣缓存）。
class UsageTotals {
  const UsageTotals({
    required this.requests,
    required this.success,
    required this.input,
    required this.output,
    required this.cacheRead,
    required this.cacheWrite,
    required this.realTotal,
    required this.hitRate,
  });

  final int requests;
  final int success;
  final int input;
  final int output;
  final int cacheRead;
  final int cacheWrite;
  final int realTotal;

  /// 缓存命中率 0..1。
  final double hitRate;

  static int _i(Map<String, dynamic> j, String k) =>
      (j[k] as num?)?.toInt() ?? 0;

  factory UsageTotals.fromJson(Map<String, dynamic> json) => UsageTotals(
    requests: _i(json, 'requests'),
    success: _i(json, 'success'),
    input: _i(json, 'input_tokens'),
    output: _i(json, 'output_tokens'),
    cacheRead: _i(json, 'cache_read_tokens'),
    cacheWrite: _i(json, 'cache_write_tokens'),
    realTotal: _i(json, 'real_total_tokens'),
    hitRate: (json['cache_hit_rate'] as num?)?.toDouble() ?? 0,
  );
}

/// 趋势图的一个时间桶（按小时或按天）。
class UsageBucket {
  const UsageBucket({required this.bucket, required this.totals});

  final DateTime bucket;
  final UsageTotals totals;

  factory UsageBucket.fromJson(Map<String, dynamic> json) => UsageBucket(
    bucket:
        DateTime.tryParse(json['bucket'] as String? ?? '') ?? DateTime.now(),
    totals: UsageTotals.fromJson(json),
  );
}

/// 按模型或按账号的一行聚合。
class UsageGroup {
  const UsageGroup({required this.key, required this.totals});

  final String key;
  final UsageTotals totals;

  factory UsageGroup.fromJson(Map<String, dynamic> json) => UsageGroup(
    key: json['key'] as String? ?? '',
    totals: UsageTotals.fromJson(json),
  );
}

/// 用量明细行：一次上游请求的四桶与状态。
class UsageLogRow {
  const UsageLogRow({
    required this.id,
    required this.source,
    required this.protocol,
    required this.modelId,
    required this.account,
    required this.nativeModel,
    required this.input,
    required this.output,
    required this.cacheRead,
    required this.cacheWrite,
    required this.statusCode,
    required this.isStreaming,
    required this.latencyMs,
    required this.durationMs,
    required this.errorMessage,
    required this.createdAt,
  });

  final int id;
  final String source;
  final String protocol;
  final String modelId;
  final String account;
  final String nativeModel;
  final int input;
  final int output;
  final int cacheRead;
  final int cacheWrite;
  final int statusCode;
  final bool isStreaming;
  final int? latencyMs;
  final int? durationMs;
  final String errorMessage;
  final DateTime createdAt;

  factory UsageLogRow.fromJson(Map<String, dynamic> json) => UsageLogRow(
    id: json['id'] as int? ?? 0,
    source: json['source'] as String? ?? '',
    protocol: json['protocol'] as String? ?? '',
    modelId: json['model_id'] as String? ?? '',
    account: json['account'] as String? ?? '',
    nativeModel: json['native_model'] as String? ?? '',
    input: (json['input_tokens'] as num?)?.toInt() ?? 0,
    output: (json['output_tokens'] as num?)?.toInt() ?? 0,
    cacheRead: (json['cache_read_tokens'] as num?)?.toInt() ?? 0,
    cacheWrite: (json['cache_write_tokens'] as num?)?.toInt() ?? 0,
    statusCode: json['status_code'] as int? ?? 0,
    isStreaming: json['is_streaming'] as bool? ?? false,
    latencyMs: (json['latency_ms'] as num?)?.toInt(),
    durationMs: (json['duration_ms'] as num?)?.toInt(),
    errorMessage: json['error_message'] as String? ?? '',
    createdAt:
        DateTime.tryParse(json['created_at'] as String? ?? '') ??
        DateTime.now(),
  );
}

/// 模型/账号连通性检测共用的结果结构。两级都用模型级判据:上游回 2xx
/// 才为真。只有账号下没有模型时,服务端才退回根地址可达性探测(那时拿到
/// 任意 HTTP 响应即为真)。网络级失败时 statusCode 为 0,原因在 error。
class ModelTestResult {
  const ModelTestResult({
    required this.ok,
    required this.statusCode,
    required this.latencyMs,
    required this.error,
  });

  final bool ok;
  final int statusCode;
  final int latencyMs;
  final String error;

  factory ModelTestResult.fromJson(Map<String, dynamic> json) =>
      ModelTestResult(
        ok: json['ok'] as bool? ?? false,
        statusCode: (json['status_code'] as num?)?.toInt() ?? 0,
        latencyMs: (json['latency_ms'] as num?)?.toInt() ?? 0,
        error: json['error'] as String? ?? '',
      );
}
