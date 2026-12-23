import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import 'desktop.dart';
import 'text.dart';

class Server {
  Server(Map<String, dynamic> j)
    : id = j['id'],
      name = j['name'],
      address = j['address'] ?? '',
      domain = j['domain'],
      setup = j['setup'] ?? false,
      seen = j['seen'] == null ? null : ServerVer(j['seen']),
      routes = [for (final r in j['routes'] ?? []) ServerRoute(r)],
      route = (j['route'] as String?)?.isNotEmpty == true ? j['route'] : ServerRoute.auto;
  final String id, name, address;
  final String? domain;
  final bool setup; // this app installed it, so it can update it
  final ServerVer? seen; // what it said about itself last time
  final List<ServerRoute> routes; // the ways to it; empty (an older service): the direct one
  final String route; // the user's choice: 'auto', 'direct' or 'relay:NAME'

  /// Whether some way to it goes through a relay.
  bool get hasRelays => routes.any((r) => r.relay);

  /// Whether there is a way to choose: more than one route.
  bool get choosesRoute => routes.length > 1;

  /// The server's own address, for changes of the server (the tunnel's direct route,
  /// then SSH): the direct route's, or the token's for an older service. Empty when every
  /// route is a relay: the owner manages the server over its direct route.
  String get ownAddress {
    if (routes.isEmpty) return address;
    for (final r in routes) {
      if (!r.relay) return r.address;
    }
    return '';
  }

  /// Whether every route is a relay: no change of the server from this token.
  bool get relayOnly => routes.isNotEmpty && ownAddress.isEmpty;
}

/// One way to reach a server: the server itself, or a relay inside Iran; see
/// internal/pairing/token.go.
class ServerRoute {
  ServerRoute(Map<String, dynamic> j)
    : kind = j['kind'] ?? direct,
      name = j['name'] ?? '',
      host = j['host'] ?? '',
      ips = [for (final a in j['ips'] ?? []) a as String];
  final String kind, name, host;
  final List<String> ips; // tried after host

  /// What to dial or log in to: the host, else its first address.
  String get address => host.isNotEmpty ? host : (ips.isNotEmpty ? ips.first : '');

  static const auto = 'auto', direct = 'direct';
  bool get relay => kind == 'relay';

  /// What the service calls it in the "route" command: 'direct' or 'relay:NAME'.
  String get key => relay ? 'relay:$name' : direct;
}

/// What a server says about itself inside the tunnel; see internal/client/compat.go.
class ServerVer {
  ServerVer(Map<String, dynamic> j)
    : protocol = j['protocol'] ?? 1,
      release = j['release'] ?? '',
      compat = j['compat'] ?? '',
      latest = j['latest'] ?? '',
      outdated = j['outdated'] ?? false,
      owner = j['owner'] ?? false;
  final int protocol;
  final String release;
  final String compat; // '', 'update_server' or 'update_app'
  final String latest; // what an update of the server installs
  final bool outdated; // older than latest, or too old to say
  final bool owner; // the key in use is the server's own
}

/// An update or restart of a server through the tunnel, as the service runs it; see
/// internal/client/server_tunnel.go.
class ServerJob {
  ServerJob(Map<String, dynamic> j)
    : id = j['id'] ?? '',
      action = j['action'] ?? '',
      seq = j['seq'] ?? 0,
      step = j['step'] ?? 'connect',
      done = j['done'] ?? false,
      installed = j['installed'],
      code = j['code'],
      error = j['error'];
  final String id, action, step;
  final int seq; // which change: the "server-tunnel" answer names it
  final bool done;
  final String? installed, code, error;
}

/// The updater's state; see the service's "update" status.
class UpdateInfo {
  UpdateInfo(Map<String, dynamic> j)
    : enabled = j['enabled'] ?? false,
      state = j['state'] ?? '',
      version = j['version'] ?? '',
      critical = j['critical'] ?? false,
      progress = j['progress'] ?? 0,
      checked = j['checked'],
      code = j['code'],
      error = j['error'],
      rollbackTo = j['rollback']?['to'],
      offerRollback = j['offer_rollback'] ?? false;
  final bool enabled, critical, offerRollback;
  final String state, version; // version: a newer signed release, or ''
  final int progress;
  final int? checked;
  final String? code, error, rollbackTo;

  bool get available => version.isNotEmpty && state != 'current';
}

/// One entry point of the server as seen from this phone.
class PortStatus {
  PortStatus(Map<String, dynamic> j)
    : mimic = j['mimic'],
      port = j['port'],
      state = j['state'],
      pipes = j['pipes'] ?? 0,
      ping = j['ping'],
      reason = j['reason'];
  final String mimic, state;
  final int port, pipes;
  final int? ping;
  final String? reason;
}

class Place {
  Place(Map<String, dynamic> j) : country = j['country'], city = j['city'] ?? '', network = j['network'] ?? '';
  final String country, city, network;

  /// The two letters as regional indicators, which the system draws as a flag.
  String get flag => String.fromCharCodes(country.codeUnits.map((c) => 0x1F1E6 - 65 + c));
}

/// The last speed test, in Mbit/s; see internal/client/speed.go. 0 is not measured.
class SpeedTest {
  SpeedTest(Map<String, dynamic> j)
    : running = j['running'] ?? false,
      phase = j['phase'] ?? '',
      done = j['done'],
      lineDown = _mbit(j['line_down']),
      lineUp = _mbit(j['line_up']),
      tunnelDown = _mbit(j['tunnel_down']),
      tunnelUp = _mbit(j['tunnel_up']),
      code = j['code'],
      error = j['error'];
  final bool running;
  final String phase;
  final double lineDown, lineUp, tunnelDown, tunnelUp;
  final String? code, error;
  final int? done; // unix seconds when it ended

  static double _mbit(Object? v) => v is num ? v.toDouble() : 0;
}

/// What the service reports; see internal/client/helper.go.
class Status {
  Status(this.json)
    : servers = [for (final s in json['servers'] ?? []) Server(s)],
      ports = [for (final p in json['ports'] ?? []) PortStatus(p)],
      place = json['place'] == null ? null : Place(json['place']),
      speed = json['speed'] == null ? null : SpeedTest(json['speed']),
      update = json['update'] == null ? null : UpdateInfo(json['update']),
      serverJob = json['server_job'] == null ? null : ServerJob(json['server_job']),
      serverVer = json['server_version'] == null ? null : ServerVer(json['server_version']);
  final Map<String, dynamic> json;
  final List<Server> servers;
  final List<PortStatus> ports;
  final Place? place;
  final SpeedTest? speed;
  final UpdateInfo? update;
  final ServerJob? serverJob; // the last update or restart of a server through the tunnel
  final ServerVer? serverVer; // of the connected server

  /// The way the tunnel goes now, or is being tried; null before v0.14.
  ServerRoute? get route => json['route'] == null ? null : ServerRoute(json['route']);

  String get state => json['state'] ?? 'disconnected';
  String? get code => json['code'];
  String? get error => json['error'];
  String? get exitIp => json['exit_ip'];
  String? get cert => json['cert'];
  bool get locked => json['locked'] ?? false;
  bool get probing => json['probing'] ?? false;
  int get pipes => json['pipes'] ?? 0;
  int get rx => json['rx'] ?? 0;
  int get tx => json['tx'] ?? 0;
  int? get rxPackets => json['rx_packets'];
  int? get txPackets => json['tx_packets'];
  int? get serverPing => json['ping']?['server'];
  int? get realPing => json['ping']?['real'];
  int? get relayPing => json['ping']?['relay']; // on a relay route: to the relay and back
  int get reconnects => json['reconnects'] ?? 0;
  int? get lastDrop => json['last_drop'];
  int? get since => json['since'];
  String get version => json['version'] ?? '';

  Server? get active => servers.where((s) => s.id == json['active']).firstOrNull;

  Map<String, dynamic> get settings => json['settings'] ?? const {};
  bool get killSwitch => settings['kill_switch'] ?? true;
  bool get bypassIran => settings['bypass_iran'] ?? false;
  bool get blockQuic => settings['block_quic'] ?? false;
  int get maxPipes => settings['max_pipes'] ?? 20;
  int get pipeMbps => settings['pipe_mbps'] ?? 0; // 0: the default 60, -1: no limit
  String get updateCheck => settings['update_check'] ?? '';
  bool get updateAuto => settings['update_auto'] ?? false;

  /// Whether the speed settings are above what still looks like ordinary traffic.
  bool get fastPipes => pipeMbps == Speed.noLimit || pipeMbps > Speed.safe;

  /// What the active server said about itself, now or last time.
  ServerVer? get activeVer => serverVer ?? active?.seen;

  /// Whether this device may update or restart the active server: this app installed
  /// it, or the key in use is the server's own. The server's own key does it through the
  /// tunnel when the server can; otherwise it takes an SSH login.
  bool get manages => active?.setup == true || activeVer?.owner == true;
  List<String> get direct => [...?settings['direct']];
  List<String> get apps => [...?settings['apps']];
  String get appsMode => settings['apps_mode'] ?? '';
}

/// The Speed section's choices; see internal/client/node.go.
abstract final class Speed {
  static const noLimit = -1, defaultMbps = 60, safe = 75;
  static const minPipes = 3, maxPipes = 40, minMbps = 20, maxMbps = 200;
  static const presets = {'careful': (8, 40), 'balanced': (20, 0), 'fast': (30, 75)};

  /// The preset these values are, or null.
  static String? preset(int pipes, int mbps) {
    for (final e in presets.entries) {
      if (e.value.$1 == pipes && (e.value.$2 == mbps || (e.value.$2 == 0 && mbps == defaultMbps))) return e.key;
    }
    return null;
  }
}

/// One line of "server-check" and "server-setup".
class SetupEvent {
  SetupEvent(this.json);
  SetupEvent.failed(String code, String? error) : json = {'code': code, 'error': error};
  final Map<String, dynamic> json;

  String? get step => json['step'];
  bool get done => json['done'] ?? false;
  String? get fingerprint => json['fingerprint'];
  String? get system => json['system'];
  int? get movesSsh => json['moves_ssh'];
  String? get token => json['token'];
  bool get setsDomain => json['sets_domain'] ?? false;
  String? get cert => json['cert'];
  List<String> get closed => [...?json['closed']];
  String? get installed => json['installed']; // Hedioum's version on the server
  bool get outdated => json['outdated'] ?? false;
  String? get code => json['code'];
  String? get error => json['error'];
}

/// What the phone says about the app, as opposed to the tunnel.
class PhoneState {
  const PhoneState({this.language, this.alwaysOn = false, this.lockdown = false, this.batteryFree = true});
  final String? language;
  final bool alwaysOn, lockdown, batteryFree;
}

class InstalledApp {
  InstalledApp(this.id, this.name, this.icon);
  final String id, name;
  final Uint8List icon;
}

/// The service's socket. Every request gets one answer; setting up a server sends its
/// steps first.
abstract class Link {
  Stream<Map<String, dynamic>> ask(Map<String, dynamic> request);
}

class SocketLink implements Link {
  String? _path = Desktop.on ? Desktop.socket : null;

  @override
  Stream<Map<String, dynamic>> ask(Map<String, dynamic> request) async* {
    // The service on a desktop leaves the steps around it to the command line tool.
    if (Desktop.on && Desktop.viaTool(request['cmd'])) {
      yield* Desktop.ask(request);
      return;
    }
    _path ??= await Android.call<String>('socket');
    final s = await Socket.connect(InternetAddress(_path!, type: InternetAddressType.unix), 0);
    try {
      s.add(utf8.encode('${jsonEncode(request)}\n'));
      await s.flush();
      await for (final line in s.cast<List<int>>().transform(utf8.decoder).transform(const LineSplitter())) {
        yield jsonDecode(line);
      }
    } finally {
      s.destroy();
    }
  }
}

/// What only the system can do; see MainActivity.kt, and desktop.dart for Linux.
class Android {
  static const _channel = MethodChannel('hedioum');

  /// Answers every call instead of the system while the app takes its pictures
  /// (shots.dart), so made-up screens never touch the phone or the computer.
  static Future<Object?> Function(String name, Object? arguments)? fake;

  static Future<R?> call<R>(String name, [Object? arguments]) async {
    final f = fake;
    if (f != null) return await f(name, arguments) as R?;
    return Desktop.on ? await Desktop.call(name, arguments) as R? : await _channel.invokeMethod<R>(name, arguments);
  }

  static Future<void> copy(String text) => call('copy', text);
  static Future<void> window({bool secret = false, bool awake = false}) => call('window', {'secret': secret, 'awake': awake});

  static Future<PhoneState> state() async {
    if (fake != null) return const PhoneState();
    if (Desktop.on) return Desktop.state();
    final m = await _channel.invokeMapMethod<String, dynamic>('system') ?? {};
    return PhoneState(
      language: m['language'],
      alwaysOn: m['always_on'] ?? false,
      lockdown: m['lockdown'] ?? false,
      batteryFree: m['battery_free'] ?? true,
    );
  }
}

/// What the window remembers for itself, apart from the service: small, never secret.
class Prefs {
  Prefs([this._file]);
  final File? _file; // null: only in memory, as in tests
  bool speedConfirmed = false; // the user read what a speed test costs
  bool batteryDone = false; // the battery notice was answered
  String dismissedUpdate = ''; // the version whose banner was closed
  bool keepInTray = true; // closing the desktop window leaves the tray icon
  String seenVersion = ''; // the service's version last time, to tell of an update once

  static Future<Prefs> load() async {
    File? f;
    try {
      f = Desktop.on ? Desktop.prefs : File('${File(await Android.call<String>('socket') ?? '').parent.path}/ui.json');
      final j = jsonDecode(await f.readAsString());
      return Prefs(f)
        ..speedConfirmed = j['speed_confirmed'] == true
        ..batteryDone = j['battery_done'] == true
        ..dismissedUpdate = j['dismissed_update'] is String ? j['dismissed_update'] : ''
        ..keepInTray = j['keep_in_tray'] != false
        ..seenVersion = j['seen_version'] is String ? j['seen_version'] : '';
    } catch (_) {
      return Prefs(f); // first start, or unreadable: start over
    }
  }

  Future<void> save() async {
    final f = _file;
    if (f == null) return;
    try {
      await f.parent.create(recursive: true);
      await f.writeAsString(
        jsonEncode({
          'speed_confirmed': speedConfirmed,
          'battery_done': batteryDone,
          'dismissed_update': dismissedUpdate,
          'keep_in_tray': keepInTray,
          'seen_version': seenVersion,
        }),
      );
    } on FileSystemException {
      // It holds until the window closes.
    }
  }
}

class Model extends ChangeNotifier {
  Model({Link? link, Status? status, this.phone = const PhoneState(), String? language, Prefs? prefs})
    : _link = link ?? SocketLink(),
      status = status ?? Status({}),
      ready = status != null,
      lang = language ?? 'en',
      prefs = prefs ?? Prefs(),
      _loadPrefs = prefs == null && status == null;

  final Link _link;
  Status status;
  PhoneState phone;
  bool ready; // the service has answered
  bool stuck = false; // and should have by now
  bool denied = false; // another user of this computer owns the service
  bool busy = false;
  String? message;
  String lang;
  double down = 0, up = 0; // bytes per second
  final downs = <double>[], ups = <double>[]; // the last minute of them, for the small graph
  Prefs prefs;
  final bool _loadPrefs;

  Timer? _timer;
  bool _visible = false, _polling = false;

  /// The version Hedioum was updated to since it was last seen, until the notice is
  /// closed.
  String? updatedTo;
  String? _openedWith; // the service's version when this window opened

  /// On Linux the package restarts only the service: this window still runs the old
  /// program until it is opened again.
  bool get staleWindow => Desktop.linux && _openedWith != null && status.version.isNotEmpty && status.version != _openedWith;

  void clearUpdated() {
    updatedTo = null;
    notifyListeners();
  }

  void _seeVersion(String v) {
    if (v.isEmpty) return;
    _openedWith ??= v;
    if (prefs.seenVersion == v) return;
    if (prefs.seenVersion.isNotEmpty) updatedTo = v;
    prefs.seenVersion = v;
    unawaited(prefs.save());
  }

  /// A desktop tray shows the icon, so the window may close into it.
  bool trayShown = false;

  void setTrayShown(bool shown) {
    trayShown = shown;
    notifyListeners();
    if (shown && !_visible && _timer == null) _timer = Timer(_trayBeat, _poll);
  }

  /// How often a hidden window with a tray icon asks the service, which is on this
  /// computer: the icon follows the tunnel, and nothing goes out on the network.
  static const _trayBeat = Duration(seconds: 5);
  DateTime _shown = DateTime.now();
  DateTime _pinged = DateTime(0);
  (DateTime, int, int)? _last;

  // While the kill switch holds the network the button must turn it off, error or not.
  bool get isOn => status.locked || (status.state != 'disconnected' && status.state != 'error');

  /// Called when the window appears or goes away: nobody looks, nobody asks. While
  /// a tray icon stands in for the window, it still asks now and then.
  Future<void> show(bool visible) async {
    _visible = visible;
    _shown = DateTime.now();
    _timer?.cancel();
    _timer = null;
    if (!visible) {
      if (trayShown) _timer = Timer(_trayBeat, _poll);
      return;
    }
    await _prepare();
    await _poll();
  }

  /// Started at login, with only the tray icon: the window stays hidden.
  Future<void> startHidden() async {
    _visible = false;
    await _prepare();
    await _poll();
  }

  Future<void> _prepare() async {
    if (_loadPrefs && prefs._file == null) prefs = await Prefs.load();
    await refreshPhone();
  }

  Future<void> refreshPhone() async {
    phone = await Android.state();
    lang = phone.language ?? (PlatformDispatcher.instance.locale.languageCode == 'fa' ? 'fa' : 'en');
    notifyListeners();
  }

  Future<void> setLanguage(String l) async {
    lang = l;
    notifyListeners();
    await Android.call('language', l);
  }

  Future<void> _poll() async {
    if (_polling) return;
    _polling = true;
    // Only while somebody looks, so the tunnel carries no steady beat of its own.
    final look = _visible && status.state == 'connected' && DateTime.now().difference(_pinged).inSeconds >= 10;
    if (look) _pinged = DateTime.now();
    final r = await _ask({'cmd': look ? 'ping' : 'status'});
    _polling = false;
    if (!busy) _apply(r);
    if (r != null && r['status'] == null && !denied) {
      denied = true;
      ready = false;
      notifyListeners();
    }
    if (!ready && !stuck && DateTime.now().difference(_shown).inSeconds > (Desktop.on ? 4 : 15)) {
      stuck = true;
      notifyListeners();
    }
    _timer?.cancel();
    _timer = null;
    if (_visible) {
      _timer = Timer(Duration(milliseconds: ready ? 1000 : 200), _poll);
    } else if (trayShown) {
      _timer = Timer(_trayBeat, _poll);
    }
  }

  Future<Map<String, dynamic>?> _ask(Map<String, dynamic> request) async {
    try {
      return await _link.ask(request).last;
    } catch (_) {
      return null; // the service is starting
    }
  }

  void _apply(Map<String, dynamic>? r) {
    final j = r?['status'];
    if (j == null) return;
    ready = true;
    denied = false;
    final s = Status(j);
    final now = DateTime.now();
    final l = _last;
    if (l != null && s.state == 'connected' && s.rx >= l.$2 && s.tx >= l.$3) {
      final dt = now.difference(l.$1).inMilliseconds / 1000;
      if (dt > 0.5) {
        down = (s.rx - l.$2) / dt;
        up = (s.tx - l.$3) / dt;
        _last = (now, s.rx, s.tx);
        for (final (list, v) in [(downs, down), (ups, up)]) {
          list.add(v);
          if (list.length > 60) list.removeAt(0);
        }
      }
    } else {
      down = up = 0;
      downs.clear();
      ups.clear();
      _last = (now, s.rx, s.tx);
    }
    status = s;
    _seeVersion(s.version);
    notifyListeners();
  }

  /// Sends a request; on failure [message] says why.
  Future<Map<String, dynamic>> ask(Map<String, dynamic> request) async {
    busy = true;
    message = null;
    notifyListeners();
    final r = await _ask(request) ?? {'ok': false, 'error': 'the service does not answer'};
    busy = false;
    _apply(r);
    if (r['ok'] != true) message = T(lang).problem(r['code'], r['error']);
    notifyListeners();
    return r;
  }

  /// Shows a message of the window's own.
  void say(String text) {
    message = text;
    notifyListeners();
  }

  void clearMessage() {
    message = null;
    notifyListeners();
  }

  Future<bool> send(Map<String, dynamic> request) async => (await ask(request))['ok'] == true;

  Future<void> toggle() async {
    if (isOn) {
      await send({'cmd': 'down'});
      return;
    }
    if (Desktop.on) {
      await send({'cmd': 'up'});
      return;
    }
    busy = true;
    message = null;
    notifyListeners();
    try {
      // Only the service may open the tunnel, so it has to be started, not just asked.
      await Android.call<bool>('connect');
      await Future.delayed(const Duration(milliseconds: 300));
    } on PlatformException catch (e) {
      message = e.message;
    }
    busy = false;
    _apply(await _ask({'cmd': 'status'}));
    notifyListeners();
  }

  /// Starts a speed test, or ends the one that runs; the status shows how it goes.
  Future<bool> speedTest({bool stop = false}) => send({'cmd': stop ? 'speedtest-stop' : 'speedtest'});

  /// A speed test makes heavy traffic, so not more than once every few minutes.
  static const speedPause = Duration(minutes: 3);
  bool get speedResting => speedWait > 0;

  /// Seconds until the next speed test may start; 0 = now.
  int get speedWait {
    final d = status.speed?.done;
    if (d == null) return 0;
    return (d + speedPause.inSeconds - DateTime.now().millisecondsSinceEpoch ~/ 1000).clamp(0, speedPause.inSeconds);
  }

  Future<void> remember(void Function(Prefs p) change) async {
    change(prefs);
    notifyListeners();
    await prefs.save();
  }

  Future<bool> checkUpdate() => send({'cmd': 'update-check'});

  /// Downloads, checks and installs the new version. On a phone the system installer
  /// takes over; it says what happened: "started", "permission" or "missing".
  Future<String?> installUpdate() async {
    // On a phone the service only downloads and checks; once the file is ready, the
    // system installer takes it from there.
    if (Desktop.on || status.update?.state != 'ready') {
      if (!await send({'cmd': 'update-install'})) return null;
      if (Desktop.on || status.update?.state != 'ready') return null;
    }
    try {
      return await Android.call<String>('install_update');
    } on PlatformException catch (e) {
      message = e.message;
      notifyListeners();
      return null;
    }
  }

  Future<bool> rollback() => send({'cmd': 'update-rollback'});
  Future<bool> change(Map<String, dynamic> values) => send({
    'cmd': 'settings',
    'settings': {...status.settings, ...values},
  });

  /// The steps of "server-check" or "server-setup"; the last one is the outcome.
  Future<SetupEvent> setup(String cmd, Map<String, dynamic> login, void Function(String step) step) async {
    try {
      await for (final j in _link.ask({'cmd': cmd, 'login': login})) {
        final e = SetupEvent(j);
        if (e.done) return e;
        if (e.step != null) step(e.step!);
      }
    } catch (e) {
      return SetupEvent.failed('internal', '$e');
    }
    return SetupEvent.failed('internal', null);
  }

  /// What the service wrote before it died.
  Future<String> _leftLogs() async {
    final dir = File(await Android.call<String>('socket') ?? '').parent.path;
    final out = StringBuffer('the service does not answer\n');
    for (final name in ['crash.log', 'client.log']) {
      final f = File('$dir/$name');
      if (await f.exists()) out.write('\n== $name ==\n${await f.readAsString()}');
    }
    out.write('\n== android ==\n${await Android.call<String>('crash')}');
    return out.toString();
  }

  /// Returns whether a report was saved.
  Future<bool> saveReport() async {
    final r = await _ask({'cmd': 'diag'});
    final text = r?['text'] ?? await _leftLogs();
    final d = DateTime.now().toIso8601String().substring(0, 19).replaceAll(RegExp('[-:]'), '').replaceAll('T', '-');
    return await Android.call<bool>('save', {'name': 'hedioum-report-$d.txt', 'text': text}) ?? false;
  }
}
