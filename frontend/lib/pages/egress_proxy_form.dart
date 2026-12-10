import 'dart:async';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/styled_dropdown.dart';
import '../ui/top_toast.dart';
import '../ui/unsaved_changes.dart';

/// 固定代理与订阅代理共用的整页表单。编辑时资源类型不可切换。
class EgressProxyForm extends StatefulWidget {
  const EgressProxyForm({
    super.key,
    required this.client,
    required this.subscriptions,
    required this.onDone,
    this.kind = 'fixed',
    this.editing,
    this.initialSubscriptionId = '',
  });

  final ApiClient client;
  final List<ProxySubscription> subscriptions;
  final ValueChanged<bool> onDone;
  final String kind;
  final ProxyProfile? editing;
  final String initialSubscriptionId;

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
  late String? _subscriptionId = widget.editing?.subscriptionId.isNotEmpty == true
      ? widget.editing!.subscriptionId
      : widget.initialSubscriptionId.isNotEmpty
      ? widget.initialSubscriptionId
      : widget.subscriptions.length == 1
      ? widget.subscriptions.single.id
      : null;
  late String _nodeName = widget.editing?.nodeName ?? '';
  late bool _nameAutomatic = widget.editing == null;
  bool _showPassword = false;
  bool _clearPassword = false;
  bool _busy = false;
  bool _testing = false;
  bool _dirty = false;
  bool _suppressDirty = false;
  ProxyTestResult? _testResult;
  UnsavedChangesController? _unsavedChanges;

  String get _kind => widget.editing?.kind ?? widget.kind;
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
      if (_kind == 'fixed') {
        final password = _clearPassword
            ? ''
            : _password.text.isEmpty
            ? null
            : _password.text;
        if (_isEdit) {
          await widget.client.updateEgressProxy(
            widget.editing!.id,
            kind: 'fixed',
            name: _name.text.trim(),
            scheme: _scheme,
            host: _host.text.trim(),
            port: int.parse(_port.text.trim()),
            username: _username.text.trim(),
            password: password,
          );
        } else {
          await widget.client.createEgressProxy(
            kind: 'fixed',
            name: _name.text.trim(),
            scheme: _scheme,
            host: _host.text.trim(),
            port: int.parse(_port.text.trim()),
            username: _username.text.trim(),
            password: _password.text,
          );
        }
      } else if (_isEdit) {
        await widget.client.updateEgressProxy(
          widget.editing!.id,
          kind: 'subscription',
          name: _name.text.trim(),
          subscriptionId: _subscriptionId!,
          nodeName: _nodeName,
        );
      } else {
        await widget.client.createEgressProxy(
          kind: 'subscription',
          name: _name.text.trim(),
          subscriptionId: _subscriptionId!,
          nodeName: _nodeName,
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

  void _selectNode(SubscriptionNode node, FormFieldState<String> field) {
    field.didChange(node.name);
    setState(() {
      _nodeName = node.name;
      if (_nameAutomatic) {
        _suppressDirty = true;
        _name.text = node.name;
        _suppressDirty = false;
      }
      _markDirty();
    });
  }

  @override
  Widget build(BuildContext context) {
    return FormPage(
      breadcrumbs: [
        CrumbLevel('出口代理', onTap: _leave),
        CrumbLevel(
          _isEdit
              ? '编辑 ${widget.editing!.name}'
              : _kind == 'fixed'
              ? '添加手动代理'
              : '从订阅添加',
        ),
      ],
      avatar: CircleAvatar(
        radius: 28,
        backgroundColor: context.tokens.primarySoft,
        child: Icon(
          _kind == 'fixed' ? Icons.alt_route_outlined : Icons.cloud_outlined,
          color: context.tokens.primaryInk,
        ),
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
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (_kind == 'fixed') _fixedFields() else _subscriptionFields(),
              ],
            ),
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
          title: '手动代理',
          desc: '固定 HTTP / HTTPS / SOCKS5 出口，不经过 Mihomo 核心',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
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

  Widget _subscriptionFields() {
    return FormSection(
      title: '订阅代理',
      desc: '将订阅中的一个原始节点保存为独立命名出口',
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          LabeledField(
            label: '代理订阅',
            child: StyledDropdownFormField(
              key: const ValueKey('egress-proxy-subscription'),
              value: _subscriptionId,
              enabled: !_isEdit,
              options: widget.subscriptions.map((s) => s.id).toList(),
              labelOf: (id) =>
                  widget.subscriptions.where((s) => s.id == id).firstOrNull?.name ??
                  id,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              validator: (value) => value == null ? '请选择代理订阅' : null,
              onChanged: (value) => setState(() {
                _subscriptionId = value;
                _nodeName = '';
                _markDirty();
              }),
            ),
          ),
          const SizedBox(height: 20),
          FormField<String>(
            key: ValueKey('egress-node-field-$_nodeName'),
            initialValue: _nodeName,
            validator: (value) => (value == null || value.isEmpty) ? '请选择节点' : null,
            builder: (field) => LabeledField(
              label: '节点',
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  EgressNodePicker(
                    client: widget.client,
                    subscriptionId: _subscriptionId,
                    value: _nodeName,
                    onSelected: (node) => _selectNode(node, field),
                  ),
                  if (field.hasError)
                    Padding(
                      padding: const EdgeInsets.only(top: 6),
                      child: Text(
                        field.errorText!,
                        style: TextStyle(fontSize: 12, color: context.tokens.danger),
                      ),
                    ),
                ],
              ),
            ),
          ),
          const SizedBox(height: 20),
          LabeledField(
            label: '代理名称',
            hint: '默认取原始节点名，可修改；同一订阅的同一节点只能添加一次',
            child: TextFormField(
              key: const ValueKey('egress-proxy-name'),
              controller: _name,
              maxLength: 64,
              onChanged: (_) => _nameAutomatic = false,
              decoration: const InputDecoration(
                border: OutlineInputBorder(),
                counterText: '',
              ),
              validator: _validateName,
            ),
          ),
        ],
      ),
    );
  }
}

/// 节点选择按钮与带搜索的弹窗；搜索响应按序号丢弃，避免旧请求覆盖新结果。
class EgressNodePicker extends StatelessWidget {
  const EgressNodePicker({
    super.key,
    required this.client,
    required this.subscriptionId,
    required this.value,
    required this.onSelected,
  });

  final ApiClient client;
  final String? subscriptionId;
  final String value;
  final ValueChanged<SubscriptionNode> onSelected;

  Future<void> _open(BuildContext context) async {
    final id = subscriptionId;
    if (id == null) return;
    final selected = await showDialog<SubscriptionNode>(
      context: context,
      builder: (_) => EgressNodePickerDialog(client: client, subscriptionId: id),
    );
    if (selected != null) onSelected(selected);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Row(
      children: [
        Expanded(
          child: InputDecorator(
            decoration: const InputDecoration(border: OutlineInputBorder()),
            child: Tooltip(
              message: value,
              child: Text(
                value.isEmpty ? '请选择节点' : value,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 13, color: value.isEmpty ? t.faint : t.ink),
              ),
            ),
          ),
        ),
        const SizedBox(width: 8),
        OutlinedButton.icon(
          key: const ValueKey('egress-node-picker-open'),
          onPressed: subscriptionId == null ? null : () => _open(context),
          icon: const Icon(Icons.search, size: 16),
          label: const Text('选择节点'),
        ),
      ],
    );
  }
}

class EgressNodePickerDialog extends StatefulWidget {
  const EgressNodePickerDialog({
    super.key,
    required this.client,
    required this.subscriptionId,
  });

  final ApiClient client;
  final String subscriptionId;

  @override
  State<EgressNodePickerDialog> createState() => _EgressNodePickerDialogState();
}

class _EgressNodePickerDialogState extends State<EgressNodePickerDialog> {
  final _search = TextEditingController();
  Timer? _debounce;
  List<SubscriptionNode> _nodes = const [];
  Object? _error;
  bool _loading = true;
  int _generation = 0;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _debounce?.cancel();
    ++_generation;
    _search.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final generation = ++_generation;
    final query = _search.text.trim();
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final nodes = await widget.client.listEgressNodes(
        widget.subscriptionId,
        q: query,
      );
      if (!mounted || generation != _generation) return;
      setState(() {
        _nodes = nodes;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || generation != _generation) return;
      setState(() {
        _error = e;
        _loading = false;
      });
    }
  }

  void _onSearch(String _) {
    _debounce?.cancel();
    _debounce = Timer(const Duration(milliseconds: 300), _load);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: const Text('选择订阅节点'),
      content: SizedBox(
        width: 560,
        height: 460,
        child: Column(
          children: [
            TextField(
              key: const ValueKey('egress-node-picker-search'),
              controller: _search,
              onChanged: _onSearch,
              decoration: const InputDecoration(
                border: OutlineInputBorder(),
                prefixIcon: Icon(Icons.search),
                hintText: '搜索节点名称',
              ),
            ),
            const SizedBox(height: 12),
            Expanded(
              child: _loading
                  ? const Center(child: CircularProgressIndicator())
                  : _error != null
                  ? Center(
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(describeError(_error!), textAlign: TextAlign.center),
                          const SizedBox(height: 12),
                          OutlinedButton(onPressed: _load, child: const Text('重试')),
                        ],
                      ),
                    )
                  : _nodes.isEmpty
                  ? Center(
                      child: Text('没有匹配的节点', style: TextStyle(color: t.faint)),
                    )
                  : ListView.builder(
                      itemCount: _nodes.length,
                      itemBuilder: (context, index) {
                        final node = _nodes[index];
                        return ListTile(
                          key: ValueKey('egress-node-option-${node.name}'),
                          dense: true,
                          title: Tooltip(
                            message: node.name,
                            child: Text(
                              node.name,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                          subtitle: Text(node.type),
                          onTap: () => Navigator.of(context).pop(node),
                        );
                      },
                    ),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
      ],
    );
  }
}
