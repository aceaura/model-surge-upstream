import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import 'all_models_page.dart' show SearchSeed;

/// 用量统计页：四桶 token（输入/输出/缓存创建/缓存命中）的总指标、
/// 按小时或按天的趋势、以及请求日志/账号/模型三个维度的明细。
/// 口径与 CC Switch 使用统计对齐：输入为扣缓存后的净输入，
/// 真实消耗 = 净输入 + 输出 + 缓存创建 + 缓存命中。
class UsagePage extends StatefulWidget {
  const UsagePage(
      {super.key,
      required this.client,
      this.onOpenSettings,
      this.modelSeed,
      this.active = false});

  final ApiClient client;
  final VoidCallback? onOpenSettings;

  /// IndexedStack 常驻页的激活沿:切回本页时重拉过滤器选项。
  final bool active;

  /// 外部下发的模型过滤种子(模型页「统计」按钮跳转时携带模型标识)。
  final ValueNotifier<SearchSeed?>? modelSeed;

  @override
  State<UsagePage> createState() => _UsagePageState();
}

enum _Range { today, d7, d30, all }

const _rangeLabels = {
  _Range.today: '当天',
  _Range.d7: '近 7 天',
  _Range.d30: '近 30 天',
  _Range.all: '全部',
};

/// 自动刷新间隔（秒），0 为关；与 CC Switch 的 0/5/10/30/60s 同档。
const _refreshOptions = [0, 5, 10, 30, 60];

class _UsagePageState extends State<UsagePage> {
  _Range _range = _Range.today;
  String _granularity = 'auto'; // auto | hour | day
  int _tab = 0; // 0 请求日志 1 账号统计 2 模型统计

  /// 页头过滤器：来源（转发/对话）、账号与模型，空串表示「全部」。
  String _source = '';
  String _account = '';
  String _model = '';
  List<String> _accountOptions = const [];
  List<String> _modelOptions = const [];

  /// 自动刷新间隔秒数；改档即重建定时器。
  int _refreshSec = 30;
  Timer? _timer;

  bool _busy = false;
  Object? _error;

  UsageTotals? _summary;
  String _trendGran = 'hour';
  List<UsageBucket> _buckets = const [];
  List<UsageGroup> _groups = const [];
  List<UsageLogRow> _logs = const [];
  int _logTotal = 0;

  static const _pageSize = 50;

  @override
  void initState() {
    super.initState();
    widget.modelSeed?.addListener(_onModelSeed);
    _loadAccountOptions();
    _loadModelOptions();
    _load();
    _restartTimer();
  }

  @override
  void dispose() {
    widget.modelSeed?.removeListener(_onModelSeed);
    _timer?.cancel();
    super.dispose();
  }

  @override
  void didUpdateWidget(UsagePage oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 重新激活(false→true)时重拉选项:常驻页不重建,别的新增账号/模型
    // 及启动时拉取失败的空选项都要靠这一沿补上。
    if (!oldWidget.active && widget.active) {
      _loadAccountOptions();
      _loadModelOptions();
    }
  }

  /// 种子到达:模型过滤器锁定为该模型并立即按之重载。
  /// 模型可能已被删除而不在选项清单里,此时把标识补进选项,
  /// 保证过滤器标签能显示、筛选仍然生效。
  void _onModelSeed() {
    final seed = widget.modelSeed?.value;
    if (seed == null) return;
    setState(() {
      _model = seed.text;
      if (!_modelOptions.contains(seed.text)) {
        _modelOptions = [..._modelOptions, seed.text];
      }
    });
    _load();
  }

  /// 账号下拉的选项：已配置账号清单。失败不阻断页面。
  Future<void> _loadAccountOptions() async {
    try {
      final accounts = await widget.client.listAccounts();
      if (!mounted) return;
      setState(() => _accountOptions = [for (final a in accounts) a.name]);
    } catch (_) {
      // 过滤器选项拉不到时保持只有「全部账号」，不打断主数据加载。
    }
  }

  /// 模型下拉的选项：配置里的命名模型清单。失败不阻断页面。
  Future<void> _loadModelOptions() async {
    try {
      final models = await widget.client.listModels();
      if (!mounted) return;
      setState(() => _modelOptions = [for (final m in models) m.id]);
    } catch (_) {
      // 过滤器选项拉不到时保持只有「全部模型」，不打断主数据加载。
    }
  }

  void _restartTimer() {
    _timer?.cancel();
    _timer = null;
    if (_refreshSec <= 0) return;
    _timer = Timer.periodic(Duration(seconds: _refreshSec), (_) => _load());
  }

  void _setRefresh(int sec) {
    if (sec == _refreshSec) return;
    setState(() => _refreshSec = sec);
    _restartTimer();
  }

  /// 当前区间的时间边界。all 返回 (null, null) 表示不限。
  (DateTime?, DateTime?) get _bounds {
    final now = DateTime.now();
    switch (_range) {
      case _Range.today:
        return (DateTime(now.year, now.month, now.day), now);
      case _Range.d7:
        return (now.subtract(const Duration(days: 7)), now);
      case _Range.d30:
        return (now.subtract(const Duration(days: 30)), now);
      case _Range.all:
        return (null, null);
    }
  }

  Future<void> _load({bool appendLogs = false}) async {
    // 选项只在 initState 拉过一次,启动时后端未就绪等瞬时失败会留下
    // 永久空选项(主数据有定时刷新能自愈,选项没有):随主数据加载重试。
    if (_accountOptions.isEmpty) _loadAccountOptions();
    if (_modelOptions.isEmpty) _loadModelOptions();
    setState(() {
      _busy = true;
      _error = null;
    });
    final (start, end) = _bounds;
    try {
      if (!appendLogs) {
        final results = await Future.wait<Object>([
          widget.client.usageSummary(
              start: start,
              end: end,
              model: _modelOr(null),
              account: _accountOr(null),
              source: _sourceOr(null)),
          widget.client.usageTrend(
              start: start,
              end: end,
              model: _modelOr(null),
              account: _accountOr(null),
              source: _sourceOr(null),
              granularity: _granularity == 'auto' ? null : _granularity),
          _tabData(start, end, _tab),
        ]);
        if (!mounted) return;
        final trend = results[1] as (String, List<UsageBucket>);
        setState(() {
          _summary = results[0] as UsageTotals;
          _trendGran = trend.$1;
          _buckets = trend.$2;
          _applyTabData(results[2], reset: true);
        });
      } else {
        final data = await _tabData(start, end, 0, offset: _logs.length);
        if (!mounted) return;
        setState(() => _applyTabData(data, reset: false));
      }
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String? _modelOr(String? fallback) => _model.isEmpty ? fallback : _model;
  String? _accountOr(String? fallback) => _account.isEmpty ? fallback : _account;
  String? _sourceOr(String? fallback) => _source.isEmpty ? fallback : _source;

  /// 当前页签的数据拉取：0 日志 / 1 账号 / 2 模型。过滤器按各端点支持的维度下发。
  Future<Object> _tabData(DateTime? start, DateTime? end, int tab, {int offset = 0}) {
    switch (tab) {
      case 1:
        return widget.client.usageAccounts(
            start: start,
            end: end,
            model: _modelOr(null),
            account: _accountOr(null),
            source: _sourceOr(null));
      case 2:
        return widget.client.usageModels(
            start: start,
            end: end,
            account: _accountOr(null),
            source: _sourceOr(null));
      default:
        return widget.client.usageLogs(
            start: start,
            end: end,
            model: _modelOr(null),
            account: _accountOr(null),
            source: _sourceOr(null),
            limit: _pageSize,
            offset: offset);
    }
  }

  void _applyTabData(Object data, {required bool reset}) {
    switch (data) {
      case List<UsageGroup> g:
        _groups = g;
      case (List<UsageLogRow> rows, int total):
        _logs = reset ? rows : [..._logs, ...rows];
        _logTotal = total;
    }
  }

  Future<void> _switchTab(int tab) async {
    if (tab == _tab) return;
    setState(() {
      _tab = tab;
      _groups = const [];
      _logs = const [];
      _logTotal = 0;
    });
    final (start, end) = _bounds;
    setState(() => _busy = true);
    try {
      final data = await _tabData(start, end, tab);
      if (!mounted) return;
      setState(() => _applyTabData(data, reset: true));
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        PageHeader(
          title: '用量',
          // 页头右侧过滤器,仿 CC Switch 使用统计:来源/账号/模型/自动刷新/区间。
          trailing: [
            _filterSelect(
              label: _source.isEmpty ? '全部来源' : (_source == 'chat' ? '对话' : '转发'),
              items: const [
                ('', '全部来源'),
                ('proxy', '转发'),
                ('chat', '对话'),
              ],
              value: _source,
              onSelected: (v) {
                if (v == _source) return;
                setState(() => _source = v);
                _load();
              },
            ),
            const SizedBox(width: 8),
            _filterSelect(
              label: _account.isEmpty ? '全部账号' : _account,
              items: [
                const ('', '全部账号'),
                for (final a in _accountOptions) (a, a),
              ],
              value: _account,
              onSelected: (v) {
                if (v == _account) return;
                setState(() => _account = v);
                _load();
              },
            ),
            const SizedBox(width: 8),
            _filterSelect(
              label: _model.isEmpty ? '全部模型' : _model,
              items: [
                const ('', '全部模型'),
                for (final m in _modelOptions) (m, m),
              ],
              value: _model,
              onSelected: (v) {
                if (v == _model) return;
                setState(() => _model = v);
                _load();
              },
            ),
            const SizedBox(width: 8),
            _filterSelect(
              icon: Icons.refresh,
              label: _refreshSec <= 0 ? '关闭' : '${_refreshSec}s',
              items: [
                for (final s in _refreshOptions)
                  (s.toString(), s <= 0 ? '关闭' : '${s}s'),
              ],
              value: '$_refreshSec',
              onSelected: (v) => _setRefresh(int.parse(v)),
            ),
            const SizedBox(width: 8),
            _filterSelect(
              icon: Icons.calendar_month_outlined,
              label: _rangeLabels[_range]!,
              items: [
                for (final r in _Range.values) (r.name, _rangeLabels[r]!),
              ],
              value: _range.name,
              onSelected: (v) {
                final r = _Range.values.firstWhere((e) => e.name == v);
                if (r == _range) return;
                setState(() => _range = r);
                _load();
              },
            ),
          ],
        ),
        Expanded(
          child: SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (_error != null)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 16),
                    child: SelectableText(
                      describeError(_error!),
                      style: TextStyle(fontSize: 12.5, color: t.danger),
                    ),
                  ),
                _hero(t),
                const SizedBox(height: 14),
                _statCards(t),
                const SizedBox(height: 14),
                _trendCard(t),
                const SizedBox(height: 14),
                _tabBar(t),
                const SizedBox(height: 14),
                _tabContent(t),
              ],
            ),
          ),
        ),
      ],
    );
  }

  /// 页头下拉过滤器：圆角描边触发器 + 弹出菜单，形态对齐 CC Switch 的 Select。
  Widget _filterSelect({
    required String label,
    required List<(String, String)> items,
    required String value,
    required ValueChanged<String> onSelected,
    IconData? icon,
  }) {
    return _FilterSelect(
      label: label,
      items: items,
      value: value,
      onSelected: onSelected,
      icon: icon,
    );
  }

  Widget _chip(AppTokens t, String label, bool on, VoidCallback onTap) {
    return InkWell(
      borderRadius: BorderRadius.circular(8),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
        decoration: BoxDecoration(
          color: on ? t.primarySoft : Colors.transparent,
          border: Border.all(color: on ? t.primary : t.border),
          borderRadius: BorderRadius.circular(8),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 12.5,
            fontWeight: on ? FontWeight.w600 : FontWeight.w500,
            color: on ? t.primaryInk : t.dim,
          ),
        ),
      ),
    );
  }

  /// 顶部大卡：真实消耗 + 请求数/成功率。
  Widget _hero(AppTokens t) {
    final s = _summary;
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Row(
        children: [
          Container(
            width: 40,
            height: 40,
            decoration: BoxDecoration(
              color: t.primarySoft,
              borderRadius: BorderRadius.circular(20),
            ),
            child: Icon(Icons.bolt_outlined, size: 20, color: t.primaryInk),
          ),
          const SizedBox(width: 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('真实消耗 Tokens',
                    style: TextStyle(fontSize: 12.5, color: t.faint)),
                const SizedBox(height: 2),
                Text(
                  s == null ? '—' : _fmtTokens(s.realTotal),
                  style: TextStyle(
                      fontSize: 26, fontWeight: FontWeight.w700, color: t.ink),
                ),
              ],
            ),
          ),
          _heroMetric(t, '总请求数', s == null ? '—' : '${s.requests}'),
          const SizedBox(width: 28),
          _heroMetric(
              t,
              '成功率',
              s == null || s.requests == 0
                  ? '—'
                  : '${(s.success / s.requests * 100).toStringAsFixed(1)}%'),
        ],
      ),
    );
  }

  Widget _heroMetric(AppTokens t, String label, String value) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.end,
      children: [
        Text(label, style: TextStyle(fontSize: 11.5, color: t.faint)),
        const SizedBox(height: 2),
        Text(value,
            style: TextStyle(fontSize: 16, fontWeight: FontWeight.w600, color: t.ink)),
      ],
    );
  }

  /// 四桶 + 命中率卡片行。任何宽度都保持一行五卡、等比缩放,
  /// 不做固定宽度换行(换行会在行尾留出大块空白)。
  Widget _statCards(AppTokens t) {
    final s = _summary;
    final cards = [
      _statCard(t, '输入', Icons.arrow_downward, t.primary,
          s == null ? '—' : _fmtTokens(s.input)),
      _statCard(t, '输出', Icons.arrow_upward, t.success,
          s == null ? '—' : _fmtTokens(s.output)),
      _statCard(t, '缓存创建', Icons.storage_outlined, t.warn,
          s == null ? '—' : _fmtTokens(s.cacheWrite)),
      _statCard(t, '缓存命中', Icons.flash_on_outlined, t.violet,
          s == null ? '—' : _fmtTokens(s.cacheRead)),
      _hitRateCard(t, s),
    ];
    return Row(children: [
      for (var i = 0; i < cards.length; i++) ...[
        if (i > 0) const SizedBox(width: 14),
        Expanded(child: cards[i]),
      ],
    ]);
  }

  /// 五张卡共用同一骨架：定高标签行 + 定高值槽，保证标签与值跨卡对齐。
  Widget _cardShell(
    AppTokens t, {
    required Widget labelRow,
    required Widget value,
    Alignment valueAlignment = Alignment.centerLeft,
  }) {
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(height: 18, child: labelRow),
          const SizedBox(height: 8),
          SizedBox(
            height: 26,
            child: Align(alignment: valueAlignment, child: value),
          ),
        ],
      ),
    );
  }

  Widget _statCard(
      AppTokens t, String label, IconData icon, Color color, String value) {
    return _cardShell(
      t,
      labelRow: Row(
        children: [
          Icon(icon, size: 14, color: color),
          const SizedBox(width: 6),
          // 窄屏卡宽收缩时标签截断而不是溢出。
          Expanded(
            child: Text(label,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12, color: t.faint)),
          ),
        ],
      ),
      value: Text(value,
          style: TextStyle(fontSize: 18, fontWeight: FontWeight.w600, color: t.ink)),
    );
  }

  Widget _hitRateCard(AppTokens t, UsageTotals? s) {
    final rate = s?.hitRate ?? 0;
    return _cardShell(
      t,
      // 命中率卡也占一个图标位，标签文字才与其余四卡同一起列。
      labelRow: Row(
        children: [
          Icon(Icons.percent, size: 14, color: t.violet),
          const SizedBox(width: 6),
          Expanded(
            child: Text('缓存命中率',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12, color: t.faint)),
          ),
          const SizedBox(width: 4),
          Text('${(rate * 100).toStringAsFixed(1)}%',
              style: TextStyle(
                  fontSize: 12.5, fontWeight: FontWeight.w600, color: t.success)),
        ],
      ),
      // 进度条在值槽内垂直居中，与其余四卡的大数字同一水平带。
      valueAlignment: Alignment.center,
      value: ClipRRect(
        borderRadius: BorderRadius.circular(3),
        child: LinearProgressIndicator(
          value: rate.clamp(0, 1),
          minHeight: 6,
          backgroundColor: t.border,
          valueColor: AlwaysStoppedAnimation(t.violet),
        ),
      ),
    );
  }

  /// 趋势卡：四条折线（输入/输出/缓存创建/缓存命中）。
  Widget _trendCard(AppTokens t) {
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Text('使用趋势',
                  style: TextStyle(fontSize: 14, fontWeight: FontWeight.w600, color: t.ink)),
              const Spacer(),
              // 粒度只影响趋势分桶，放在趋势卡头部而非页头过滤器。
              for (final g in const [
                ['auto', '自动'],
                ['hour', '按小时'],
                ['day', '按天'],
              ])
                Padding(
                  padding: const EdgeInsets.only(left: 6),
                  child: _chip(t, g[1], _granularity == g[0], () {
                    setState(() => _granularity = g[0]);
                    _load();
                  }),
                ),
            ],
          ),
          const SizedBox(height: 18),
          SizedBox(
            height: 220,
            child: _TrendChart(buckets: _buckets, granularity: _trendGran),
          ),
          const SizedBox(height: 10),
          Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              _legend(t, '输入', t.primary),
              _legend(t, '输出', t.success),
              _legend(t, '缓存创建', t.warn),
              _legend(t, '缓存命中', t.violet),
            ],
          ),
        ],
      ),
    );
  }

  Widget _legend(AppTokens t, String label, Color color) {
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 10),
      child: Row(
        children: [
          Container(width: 8, height: 8, decoration: BoxDecoration(color: color, shape: BoxShape.circle)),
          const SizedBox(width: 5),
          Text(label, style: TextStyle(fontSize: 11.5, color: t.dim)),
        ],
      ),
    );
  }

  Widget _tabBar(AppTokens t) {
    const labels = ['请求日志', '账号统计', '模型统计'];
    return Row(
      children: [
        for (var i = 0; i < labels.length; i++)
          Padding(
            padding: const EdgeInsets.only(right: 8),
            child: _chip(t, labels[i], _tab == i, () => _switchTab(i)),
          ),
      ],
    );
  }

  Widget _tabContent(AppTokens t) {
    switch (_tab) {
      case 1:
        return _groupTable(t, _groups, '账号');
      case 2:
        return _groupTable(t, _groups, '模型');
      default:
        return _logTable(t);
    }
  }

  /// 账号/模型聚合表。
  Widget _groupTable(AppTokens t, List<UsageGroup> groups, String keyLabel) {
    return _tableCard(t, [
      _tableHeader(t, [
        (keyLabel, 2.2),
        ('请求', 1),
        ('输入', 1.2),
        ('输出', 1.2),
        ('缓存创建', 1.2),
        ('缓存命中', 1.2),
        ('命中率', 1),
      ]),
      if (groups.isEmpty) _emptyRow(t, '该区间暂无数据'),
      for (final g in groups)
        _tableRow(t, [
          _cell(t, g.key, mono: true, flex: 2.2),
          _cell(t, '${g.totals.requests}', flex: 1),
          _cell(t, _fmtTokens(g.totals.input), flex: 1.2),
          _cell(t, _fmtTokens(g.totals.output), flex: 1.2),
          _cell(t, _fmtTokens(g.totals.cacheWrite), flex: 1.2),
          _cell(t, _fmtTokens(g.totals.cacheRead), flex: 1.2),
          _cell(t, '${(g.totals.hitRate * 100).toStringAsFixed(1)}%', flex: 1),
        ]),
    ]);
  }

  /// 请求日志表 + 加载更多。
  Widget _logTable(AppTokens t) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _tableCard(t, [
          _tableHeader(t, [
            ('时间', 1.6),
            ('来源', 0.8),
            ('账号', 1.4),
            ('模型', 1.8),
            ('输入', 1),
            ('输出', 1),
            ('缓存创建', 1),
            ('缓存命中', 1),
            ('用时', 0.9),
            ('状态', 0.8),
          ]),
          if (_logs.isEmpty) _emptyRow(t, '该区间暂无请求'),
          for (final l in _logs)
            _tableRow(t, [
              _cell(t, _fmtTime(l.createdAt), flex: 1.6),
              _cell(t, l.source == 'chat' ? '对话' : '转发', flex: 0.8),
              _cell(t, l.account, flex: 1.4),
              _cell(t, l.modelId, mono: true, flex: 1.8),
              _cell(t, _fmtTokens(l.input), flex: 1),
              _cell(t, _fmtTokens(l.output), flex: 1),
              _cell(t, _fmtTokens(l.cacheWrite), flex: 1),
              _cell(t, _fmtTokens(l.cacheRead), flex: 1),
              _cell(t, l.durationMs == null ? '—' : '${(l.durationMs! / 1000).toStringAsFixed(1)}s', flex: 0.9),
              _statusCell(t, l.statusCode, flex: 0.8),
            ]),
        ]),
        if (_logs.length < _logTotal)
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: Align(
              alignment: Alignment.centerLeft,
              child: TextButton(
                onPressed: _busy ? null : () => _load(appendLogs: true),
                child: Text('加载更多（已 ${_logs.length} / $_logTotal）'),
              ),
            ),
          ),
      ],
    );
  }

  Widget _statusCell(AppTokens t, int status, {double flex = 1}) {
    final ok = status >= 200 && status < 300;
    return Expanded(
      flex: (flex * 10).round(),
      child: Text(
        status == 0 ? '—' : '$status',
        style: TextStyle(
          fontSize: 12,
          fontWeight: FontWeight.w600,
          color: ok ? t.success : t.danger,
        ),
      ),
    );
  }

  Widget _tableCard(AppTokens t, List<Widget> rows) {
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(children: rows),
    );
  }

  Widget _tableHeader(AppTokens t, List<(String, double)> cols) {
    return Container(
      color: t.bg,
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Row(
        children: [
          for (final c in cols)
            Expanded(
              flex: (c.$2 * 10).round(),
              child: Text(c.$1,
                  style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: t.faint)),
            ),
        ],
      ),
    );
  }

  Widget _tableRow(AppTokens t, List<Widget> cells) {
    return Container(
      decoration: BoxDecoration(
        border: Border(top: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 11),
      child: Row(children: cells),
    );
  }

  Widget _emptyRow(AppTokens t, String msg) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 28),
      child: Center(child: Text(msg, style: TextStyle(fontSize: 12.5, color: t.faint))),
    );
  }

  Widget _cell(AppTokens t, String text, {double flex = 1, bool mono = false}) {
    return Expanded(
      flex: (flex * 10).round(),
      child: Text(
        text,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(
          fontSize: 12,
          color: t.ink,
          fontFamily: mono ? 'monospace' : null,
        ),
      ),
    );
  }
}

/// token 数的短格式：1234 → 1.2k，1234567 → 1.2M。
String _fmtTokens(int n) {
  if (n < 1000) return '$n';
  if (n < 1000000) return '${(n / 1000).toStringAsFixed(1)}k';
  return '${(n / 1000000).toStringAsFixed(2)}M';
}

/// 整数的千分位格式：11893774 → 11,893,774。
String _fmtInt(int n) {
  final s = n.abs().toString();
  final buf = StringBuffer(n < 0 ? '-' : '');
  for (var i = 0; i < s.length; i++) {
    if (i > 0 && (s.length - i) % 3 == 0) buf.write(',');
    buf.write(s[i]);
  }
  return buf.toString();
}

String _fmtTime(DateTime t) {
  final l = t.toLocal();
  String two(int v) => v.toString().padLeft(2, '0');
  return '${two(l.month)}/${two(l.day)} ${two(l.hour)}:${two(l.minute)}:${two(l.second)}';
}

/// 四序列折线图。纵轴按最大值自适应，横轴标签按桶数抽稀。
class _TrendChart extends StatefulWidget {
  const _TrendChart({required this.buckets, required this.granularity});

  final List<UsageBucket> buckets;
  final String granularity;

  @override
  State<_TrendChart> createState() => _TrendChartState();
}

class _TrendChartState extends State<_TrendChart> {
  Offset? _hover;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final buckets = widget.buckets;
    if (buckets.isEmpty) {
      return Center(child: Text('该区间暂无趋势数据', style: TextStyle(fontSize: 12.5, color: t.faint)));
    }
    return LayoutBuilder(builder: (context, constraints) {
      final size = constraints.biggest;
      final plot = _TrendPainter.plotRect(size);
      final hover = _hover;
      final selected = hover != null && plot.contains(hover)
          ? (buckets.length == 1
              ? 0
              : ((hover.dx - plot.left) / plot.width * (buckets.length - 1))
                  .round().clamp(0, buckets.length - 1))
          : null;
      final colors = [t.warn, t.violet, t.primary, t.success];
      final bucket = selected == null ? null : buckets[selected];
      final tooltipWidth = size.width.clamp(0.0, 210.0).toDouble();
      return MouseRegion(
        key: const ValueKey('usage-trend-chart'),
        onHover: (event) => setState(() => _hover = event.localPosition),
        onExit: (_) => setState(() => _hover = null),
        child: Stack(children: [
          Positioned.fill(child: CustomPaint(
            painter: _TrendPainter(
              buckets: buckets,
              granularity: widget.granularity,
              ink: t.ink,
              faint: t.faint,
              border: t.border,
              selected: selected,
              series: [
                (b) => b.totals.cacheWrite.toDouble(),
                (b) => b.totals.cacheRead.toDouble(),
                (b) => b.totals.input.toDouble(),
                (b) => b.totals.output.toDouble(),
              ],
              colors: colors,
            ),
          )),
          if (bucket != null)
            Positioned(
              left: (hover!.dx + 16 + tooltipWidth <= size.width
                      ? hover.dx + 16
                      : hover.dx - tooltipWidth - 16)
                  .clamp(0.0, size.width - tooltipWidth).toDouble(),
              top: (hover.dy - 70).clamp(0.0, size.height - 150).toDouble(),
              child: IgnorePointer(child: Container(
                key: const ValueKey('usage-trend-tooltip'),
                width: tooltipWidth,
                padding: const EdgeInsets.all(12),
                decoration: BoxDecoration(
                  color: t.surface,
                  border: Border.all(color: t.border),
                  borderRadius: BorderRadius.circular(12),
                  boxShadow: const [BoxShadow(color: Colors.black12, blurRadius: 16, offset: Offset(0, 4))],
                ),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(_fmtTime(bucket.bucket).substring(0, 11),
                        style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: t.ink)),
                    const SizedBox(height: 8),
                    for (final row in [
                      ('输入', bucket.totals.input, colors[2]),
                      ('输出', bucket.totals.output, colors[3]),
                      ('缓存创建', bucket.totals.cacheWrite, colors[0]),
                      ('缓存命中', bucket.totals.cacheRead, colors[1]),
                    ])
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 2),
                        child: Row(children: [
                          Container(width: 7, height: 7, decoration: BoxDecoration(color: row.$3, shape: BoxShape.circle)),
                          const SizedBox(width: 8),
                          Expanded(child: Text('${row.$1}: ${_fmtInt(row.$2)}', style: TextStyle(fontSize: 12, color: row.$3))),
                        ]),
                      ),
                  ],
                ),
              )),
            ),
        ]),
      );
    });
  }
}

class _TrendPainter extends CustomPainter {
  _TrendPainter({
    required this.buckets,
    required this.granularity,
    required this.ink,
    required this.faint,
    required this.border,
    required this.series,
    required this.colors,
    required this.selected,
  });

  final List<UsageBucket> buckets;
  final String granularity;
  final Color ink, faint, border;
  final List<double Function(UsageBucket)> series;
  final List<Color> colors;
  final int? selected;

  static Rect plotRect(Size size) =>
      Rect.fromLTRB(46, 8, size.width - 8, size.height - 26);

  @override
  void paint(Canvas canvas, Size size) {
    final plot = plotRect(size);
    if (plot.width <= 0 || plot.height <= 0) return;

    double maxV = 1;
    for (final b in buckets) {
      for (final s in series) {
        final v = s(b);
        if (v > maxV) maxV = v;
      }
    }

    // 横向网格与纵轴刻度。
    final grid = TextPainter(
      textDirection: TextDirection.ltr,
      textAlign: TextAlign.right,
    );
    for (var i = 0; i <= 4; i++) {
      final y = plot.bottom - plot.height * i / 4;
      canvas.drawLine(Offset(plot.left, y), Offset(plot.right, y),
          Paint()..color = border..strokeWidth = 1);
      grid.text = TextSpan(
        text: _fmtTokens((maxV * i / 4).round()),
        style: TextStyle(fontSize: 10, color: faint),
      );
      grid.layout();
      grid.paint(canvas, Offset(plot.left - 8 - grid.width, y - grid.height / 2));
    }

    final n = buckets.length;
    Offset point(int i, double v) => Offset(
          plot.left + plot.width * (n == 1 ? 0.5 : i / (n - 1)),
          plot.bottom - plot.height * (v / maxV),
        );

    // 折线 + 数据点。
    for (var s = 0; s < series.length; s++) {
      final paint = Paint()
        ..color = colors[s]
        ..strokeWidth = 1.6
        ..style = PaintingStyle.stroke;
      final path = Path();
      for (var i = 0; i < n; i++) {
        final p = point(i, series[s](buckets[i]));
        if (i == 0) {
          path.moveTo(p.dx, p.dy);
        } else {
          path.lineTo(p.dx, p.dy);
        }
      }
      canvas.drawPath(path, paint);
      final dot = Paint()..color = colors[s];
      for (var i = 0; i < n; i++) {
        final p = point(i, series[s](buckets[i]));
        canvas.drawCircle(p, 2, dot);
      }
    }

    if (selected != null) {
      final x = point(selected!, 0).dx;
      canvas.drawLine(Offset(x, plot.top), Offset(x, plot.bottom),
          Paint()..color = faint.withValues(alpha: .5)..strokeWidth = 1);
      for (var s = 0; s < series.length; s++) {
        final p = point(selected!, series[s](buckets[selected!]));
        canvas.drawCircle(p, 4, Paint()..color = colors[s]);
        canvas.drawCircle(p, 4, Paint()..color = border..style = PaintingStyle.stroke..strokeWidth = 1.5);
      }
    }

    // 横轴标签抽稀：最多 8 个。
    final step = (n / 8).ceil();
    for (var i = 0; i < n; i += step) {
      final label = TextPainter(
        text: TextSpan(text: _bucketLabel(buckets[i].bucket), style: TextStyle(fontSize: 10, color: faint)),
        textDirection: TextDirection.ltr,
      )..layout();
      final x = point(i, 0).dx;
      label.paint(canvas, Offset((x - label.width / 2).clamp(plot.left - 20, plot.right - label.width), plot.bottom + 8));
    }
  }

  String _bucketLabel(DateTime b) {
    final l = b.toLocal();
    String two(int v) => v.toString().padLeft(2, '0');
    if (granularity == 'day') return '${two(l.month)}/${two(l.day)}';
    return '${two(l.month)}/${two(l.day)} ${two(l.hour)}:00';
  }

  @override
  bool shouldRepaint(_TrendPainter old) =>
      old.buckets != buckets || old.granularity != granularity ||
      old.selected != selected || old.ink != ink || old.faint != faint ||
      old.border != border;
}

/// 页头过滤器下拉：描边小按钮触发器，菜单用 Overlay 落在触发器正下方、
/// 左右缘与触发器对齐(与 StyledDropdown 同形态,仿 CC Switch Select),
/// 选中项带 primarySoft 圆角色块 + 主色 check,点外部或选中后收起。
/// 触发器宽按最长选项文案自适应(文案居中),选中切换不跳宽。
class _FilterSelect extends StatefulWidget {
  const _FilterSelect({
    required this.label,
    required this.items,
    required this.value,
    required this.onSelected,
    this.icon,
  });

  final String label;
  final List<(String, String)> items;
  final String value;
  final ValueChanged<String> onSelected;
  final IconData? icon;

  @override
  State<_FilterSelect> createState() => _FilterSelectState();
}

class _FilterSelectState extends State<_FilterSelect> {
  final LayerLink _link = LayerLink();
  final GlobalKey _triggerKey = GlobalKey();
  OverlayEntry? _entry;

  bool get _open => _entry != null;

  /// 触发器宽 = 最长选项文案(按选中加粗 w600 量) + 图标位 + 箭头与间距 + 横向 padding + 描边。
  /// textScaler 与渲染同源,系统文字缩放下才不会量小出省略号。
  double get _triggerWidth {
    var maxText = 0.0;
    for (final (_, text) in widget.items) {
      final tp = TextPainter(
        text: TextSpan(
            text: text,
            style: const TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                fontFamily: AppConst.fontFamily,
                fontFamilyFallback: AppConst.fontFallback)),
        maxLines: 1,
        textDirection: TextDirection.ltr,
        textScaler: MediaQuery.textScalerOf(context),
      )..layout();
      maxText = math.max(maxText, tp.width);
      tp.dispose();
    }
    final iconW = widget.icon != null ? 20.0 : 0.0; // 图标 14 + 间距 6
    // 文案 + 图标位 + 文案↔箭头间距 4 + 箭头 16 + 横向 padding 20 + 描边 2
    return maxText + iconW + 42;
  }

  void _toggle() => _open ? _close() : _show();

  void _show() {
    final box = _triggerKey.currentContext!.findRenderObject() as RenderBox;
    final t = context.tokens;
    final dark = Theme.of(context).brightness == Brightness.dark;
    _entry = OverlayEntry(
      builder: (_) => Stack(children: [
        // 透明屏障:点外部收菜单
        Positioned.fill(
          child: GestureDetector(
            onTap: _close,
            behavior: HitTestBehavior.translucent,
            child: const SizedBox.expand(),
          ),
        ),
        CompositedTransformFollower(
          link: _link,
          showWhenUnlinked: false,
          // 菜单顶缘贴触发器底缘下方 4px,左右缘同宽对齐
          offset: Offset(0, box.size.height + 4),
          child: Align(
            alignment: Alignment.topLeft,
            // 底色画在 Material 上,InkWell 的 hover 墨水才有附着层
            child: Container(
              width: box.size.width,
              constraints: const BoxConstraints(maxHeight: 320),
              decoration: BoxDecoration(
                borderRadius: BorderRadius.circular(10),
                border: Border.all(
                    color: dark ? t.border : const Color(0xFFE3E7EE)),
                boxShadow: [
                  BoxShadow(
                    color: dark
                        ? Colors.black54
                        : const Color.fromRGBO(20, 30, 60, .16),
                    blurRadius: 24,
                    offset: const Offset(0, 6),
                  ),
                ],
              ),
              child: Material(
                color: t.surface,
                borderRadius: BorderRadius.circular(10),
                clipBehavior: Clip.antiAlias,
                child: Padding(
                  padding: const EdgeInsets.all(4),
                  child: SingleChildScrollView(
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        for (final (v, text) in widget.items) _item(t, v, text),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      ]),
    );
    Overlay.of(context).insert(_entry!);
    setState(() {}); // 触发器聚焦描边随菜单开合切换
  }

  Widget _item(AppTokens t, String v, String text) {
    final sel = v == widget.value;
    // 上下各 2px 空隙:相邻选中/悬停色块不互贴
    return SizedBox(
      height: 34,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 2),
        child: InkResponse(
          borderRadius: BorderRadius.circular(6),
          highlightShape: BoxShape.rectangle,
          hoverColor: t.primarySoft,
          splashColor: Colors.transparent,
          highlightColor: Colors.transparent,
          onTap: () {
            _close();
            widget.onSelected(v);
          },
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 8),
            decoration: sel
                ? BoxDecoration(
                    color: t.primarySoft, borderRadius: BorderRadius.circular(6))
                : null,
            child: Row(children: [
              Expanded(
                child: Text(
                  text,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 12.5,
                    fontWeight: sel ? FontWeight.w600 : FontWeight.w400,
                    color: sel ? t.primaryInk : t.ink,
                  ),
                ),
              ),
              if (sel) Icon(Icons.check, size: 14, color: t.primary),
            ]),
          ),
        ),
      ),
    );
  }

  void _close() {
    if (_entry == null) return;
    _entry!.remove();
    _entry = null;
    setState(() {}); // 触发器描边随菜单开合还原
  }

  @override
  void dispose() {
    _entry?.remove();
    _entry = null;
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return CompositedTransformTarget(
      link: _link,
      child: MouseRegion(
        cursor: SystemMouseCursors.click,
        child: GestureDetector(
          key: _triggerKey,
          behavior: HitTestBehavior.opaque,
          onTap: _toggle,
          child: Container(
            width: _triggerWidth,
            height: 34,
            padding: const EdgeInsets.symmetric(horizontal: 10),
            decoration: BoxDecoration(
              color: t.surface,
              // 打开时描边转主色,与输入框聚焦态同语义
              border: Border.all(color: _open ? t.primary : t.border),
              borderRadius: BorderRadius.circular(8),
            ),
            child: Row(
              children: [
                if (widget.icon != null) ...[
                  Icon(widget.icon, size: 14, color: t.dim),
                  const SizedBox(width: 6),
                ],
                Expanded(
                  child: Text(
                    widget.label,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12.5, color: t.ink),
                  ),
                ),
                Icon(Icons.expand_more, size: 16, color: t.faint),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
