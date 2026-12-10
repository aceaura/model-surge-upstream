import 'dart:async';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/top_toast.dart';

class EgressNodesPage extends StatefulWidget {
  const EgressNodesPage({
    super.key,
    required this.client,
    required this.subscription,
    required this.onBack,
  });

  final ApiClient client;
  final ProxySubscription subscription;
  final VoidCallback onBack;

  @override
  State<EgressNodesPage> createState() => _EgressNodesPageState();
}

class _EgressNodesPageState extends State<EgressNodesPage> {
  static const _rowHeight = 58.0;
  final _search = TextEditingController();
  Timer? _debounce;
  late ProxySubscription _subscription = widget.subscription;
  List<SubscriptionNode> _nodes = const [];
  final _types = <String>{};
  String _type = '';
  Object? _error;
  bool _loading = true;
  bool _refreshing = false;
  int _searchGeneration = 0;
  int _delayGeneration = 0;
  final _delaying = <String>{};

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(EgressNodesPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.subscription.id != widget.subscription.id) {
      _subscription = widget.subscription;
      _search.clear();
      _type = '';
      _types.clear();
      _load();
    }
  }

  @override
  void dispose() {
    _debounce?.cancel();
    ++_searchGeneration;
    ++_delayGeneration;
    _search.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final generation = ++_searchGeneration;
    ++_delayGeneration;
    final query = _search.text.trim();
    final type = _type;
    setState(() {
      _loading = true;
      _error = null;
      _delaying.clear();
    });
    try {
      final nodes = await widget.client.listEgressNodes(
        _subscription.id,
        q: query,
        type: type,
      );
      if (!mounted || generation != _searchGeneration) return;
      setState(() {
        _nodes = nodes;
        _types.addAll(nodes.map((node) => node.type).where((type) => type.isNotEmpty));
        _loading = false;
      });
    } catch (e) {
      if (!mounted || generation != _searchGeneration) return;
      if (_nodes.isNotEmpty) {
        setState(() => _loading = false);
        showError(context, e);
      } else {
        setState(() {
          _error = e;
          _loading = false;
        });
      }
    }
  }

  void _onSearch(String _) {
    _debounce?.cancel();
    _debounce = Timer(const Duration(milliseconds: 300), _load);
  }

  Future<void> _refresh() async {
    if (_refreshing) return;
    setState(() => _refreshing = true);
    try {
      final saved = await widget.client.refreshEgressSubscription(_subscription.id);
      if (!mounted) return;
      setState(() => _subscription = saved);
      TopToast.show(context, '订阅已更新 · ${saved.nodeCount} 个节点');
      await _load();
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _refreshing = false);
    }
  }

  Future<void> _delay(List<String> names) async {
    if (names.isEmpty) return;
    final generation = ++_delayGeneration;
    setState(() {
      _delaying
        ..clear()
        ..addAll(names);
    });
    try {
      final results = await widget.client.delayEgressNodes(_subscription.id, names);
      if (!mounted || generation != _delayGeneration) return;
      setState(() {
        _nodes = [
          for (final node in _nodes)
            if (results[node.name] case final result?)
              node.copyWith(
                latencyMs: result.latencyMs,
                clearLatency: result.latencyMs == null,
                timedOut: result.timedOut,
                error: result.error,
              )
            else
              node,
        ];
      });
    } catch (e) {
      if (mounted && generation == _delayGeneration) showError(context, e);
    } finally {
      if (mounted && generation == _delayGeneration) {
        setState(() => _delaying.removeAll(names));
      }
    }
  }

  Future<void> _addNode(SubscriptionNode node) async {
    final saved = await showDialog<ProxyProfile>(
      context: context,
      barrierDismissible: false,
      builder: (_) => _AddNodeDialog(
        client: widget.client,
        subscription: _subscription,
        node: node,
      ),
    );
    if (saved == null || !mounted) return;
    setState(() {
      _nodes = [
        for (final current in _nodes)
          if (current.name == node.name)
            current.copyWith(
              added: true,
              addedProfileId: saved.id,
              addedProfileName: saved.name,
            )
          else
            current,
      ];
    });
    TopToast.show(context, '已添加出口代理 ${saved.name}');
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        PageHeader(
          crumb: '代理订阅',
          onCrumbTap: widget.onBack,
          title: _subscription.name,
          count: _loading ? null : _nodes.length,
          trailing: [
            SizedBox(
              width: 250,
              child: TextField(
                key: const ValueKey('egress-nodes-search'),
                controller: _search,
                onChanged: _onSearch,
                decoration: const InputDecoration(
                  border: OutlineInputBorder(),
                  prefixIcon: Icon(Icons.search, size: 18),
                  hintText: '搜索节点名称',
                ),
              ),
            ),
            const SizedBox(width: 8),
            BusyButton(
              key: const ValueKey('egress-nodes-refresh'),
              busy: _refreshing,
              onPressed: _refresh,
              child: const Text('立即更新'),
            ),
          ],
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
          child: Row(
            children: [
              StyledDropdown(
                key: const ValueKey('egress-nodes-type'),
                value: _type,
                options: ['', ..._types],
                fitContent: true,
                labelOf: (type) => type.isEmpty ? '全部协议' : type,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                onChanged: (value) {
                  if (value == null) return;
                  setState(() => _type = value);
                  _load();
                },
              ),
              const Spacer(),
              BusyButton(
                key: const ValueKey('egress-nodes-delay-visible'),
                busy: _delaying.isNotEmpty,
                onPressed: () => _delay(_nodes.map((node) => node.name).toList()),
                style: FilledButton.styleFrom(
                  backgroundColor: t.primarySoft,
                  foregroundColor: t.primaryInk,
                ),
                child: const Text('测速可见节点'),
              ),
            ],
          ),
        ),
        _tableHeader(),
        Expanded(child: _body()),
      ],
    );
  }

  Widget _tableHeader() {
    final t = context.tokens;
    final style = TextStyle(
      fontSize: 12,
      fontWeight: FontWeight.w600,
      color: t.faint,
    );
    return Container(
      height: 38,
      margin: const EdgeInsets.symmetric(horizontal: 24),
      padding: const EdgeInsets.symmetric(horizontal: 14),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: const BorderRadius.vertical(top: Radius.circular(10)),
      ),
      child: Row(
        children: [
          Expanded(flex: 5, child: Text('名称', style: style)),
          Expanded(flex: 2, child: Text('类型', style: style)),
          Expanded(flex: 2, child: Text('延迟', style: style)),
          SizedBox(width: 210, child: Text('操作', style: style)),
        ],
      ),
    );
  }

  Widget _body() {
    if (_loading && _nodes.isEmpty) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_error != null && _nodes.isEmpty) {
      return ErrorPanel(error: _error!, onRetry: _load);
    }
    if (_nodes.isEmpty) {
      return Center(
        child: Text('没有匹配的节点', style: TextStyle(color: context.tokens.faint)),
      );
    }
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
      child: Container(
        decoration: BoxDecoration(
          border: Border(
            left: BorderSide(color: context.tokens.border),
            right: BorderSide(color: context.tokens.border),
            bottom: BorderSide(color: context.tokens.border),
          ),
          borderRadius: const BorderRadius.vertical(bottom: Radius.circular(10)),
        ),
        clipBehavior: Clip.antiAlias,
        child: ListView.builder(
          key: const ValueKey('egress-nodes-list'),
          itemExtent: _rowHeight,
          itemCount: _nodes.length,
          itemBuilder: (context, index) => _row(_nodes[index], index),
        ),
      ),
    );
  }

  Widget _row(SubscriptionNode node, int index) {
    final t = context.tokens;
    final latency = node.timedOut
        ? '超时'
        : node.latencyMs != null
        ? '${node.latencyMs} ms'
        : node.error.isNotEmpty
        ? '失败'
        : '未测速';
    final latencyColor = node.timedOut || node.error.isNotEmpty
        ? t.warnInk
        : node.latencyMs != null
        ? t.success
        : t.faint;
    return Container(
      key: ValueKey('egress-node-row-${node.name}'),
      padding: const EdgeInsets.symmetric(horizontal: 14),
      decoration: BoxDecoration(
        color: index.isEven ? Colors.transparent : t.bg.withValues(alpha: .45),
        border: Border(bottom: BorderSide(color: t.border)),
      ),
      child: Row(
        children: [
          Expanded(
            flex: 5,
            child: Tooltip(
              message: node.name,
              child: Text(
                node.name,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 13, color: t.ink),
              ),
            ),
          ),
          Expanded(
            flex: 2,
            child: Text(
              node.type,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: t.violet),
            ),
          ),
          Expanded(
            flex: 2,
            child: _delaying.contains(node.name)
                ? const SizedBox(
                    width: 16,
                    height: 16,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : Text(
                    latency,
                    style: TextStyle(fontSize: 12, color: latencyColor),
                  ),
          ),
          SizedBox(
            width: 210,
            child: Row(
              children: [
                TextButton(
                  key: ValueKey('egress-node-delay-${node.name}'),
                  onPressed: _delaying.contains(node.name)
                      ? null
                      : () => _delay([node.name]),
                  child: Text(node.timedOut ? '重试' : '测速'),
                ),
                const SizedBox(width: 4),
                if (node.added)
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
                    decoration: BoxDecoration(
                      color: t.successSoft,
                      borderRadius: BorderRadius.circular(7),
                    ),
                    child: Tooltip(
                      message: node.addedProfileName,
                      child: Text(
                        '已添加',
                        style: TextStyle(fontSize: 11.5, color: t.success),
                      ),
                    ),
                  )
                else
                  TextButton(
                    key: ValueKey('egress-node-add-${node.name}'),
                    onPressed: () => _addNode(node),
                    child: const Text('添加为代理'),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _AddNodeDialog extends StatefulWidget {
  const _AddNodeDialog({
    required this.client,
    required this.subscription,
    required this.node,
  });

  final ApiClient client;
  final ProxySubscription subscription;
  final SubscriptionNode node;

  @override
  State<_AddNodeDialog> createState() => _AddNodeDialogState();
}

class _AddNodeDialogState extends State<_AddNodeDialog> {
  late final TextEditingController _name = TextEditingController(
    text: widget.node.name,
  );
  bool _busy = false;
  String? _error;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    final name = _name.text.trim();
    if (name.isEmpty) {
      setState(() => _error = '名称不能为空');
      return;
    }
    if (name.length > 64) {
      setState(() => _error = '名称不能超过 64 个字符');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final saved = await widget.client.createEgressProxy(
        kind: 'subscription',
        name: name,
        subscriptionId: widget.subscription.id,
        nodeName: widget.node.name,
      );
      if (mounted) Navigator.of(context).pop(saved);
    } catch (e) {
      if (mounted) setState(() => _error = describeError(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('添加为出口代理'),
      content: SizedBox(
        width: 440,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('节点：${widget.node.name}', maxLines: 1, overflow: TextOverflow.ellipsis),
            const SizedBox(height: 16),
            TextField(
              key: const ValueKey('egress-node-proxy-name'),
              controller: _name,
              autofocus: true,
              enabled: !_busy,
              maxLength: 64,
              decoration: const InputDecoration(
                labelText: '代理名称',
                border: OutlineInputBorder(),
              ),
              onSubmitted: (_) => _busy ? null : _save(),
            ),
            if (_error != null) ...[
              const SizedBox(height: 8),
              SelectableText(
                _error!,
                style: TextStyle(fontSize: 12.5, color: context.tokens.danger),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: _busy ? null : () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        BusyButton(busy: _busy, onPressed: _save, child: const Text('创建')),
      ],
    );
  }
}
