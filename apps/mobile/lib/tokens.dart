import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';

/// The design tokens; macOS has the same in Tokens.swift. Every colour, size and
/// duration of the app comes from here.
@immutable
class Palette {
  const Palette({
    required this.bg,
    required this.surface,
    required this.surfaceAlt,
    required this.outline,
    required this.text,
    required this.text2,
    required this.primary,
    required this.success,
    required this.warning,
    required this.error,
    required this.onColour,
    required this.tint,
  });

  final Color bg, surface, surfaceAlt, outline, text, text2, primary, success, warning, error, onColour;

  /// How strong a state colour is behind a notice: 12% light, 20% dark.
  final double tint;

  // State colours as text: every pair is at least 4.5:1 on bg and surface. On surfaceAlt
  // the light success and warning are 4.4:1, so they are used there for glyphs only.
  static const light = Palette(
    bg: Color(0xFFF6F7F9),
    surface: Color(0xFFFFFFFF),
    surfaceAlt: Color(0xFFEEF0F3),
    outline: Color(0xFFD5D9E0),
    text: Color(0xFF14181F),
    text2: Color(0xFF5B6472),
    primary: Color(0xFF1D5FD1),
    success: Color(0xFF15803D),
    warning: Color(0xFFB45309),
    error: Color(0xFFC62828),
    onColour: Color(0xFFFFFFFF),
    tint: 0.12,
  );

  static const dark = Palette(
    bg: Color(0xFF111418),
    surface: Color(0xFF1A1E24),
    surfaceAlt: Color(0xFF232830),
    outline: Color(0xFF343A44), // decorative only
    text: Color(0xFFE8EBF0),
    text2: Color(0xFFA3ACB9),
    primary: Color(0xFF7FB0FF),
    success: Color(0xFF4ADE80),
    warning: Color(0xFFFBBF24),
    error: Color(0xFFF87171),
    onColour: Color(0xFF0B1220),
    tint: 0.20,
  );

  static Palette of(BuildContext context) => Theme.of(context).brightness == Brightness.dark ? dark : light;

  /// The brand gradient, for the icon and the welcome mark only.
  static const brandTop = Color(0xFF1D71E3), brandBottom = Color(0xFF143F8E);
}

/// Spacing on a 4 point grid, radii, sizes.
abstract final class Sp {
  static const xs = 4.0, s = 8.0, m = 12.0, l = 16.0, xl = 20.0, xxl = 24.0, xxxl = 32.0;
  static const page = 20.0; // side padding of a page
}

abstract final class Radii {
  static const chip = 8.0, control = 12.0, card = 16.0, sheet = 28.0;
}

abstract final class Sizes {
  static const button = 48.0, statsRow = 44.0, settingsRow = 56.0, icon = 24.0, iconInline = 20.0, mark = 16.0, dot = 10.0;
  static const touch = 48.0;
  static const disc = 144.0, ring = 4.0, ringGap = 8.0; // the connect button
  static const maxNarrow = 520.0; // a page's content
  static const appColumn = 560.0; // the whole app, bars included, centred in a wider window
}

abstract final class Motion {
  static const press = Duration(milliseconds: 100), fast = Duration(milliseconds: 160), base = Duration(milliseconds: 240);
  static const state = Duration(milliseconds: 300), pulse = Duration(milliseconds: 600), spinner = Duration(milliseconds: 1200);
  static const reducedFade = Duration(milliseconds: 150);
  static const standard = Cubic(0.2, 0, 0, 1), exit = Cubic(0.4, 0, 1, 1);

  /// Whether the user asked for less movement.
  static bool reduced(BuildContext context) =>
      MediaQuery.maybeDisableAnimationsOf(context) ?? SchedulerBinding.instance.platformDispatcher.accessibilityFeatures.disableAnimations;
}

/// Type roles: Vazirmatn, size/weight/line height. Letter spacing is always 0, which
/// Persian needs.
abstract final class Typo {
  static const display = TextStyle(fontSize: 28, fontWeight: FontWeight.w600, fontVariations: w600, height: 1.3, letterSpacing: 0);
  static const title = TextStyle(fontSize: 22, fontWeight: FontWeight.w600, fontVariations: w600, height: 1.4, letterSpacing: 0);
  static const heading = TextStyle(fontSize: 17, fontWeight: FontWeight.w600, fontVariations: w600, height: 1.4, letterSpacing: 0);
  static const body = TextStyle(fontSize: 15, fontWeight: FontWeight.w400, fontVariations: w400, height: 1.6, letterSpacing: 0);
  static const label = TextStyle(fontSize: 14, fontWeight: FontWeight.w500, fontVariations: w500, height: 1.5, letterSpacing: 0);
  static const caption = TextStyle(fontSize: 12, fontWeight: FontWeight.w400, fontVariations: w400, height: 1.5, letterSpacing: 0);

  /// Tokens, keys and codes; always shown left to right.
  static const mono = TextStyle(fontFamily: 'monospace', fontSize: 13, height: 1.5, letterSpacing: 0);

  /// Digits of the same width, for values that change.
  static const tabular = [FontFeature.tabularFigures()];

  // Vazirmatn is a variable font: the weight is a position on its axis.
  static const w400 = [FontVariation('wght', 400)], w500 = [FontVariation('wght', 500)], w600 = [FontVariation('wght', 600)];

  /// [s] at another weight, on the axis too.
  static TextStyle weight(TextStyle s, FontWeight w) => s.copyWith(fontWeight: w, fontVariations: [FontVariation('wght', w.value.toDouble())]);
}

/// The theme built from the tokens, the same in both brightnesses.
ThemeData themeFor(Brightness b) {
  final p = b == Brightness.dark ? Palette.dark : Palette.light;
  final scheme = ColorScheme(
    brightness: b,
    primary: p.primary,
    onPrimary: p.onColour,
    primaryContainer: Color.alphaBlend(p.primary.withValues(alpha: p.tint), p.surface),
    onPrimaryContainer: p.text,
    secondary: p.primary,
    onSecondary: p.onColour,
    secondaryContainer: Color.alphaBlend(p.primary.withValues(alpha: p.tint), p.surface),
    onSecondaryContainer: p.text,
    tertiary: p.success,
    onTertiary: p.onColour,
    error: p.error,
    onError: p.onColour,
    surface: p.surface,
    onSurface: p.text,
    onSurfaceVariant: p.text2,
    surfaceContainerLowest: p.surface,
    surfaceContainerLow: p.surface,
    surfaceContainer: p.surface,
    surfaceContainerHigh: p.surfaceAlt,
    surfaceContainerHighest: p.surfaceAlt,
    outline: p.outline,
    outlineVariant: p.outline,
    shadow: Colors.black,
    inverseSurface: p.text,
    onInverseSurface: p.bg,
  );
  TextStyle on(TextStyle s, [Color? c]) => s.copyWith(color: c ?? p.text);
  final text = TextTheme(
    displaySmall: on(Typo.display),
    headlineLarge: on(Typo.display),
    headlineMedium: on(Typo.display),
    headlineSmall: on(Typo.title),
    titleLarge: on(Typo.title),
    titleMedium: on(Typo.heading),
    titleSmall: on(Typo.label),
    bodyLarge: on(Typo.body),
    bodyMedium: on(Typo.body),
    bodySmall: on(Typo.caption, p.text2),
    labelLarge: on(Typo.label),
    labelMedium: on(Typo.label),
    labelSmall: on(Typo.caption),
  );
  const shape = RoundedRectangleBorder(borderRadius: BorderRadius.all(Radius.circular(Radii.control)));
  const size = Size(64, Sizes.button);
  return ThemeData(
    useMaterial3: true,
    brightness: b,
    colorScheme: scheme,
    scaffoldBackgroundColor: p.bg,
    canvasColor: p.bg,
    fontFamily: 'Vazirmatn',
    textTheme: text,
    dividerTheme: DividerThemeData(color: p.outline, thickness: 1, space: 1),
    appBarTheme: AppBarTheme(
      backgroundColor: p.bg,
      surfaceTintColor: Colors.transparent,
      foregroundColor: p.text,
      elevation: 0,
      scrolledUnderElevation: 0,
      titleTextStyle: Typo.heading.copyWith(color: p.text, fontFamily: 'Vazirmatn'),
    ),
    cardTheme: CardThemeData(
      color: p.surface,
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      margin: EdgeInsets.zero,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.card), side: BorderSide(color: p.outline)),
    ),
    inputDecorationTheme: InputDecorationTheme(
      border: OutlineInputBorder(borderRadius: BorderRadius.circular(Radii.control)),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(Radii.control),
        borderSide: BorderSide(color: p.outline),
      ),
      contentPadding: const EdgeInsets.symmetric(horizontal: Sp.l, vertical: Sp.m),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(minimumSize: size, shape: shape, textStyle: Typo.label.copyWith(fontFamily: 'Vazirmatn')),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        minimumSize: size,
        shape: shape,
        side: BorderSide(color: p.outline),
        foregroundColor: p.primary,
        textStyle: Typo.label.copyWith(fontFamily: 'Vazirmatn'),
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        minimumSize: const Size(Sizes.touch, Sizes.touch),
        shape: shape,
        textStyle: Typo.label.copyWith(fontFamily: 'Vazirmatn'),
      ),
    ),
    segmentedButtonTheme: SegmentedButtonThemeData(
      style: SegmentedButton.styleFrom(
        minimumSize: const Size(0, 40),
        shape: shape,
        side: BorderSide(color: p.outline),
        selectedBackgroundColor: Color.alphaBlend(p.primary.withValues(alpha: p.tint), p.surface),
        selectedForegroundColor: p.text,
        textStyle: Typo.label.copyWith(fontFamily: 'Vazirmatn'),
      ),
    ),
    listTileTheme: ListTileThemeData(
      minVerticalPadding: Sp.s,
      minTileHeight: Sizes.settingsRow,
      iconColor: p.text2,
      titleTextStyle: Typo.body.copyWith(color: p.text, fontFamily: 'Vazirmatn'),
      subtitleTextStyle: Typo.caption.copyWith(color: p.text2, fontFamily: 'Vazirmatn'),
    ),
    switchTheme: SwitchThemeData(
      trackOutlineColor: WidgetStateProperty.resolveWith((s) => s.contains(WidgetState.selected) ? Colors.transparent : p.outline),
    ),
    bottomSheetTheme: BottomSheetThemeData(
      backgroundColor: p.surface,
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      modalElevation: 0,
      shape: const RoundedRectangleBorder(borderRadius: BorderRadius.vertical(top: Radius.circular(Radii.sheet))),
    ),
    dialogTheme: DialogThemeData(
      backgroundColor: p.surface,
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.card)),
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(color: p.primary, linearTrackColor: p.outline),
    sliderTheme: const SliderThemeData(trackHeight: 6),
  );
}
