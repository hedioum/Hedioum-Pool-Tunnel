import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../common.dart';
import '../desktop.dart';
import '../model.dart';
import '../text.dart';
import '../tokens.dart';
import 'server.dart';

class AddPage extends StatefulWidget {
  const AddPage(this.model, {super.key});
  final Model model;

  @override
  State<AddPage> createState() => _AddPageState();
}

class _AddPageState extends State<AddPage> {
  final _name = TextEditingController(), _token = TextEditingController();
  final _host = TextEditingController(), _code = TextEditingController();
  bool _noQR = false;
  String? _missing; // what Save found empty

  Model get model => widget.model;
  String get _text => _token.text.trim();

  // A server shared from another device starts with a version byte; tokens start with "ey".
  bool get _shared => _text.startsWith('A') && _text.length > 60;

  // A key from before v0.9: it does not say where the server is.
  bool get _old => RegExp(r'^[0-9a-fA-F]{32}$').hasMatch(_text);

  @override
  void initState() {
    super.initState();
    model.message = null;
    // Any edit clears what the last Save said: it was about the text before.
    for (final c in [_name, _token, _host, _code]) {
      var last = c.text;
      c.addListener(() {
        if (c.text == last) return; // the cursor moved
        last = c.text;
        setState(() => _missing = null);
        if (model.message != null) model.clearMessage();
      });
    }
  }

  @override
  void dispose() {
    for (final c in [_name, _token, _host, _code]) {
      c.dispose();
    }
    super.dispose();
  }

  void _take(String? text) {
    if (text == null || !mounted) return; // the user went back
    setState(() => _noQR = text.isEmpty);
    if (text.isNotEmpty) _token.text = text.trim();
  }

  Future<void> _read(String how, [String? prompt]) async {
    try {
      _take(await Android.call<String>(how, prompt));
    } on PlatformException {
      _take(''); // not a picture after all
    }
  }

  Future<void> _save(T t) async {
    final missing = _text.isEmpty
        ? t('Paste the token or the shared text first.', 'اول توکن یا متن اشتراکی را بچسبانید.')
        : _shared && _code.text.trim().isEmpty
        ? t('Enter the code that came with the text.', 'کدی را که همراه متن آمده وارد کنید.')
        : _old && _host.text.trim().isEmpty
        ? t('Enter the server\'s address.', 'آدرس سرور را وارد کنید.')
        : null;
    if (missing != null) {
      setState(() => _missing = missing);
      return;
    }
    final ok = await model.send({
      'cmd': 'add',
      'name': _name.text.trim(),
      'token': _text,
      if (_old) 'host': _host.text.trim(),
      if (_shared) 'code': _code.text.trim(),
    });
    if (ok && mounted) Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) => Sheet(
    model: model,
    title: (t) => t('Add server', 'افزودن سرور'),
    bottom: (context, t) => FilledButton(onPressed: model.busy ? null : () => _save(t), child: Text(t('Save', 'ذخیره'))),
    children: (context, t) => [
      Row(
        children: [
          if (!Desktop.on) ...[
            Expanded(
              child: FilledButton.tonalIcon(
                icon: const Icon(Icons.qr_code_scanner),
                label: Text(t('Scan QR', 'اسکن QR')),
                onPressed: () => _read('scan', t('Point the camera at the QR code', 'دوربین را روی کد QR بگیرید')),
              ),
            ),
            const SizedBox(width: 10),
          ],
          Expanded(
            child: OutlinedButton.icon(
              icon: const Icon(Icons.image_outlined),
              label: Text(Desktop.on ? t('QR code from a picture', 'کد QR از روی عکس') : t('From a picture', 'از روی عکس')),
              onPressed: () => _read('picture'),
            ),
          ),
        ],
      ),
      if (_noQR) Notice(t('No QR code was found in this picture.', 'در این عکس کد QR پیدا نشد.'), kind: NoticeKind.error),
      const SizedBox(height: 18),
      Text(t('Or paste the token, or the text shared from another device', 'یا توکن، یا متنی را که از دستگاه دیگر گرفته‌اید بچسبانید')),
      const SizedBox(height: 8),
      TextField(
        textDirection: TextDirection.ltr,
        controller: _token,
        minLines: 4,
        maxLines: 4,
        autocorrect: false,
        enableSuggestions: false,
        style: Typo.mono,
      ),
      Align(
        alignment: AlignmentDirectional.centerStart,
        child: TextButton.icon(
          icon: const Icon(Icons.content_paste),
          label: Text(t('Paste', 'چسباندن')),
          onPressed: () async => _take((await Clipboard.getData(Clipboard.kTextPlain))?.text),
        ),
      ),
      if (_shared) ...[
        TextField(
          textDirection: TextDirection.ltr,
          controller: _code,
          autocorrect: false,
          enableSuggestions: false,
          textCapitalization: TextCapitalization.characters,
          style: Typo.mono,
          decoration: InputDecoration(labelText: t('Code', 'کد')),
        ),
        const SizedBox(height: 12),
      ],
      if (_old) ...[
        Note(t('This is an old token. Enter the server\'s address too.', 'این توکن قدیمی است. آدرس سرور را هم وارد کنید.')),
        TextField(
          textDirection: TextDirection.ltr,
          controller: _host,
          autocorrect: false,
          keyboardType: TextInputType.url,
          decoration: InputDecoration(labelText: t('Server address', 'آدرس سرور')),
        ),
        const SizedBox(height: 12),
      ],
      TextField(
        controller: _name,
        decoration: InputDecoration(labelText: t('Name (optional)', 'نام (اختیاری)')),
      ),
      const SizedBox(height: 12),
      if (_missing != null) Notice(_missing!, kind: NoticeKind.error),
      if (model.message != null) Notice(model.message!, kind: NoticeKind.error),
      if (model.busy) const Padding(padding: EdgeInsets.all(Sp.s), child: LinearProgressIndicator()),
      if (model.busy && _old) Note(t('Looking for the server\'s ports…', 'پیدا کردن پورت‌های سرور…')),
      TextButton(
        onPressed: () => Navigator.of(context).pushReplacement(MaterialPageRoute<void>(builder: (_) => ServerPage(model))),
        child: Text(t('No server yet? Set one up', 'هنوز سرور ندارید؟ بسازید')),
      ),
    ],
  );
}
