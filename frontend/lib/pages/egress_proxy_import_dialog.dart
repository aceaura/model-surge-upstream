import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/styled_dropdown.dart';

/// 由 upstream 后端代为调用 ModelSurge Proxy，避免管理密钥进入浏览器式跨服务调用。
class EgressProxyImportDialog extends StatefulWidget {
  const EgressProxyImportDialog({super.key, required this.client});

  final ApiClient client;

  @override
  State<EgressProxyImportDialog> createState() =>
      _EgressProxyImportDialogState();
}

class _EgressProxyImportDialogState extends State<EgressProxyImportDialog> {
  final _address = TextEditingController();
  final _key = TextEditingController();
  List<ImportedProxyEgress> _egresses = const [];
  String? _selectedID;
  String _scheme = 'http';
  Object? _error;
  bool _loading = false;

  @override
  void dispose() {
    _address.dispose();
    _key.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    if (_loading) return;
    final address = _address.text.trim();
    final key = _key.text.trim();
    if (address.isEmpty || key.isEmpty) {
      setState(() => _error = '请填写 ModelSurge Proxy 地址与管理密钥');
      return;
    }
    FocusManager.instance.primaryFocus?.unfocus();
    setState(() {
      _loading = true;
      _error = null;
      _selectedID = null;
    });
    try {
      final egresses = await widget.client.importEgressProxies(
        address: address,
        key: key,
      );
      if (!mounted) return;
      setState(() {
        _egresses = egresses;
        _selectedID = egresses.length == 1 ? egresses.single.id : null;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _egresses = const [];
        _error = e;
        _loading = false;
      });
    }
  }

  ImportedProxyEgress? get _selected {
    for (final egress in _egresses) {
      if (egress.id == _selectedID) return egress;
    }
    return null;
  }

  void _confirm() {
    final selection = _selected?.selection(_scheme);
    if (selection == null) return;
    Navigator.of(context).pop(selection);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final selected = _selected;
    final canImport = selected?.selection(_scheme) != null;
    return AlertDialog(
      title: const Text('从 ModelSurge Proxy 导入'),
      content: SizedBox(
        width: 620,
        height: 570,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            TextField(
              key: const ValueKey('egress-import-address'),
              controller: _address,
              enabled: !_loading,
              decoration: const InputDecoration(
                labelText: 'Proxy 地址',
                hintText: 'http://model-surge-proxy:12345',
                border: OutlineInputBorder(),
              ),
            ),
            const SizedBox(height: 12),
            TextField(
              key: const ValueKey('egress-import-key'),
              controller: _key,
              enabled: !_loading,
              obscureText: true,
              decoration: const InputDecoration(
                labelText: 'Proxy 管理密钥',
                border: OutlineInputBorder(),
              ),
            ),
            const SizedBox(height: 12),
            Align(
              alignment: Alignment.centerLeft,
              child: BusyButton(
                key: const ValueKey('egress-import-load'),
                busy: _loading,
                onPressed: _load,
                child: const Text('读取出口'),
              ),
            ),
            if (_error != null) ...[
              const SizedBox(height: 12),
              Text(
                describeError(_error!),
                key: const ValueKey('egress-import-error'),
                style: TextStyle(color: t.danger, fontSize: 12.5),
              ),
            ],
            const SizedBox(height: 16),
            Expanded(
              child: _loading
                  ? const Center(child: CircularProgressIndicator())
                  : _egresses.isEmpty
                  ? Center(
                      child: Text(
                        _error == null ? '读取后选择要导入的出口' : '未能读取出口',
                        style: TextStyle(color: t.faint),
                      ),
                    )
                  : RadioGroup<String>(
                      groupValue: _selectedID,
                      onChanged: (value) =>
                          setState(() => _selectedID = value),
                      child: ListView.separated(
                      itemCount: _egresses.length,
                      separatorBuilder: (_, _) => const Divider(height: 1),
                      itemBuilder: (context, index) {
                        final egress = _egresses[index];
                        final subtitle = [
                          if (egress.subscriptionName.isNotEmpty)
                            egress.subscriptionName,
                          if (egress.nodeName.isNotEmpty) egress.nodeName,
                          if (egress.status.isNotEmpty) egress.status,
                        ].join(' · ');
                        return ListTile(
                          key: ValueKey('egress-import-option-${egress.id}'),
                          selected: egress.id == _selectedID,
                          leading: Radio<String>(value: egress.id),
                          title: Text(
                            egress.name,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          subtitle: subtitle.isEmpty ? null : Text(subtitle),
                          onTap: () =>
                              setState(() => _selectedID = egress.id),
                        );
                      },
                      ),
                    ),
            ),
            const SizedBox(height: 12),
            StyledDropdownFormField(
              key: const ValueKey('egress-import-scheme'),
              value: _scheme,
              options: const ['http', 'socks5h'],
              labelOf: (value) => value == 'http' ? 'HTTP' : 'SOCKS5H',
              decoration: const InputDecoration(
                labelText: '导入协议',
                border: OutlineInputBorder(),
              ),
              onChanged: (value) {
                if (value != null) setState(() => _scheme = value);
              },
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: _loading ? null : () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(
          key: const ValueKey('egress-import-confirm'),
          onPressed: canImport ? _confirm : null,
          child: const Text('回填表单'),
        ),
      ],
    );
  }
}
