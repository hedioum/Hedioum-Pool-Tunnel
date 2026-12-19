import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import 'model.dart';

/// The window on a Linux or Windows desktop. The service runs as root or as the local
/// system; everything else this window needs is done by the command line tool with the
/// user's own rights.
class Desktop {
  static bool get on => linux || windows;
  static bool get linux => defaultTargetPlatform == TargetPlatform.linux;
  static bool get windows => defaultTargetPlatform == TargetPlatform.windows;
  // See linux/runner/my_application.cc and windows/runner/flutter_window.cpp.
  static const _channel = MethodChannel('hedioum');
  static const _program = '/usr/bin/hedioum-client';
  static const socket = '/run/hedioum-client.sock';
  static const _maxFile = 64 * 1024;

  /// Whether a request goes through the tool rather than the service's socket. Dart cannot
  /// open the Windows service's named pipe, so there every request does.
  static bool viaTool(String? cmd) => windows || const {'add', 'share', 'server-check', 'server-setup', 'server-update', 'server-restart', 'diag'}.contains(cmd);

  /// Runs the tool: its output lines and its exit code. What it needs goes through stdin,
  /// never through the arguments, which every user of the computer can read.
  static Future<(Stream<String>, Future<int>)> _start(String command, List<int> input) async {
    if (windows) return _startHidden(command, input);
    final p = await Process.start(_program, [command]);
    unawaited(p.stderr.drain<void>());
    p.stdin.add(input);
    unawaited(p.stdin.close().catchError((_) {}));
    return (p.stdout.transform(utf8.decoder).transform(const LineSplitter()), p.exitCode);
  }

  static int _runs = 0;
  static final _lines = <int, StreamController<String>>{};

  /// Calls from the window's own code (the tray, a tool's output) share the one channel:
  /// each method has its handler here, so setting one never drops another.
  static final _handlers = <String, Future<void> Function(Object?)>{};

  static void handle(String method, Future<void> Function(Object? arguments) handler) {
    if (_handlers.isEmpty) {
      _channel.setMethodCallHandler((call) async {
        await _handlers[call.method]?.call(call.arguments);
        return null;
      });
    }
    _handlers[method] = handler;
  }

  /// On Windows the window starts the tool itself, next to its own program and without a
  /// console window, which Dart would flash up at every request.
  static (Stream<String>, Future<int>) _startHidden(String command, List<int> input) {
    if (_runs == 0) {
      handle('line', (a) async {
        final m = a as Map;
        _lines[m['id']]?.add(m['line'] as String);
      });
    }
    final id = ++_runs;
    final lines = StreamController<String>();
    _lines[id] = lines;
    final exit = _channel
        .invokeMethod<int>('run', {'id': id, 'command': command, 'input': Uint8List.fromList(input)})
        .then((code) => code ?? -1)
        .whenComplete(() => _lines.remove(id)?.close());
    return (lines.stream, exit);
  }

  static Stream<Map<String, dynamic>> ask(Map<String, dynamic> request) async* {
    final (lines, _) = await _start('ask', utf8.encode(jsonEncode(request)));
    await for (final line in lines) {
      yield jsonDecode(line);
    }
  }

  static Future<String> _run(String command, List<int> input) async {
    final (lines, exit) = await _start(command, input);
    final text = (await lines.toList()).join('\n');
    if (await exit != 0) throw PlatformException(code: command);
    return text;
  }

  /// Opens this window again with the program now installed, after this one has quit:
  /// a second copy that starts while this one runs only shows this one.
  static Future<void> relaunch() async {
    var exe = Platform.resolvedExecutable;
    if (exe.endsWith(' (deleted)')) exe = exe.substring(0, exe.length - ' (deleted)'.length);
    try {
      await Process.start('/bin/sh', ['-c', 'sleep 2; exec "\$0"', exe], mode: ProcessStartMode.detached);
    } on ProcessException {
      return;
    }
    exit(0);
  }

  /// Makes this user the owner of a running service. The system asks for the password.
  static Future<bool> takeOver() async {
    if (windows) {
      try {
        final (lines, exit) = await _start('take-over', const []);
        unawaited(lines.drain<void>());
        return await exit == 0;
      } on PlatformException {
        return false;
      }
    }
    try {
      final id = (await Process.run('id', ['-u'])).stdout.toString().trim();
      return (await Process.run('pkexec', [_program, 'install', '--uid', id])).exitCode == 0;
    } on ProcessException {
      return false;
    }
  }

  static String get _dir {
    final env = Platform.environment;
    if (windows) return '${env['APPDATA'] ?? '${env['USERPROFILE']}\\AppData\\Roaming'}\\Hedioum';
    return '${env['XDG_CONFIG_HOME'] ?? '${env['HOME']}/.config'}/hedioum';
  }

  static String get _sep => windows ? '\\' : '/';
  static File get _settings => File('$_dir${_sep}language');
  static File get prefs => File('$_dir${_sep}ui.json');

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

  /// Whether the window opens at login. On Windows it is the user's Run entry, which the
  /// window's own code keeps (windows/runner/flutter_window.cpp).
  static Future<bool> autostart() async {
    if (windows) {
      try {
        return await _channel.invokeMethod<bool>('autostart') ?? false;
      } on PlatformException {
        return false;
      } on MissingPluginException {
        return false;
      }
    }
    return _autostart.existsSync();
  }

  static Future<bool> setAutostart(bool on) async {
    if (windows) {
      try {
        return await _channel.invokeMethod<bool>('autostart', on) ?? false;
      } on PlatformException {
        return false;
      } on MissingPluginException {
        return false;
      }
    }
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
