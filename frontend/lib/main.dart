import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import 'api_client.dart';
import 'models.dart';
import 'pages/accounts_page.dart';
import 'pages/all_models_page.dart';
import 'pages/chat_page.dart';
import 'pages/logs_page.dart';
import 'pages/providers_page.dart';
import 'pages/settings_hub_page.dart';
import 'pages/settings_page.dart';
import 'pages/usage_page.dart';
import 'runtime_config.dart';
import 'settings_store.dart';
import 'theme.dart';
import 'ui/page_entrance.dart';
import 'ui/unsaved_changes.dart';
import 'window_bootstrap_io.dart'
    if (dart.library.js_interop) 'window_bootstrap_web.dart';

/// 应用版本号(侧栏展示;发版时与 pubspec version 同步)。
const kAppVersion = '1.0.0';
const kWindowTitle = 'ModelSurge Upstream 配置中心';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await bootstrapWindow(kWindowTitle);
  runApp(const AdminApp());
}

class AdminApp extends StatelessWidget {
  const AdminApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: kWindowTitle,
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(),
      darkTheme: buildAppDarkTheme(),
      home: const AdminShell(),
    );
  }
}

/// 应用外壳:左侧固定侧边栏(品牌头 + 分组导航 + 底部连接信息),右侧页面区。
/// 未完成初始配置时整页显示连接设置(无侧栏)。
class AdminShell extends StatefulWidget {
  const AdminShell({
    super.key,
    this.store,
    ApiClient? client,
    this.connectionClientFactory,
    this.runtimeConfig,
  }) : _injectedClient = client;

  final SettingsStore? store;

  /// Widget 测试注入；生产路径仍按连接设置创建客户端。
  final ApiClient? _injectedClient;
  final ApiClient Function(Settings settings)? connectionClientFactory;
  final MspRuntimeConfig? runtimeConfig;

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  late final SettingsStore _store = widget.store ?? SettingsStore();
  late final MspRuntimeConfig _runtimeConfig =
      widget.runtimeConfig ?? MspRuntimeConfig.platform();

  Settings? _settings;
  ApiClient? _client;
  String _page = 'accounts';
  final _unsavedChanges = UnsavedChangesController();

  /// 账号页点「模型」时下发给模型总览页的搜索词种子(账号名)。
  final _modelsSearchSeed = ValueNotifier<SearchSeed?>(null);

  /// 模型页点「统计」时下发给用量页的模型过滤种子(模型标识)。
  final _usageModelSeed = ValueNotifier<SearchSeed?>(null);

  @override
  void initState() {
    super.initState();
    _restore();
  }

  Future<void> _restore() async {
    final stored = await _store.load();
    final rc = _runtimeConfig;
    // 启动 env 写死的字段强制覆盖持久化值;两者齐备则 complete 自动进入。
    final settings = Settings(
      baseUrl: rc.lockedUrl ? rc.serverUrl : stored.baseUrl,
      adminKey: rc.lockedKey ? rc.adminKey : stored.adminKey,
      rememberMe: stored.rememberMe,
    );
    if (!mounted) return;
    setState(() {
      _settings = settings;
      _client = settings.complete
          ? (widget._injectedClient ?? _clientFor(settings))
          : null;
    });
  }

  ApiClient _clientFor(Settings s) =>
      widget._injectedClient ??
      ApiClient(baseUrl: s.baseUrl, adminKey: s.adminKey);

  Future<void> _apply(Settings s) async {
    if (kIsWeb && !s.rememberMe) {
      await _store.clear();
    } else {
      await _store.save(s);
    }
    if (!mounted) return;
    final previous = _client;
    final next = s.complete ? _clientFor(s) : null;
    if (previous != null && !identical(previous, next)) previous.close();
    setState(() {
      _settings = s;
      _client = next;
      if (next == null) _page = 'accounts';
    });
  }

  /// 错误面板里的「打开设置」:切到设置导航页,不再推路由。
  Future<void> _openSettings() async {
    if (!await _unsavedChanges.allowLeave() || !mounted) return;
    setState(() => _page = 'settings');
  }

  Future<void> _onNav(String id) async {
    if (id == _page || !await _unsavedChanges.allowLeave() || !mounted) return;
    setState(() => _page = id);
  }

  /// 账号页点「模型」:切到模型总览页,并以账号名作为搜索词过滤。
  Future<void> _openAccountModels(Account account) async {
    if (!await _unsavedChanges.allowLeave() || !mounted) return;
    _modelsSearchSeed.value = SearchSeed(account.name);
    setState(() => _page = 'models');
  }

  /// 模型页点「统计」:切到用量页,并以模型标识作为过滤器。
  Future<void> _openModelUsage(UpstreamModel model) async {
    if (!await _unsavedChanges.allowLeave() || !mounted) return;
    _usageModelSeed.value = SearchSeed(model.id);
    setState(() => _page = 'usage');
  }

  @override
  void dispose() {
    _modelsSearchSeed.dispose();
    _usageModelSeed.dispose();
    _client?.close();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final settings = _settings;
    if (settings == null) {
      return const Scaffold(body: Center(child: CircularProgressIndicator()));
    }
    if (!settings.complete || _client == null) {
      return SettingsPage(
        initial: settings,
        onSaved: _apply,
        connectionClientFactory: widget.connectionClientFactory,
        runtimeConfig: _runtimeConfig,
      );
    }

    final client = _client!;
    final items = <_NavItem>[
      _NavItem(
        'accounts',
        Icons.account_circle_outlined,
        '账号',
        () => AccountsPage(
          client: client,
          onOpenSettings: _openSettings,
          onOpenModels: _openAccountModels,
          // IndexedStack 常驻:切回本页时按 active 沿刷新一次,
          // 否则别处改动(改额度脚本/外部灌数据)在列表里看不到。
          active: _page == 'accounts',
        ),
      ),
      _NavItem(
        'models',
        Icons.smart_toy_outlined,
        '模型',
        () => AllModelsPage(
          client: client,
          onOpenSettings: _openSettings,
          searchSeed: _modelsSearchSeed,
          onOpenUsage: _openModelUsage,
          // IndexedStack 常驻:切回本页时按 active 沿刷新一次,
          // 否则别处改动(删账号级联删模型)在列表里看不到。
          active: _page == 'models',
        ),
      ),
      _NavItem(
        'providers',
        Icons.dns_outlined,
        '提供商',
        () => ProvidersPage(client: client, onOpenSettings: _openSettings),
      ),
      _NavItem(
        'chat',
        Icons.chat_bubble_outline_rounded,
        '对话',
        () => ChatPage(
          client: client,
          onOpenSettings: _openSettings,
          // IndexedStack 常驻:切回本页时按 active 沿静默刷新一次,
          // 否则别处新建的模型进不了会话的模型选择器。
          active: _page == 'chat',
        ),
      ),
      _NavItem(
        'usage',
        Icons.insights_outlined,
        '用量',
        () => UsagePage(
          client: client,
          onOpenSettings: _openSettings,
          modelSeed: _usageModelSeed,
          // IndexedStack 常驻:切回本页时重拉账号/模型过滤器选项,
          // 否则启动时拉取失败留下的空选项与别处新增的账号都看不到。
          active: _page == 'usage',
        ),
      ),
      _NavItem(
        'logs',
        Icons.terminal_outlined,
        '日志',
        () => LogsPage(
          client: client,
          onOpenSettings: _openSettings,
          active: _page == 'logs',
        ),
      ),
      // 服务与连接设置合并为一个「设置」入口,页内再分页签。
      _NavItem(
        'settings',
        Icons.settings_outlined,
        '设置',
        () => SettingsHubPage(
          client: client,
          initial: settings,
          onSaved: _apply,
          runtimeConfig: _runtimeConfig,
        ),
      ),
    ];
    final groups = [
      _NavGroup('管理', items.sublist(0, 3)),
      _NavGroup('系统', items.sublist(3)),
    ];
    final cur = items.firstWhere((i) => i.id == _page, orElse: () => items[0]);
    final contentBg = Theme.of(context).brightness == Brightness.light
        ? Colors.white
        : context.tokens.bg;

    return UnsavedChangesScope(
      controller: _unsavedChanges,
      child: Scaffold(
      body: Row(
        children: [
          _sidebar(context.tokens, groups, cur.id, settings),
          // client 更换(保存设置)后强制重建页面,避免列表页持有旧连接。
          Expanded(
            // 内容区底色:亮模式纯白(CC Switch 式干净底色),暗模式跟随 tokens
            child: Container(
              color: contentBg,
              child: SafeArea(
                child: KeyedSubtree(
                  key: ObjectKey(client),
                  // 切页进场:CC Switch 式 0.5s 淡入,动画只包透明度,
                  // IndexedStack 常驻各导航页的状态(已加载数据、滚动位置、
                  // 搜索词)不丢,避免重新加载的抖动。
                  // 账号页点「模型」即切到模型页并下发搜索词,不再是覆盖子页。
                  child: PageEntrance(
                    trigger: _page,
                    child: IndexedStack(
                      index: items.indexOf(cur),
                      children: [for (final i in items) i.build()],
                    ),
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
      ),
    );
  }

  Widget _sidebar(
    AppTokens t,
    List<_NavGroup> groups,
    String currentId,
    Settings settings,
  ) {
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(right: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.fromLTRB(14, 20, 14, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 2, 10, 16),
            child: Row(
              children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(10),
                  child: Image.asset(
                    'assets/logo.png',
                    width: 36,
                    height: 36,
                    fit: BoxFit.cover,
                  ),
                ),
                const SizedBox(width: 11),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        'ModelSurge',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 15,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      Text(
                        'Upstream 配置中心 v$kAppVersion',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11, color: t.faint),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
          Expanded(
            child: ListView(
              padding: EdgeInsets.zero,
              children: [
                for (final g in groups) ...[
                  if (g.section.isNotEmpty) _SectionLabel(g.section),
                  for (final it in g.items) _navItem(t, it, currentId == it.id),
                  const SizedBox(height: 10),
                ],
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _navItem(AppTokens t, _NavItem item, bool on) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        key: ValueKey('nav-${item.id}'),
        borderRadius: BorderRadius.circular(10),
        onTap: () => _onNav(item.id),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(10),
          ),
          child: Row(
            children: [
              Icon(item.icon, size: 17, color: on ? t.primaryInk : t.faint),
              const SizedBox(width: 11),
              Text(
                item.label,
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: on ? FontWeight.w600 : FontWeight.w500,
                  color: on ? t.primaryInk : t.dim,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _NavGroup {
  final String section;
  final List<_NavItem> items;
  const _NavGroup(this.section, this.items);
}

class _NavItem {
  final String id;
  final IconData icon;
  final String label;
  final Widget Function() build;
  const _NavItem(this.id, this.icon, this.label, this.build);
}

/// 侧栏节标题:主色指示条 + 加粗墨色 + 延伸分隔线。
class _SectionLabel extends StatelessWidget {
  final String text;
  const _SectionLabel(this.text);

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 14, 12, 8),
      child: Row(
        children: [
          Container(
            width: 3,
            height: 13,
            decoration: BoxDecoration(
              color: t.primary,
              borderRadius: BorderRadius.circular(2),
            ),
          ),
          const SizedBox(width: 7),
          Text(
            text,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w700,
              letterSpacing: 1.5,
              color: t.ink,
            ),
          ),
          const SizedBox(width: 10),
          Expanded(child: Container(height: 1, color: t.border)),
        ],
      ),
    );
  }
}
