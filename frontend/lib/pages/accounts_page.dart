import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/confirm_dialog.dart';
import '../ui/feedback.dart';
import '../ui/hover_card.dart';
import '../ui/page_header.dart';
import '../ui/provider_avatar.dart';
import '../ui/provider_tag.dart';
import '../ui/quota_inline.dart';
import '../ui/summary_band.dart';
import '../ui/top_toast.dart';
import 'account_form.dart';

class AccountsPage extends StatefulWidget {
  const AccountsPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    required this.onOpenModels,
    this.active = false,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;

  /// 是否正处于前台(由主壳按当前导航传入)。页在 IndexedStack 里常驻,
  /// 别处的改动(改额度脚本/删模型等)不会触发本页重建,重新激活时刷新。
  final bool active;

  /// 点「模型」时通知主壳跳到模型总览页,并以该账号名作为搜索词过滤。
  final void Function(Account account) onOpenModels;

  @override
  State<AccountsPage> createState() => _AccountsPageState();
}

class _AccountsPageState extends State<AccountsPage> {
  late Future<(List<Account>, List<ProviderSpec>)> _future = _load();
  final _toggling = <String>{};
  final _testing = <String>{};
  String _query = '';
  bool _hideDisabled = false;

  /// 拖拽排序的用户序(全量账号名)。非空时乐观覆盖服务器返回顺序,
  /// 后台落库失败即清掉回落服务器序;按名合并,服务器侧新增账号随其
  /// 原序追加在尾。
  List<String>? _order;

  /// 最近一次成功加载的数据。重拉(_reload)期间继续渲染它,否则
  /// FutureBuilder 回到等待态,整页列表被 loading 替换闪一下。
  (List<Account>, List<ProviderSpec>)? _lastData;

  /// 落库成功后待释放的 _order 快照:重拉带回新数据(服务器序已是手动序)
  /// 时才清 _order,顺序不跳;期间被更新的拖拽改写则不动(见 _persistOrder)。
  List<String>? _releaseOrderOnData;

  /// 非空时页内内联显示整页表单(替代列表),侧边栏保持可见。
  AccountForm? _form;

  @override
  void didUpdateWidget(AccountsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 重新激活(false→true)时刷新:别处的改动(改额度脚本/API 灌数据等)
    // 不会触发常驻页重建,不刷新会看不到后配的额度脚本与新账号。
    if (!oldWidget.active && widget.active) _reload();
  }

  Future<(List<Account>, List<ProviderSpec>)> _load() async {
    final accounts = await widget.client.listAccounts();
    final providers = await widget.client.listProviders();
    return (accounts, providers);
  }

  // 块体而非 => 箭头:setState 断言回调不得返回 Future,箭头写法会把
  // 赋值表达式的 Future 带回去,debug 下每次 _reload 都触发断言。
  void _reload() => setState(() {
        _future = _load();
      });

  /// 手动序与服务器列表的合并:_order 里仍在的账号按拖拽序排前,
  /// 其余(新增等)按服务器序追加。_order 为空即原样。
  List<Account> _ordered(List<Account> accounts) {
    final order = _order;
    if (order == null) return accounts;
    final remaining = <String, Account>{for (final a in accounts) a.name: a};
    final out = <Account>[];
    for (final n in order) {
      final a = remaining.remove(n);
      if (a != null) out.add(a);
    }
    for (final a in accounts) {
      if (remaining.containsKey(a.name)) out.add(a);
    }
    return out;
  }

  /// 拖拽落点:先乐观换序渲染,再后台落库;失败提示并回落服务器序。
  /// onReorderItem 的 newIndex 已是移除旧项后的修正值,直接插入。
  void _onReorder(List<Account> shown, int oldIndex, int newIndex) {
    final names = shown.map((a) => a.name).toList();
    final moved = names.removeAt(oldIndex);
    names.insert(newIndex, moved);
    setState(() => _order = names);
    _persistOrder(names);
  }

  Future<void> _persistOrder(List<String> names) async {
    try {
      await widget.client.reorderAccounts(names);
      if (!mounted) return;
      // 落库成功后服务器序已等于手动序,挂起释放标记后重拉:新数据到达
      // 才清 _order(见 build),既不闪 loading 也不跳序;不留着 _order,
      // 否则它会永久盖住外部(API/他端)后来的顺序变更——激活重拉也救不回。
      // 连拖时 _order 已被下一次拖拽改写,只对得上的那次才挂。
      if (_order != null && _sameNames(_order!, names)) {
        _releaseOrderOnData = names;
      }
      _reload();
    } catch (e) {
      if (!mounted) return;
      showError(context, e);
      setState(() => _order = null);
    }
  }

  bool _sameNames(List<String> a, List<String> b) {
    if (a.length != b.length) return false;
    for (var i = 0; i < a.length; i++) {
      if (a[i] != b[i]) return false;
    }
    return true;
  }

  /// 卡片尾部的小号操作按钮:18 图标 + 弱色,hover 才有底色反馈。
  Widget _action(
      IconData icon, String tooltip, VoidCallback onPressed, AppTokens t) {
    return IconButton(
      tooltip: tooltip,
      icon: Icon(icon, size: 18, color: t.faint),
      splashRadius: 18,
      visualDensity: VisualDensity.compact,
      onPressed: onPressed,
    );
  }

  /// 整页表单(CC Switch 式):页内内联替换列表,不再推根路由遮盖侧边栏。
  void _openForm(AccountForm form) => setState(() => _form = form);

  /// 表单收尾:关闭内联表单,已保存则重载列表。
  void _closeForm(bool saved) {
    setState(() => _form = null);
    if (saved) _reload();
  }

  void _create(List<ProviderSpec> providers) {
    _openForm(AccountForm(
      client: widget.client,
      providers: providers,
      onDone: _closeForm,
    ));
  }

  void _edit(Account account, List<ProviderSpec> providers) {
    _openForm(AccountForm(
      client: widget.client,
      providers: providers,
      onDone: _closeForm,
      editing: account,
    ));
  }

  /// 拷贝(CC Switch 式):以该账号配置预填新建整页表单,密钥需重填。
  void _copy(Account account, List<ProviderSpec> providers) {
    _openForm(AccountForm(
      client: widget.client,
      providers: providers,
      onDone: _closeForm,
      copyFrom: account,
    ));
  }

  Future<void> _toggle(Account account) async {
    setState(() => _toggling.add(account.name));
    try {
      final enabled = !account.enabled;
      var updateModels = false;
      final (_, modelCount) = await widget.client.getAccount(account.name);
      if (!mounted) return;
      if (modelCount > 0) {
        final action = enabled ? '打开' : '关闭';
        final choice = await showDialog<bool>(
          context: context,
          builder: (context) => ConfirmDialog(
            title: '$action账号 ${account.name}？',
            message: '该账号关联 $modelCount 个模型，是否同时$action全部模型？',
            confirmLabel: '同时$action',
            cancelLabel: '仅$action账号',
            severity: ConfirmSeverity.warning,
            showCloseButton: true,
          ),
        );
        // X、遮罩或 Esc 关闭 = 取消本次启停,账号保持原状。
        if (choice == null) return;
        updateModels = choice;
      }
      if (!mounted) return;
      await widget.client.updateAccount(
        name: account.name,
        enabled: enabled,
        updateModels: updateModels,
        proxyId: account.proxyId,
      );
      _reload();
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _toggling.remove(account.name));
    }
  }

  Future<void> _delete(Account account) async {
    int modelCount;
    try {
      (_, modelCount) = await widget.client.getAccount(account.name);
    } catch (e) {
      if (mounted) showError(context, e);
      return;
    }
    if (!mounted) return;

    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => ConfirmDialog(
        title: '删除账号 ${account.name}？',
        message: modelCount == 0
            ? '该账号下没有模型，删除后不可恢复。'
            : '该操作将级联删除其下全部 $modelCount 个模型，删除后不可恢复。',
        confirmLabel: '确认删除',
      ),
    );
    if (confirmed != true) return;

    try {
      final deleted = await widget.client.deleteAccount(account.name);
      Object? proxyCleanupError;
      if (account.proxyId.isNotEmpty) {
        try {
          await widget.client.deleteEgressProxy(account.proxyId);
        } on InUseException {
          // 其他账号仍在使用同一代理时保留。
        } catch (e) {
          proxyCleanupError = e;
        }
      }
      if (!mounted) return;
      if (proxyCleanupError != null) {
        TopToast.show(
          context,
          '账号已删除，但原代理配置清理失败：${describeError(proxyCleanupError)}',
          error: true,
        );
      } else {
        TopToast.show(
            context, '已删除账号 ${account.name}，级联删除 ${deleted.length} 个模型');
      }
      _reload();
    } catch (e) {
      if (mounted) showError(context, e);
    }
  }

  void _openModels(Account account) => widget.onOpenModels(account);

  /// 检测连通性:服务端用该账号下任一模型发模型级探针(带凭据、带原生
  /// 模型名),判据与模型页一致——非 2xx 判失败,回答「能不能用」而不只是
  /// 「能不能到」。结果用顶部提示框呈现,行内容不因此抖动。
  Future<void> _test(Account account) async {
    setState(() => _testing.add(account.name));
    try {
      final res = await widget.client.testAccount(account.name);
      if (!mounted) return;
      if (res.ok) {
        TopToast.show(context,
            '账号 ${account.name} 连通 · HTTP ${res.statusCode} · ${res.latencyMs} ms');
      } else {
        TopToast.show(context, '账号 ${account.name} 检测失败：${res.error}',
            error: true);
      }
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _testing.remove(account.name));
    }
  }

  @override
  Widget build(BuildContext context) {
    // 表单打开时整幅替换列表内容(侧边栏在主壳,不受影响)。
    final form = _form;
    if (form != null) return form;
    return FutureBuilder<(List<Account>, List<ProviderSpec>)>(
      future: _future,
      builder: (context, snapshot) {
        if (snapshot.connectionState == ConnectionState.done &&
            !snapshot.hasError &&
            snapshot.data != null) {
          _lastData = snapshot.data;
          // 落库后的重拉带回服务器序(=已落库的手动序),此刻放手 _order:
          // 渲染顺序不变,不跳。_order 期间被更新的拖拽改写则保留。
          final release = _releaseOrderOnData;
          if (release != null) {
            _releaseOrderOnData = null;
            if (_order != null && _sameNames(_order!, release)) _order = null;
          }
        }
        final data = _lastData;
        if (data == null) {
          if (snapshot.hasError) {
            return ErrorPanel(
              error: snapshot.error!,
              onRetry: _reload,
              onOpenSettings: widget.onOpenSettings,
            );
          }
          return const Center(child: CircularProgressIndicator());
        }
        final (raw, providers) = data;
        // 拖拽过的列表按用户手动序渲染(乐观序,失败会回落)
        final accounts = _ordered(raw);
        final t = context.tokens;
        // 摘要带:按厂商(点式 id 首段)统计账号数;搜索按名称/提供商/地址过滤
        final counts = <String, int>{};
        for (final a in accounts) {
          final vendor = providerVendor(a.providerId);
          counts[vendor] = (counts[vendor] ?? 0) + 1;
        }
        final keywords = _query
            .toLowerCase()
            .split(RegExp(r'\s+'))
            .where((k) => k.isNotEmpty)
            .toList();
        bool hit(Account a) {
          final fields = [
            a.name.toLowerCase(),
            a.providerId.toLowerCase(),
            a.baseUrl.toLowerCase(),
          ];
          return keywords.every((k) => fields.any((f) => f.contains(k)));
        }

        final visible = accounts
            .where((a) =>
                (!_hideDisabled || a.enabled) && (keywords.isEmpty || hit(a)))
            .toList();
        return Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            PageHeader(
              title: '账号',
              count: accounts.length,
              // 页头不放刷新:数据随操作自动重载,重试入口在错误面板
              trailing: [
                FilledButton.icon(
                  onPressed: () => _create(providers),
                  icon: const Icon(Icons.add, size: 16),
                  label: const Text('新建账号'),
                ),
              ],
            ),
            SummaryBand(
              summary: '已配置 ${accounts.length} 个账号',
              stats: [
                for (final e in counts.entries)
                  BandStat(label: e.key, count: e.value, colorKey: e.key),
              ],
              searchHint: '搜索账号名、提供商或请求地址，空格分隔多关键字取交集',
              clickableStats: true,
              onSearch: (v) => setState(() => _query = v),
              trailing: IconButton(
                key: const Key('toggle-disabled-accounts'),
                tooltip: _hideDisabled ? '显示已停用账号' : '隐藏已停用账号',
                icon: Icon(
                  _hideDisabled
                      ? Icons.visibility_outlined
                      : Icons.visibility_off_outlined,
                  size: 18,
                  color: t.faint,
                ),
                splashRadius: 18,
                visualDensity: VisualDensity.compact,
                onPressed: () =>
                    setState(() => _hideDisabled = !_hideDisabled),
              ),
            ),
            Expanded(
              child: visible.isEmpty
                  ? Center(
                      child: Text(
                          accounts.isEmpty ? '还没有账号，先新建一个。' : '没有匹配的账号。',
                          style: TextStyle(color: t.faint)))
                  : _query.isEmpty && !_hideDisabled
                      ? ReorderableListView.builder(
                          padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                          // 拖拽柄只在行首;默认柄会让整行抢占滚动手势
                          buildDefaultDragHandles: false,
                          // 默认 proxyDecorator 垫一层白色 Material,拖起时
                          // 卡片底部 padding 处露白边;透明 Material 保持
                          // 悬浮层与列表底色一致。
                          proxyDecorator: (child, index, animation) =>
                              Material(
                                  type: MaterialType.transparency,
                                  child: child),
                          itemCount: visible.length,
                          onReorderItem: (o, n) => _onReorder(visible, o, n),
                          itemBuilder: (context, i) => Padding(
                            key: ValueKey(visible[i].name),
                            padding: EdgeInsets.only(
                                bottom: i == visible.length - 1 ? 0 : 12),
                            child:
                                _card(visible[i], providers, t, dragIndex: i),
                          ),
                        )
                      : ListView.separated(
                          // 过滤态禁拖:子集换序映射回全量顺序有歧义
                          padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                          itemCount: visible.length,
                          separatorBuilder: (_, _) =>
                              const SizedBox(height: 12),
                          itemBuilder: (context, i) =>
                              _card(visible[i], providers, t),
                        ),
            ),
          ],
        );
      },
    );
  }

  /// 账号行卡片。dragIndex 非空时行首附拖拽柄(仅未过滤列表;过滤子集
  /// 换序映射回全量顺序有歧义,过滤态禁拖)。
  Widget _card(Account a, List<ProviderSpec> providers, AppTokens t,
      {int? dragIndex}) {
    final spec = providers.where((p) => p.id == a.providerId).firstOrNull;
    // 副标题显示实际生效的请求地址(覆盖优先,否则提供商默认),比脱敏
    // 密钥更能区分账号;密钥只在编辑弹窗出现
    final effectiveUrl = a.baseUrl.isNotEmpty ? a.baseUrl : spec?.baseUrl ?? '';
    final dragHandle = dragIndex == null
        ? null
        : ReorderableDragStartListener(
            index: dragIndex,
            child: MouseRegion(
              cursor: SystemMouseCursors.grab,
              child: Container(
                width: 28,
                height: double.infinity,
                color: Colors.transparent,
                alignment: Alignment.centerLeft,
                child: Icon(Icons.drag_indicator, size: 18, color: t.faint),
              ),
            ),
          );
    final details = Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Flexible(
              child: Text(
                a.name,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 15,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
            ),
            const SizedBox(width: 8),
            ProviderTag(providerVendor(a.providerId)),
            if (a.proxyId.isNotEmpty && a.egress != null) ...[
              const SizedBox(width: 6),
              Flexible(
                child: Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 7,
                    vertical: 2,
                  ),
                  decoration: BoxDecoration(
                    color: switch (a.egress!.status) {
                      'test_failed' => t.dangerSoft,
                      _ => t.primarySoft,
                    },
                    borderRadius: BorderRadius.circular(5),
                  ),
                  child: Text(
                    a.egress!.summary.split(' ').first,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 11,
                      color: switch (a.egress!.status) {
                        'test_failed' => t.danger,
                        _ => t.primary,
                      },
                    ),
                  ),
                ),
              ),
            ],
          ],
        ),
        const SizedBox(height: 4),
        Text(
          [
            effectiveUrl,
            if (a.headers.isNotEmpty) '自定义头 ${a.headers.length} 个',
          ].join('   '),
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 12, color: t.faint),
        ),
      ],
    );
    final quota = QuotaInline(
      client: widget.client,
      accountName: a.name,
      queryable: (spec?.quotaQueryable ?? false) &&
          (a.quotaSettings?.quotaEnabled ?? true),
      autoIntervalMinutes: a.quotaSettings?.autoIntervalMinutes ?? 0,
    );
    final toggle = _toggling.contains(a.name)
        ? const SizedBox(
            width: 24,
            height: 24,
            child: CircularProgressIndicator(strokeWidth: 2),
          )
        : Switch(
            value: a.enabled,
            onChanged: (_) => _toggle(a),
          );
    final actions = <Widget>[
      _action(Icons.edit_outlined, '编辑', () => _edit(a, providers), t),
      _action(Icons.copy_outlined, '拷贝', () => _copy(a, providers), t),
      if (_testing.contains(a.name))
        IconButton(
          tooltip: '检测连通性',
          visualDensity: VisualDensity.compact,
          onPressed: null,
          icon: const SizedBox(
            width: 18,
            height: 18,
            child: CircularProgressIndicator(strokeWidth: 2),
          ),
        )
      else
        _action(Icons.network_check, '检测连通性', () => _test(a), t),
      _action(Icons.list_alt, '模型', () => _openModels(a), t),
      _action(Icons.delete_outline, '删除', () => _delete(a), t),
    ];
    return HoverCard(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        child: LayoutBuilder(
          builder: (context, constraints) {
            if (constraints.maxWidth < 760) {
              return Column(
                children: [
                  IntrinsicHeight(
                    child: Row(
                      children: [
                        ?dragHandle,
                        ProviderAvatar(providerId: a.providerId),
                        const SizedBox(width: 13),
                        Expanded(child: details),
                        const SizedBox(width: 8),
                        toggle,
                      ],
                    ),
                  ),
                  const SizedBox(height: 10),
                  Align(
                    alignment: Alignment.centerRight,
                    child: Wrap(
                      crossAxisAlignment: WrapCrossAlignment.center,
                      spacing: 8,
                      runSpacing: 8,
                      children: [quota, ...actions],
                    ),
                  ),
                ],
              );
            }
            return IntrinsicHeight(
              child: Row(
                children: [
                  ?dragHandle,
                  ProviderAvatar(providerId: a.providerId),
                  const SizedBox(width: 13),
                  Expanded(child: details),
                  const SizedBox(width: 8),
                  quota,
                  const SizedBox(width: 16),
                  toggle,
                  ...actions,
                ],
              ),
            );
          },
        ),
      ),
    );
  }
}
