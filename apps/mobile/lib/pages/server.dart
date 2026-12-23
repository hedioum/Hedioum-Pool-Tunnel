import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../common.dart';
import '../model.dart';
import '../text.dart';
import '../tokens.dart';

/// Turns a fresh server into a Hedioum server over SSH.
class ServerPage extends StatefulWidget {
  const ServerPage(this.model, {super.key, this.update, this.restart = false, this.tunnel, this.relayed = false});
  final Model model;
  final String? update; // the address of a server to update, rather than a new one
  final bool restart; // restart that server instead, changing nothing on it
  final String? tunnel; // the saved server to update or restart through the tunnel first
  // The tunnel runs through a relay now. The change still goes to the server itself (its
  // direct route, then SSH to its own address): a relay never carries it.
  final bool relayed;

  @override
  State<ServerPage> createState() => _ServerPageState();
}

enum _Stage { form, working, hostKey, confirm, done }

class _ServerPageState extends State<ServerPage> {
  late final _host = TextEditingController(text: widget.update ?? ''), _port = TextEditingController(text: '22');
  final _user = TextEditingController(text: 'root'), _password = TextEditingController();
  final _key = TextEditingController(), _domain = TextEditingController();
  bool _useKey = false, _hasDomain = false, _badFile = false;

  late _Stage _stage = widget.tunnel != null ? _Stage.confirm : _Stage.form;
  String _step = 'connect', _hostKey = '';
  SetupEvent _found = SetupEvent({});
  SetupEvent? _failure;
  bool _updated = false; // the last run updated an existing server
  bool _tunnelOver = false; // the try through the tunnel failed: SSH from here on
  bool _viaSsh = false; // the server cannot do it through the tunnel: log in instead
  int _misses = 0; // status updates without the job
  int? _seq; // the change this page follows

  bool get _tunnel => widget.tunnel != null && !_tunnelOver;

  Model get model => widget.model;

  @override
  void initState() {
    super.initState();
    model.message = null;
    for (final c in [_host, _port, _user, _password, _key, _domain]) {
      c.addListener(() => setState(() {}));
    }
  }

  @override
  void dispose() {
    model.removeListener(_follow);
    for (final c in [_host, _port, _user, _password, _key, _domain]) {
      c.dispose();
    }
    Android.window();
    super.dispose();
  }

  int? get _portNumber {
    final p = int.tryParse(_port.text.trim().isEmpty ? '22' : _port.text.trim());
    return p != null && p > 0 && p < 65536 ? p : null;
  }

  bool get _ready =>
      _host.text.trim().isNotEmpty &&
      _user.text.trim().isNotEmpty &&
      _portNumber != null &&
      (_useKey ? _key.text.trim().isNotEmpty : _password.text.isNotEmpty) &&
      (!_hasDomain || _domain.text.trim().isNotEmpty);

  Map<String, dynamic> get _login => {
    'host': _host.text.trim(),
    'port': _portNumber,
    'user': _user.text.trim(),
    'password': _password.text,
    'use_key': _useKey,
    if (_useKey) 'key': '${_key.text.trim()}\n',
    'host_key': _hostKey,
    if (_hasDomain) 'domain': _domain.text.trim(),
  };

  void _to(_Stage s) {
    if (mounted) setState(() => _stage = s);
    Android.window(awake: s == _Stage.working);
  }

  void _fail(SetupEvent e) {
    _failure = e;
    _to(_Stage.form);
  }

  Future<void> _check({String accept = ''}) async {
    _hostKey = accept;
    _failure = null;
    _step = 'connect';
    _to(_Stage.working);
    final r = await model.setup('server-check', _login, (_) {});
    if (!mounted) return;
    if (r.code != null) return _fail(r);
    if (r.fingerprint != null && accept.isEmpty) {
      _hostKey = r.fingerprint!;
      return _to(_Stage.hostKey);
    }
    _found = r;
    _to(_Stage.confirm);
  }

  /// Updates or restarts the server through the tunnel, with the server's own key: no
  /// login. The service does it and its status follows; a server that cannot falls back
  /// to the SSH login.
  Future<void> _viaTunnel() async {
    _step = 'connect';
    _to(_Stage.working);
    final r = await model.ask({'cmd': 'server-tunnel', 'id': widget.tunnel, 'action': widget.restart ? 'restart' : 'update'});
    if (!mounted) return;
    if (r['ok'] != true) return _tunnelEnded(SetupEvent.failed(r['code'] ?? 'internal', r['error']));
    _seq = r['status']?['server_job']?['seq'];
    model.addListener(_follow);
    _follow();
  }

  void _follow() {
    if (!mounted) return;
    final j = model.status.serverJob;
    if (j == null || j.id != widget.tunnel || (_seq != null && j.seq != _seq)) {
      // The service restarted and forgot the job: the server's version row tells the rest.
      if (++_misses > 5) {
        model.removeListener(_follow);
        final t = T(model.lang);
        _tunnelEnded(
          SetupEvent.failed(
            'internal',
            t('The app lost track of the change. Check the server\'s version.', 'برنامه پیگیری تغییر را از دست داد. نسخه‌ی سرور را بررسی کنید.'),
          ),
        );
      }
      return;
    }
    _misses = 0;
    if (!j.done) {
      if (j.step != _step) setState(() => _step = j.step);
      return;
    }
    model.removeListener(_follow);
    _tunnelEnded(SetupEvent({'done': true, 'installed': j.installed, 'code': j.code, 'error': j.error}));
  }

  void _tunnelEnded(SetupEvent e) {
    model.message = null;
    if (e.code != null) _tunnelOver = true;
    if (e.code == 'tunnel_unsupported') {
      _viaSsh = true;
      return _to(_Stage.form);
    }
    if (e.code != null) return _fail(e);
    _found = e;
    _updated = !widget.restart;
    _to(_Stage.done);
  }

  /// Restarts Hedioum on the server; nothing there changes.
  Future<void> _restart() async {
    _to(_Stage.working);
    final r = await model.setup('server-restart', _login, (s) {
      if (mounted) setState(() => _step = s);
    });
    if (!mounted) return;
    if (r.code != null) return _fail(r);
    _password.clear();
    _key.clear();
    _found = r;
    _to(_Stage.done);
  }

  /// Replaces Hedioum on a server that has an older one; its token stays the same.
  Future<void> _update() async {
    _to(_Stage.working);
    final r = await model.setup('server-update', _login, (s) {
      if (mounted) setState(() => _step = s);
    });
    if (!mounted) return;
    if (r.code != null) return _fail(r);
    _password.clear();
    _key.clear();
    _found = r;
    _updated = true;
    _to(_Stage.done);
  }

  Future<void> _install() async {
    var r = _found;
    if (r.token == null || r.setsDomain) {
      _to(_Stage.working);
      r = await model.setup('server-setup', _login, (s) {
        if (mounted) setState(() => _step = s);
      });
      if (!mounted) return;
      if (r.token == null) return _fail(r);
    }
    // Added with "setup": this app can log in as root there, so it may update it later.
    final saved = await model.ask({'cmd': 'add', 'name': _host.text.trim(), 'token': r.token, 'setup': true});
    if (!mounted) return;
    if (saved['ok'] != true) return _fail(SetupEvent.failed('internal', model.message));
    _password.clear();
    _key.clear();
    _found = r;
    _updated = false;
    _to(_Stage.done);
  }

  @override
  Widget build(BuildContext context) => PopScope(
    canPop: _stage != _Stage.working,
    child: Sheet(
      model: model,
      title: (t) => widget.restart
          ? t('Restart server', 'ری‌استارت سرور')
          : widget.update != null
          ? t('Update server', 'به‌روزرسانی سرور')
          : t('Set up a server', 'ساخت سرور'),
      children: (context, t) => switch (_stage) {
        _Stage.form => _form(t),
        _Stage.working => _working(t),
        _Stage.hostKey => [
          _head(t('Is this your server?', 'این سرور شماست؟')),
          Text(
            t(
              'This is the server\'s key. If your provider shows one, compare them. Your password is sent only after you continue.',
              'این کلید سرور است. اگر فروشنده کلید را نشان می‌دهد مقایسه کنید. رمز شما فقط بعد از زدن ادامه فرستاده می‌شود.',
            ),
          ),
          const SizedBox(height: 12),
          Ltr(child: SelectableText(_hostKey, style: Typo.mono)),
          Note(
            t(
              'If unsure and this is a brand-new server, continue.',
              'اگر مطمئن نیستید و سرور تازه است، ادامه دهید.',
            ),
          ),
          _buttons(t, t('Continue', 'ادامه'), () => _check(accept: _hostKey)),
        ],
        _Stage.confirm => _confirm(t),
        _Stage.done => _done(t),
      },
    ),
  );

  Widget _head(String text) => Padding(
    padding: const EdgeInsets.only(bottom: 10),
    child: Text(text, style: Theme.of(context).textTheme.titleMedium?.copyWith(fontWeight: FontWeight.w600)),
  );

  Widget _buttons(T t, String go, VoidCallback action, {VoidCallback? cancel}) => Padding(
    padding: const EdgeInsets.only(top: 20),
    child: Row(
      children: [
        Expanded(
          child: OutlinedButton(onPressed: cancel ?? () => _to(_Stage.form), child: Text(t('Cancel', 'انصراف'))),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: FilledButton(onPressed: action, child: Text(go)),
        ),
      ],
    ),
  );

  Widget _field(TextEditingController c, String label, {bool secret = false, TextInputType? type, String? hint}) => Padding(
    padding: const EdgeInsets.only(bottom: 12),
    child: TextField(
      textDirection: TextDirection.ltr,
      controller: c,
      obscureText: secret,
      autocorrect: false,
      enableSuggestions: false,
      keyboardType: type,
      decoration: InputDecoration(labelText: label, hintText: hint),
    ),
  );

  Future<void> _file() async {
    try {
      final text = await Android.call<String>('file');
      if (text == null || !mounted) return;
      setState(() => _badFile = !text.contains('PRIVATE KEY'));
      if (!_badFile) _key.text = text.trim();
    } on PlatformException {
      if (mounted) setState(() => _badFile = true);
    }
  }

  /// Through a relay: where the change goes instead.
  Widget _directNote(T t) => Note(
    t(
      'You are connected through a relay. This goes to the server itself, over its own address; the relay never carries it.',
      'شما از طریق رله وصل هستید. این کار مستقیم به خود سرور و آدرس خودش می‌رود؛ رله هیچ‌وقت آن را جابه‌جا نمی‌کند.',
    ),
  );

  List<Widget> _form(T t) => [
    if (widget.relayed && _tunnelOver)
      Note(
        t(
          'A relay never carries changes of the server, and the server did not answer on its own address through the tunnel. Log in over SSH to the server\'s own address below.',
          'رله هیچ‌وقت تغییرِ سرور را جابه‌جا نمی‌کند و سرور روی آدرس خودش از داخل تانل جواب نداد. با SSH به آدرس خود سرور (پایین) وارد شوید.',
        ),
      )
    else if (_viaSsh)
      Note(
        t(
          'This server cannot do this through the tunnel yet. Log in over SSH instead; once updated, it can.',
          'این سرور هنوز نمی‌تواند این کار را از داخل تانل انجام دهد. با SSH وارد شوید؛ بعد از به‌روزرسانی می‌تواند.',
        ),
      ),
    Text(
      widget.update != null
          ? t('Log in to the server over SSH. The login is not saved.', 'با SSH وارد سرور شوید. مشخصات ورود ذخیره نمی‌شود.')
          : t(
              'Use a fresh Ubuntu or Debian server outside Iran. Enter the login your provider gave you; it is not saved.',
              'یک سرور تازه‌ی اوبونتو یا دبیان خارج از ایران لازم است. مشخصات ورودی را که از فروشنده گرفته‌اید وارد کنید؛ ذخیره نمی‌شود.',
            ),
    ),
    const SizedBox(height: 16),
    Ltr(
      child: Row(
        children: [
          Expanded(child: _field(_host, t('Server address', 'آدرس سرور'), type: TextInputType.url)),
          const SizedBox(width: 10),
          SizedBox(width: 92, child: _field(_port, t('SSH port', 'پورت SSH'), type: TextInputType.number)),
        ],
      ),
    ),
    _field(_user, t('User', 'نام کاربری')),
    SegmentedButton<bool>(
      segments: [
        ButtonSegment(value: false, label: Text(t('Password', 'رمز'))),
        ButtonSegment(value: true, label: Text(t('SSH key', 'کلید SSH'))),
      ],
      selected: {_useKey},
      onSelectionChanged: (s) => setState(() => _useKey = s.first),
    ),
    const SizedBox(height: 14),
    if (_useKey) ...[
      TextField(
        textDirection: TextDirection.ltr,
        controller: _key,
        minLines: 3,
        maxLines: 3,
        autocorrect: false,
        enableSuggestions: false,
        style: Typo.mono,
        decoration: InputDecoration(labelText: t('Private key', 'کلید خصوصی')),
      ),
      Align(
        alignment: AlignmentDirectional.centerStart,
        child: TextButton.icon(icon: const Icon(Icons.folder_open), label: Text(t('Choose a file', 'انتخاب فایل')), onPressed: _file),
      ),
      if (_badFile) Notice(t('This file is not a private key.', 'این فایل کلید خصوصی نیست.'), kind: NoticeKind.error),
      _field(_password, t('Key passphrase, if it has one', 'رمز کلید، اگر دارد'), secret: true),
    ] else
      _field(_password, t('Password', 'رمز'), secret: true),
    if (!widget.restart)
      SwitchListTile(
        contentPadding: EdgeInsets.zero,
        title: Text(t('I have a domain for this server', 'برای این سرور دامنه دارم')),
        value: _hasDomain,
        onChanged: (v) => setState(() => _hasDomain = v),
      ),
    if (_hasDomain) _field(_domain, t('Domain', 'دامنه'), type: TextInputType.url, hint: 'panel.example.com'),
    if (!widget.restart)
      Note(
        _hasDomain
            ? t(
                'First point the domain\'s A record to the server\'s address, without a CDN proxy. The server then gets a real certificate from Let\'s Encrypt and renews it by itself.',
                'اول رکورد A دامنه را به آی‌پی سرور وصل کنید، بدون پروکسی CDN. بعد سرور خودش گواهی واقعی از Let\'s Encrypt می‌گیرد و تمدید می‌کند.',
              )
            : t(
                'Without a domain the server uses a self-made certificate. It works, but is easier to recognise.',
                'بدون دامنه، سرور از گواهی خودساخته استفاده می‌کند. کار می‌کند، ولی راحت‌تر شناخته می‌شود.',
              ),
      ),
    if (_failure != null) Notice(t.setupProblem(_failure!), kind: NoticeKind.error),
    const SizedBox(height: 12),
    FilledButton(onPressed: _ready ? _check : null, child: Text(t('Continue', 'ادامه'))),
  ];

  List<Widget> _confirm(T t) {
    final domain = _domain.text.trim();
    if (_tunnel) {
      void cancel() => Navigator.of(context).maybePop();
      if (widget.restart) {
        return [
          _head(t('Restart Hedioum on this server?', 'هدیوم روی این سرور ری‌استارت شود؟')),
          Text(
            t(
              'Nothing on the server changes. The tunnel drops for a few seconds and comes back by itself.',
              'چیزی روی سرور تغییر نمی‌کند. تانل چند ثانیه قطع می‌شود و خودش برمی‌گردد.',
            ),
          ),
          if (widget.relayed) _directNote(t),
          _buttons(t, t('Restart', 'ری‌استارت'), _viaTunnel, cancel: cancel),
        ];
      }
      final v = model.status.activeVer?.latest ?? '';
      return [
        _head(t('Update Hedioum on this server?', 'هدیوم روی این سرور به‌روز شود؟')),
        if (v.isNotEmpty) Ltr(child: Text(v, style: Typo.mono)),
        Text(
          t(
            'The server downloads this version, checks Hedioum\'s signature and restarts with it; no login is needed. The tunnel stops for a moment. If the new version does not start, or this app cannot reach it, the server goes back to the old one by itself.',
            'سرور این نسخه را دانلود می‌کند، امضای هدیوم را بررسی می‌کند و با آن از نو شروع می‌شود؛ ورود به سرور لازم نیست. تانل چند لحظه قطع می‌شود. اگر نسخه‌ی تازه بالا نیاید یا این برنامه به آن نرسد، سرور خودش به نسخه‌ی قبلی برمی‌گردد.',
          ),
        ),
        if (widget.relayed) _directNote(t),
        _buttons(t, t('Update server', 'به‌روزرسانی سرور'), _viaTunnel, cancel: cancel),
      ];
    }
    if (widget.restart) {
      if (_found.token == null) {
        return [
          _head(t('Hedioum is not on this server', 'هدیوم روی این سرور نیست')),
          _buttons(t, t('Back', 'برگشت'), () => _to(_Stage.form)),
        ];
      }
      return [
        _head(t('Restart Hedioum on this server?', 'هدیوم روی این سرور ری‌استارت شود؟')),
        Text(
          t(
            'Nothing on the server changes. The tunnel drops for a few seconds and comes back by itself.',
            'چیزی روی سرور تغییر نمی‌کند. تانل چند ثانیه قطع می‌شود و خودش برمی‌گردد.',
          ),
        ),
        _buttons(t, t('Restart', 'ری‌استارت'), _restart),
      ];
    }
    if (_found.setsDomain) {
      return [
        _head(t('Hedioum is already on this server', 'هدیوم از قبل روی این سرور هست')),
        Text(
          t(
            'It will get the domain $domain. The tunnel restarts once, which takes a few seconds. If it does not come back, the server returns to its old settings by itself.',
            'دامنه‌ی $domain به آن اضافه می‌شود. تانل یک بار از نو شروع می‌شود و چند ثانیه طول می‌کشد. اگر برنگردد، سرور خودش به تنظیم قبلی برمی‌گردد.',
          ),
        ),
        _buttons(t, t('Set the domain', 'تنظیم دامنه'), _install),
      ];
    }
    if (_found.token != null && _found.outdated) {
      return [
        _head(t('An older Hedioum is on this server', 'هدیوم قدیمی‌تری روی این سرور هست')),
        if (_found.installed != null) Ltr(child: Text(_found.installed!, style: Typo.mono)),
        Text(
          t(
            'It will be replaced with the version this app knows. The tunnel stops for a moment. If the new one does not start, the server keeps the old one.',
            'با نسخه‌ای که این برنامه می‌شناسد جایگزین می‌شود. تانل چند لحظه قطع می‌شود. اگر نسخه‌ی تازه بالا نیاید، سرور همان قبلی را نگه می‌دارد.',
          ),
        ),
        _buttons(t, t('Update server', 'به‌روزرسانی سرور'), _update),
        if (widget.update == null)
          TextButton(onPressed: _install, child: Text(t('Only add it to this device', 'فقط به این دستگاه اضافه شود'))),
      ];
    }
    if (_found.token != null) {
      return [
        _head(t('Hedioum is already on this server', 'هدیوم از قبل روی این سرور هست')),
        Text(
          t(
            'Nothing on the server will change. Its connection is added to this device.',
            'چیزی روی سرور تغییر نمی‌کند. فقط اتصالش به این دستگاه اضافه می‌شود.',
          ),
        ),
        _buttons(t, t('Add', 'افزودن'), _install),
      ];
    }
    return [
      _head(t('Ready to install', 'آماده‌ی نصب')),
      if (_found.system != null)
        Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: Ltr(child: Text(_found.system!)),
        ),
      Text(
        t(
          'Hedioum will be installed on this server and run there from now on.',
          'هدیوم روی این سرور نصب می‌شود و از این به بعد آنجا اجرا می‌ماند.',
        ),
      ),
      if (_found.movesSsh != null)
        Padding(
          padding: const EdgeInsets.only(top: 10),
          child: Text(
            t(
              'The server\'s own SSH moves to port ${_found.movesSsh}. Logging in on port 22 keeps working. If the new login fails, the server takes the change back by itself.',
              'سرویس SSH سرور به پورت ${_found.movesSsh} می‌رود. ورود از پورت ۲۲ مثل قبل کار می‌کند. اگر ورود دوباره موفق نشود، سرور خودش تغییر را برمی‌گرداند.',
            ),
          ),
        ),
      _buttons(t, t('Install', 'نصب'), _install),
    ];
  }

  /// The steps as a list: done, now, still to come.
  List<Widget> _working(T t) {
    final p = Palette.of(context);
    final steps = widget.restart
        ? T.restartSteps
        : _tunnel
        ? T.tunnelSteps
        : T.steps;
    final now = steps.indexOf(_step).clamp(0, steps.length - 1);
    return [
      const SizedBox(height: Sp.xl),
      Text(t.stepOf(now + 1, steps.length), style: Typo.caption.copyWith(color: p.text2)),
      const SizedBox(height: Sp.s),
      Card(
        child: Column(
          children: [
            for (final (i, step) in steps.indexed)
              ListTile(
                leading: i < now
                    ? Icon(Icons.check_circle, color: p.success)
                    : i == now
                    ? const SizedBox.square(dimension: Sizes.icon, child: Padding(padding: EdgeInsets.all(2), child: CircularProgressIndicator(strokeWidth: 2.5)))
                    : Icon(Icons.radio_button_unchecked, color: p.outline),
                title: Text(t.step(step), style: Typo.body.copyWith(color: i <= now ? p.text : p.text2)),
              ),
          ],
        ),
      ),
      Note(t('This can take a few minutes. Keep this page open.', 'ممکن است چند دقیقه طول بکشد. این صفحه را باز نگه دارید.')),
    ];
  }

  List<Widget> _done(T t) => [
    const SizedBox(height: Sp.xl),
    Icon(Icons.check_circle, color: Palette.of(context).success, size: 64),
    const SizedBox(height: Sp.m),
    Text(
      widget.restart
          ? t('Your server restarted', 'سرور شما ری‌استارت شد')
          : _updated
          ? t('Your server is up to date', 'سرور شما به‌روز شد')
          : t('Your server is ready', 'سرور شما آماده است'),
      textAlign: TextAlign.center,
      style: Theme.of(context).textTheme.titleLarge,
    ),
    const SizedBox(height: 12),
    if (_found.cert == 'ready')
      Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          Icon(Icons.lock, size: Sizes.mark, color: Palette.of(context).success),
          const SizedBox(width: 6),
          Text(t('The domain has a valid certificate', 'دامنه گواهی معتبر گرفت')),
        ],
      )
    else if (_found.cert == 'pending')
      Note(
        t(
          'The certificate has not arrived yet. The tunnel works without it and the server keeps trying. If ports 80 and 443 are closed in your provider\'s firewall, open them.',
          'گواهی هنوز نرسیده است. تانل بدون آن هم کار می‌کند و سرور خودش دوباره تلاش می‌کند. اگر پورت ۸۰ و ۴۴۳ در فایروال فروشنده بسته است، بازشان کنید.',
        ),
      ),
    if (_found.closed.isNotEmpty)
      Note(
        t(
          'It works, but these ports did not answer. Opening them in your provider\'s firewall makes the tunnel harder to block: ${_found.closed.join(', ')}',
          'کار می‌کند، ولی این پورت‌ها جواب ندادند. اگر در فایروال فروشنده بازشان کنید، بستن تانل سخت‌تر می‌شود: ${_found.closed.join('، ')}',
        ),
      ),
    const SizedBox(height: 16),
    FilledButton(
      onPressed: () {
        Navigator.of(context).popUntil((r) => r.isFirst);
        if (!model.isOn) model.toggle();
      },
      child: Text(t('Connect', 'اتصال')),
    ),
  ];
}
