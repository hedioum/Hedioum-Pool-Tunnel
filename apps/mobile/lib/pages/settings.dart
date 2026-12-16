import 'package:flutter/material.dart';

import '../common.dart';
import '../desktop.dart';
import '../model.dart';
import '../text.dart';
import '../tokens.dart';
import 'apps.dart';
import 'speed.dart';

class SettingsPage extends StatefulWidget {
  const SettingsPage(this.model, {super.key});
  final Model model;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  late final _direct = TextEditingController(text: _saved);
  bool _reportSaved = false;
  bool _autostart = false;

  Model get model => widget.model;
  Status get s => model.status;
  String get _saved => s.direct.join('\n');

  @override
  void initState() {
    super.initState();
    model.message = null;
    _direct.addListener(() => setState(() {}));
    if (Desktop.on) {
      Desktop.autostart().then((on) {
        if (mounted && on != _autostart) setState(() => _autostart = on);
      });
    }
  }

  @override
  void dispose() {
    _direct.dispose();
    super.dispose();
  }

  Widget _switch(String title, String? note, bool value, String key) => SwitchListTile(
    title: Text(title),
    subtitle: note == null ? null : Text(note),
    value: value,
    onChanged: model.busy ? null : (v) => model.change({key: v}),
  );

  Widget _link(String title, String? note, VoidCallback go, {Widget? leading}) => ListTile(
    leading: leading,
    title: Text(title),
    subtitle: note == null ? null : Text(note),
    trailing: const Icon(Icons.chevron_right),
    onTap: go,
  );

  Future<void> _remove(T t, Server srv) async {
    final p = Palette.of(context);
    final yes = await showDialog<bool>(
      context: context,
      builder: (d) => AlertDialog(
        title: Text(t('Delete ${srv.name}?', '${srv.name} حذف شود؟')),
        content: Text(t('To use it again you need its token.', 'برای استفاده‌ی دوباره، توکن آن لازم است.')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(d, false), child: Text(t('Cancel', 'انصراف'))),
          TextButton(
            onPressed: () => Navigator.pop(d, true),
            child: Text(t('Delete', 'حذف'), style: TextStyle(color: p.error)),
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
    children: (context, t) {
      final p = Palette.of(context);
      final u = s.update;
      return [
        Padding(
          padding: const EdgeInsets.only(top: Sp.s),
          child: SizedBox(
            width: double.infinity,
            child: Wrap(
              alignment: WrapAlignment.spaceBetween,
              crossAxisAlignment: WrapCrossAlignment.center,
              spacing: Sp.l,
              runSpacing: Sp.s,
              children: [
                Text(t('Language', 'زبان'), style: Typo.body.copyWith(color: p.text)),
                LanguageSwitch(model),
              ],
            ),
          ),
        ),
        if (model.message != null) Notice(model.message!, kind: NoticeKind.error, onDismiss: model.clearMessage),
        Group(
          title: t('Protection', 'محافظت'),
          children: [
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
          ],
        ),
        Group(
          title: t('Routing', 'مسیر'),
          children: [
            _switch(
              t('Iranian sites without the tunnel', 'سایت‌های ایرانی بدون تانل'),
              t('Those sites will see your real address.', 'این سایت‌ها آی‌پی واقعی شما را می‌بینند.'),
              s.bypassIran,
              'bypass_iran',
            ),
            if (!Desktop.on)
              _link(t('Apps', 'برنامه‌ها'), switch (s.appsMode) {
                'only' => t('Only ${s.apps.length} use the tunnel', 'فقط ${t.n(s.apps.length)} برنامه از تانل می‌روند'),
                'except' => t('All except ${s.apps.length} use the tunnel', 'همه به جز ${t.n(s.apps.length)} برنامه از تانل می‌روند'),
                _ => t('All apps use the tunnel', 'همه‌ی برنامه‌ها از تانل می‌روند'),
              }, () => goTo(context, AppsPage(model))),
            Padding(
              padding: const EdgeInsets.all(Sp.l),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Text(t('Always without the tunnel', 'همیشه بدون تانل'), style: Typo.body.copyWith(color: p.text)),
                  Note(t('A domain or address per line', 'هر خط یک دامنه یا آی‌پی')),
                  TextField(
                    textDirection: TextDirection.ltr,
                    controller: _direct,
                    minLines: 2,
                    maxLines: 5,
                    autocorrect: false,
                    enableSuggestions: false,
                    style: Typo.mono,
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
                ],
              ),
            ),
            _switch(t('Block QUIC (try it if video is slow)', 'بستن QUIC (اگر ویدیو کند است)'), null, s.blockQuic, 'block_quic'),
          ],
        ),
        Group(title: t('Speed', 'سرعت'), children: [SpeedSection(model, t)]),
        Group(
          title: t('Servers', 'سرورها'),
          children: [
            for (final srv in s.servers)
              ListTile(
                leading: Icon(Icons.dns_outlined, color: srv.id == s.active?.id ? p.primary : p.text2),
                title: Text(srv.name, maxLines: 1, overflow: TextOverflow.ellipsis),
                subtitle: Ltr(
                  child: Text(srv.domain ?? srv.address, maxLines: 1, overflow: TextOverflow.ellipsis),
                ),
                trailing: IconButton(
                  icon: Icon(Icons.delete_outline, color: p.error),
                  tooltip: t('Delete ${srv.name}', 'حذف ${srv.name}'),
                  onPressed: model.busy ? null : () => _remove(t, srv),
                ),
              ),
          ],
        ),
        Group(
          title: t('App', 'برنامه'),
          children: [
            ListTile(
              title: Text('Hedioum ${s.version}'),
              subtitle: u == null || !u.enabled
                  ? null
                  : Text(
                      t.updateProblem(u.code, u.error) ??
                          (u.available
                              ? t.updateReady(u.version)
                              : u.state == 'checking'
                              ? t('Checking…', 'در حال بررسی…')
                              : t('This is the newest version', 'این تازه‌ترین نسخه است')),
                    ),
              trailing: u == null || !u.enabled
                  ? null
                  : u.available
                  ? TextButton(
                      onPressed: model.busy || const {'downloading', 'installing'}.contains(u.state) ? null : () => model.installUpdate(),
                      child: Text(t('Update', 'به‌روزرسانی')),
                    )
                  : TextButton(
                      onPressed: model.busy || u.state == 'checking' ? null : model.checkUpdate,
                      child: Text(t('Check for updates', 'بررسی به‌روزرسانی')),
                    ),
              onLongPress: () => showLicensePage(context: context, applicationName: 'Hedioum', applicationVersion: s.version),
            ),
            if (u != null && u.enabled) ...[
              ListTile(
                title: Text(t('Check for updates', 'بررسی به‌روزرسانی')),
                subtitle: Text(
                  t('Asks only which version is newest. Through the tunnel when connected.', 'فقط می‌پرسد تازه‌ترین نسخه کدام است. وقتی وصل است، از داخل تانل.'),
                ),
                trailing: DropdownButton<String>(
                  value: s.updateCheck == '' ? 'daily' : s.updateCheck,
                  underline: const SizedBox(),
                  items: [for (final v in const ['daily', 'weekly', 'never']) DropdownMenuItem(value: v, child: Text(t.checkEvery(v)))],
                  onChanged: model.busy ? null : (v) => model.change({'update_check': v}),
                ),
              ),
              if (Desktop.on)
                _switch(
                  t('Update automatically', 'به‌روزرسانی خودکار'),
                  t('Only while the tunnel is idle. Only versions signed by Hedioum.', 'فقط وقتی تانل بیکار است. فقط نسخه‌هایی که هدیوم امضا کرده است.'),
                  s.updateAuto,
                  'update_auto',
                ),
            ],
            if (Desktop.on) ...[
              if (model.trayShown)
                SwitchListTile(
                  title: Text(t('Keep running in the tray', 'در کنار ساعت بماند')),
                  subtitle: Text(
                    t('Closing the window leaves the icon by the clock. The tunnel does not change.', 'بستن پنجره، نماد را کنار ساعت نگه می‌دارد. تانل تغییری نمی‌کند.'),
                  ),
                  value: model.prefs.keepInTray,
                  onChanged: (v) => model.remember((p) => p.keepInTray = v),
                ),
              SwitchListTile(
                title: Text(t('Open at login', 'باز شدن با ورود به سیستم')),
                subtitle: model.trayShown ? Text(t('Only the icon by the clock, without the window.', 'فقط نماد کنار ساعت، بدون پنجره.')) : null,
                value: _autostart,
                onChanged: (v) async {
                  if (await Desktop.setAutostart(v) && mounted) setState(() => _autostart = v);
                },
              ),
            ],
            ListTile(
              leading: Icon(_reportSaved ? Icons.check : Icons.description_outlined),
              title: Text(_reportSaved ? t('Saved', 'ذخیره شد') : t('Save report', 'ذخیره‌ی گزارش')),
              subtitle: Text(t('For support. It contains no token or password.', 'برای پشتیبانی. توکن و رمز داخلش نیست.')),
              onTap: () async {
                final ok = await model.saveReport();
                if (mounted) setState(() => _reportSaved = ok);
              },
            ),
            _link(
              t('Licenses', 'مجوزها'),
              null,
              () => showLicensePage(context: context, applicationName: 'Hedioum', applicationVersion: s.version),
            ),
          ],
        ),
      ];
    },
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

  Widget _state(T t, String name, bool on) {
    final p = Palette.of(context);
    return ListTile(
      leading: Icon(on ? Icons.check_circle : Icons.cancel, color: on ? p.success : p.error),
      title: Text(name),
      trailing: Text(on ? t('On', 'روشن') : t('Off', 'خاموش'), style: Typo.label.copyWith(color: on ? p.success : p.error)),
    );
  }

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
      const SizedBox(height: Sp.l),
      Text(t('1. Open the VPN settings below.', '۱. تنظیمات VPN را از دکمه‌ی پایین باز کنید.')),
      const SizedBox(height: Sp.s),
      Text(t('2. Tap the gear next to Hedioum.', '۲. روی چرخ‌دنده‌ی کنار Hedioum بزنید.')),
      const SizedBox(height: Sp.s),
      Text(t('3. Turn on both switches:', '۳. این دو کلید را روشن کنید:')),
      const SizedBox(height: Sp.s),
      Card(
        child: Column(
          children: [
            _state(t, t('Always-on VPN', 'VPN همیشه روشن'), widget.model.phone.alwaysOn),
            const Divider(indent: Sp.l, endIndent: Sp.l),
            _state(t, t('Block connections without VPN', 'مسدود کردن اتصال بدون VPN'), widget.model.phone.lockdown),
          ],
        ),
      ),
      Notice(
        t(
          'With the second switch on, the phone has no internet while Hedioum is off, and apps you took out of the tunnel stay offline.',
          'با روشن بودن کلید دوم، وقتی هدیوم خاموش است گوشی اینترنت ندارد و برنامه‌هایی که از تانل بیرون گذاشته‌اید هم قطع می‌مانند.',
        ),
        kind: NoticeKind.info,
      ),
      const SizedBox(height: Sp.l),
      FilledButton(onPressed: () => Android.call('vpn_settings'), child: Text(t('Open VPN settings', 'باز کردن تنظیمات VPN'))),
    ],
  );
}
