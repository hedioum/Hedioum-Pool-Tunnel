import 'package:flutter/services.dart';

import 'model.dart';
import 'text.dart';

/// The icon in the desktop's tray, drawn by linux/runner/my_application.cc. It shows
/// whether the tunnel is on and offers Connect or Disconnect, Open and Quit window.
class Tray {
  Tray._(this._model);
  final Model _model;
  static const _channel = MethodChannel('hedioum');
  String? _sent;

  static void attach(Model model) {
    final tray = Tray._(model);
    _channel.setMethodCallHandler((call) async {
      switch (call.method) {
        case 'tray_toggle':
          if (!model.busy) await model.toggle();
        case 'tray_shown':
          await model.show(true);
        case 'tray_hidden':
          await model.show(false);
      }
      return null;
    });
    model.addListener(tray._update);
    tray._update();
  }

  /// Tells the tray only what changed: every call asks the session bus about the tray.
  Future<void> _update() async {
    final m = _model, t = T(m.lang);
    final on = m.status.state == 'connected';
    final args = {
      'on': on,
      'state': m.ready ? t.state(m.status.state) : 'Hedioum',
      'action': t.action(m.isOn),
      'open': t('Open Hedioum', 'باز کردن هدیوم'),
      'quit': t('Quit (the tunnel stays as it is)', 'خروج (تانل همان‌طور می‌ماند)'),
      'keep': m.prefs.keepInTray,
    };
    final key = args.toString();
    if (key == _sent) return;
    _sent = key;
    try {
      final shown = await _channel.invokeMethod<bool>('tray', args) ?? false;
      if (shown != m.trayShown) m.setTrayShown(shown);
    } on PlatformException {
      // An older window without a tray.
    } on MissingPluginException {
      // Not on a desktop.
    }
  }
}
