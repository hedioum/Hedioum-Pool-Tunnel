import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../common.dart';
import '../desktop.dart';
import '../model.dart';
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
    for (final c in [_token, _host, _code]) {
      c.addListener(() => setState(() {}));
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

  Future<void> _save() async {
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
      if (_noQR) Notice(t('No QR code was found in this picture.', 'در این عکس کد QR پیدا نشد.')),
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
        style: const TextStyle(fontFamily: 'monospace', fontSize: 13),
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
          style: const TextStyle(fontFamily: 'monospace'),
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
      if (model.message != null) Notice(model.message!),
      if (model.busy) const Padding(padding: EdgeInsets.all(8), child: LinearProgressIndicator()),
      if (model.busy && _old) Note(t('Looking for the server\'s ports…', 'پیدا کردن پورت‌های سرور…')),
      FilledButton(
        onPressed: model.busy || _text.isEmpty || (_old && _host.text.trim().isEmpty) || (_shared && _code.text.trim().isEmpty)
            ? null
            : _save,
        child: Text(t('Save', 'ذخیره')),
      ),
      const SizedBox(height: 8),
      TextButton(
        onPressed: () => Navigator.of(context).pushReplacement(MaterialPageRoute<void>(builder: (_) => ServerPage(model))),
        child: Text(t('No server yet? Set one up', 'هنوز سرور ندارید؟ بسازید')),
      ),
    ],
  );
}
