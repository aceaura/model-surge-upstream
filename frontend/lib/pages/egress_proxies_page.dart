import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/confirm_dialog.dart';
import '../ui/feedback.dart';
import '../ui/hover_card.dart';
import '../ui/page_header.dart';
import '../ui/top_toast.dart';
import 'egress_proxy_form.dart';

class EgressProxiesPage extends StatefulWidget {
  const EgressProxiesPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.onOpenSubscriptions,
    this.active = false,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final VoidCallback? onOpenSubscriptions;
  final bool active;

  @override
  State<EgressProxiesPage> createState() => _EgressProxiesPageState();
}

class _EgressProxiesPageState extends State<EgressProxiesPage> {
  late Future<(List<ProxyProfile>, List<ProxySubscription>)> _future = _load();
  (List<ProxyProfile>, List<ProxySubscription>)? _lastData;
  final _testing = <String>{};
  EgressProxyForm? _form;

  @override
  void didUpdateWidget(EgressProxiesPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) _reload();
  }

  Future<(List<ProxyProfile>, List<ProxySubscription>)> _load() async {
    final proxies = await widget.client.listEgressProxies();
    final subscriptions = await widget.client.listEgressSubscriptions();
    return (proxies, subscriptions);
  }

  void _reload() {
    if (!mounted) return;
    setState(() {
      _future = _load();
    });
  }

  void _closeForm(bool saved) {
    setState(() => _form = null);
    if (saved) _reload();
  }

  void _addFixed() {
    final subscriptions = _lastData?.$2 ?? const <ProxySubscription>[];
    setState(
      () => _form = EgressProxyForm(
        client: widget.client,
        subscriptions: subscriptions,
        onDone: _closeForm,
      ),
    );
  }

  Future<void> _addFromSubscription() async {
    final subscriptions = _lastData?.$2 ?? const <ProxySubscription>[];
    if (subscriptions.isEmpty) {
      final go = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('先添加代理订阅'),
          content: const Text('从订阅添加代理前，需要先在“代理订阅”页添加并解析一个订阅。'),
          actions: [
            TextButton(
              onPressed: () => Navigator.of(context).pop(false),
              child: const Text('取消'),
            ),
            FilledButton(
              onPressed: () => Navigator.of(context).pop(true),
              child: const Text('前往代理订阅'),
            ),
          ],
        ),
      );
      if (go == true && mounted) widget.onOpenSubscriptions?.call();
      return;
    }
    setState(
      () => _form = EgressProxyForm(
        client: widget.client,
        subscriptions: subscriptions,
        kind: 'subscription',
        initialSubscriptionId: subscriptions.length == 1
            ? subscriptions.single.id
            : '',
        onDone: _closeForm,
      ),
    );
  }

  void _edit(ProxyProfile profile) {
    final subscriptions = _lastData?.$2 ?? const <ProxySubscription>[];
    setState(
      () => _form = EgressProxyForm(
        client: widget.client,
        subscriptions: subscriptions,
        editing: profile,
        onDone: _closeForm,
      ),
    );
  }

  Future<void> _test(ProxyProfile profile) async {
    setState(() => _testing.add(profile.id));
    try {
      final result = await widget.client.testEgressProxy(profile.id);
      if (!mounted) return;
      TopToast.show(
        context,
        result.ok
            ? '${profile.name} 连接成功 · ${result.latencyMs} ms'
            : '${profile.name} 测试失败：${result.error}',
        error: !result.ok,
      );
      _reload();
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _testing.remove(profile.id));
    }
  }

  Future<void> _delete(ProxyProfile profile) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (_) => ConfirmDialog(
        title: '删除出口代理 ${profile.name}？',
        message: profile.accountCount == 0
            ? '删除后不可恢复。'
            : '当前有 ${profile.accountCount} 个账号引用；若仍被引用，服务端会拒绝删除。',
      ),
    );
    if (confirmed != true) return;
    try {
      await widget.client.deleteEgressProxy(profile.id);
      if (!mounted) return;
      TopToast.show(context, '已删除出口代理 ${profile.name}');
      _reload();
    } on InUseException catch (e) {
      if (!mounted) return;
      await _showInUse('无法删除 ${profile.name}', e);
    } catch (e) {
      if (mounted) showError(context, e);
    }
  }

  Future<void> _showInUse(String title, InUseException error) {
    return showDialog<void>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(title),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(error.message),
            const SizedBox(height: 12),
            const Text('引用账号：', style: TextStyle(fontWeight: FontWeight.w600)),
            for (final ref in error.refs) Text('• $ref'),
          ],
        ),
        actions: [
          FilledButton(
            onPressed: () => Navigator.of(context).pop(),
            child: const Text('知道了'),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final form = _form;
    if (form != null) return form;
    return FutureBuilder<(List<ProxyProfile>, List<ProxySubscription>)>(
      future: _future,
      builder: (context, snapshot) {
        if (snapshot.connectionState == ConnectionState.done &&
            !snapshot.hasError &&
            snapshot.data != null) {
          _lastData = snapshot.data;
        }
        if (snapshot.hasError) {
          return ErrorPanel(
            error: snapshot.error!,
            onRetry: _reload,
            onOpenSettings: widget.onOpenSettings,
          );
        }
        final data = _lastData;
        if (data == null) {
          return const Center(child: CircularProgressIndicator());
        }
        final (profiles, _) = data;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            PageHeader(
              title: '出口代理',
              count: profiles.length,
              trailing: [
                OutlinedButton.icon(
                  key: const ValueKey('egress-add-subscription'),
                  onPressed: _addFromSubscription,
                  icon: const Icon(Icons.cloud_outlined, size: 16),
                  label: const Text('从订阅添加'),
                ),
                const SizedBox(width: 8),
                FilledButton.icon(
                  key: const ValueKey('egress-add-fixed'),
                  onPressed: _addFixed,
                  icon: const Icon(Icons.add, size: 16),
                  label: const Text('添加手动代理'),
                ),
              ],
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(24, 0, 24, 16),
              child: Text(
                '为每个上游账号选择独立出口；出口失效时明确报错，不会自动直连',
                style: TextStyle(fontSize: 12.5, color: context.tokens.faint),
              ),
            ),
            Expanded(
              child: profiles.isEmpty
                  ? _empty()
                  : ListView.separated(
                      padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                      itemCount: profiles.length,
                      separatorBuilder: (_, _) => const SizedBox(height: 12),
                      itemBuilder: (context, index) => _card(profiles[index]),
                    ),
            ),
          ],
        );
      },
    );
  }

  Widget _empty() {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.alt_route_outlined, size: 38, color: context.tokens.faint),
          const SizedBox(height: 12),
          Text(
            '还没有命名代理。可手工登记固定代理，或从订阅挑选节点。',
            style: TextStyle(color: context.tokens.faint),
          ),
          const SizedBox(height: 18),
          Wrap(
            spacing: 10,
            runSpacing: 10,
            children: [
              OutlinedButton.icon(
                onPressed: _addFromSubscription,
                icon: const Icon(Icons.cloud_outlined, size: 16),
                label: const Text('从订阅添加'),
              ),
              FilledButton.icon(
                onPressed: _addFixed,
                icon: const Icon(Icons.add, size: 16),
                label: const Text('添加手动代理'),
              ),
            ],
          ),
        ],
      ),
    );
  }

  Widget _card(ProxyProfile profile) {
    final t = context.tokens;
    return HoverCard(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        child: Row(
          children: [
            Container(
              width: 36,
              height: 36,
              decoration: BoxDecoration(
                color: profile.isFixed ? t.bg : t.violet.withValues(alpha: .10),
                borderRadius: BorderRadius.circular(10),
              ),
              child: Icon(
                profile.isFixed ? Icons.alt_route_outlined : Icons.cloud_outlined,
                size: 19,
                color: profile.isFixed ? t.dim : t.violet,
              ),
            ),
            const SizedBox(width: 13),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Flexible(
                        child: Tooltip(
                          message: profile.name,
                          child: Text(
                            profile.name,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontSize: 15,
                              fontWeight: FontWeight.w600,
                              color: t.ink,
                            ),
                          ),
                        ),
                      ),
                      const SizedBox(width: 8),
                      _kindChip(profile),
                    ],
                  ),
                  const SizedBox(height: 5),
                  Text(
                    profile.summary,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.faint),
                  ),
                  const SizedBox(height: 5),
                  Text(
                    '引用账号 ${profile.accountCount} 个',
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                ],
              ),
            ),
            const SizedBox(width: 12),
            _status(profile),
            const SizedBox(width: 10),
            BusyButton(
              key: ValueKey('egress-test-${profile.id}'),
              busy: _testing.contains(profile.id),
              onPressed: () => _test(profile),
              style: FilledButton.styleFrom(
                padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
              ),
              child: const Text('测试'),
            ),
            IconButton(
              key: ValueKey('egress-edit-${profile.id}'),
              tooltip: '编辑',
              onPressed: () => _edit(profile),
              icon: Icon(Icons.edit_outlined, size: 18, color: t.faint),
            ),
            IconButton(
              key: ValueKey('egress-delete-${profile.id}'),
              tooltip: '删除',
              onPressed: () => _delete(profile),
              icon: Icon(Icons.delete_outline, size: 18, color: t.faint),
            ),
          ],
        ),
      ),
    );
  }

  Widget _kindChip(ProxyProfile profile) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
      decoration: BoxDecoration(
        color: profile.isFixed ? t.bg : t.violet.withValues(alpha: .10),
        borderRadius: BorderRadius.circular(7),
        border: profile.isFixed ? Border.all(color: t.border) : null,
      ),
      child: Text(
        profile.isFixed ? '固定代理' : '订阅节点',
        style: TextStyle(
          fontSize: 11,
          color: profile.isFixed ? t.dim : t.violet,
          fontWeight: FontWeight.w500,
        ),
      ),
    );
  }

  Widget _status(ProxyProfile profile) {
    final t = context.tokens;
    final lastTest = profile.lastTest;
    late final String label;
    late final Color color;
    if (profile.status == 'node_missing') {
      label = '节点失效';
      color = t.danger;
    } else if (profile.status == 'core_unavailable') {
      label = '核心不可用';
      color = t.danger;
    } else if (profile.status == 'subscription_missing') {
      label = '订阅不存在';
      color = t.danger;
    } else if (profile.status == 'test_failed' || lastTest?.ok == false) {
      label = '测试失败';
      color = t.warnInk;
    } else if (lastTest?.ok == true) {
      label = '${lastTest!.latencyMs} ms';
      color = t.success;
    } else if (profile.status == 'ready') {
      label = '就绪';
      color = t.success;
    } else {
      label = '未测试';
      color = t.faint;
    }
    return Container(
      constraints: const BoxConstraints(minWidth: 66),
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
      decoration: BoxDecoration(
        color: color.withValues(alpha: .09),
        borderRadius: BorderRadius.circular(7),
      ),
      child: Text(
        label,
        key: ValueKey('egress-status-${profile.id}'),
        textAlign: TextAlign.center,
        style: TextStyle(fontSize: 11.5, color: color),
      ),
    );
  }
}
