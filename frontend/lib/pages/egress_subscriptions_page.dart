import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/confirm_dialog.dart';
import '../ui/feedback.dart';
import '../ui/hover_card.dart';
import '../ui/page_header.dart';
import '../ui/top_toast.dart';
import 'egress_nodes_page.dart';
import 'egress_subscription_form.dart';

class EgressSubscriptionsPage extends StatefulWidget {
  const EgressSubscriptionsPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = false,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;

  @override
  State<EgressSubscriptionsPage> createState() =>
      _EgressSubscriptionsPageState();
}

class _EgressSubscriptionsPageState extends State<EgressSubscriptionsPage> {
  late Future<(EgressStatus, List<ProxySubscription>)> _future = _load();
  (EgressStatus, List<ProxySubscription>)? _lastData;
  final _refreshing = <String>{};
  EgressSubscriptionForm? _form;
  ProxySubscription? _nodesFor;

  @override
  void didUpdateWidget(EgressSubscriptionsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) _reload();
  }

  Future<(EgressStatus, List<ProxySubscription>)> _load() async {
    final status = await widget.client.getEgressStatus();
    final subscriptions = await widget.client.listEgressSubscriptions();
    return (status, subscriptions);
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

  void _add() {
    setState(
      () => _form = EgressSubscriptionForm(
        client: widget.client,
        onDone: _closeForm,
      ),
    );
  }

  void _edit(ProxySubscription subscription) {
    setState(
      () => _form = EgressSubscriptionForm(
        client: widget.client,
        editing: subscription,
        onDone: _closeForm,
      ),
    );
  }

  Future<void> _refresh(ProxySubscription subscription) async {
    setState(() => _refreshing.add(subscription.id));
    try {
      final saved = await widget.client.refreshEgressSubscription(
        subscription.id,
      );
      if (!mounted) return;
      TopToast.show(context, '${subscription.name} 已更新 · ${saved.nodeCount} 个节点');
      _reload();
    } catch (e) {
      if (mounted) {
        showError(context, e);
        _reload();
      }
    } finally {
      if (mounted) setState(() => _refreshing.remove(subscription.id));
    }
  }

  Future<void> _delete(ProxySubscription subscription) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (_) => ConfirmDialog(
        title: '删除代理订阅 ${subscription.name}？',
        message: '仍被订阅代理引用的订阅不能删除；删除后不可恢复。',
      ),
    );
    if (confirmed != true) return;
    try {
      await widget.client.deleteEgressSubscription(subscription.id);
      if (!mounted) return;
      TopToast.show(context, '已删除代理订阅 ${subscription.name}');
      _reload();
    } on InUseException catch (e) {
      if (!mounted) return;
      await showDialog<void>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text('无法删除 ${subscription.name}'),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(e.message),
              const SizedBox(height: 12),
              const Text('引用代理：', style: TextStyle(fontWeight: FontWeight.w600)),
              for (final ref in e.refs) Text('• $ref'),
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
    } catch (e) {
      if (mounted) showError(context, e);
    }
  }

  @override
  Widget build(BuildContext context) {
    final nodesFor = _nodesFor;
    if (nodesFor != null) {
      return EgressNodesPage(
        client: widget.client,
        subscription: nodesFor,
        onBack: () {
          setState(() => _nodesFor = null);
          _reload();
        },
      );
    }
    final form = _form;
    if (form != null) return form;
    return FutureBuilder<(EgressStatus, List<ProxySubscription>)>(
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
        final (status, subscriptions) = data;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            PageHeader(
              title: '代理订阅',
              count: subscriptions.length,
              trailing: [
                FilledButton.icon(
                  key: const ValueKey('egress-subscription-add'),
                  onPressed: _add,
                  icon: const Icon(Icons.add, size: 16),
                  label: const Text('添加订阅'),
                ),
              ],
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
              child: _CoreStatusCard(status: status),
            ),
            Expanded(
              child: subscriptions.isEmpty
                  ? Center(
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            '还没有代理订阅。添加后即可浏览节点并保存为出口代理。',
                            style: TextStyle(color: context.tokens.faint),
                          ),
                          const SizedBox(height: 16),
                          FilledButton.icon(
                            onPressed: _add,
                            icon: const Icon(Icons.add, size: 16),
                            label: const Text('添加订阅'),
                          ),
                        ],
                      ),
                    )
                  : ListView.separated(
                      padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                      itemCount: subscriptions.length,
                      separatorBuilder: (_, _) => const SizedBox(height: 12),
                      itemBuilder: (context, index) =>
                          _subscriptionCard(subscriptions[index]),
                    ),
            ),
          ],
        );
      },
    );
  }

  Widget _subscriptionCard(ProxySubscription subscription) {
    final t = context.tokens;
    return HoverCard(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Container(
                  width: 36,
                  height: 36,
                  decoration: BoxDecoration(
                    color: t.violet.withValues(alpha: .10),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Icon(Icons.cloud_sync_outlined, size: 19, color: t.violet),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Tooltip(
                    message: subscription.name,
                    child: Text(
                      subscription.name,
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
                BusyButton(
                  key: ValueKey('egress-subscription-refresh-${subscription.id}'),
                  busy: _refreshing.contains(subscription.id),
                  onPressed: () => _refresh(subscription),
                  style: FilledButton.styleFrom(
                    padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
                  ),
                  child: const Text('更新'),
                ),
                const SizedBox(width: 4),
                OutlinedButton(
                  key: ValueKey('egress-subscription-nodes-${subscription.id}'),
                  onPressed: () => setState(() => _nodesFor = subscription),
                  child: const Text('节点'),
                ),
                IconButton(
                  key: ValueKey('egress-subscription-edit-${subscription.id}'),
                  tooltip: '编辑',
                  onPressed: () => _edit(subscription),
                  icon: Icon(Icons.edit_outlined, size: 18, color: t.faint),
                ),
                IconButton(
                  key: ValueKey('egress-subscription-delete-${subscription.id}'),
                  tooltip: '删除',
                  onPressed: () => _delete(subscription),
                  icon: Icon(Icons.delete_outline, size: 18, color: t.faint),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 20,
              runSpacing: 6,
              children: [
                Text('节点 ${subscription.nodeCount} 个', style: TextStyle(color: t.dim)),
                Text(
                  '最近更新 ${_formatTime(subscription.updatedOkAt)}',
                  style: TextStyle(color: t.dim),
                ),
                Text(
                  subscription.autoUpdate
                      ? '自动更新 · 每 ${subscription.intervalMinutes} 分钟'
                      : '自动更新已关闭 · 间隔 ${subscription.intervalMinutes} 分钟',
                  style: TextStyle(color: t.dim),
                ),
              ],
            ),
            const SizedBox(height: 8),
            Text(
              '订阅 URL  ************${subscription.urlHost.isEmpty ? '' : '  ·  ${subscription.urlHost}'}',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
            if (subscription.lastError.isNotEmpty) ...[
              const SizedBox(height: 10),
              Container(
                key: ValueKey('egress-subscription-last-error-${subscription.id}'),
                width: double.infinity,
                padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
                decoration: BoxDecoration(
                  color: t.warnSoft,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  '${subscription.lastError}\n保留上次节点',
                  style: TextStyle(fontSize: 12, color: t.warnInk, height: 1.5),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }

  static String _formatTime(DateTime? value) {
    if (value == null) return '尚未更新';
    final local = value.toLocal();
    String two(int n) => n.toString().padLeft(2, '0');
    return '${local.year}-${two(local.month)}-${two(local.day)} '
        '${two(local.hour)}:${two(local.minute)}';
  }
}

class _CoreStatusCard extends StatelessWidget {
  const _CoreStatusCard({required this.status});

  final EgressStatus status;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (label, color) = switch (status.state) {
      'ready' => ('就绪', t.success),
      'starting' => ('启动中', t.warn),
      'error' => ('错误', t.danger),
      _ => ('未启用', t.faint),
    };
    return HoverCard(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 13),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Container(
              width: 9,
              height: 9,
              margin: const EdgeInsets.only(top: 5),
              decoration: BoxDecoration(color: color, shape: BoxShape.circle),
            ),
            const SizedBox(width: 11),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Text(
                        'Mihomo 核心 · $label',
                        key: const ValueKey('egress-core-status'),
                        style: TextStyle(
                          fontSize: 13.5,
                          fontWeight: FontWeight.w600,
                          color: color,
                        ),
                      ),
                      if (status.version.isNotEmpty) ...[
                        const SizedBox(width: 10),
                        Text(
                          status.version,
                          style: TextStyle(fontSize: 12, color: t.faint),
                        ),
                      ],
                    ],
                  ),
                  const SizedBox(height: 4),
                  Text(
                    '仅本应用使用 · 未修改系统代理',
                    style: TextStyle(fontSize: 12, color: t.faint),
                  ),
                  if (status.state == 'disabled')
                    Text(
                      '添加订阅后自动启动',
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  if (status.state == 'error' && status.lastError.isNotEmpty)
                    Padding(
                      padding: const EdgeInsets.only(top: 5),
                      child: Text(
                        status.lastError,
                        style: TextStyle(fontSize: 12, color: t.danger),
                      ),
                    ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
