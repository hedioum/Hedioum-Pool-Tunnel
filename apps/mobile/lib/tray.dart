import 'package:flutter/services.dart';

import 'desktop.dart';
import 'model.dart';
import 'text.dart';

/// The icon in the desktop's tray, drawn by linux/runner/my_application.cc and
/// windows/runner/flutter_window.cpp. It shows
/// whether the tunnel is on and offers Connect or Disconnect, Open and Quit window.
class Tray {
  Tray._(this._model);
  final Model _model;
  static const _channel = MethodChannel('hedioum');
  String? _sent;
  bool _quitting = false;

  static void attach(Model model) {
    final tray = Tray._(model);
    Desktop.handle('tray_toggle', (_) async {
      if (!model.busy) await model.toggle();
    });
    Desktop.handle('tray_shown', (_) => model.show(true));
    Desktop.handle('tray_hidden', (_) => model.show(false));
    model.addListener(tray._update);
    tray._update();
  }

  /// Tells the tray only what changed: every call asks the session bus about the tray.
  Future<void> _update() async {
    final m = _model, t = T(m.lang);
    // On Windows the installer replaces the window's own files: the window steps aside, and
    // the new service opens it again as the tray icon.
    if (Desktop.windows && m.status.update?.state == 'installing' && !_quitting) {
      _quitting = true;
      try {
        await _channel.invokeMethod<void>('quit');
      } on PlatformException {
        _quitting = false;
      } on MissingPluginException {
        _quitting = false;
      }
      return;
    }
    final on = m.status.state == 'connected';
    final args = {
      'on': on,
      'state': m.ready ? t.state(m.status.state) : 'Hedioum',
      'action': t.action(m.isOn),
      'open': t('Open Hedioum', 'باز کردن هدیوم'),
      'quit': t('Quit (the tunnel stays as it is)', 'خروج (تانل همان‌طور می‌ماند)'),
      'keep': m.prefs.keepInTray,
      'rtl': m.lang == 'fa',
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
