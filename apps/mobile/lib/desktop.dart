import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import 'model.dart';

/// The window on a Linux desktop. The service runs as root; everything else this window
/// needs is done by the command line tool with the user's own rights.
class Desktop {
  static bool get on => defaultTargetPlatform == TargetPlatform.linux;
  static const _channel = MethodChannel('hedioum'); // see linux/runner/my_application.cc
  static const _program = '/usr/bin/hedioum-client';
  static const socket = '/run/hedioum-client.sock';
  static const _maxFile = 64 * 1024;

  /// Runs the tool. What it needs goes through stdin, never through the arguments, which
  /// every user of the computer can read.
  static Future<(Process, Stream<List<int>>)> _start(String command, List<int> input) async {
    final p = await Process.start(_program, [command]);
    unawaited(p.stderr.drain<void>());
    p.stdin.add(input);
    unawaited(p.stdin.close().catchError((_) {}));
    return (p, p.stdout);
  }

  static Stream<Map<String, dynamic>> ask(Map<String, dynamic> request) async* {
    final (_, out) = await _start('ask', utf8.encode(jsonEncode(request)));
    await for (final line in out.transform(utf8.decoder).transform(const LineSplitter())) {
      yield jsonDecode(line);
    }
  }

  static Future<String> _run(String command, List<int> input) async {
    final (p, out) = await _start(command, input);
    final text = await out.transform(utf8.decoder).join();
    if (await p.exitCode != 0) throw PlatformException(code: command);
    return text;
  }

  /// Makes this user the owner of a running service. The system asks for the password.
  static Future<bool> takeOver() async {
    try {
      final id = (await Process.run('id', ['-u'])).stdout.toString().trim();
      return (await Process.run('pkexec', [_program, 'install', '--uid', id])).exitCode == 0;
    } on ProcessException {
      return false;
    }
  }

  static String get _dir {
    final env = Platform.environment;
    return '${env['XDG_CONFIG_HOME'] ?? '${env['HOME']}/.config'}/hedioum';
  }

  static File get _settings => File('$_dir/language');
  static File get prefs => File('$_dir/ui.json');

  static Future<Object?> call(String name, Object? arguments) async {
    switch (name) {
      case 'copy':
        await Clipboard.setData(ClipboardData(text: arguments as String));
      case 'language':
        try {
          await _settings.parent.create(recursive: true);
          await _settings.writeAsString(arguments as String);
        } on FileSystemException {
          // It holds until the window closes.
        }
      case 'qr':
        return _run('qr', utf8.encode(arguments as String));
      case 'picture':
        final path = await _channel.invokeMethod<String>('open', true);
        return path == null ? null : _run('read-qr', await File(path).readAsBytes());
      case 'file':
        final path = await _channel.invokeMethod<String>('open', false);
        if (path == null) return null;
        final f = File(path);
        if (await f.length() > _maxFile) throw PlatformException(code: 'file');
        return utf8.decode(await f.readAsBytes(), allowMalformed: true);
      case 'save':
        final a = arguments as Map;
        final path = await _channel.invokeMethod<String>('save', a['name']);
        if (path == null) return false;
        await File(path).writeAsString(a['text']);
        return true;
    }
    return null;
  }

  /// Opening at login, as the desktop's autostart entry: only the tray icon, hidden.
  static File get _autostart {
    final env = Platform.environment;
    return File('${env['XDG_CONFIG_HOME'] ?? '${env['HOME']}/.config'}/autostart/com.hedioum.app.desktop');
  }

  static bool get autostart => _autostart.existsSync();

  static Future<bool> setAutostart(bool on) async {
    try {
      if (!on) {
        if (await _autostart.exists()) await _autostart.delete();
        return true;
      }
      await _autostart.parent.create(recursive: true);
      await _autostart.writeAsString('''[Desktop Entry]
Type=Application
Name=Hedioum
Exec=/usr/lib/hedioum-app/hedioum --hidden
Icon=com.hedioum.app
Terminal=false
NoDisplay=true
X-GNOME-Autostart-enabled=true
''');
      return true;
    } on FileSystemException {
      return false;
    }
  }

  static Future<PhoneState> state() async {
    try {
      final l = (await _settings.readAsString()).trim();
      return PhoneState(language: l == 'fa' || l == 'en' ? l : null);
    } on FileSystemException {
      return const PhoneState();
    }
  }
}
