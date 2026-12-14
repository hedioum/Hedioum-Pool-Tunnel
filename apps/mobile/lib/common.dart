import 'package:flutter/material.dart';

import 'model.dart';
import 'text.dart';

const good = Color(0xFF28A745), warn = Color(0xFFE08600), bad = Color(0xFFD93A3A);

/// A page below the home page: rebuilt with the model, scrolls, never wider than is
/// comfortable to read.
class Sheet extends StatelessWidget {
  const Sheet({super.key, required this.model, required this.title, required this.children});
  final Model model;
  final String Function(T t) title;
  final List<Widget> Function(BuildContext context, T t) children;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: model,
    builder: (context, _) {
      final t = T(model.lang);
      return Scaffold(
        appBar: AppBar(title: Text(title(t))),
        body: SafeArea(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 520),
              child: ListView(
                keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
                padding: const EdgeInsets.fromLTRB(20, 8, 20, 24),
                children: children(context, t),
              ),
            ),
          ),
        ),
      );
    },
  );
}

class Notice extends StatelessWidget {
  const Notice(this.text, {super.key});
  final String text;

  @override
  Widget build(BuildContext context) => Container(
    width: double.infinity,
    margin: const EdgeInsets.symmetric(vertical: 6),
    padding: const EdgeInsets.all(12),
    decoration: BoxDecoration(color: warn.withValues(alpha: 0.13), borderRadius: BorderRadius.circular(12)),
    child: Text(text),
  );
}

/// Secondary text.
class Note extends StatelessWidget {
  const Note(this.text, {super.key, this.align});
  final String text;
  final TextAlign? align;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 4),
    child: Text(
      text,
      textAlign: align,
      style: Theme.of(context).textTheme.bodySmall?.copyWith(color: Theme.of(context).colorScheme.onSurfaceVariant, height: 1.5),
    ),
  );
}

/// Addresses, codes and tokens read from left to right in every language.
class Ltr extends StatelessWidget {
  const Ltr({super.key, required this.child});
  final Widget child;

  @override
  Widget build(BuildContext context) => Directionality(textDirection: TextDirection.ltr, child: child);
}

Future<R?> goTo<R>(BuildContext context, Widget page) => Navigator.of(context).push<R>(MaterialPageRoute(builder: (_) => page));
