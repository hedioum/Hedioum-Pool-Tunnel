import 'dart:math';
import 'dart:ui';

import 'package:flutter_test/flutter_test.dart';
import 'package:hedioum/tokens.dart';

double _lum(Color c) {
  double f(double v) => v <= 0.03928 ? v / 12.92 : pow((v + 0.055) / 1.055, 2.4).toDouble();
  return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b);
}

double contrast(Color a, Color b) {
  final x = _lum(a), y = _lum(b);
  return (max(x, y) + 0.05) / (min(x, y) + 0.05);
}

/// Every pair the app draws text with reaches 4.5:1 (WCAG AA for body text).
void main() {
  for (final (name, p) in [('light', Palette.light), ('dark', Palette.dark)]) {
    test('$name: text on every background', () {
      for (final bg in [p.bg, p.surface, p.surfaceAlt]) {
        expect(contrast(p.text, bg), greaterThanOrEqualTo(4.5));
        expect(contrast(p.text2, bg), greaterThanOrEqualTo(4.5));
        expect(contrast(p.primary, bg), greaterThanOrEqualTo(4.5));
      }
    });

    test('$name: state colours as text on the page and on cards', () {
      for (final c in [p.success, p.warning, p.error, p.primary]) {
        for (final bg in [p.bg, p.surface]) {
          expect(contrast(c, bg), greaterThanOrEqualTo(4.5), reason: '$c on $bg');
        }
        // The on-colour glyph on a state fill (the connected button, filled buttons).
        expect(contrast(p.onColour, c), greaterThanOrEqualTo(4.5), reason: 'on $c');
        // A notice: body text on the state colour's tint.
        final tint = Color.alphaBlend(c.withValues(alpha: p.tint), p.surface);
        expect(contrast(p.text, tint), greaterThanOrEqualTo(4.5));
      }
    });

    test('$name: icons and the off ring are visible', () {
      for (final c in [p.success, p.warning, p.error, p.primary]) {
        expect(contrast(c, p.surfaceAlt), greaterThanOrEqualTo(3));
      }
    });
  }
}
