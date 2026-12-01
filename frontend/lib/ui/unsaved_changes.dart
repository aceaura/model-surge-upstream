import 'package:flutter/material.dart';

import '../theme.dart';
import 'dialog_band.dart';

/// 非路由导航的未保存守卫：整页表单内联在 IndexedStack 中，PopScope
/// 管不到侧边栏切页，所以由主壳在切页前询问当前表单是否允许离开。
typedef UnsavedLeaveGuard = Future<bool> Function();

class UnsavedChangesController {
  UnsavedLeaveGuard? _guard;

  void register(UnsavedLeaveGuard guard) => _guard = guard;

  void unregister(UnsavedLeaveGuard guard) {
    if (identical(_guard, guard)) _guard = null;
  }

  Future<bool> allowLeave() async => _guard?.call() ?? true;
}

class UnsavedChangesScope extends InheritedWidget {
  const UnsavedChangesScope({
    super.key,
    required this.controller,
    required super.child,
  });

  final UnsavedChangesController controller;

  static UnsavedChangesController? maybeOf(BuildContext context) {
    return context
        .dependOnInheritedWidgetOfExactType<UnsavedChangesScope>()
        ?.controller;
  }

  @override
  bool updateShouldNotify(UnsavedChangesScope oldWidget) =>
      controller != oldWidget.controller;
}

/// true=保存并离开，false=放弃修改并离开，null=取消离开、留在表单。
Future<bool?> showUnsavedChangesDialog(BuildContext context) {
  return showDialog<bool>(
    context: context,
    builder: (dialogContext) {
      final t = dialogContext.tokens;
      return AlertDialog(
        clipBehavior: Clip.antiAlias,
        titlePadding: EdgeInsets.zero,
        contentPadding: const EdgeInsets.fromLTRB(22, 16, 22, 4),
        actionsPadding: const EdgeInsets.fromLTRB(22, 14, 22, 17),
        title: DialogBand(
          title: '有未保存的修改',
          icon: Icons.error_outline,
          background: t.warnSoft,
          foreground: t.warnInk,
          onClose: () => Navigator.of(dialogContext).pop(),
        ),
        content: const Text('当前表单已修改，要先保存再离开吗？'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(),
            child: const Text('取消'),
          ),
          OutlinedButton(
            style: OutlinedButton.styleFrom(foregroundColor: t.danger),
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('放弃修改'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('保存'),
          ),
        ],
      );
    },
  );
}
