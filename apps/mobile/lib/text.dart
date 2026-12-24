import 'model.dart';

/// The two languages side by side, so neither can be forgotten.
class T {
  const T(this.lang);
  final String lang;
  bool get fa => lang == 'fa';

  String call(String en, String fa) => this.fa ? fa : en;

  /// What the tunnel is; the button's action is [action].
  String state(String s) => switch (s) {
    'connected' => this('Connected', 'وصل است'),
    'connecting' => this('Connecting…', 'در حال اتصال…'),
    'reconnecting' => this('Reconnecting…', 'در حال اتصال دوباره…'),
    'error' => this('Not connected', 'وصل نشد'),
    _ => this('Disconnected', 'قطع است'),
  };

  String action(bool on) => on ? this('Disconnect', 'قطع کردن') : this('Connect', 'وصل شدن');

  /// A count inside a sentence: Persian digits in Persian prose. Addresses, ports and
  /// measurements keep Latin digits everywhere.
  String n(int v) => fa ? v.toString().split('').map((c) => '۰۱۲۳۴۵۶۷۸۹'[c.codeUnitAt(0) - 48]).join() : '$v';

  /// "9 of 10 ports OK".
  /// When the next speed test may start: "You can test again in 2:31."
  String speedAgain(int s) {
    final m = '${s ~/ 60}:${(s % 60).toString().padLeft(2, '0')}';
    return this('You can test again in $m.', '${fa ? m.split('').map((c) => c == ':' ? c : n(int.parse(c))).join() : m} دیگر می‌توانید دوباره تست کنید.');
  }

  String portsOk(int ok, int all) => this('$ok of $all ports OK', '${n(ok)} از ${n(all)} پورت سالم');

  String get protectionOn => this('Protection: internet is blocked if the tunnel drops', 'محافظت: اگر تانل قطع شود اینترنت بسته می‌شود');
  String get protectionOff => this('Protection off: your real address can leak', 'محافظت خاموش: آی‌پی واقعی ممکن است لو برود');
  String get protectionFailed =>
      this('The kill switch could not start. Save a report and send it.', 'قطع خودکار اینترنت فعال نشد. گزارش را ذخیره کنید و بفرستید.');
  String get aboveSafe => this('Speed above the safe zone', 'سرعت بالاتر از محدوده‌ی امن');

  String preset(String p) => switch (p) {
    'careful' => this('Careful', 'محتاط'),
    'fast' => this('Fast', 'سریع'),
    _ => this('Balanced', 'متعادل'),
  };

  String get speedWarning => this(
    'Above 75 Mbit/s the traffic is easier to detect. Your server may get blocked.',
    'بالاتر از ۷۵ مگابیت، ترافیک راحت‌تر شناسایی می‌شود و ممکن است سرور فیلتر شود.',
  );

  String get noLimitWarning => this('Only for server-to-server or very fast links.', 'فقط برای ارتباط سرور به سرور یا خط خیلی سریع.');

  String get speedTestCost => this(
    'It uses about 50 MB and makes heavy traffic. Use it rarely.',
    'حدود ۵۰ مگابایت مصرف می‌کند و ترافیک پرحجمی می‌سازد. کم استفاده کنید.',
  );

  /// The share of the line the tunnel gives, as a sentence.
  String verdict(int percent) => this('The tunnel gives $percent% of your line', 'تانل ${n(percent)}٪ از خط شما را می‌دهد');

  String updateReady(String v) => this('Version $v is ready', 'نسخه‌ی $v آماده است');

  String? updateProblem(String? code, String? error) => switch (code) {
    null || '' => error,
    'offline' => this('The update server could not be reached.', 'سرور به‌روزرسانی در دسترس نبود.'),
    'bad_signature' => this(
      'The download did not carry Hedioum\'s signature and was thrown away.',
      'فایل دانلودشده امضای هدیوم را نداشت و پاک شد.',
    ),
    'no_asset' => this('This version has no file for this device yet.', 'این نسخه هنوز فایلی برای این دستگاه ندارد.'),
    _ => this('The update failed: ', 'به‌روزرسانی انجام نشد: ') + (error ?? ''),
  };

  String checkEvery(String v) => switch (v) {
    'weekly' => this('Weekly', 'هفتگی'),
    'never' => this('Never', 'هرگز'),
    _ => this('Daily', 'روزانه'),
  };

  /// Which side must update so the two work together again.
  String? compat(String c) => switch (c) {
    'update_server' => this(
      'This server runs a Hedioum too old for this app. The server must be updated.',
      'هدیوم روی این سرور برای این برنامه قدیمی است. سرور باید به‌روز شود.',
    ),
    'update_app' => this('This server is newer than this app. Update the app.', 'این سرور از این برنامه تازه‌تر است. برنامه را به‌روز کنید.'),
    _ => null,
  };

  /// The steps of setting up a server, in order; see [step].
  static const steps = ['connect', 'download', 'configure', 'verify'];
  static const restartSteps = ['connect', 'restart', 'verify'];
  static const tunnelSteps = ['connect', 'download', 'verify']; // an update through the tunnel

  String stepOf(int i, int of) => this('Step $i of $of', 'مرحله‌ی ${n(i)} از ${n(of)}');

  String step(String s) => switch (s) {
    'download' => this('Downloading Hedioum on the server…', 'دانلود هدیوم روی سرور…'),
    'configure' => this('Setting up the server…', 'تنظیم سرور…'),
    'restart' => this('Restarting Hedioum on the server…', 'ری‌استارت هدیوم روی سرور…'),
    'verify' => this('Testing the login and the tunnel…', 'تست ورود و تانل…'),
    _ => this('Connecting to the server…', 'اتصال به سرور…'),
  };

  String setupProblem(SetupEvent e) {
    final more = e.error == null ? '' : '\n\n${e.error}';
    return switch (e.code) {
      'unreachable' => this('The server does not answer at this address and port.', 'سرور روی این آدرس و پورت جواب نمی‌دهد.'),
      'no_direct_route' => this(
        'This connection has relays only, and a relay never carries changes of the server. The owner updates and restarts the server over its direct route.',
        'این اتصال فقط رله دارد و رله هیچ‌وقت تغییرِ سرور را جابه‌جا نمی‌کند. صاحب سرور، سرور را از مسیر مستقیم به‌روز یا ری‌استارت می‌کند.',
      ),
      'login_failed' =>
        this('The server did not accept this user and password or key.', 'سرور این نام کاربری و رمز یا کلید را قبول نکرد.') +
            (e.error?.contains(RegExp('unable to authenticate|message type 51')) == true ? '' : more),
      'host_key_changed' => this(
        'The server\'s key changed since you accepted it. Stop if you did not expect this.',
        'کلید سرور نسبت به چیزی که تأیید کردید عوض شده است. اگر انتظارش را نداشتید ادامه ندهید.',
      ),
      'not_root' => this(
        'This user cannot run commands as root without a password. Use root.',
        'این کاربر بدون رمز دسترسی root ندارد. با root وارد شوید.',
      ),
      'password_expired' => this(
        'The server wants a new password. Log in once with an SSH app, change it, then come back.',
        'سرور رمز تازه می‌خواهد. یک بار با یک برنامه‌ی SSH وارد شوید، رمز را عوض کنید و برگردید.',
      ),
      'unsupported_server' =>
        this(
              'This server is not supported. A fresh Ubuntu or Debian works.',
              'این سرور پشتیبانی نمی‌شود. یک اوبونتو یا دبیان تازه مناسب است.',
            ) +
            more,
      'ports_busy' =>
        this(
              'Other programs use ports the tunnel needs. Nothing was changed. Ports: ',
              'برنامه‌های دیگری از پورت‌های لازم استفاده می‌کنند. چیزی تغییر نکرد. پورت‌ها: ',
            ) +
            (e.error ?? ''),
      'server_is_hub' => this(
        'This server is set up as an Iran hub, not as a foreign server.',
        'این سرور به عنوان هاب ایران تنظیم شده، نه سرور خارج.',
      ),
      'bad_domain' => this('This is not a domain. Example: panel.example.com', 'این یک دامنه نیست. نمونه: panel.example.com'),
      'domain_unset' =>
        this(
              'The domain has no address yet. At your domain provider, add an A record with the server\'s address, wait a few minutes and try again.',
              'این دامنه هنوز به جایی وصل نیست. در پنل دامنه یک رکورد A با آی‌پی سرور بسازید، چند دقیقه صبر کنید و دوباره امتحان کنید.',
            ) +
            more,
      'domain_elsewhere' =>
        this(
              'The domain points to another address. Its A record must be this server, with no AAAA record and no CDN proxy (in Cloudflare: gray cloud).',
              'این دامنه به آدرس دیگری وصل است. رکورد A باید آی‌پی همین سرور باشد، رکورد AAAA نداشته باشد و پروکسی CDN خاموش باشد (در کلودفلر: ابر خاکستری).',
            ) +
            more,
      'no_cert_port' => this(
        'A certificate needs port 80 or 443, and Hedioum uses neither on this server.',
        'گرفتن گواهی پورت ۸۰ یا ۴۴۳ می‌خواهد و هدیوم روی این سرور از هیچ‌کدام استفاده نمی‌کند.',
      ),
      'setup_reverted' =>
        this('The setup did not pass its test, so it was undone.', 'تنظیم سرور از تست رد نشد و تغییرات برگردانده شد.') + more,
      'server_busy' => this(
        'The server changed a moment ago or is still busy with it. Try again in a few minutes.',
        'سرور همین الان تغییر کرده یا هنوز مشغول آن است. چند دقیقه‌ی دیگر دوباره امتحان کنید.',
      ),
      _ => e.error ?? this('The setup failed.', 'تنظیم سرور انجام نشد.'),
    };
  }

  /// The service a port poses as.
  static String mimic(String m) =>
      const {
        'ssh': 'SSH', 'tls': 'HTTPS', 'https-alt': 'HTTPS (alt)', 'smtp': 'SMTP', 'smtps': 'SMTPS', 'imap': 'IMAP', //
        'imaps': 'IMAPS', 'directadmin': 'DirectAdmin', 'docker': 'Docker', 'grafana': 'Grafana', 'prometheus': 'Prometheus',
        'cpanel': 'cPanel', 'whm': 'WHM', 'webmail': 'Webmail', 'postgres': 'PostgreSQL', 'mysql': 'MySQL',
      }[m] ??
      m;

  String port(PortStatus p) {
    final why = switch (p.reason) {
      'refused' => this('closed on the server', 'روی سرور بسته است'),
      'silent' => this('no answer, perhaps filtered', 'جواب نمی‌دهد، شاید فیلتر است'),
      'handshake' => this('cut off, perhaps filtered', 'وصل و قطع می‌شود، شاید فیلتر است'),
      _ => this('not reachable', 'در دسترس نیست'),
    };
    return switch (p.state) {
      'up' => this('${p.pipes} in use', '${n(p.pipes)} اتصال') + ((p.ping ?? 0) > 0 ? ' · ${ms(p.ping)}' : ''),
      'ready' => this('works, not in use', 'سالم، بدون اتصال'),
      'unstable' => this('unstable: ', 'ناپایدار: ') + why,
      'down' => why,
      _ => this('not tried yet', 'هنوز امتحان نشده'),
    };
  }

  String? problem(String? code, String? text) => switch (code) {
    null || '' => text,
    'offline' => this('This device has no internet connection.', 'این دستگاه به اینترنت وصل نیست.'),
    'unreachable' => this(
      'The server does not answer. Check that it is running. On a public Wi-Fi, disconnect here and sign in to the network first.',
      'سرور جواب نمی‌دهد. روشن بودن سرور را بررسی کنید. اگر وای‌فای عمومی است، اول اینجا قطع کنید و وارد صفحه‌ی ورود وای‌فای شوید.',
    ),
    'relay_unreachable' => this(
      'The relay does not answer on any port: it may be off or blocked. Hedioum keeps trying; if it lasts, tell the server\'s owner.',
      'رله روی هیچ پورتی جواب نمی‌دهد: ممکن است خاموش یا مسدود باشد. هدیوم دوباره تلاش می‌کند؛ اگر ادامه داشت، به صاحب سرور خبر دهید.',
    ),
    'relay_no_server' => this(
      'The relay answers, but the server does not answer through it. Hedioum keeps trying; if it lasts, tell the server\'s owner.',
      'رله جواب می‌دهد، ولی سرور از طریق آن جواب نمی‌دهد. هدیوم دوباره تلاش می‌کند؛ اگر ادامه داشت، به صاحب سرور خبر دهید.',
    ),
    'bad_token' => this('The pairing token is not valid.', 'توکن اتصال معتبر نیست.'),
    'account_disabled' => this(
      'The server\'s owner has turned this connection off. Ask them to turn it on again.',
      'صاحب سرور این اتصال را خاموش کرده است. از او بخواهید دوباره روشنش کند.',
    ),
    'account_expired' => this(
      'This connection has expired. Ask the server\'s owner to extend it.',
      'مهلت این اتصال تمام شده است. از صاحب سرور بخواهید تمدیدش کند.',
    ),
    'account_quota' => this(
      'The traffic of this connection is used up. Ask the server\'s owner for more.',
      'حجم این اتصال تمام شده است. از صاحب سرور بخواهید حجم بیشتری بدهد.',
    ),
    'account_devices' => this(
      'This connection is in use on as many devices as it allows. Disconnect one of them; this one tries again by itself.',
      'این اتصال روی حداکثر تعداد دستگاه مجاز در حال استفاده است. یکی را قطع کنید؛ این دستگاه خودش دوباره تلاش می‌کند.',
    ),
    'share_unreachable' => this(
      'Sharing makes a separate user on the server, and the server does not answer from here. Try again when it is reachable.',
      'اشتراک یک کاربر جدا روی سرور می‌سازد و سرور از اینجا جواب نمی‌دهد. وقتی سرور در دسترس بود دوباره امتحان کنید.',
    ),
    'users_unsupported' => this(
      'This server runs an older Hedioum: users need v0.13 or newer. Update the server first.',
      'روی این سرور هدیوم قدیمی‌تری هست: کاربرها نسخه‌ی ۰.۱۳ یا جدیدتر می‌خواهند. اول سرور را به‌روز کنید.',
    ),
    'users_not_owner' => this(
      'This connection is a user\'s. Only the server\'s own token can manage its users.',
      'این اتصال مال یک کاربر است. فقط توکن خود سرور می‌تواند کاربرها را مدیریت کند.',
    ),
    'share_failed' => this(
      'The server could not make a user to share with. Check its log, or update it.',
      'سرور نتوانست برای اشتراک کاربر بسازد. لاگ سرور را ببینید یا به‌روزش کنید.',
    ),
    'bad_code' => this('The code does not open this text. Check both.', 'این کد، این متن را باز نمی‌کند. هر دو را بررسی کنید.'),
    'kill_switch' => this(
      'The kill switch could not block the internet outside the tunnel, so the tunnel stays off. Turn the kill switch off in Settings to connect without it, or save a report and send it.',
      'قطع خودکار اینترنت نتوانست اینترنتِ بیرون از تانل را ببندد، برای همین تانل خاموش ماند. برای وصل شدن بدون آن، قطع خودکار را در تنظیمات خاموش کنید، یا گزارش را ذخیره کنید و بفرستید.',
    ),
    'permission' => this(
      'Android did not allow the VPN. Another VPN may be set to “Always-on” in the phone\'s settings.',
      'اندروید اجازه‌ی VPN را نداد. شاید در تنظیمات گوشی، یک VPN دیگر روی «همیشه روشن» است.',
    ),
    _ => text,
  };

  String ms(int? v) => v == null
      ? '…'
      : v > 0
      ? '\u2066$v ms\u2069'
      : '—';

  /// Megabits per second, kept left to right inside right-to-left text.
  String mbit(double v) => v > 0 ? '\u2066${v.toStringAsFixed(v >= 100 ? 0 : 1)} Mbit/s\u2069' : '—';

  String speedPhase(String p) => switch (p) {
    'line_down' => this('Measuring the line: download…', 'اندازه‌گیری خط: دانلود…'),
    'line_up' => this('Measuring the line: upload…', 'اندازه‌گیری خط: آپلود…'),
    'tunnel_down' => this('Measuring the tunnel: download…', 'اندازه‌گیری تانل: دانلود…'),
    'tunnel_up' => this('Measuring the tunnel: upload…', 'اندازه‌گیری تانل: آپلود…'),
    _ => this('Starting…', 'شروع…'),
  };

  String? speedProblem(SpeedTest s) => switch (s.code) {
    null || '' => null,
    'canceled' => this('Stopped before the end.', 'پیش از پایان متوقف شد.'),
    'old_server' => this(
      'The server is too old for this test. Update Hedioum on the server.',
      'سرور برای این تست قدیمی است. هدیوم را روی سرور به‌روز کنید.',
    ),
    _ => this('The test did not finish: ', 'تست تمام نشد: ') + (s.error ?? ''),
  };

  String get speedHelp => this(
    'Line to the server: your internet to the server, on one connection of its own, without the tunnel\'s speed limits. '
        'Through the tunnel: what your apps get now, over the tunnel\'s connections and their limits. '
        'Neither includes the server\'s own internet, so web sites can be slower.',
    'خط تا سرور: سرعت اینترنت شما تا سرور، روی یک اتصال جدا و بدون محدودیت‌های تانل. '
        'از داخل تانل: سرعتی که برنامه‌ها همین حالا می‌گیرند، روی اتصال‌های تانل و با محدودیت‌هایشان. '
        'هیچ‌کدام اینترنت خود سرور را در بر نمی‌گیرد، پس سایت‌ها ممکن است کندتر باشند.',
  );

  String times(int v) => this(v == 1 ? 'once' : '$v times', '${n(v)} بار');

  /// The way the tunnel goes: "Relay · tehran-1" or "Direct". The relay's name stays left
  /// to right inside right-to-left text.
  String route(ServerRoute r) => r.relay ? _relay(r.name) : this('Direct', 'مستقیم');

  String _relay(String name) => this('Relay · \u2066$name\u2069', 'رله · \u2066$name\u2069');

  /// One choice of the Route setting: 'auto', 'direct' or 'relay:NAME'.
  String routeChoice(String key) => switch (key) {
    'auto' => this('Auto (recommended)', 'خودکار (پیشنهادی)'),
    'direct' => this('Direct', 'مستقیم'),
    _ => _relay(key.substring('relay:'.length)),
  };

  String get routeHelp => this(
    'Auto picks the route that works and is faster, and sticks to it. '
        'Direct goes straight to the server. A relay goes through a server inside Iran.',
    'خودکار راهی را که کار می‌کند و سریع‌تر است انتخاب می‌کند و روی آن می‌ماند. '
        'مستقیم یک‌راست به سرور می‌رود. رله از یک سرور داخل ایران می‌گذرد.',
  );
}

String bytes(num n) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  var v = n.toDouble(), i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return '${v.toStringAsFixed(i == 0 || v >= 100 ? 0 : 1)} ${units[i]}';
}

/// Digits in groups of three.
String grouped(int n) => n.toString().replaceAllMapped(RegExp(r'(?<=\d)(?=(\d{3})+$)'), (_) => ',');
