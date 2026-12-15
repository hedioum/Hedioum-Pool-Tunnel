import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hedioum/main.dart';
import 'package:hedioum/model.dart';
import 'package:hedioum/pages/add.dart';
import 'package:hedioum/pages/apps.dart';
import 'package:hedioum/pages/home.dart';
import 'package:hedioum/pages/server.dart';
import 'package:hedioum/pages/settings.dart';
import 'package:hedioum/pages/share.dart';
import 'package:hedioum/text.dart';

/// Answers like the service and remembers what it was asked.
class FakeLink implements Link {
  FakeLink(this.answers);
  final Map<String, List<Map<String, dynamic>>> answers;
  final asked = <Map<String, dynamic>>[];

  @override
  Stream<Map<String, dynamic>> ask(Map<String, dynamic> request) {
    asked.add(request);
    return Stream.fromIterable(
      answers[request['cmd']] ??
          [
            {'ok': true},
          ],
    );
  }
}

Map<String, dynamic> status(String state) => {
  'state': state,
  'locked': state != 'disconnected',
  'active': 'a',
  'servers': [
    {'id': 'a', 'name': 'A server with a long name to see it cut off', 'domain': 'panel.example.com'},
    {'id': 'b', 'name': 'B'},
  ],
  'settings': {
    'kill_switch': true,
    'max_pipes': 20,
    'direct': ['example.com'],
  },
  if (state == 'connected') ...{
    'exit_ip': '203.0.113.7',
    'cert': 'valid',
    'place': {'country': 'DE', 'city': 'Frankfurt am Main', 'network': 'Example Hosting GmbH & Co. International KG'},
    'ping': {'server': 148, 'real': 163},
    'pipes': 8,
    'rx': 734000000,
    'tx': 81000000,
    'rx_packets': 612345,
    'tx_packets': 301222,
    'since': DateTime.now().millisecondsSinceEpoch ~/ 1000 - 4011,
    'last_drop': 1765700000,
    'reconnects': 2,
    'speed': {'running': true, 'phase': 'tunnel_down', 'line_down': 412.5, 'line_up': 88.25, 'tunnel_down': 0},
    'ports': [
      for (final (m, p, s, r) in [('ssh', 22, 'up', ''), ('smtp', 587, 'down', 'silent'), ('https-alt', 8443, 'unstable', 'handshake')])
        {'mimic': m, 'port': p, 'state': s, 'pipes': 1, 'ping': 148, 'reason': r},
    ],
  },
};

void main() {
  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(
      const MethodChannel('hedioum'),
      (c) async => switch (c.method) {
        'qr' => '101\n010\n101',
        'apps' => <Object?>[],
        'system' => <String, Object?>{},
        _ => null,
      },
    );
  });

  // An overflow fails a test by itself, so showing every page in a small window with
  // large text is the check.
  for (final lang in ['en', 'fa']) {
    for (final size in [const Size(320, 560), const Size(800, 360)]) {
      testWidgets('every page fits, $lang, ${size.width.toInt()}x${size.height.toInt()}', (tester) async {
        tester.view.physicalSize = size;
        tester.view.devicePixelRatio = 1;
        tester.platformDispatcher.textScaleFactorTestValue = 1.5;
        addTearDown(tester.view.reset);
        addTearDown(tester.platformDispatcher.clearAllTestValues);
        final share = FakeLink({
          'share': [
            {'ok': true, 'share': 'A' * 220, 'passcode': '7KQ2-M9XT-4HBN'},
          ],
        });
        for (final state in ['disconnected', 'connecting', 'connected', 'reconnecting', 'error']) {
          final m = Model(
            link: share,
            status: Status(status(state)),
            language: lang,
            phone: const PhoneState(batteryFree: false, lockdown: true),
          );
          for (final page in [
            HomePage(m, details: true),
            AddPage(m),
            SettingsPage(m),
            ProtectionPage(m),
            ServerPage(m),
            AppsPage(m),
            SharePage(m, m.status.active!),
          ]) {
            await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: page));
            await tester.pump(const Duration(milliseconds: 100));
            for (var i = 0; i < 8; i++) {
              await tester.drag(find.byType(Scrollable).first, const Offset(0, -300), warnIfMissed: false);
              await tester.pump();
            }
          }
        }
        final empty = Model(link: share, status: Status({}), language: lang);
        await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: empty, home: HomePage(empty)));
        await tester.pump();
      });
    }
  }

  testWidgets('a shared server asks for its code and sends it', (tester) async {
    final link = FakeLink({
      'add': [
        {'ok': false, 'code': 'bad_code', 'error': 'x'},
      ],
    });
    final m = Model(link: link, status: Status({}), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: AddPage(m)));
    final text = 'A' * 100;
    await tester.enterText(find.byType(TextField).first, text);
    await tester.pump();
    await tester.enterText(find.widgetWithText(TextField, 'Code'), '7KQ2-M9XT-4HBN');
    await tester.pump();
    await tester.ensureVisible(find.text('Save'));
    await tester.tap(find.text('Save'));
    await tester.pumpAndSettle();
    expect(link.asked.single, {'cmd': 'add', 'name': '', 'token': text, 'code': '7KQ2-M9XT-4HBN'});
    expect(find.textContaining('does not open this text'), findsOneWidget);
  });

  testWidgets('setting up a server shows its key before the login is sent', (tester) async {
    // Leaving a stream early completes outside the test's own clock.
    Future<void> answered() async {
      await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 50)));
      await tester.pumpAndSettle();
    }

    final link = FakeLink({
      'server-check': [
        {'done': true, 'fingerprint': 'SHA256:abc'},
      ],
    });
    final m = Model(link: link, status: Status({}), language: 'en');
    tester.view.physicalSize = const Size(500, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(HedioumApp(model: m, home: ServerPage(m)));
    await tester.enterText(find.widgetWithText(TextField, 'Server address'), '203.0.113.7');
    await tester.enterText(find.widgetWithText(TextField, 'Password').last, 'secret');
    await tester.pump();
    await tester.tap(find.text('Continue'));
    await answered();
    expect(find.text('SHA256:abc'), findsOneWidget);
    link.answers['server-check'] = [
      {'done': true, 'system': 'Debian 12', 'moves_ssh': 2022},
    ];
    await tester.tap(find.text('Continue'));
    await answered();
    expect((link.asked.last['login'] as Map)['host_key'], 'SHA256:abc');
    expect(find.text('Debian 12'), findsOneWidget);
    link.answers['server-setup'] = [
      {'step': 'download'},
      {'done': true, 'code': 'setup_reverted', 'error': 'why'},
    ];
    await tester.tap(find.text('Install'));
    await answered();
    expect(find.textContaining('it was undone'), findsOneWidget);
  });

  testWidgets('the speed test starts, shows both figures and stops', (tester) async {
    final link = FakeLink({});
    final done = status('connected')
      ..['speed'] = {'line_down': 412.5, 'line_up': 88.25, 'tunnel_down': 95.1, 'tunnel_up': 30, 'done': 1765700000};
    final m = Model(link: link, status: Status(done), language: 'en');
    tester.view.physicalSize = const Size(500, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m)));
    expect(find.text('↓ \u2066413 Mbit/s\u2069   ↑ \u206688.3 Mbit/s\u2069'), findsOneWidget);
    expect(find.text('↓ \u206695.1 Mbit/s\u2069   ↑ \u206630.0 Mbit/s\u2069'), findsOneWidget);
    await tester.tap(find.text('Test again'));
    await tester.pump();
    expect(link.asked.last['cmd'], 'speedtest');
    m.status = Status(status('connected')); // running, as the service reports it
    m.notifyListeners();
    await tester.pump();
    expect(find.text('Measuring the tunnel: download…'), findsOneWidget);
    expect(find.text('↓ …   ↑ —'), findsOneWidget);
    await tester.tap(find.text('Stop'));
    await tester.pump();
    expect(link.asked.last['cmd'], 'speedtest-stop');
    m.status = Status(status('disconnected'));
    m.notifyListeners();
    await tester.pump();
    expect(find.text('Speed test'), findsNothing);
  });

  test('numbers', () {
    expect(bytes(999), '999 B');
    expect(bytes(6200000), '6.2 MB');
    expect(grouped(1234567), '1,234,567');
    expect(Status(status('connected')).place!.flag, '🇩🇪');
  });

  testWidgets('the desktop window shows nothing that only a phone has', (tester) async {
    debugDefaultTargetPlatformOverride = TargetPlatform.linux;
    final link = FakeLink({
      'up': [
        {'ok': true, 'status': status('connecting')},
      ],
    });
    final m = Model(link: link, status: Status(status('disconnected')), language: 'en');
    await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: AddPage(m)));
    expect(find.text('Scan QR'), findsNothing);
    expect(find.text('QR code from a picture'), findsOneWidget);
    await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: SettingsPage(m)));
    expect(find.text('Full protection by Android'), findsNothing);
    expect(find.text('Apps'), findsNothing);
    await m.toggle();
    expect(link.asked.last['cmd'], 'up');
    expect(m.status.state, 'connecting');
    m
      ..ready = false
      ..denied = true;
    await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
    expect(find.text('Use it as this user'), findsOneWidget);
    debugDefaultTargetPlatformOverride = null;
  });
}
