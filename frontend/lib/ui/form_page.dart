import 'package:flutter/material.dart';

import '../theme.dart';
import 'feedback.dart';
import 'page_entrance.dart';

/// 面包屑一级:onTap 为空即当前级(粗体墨字,不可点);非空时可点,
/// 跳到对应层级(语义同返回钮;有未保存修改时由表单统一确认)。
class CrumbLevel {
  const CrumbLevel(this.label, {this.onTap});

  final String label;
  final VoidCallback? onTap;
}

/// CC Switch 式整页表单骨架:顶部返回钮+面包屑层级(父级可点跳层),
/// 中部一整幅白卡(居中身份头像 + 全宽字段分区),底部右对齐动作条
/// (取消/提交)。
/// 新建与编辑都内联在宿主页内容区(不推根路由,侧边栏保持可见),
/// 不再用居中弹窗——字段全宽铺开后长地址、JSON 参数不再挤在窄对话框里。
class FormPage extends StatelessWidget {
  const FormPage({
    super.key,
    required this.breadcrumbs,
    required this.child,
    required this.onCancel,
    required this.onSubmit,
    required this.submitLabel,
    this.submitEnabled = true,
    this.busy = false,
    this.avatar,
  });

  /// 面包屑层级,末级为当前页标题;前面各级带 onTap 跳层。
  final List<CrumbLevel> breadcrumbs;

  /// 白卡内的表单主体。
  final Widget child;

  /// 返回钮与取消钮共用:由表单检查未保存修改后决定是否离开。
  final VoidCallback onCancel;

  final VoidCallback? onSubmit;
  final String submitLabel;
  final bool submitEnabled;
  final bool busy;

  /// 卡顶居中的身份图标(如提供商头像),null 时不渲染。
  final Widget? avatar;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    // 进场淡入与主壳切页一致(CC Switch 式 0.5s):内联替换列表挂载时播一次。
    return PageEntrance(
      child: Scaffold(
      // 透明底:透出主壳内容区底色(亮模式纯白、暗模式 tokens.bg),
      // 与上一级列表页保持一致,不再自刷一层灰。
      backgroundColor: Colors.transparent,
      body: SafeArea(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 16, 24, 10),
              child: Row(
                children: [
                  _BackButton(onTap: onCancel),
                  const SizedBox(width: 12),
                  Expanded(child: _Breadcrumbs(levels: breadcrumbs)),
                ],
              ),
            ),
            Expanded(
              child: SingleChildScrollView(
                padding: const EdgeInsets.fromLTRB(24, 4, 24, 20),
                child: Container(
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(AppConst.radiusCard),
                  ),
                  padding: const EdgeInsets.fromLTRB(28, 26, 28, 26),
                  // 卡顶居中身份头像(CC Switch 式):彩色提供商图标给整幅
                  // 白卡一个色彩锚点,与列表行的头像视觉延续
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      if (avatar != null) ...[
                        Center(child: avatar!),
                        const SizedBox(height: 20),
                      ],
                      child,
                    ],
                  ),
                ),
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
              child: Row(
                children: [
                  const Spacer(),
                  TextButton(
                    onPressed: busy ? null : onCancel,
                    child: const Text('取消'),
                  ),
                  const SizedBox(width: 10),
                  BusyButton(
                    busy: busy,
                    onPressed: submitEnabled ? onSubmit : null,
                    child: Text(submitLabel),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
      ),
    );
  }
}

/// 顶栏返回钮:CC Switch 式圆角方框描边 + 左箭头。
class _BackButton extends StatelessWidget {
  const _BackButton({required this.onTap});

  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: onTap,
      child: Container(
        width: 34,
        height: 34,
        decoration: BoxDecoration(
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(10),
        ),
        child: Icon(Icons.arrow_back, size: 17, color: t.dim),
      ),
    );
  }
}

/// 面包屑行:斜杠分隔,父级灰字可点(hover 主题色+下划线),
/// 末级当前页粗体墨字不可点;过长时末级省略收缩。
class _Breadcrumbs extends StatelessWidget {
  const _Breadcrumbs({required this.levels});

  final List<CrumbLevel> levels;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final children = <Widget>[];
    for (var i = 0; i < levels.length; i++) {
      final lv = levels[i];
      if (i > 0) {
        children.add(Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8),
          child: Text('/', style: TextStyle(fontSize: 15, color: t.faint)),
        ));
      }
      final tap = lv.onTap;
      if (i == levels.length - 1 || tap == null) {
        children.add(Flexible(
          child: Text(
            lv.label,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(
              fontSize: 16,
              fontWeight: FontWeight.w700,
              color: t.ink,
            ),
          ),
        ));
      } else {
        children.add(_CrumbLink(label: lv.label, onTap: tap));
      }
    }
    return Row(children: children);
  }
}

/// 可点的父级标签:默认灰字,hover 变主题色并带下划线。
class _CrumbLink extends StatefulWidget {
  const _CrumbLink({required this.label, required this.onTap});

  final String label;
  final VoidCallback onTap;

  @override
  State<_CrumbLink> createState() => _CrumbLinkState();
}

class _CrumbLinkState extends State<_CrumbLink> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return MouseRegion(
      cursor: SystemMouseCursors.click,
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: Text(
          widget.label,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontSize: 15,
            color: _hover ? t.primaryInk : t.faint,
            decoration: _hover ? TextDecoration.underline : null,
            decorationColor: t.primaryInk,
          ),
        ),
      ),
    );
  }
}

/// label 在框上的字段(CC Switch 式):深色加粗 label + 下方全宽控件,
/// 与 FormSection/JsonField 的分区标题同一字号色深,整幅表单标签一致。
class LabeledField extends StatelessWidget {
  const LabeledField(
      {super.key, required this.label, required this.child, this.hint});

  final String label;
  final Widget child;

  /// 字段下方的小字说明:左对齐暗色,与 FormSection desc 同风格。
  /// 不用 InputDecoration.helperText——它随输入框内容内边距缩进,
  /// 视觉上像框内文字而非字段说明。
  final String? hint;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Padding(
          padding: const EdgeInsets.only(bottom: 6),
          child: Text(
            label,
            style: TextStyle(fontSize: 13.5, fontWeight: FontWeight.w600, color: t.ink),
          ),
        ),
        child,
        if (hint != null)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Text(hint!, style: TextStyle(fontSize: 12, color: t.faint)),
          ),
      ],
    );
  }
}

/// 双列字段行(CC Switch 式名称/备注排法):两列等宽,列间 18。
class FormRow2 extends StatelessWidget {
  const FormRow2(this.left, this.right, {super.key});

  final Widget left;
  final Widget right;

  @override
  Widget build(BuildContext context) => Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(child: left),
          const SizedBox(width: 18),
          Expanded(child: right),
        ],
      );
}

/// 表单内分区标题(CC Switch 式粗标题 + 灰说明),控件跟在下方。
class FormSection extends StatelessWidget {
  const FormSection({
    super.key,
    required this.title,
    this.desc,
    this.trailing,
    required this.child,
  });

  final String title;
  final String? desc;

  /// 标题行右侧控件(如「添加」钮)。
  final Widget? trailing;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Text(
              title,
              style: TextStyle(fontSize: 13.5, fontWeight: FontWeight.w600, color: t.ink),
            ),
            const Spacer(),
            if (trailing != null) ?trailing,
          ],
        ),
        if (desc != null) ...[
          const SizedBox(height: 3),
          Text(desc!, style: TextStyle(fontSize: 12, color: t.faint)),
        ],
        const SizedBox(height: 10),
        child,
      ],
    );
  }
}
