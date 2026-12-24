import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hedioum/main.dart';
import 'package:hedioum/model.dart';
import 'package:hedioum/pages/home.dart';
import 'package:hedioum/pages/route.dart';
import 'package:hedioum/pages/server.dart';

import 'pages_test.dart' show FakeLink, status;

const relayName = 'a-relay-name-as-long-as-a-relay-name-may-be-which-is-64-letters_';

Map<String, dynamic> route(String kind, [String name = '']) => {
  'kind': kind,
  if (name.isNotEmpty) 'name': name,
  'host': kind == 'relay' ? 'relay.example.net' : '198.51.100.4',
  'eps': {'ssh': 22},
};

/// The connected status, its server with these routes and this route in use.
Map<String, dynamic> routed(List<Map<String, dynamic>>? routes, {Map<String, dynamic>? using, String? setting, Map<String, dynamic>? ver}) {
  final j = status('connected')
    ..remove('speed')
    ..['servers'] = [
      {'id': 'a', 'name': 'A', 'address': '198.51.100.4', 'setup': true, 'routes': ?routes, 'route': ?setting},
      {'id': 'b', 'name': 'B'},
    ];
  if (using != null) j['route'] = {'kind': using['kind'], 'name': ?using['name'], 'host': using['host']};
  if (ver != null) j['server_version'] = ver;
  return j;
}

void main() {
  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger.setMockMethodCallHandler(
      const MethodChannel('hedioum'),
      (c) async => switch (c.method) {
        'system' => <String, Object?>{},
        _ => null,
      },
    );
  });

  test('an older service: no routes means one direct route, auto', () {
    final s = Status(status('connected'));
    expect(s.active!.routes, isEmpty);
    expect(s.active!.route, 'auto');
    expect(s.active!.hasRelays, isFalse);
    expect(s.active!.choosesRoute, isFalse);
    expect(s.route, isNull);
    final r = Status(routed([route('direct'), route('relay', 'tehran-1')], using: route('relay', 'tehran-1'), setting: 'relay:tehran-1'));
    expect([for (final x in r.active!.routes) x.key], ['direct', 'relay:tehran-1']);
    expect(r.active!.route, 'relay:tehran-1');
    expect(r.route!.relay, isTrue);
    expect(r.route!.name, 'tehran-1');
  });

  testWidgets('the numbers card names the route only when the server has relays', (tester) async {
    tester.view.physicalSize = const Size(420, 2400); // the whole page at once
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    Future<void> home(Map<String, dynamic> j, {String lang = 'en'}) async {
      final m = Model(link: FakeLink({}), status: Status(j), language: lang);
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
      await tester.pump();
    }

    final both = [route('direct'), route('relay', 'tehran-1')];
    const ver = {'protocol': 3, 'release': '0.14.0', 'latest': '0.14.0', 'owner': true};
    await home(routed(both, using: route('relay', 'tehran-1'), ver: ver));
    expect(find.text('Route'), findsOneWidget);
    expect(find.text('Relay · \u2066tehran-1\u2069'), findsOneWidget);
    // Restart through a relay says it is the server.
    expect(find.widgetWithText(TextButton, 'Restart server'), findsOneWidget);
    expect(find.text('This acts on the server itself, not on the relay.'), findsOneWidget);

    await home(routed(both, using: route('direct'), ver: ver));
    expect(find.text('Direct'), findsOneWidget);
    expect(find.widgetWithText(TextButton, 'Restart'), findsOneWidget);
    expect(find.text('This acts on the server itself, not on the relay.'), findsNothing);

    await home(routed(both, using: route('relay', 'tehran-1')), lang: 'fa');
    expect(find.text('مسیر'), findsOneWidget);
    expect(find.text('رله · \u2066tehran-1\u2069'), findsOneWidget);

    // Only the server itself, or an older service: no row.
    await home(routed([route('direct')], using: route('direct')));
    expect(find.text('Route'), findsNothing);
    await home(routed(null));
    expect(find.text('Route'), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('the route is chosen from the server list and sent', (tester) async {
    tester.view.physicalSize = const Size(420, 1600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final link = FakeLink({});
    final m = Model(link: link, status: Status(routed([route('direct'), route('relay', 'tehran-1')], using: route('direct'))), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m)));
    await tester.pump();
    await tester.tap(find.text('A'));
    await tester.pumpAndSettle();
    expect(find.text('Route to this server'), findsOneWidget);
    expect(find.text('Auto (recommended)'), findsOneWidget);
    await tester.tap(find.text('Route to this server'));
    await tester.pumpAndSettle();
    expect(find.byType(RoutePage), findsOneWidget);
    for (final c in ['Auto (recommended)', 'Direct', 'Relay · \u2066tehran-1\u2069']) {
      expect(find.text(c), findsOneWidget);
    }
    expect(find.textContaining('sticks to it'), findsOneWidget);
    // Nothing changed yet: nothing to save.
    final save = find.widgetWithText(FilledButton, 'Save and reconnect');
    expect(tester.widget<FilledButton>(save).onPressed, isNull);
    await tester.tap(find.text('Relay · \u2066tehran-1\u2069'));
    await tester.pump();
    await tester.tap(save);
    await tester.pumpAndSettle();
    expect(link.asked.last, {'cmd': 'route', 'id': 'a', 'route': 'relay:tehran-1'});
    expect(find.byType(RoutePage), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('one route: no choice in the server list', (tester) async {
    tester.view.physicalSize = const Size(420, 1600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    for (final routes in [null, [route('relay', 'tehran-1')]]) {
      final m = Model(link: FakeLink({}), status: Status(routed(routes)), language: 'en');
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
      await tester.pump();
      await tester.tap(find.text('A'));
      await tester.pumpAndSettle();
      expect(find.text('Users of this server'), findsOneWidget);
      expect(find.text('Route to this server'), findsNothing);
    }
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  // An overflow fails a test by itself.
  for (final lang in ['en', 'fa']) {
    testWidgets('the route page fits a small window with large text, $lang', (tester) async {
      tester.view.physicalSize = const Size(320, 560);
      tester.view.devicePixelRatio = 1;
      tester.platformDispatcher.textScaleFactorTestValue = 2.0;
      addTearDown(tester.view.reset);
      addTearDown(tester.platformDispatcher.clearAllTestValues);
      final j = routed([route('direct'), route('relay', 'tehran-1'), route('relay', relayName)], using: route('relay', relayName));
      final m = Model(link: FakeLink({}), status: Status(j), language: lang);
      await tester.pumpWidget(HedioumApp(model: m, home: RoutePage(m, m.status.active!)));
      await tester.pump(const Duration(milliseconds: 100));
      for (var i = 0; i < 6; i++) {
        await tester.drag(find.byType(Scrollable).first, const Offset(0, -300), warnIfMissed: false);
        await tester.pump();
      }
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m, details: true)));
      await tester.pump(const Duration(milliseconds: 100));
      for (var i = 0; i < 8; i++) {
        await tester.drag(find.byType(Scrollable).first, const Offset(0, -300), warnIfMissed: false);
        await tester.pump();
      }
      await tester.pumpWidget(const SizedBox());
      await tester.pump(const Duration(seconds: 30));
    });
  }

  testWidgets('through a relay the ping names both legs', (tester) async {
    tester.view.physicalSize = const Size(420, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    Future<void> home(Map<String, dynamic> j) async {
      final m = Model(link: FakeLink({}), status: Status(j), language: 'en');
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
      await tester.pump();
    }

    final both = [route('direct'), route('relay', 'tehran-1')];
    await home(routed(both, using: route('relay', 'tehran-1'))..['ping'] = {'server': 180, 'real': 230, 'relay': 12});
    expect(find.text('Ping to relay'), findsOneWidget);
    expect(find.text('\u206612 ms\u2069'), findsOneWidget);
    expect(find.text('Ping to server via relay'), findsOneWidget);
    expect(find.text('\u2066180 ms\u2069'), findsOneWidget);
    expect(find.text('Ping to server'), findsNothing);

    await home(routed(both, using: route('direct'))..['ping'] = {'server': 90, 'real': 120});
    expect(find.text('Ping to server'), findsOneWidget);
    expect(find.text('Ping to relay'), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('through a relay a change of the server goes to its own address', (tester) async {
    tester.view.physicalSize = const Size(420, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    const ver = {'protocol': 3, 'release': '0.14.0', 'latest': '0.14.0', 'owner': true};
    // The token's primary address is the relay's; the direct route names the server.
    final j = routed([route('relay', 'tehran-1'), route('direct')], using: route('relay', 'tehran-1'), ver: ver);
    (j['servers'] as List).first['address'] = 'relay.example.net';
    final m = Model(link: FakeLink({}), status: Status(j), language: 'en');
    await tester.pumpWidget(HedioumApp(model: m, home: HomePage(m)));
    await tester.pump();
    await tester.tap(find.widgetWithText(TextButton, 'Restart server'));
    await tester.pumpAndSettle();
    final page = tester.widget<ServerPage>(find.byType(ServerPage));
    expect(page.update, '198.51.100.4');
    expect(page.relayed, isTrue);
    expect(find.textContaining('the relay never carries it'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });

  testWidgets('relays only: no change of the server from here, and why', (tester) async {
    tester.view.physicalSize = const Size(420, 2400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    const ver = {'protocol': 3, 'release': '0.14.0', 'latest': '0.14.0', 'owner': true};
    for (final lang in ['en', 'fa']) {
      final m = Model(
        link: FakeLink({}),
        status: Status(routed([route('relay', 'tehran-1')], using: route('relay', 'tehran-1'), ver: ver)),
        language: lang,
      );
      await tester.pumpWidget(HedioumApp(key: UniqueKey(), model: m, home: HomePage(m)));
      await tester.pump();
      expect(find.widgetWithText(TextButton, lang == 'en' ? 'Restart server' : 'ری‌استارت سرور'), findsNothing);
      expect(find.textContaining(lang == 'en' ? 'over its direct route' : 'از مسیر مستقیم'), findsOneWidget);
    }
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 30));
  });
}
