import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../common.dart';
import '../model.dart';
import '../text.dart';

/// Turns a fresh server into a Hedioum server over SSH.
class ServerPage extends StatefulWidget {
  const ServerPage(this.model, {super.key});
  final Model model;

  @override
  State<ServerPage> createState() => _ServerPageState();
}

enum _Stage { form, working, hostKey, confirm, done }

class _ServerPageState extends State<ServerPage> {
  final _host = TextEditingController(), _port = TextEditingController(text: '22');
  final _user = TextEditingController(text: 'root'), _password = TextEditingController();
  final _key = TextEditingController(), _domain = TextEditingController();
  bool _useKey = false, _hasDomain = false, _badFile = false;

  _Stage _stage = _Stage.form;
  String _step = 'connect', _hostKey = '';
  SetupEvent _found = SetupEvent({});
  SetupEvent? _failure;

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
    final saved = await model.ask({'cmd': 'add', 'name': _host.text.trim(), 'token': r.token});
    if (!mounted) return;
    if (saved['ok'] != true) return _fail(SetupEvent.failed('internal', model.message));
    _password.clear();
    _key.clear();
    _found = r;
    _to(_Stage.done);
  }

  @override
  Widget build(BuildContext context) => PopScope(
    canPop: _stage != _Stage.working,
    child: Sheet(
      model: model,
      title: (t) => t('Set up a server', 'ساخت سرور'),
      children: (context, t) => switch (_stage) {
        _Stage.form => _form(t),
        _Stage.working => [
          const SizedBox(height: 60),
          const Center(child: CircularProgressIndicator()),
          const SizedBox(height: 24),
          Text(t.step(_step), textAlign: TextAlign.center),
          Note(
            t('This can take a few minutes. Keep this page open.', 'ممکن است چند دقیقه طول بکشد. این صفحه را باز نگه دارید.'),
            align: TextAlign.center,
          ),
        ],
        _Stage.hostKey => [
          _head(t('Is this your server?', 'این سرور شماست؟')),
          Text(
            t(
              'This is the server\'s key. If your provider shows one, compare them. Your password is sent only after you continue.',
              'این کلید سرور است. اگر فروشنده کلید را نشان می‌دهد مقایسه کنید. رمز شما فقط بعد از زدن ادامه فرستاده می‌شود.',
            ),
          ),
          const SizedBox(height: 12),
          Ltr(
            child: SelectableText(_hostKey, style: const TextStyle(fontFamily: 'monospace')),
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

  Widget _buttons(T t, String go, VoidCallback action) => Padding(
    padding: const EdgeInsets.only(top: 20),
    child: Row(
      children: [
        Expanded(
          child: OutlinedButton(onPressed: () => _to(_Stage.form), child: Text(t('Cancel', 'انصراف'))),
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

  List<Widget> _form(T t) => [
    Text(
      t(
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
        style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
        decoration: InputDecoration(labelText: t('Private key', 'کلید خصوصی')),
      ),
      Align(
        alignment: AlignmentDirectional.centerStart,
        child: TextButton.icon(icon: const Icon(Icons.folder_open), label: Text(t('Choose a file', 'انتخاب فایل')), onPressed: _file),
      ),
      if (_badFile) Notice(t('This file is not a private key.', 'این فایل کلید خصوصی نیست.')),
      _field(_password, t('Key passphrase, if it has one', 'رمز کلید، اگر دارد'), secret: true),
    ] else
      _field(_password, t('Password', 'رمز'), secret: true),
    SwitchListTile(
      contentPadding: EdgeInsets.zero,
      title: Text(t('I have a domain for this server', 'برای این سرور دامنه دارم')),
      value: _hasDomain,
      onChanged: (v) => setState(() => _hasDomain = v),
    ),
    if (_hasDomain) _field(_domain, t('Domain', 'دامنه'), type: TextInputType.url, hint: 'panel.example.com'),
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
    if (_failure != null) Notice(t.setupProblem(_failure!)),
    const SizedBox(height: 12),
    FilledButton(onPressed: _ready ? _check : null, child: Text(t('Continue', 'ادامه'))),
  ];

  List<Widget> _confirm(T t) {
    final domain = _domain.text.trim();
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

  List<Widget> _done(T t) => [
    const SizedBox(height: 20),
    const Icon(Icons.check_circle, color: good, size: 64),
    const SizedBox(height: 12),
    Text(t('Your server is ready', 'سرور شما آماده است'), textAlign: TextAlign.center, style: Theme.of(context).textTheme.titleLarge),
    const SizedBox(height: 12),
    if (_found.cert == 'ready')
      Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          const Icon(Icons.lock, size: 16, color: good),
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
