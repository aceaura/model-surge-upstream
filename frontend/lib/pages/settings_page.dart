import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../api_client.dart';
import '../runtime_config.dart';
import '../settings_store.dart';
import '../theme.dart';
import '../ui/feedback.dart';

/// 服务地址与管理密钥的设置页。保存前做一次连通性探测，
/// 让运维者在这里就发现地址或密钥错误，而不是回到列表页才看到空白。
/// embedded=true 时作为主壳右侧内容渲染(不带自有 Scaffold/AppBar)。
class SettingsPage extends StatefulWidget {
  const SettingsPage({
    super.key,
    required this.initial,
    required this.onSaved,
    this.embedded = false,
    this.connectionClientFactory,
    this.runtimeConfig,
  });

  final Settings initial;
  final Future<void> Function(Settings) onSaved;
  final bool embedded;
  final ApiClient Function(Settings settings)? connectionClientFactory;

  /// 启动 env 写死的连接配置:对应字段在表单中隐藏免填。
  final MspRuntimeConfig? runtimeConfig;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  late final TextEditingController _baseUrl = TextEditingController(
    text: widget.initial.baseUrl,
  );
  late final TextEditingController _adminKey = TextEditingController(
    text: widget.initial.adminKey,
  );

  bool _busy = false;
  bool _revealKey = false;
  Object? _error;
  String? _probeResult;
  late bool _rememberMe =
      !kIsWeb || (widget.embedded && widget.initial.rememberMe);

  @override
  void initState() {
    super.initState();
    // 按钮状态依赖表单内容(已连接 ⇔ 草稿等于已保存配置),监听输入刷新
    _baseUrl.addListener(_refresh);
    _adminKey.addListener(_refresh);
  }

  void _refresh() => setState(() {});

  @override
  void dispose() {
    _baseUrl.dispose();
    _adminKey.dispose();
    super.dispose();
  }

  Settings get _draft => Settings(
    baseUrl: _baseUrl.text.trim(),
    adminKey: _adminKey.text.trim(),
    rememberMe: _rememberMe,
  );

  /// 草稿与已保存的配置一致即视为已连接:保存前已做过连通性探测,
  /// 且整个应用正基于这份配置运行。改掉任一字段即回到「连接」。
  bool get _connected =>
      widget.initial.complete &&
      _draft.baseUrl == widget.initial.baseUrl &&
      _draft.adminKey == widget.initial.adminKey;

  String? _validateBaseUrl(String value) {
    if (kIsWeb && (value.isEmpty || value == '/')) return null;
    final uri = Uri.tryParse(value);
    if (uri == null ||
        !(uri.scheme == 'http' || uri.scheme == 'https') ||
        uri.host.isEmpty) {
      return '请输入有效的 http:// 或 https:// 服务地址';
    }
    return null;
  }

  Future<void> _save() async {
    final draft = _draft;
    final urlError = _validateBaseUrl(draft.baseUrl);
    if (urlError != null || draft.adminKey.isEmpty) {
      setState(
        () => _error = ValidationException(
          'invalid_request',
          urlError ?? '管理密钥不能为空',
          400,
        ),
      );
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
      _probeResult = null;
    });
    final client =
        widget.connectionClientFactory?.call(draft) ??
        ApiClient(baseUrl: draft.baseUrl, adminKey: draft.adminKey);
    try {
      final providers = await client.listProviders();
      await widget.onSaved(draft);
      if (!mounted) return;
      setState(() => _probeResult = '连接成功，内置 provider ${providers.length} 个');
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e);
    } finally {
      client.close();
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final onboarding = !widget.initial.complete;
    final body = _body(context, onboarding);
    if (widget.embedded) return body;
    return Scaffold(body: body);
  }

  Widget _body(BuildContext context, bool onboarding) {
    final t = context.tokens;
    final rc = widget.runtimeConfig ?? MspRuntimeConfig.empty;
    final messages = <Widget>[
      if (_probeResult != null)
        Padding(
          padding: const EdgeInsets.only(top: 16),
          child: Text(_probeResult!, style: TextStyle(color: t.success)),
        ),
      if (_error != null)
        Padding(
          padding: const EdgeInsets.only(top: 16),
          child: SelectableText(
            describeError(_error!),
            style: TextStyle(color: t.danger),
          ),
        ),
    ];
    final fields = Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (!rc.lockedUrl) ...[
          TextField(
            key: const ValueKey('settings-base-url'),
            controller: _baseUrl,
            decoration: InputDecoration(
              labelText: '服务地址',
              // Web 固定浮动标签:点击记住我等控件失焦时不再回落,避免输入框跳动。
              floatingLabelBehavior: kIsWeb
                  ? FloatingLabelBehavior.always
                  : FloatingLabelBehavior.auto,
              hintText: kIsWeb
                  ? '同源部署留空；独立静态站填 http(s) 地址'
                  : 'http://127.0.0.1:12344',
              border: const OutlineInputBorder(),
            ),
          ),
          const SizedBox(height: 16),
        ],
        if (!rc.lockedKey)
          TextField(
            key: const ValueKey('settings-admin-key'),
            controller: _adminKey,
            obscureText: !_revealKey,
            decoration: InputDecoration(
              labelText: '管理密钥',
              floatingLabelBehavior: kIsWeb
                  ? FloatingLabelBehavior.always
                  : FloatingLabelBehavior.auto,
              border: const OutlineInputBorder(),
              suffixIcon: IconButton(
                tooltip: _revealKey ? '隐藏' : '显示',
                icon: Icon(_revealKey ? Icons.visibility_off : Icons.visibility),
                onPressed: () => setState(() => _revealKey = !_revealKey),
              ),
            ),
          ),
        if (kIsWeb && !widget.embedded)
          Padding(
            padding: const EdgeInsets.only(top: 8, bottom: 18),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Semantics(
                button: true,
                checked: _rememberMe,
                label: '记住我',
                child: InkWell(
                  key: const ValueKey('settings-remember-me'),
                  borderRadius: BorderRadius.circular(6),
                  onTap: () => setState(() => _rememberMe = !_rememberMe),
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(0, 4, 6, 4),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        AnimatedContainer(
                          duration: const Duration(milliseconds: 160),
                          width: 18,
                          height: 18,
                          decoration: BoxDecoration(
                            color: _rememberMe ? t.primary : t.surface,
                            borderRadius: BorderRadius.circular(5),
                            border: Border.all(
                              color: _rememberMe ? t.primary : t.faint,
                              width: 1.2,
                            ),
                          ),
                          child: _rememberMe
                              ? const Icon(
                                  Icons.check_rounded,
                                  key: ValueKey('settings-remember-me-check'),
                                  size: 14,
                                  color: Colors.white,
                                )
                              : null,
                        ),
                        const SizedBox(width: 8),
                        Text(
                          '记住我',
                          style: TextStyle(fontSize: 13, color: t.dim),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          )
        else
          const SizedBox(height: 22),
        if (_connected)
          FilledButton.icon(
            onPressed: null,
            // 禁用态默认是灰底,但「已连接」是好消息,
            // 用成功色表达状态而不是"不可用"。
            style: FilledButton.styleFrom(
              disabledBackgroundColor: t.success,
              disabledForegroundColor: Colors.white,
            ),
            icon: const Icon(Icons.check_circle_outline, size: 16),
            label: const Text('已连接'),
          )
        else
          BusyButton(
            key: const ValueKey('settings-connect'),
            busy: _busy,
            onPressed: _save,
            child: const Text('连接'),
          ),
      ],
    );
    // 嵌入设置枢纽的可折叠分栏时:不出卡片与滚动,直接铺内容列,
    // 容器与滚动由 CollapsibleSection 和枢纽页提供。
    if (widget.embedded) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [fields, ...messages],
      );
    }
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 560),
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (onboarding) ...[
                Center(
                  child: ClipRRect(
                    borderRadius: BorderRadius.circular(14),
                    child: Image.asset(
                      'assets/logo.png',
                      width: 56,
                      height: 56,
                    ),
                  ),
                ),
                const SizedBox(height: 12),
                Text(
                  'ModelSurge Upstream 配置中心',
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: 18,
                    fontWeight: FontWeight.w700,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 6),
                Text(
                  kIsWeb
                      ? '请输入管理密钥登录。同源部署留空服务地址；独立静态站需填写后端地址。'
                      : '首次使用请先填写配置中心地址与管理密钥。',
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: 12.5,
                    color: t.dim,
                  ),
                ),
                const SizedBox(height: 16),
              ],
              Card(
                child: Padding(
                  padding: const EdgeInsets.all(22),
                  child: fields,
                ),
              ),
              ...messages,
            ],
          ),
        ),
      ),
    );
  }
}
