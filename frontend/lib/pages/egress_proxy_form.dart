import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/styled_dropdown.dart';
import '../ui/top_toast.dart';
import '../ui/unsaved_changes.dart';
import 'egress_proxy_import_dialog.dart';

/// 固定代理整页表单，支持从独立 ModelSurge Proxy 服务导入 endpoint。
class EgressProxyForm extends StatefulWidget {
  const EgressProxyForm({
    super.key,
    required this.client,
    required this.onDone,
    this.editing,
  });

  final ApiClient client;
  final ValueChanged<bool> onDone;
  final ProxyProfile? editing;

  @override
  State<EgressProxyForm> createState() => _EgressProxyFormState();
}

class _EgressProxyFormState extends State<EgressProxyForm> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _name = TextEditingController(
    text: widget.editing?.name ?? '',
  );
  late final TextEditingController _host = TextEditingController(
    text: widget.editing?.host ?? '',
  );
  late final TextEditingController _port = TextEditingController(
    text: widget.editing == null ? '8080' : '${widget.editing!.port}',
  );
  late final TextEditingController _username = TextEditingController(
    text: widget.editing?.username ?? '',
  );
  late final TextEditingController _password = TextEditingController();

  late String _scheme = widget.editing?.scheme.isNotEmpty == true
      ? widget.editing!.scheme
      : 'http';
  bool _showPassword = false;
  bool _clearPassword = false;
  bool _busy = false;
  bool _testing = false;
  bool _dirty = false;
  bool _suppressDirty = false;
  ProxyTestResult? _testResult;
  UnsavedChangesController? _unsavedChanges;

  bool get _isEdit => widget.editing != null;

  @override
  void initState() {
    super.initState();
    for (final controller in [
      _name,
      _host,
      _port,
      _username,
      _password,
    ]) {
      controller.addListener(_markDirty);
    }
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _unsavedChanges ??= UnsavedChangesScope.maybeOf(context)?..register(_leave);
  }

  @override
  void dispose() {
    _unsavedChanges?.unregister(_leave);
    _name.dispose();
    _host.dispose();
    _port.dispose();
    _username.dispose();
    _password.dispose();
    super.dispose();
  }

  void _markDirty() {
    if (!_suppressDirty) _dirty = true;
  }

  String? _validateName(String? value) {
    final name = value?.trim() ?? '';
    if (name.isEmpty) return '名称不能为空';
    if (name.length > 64) return '名称不能超过 64 个字符';
    return null;
  }

  String? _validateHost(String? value) {
    final host = value?.trim() ?? '';
    if (host.isEmpty) return '主机不能为空';
    if (RegExp(r'\s').hasMatch(host)) return '主机不能包含空白字符';
    if (RegExp(r'[/ ?#@]').hasMatch(host)) return '主机不能包含路径或 userinfo';
    if (RegExp(r'^[a-zA-Z][a-zA-Z0-9+.-]*://').hasMatch(host)) {
      return '主机不能包含 scheme';
    }
    return null;
  }

  String? _validatePort(String? value) {
    final port = int.tryParse(value?.trim() ?? '');
    if (port == null || port < 1 || port > 65535) {
      return '端口须为 1–65535 的整数';
    }
    return null;
  }

  Map<String, dynamic> _fixedDraft() => {
    'kind': 'fixed',
    'name': _name.text.trim(),
    'scheme': _scheme,
    'host': _host.text.trim(),
    'port': int.tryParse(_port.text.trim()) ?? 0,
    'username': _username.text.trim(),
    'password': _password.text,
  };

  Future<void> _import() async {
    if (_busy || _testing) return;
    final selection = await showDialog<ProxyImportSelection>(
      context: context,
      builder: (_) => EgressProxyImportDialog(client: widget.client),
    );
    if (selection == null || !mounted) return;
    setState(() {
      _suppressDirty = true;
      _name.text = selection.name;
      _host.text = selection.host;
      _port.text = '${selection.port}';
      _username.text = selection.username;
      _password.text = selection.password;
      _suppressDirty = false;
      _scheme = selection.scheme;
      _clearPassword = false;
      _testResult = null;
      // 程序化回填不会可靠触发表单自身的未保存状态，显式标记。
      _dirty = true;
    });
  }

  Future<void> _testDraft() async {
    if (_testing || _busy) return;
    if (!(_formKey.currentState?.validate() ?? false)) return;
    FocusManager.instance.primaryFocus?.unfocus();
    setState(() {
      _testing = true;
      _testResult = null;
    });
    try {
      final result = await widget.client.testEgressProxyDraft(
        draft: _fixedDraft(),
        fallbackId: widget.editing?.id,
      );
      if (!mounted) return;
      setState(() => _testResult = result);
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _testing = false);
    }
  }

  Future<void> _submit() async {
    if (_busy) return;
    if (!(_formKey.currentState?.validate() ?? false)) return;
    FocusManager.instance.primaryFocus?.unfocus();
    setState(() => _busy = true);
    try {
      final password = _clearPassword
          ? ''
          : _password.text.isEmpty
          ? null
          : _password.text;
      if (_isEdit) {
        await widget.client.updateEgressProxy(
          widget.editing!.id,
          name: _name.text.trim(),
          scheme: _scheme,
          host: _host.text.trim(),
          port: int.parse(_port.text.trim()),
          username: _username.text.trim(),
          password: password,
        );
      } else {
        await widget.client.createEgressProxy(
          name: _name.text.trim(),
          scheme: _scheme,
          host: _host.text.trim(),
          port: int.parse(_port.text.trim()),
          username: _username.text.trim(),
          password: _password.text,
        );
      }
      if (!mounted) return;
      _dirty = false;
      TopToast.show(context, _isEdit ? '出口代理已保存' : '出口代理已创建');
      widget.onDone(true);
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<bool> _leave() async {
    if (_busy || _testing) return false;
    if (!_dirty) {
      widget.onDone(false);
      return true;
    }
    final save = await showUnsavedChangesDialog(context);
    if (!mounted || save == null) return false;
    if (!save) {
      _dirty = false;
      widget.onDone(false);
      return true;
    }
    await _submit();
    return !_dirty;
  }

  @override
  Widget build(BuildContext context) {
    return FormPage(
      breadcrumbs: [
        CrumbLevel('出口代理', onTap: _leave),
        CrumbLevel(_isEdit ? '编辑 ${widget.editing!.name}' : '添加手动代理'),
      ],
      avatar: CircleAvatar(
        radius: 28,
        backgroundColor: context.tokens.primarySoft,
        child: Icon(Icons.alt_route_outlined, color: context.tokens.primaryInk),
      ),
      onCancel: _leave,
      onSubmit: _submit,
      submitLabel: _isEdit ? '保存' : '创建',
      busy: _busy,
      child: AbsorbPointer(
        absorbing: _busy,
        child: Focus(
          descendantsAreFocusable: !_busy,
          child: Form(
            key: _formKey,
            child: _fixedFields(),
          ),
        ),
      ),
    );
  }

  Widget _fixedFields() {
    final t = context.tokens;
    final result = _testResult;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        FormSection(
          title: '固定代理',
          desc: '支持 HTTP / HTTPS / SOCKS5 / SOCKS5H，账号绑定的出口失效时不会直连',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Align(
                alignment: Alignment.centerLeft,
                child: OutlinedButton.icon(
                  key: const ValueKey('egress-proxy-import'),
                  onPressed: _import,
                  icon: const Icon(Icons.cloud_download_outlined, size: 17),
                  label: const Text('从 ModelSurge Proxy 导入'),
                ),
              ),
              const SizedBox(height: 20),
              LabeledField(
                label: '名称',
                child: TextFormField(
                  key: const ValueKey('egress-proxy-name'),
                  controller: _name,
                  maxLength: 64,
                  decoration: const InputDecoration(
                    border: OutlineInputBorder(),
                    counterText: '',
                  ),
                  validator: _validateName,
                ),
              ),
              const SizedBox(height: 20),
              LabeledField(
                label: '协议',
                child: StyledDropdownFormField(
                  key: const ValueKey('egress-proxy-scheme'),
                  value: _scheme,
                  options: const ['http', 'https', 'socks5', 'socks5h'],
                  decoration: const InputDecoration(border: OutlineInputBorder()),
                  onChanged: (value) => setState(() {
                    if (value == null) return;
                    _scheme = value;
                    _markDirty();
                  }),
                ),
              ),
              const SizedBox(height: 20),
              FormRow2(
                LabeledField(
                  label: '主机',
                  hint: '以后端容器可达性为准；Windows 本机代理建议使用 host.docker.internal',
                  child: TextFormField(
                    key: const ValueKey('egress-proxy-host'),
                    controller: _host,
                    decoration: const InputDecoration(
                      border: OutlineInputBorder(),
                      hintText: 'host.docker.internal',
                    ),
                    validator: _validateHost,
                  ),
                ),
                LabeledField(
                  label: '端口',
                  child: TextFormField(
                    key: const ValueKey('egress-proxy-port'),
                    controller: _port,
                    keyboardType: TextInputType.number,
                    decoration: const InputDecoration(border: OutlineInputBorder()),
                    validator: _validatePort,
                  ),
                ),
              ),
              const SizedBox(height: 20),
              FormRow2(
                LabeledField(
                  label: '用户名（可选）',
                  child: TextFormField(
                    key: const ValueKey('egress-proxy-username'),
                    controller: _username,
                    decoration: const InputDecoration(border: OutlineInputBorder()),
                  ),
                ),
                LabeledField(
                  label: '密码（可选）',
                  hint: _isEdit ? '留空保留原密码；也可显式清除已存密码' : null,
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      TextFormField(
                        key: const ValueKey('egress-proxy-password'),
                        controller: _password,
                        enabled: !_clearPassword,
                        obscureText: !_showPassword,
                        decoration: InputDecoration(
                          border: const OutlineInputBorder(),
                          hintText: _clearPassword
                              ? '保存后清除密码'
                              : _isEdit && widget.editing!.hasPassword
                              ? '************'
                              : null,
                          suffixIcon: IconButton(
                            key: const ValueKey('egress-proxy-password-eye'),
                            tooltip: _showPassword ? '隐藏' : '显示',
                            onPressed: () => setState(
                              () => _showPassword = !_showPassword,
                            ),
                            icon: Icon(
                              _showPassword
                                  ? Icons.visibility_off_outlined
                                  : Icons.visibility_outlined,
                            ),
                          ),
                        ),
                        validator: (value) =>
                            (value?.isNotEmpty ?? false) &&
                                _username.text.trim().isEmpty
                            ? '密码须配合用户名使用'
                            : null,
                      ),
                      if (_isEdit && widget.editing!.hasPassword)
                        TextButton(
                          key: const ValueKey('egress-proxy-clear-password'),
                          onPressed: () => setState(() {
                            _clearPassword = !_clearPassword;
                            if (_clearPassword) {
                              _suppressDirty = true;
                              _password.clear();
                              _suppressDirty = false;
                            }
                            _markDirty();
                          }),
                          child: Text(_clearPassword ? '撤销清除密码' : '清除密码'),
                        ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 22),
        Container(
          padding: const EdgeInsets.all(14),
          decoration: BoxDecoration(
            border: Border.all(color: t.border),
            borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
          ),
          child: Row(
            children: [
              Expanded(
                child: result == null
                    ? Text(
                        '测试当前草稿，不会保存表单',
                        style: TextStyle(fontSize: 12.5, color: t.faint),
                      )
                    : Text(
                        result.ok
                            ? '连接成功 · ${result.latencyMs} ms'
                            : '测试失败：${result.error}',
                        key: const ValueKey('egress-draft-test-result'),
                        style: TextStyle(
                          fontSize: 12.5,
                          color: result.ok ? t.success : t.danger,
                        ),
                      ),
              ),
              const SizedBox(width: 12),
              BusyButton(
                key: const ValueKey('egress-draft-test'),
                busy: _testing,
                onPressed: _testDraft,
                child: const Text('测试'),
              ),
            ],
          ),
        ),
      ],
    );
  }
}
