import 'dart:async';
import 'dart:io';
import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';

import 'desktop.dart';
import 'main.dart';
import 'model.dart';
import 'pages/add.dart';
import 'pages/apps.dart';
import 'pages/home.dart';
import 'pages/server.dart';
import 'pages/settings.dart';
import 'pages/share.dart';

/// Pictures of every screen for the documentation, made by the app itself from made-up
/// data: `hedioum --shots DIR --shots-name linux-ubuntu-24.04` on a desktop; on Android
/// see MainActivity (only adb can start it). Nothing reaches the service or the system:
/// the model talks to [DemoLink], and platform calls go to [Android.fake].
///
/// Each file is `NAME-LANG-THEME-NN-SCREEN-SIZE.png`, where SIZE is the frame the screen
/// was laid out in: compact and wide windows, the phone's own screen, or that screen
/// with 1.3× text.
Future<void> runShots(List<String> args, {String? outDir}) async {
  String? arg(String name) {
    final i = args.indexOf(name);
    return i >= 0 && i + 1 < args.length ? args[i + 1] : null;
  }

  final dir = outDir ?? arg('--shots') ?? 'shots';
  final only = arg('--shots-only'); // a part of the screen's name, to try one screen
  final name = arg('--shots-name') ?? (Desktop.on ? Platform.operatingSystem : 'android');
  Android.fake = _fake;
  final host = GlobalKey<_HostState>();
  runApp(_Host(key: host));
  await WidgetsBinding.instance.endOfFrame;
  final view = WidgetsBinding.instance.platformDispatcher.views.first;
  // On Android the window gets its size a moment after the first frame; a 0×0 frame
  // would paint nothing.
  for (var i = 0; i < 100 && view.physicalSize.isEmpty; i++) {
    await Future<void>.delayed(const Duration(milliseconds: 100));
  }
  if (view.physicalSize.isEmpty) throw StateError('the window has no size');
  final phone = view.physicalSize / view.devicePixelRatio;
  debugPrint('shots: ${phone.width}x${phone.height} at ${view.devicePixelRatio}x');
  final frames = Desktop.on
      ? const [_Frame('compact', Size(420, 820), 1), _Frame('wide', Size(1200, 800), 1)]
      : [_Frame('phone', phone, 1), _Frame('large-text', phone, 1.3)];
  await Directory(dir).create(recursive: true);
  final made = <String>[], failed = <String>[];
  for (final lang in const ['fa', 'en']) {
    for (final mode in const [ThemeMode.light, ThemeMode.dark]) {
      for (final frame in frames) {
        for (final (i, shot) in _shots.indexed) {
          if (shot.desktop != null && shot.desktop != Desktop.on) continue;
          if (only != null && !shot.screen.contains(only)) continue;
          final file = '$dir/$name-$lang-${mode.name}-${(i + 1).toString().padLeft(2, '0')}-${shot.screen}-${frame.name}.png';
          try {
            await host.currentState!.take(shot, lang, mode, frame, file);
            made.add(file);
          } catch (e, st) {
            // One screen that fails must not cost the others.
            failed.add('${file.split('/').last}: $e');
            debugPrint('shot $file: $e\n$st');
          }
        }
      }
    }
  }
  if (failed.isNotEmpty) await File('$dir/$name-failed.txt').writeAsString('${failed.join('\n')}\n');
  await File('$dir/$name-index.txt').writeAsString('${made.map((f) => f.split('/').last).join('\n')}\n');
  stdout.writeln('shots: ${made.length} pictures in $dir');
  if (Desktop.on) exit(0);
  Android.fake = null;
  await Android.call('shots_done', made.length); // the activity closes
}

/// What platform calls answer in the pictures.
Future<Object?> _fake(String name, Object? arguments) async => switch (name) {
  'qr' => _qr,
  'save' => true,
  'apps' => [
    for (final (id, n) in const [('org.telegram.messenger', 'Telegram'), ('com.instagram.android', 'Instagram'), ('ir.example.bank', 'Bank')])
      {'id': id, 'name': n, 'icon': Uint8List.fromList(_icon)},
  ],
  _ => null,
};

const _qr =
    '1111111001011111111\n1000001010010000001\n1011101001010111101\n1011101011010111101\n1011101000010111101\n'
    '1000001011010000001\n1111111010101111111\n0000000011000000000\n1101011100101010011\n0110100011010110100\n'
    '1011011101101011011\n0000000010110100100\n1111111001011010111\n1000001011101001000\n1011101000110110101\n'
    '1011101010001011010\n1011101001110100101\n1000001010101011010\n1111111001010110101';

// A 1×1 PNG, as app icons stand in for real ones.
final _icon = [
  137,
  80,
  78,
  71,
  13,
  10,
  26,
  10,
  0,
  0,
  0,
  13,
  73,
  72,
  68,
  82,
  0,
  0,
  0,
  1,
  0,
  0,
  0,
  1,
  8,
  6,
  0,
  0,
  0,
  31,
  21,
  196,
  137,
  0,
  0,
  0,
  13,
  73,
  68,
  65, //
  84,
  120,
  156,
  99,
  96,
  104,
  248,
  255,
  31,
  0,
  4,
  129,
  1,
  254,
  202,
  211,
  189,
  145,
  0,
  0,
  0,
  0,
  73,
  69,
  78,
  68,
  174,
  66,
  96,
  130,
];

class _Frame {
  const _Frame(this.name, this.size, this.text);
  final String name;
  final Size size;
  final double text;
}

/// One screen: the state it shows, the page, and what to do before the picture.
class _Shot {
  const _Shot(this.screen, this.status, this.page, {this.act, this.full = false, this.desktop, this.ready = true, this.stuck = false});
  final String screen;
  final Map<String, dynamic> Function() status;
  final Widget Function(Model m) page;
  final Future<void> Function(_Driver d, DemoLink link)? act;
  final bool full; // the whole page, however long, not only what fits
  final bool? desktop; // only on a desktop (true) or a phone (false)
  final bool ready, stuck;
}

final _shots = <_Shot>[
  _Shot('no-service', () => {}, HomePage.new, ready: false, stuck: true),
  _Shot('welcome', () => _status('disconnected', servers: false), HomePage.new),
  _Shot('add-server', () => _status('disconnected'), AddPage.new, act: (d, _) => d.enter(null, _demoToken)),
  _Shot('share-qr', () => _status('connected'), (m) => SharePage(m, m.status.active!)),
  _Shot('server-setup-form', () => _status('disconnected'), ServerPage.new, act: _fillServer),
  _Shot(
    'server-setup-working',
    () => _status('disconnected'),
    ServerPage.new,
    act: (d, l) async {
      l.hold('server-check', [
        {'step': 'connect'},
      ]);
      await _fillServer(d, l);
      await d.tap(_t(d, 'Continue', 'ادامه'));
    },
  ),
  _Shot(
    'server-setup-host-key',
    () => _status('disconnected'),
    ServerPage.new,
    act: (d, l) async {
      l.answer('server-check', {'done': true, 'fingerprint': 'SHA256:yT0kQ9yS3mH2y8b7p4cE5n1wR6uJ0aV2xL9fZ3dK8sM'});
      await _fillServer(d, l);
      await d.tap(_t(d, 'Continue', 'ادامه'));
    },
  ),
  _Shot(
    'server-setup-ready',
    () => _status('disconnected'),
    ServerPage.new,
    act: (d, l) async {
      l.answer('server-check', {'done': true, 'system': 'Ubuntu 24.04.3 LTS', 'moves_ssh': 2022});
      await _fillServer(d, l);
      await d.tap(_t(d, 'Continue', 'ادامه'));
    },
  ),
  _Shot(
    'server-setup-installing',
    () => _status('disconnected'),
    ServerPage.new,
    act: (d, l) async {
      l.answer('server-check', {'done': true, 'system': 'Ubuntu 24.04.3 LTS', 'moves_ssh': 2022});
      l.hold('server-setup', [
        {'step': 'download'},
        {'step': 'configure'},
      ]);
      await _fillServer(d, l);
      await d.tap(_t(d, 'Continue', 'ادامه'));
      await d.tap(_t(d, 'Install', 'نصب'));
    },
  ),
  _Shot(
    'server-setup-done',
    () => _status('disconnected'),
    ServerPage.new,
    act: (d, l) async {
      l.answer('server-check', {'done': true, 'system': 'Ubuntu 24.04.3 LTS', 'moves_ssh': 2022});
      l.answer('server-setup', {'done': true, 'token': _demoToken, 'cert': 'self-signed'});
      await _fillServer(d, l);
      await d.tap(_t(d, 'Continue', 'ادامه'));
      await d.tap(_t(d, 'Install', 'نصب'));
    },
  ),
  _Shot(
    'server-outdated',
    () => _status('disconnected'),
    ServerPage.new,
    act: (d, l) async {
      l.answer('server-check', {'done': true, 'token': _demoToken, 'outdated': true, 'installed': 'hedioum-tunnel v0.11.1'});
      await _fillServer(d, l);
      await d.tap(_t(d, 'Continue', 'ادامه'));
    },
  ),
  _Shot('home-disconnected', () => _status('disconnected'), HomePage.new),
  _Shot('home-connecting', () => _status('connecting'), HomePage.new),
  _Shot('home-connected', () => _status('connected'), HomePage.new),
  _Shot('home-connected-details', () => _status('connected'), (m) => HomePage(m, details: true), full: true),
  _Shot('servers-list', () => _status('connected'), HomePage.new, act: (d, _) => d.tap(_t(d, 'Frankfurt', 'Frankfurt'))),
  _Shot(
    'speed-test-confirm',
    () => _status('connected', speed: false),
    (m) => HomePage(m, details: true),
    act: (d, _) async {
      await d.show(_t(d, 'Speed test', 'تست سرعت'));
      await d.tapLast(_t(d, 'Speed test', 'تست سرعت'));
    },
  ),
  _Shot('speed-test-running', () => _status('connected', speed: true), (m) => HomePage(m, details: true), act: _toSpeed),
  _Shot('speed-test-result', () => _status('connected', speedDone: true), (m) => HomePage(m, details: true), act: _toSpeed),
  _Shot('reconnecting-locked', () => _status('reconnecting'), HomePage.new),
  _Shot('error-unreachable', () => _status('error', code: 'unreachable'), HomePage.new),
  _Shot('error-server-outdated', () => _status('connected', compat: 'update_server'), HomePage.new),
  _Shot('error-app-outdated', () => _status('connected', compat: 'update_app'), HomePage.new),
  _Shot('update-available', () => _status('disconnected', update: 'available'), HomePage.new),
  _Shot('update-confirm', () => _status('connected', update: 'available'), HomePage.new, desktop: true, act: (d, _) => d.tap(_t(d, 'Update', 'به‌روزرسانی'))),
  _Shot('update-rollback', () => _status('connected', update: 'rollback'), HomePage.new),
  _Shot('settings', () => _status('connected', update: 'current'), SettingsPage.new, full: true),
  _Shot('settings-update-available', () => _status('connected', update: 'available'), SettingsPage.new, act: (d, _) => d.show(_t(d, 'App', 'برنامه'))),
  for (final (preset, pipes, mbps) in const [('careful', 8, 40), ('balanced', 20, 0), ('fast', 30, 75)])
    _Shot(
      'speed-$preset',
      () => _status('connected', pipes: pipes, mbps: mbps),
      SettingsPage.new,
      act: _toSpeedSettings,
    ),
  _Shot('speed-warning', () => _status('connected', pipes: 30, mbps: 150), SettingsPage.new, act: _toSpeedSettings),
  _Shot(
    'speed-no-limit-confirm',
    () => _status('connected', pipes: 20, mbps: 0),
    SettingsPage.new,
    act: (d, _) async {
      await _toSpeedSettings(d, null);
      await d.tap(_t(d, 'No limit', 'بدون سقف'));
    },
  ),
  _Shot('speed-no-limit', () => _status('connected', pipes: 40, mbps: -1), SettingsPage.new, act: _toSpeedSettings),
  _Shot(
    'report-saved',
    () => _status('connected'),
    SettingsPage.new,
    act: (d, _) async {
      await d.show(_t(d, 'Save report', 'ذخیره‌ی گزارش'));
      await d.tap(_t(d, 'Save report', 'ذخیره‌ی گزارش'));
    },
  ),
  _Shot(
    'delete-server-confirm',
    () => _status('connected'),
    SettingsPage.new,
    act: (d, _) async {
      await d.show(_t(d, 'Servers', 'سرورها'));
      await d.tapIcon(Icons.delete_outline);
    },
  ),
  _Shot('protection', () => _status('connected'), ProtectionPage.new, desktop: false, full: true),
  _Shot('split-apps', () => _status('connected', apps: true), AppsPage.new, desktop: false),
  _Shot(
    'about-licenses',
    () => _status('connected'),
    SettingsPage.new,
    act: (d, _) async {
      await d.show(_t(d, 'Licenses', 'مجوزها'));
      await d.tap(_t(d, 'Licenses', 'مجوزها'));
    },
  ),
];

String _t(_Driver d, String en, String fa) => d.lang == 'fa' ? fa : en;

Future<void> _fillServer(_Driver d, DemoLink _) async {
  await d.enter(_t(d, 'Server address', 'آدرس سرور'), '198.51.100.24');
  await d.enter(_t(d, 'Password', 'رمز'), 'demo-password');
}

Future<void> _toSpeed(_Driver d, DemoLink _) => d.show(_t(d, 'Speed test', 'تست سرعت'));
Future<void> _toSpeedSettings(_Driver d, DemoLink? _) => d.show(_t(d, 'Speed', 'سرعت'));

// A token of the documentation ranges; it opens nothing.
const _demoToken = 'eyJ2IjoyLCJpcCI6IjE5OC41MS4xMDAuMjQiLCJhdXRoIjoiMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAiLCJlcHMiOnsidGxzIjo0NDN9fQ';

/// The service's answers for one screen.
Map<String, dynamic> _status(
  String state, {
  bool servers = true,
  String? code,
  String? compat,
  String? update,
  bool speed = false,
  bool speedDone = false,
  int pipes = 20,
  int mbps = 0,
  bool apps = false,
}) {
  final now = DateTime.now().millisecondsSinceEpoch ~/ 1000;
  final connected = state == 'connected';
  return {
    'state': state,
    'version': '0.12.0',
    'locked': state != 'disconnected' && state != 'error',
    if (code != null) ...{'code': code, 'error': 'no port of the server answers'},
    'active': servers ? 'fra' : null,
    'servers': [
      if (servers) ...[
        {'id': 'fra', 'name': 'Frankfurt', 'domain': 'panel.example.com', 'address': '198.51.100.24', 'setup': true},
        {'id': 'hel', 'name': 'Helsinki', 'address': '203.0.113.40'},
        {'id': 'ams', 'name': 'Amsterdam', 'address': '192.0.2.77'},
      ],
    ],
    'settings': {
      'kill_switch': true,
      'max_pipes': pipes,
      'pipe_mbps': mbps,
      'direct': ['example.ir', 'bank.example'],
      'update_check': 'daily',
      if (apps) ...{
        'apps': ['org.telegram.messenger'],
        'apps_mode': 'only',
      },
    },
    if (update != null)
      'update': {
        'enabled': true,
        'state': update == 'available' ? 'available' : 'current',
        'version': update == 'available' ? '0.12.1' : '',
        'checked': now - 600,
        if (update == 'rollback') ...{
          'rollback': {'to': '0.11.9'},
          'offer_rollback': true,
        },
      },
    if (compat != null)
      'server_version': {'protocol': 2, 'release': compat == 'update_server' ? '0.10.4' : '0.13.0', 'compat': compat}
    else if (connected)
      'server_version': {'protocol': 3, 'release': '0.13.1', 'latest': '0.13.1', 'owner': true},
    if (connected) ...{
      'exit_ip': '203.0.113.7',
      'cert': 'valid',
      'place': {'country': 'DE', 'city': 'Frankfurt am Main', 'network': 'Example Hosting GmbH'},
      'ping': {'server': 86, 'real': 142},
      'pipes': 8,
      'rx': 734003200,
      'tx': 81264640,
      'rx_packets': 612345,
      'tx_packets': 301222,
      'since': now - 4011,
      'reconnects': 1,
      'last_drop': now - 3000,
      'ports': [
        for (final (m, p, s, r) in const [
          ('tls', 443, 'up', ''),
          ('ssh', 22, 'up', ''),
          ('smtp', 587, 'up', ''),
          ('https-alt', 8443, 'unstable', 'handshake'),
          ('imaps', 993, 'down', 'silent'),
        ])
          {'mimic': m, 'port': p, 'state': s, 'pipes': s == 'up' ? 2 : 0, 'ping': s == 'down' ? null : 86, 'reason': r},
      ],
      if (speed) 'speed': {'running': true, 'phase': 'tunnel_down', 'line_down': 48.6, 'line_up': 11.2, 'tunnel_down': 0},
      if (speedDone) 'speed': {'done': now - 30, 'line_down': 48.6, 'line_up': 11.2, 'tunnel_down': 41.3, 'tunnel_up': 9.8},
    },
  };
}

/// The service, as the pictures need it: every request gets the screen's status, and
/// the steps of a server setup come from [answer] or stay pending after [hold].
class DemoLink implements Link {
  DemoLink(this.status);
  final Map<String, dynamic> status;
  final _streams = <String, Stream<Map<String, dynamic>> Function()>{};

  void answer(String cmd, Map<String, dynamic> last) => _streams[cmd] = () => Stream.value(last);

  void hold(String cmd, List<Map<String, dynamic>> steps) => _streams[cmd] = () async* {
    for (final s in steps) {
      yield s;
    }
    await Completer<void>().future; // still working when the picture is taken
  };

  @override
  Stream<Map<String, dynamic>> ask(Map<String, dynamic> request) {
    final s = _streams[request['cmd']];
    if (s != null) return s();
    return Stream.value({
      'ok': true,
      'status': status,
      if (request['cmd'] == 'diag') 'text': 'demo report',
      if (request['cmd'] == 'share') ...{'share': _demoToken, if (request['plain'] != true) 'passcode': '482 913'},
    });
  }
}

class _Host extends StatefulWidget {
  const _Host({super.key});
  @override
  State<_Host> createState() => _HostState();
}

class _HostState extends State<_Host> {
  final _boundary = GlobalKey();
  Widget _content = const SizedBox();
  Size _size = const Size(400, 800);
  double _text = 1;

  Future<void> take(_Shot shot, String lang, ThemeMode mode, _Frame frame, String file) async {
    final link = DemoLink(shot.status());
    final m = Model(link: link, status: Status(link.status), language: lang)
      ..ready = shot.ready
      ..stuck = shot.stuck;
    final view = MediaQueryData.fromView(View.of(context));
    setState(() {
      _size = frame.size;
      _text = frame.text;
      _content = HedioumApp(key: UniqueKey(), model: m, home: shot.page(m), mode: mode);
    });
    final d = _Driver(lang);
    await d.settle();
    await shot.act?.call(d, link);
    await d.settle();
    if (shot.full) {
      // A long list knows its length only once built, so grow until nothing is left.
      for (var n = 0; n < 5; n++) {
        final extra = d.scrollExtent();
        if (extra < 1 || _size.height >= 5000) break;
        setState(() => _size = Size(_size.width, (_size.height + extra).clamp(0, 5000)));
        await d.settle(200);
      }
    }
    final ratio = view.devicePixelRatio < 2 ? 2.0 : view.devicePixelRatio;
    final b = _boundary.currentContext!.findRenderObject()! as RenderRepaintBoundary;
    final image = await b.toImage(pixelRatio: ratio);
    try {
      final png = await image.toByteData(format: ui.ImageByteFormat.png);
      await File(file).writeAsBytes(png!.buffer.asUint8List());
    } finally {
      image.dispose();
    }
  }

  @override
  Widget build(BuildContext context) {
    final view = MediaQueryData.fromView(View.of(context));
    return ColoredBox(
      color: const Color(0xFF808080),
      child: FittedBox(
        child: SizedBox.fromSize(
          size: _size,
          child: MediaQuery(
            data: view.copyWith(
              size: _size,
              textScaler: TextScaler.linear(_text),
              padding: Desktop.on ? EdgeInsets.zero : view.padding,
              viewPadding: Desktop.on ? EdgeInsets.zero : view.viewPadding,
              viewInsets: EdgeInsets.zero,
            ),
            child: RepaintBoundary(key: _boundary, child: _content),
          ),
        ),
      ),
    );
  }
}

/// Taps and types the way a person would, by what the screen shows.
class _Driver {
  _Driver(this.lang);
  final String lang;
  static var _pointer = 1 << 20;

  Future<void> settle([int ms = 350]) async {
    await Future<void>.delayed(Duration(milliseconds: ms));
    await WidgetsBinding.instance.endOfFrame;
  }

  /// The last element in paint order that [test] accepts: on top, in the newest route.
  Element? _find(bool Function(Widget w) test) {
    Element? last;
    void visit(Element e) {
      if (test(e.widget)) last = e;
      e.visitChildren(visit);
    }

    WidgetsBinding.instance.rootElement?.visitChildren(visit);
    return last;
  }

  static bool _text(Widget w, String s) => (w is Text && (w.data == s || w.textSpan?.toPlainText() == s)) || (w is RichText && w.text.toPlainText() == s);

  Element _need(String what, bool Function(Widget w) test) {
    final e = _find(test);
    if (e == null) throw StateError('not on the screen: $what');
    return e;
  }

  Future<void> _tapElement(Element e) async {
    final box = e.renderObject! as RenderBox;
    final at = box.localToGlobal(box.size.center(Offset.zero));
    final id = _pointer++;
    GestureBinding.instance.handlePointerEvent(PointerDownEvent(pointer: id, position: at));
    await Future<void>.delayed(const Duration(milliseconds: 40));
    GestureBinding.instance.handlePointerEvent(PointerUpEvent(pointer: id, position: at));
    await settle();
  }

  Future<void> tap(String text) => _tapElement(_need(text, (w) => _text(w, text)));

  /// The last of several with this text, such as a dialog's button over the page's.
  Future<void> tapLast(String text) => tap(text);

  Future<void> tapIcon(IconData icon) => _tapElement(_need('$icon', (w) => w is Icon && w.icon == icon));

  /// Types into the field labelled [label], or into the first field when it is null.
  Future<void> enter(String? label, String text) async {
    Element? e;
    if (label == null) {
      void visit(Element x) {
        if (e != null) return;
        if (x.widget is TextField) {
          e = x;
          return;
        }
        x.visitChildren(visit);
      }

      WidgetsBinding.instance.rootElement?.visitChildren(visit);
    } else {
      e = _find((w) => w is TextField && w.decoration?.labelText == label);
    }
    if (e == null) throw StateError('no field $label');
    final f = e!.widget as TextField;
    if (f.controller == null) throw StateError('field $label has no controller');
    f.controller!.text = text;
    await settle(200);
  }

  /// Scrolls until [text] is near the top. A long list builds only what it shows, so it
  /// moves down a screen at a time until the text is there.
  Future<void> show(String text) async {
    for (var tries = 0; tries < 30; tries++) {
      final e = _find((w) => _text(w, text));
      if (e != null) {
        await Scrollable.ensureVisible(e, alignment: 0.05);
        await settle(250);
        return;
      }
      final p = _list();
      if (p == null || p.pixels >= p.maxScrollExtent) break;
      p.jumpTo((p.pixels + p.viewportDimension * 0.8).clamp(0, p.maxScrollExtent));
      await settle(80);
    }
    throw StateError('not on the screen: $text');
  }

  /// The page's longest vertical list.
  ScrollPosition? _list() {
    ScrollPosition? best;
    void visit(Element e) {
      if (e is StatefulElement && e.state is ScrollableState) {
        final p = (e.state as ScrollableState).position;
        if (p.axis == Axis.vertical && p.hasContentDimensions && (best == null || p.maxScrollExtent > best!.maxScrollExtent)) best = p;
      }
      e.visitChildren(visit);
    }

    WidgetsBinding.instance.rootElement?.visitChildren(visit);
    return best;
  }

  /// How much more the page's list would need to show all of it.
  double scrollExtent() => _list()?.maxScrollExtent ?? 0;
}
