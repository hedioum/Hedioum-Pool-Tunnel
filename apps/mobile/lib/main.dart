import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_localizations/flutter_localizations.dart';

import 'desktop.dart';
import 'model.dart';
import 'pages/home.dart';
import 'shots.dart';
import 'tokens.dart';
import 'tray.dart';

void main(List<String> args) {
  WidgetsFlutterBinding.ensureInitialized();
  if (args.contains('--shots')) {
    runShots(args); // pictures of every screen from made-up data; see shots.dart
    return;
  }
  LicenseRegistry.addLicense(() async* {
    yield LicenseEntryWithLineBreaks(['Vazirmatn'], await rootBundle.loadString('fonts/Vazirmatn-OFL.txt'));
  });
  final model = Model();
  if (Desktop.on) Tray.attach(model);
  runApp(HedioumApp(model: model, hidden: Desktop.on && args.contains('--hidden')));
}

class HedioumApp extends StatefulWidget {
  const HedioumApp({super.key, required this.model, this.home, this.mode = ThemeMode.system, this.hidden = false});
  final Model model;
  final Widget? home; // another first page, for pictures
  final ThemeMode mode;
  final bool hidden; // started at login: the tray icon only, until it is opened

  @override
  State<HedioumApp> createState() => _HedioumAppState();
}

class _HedioumAppState extends State<HedioumApp> {
  late final AppLifecycleListener _life;

  @override
  void initState() {
    super.initState();
    _life = AppLifecycleListener(
      onShow: () => widget.model.show(true),
      onHide: () => widget.model.show(false),
      onResume: widget.model.refreshPhone, // a permission dialog closed: it never hid the window
    );
    if (widget.home == null) widget.hidden ? widget.model.startHidden() : widget.model.show(true);
  }

  @override
  void dispose() {
    _life.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: widget.model,
    builder: (context, _) => MaterialApp(
      title: 'Hedioum',
      debugShowCheckedModeBanner: false,
      theme: themeFor(Brightness.light),
      darkTheme: themeFor(Brightness.dark),
      themeMode: widget.mode,
      locale: Locale(widget.model.lang),
      supportedLocales: const [Locale('en'), Locale('fa')],
      localizationsDelegates: GlobalMaterialLocalizations.delegates,
      home: widget.home ?? HomePage(widget.model),
      builder: (context, child) => AppColumn(child: child!),
    ),
  );
}

/// Every page, its app bar, dialogs and sheets in one column, centred in a window wider
/// than a phone, so the actions stay next to the content in both directions.
class AppColumn extends StatelessWidget {
  const AppColumn({super.key, required this.child});
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final media = MediaQuery.of(context);
    if (media.size.width <= Sizes.appColumn) return child;
    // What sizes itself by the screen sees the column.
    return ColoredBox(
      color: Palette.of(context).bg,
      child: Center(
        child: SizedBox(
          width: Sizes.appColumn,
          child: MediaQuery(data: media.copyWith(size: Size(Sizes.appColumn, media.size.height)), child: child),
        ),
      ),
    );
  }
}
