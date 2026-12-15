import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_localizations/flutter_localizations.dart';

import 'model.dart';
import 'pages/home.dart';
import 'tokens.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  LicenseRegistry.addLicense(() async* {
    yield LicenseEntryWithLineBreaks(['Vazirmatn'], await rootBundle.loadString('fonts/Vazirmatn-OFL.txt'));
  });
  runApp(HedioumApp(model: Model()));
}

class HedioumApp extends StatefulWidget {
  const HedioumApp({super.key, required this.model, this.home, this.mode = ThemeMode.system});
  final Model model;
  final Widget? home; // another first page, for pictures
  final ThemeMode mode;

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
    if (widget.home == null) widget.model.show(true);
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
    ),
  );
}
