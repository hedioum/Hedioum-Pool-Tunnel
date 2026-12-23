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
import 'package:hedioum/pages/users.dart';
import 'package:hedioum/power.dart';
import 'package:hedioum/text.dart';
import 'package:hedioum/tokens.dart';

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

final users = [
  {'name': 'ali', 'used': 5 << 30, 'quota_bytes': 5 << 30, 'state': 'quota', 'expires': '2027-01-20T00:00:00Z'},
  {'name': 'a-long-user-name-of-32-letters__', 'used': 123456789, 'max_devices': 3, 'online': 2, 'state': 'ok'},
  {'name': 'off', 'used': 0, 'disabled': true, 'state': 'disabled'},
];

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

  // A wide desktop window keeps every page, its app bar included, in one centred column,
  // so the settings gear stays next to the content in both directions.
  for (final lang in ['en', 'fa']) {
    testWidgets('a wide window centres the page and its bar, $lang', (tester) async {
      tester.view.physicalSize = const Size(1200, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      const left = (1200 - Sizes.appColumn) / 2, right = left + Sizes.appColumn;
      void inColumn(Finder f) {
        expect(f, findsWidgets);
        final r = tester.getRect(f.first);
        expect(r.left, greaterThanOrEqualTo(left - 0.5), reason: '$f starts at ${r.left}');
        expect(r.right, lessThanOrEqualTo(right + 0.5), reason: '$f ends at ${r.right}');
      }

      for (final state in ['disconnected', 'connected']) {
        final m = Model(link: FakeLink({}), status: Status(status(state)), language: lang);
        await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
        await tester.pump(const Duration(milliseconds: 100));
        final gear = find.byIcon(Icons.settings_outlined);
        inColumn(gear);
        inColumn(find.byType(PowerButton));
        inColumn(find.byType(AppBar));
        expect(tester.getCenter(find.byType(PowerButton)).dx, closeTo(600, 1));
        // The gear sits at the column's end: right in English, left in Persian.
        final g = tester.getCenter(gear);
        expect(lang == 'fa' ? g.dx < 600 : g.dx > 600, isTrue, reason: 'gear at ${g.dx}');
        expect((lang == 'fa' ? g.dx - left : right - g.dx), lessThan(64), reason: 'gear at ${g.dx}');
      }
      final m = Model(link: FakeLink({}), status: Status(status('connected')), language: lang);
      for (final page in [SettingsPage(m), ProtectionPage(m), AddPage(m), ServerPage(m)]) {
        await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: page));
        await tester.pump(const Duration(milliseconds: 100));
        inColumn(find.byType(AppBar));
        inColumn(find.byType(Scaffold));
      }
    });
  }

  // An overflow fails a test by itself, so showing every page in a small window with
  // large text is the check.
  for (final lang in ['en', 'fa']) {
    for (final (size, scale) in [
      (const Size(320, 560), 1.3),
      (const Size(320, 560), 2.0),
      (const Size(800, 360), 1.5),
      (const Size(1000, 700), 1.0), // a wide desktop window: one centred column
    ]) {
      testWidgets('every page fits, $lang, ${size.width.toInt()}x${size.height.toInt()}, text x$scale', (tester) async {
        tester.view.physicalSize = size;
        tester.view.devicePixelRatio = 1;
        tester.platformDispatcher.textScaleFactorTestValue = scale;
        addTearDown(tester.view.reset);
        addTearDown(tester.platformDispatcher.clearAllTestValues);
        final share = FakeLink({
          'share': [
            {'ok': true, 'share': 'A' * 220, 'passcode': '7KQ2-M9XT-4HBN', 'shared': 'share-1216-ab12'},
          ],
          'users': [
            {'ok': true, 'users': users},
          ],
        });
        for (final state in ['disconnected', 'connecting', 'connected', 'reconnecting', 'error']) {
          final j = status(state)
            ..['update'] = {'enabled': true, 'version': '9.9.9', 'state': 'ready', 'offer_rollback': true, 'rollback': {'to': '1.0.0'}}
            ..['server_version'] = {'protocol': 9, 'compat': 'update_app', 'release': '0.13.10-beta.12', 'outdated': true, 'owner': true};
          (j['settings'] as Map)['pipe_mbps'] = -1;
          final m = Model(
            link: share,
            status: Status(j),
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
            SharePage(m, m.status.active!, user: 'a-long-user-name-of-32-letters__'),
            UsersPage(m, m.status.active!),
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

  testWidgets('users: an owner\'s own device is marked, and its removal says it comes back', (tester) async {
    final link = FakeLink({
      'users': [
        {
          'ok': true,
          'users': [
            ...users,
            {'name': 'owner-1a2b', 'used': 0, 'state': 'ok'},
          ],
        },
      ],
    });
    final m = Model(link: link, status: Status(status('connected')), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: UsersPage(m, m.status.active!)));
    await tester.pumpAndSettle();
    expect(find.text('owner-1a2b'), findsOneWidget);
    expect(find.text('This owner\'s device'), findsOneWidget);
    await tester.tap(find.text('owner-1a2b'));
    await tester.pumpAndSettle();
    expect(find.text('Show token'), findsNothing); // never handed on
    await tester.scrollUntilVisible(find.text('Remove user'), 100, scrollable: find.byType(Scrollable).last);
    await tester.tap(find.text('Remove user'));
    await tester.pumpAndSettle();
    expect(find.textContaining('makes it again on its next connect'), findsOneWidget);
  });

  testWidgets('users: listed, added with limits, then shown as a token', (tester) async {
    final link = FakeLink({
      'users': [
        {'ok': true, 'users': users},
      ],
    });
    final m = Model(link: link, status: Status(status('connected')), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: UsersPage(m, m.status.active!)));
    await tester.pumpAndSettle();
    expect(find.text('ali'), findsOneWidget);
    expect(find.text('Traffic used up'), findsOneWidget);
    expect(link.asked.last, {'cmd': 'users', 'id': 'a', 'admin': {'op': 'list'}});
    await tester.tap(find.text('Add user'));
    await tester.pumpAndSettle();
    await tester.enterText(find.widgetWithText(TextField, 'Name (English)'), 'sara');
    await tester.enterText(find.widgetWithText(TextField, 'Traffic, GB'), '5');
    await tester.enterText(find.widgetWithText(TextField, 'Devices at once'), '2');
    await tester.tap(find.text('Add'));
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 100)); // the token page spins: no settling
    }
    final add = link.asked.firstWhere((r) => (r['admin'] as Map?)?['op'] == 'add');
    final limits = (add['admin'] as Map)['limits'] as Map;
    expect((add['admin'] as Map)['name'], 'sara');
    expect(limits['quota_bytes'], 5 << 30);
    expect(limits['max_devices'], 2);
    expect(limits['expires'], '0001-01-01T00:00:00Z');
    expect(link.asked.last, {'cmd': 'share', 'id': 'a', 'user': 'sara'});
  });

  testWidgets('users: the relays a user may come through are chosen by name', (tester) async {
    final link = FakeLink({
      'users': [
        {
          'ok': true,
          'relays': ['tehran', 'tabriz'],
          'users': [
            {'name': 'ali', 'used': 0, 'state': 'ok', 'relay_names': ['tehran']},
            {'name': 'home', 'used': 0, 'state': 'ok', 'routes': 'direct', 'all_relays': true},
          ],
        },
      ],
    });
    final m = Model(link: link, status: Status(status('connected')), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: UsersPage(m, m.status.active!)));
    await tester.pumpAndSettle();
    await tester.tap(find.text('ali'));
    await tester.pumpAndSettle();
    expect(tester.widget<SwitchListTile>(find.byKey(const Key('all-relays'))).value, isFalse);
    expect(tester.widget<FilterChip>(find.widgetWithText(FilterChip, 'tehran')).selected, isTrue);
    await tester.tap(find.widgetWithText(FilterChip, 'tabriz'));
    await tester.pump();
    await tester.ensureVisible(find.text('Save'));
    await tester.tap(find.text('Save'));
    await tester.pumpAndSettle();
    final set = link.asked.firstWhere((r) => (r['admin'] as Map?)?['op'] == 'set');
    expect(((set['admin'] as Map)['limits'] as Map)['relays'], ['tehran', 'tabriz']);
    // A direct-only user has no relays to choose.
    await tester.tap(find.text('home'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('all-relays')), findsNothing);
    Navigator.of(tester.element(find.text('Save'))).pop();
    await tester.pumpAndSettle();
    // A new user is on every relay unless the owner picks some.
    await tester.tap(find.text('Add user'));
    await tester.pumpAndSettle();
    expect(tester.widget<SwitchListTile>(find.byKey(const Key('all-relays'))).value, isTrue);
    await tester.enterText(find.widgetWithText(TextField, 'Name (English)'), 'sara');
    await tester.ensureVisible(find.text('Add'));
    await tester.tap(find.text('Add'));
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 100));
    }
    final add = link.asked.firstWhere((r) => (r['admin'] as Map?)?['op'] == 'add');
    expect(((add['admin'] as Map)['limits'] as Map)['all_relays'], isTrue);
  });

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

  testWidgets('the speed test asks once, starts, shows both figures and stops', (tester) async {
    final link = FakeLink({});
    final done = status('connected')
      ..['speed'] = {'line_down': 412.5, 'line_up': 88.25, 'tunnel_down': 95.1, 'tunnel_up': 30, 'done': 1765700000};
    final m = Model(link: link, status: Status(done), language: 'en');
    tester.view.physicalSize = const Size(500, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m, details: true)));
    await tester.pumpAndSettle();
    expect(find.text('Line to server'), findsOneWidget);
    expect(find.text('↑ \u206688.3 Mbit/s\u2069'), findsOneWidget);
    expect(find.text('The tunnel gives 23% of your line'), findsOneWidget);
    await tester.tap(find.widgetWithText(OutlinedButton, 'Speed test'));
    await tester.pumpAndSettle();
    expect(find.textContaining('about 50 MB'), findsOneWidget);
    await tester.tap(find.text('Start'));
    await tester.pumpAndSettle();
    expect(link.asked.last['cmd'], 'speedtest');
    expect(m.prefs.speedConfirmed, isTrue);
    m.status = Status(status('connected')); // running, as the service reports it
    m.notifyListeners();
    await tester.pump();
    expect(find.text('Measuring the tunnel: download…'), findsOneWidget);
    await tester.tap(find.widgetWithText(OutlinedButton, 'Stop'));
    await tester.pump();
    expect(link.asked.last['cmd'], 'speedtest-stop');
    // Just finished: the next test waits a few minutes.
    m.status = Status(
      status('connected')..['speed'] = {'line_down': 1.0, 'tunnel_down': 1.0, 'done': DateTime.now().millisecondsSinceEpoch ~/ 1000},
    );
    m.notifyListeners();
    await tester.pumpAndSettle();
    expect(tester.widget<OutlinedButton>(find.widgetWithText(OutlinedButton, 'Speed test')).onPressed, isNull);
    m.status = Status(status('disconnected'));
    m.notifyListeners();
    await tester.pumpAndSettle();
    expect(find.text('Line to server'), findsNothing);
  });

  testWidgets('the speed section sends presets and asks before no limit', (tester) async {
    final link = FakeLink({});
    final m = Model(link: link, status: Status(status('disconnected')), language: 'en');
    tester.view.physicalSize = const Size(500, 3000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(HedioumApp(model: m, home: SettingsPage(m)));
    await tester.tap(find.text('Careful'));
    await tester.pump();
    expect((link.asked.last['settings'] as Map)['max_pipes'], 8);
    expect((link.asked.last['settings'] as Map)['pipe_mbps'], 40);
    await tester.tap(find.text('No limit'));
    await tester.pumpAndSettle();
    expect(find.textContaining('server-to-server'), findsOneWidget);
    await tester.tap(find.widgetWithText(TextButton, 'No limit'));
    await tester.pumpAndSettle();
    expect((link.asked.last['settings'] as Map)['pipe_mbps'], -1);
    expect(Speed.preset(20, 0), 'balanced');
    expect(Speed.preset(20, 60), 'balanced');
    expect(Speed.preset(21, 60), isNull);
  });

  testWidgets('adding a server says what is missing only on Save and forgets it on an edit', (tester) async {
    final link = FakeLink({});
    final m = Model(link: link, status: Status({}), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: AddPage(m)));
    await tester.tap(find.text('Save'));
    await tester.pump();
    expect(find.textContaining('Paste the token'), findsOneWidget);
    expect(link.asked, isEmpty);
    await tester.enterText(find.byType(TextField).first, 'eyJ');
    await tester.pump();
    expect(find.textContaining('Paste the token'), findsNothing);
  });

  testWidgets('the update banner installs and can be closed', (tester) async {
    final link = FakeLink({});
    final j = status('disconnected')..['update'] = {'enabled': true, 'version': '0.2.0', 'state': 'ready'};
    final m = Model(link: link, status: Status(j), language: 'fa');
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m)));
    expect(find.text('نسخه‌ی 0.2.0 آماده است'), findsOneWidget);
    await tester.tap(find.byTooltip('بستن'));
    await tester.pump();
    expect(find.text('نسخه‌ی 0.2.0 آماده است'), findsNothing);
    expect(m.prefs.dismissedUpdate, '0.2.0');
  });

  testWidgets('a server too old for the app is told before connecting', (tester) async {
    final j = status('disconnected')
      ..['servers'] = [
        {
          'id': 'a',
          'name': 'A',
          'setup': true,
          'seen': {'protocol': 0, 'compat': 'update_server'},
        },
      ];
    final m = Model(link: FakeLink({}), status: Status(j), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m)));
    expect(find.textContaining('server must be updated'), findsOneWidget);
    expect(find.text('Update server'), findsOneWidget);
  });

  // The numbers card says where the exit is and which version the server runs; the
  // server's owner gets the one thing to do about it, which asks for the SSH login.
  testWidgets('the numbers card shows the location and the server version', (tester) async {
    tester.view.physicalSize = const Size(420, 2400); // the whole page at once
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    // The connect button keeps moving: a few frames instead of settling.
    Future<void> opened() async {
      for (var i = 0; i < 10; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
    }

    Future<Model> home(Map<String, dynamic> ver, {bool setup = false}) async {
      final j = status('connected')
        ..remove('speed')
        ..['servers'] = [
          {'id': 'a', 'name': 'A', 'address': '198.51.100.4', 'setup': setup},
        ]
        ..['server_version'] = ver;
      // A server that cannot do it through the tunnel: the login form follows.
      final link = FakeLink({
        'server-tunnel': [
          {'ok': false, 'code': 'tunnel_unsupported', 'error': 'no'},
        ],
      });
      final m = Model(link: link, status: Status(j), language: 'en');
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
      await tester.pump();
      return m;
    }

    await home({'protocol': 3, 'release': '0.12.4', 'latest': '0.13.1', 'outdated': true, 'owner': true});
    expect(find.text('Location'), findsOneWidget);
    expect(find.text('Germany · Frankfurt am Main'), findsOneWidget);
    expect(find.textContaining('Example Hosting'), findsNothing);
    expect(find.text('0.12.4'), findsOneWidget);
    await tester.tap(find.widgetWithText(TextButton, 'Update'));
    await opened();
    await tester.tap(find.widgetWithText(FilledButton, 'Update server'));
    await opened();
    expect(find.text('Update server'), findsOneWidget);
    expect(find.text('198.51.100.4'), findsOneWidget);
    expect(find.textContaining('cannot do this through the tunnel'), findsOneWidget);

    await home({'protocol': 3, 'release': '0.13.1', 'latest': '0.13.1', 'owner': true});
    expect(find.widgetWithText(TextButton, 'Update'), findsNothing);
    await tester.tap(find.widgetWithText(TextButton, 'Restart'));
    await opened();
    await tester.tap(find.widgetWithText(FilledButton, 'Restart'));
    await opened();
    expect(find.text('Restart server'), findsOneWidget);
    expect(find.text('I have a domain for this server'), findsNothing);

    // A user's token: the version only, and who can update it.
    await home({'protocol': 3, 'release': '0.13.0', 'latest': '0.13.1', 'outdated': true});
    expect(find.widgetWithText(TextButton, 'Update'), findsNothing);
    expect(find.widgetWithText(TextButton, 'Restart'), findsNothing);
    expect(find.text('Ask the server owner to update it.'), findsOneWidget);

    // Too old to say its version; this app installed it.
    await home({'protocol': 1, 'outdated': true}, setup: true);
    expect(find.text('older than 0.12'), findsOneWidget);
    expect(find.widgetWithText(TextButton, 'Update'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('the owner updates and restarts the server through the tunnel', (tester) async {
    tester.view.physicalSize = const Size(420, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    Map<String, dynamic> withJob(Map<String, dynamic> job) => status('connected')
      ..remove('speed')
      ..['servers'] = [
        {'id': 'a', 'name': 'A', 'address': '198.51.100.4'},
      ]
      ..['server_version'] = {'protocol': 3, 'release': '0.13.1', 'latest': '0.14.0', 'outdated': true, 'owner': true}
      ..['server_job'] = job;
    for (final restart in [false, true]) {
      final action = restart ? 'restart' : 'update';
      final link = FakeLink({
        'server-tunnel': [
          {
            'ok': true,
            'status': withJob({'id': 'a', 'action': action, 'step': 'connect'}),
          },
        ],
      });
      final start = withJob({})..remove('server_job');
      if (restart) start['server_version'] = {'protocol': 3, 'release': '0.14.0', 'latest': '0.14.0', 'owner': true};
      final m = Model(link: link, status: Status(start), language: 'en');
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
      await tester.pump();
      await tester.tap(find.widgetWithText(TextButton, restart ? 'Restart' : 'Update'));
      for (var i = 0; i < 10; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      // No login is asked for, but the owner says yes first.
      expect(find.text(restart ? 'Restart Hedioum on this server?' : 'Update Hedioum on this server?'), findsOneWidget);
      expect(find.widgetWithText(TextField, 'Password'), findsNothing);
      expect(link.asked.where((r) => r['cmd'] == 'server-tunnel'), isEmpty);
      await tester.tap(find.widgetWithText(FilledButton, restart ? 'Restart' : 'Update server'));
      for (var i = 0; i < 5; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      // The service does it with the server's own key.
      expect(link.asked.last, {'cmd': 'server-tunnel', 'id': 'a', 'action': action});
      expect(find.widgetWithText(TextField, 'Password'), findsNothing);
      expect(find.text('Step 1 of 3'), findsOneWidget);
      m.status = Status(withJob({'id': 'a', 'action': action, 'step': restart ? 'restart' : 'download'}));
      m.notifyListeners();
      await tester.pump();
      expect(find.text('Step 2 of 3'), findsOneWidget);
      m.status = Status(withJob({'id': 'a', 'action': action, 'step': 'verify', 'done': true, 'installed': '0.14.0'}));
      m.notifyListeners();
      await tester.pump();
      expect(find.text(restart ? 'Your server restarted' : 'Your server is up to date'), findsOneWidget);
    }
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('the users page tells an older server from a user\'s token', (tester) async {
    for (final (code, text, update) in [
      ('users_unsupported', 'older Hedioum', true),
      ('users_not_owner', 'is a user\'s', false),
    ]) {
      final link = FakeLink({
        'users': [
          {'ok': false, 'code': code, 'error': 'x'},
        ],
      });
      final m = Model(link: link, status: Status(status('connected')), language: 'en');
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: UsersPage(m, m.status.active!)));
      await tester.pumpAndSettle();
      expect(find.textContaining(text), findsWidgets);
      expect(find.text('Update server'), update ? findsOneWidget : findsNothing);
      expect(find.text('Add user'), findsNothing);
    }
  });

  testWidgets('an update of the service is told once', (tester) async {
    final link = FakeLink({
      'status': [
        {'ok': true, 'status': status('disconnected')..['version'] = '0.13.1'},
      ],
    });
    final prefs = Prefs()..seenVersion = '0.13.0';
    final m = Model(link: link, status: Status(status('disconnected')..['version'] = '0.13.0'), language: 'en', prefs: prefs);
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m)));
    await m.send({'cmd': 'status'});
    await tester.pump();
    expect(find.text('Hedioum is now version 0.13.1.'), findsOneWidget);
    expect(prefs.seenVersion, '0.13.1');
    expect(m.staleWindow, isFalse); // only a Linux window keeps running the old program
    await tester.tap(find.byTooltip('Close'));
    await tester.pump();
    expect(find.text('Hedioum is now version 0.13.1.'), findsNothing);
    await m.send({'cmd': 'status'});
    await tester.pump();
    expect(find.text('Hedioum is now version 0.13.1.'), findsNothing);
  });

  test('Persian digits only in prose', () {
    expect(const T('fa').n(120), '۱۲۰');
    expect(const T('fa').portsOk(9, 10), '۹ از ۱۰ پورت سالم');
    expect(const T('fa').ms(148), '\u2066148 ms\u2069');
    expect(const T('en').n(120), '120');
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
