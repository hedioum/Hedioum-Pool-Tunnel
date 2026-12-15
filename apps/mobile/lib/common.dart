import 'package:flutter/material.dart';

import 'model.dart';
import 'text.dart';
import 'tokens.dart';

/// A page below the home page: rebuilt with the model, scrolls, never wider than is
/// comfortable to read. [bottom] stays above the keyboard and the end of the list.
class Sheet extends StatelessWidget {
  const Sheet({super.key, required this.model, required this.title, required this.children, this.bottom});
  final Model model;
  final String Function(T t) title;
  final List<Widget> Function(BuildContext context, T t) children;
  final Widget Function(BuildContext context, T t)? bottom;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: model,
    builder: (context, _) {
      final t = T(model.lang);
      final end = bottom?.call(context, t);
      return Scaffold(
        appBar: AppBar(title: Text(title(t))),
        body: SafeArea(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: Sizes.maxNarrow),
              child: Column(
                children: [
                  Expanded(
                    child: ListView(
                      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
                      padding: const EdgeInsets.fromLTRB(Sp.page, Sp.s, Sp.page, Sp.xxl),
                      children: children(context, t),
                    ),
                  ),
                  if (end != null)
                    DecoratedBox(
                      decoration: BoxDecoration(
                        color: Palette.of(context).bg,
                        border: Border(top: BorderSide(color: Palette.of(context).outline)),
                      ),
                      child: Padding(padding: const EdgeInsets.fromLTRB(Sp.page, Sp.m, Sp.page, Sp.m), child: end),
                    ),
                ],
              ),
            ),
          ),
        ),
      );
    },
  );
}

enum NoticeKind { error, warning, info }

/// A message with a tint and an icon: an error, a warning, or information.
class Notice extends StatelessWidget {
  const Notice(this.text, {super.key, this.kind = NoticeKind.warning, this.action, this.onAction, this.onDismiss, this.onTap, this.icon});
  final String text;
  final NoticeKind kind;
  final String? action;
  final VoidCallback? onAction, onDismiss, onTap;
  final IconData? icon;

  @override
  Widget build(BuildContext context) {
    final p = Palette.of(context);
    final c = switch (kind) {
      NoticeKind.error => p.error,
      NoticeKind.warning => p.warning,
      NoticeKind.info => p.primary,
    };
    final glyph =
        icon ??
        switch (kind) {
          NoticeKind.error => Icons.error_outline,
          NoticeKind.warning => Icons.warning_amber_rounded,
          NoticeKind.info => Icons.info_outline,
        };
    final dismiss = MaterialLocalizations.of(context).closeButtonTooltip;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: Sp.xs + 2),
      child: Material(
        color: Color.alphaBlend(c.withValues(alpha: p.tint), p.surface),
        borderRadius: BorderRadius.circular(Radii.control),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsetsDirectional.fromSTEB(Sp.m, Sp.m, Sp.m, Sp.m),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Padding(
                  padding: const EdgeInsets.only(top: 2),
                  child: Icon(glyph, size: Sizes.iconInline, color: c),
                ),
                const SizedBox(width: Sp.m),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(text, style: Typo.weight(Typo.label, FontWeight.w400).copyWith(height: 1.6, color: p.text)),
                      if (action != null)
                        Align(
                          alignment: AlignmentDirectional.centerEnd,
                          child: TextButton(onPressed: onAction, child: Text(action!)),
                        ),
                    ],
                  ),
                ),
                if (onDismiss != null)
                  IconButton(
                    visualDensity: VisualDensity.compact,
                    icon: Icon(Icons.close, size: Sizes.iconInline, color: p.text2),
                    tooltip: dismiss,
                    onPressed: onDismiss,
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Secondary text.
class Note extends StatelessWidget {
  const Note(this.text, {super.key, this.align});
  final String text;
  final TextAlign? align;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: Sp.xs),
    child: Text(text, textAlign: align, style: Typo.caption.copyWith(color: Palette.of(context).text2)),
  );
}

/// A card: surface on the page, a thin outline, no shadow.
class Panel extends StatelessWidget {
  const Panel({super.key, required this.child, this.onTap, this.padding = const EdgeInsets.all(Sp.l)});
  final Widget child;
  final VoidCallback? onTap;
  final EdgeInsetsGeometry padding;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.only(bottom: Sp.m),
    child: Card(
      clipBehavior: Clip.antiAlias,
      child: onTap == null
          ? Padding(padding: padding, child: child)
          : InkWell(
              onTap: onTap,
              child: Padding(padding: padding, child: child),
            ),
    ),
  );
}

/// A settings section: a small header above a card of rows with inset dividers.
class Group extends StatelessWidget {
  const Group({super.key, required this.title, required this.children});
  final String title;
  final List<Widget> children;

  @override
  Widget build(BuildContext context) {
    final p = Palette.of(context);
    final rows = <Widget>[];
    for (final c in children) {
      if (rows.isNotEmpty) rows.add(const Divider(indent: Sp.l, endIndent: Sp.l));
      rows.add(c);
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsetsDirectional.fromSTEB(Sp.xs, Sp.l, Sp.xs, Sp.s),
          child: Text(title, style: Typo.weight(Typo.caption, FontWeight.w600).copyWith(color: p.text2)),
        ),
        Card(
          clipBehavior: Clip.antiAlias,
          child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: rows),
        ),
      ],
    );
  }
}

/// Shows or hides [child] with a short height and fade change.
class Reveal extends StatelessWidget {
  const Reveal({super.key, required this.show, required this.child});
  final bool show;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final d = Motion.reduced(context) ? Motion.reducedFade : const Duration(milliseconds: 200);
    return AnimatedSize(
      duration: d,
      curve: Motion.standard,
      alignment: AlignmentDirectional.topStart,
      child: AnimatedSwitcher(
        duration: d,
        child: show ? KeyedSubtree(key: const ValueKey(true), child: child) : const SizedBox(key: ValueKey(false), width: double.infinity),
      ),
    );
  }
}

/// A card that comes in with a fade and a short slide, after [index] others.
class Arrive extends StatefulWidget {
  const Arrive({super.key, required this.index, required this.child});
  final int index;
  final Widget child;

  @override
  State<Arrive> createState() => _ArriveState();
}

class _ArriveState extends State<Arrive> with SingleTickerProviderStateMixin {
  late final _c = AnimationController(vsync: this, duration: Motion.base);

  @override
  void initState() {
    super.initState();
    Future.delayed(Duration(milliseconds: 40 * widget.index), () {
      if (mounted) _c.forward();
    });
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    if (Motion.reduced(context)) return widget.child;
    final a = CurvedAnimation(parent: _c, curve: Motion.standard);
    return FadeTransition(
      opacity: a,
      child: AnimatedBuilder(
        animation: a,
        builder: (_, child) => Transform.translate(offset: Offset(0, 8 * (1 - a.value)), child: child),
        child: widget.child,
      ),
    );
  }
}

/// Addresses, codes and tokens read from left to right in every language.
class Ltr extends StatelessWidget {
  const Ltr({super.key, required this.child});
  final Widget child;

  @override
  Widget build(BuildContext context) => Directionality(textDirection: TextDirection.ltr, child: child);
}

/// The two languages as a two-part switch, each written in its own language.
class LanguageSwitch extends StatelessWidget {
  const LanguageSwitch(this.model, {super.key});
  final Model model;

  @override
  Widget build(BuildContext context) => SegmentedButton<String>(
    showSelectedIcon: false,
    segments: const [
      ButtonSegment(value: 'fa', label: Text('فارسی')),
      ButtonSegment(value: 'en', label: Text('English')),
    ],
    selected: {model.lang},
    onSelectionChanged: (l) => model.setLanguage(l.first),
  );
}

Future<R?> goTo<R>(BuildContext context, Widget page) => Navigator.of(context).push<R>(MaterialPageRoute(builder: (_) => page));
