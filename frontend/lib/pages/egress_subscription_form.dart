import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/top_toast.dart';
import '../ui/unsaved_changes.dart';

class EgressSubscriptionForm extends StatefulWidget {
  const EgressSubscriptionForm({
    super.key,
    required this.client,
    required this.onDone,
    this.editing,
  });

  final ApiClient client;
  final ValueChanged<bool> onDone;
  final ProxySubscription? editing;

  @override
  State<EgressSubscriptionForm> createState() => _EgressSubscriptionFormState();
}

class _EgressSubscriptionFormState extends State<EgressSubscriptionForm> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _name = TextEditingController(
    text: widget.editing?.name ?? '',
  );
  late final TextEditingController _url = TextEditingController();
  late final TextEditingController _interval = TextEditingController(
    text: '${widget.editing?.intervalMinutes ?? 1440}',
  );
  late bool _autoUpdate = widget.editing?.autoUpdate ?? true;
  bool _showUrl = false;
  bool _busy = false;
  bool _dirty = false;
  String? _error;
  UnsavedChangesController? _unsavedChanges;

  bool get _isEdit => widget.editing != null;

  @override
  void initState() {
    super.initState();
    for (final controller in [_name, _url, _interval]) {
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
    _url.dispose();
    _interval.dispose();
    super.dispose();
  }

  void _markDirty() => _dirty = true;

  String? _validateUrl(String? value) {
    final text = value?.trim() ?? '';
    if (text.isEmpty) return _isEdit ? null : '订阅 URL 不能为空';
    final uri = Uri.tryParse(text);
    if (uri == null ||
        !(uri.scheme == 'http' || uri.scheme == 'https') ||
        uri.host.isEmpty) {
      return '请输入有效的 http:// 或 https:// 订阅 URL';
    }
    return null;
  }

  String? _validateInterval(String? value) {
    final minutes = int.tryParse(value?.trim() ?? '');
    if (minutes == null || minutes < 30 || minutes > 10080) {
      return '更新间隔须为 30–10080 分钟';
    }
    return null;
  }

  Future<void> _submit() async {
    if (_busy) return;
    if (!(_formKey.currentState?.validate() ?? false)) return;
    FocusManager.instance.primaryFocus?.unfocus();
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final url = _url.text.trim();
      final saved = _isEdit
          ? await widget.client.updateEgressSubscription(
              widget.editing!.id,
              name: _name.text.trim(),
              url: url.isEmpty ? null : url,
              autoUpdate: _autoUpdate,
              intervalMinutes: int.parse(_interval.text.trim()),
            )
          : await widget.client.createEgressSubscription(
              name: _name.text.trim(),
              url: url,
              autoUpdate: _autoUpdate,
              intervalMinutes: int.parse(_interval.text.trim()),
            );
      if (!mounted) return;
      _dirty = false;
      TopToast.show(context, '订阅已保存 · ${saved.nodeCount} 个节点');
      widget.onDone(true);
    } catch (e) {
      if (mounted) setState(() => _error = describeError(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<bool> _leave() async {
    if (_busy) return false;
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
    final t = context.tokens;
    return FormPage(
      breadcrumbs: [
        CrumbLevel('代理订阅', onTap: _leave),
        CrumbLevel(_isEdit ? '编辑 ${widget.editing!.name}' : '添加代理订阅'),
      ],
      avatar: CircleAvatar(
        radius: 28,
        backgroundColor: t.primarySoft,
        child: Icon(Icons.cloud_sync_outlined, color: t.primaryInk),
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
                if (_busy) ...[
                  const LinearProgressIndicator(),
                  const SizedBox(height: 10),
                  Text('正在拉取订阅', style: TextStyle(fontSize: 12.5, color: t.dim)),
                  const SizedBox(height: 18),
                ],
                if (_error != null) ...[
                  Container(
                    key: const ValueKey('egress-subscription-error'),
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(
                      color: t.dangerSoft,
                      borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                    ),
                    child: SelectableText(
                      _error!,
                      style: TextStyle(fontSize: 12.5, color: t.dangerInk),
                    ),
                  ),
                  const SizedBox(height: 18),
                ],
                FormSection(
                  title: '订阅来源',
                  desc: '只导入节点；规则、策略组、DNS 与 TUN 配置不会被继承',
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      LabeledField(
                        label: '名称',
                        child: TextFormField(
                          key: const ValueKey('egress-subscription-name'),
                          controller: _name,
                          maxLength: 64,
                          decoration: const InputDecoration(
                            border: OutlineInputBorder(),
                            counterText: '',
                          ),
                          validator: (value) {
                            final name = value?.trim() ?? '';
                            if (name.isEmpty) return '名称不能为空';
                            if (name.length > 64) return '名称不能超过 64 个字符';
                            return null;
                          },
                        ),
                      ),
                      const SizedBox(height: 20),
                      LabeledField(
                        label: '订阅 URL',
                        hint: _isEdit
                            ? '留空表示不修改已存 URL${widget.editing!.urlHost.isEmpty ? '' : '（${widget.editing!.urlHost}）'}'
                            : '完整 URL 仅用于后端拉取，管理面只回显主机名',
                        child: TextFormField(
                          key: const ValueKey('egress-subscription-url'),
                          controller: _url,
                          obscureText: !_showUrl,
                          decoration: InputDecoration(
                            border: const OutlineInputBorder(),
                            hintText: _isEdit && widget.editing!.hasUrl
                                ? '************'
                                : 'https://example.com/subscription',
                            suffixIcon: IconButton(
                              key: const ValueKey('egress-subscription-url-eye'),
                              tooltip: _showUrl ? '隐藏' : '显示',
                              onPressed: () => setState(() => _showUrl = !_showUrl),
                              icon: Icon(
                                _showUrl
                                    ? Icons.visibility_off_outlined
                                    : Icons.visibility_outlined,
                              ),
                            ),
                          ),
                          validator: _validateUrl,
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(height: 26),
                FormSection(
                  title: '自动更新',
                  desc: '关闭后停止定时更新，但保留已填间隔与上次成功的节点清单',
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(
                        child: Material(
                          type: MaterialType.transparency,
                          child: SwitchListTile(
                            key: const ValueKey('egress-subscription-auto-update'),
                            value: _autoUpdate,
                            contentPadding: EdgeInsets.zero,
                            title: const Text('自动更新'),
                            subtitle: Text(_autoUpdate ? '按设定间隔更新' : '已停止定时更新'),
                            onChanged: (value) => setState(() {
                              _autoUpdate = value;
                              _markDirty();
                            }),
                          ),
                        ),
                      ),
                      const SizedBox(width: 18),
                      SizedBox(
                        width: 220,
                        child: LabeledField(
                          label: '更新间隔（分钟）',
                          hint: '有效范围 30–10080 分钟',
                          child: TextFormField(
                            key: const ValueKey('egress-subscription-interval'),
                            controller: _interval,
                            enabled: _autoUpdate,
                            keyboardType: TextInputType.number,
                            decoration: const InputDecoration(
                              border: OutlineInputBorder(),
                            ),
                            validator: _validateInterval,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
