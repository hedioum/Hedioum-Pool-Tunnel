import 'package:flutter/material.dart';

import '../common.dart';
import '../model.dart';
import '../text.dart';
import '../tokens.dart';

/// Hands a server to another device.
class SharePage extends StatefulWidget {
  const SharePage(this.model, this.server, {super.key, this.user});
  final Model model;
  final Server server;
  final String? user; // the token of this user of the server, not a new one

  @override
  State<SharePage> createState() => _SharePageState();
}

class _SharePageState extends State<SharePage> {
  bool _locked = true, _own = false;
  String _text = '', _code = '', _qr = '', _copied = '', _shared = '';

  Model get model => widget.model;

  @override
  void initState() {
    super.initState();
    Android.window(secret: true); // no screenshots, no preview in the list of recent apps
    WidgetsBinding.instance.addPostFrameCallback((_) => _load());
  }

  @override
  void dispose() {
    Android.window();
    super.dispose();
  }

  Future<void> _load() async {
    final want = _locked, own = _own;
    setState(() => _text = _code = _qr = _copied = _shared = '');
    final r = await model.ask({
      'cmd': 'share',
      'id': widget.server.id,
      if (!want) 'plain': true,
      if (widget.user != null) 'user': widget.user else if (own) 'owner': true,
    });
    final text = r['share'] as String? ?? '';
    final qr = text.isEmpty ? '' : await Android.call<String>('qr', text) ?? '';
    if (!mounted || want != _locked || own != _own) return;
    setState(() {
      _text = text;
      _code = r['passcode'] ?? '';
      _qr = qr;
      _shared = r['shared'] as String? ?? '';
    });
  }

  Widget _copy(T t, String title, String value) => OutlinedButton.icon(
    icon: Icon(_copied == value ? Icons.check : Icons.copy),
    label: Text(_copied == value ? t('Copied', 'کپی شد') : title),
    onPressed: () {
      Android.copy(value);
      setState(() => _copied = value);
    },
  );

  @override
  Widget build(BuildContext context) => Sheet(
    model: model,
    title: (t) => widget.user != null
        ? t('Token of ${widget.user}', 'توکن ${widget.user}')
        : t('Share ${widget.server.name}', 'اشتراک ${widget.server.name}'),
    children: (context, t) => [
      if (widget.user == null) ...[
        SegmentedButton<bool>(
          showSelectedIcon: false,
          segments: [
            ButtonSegment(value: false, label: Text(t('A new user', 'کاربر جدید'))),
            ButtonSegment(value: true, label: Text(t('My own token', 'توکن خودم'))),
          ],
          selected: {_own},
          onSelectionChanged: model.busy
              ? null
              : (v) {
                  _own = v.first;
                  _load();
                },
        ),
        const SizedBox(height: Sp.m),
        if (_own)
          Notice(
            t(
              'Full access, like you: whoever adds it connects without limits and can see and change your users. Give it only to someone who manages the server with you.',
              'دسترسی کامل، مثل خودتان: هر کس اضافه‌اش کند بدون محدودیت وصل می‌شود و کاربرهای شما را می‌بیند و تغییر می‌دهد. فقط به کسی بدهید که با شما سرور را مدیریت می‌کند.',
            ),
          ),
        const SizedBox(height: Sp.s),
      ],
      Text(
        t(
          'On the other device choose “I have a Hedioum server”, then scan this code or paste the text.',
          'در دستگاه دیگر «سرور هدیوم دارم» را بزنید و این کد را اسکن کنید یا متن را بچسبانید.',
        ),
      ),
      const SizedBox(height: 16),
      if (_text.isNotEmpty) ...[
        if (_qr.isNotEmpty)
          Center(
            child: Container(
              width: 264,
              height: 264,
              padding: const EdgeInsets.all(14),
              decoration: BoxDecoration(color: Colors.white, borderRadius: BorderRadius.circular(Radii.card)),
              child: Semantics(
                label: t('QR code', 'کد QR'),
                child: CustomPaint(painter: _QR(_qr)),
              ),
            ),
          ),
        const SizedBox(height: 16),
        _copy(t, t('Copy the text', 'کپی متن'), _text),
        if (_code.isNotEmpty) ...[
          const SizedBox(height: 20),
          Ltr(
            child: Text(
              _code,
              textAlign: TextAlign.center,
              style: Typo.mono.copyWith(fontSize: 24, fontWeight: FontWeight.w600),
            ),
          ),
          const SizedBox(height: 8),
          _copy(t, t('Copy the code', 'کپی کد'), _code),
          const SizedBox(height: 8),
          Note(
            t(
              'The text opens only with this code. Send the code another way, for example by phone.',
              'متن فقط با این کد باز می‌شود. کد را از راه دیگری بفرستید، مثلاً تلفنی.',
            ),
          ),
        ],
      ] else if (model.message == null)
        const SizedBox(height: 264, child: Center(child: CircularProgressIndicator())),
      SwitchListTile(
        contentPadding: EdgeInsets.zero,
        title: Text(t('Lock with a code', 'قفل با کد')),
        value: _locked,
        onChanged: model.busy
            ? null
            : (v) {
                _locked = v;
                _load();
              },
      ),
      if (!_locked) Notice(t('Anyone who sees this text can use your server.', 'هر کس این متن را ببیند می‌تواند از سرور شما استفاده کند.')),
      if (model.message != null) Notice(model.message!, kind: NoticeKind.error),
      if (_shared.isNotEmpty)
        Note(
          t(
            'This is the user $_shared. Limit it, turn it off or remove it under Users of this server.',
            'این کاربر $_shared است. در «کاربران این سرور» می‌توانید محدودش کنید، غیرفعالش کنید یا حذفش کنید.',
          ),
        )
      else if (_text.isNotEmpty)
        Note(
          t(
            'Whoever adds this server keeps access until you change the server\'s token.',
            'هر کس این سرور را اضافه کند، تا وقتی توکن سرور را عوض نکنید دسترسی دارد.',
          ),
        ),
    ],
  );
}

/// Draws rows of 0 and 1 as whole-pixel modules.
class _QR extends CustomPainter {
  _QR(String text) : rows = text.split('\n');
  final List<String> rows;

  @override
  void paint(Canvas canvas, Size size) {
    final m = size.width / rows.length;
    final ink = Paint()
      ..color = Colors.black
      ..isAntiAlias = false;
    for (var y = 0; y < rows.length; y++) {
      for (var x = 0; x < rows[y].length; x++) {
        if (rows[y][x] == '1') canvas.drawRect(Rect.fromLTWH(x * m, y * m, m, m), ink);
      }
    }
  }

  @override
  bool shouldRepaint(_QR old) => old.rows.length != rows.length || old.rows.join() != rows.join();
}
