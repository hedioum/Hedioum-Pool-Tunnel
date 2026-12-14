import 'package:flutter/material.dart';

import '../common.dart';
import '../desktop.dart';
import '../model.dart';
import '../text.dart';
import 'apps.dart';

class SettingsPage extends StatefulWidget {
  const SettingsPage(this.model, {super.key});
  final Model model;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  late final _direct = TextEditingController(text: _saved);
  bool _reportSaved = false;

  Model get model => widget.model;
  Status get s => model.status;
  String get _saved => s.direct.join('\n');

  @override
  void initState() {
    super.initState();
    model.message = null;
    _direct.addListener(() => setState(() {}));
  }

  @override
  void dispose() {
    _direct.dispose();
    super.dispose();
  }

  Widget _switch(String title, String? note, bool value, String key) => SwitchListTile(
    contentPadding: EdgeInsets.zero,
    title: Text(title),
    subtitle: note == null ? null : Text(note),
    value: value,
    onChanged: model.busy ? null : (v) => model.change({key: v}),
  );

  Widget _link(String title, String? note, VoidCallback go) => ListTile(
    contentPadding: EdgeInsets.zero,
    title: Text(title),
    subtitle: note == null ? null : Text(note),
    trailing: const Icon(Icons.chevron_right),
    onTap: go,
  );

  Future<void> _remove(T t, Server srv) async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (d) => AlertDialog(
        title: Text(t('Delete ${srv.name}?', '${srv.name} حذف شود؟')),
        content: Text(t('To use it again you need its token.', 'برای استفاده‌ی دوباره، توکن آن لازم است.')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(d, false), child: Text(t('Cancel', 'انصراف'))),
          TextButton(
            onPressed: () => Navigator.pop(d, true),
            child: Text(t('Delete', 'حذف'), style: const TextStyle(color: bad)),
          ),
        ],
      ),
    );
    if (yes == true) await model.send({'cmd': 'remove', 'id': srv.id});
  }

  @override
  Widget build(BuildContext context) => Sheet(
    model: model,
    title: (t) => t('Settings', 'تنظیمات'),
    children: (context, t) => [
      _switch(
        t('Block the internet if the tunnel drops', 'اگر تانل قطع شد، اینترنت را ببند'),
        t(
          'Until you turn Hedioum off, only the exceptions below leave with your real address.',
          'تا وقتی هدیوم را خاموش نکنید، فقط استثناهای پایین با آی‌پی واقعی شما بیرون می‌روند.',
        ),
        s.killSwitch,
        'kill_switch',
      ),
      if (!Desktop.on)
        _link(
          t('Full protection by Android', 'محافظت کامل با خود اندروید'),
          model.phone.lockdown
              ? t('On', 'روشن')
              : t('Also covers restarts and crashes', 'بعد از روشن شدن گوشی و بسته شدن برنامه هم برقرار می‌ماند'),
          () => goTo(context, ProtectionPage(model)),
        ),
      const Divider(),
      _switch(
        t('Iranian sites without the tunnel', 'سایت‌های ایرانی بدون تانل'),
        t('Those sites will see your real address.', 'این سایت‌ها آی‌پی واقعی شما را می‌بینند.'),
        s.bypassIran,
        'bypass_iran',
      ),
      if (!Desktop.on)
        _link(t('Apps', 'برنامه‌ها'), switch (s.appsMode) {
          'only' => t('Only ${s.apps.length} use the tunnel', 'فقط ${s.apps.length} برنامه از تانل می‌روند'),
          'except' => t('All except ${s.apps.length} use the tunnel', 'همه به جز ${s.apps.length} برنامه از تانل می‌روند'),
          _ => t('All apps use the tunnel', 'همه‌ی برنامه‌ها از تانل می‌روند'),
        }, () => goTo(context, AppsPage(model))),
      const SizedBox(height: 8),
      Text(t('Always without the tunnel', 'همیشه بدون تانل'), style: Theme.of(context).textTheme.bodyLarge),
      Note(t('A domain or address per line', 'هر خط یک دامنه یا آی‌پی')),
      TextField(
        textDirection: TextDirection.ltr,
        controller: _direct,
        minLines: 2,
        maxLines: 5,
        autocorrect: false,
        enableSuggestions: false,
        style: const TextStyle(fontFamily: 'monospace', fontSize: 14),
      ),
      if (_direct.text != _saved)
        Align(
          alignment: AlignmentDirectional.centerEnd,
          child: TextButton(
            onPressed: model.busy
                ? null
                : () async {
                    final lines = _direct.text.split('\n').map((l) => l.trim()).where((l) => l.isNotEmpty).toList();
                    if (await model.change({'direct': lines}) && mounted) _direct.text = _saved;
                  },
            child: Text(t('Save', 'ذخیره')),
          ),
        ),
      const Divider(),
      _switch(t('Block QUIC (try it if video is slow)', 'بستن QUIC (اگر ویدیو کند است)'), null, s.blockQuic, 'block_quic'),
      ListTile(
        contentPadding: EdgeInsets.zero,
        title: Text(t('Most connections', 'سقف اتصال‌ها')),
        subtitle: Text(
          t(
            'Used only under load. Fewer draws less attention, more is faster on weak lines.',
            'فقط زیر بار زیاد می‌شود. کمتر، کم‌جلب‌توجه‌تر است و بیشتر، روی خط ضعیف سریع‌تر.',
          ),
        ),
        trailing: DropdownButton<int>(
          value: s.maxPipes,
          underline: const SizedBox(),
          items: [
            for (final n in ({6, 12, 20, 25, s.maxPipes}.toList()..sort())) DropdownMenuItem(value: n, child: Text('$n')),
          ],
          onChanged: model.busy ? null : (n) => model.change({'max_pipes': n}),
        ),
      ),
      if (model.message != null) Notice(model.message!),
      const Divider(),
      for (final srv in s.servers)
        ListTile(
          contentPadding: EdgeInsets.zero,
          title: Text(srv.name, maxLines: 1, overflow: TextOverflow.ellipsis),
          subtitle: srv.domain == null ? null : Text(srv.domain!, maxLines: 1, overflow: TextOverflow.ellipsis),
          trailing: IconButton(
            icon: const Icon(Icons.delete_outline),
            tooltip: t('Delete server', 'حذف سرور'),
            onPressed: model.busy ? null : () => _remove(t, srv),
          ),
        ),
      if (s.servers.isNotEmpty) const Divider(),
      const SizedBox(height: 8),
      SegmentedButton<String>(
        segments: const [
          ButtonSegment(value: 'fa', label: Text('فارسی')),
          ButtonSegment(value: 'en', label: Text('English')),
        ],
        selected: {model.lang},
        onSelectionChanged: (l) => model.setLanguage(l.first),
      ),
      const SizedBox(height: 14),
      OutlinedButton.icon(
        icon: Icon(_reportSaved ? Icons.check : Icons.description_outlined),
        label: Text(_reportSaved ? t('Saved', 'ذخیره شد') : t('Save report', 'ذخیره‌ی گزارش')),
        onPressed: () async {
          final ok = await model.saveReport();
          if (mounted) setState(() => _reportSaved = ok);
        },
      ),
      Note(t('For support. It contains no token or password.', 'برای پشتیبانی. توکن و رمز داخلش نیست.')),
      TextButton(
        onPressed: () => showLicensePage(context: context, applicationName: 'Hedioum', applicationVersion: s.version),
        child: Text('Hedioum ${s.version}'),
      ),
    ],
  );
}

/// Android's own lock, which only the user can turn on.
class ProtectionPage extends StatefulWidget {
  const ProtectionPage(this.model, {super.key});
  final Model model;

  @override
  State<ProtectionPage> createState() => _ProtectionPageState();
}

class _ProtectionPageState extends State<ProtectionPage> {
  late final AppLifecycleListener _life;

  @override
  void initState() {
    super.initState();
    _life = AppLifecycleListener(onResume: widget.model.refreshPhone); // back from Android's settings
  }

  @override
  void dispose() {
    _life.dispose();
    super.dispose();
  }

  Widget _state(String name, bool on) => ListTile(
    contentPadding: EdgeInsets.zero,
    leading: Icon(on ? Icons.check_circle : Icons.radio_button_unchecked, color: on ? good : null),
    title: Text(name),
  );

  @override
  Widget build(BuildContext context) => Sheet(
    model: widget.model,
    title: (t) => t('Full protection', 'محافظت کامل'),
    children: (context, t) => [
      Text(
        t(
          'Hedioum blocks the internet itself when the tunnel drops. But if the phone restarts or Android closes the app, only Android can keep the block.',
          'هدیوم خودش موقع قطع شدن تانل اینترنت را می‌بندد. ولی اگر گوشی از نو روشن شود یا اندروید برنامه را ببندد، فقط خود اندروید می‌تواند اینترنت را بسته نگه دارد.',
        ),
      ),
      const SizedBox(height: 16),
      Text(t('1. Open the VPN settings below.', '۱. تنظیمات VPN را از دکمه‌ی پایین باز کنید.')),
      const SizedBox(height: 8),
      Text(t('2. Tap the gear next to Hedioum.', '۲. روی چرخ‌دنده‌ی کنار Hedioum بزنید.')),
      const SizedBox(height: 8),
      Text(t('3. Turn on both switches:', '۳. این دو کلید را روشن کنید:')),
      _state(t('Always-on VPN', 'VPN همیشه روشن'), widget.model.phone.alwaysOn),
      _state(t('Block connections without VPN', 'مسدود کردن اتصال بدون VPN'), widget.model.phone.lockdown),
      Notice(
        t(
          'With the second switch on, the phone has no internet while Hedioum is off, and apps you took out of the tunnel stay offline.',
          'با روشن بودن کلید دوم، وقتی هدیوم خاموش است گوشی اینترنت ندارد و برنامه‌هایی که از تانل بیرون گذاشته‌اید هم قطع می‌مانند.',
        ),
      ),
      const SizedBox(height: 16),
      FilledButton(onPressed: () => Android.call('vpn_settings'), child: Text(t('Open VPN settings', 'باز کردن تنظیمات VPN'))),
    ],
  );
}
