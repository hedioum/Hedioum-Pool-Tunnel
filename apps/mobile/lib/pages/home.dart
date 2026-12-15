import 'package:flutter/material.dart';

import '../common.dart';
import '../countries.dart';
import '../desktop.dart';
import '../model.dart';
import '../text.dart';
import 'add.dart';
import 'server.dart';
import 'settings.dart';
import 'share.dart';

class HomePage extends StatelessWidget {
  const HomePage(this.model, {super.key, this.details = false});
  final Model model;
  final bool details;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: model,
    builder: (context, _) {
      final t = T(model.lang);
      final s = model.status;
      return Scaffold(
        appBar: AppBar(
          title: const Text('Hedioum', style: TextStyle(fontWeight: FontWeight.w600)),
          actions: [
            IconButton(
              icon: const Icon(Icons.settings_outlined),
              tooltip: t('Settings', 'تنظیمات'),
              onPressed: model.ready ? () => goTo(context, SettingsPage(model)) : null,
            ),
          ],
        ),
        body: SafeArea(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 520),
              child: !model.ready
                  ? (model.stuck || model.denied ? _Stuck(model, t) : const CircularProgressIndicator())
                  : s.servers.isEmpty
                  ? _Welcome(model, t)
                  : _Connection(model, t, details),
            ),
          ),
        ),
      );
    },
  );
}

/// The service never came up; only its logs can say why.
class _Stuck extends StatelessWidget {
  const _Stuck(this.model, this.t);
  final Model model;
  final T t;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.all(28),
    child: Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (Desktop.on) ...[
          Notice(
            model.denied
                ? t('Hedioum on this computer belongs to another user.', 'هدیوم این کامپیوتر مال یک کاربر دیگر است.')
                : t('The Hedioum service is not running.', 'سرویس هدیوم روشن نیست.'),
          ),
          const SizedBox(height: 12),
          FilledButton(
            onPressed: Desktop.takeOver,
            child: Text(model.denied ? t('Use it as this user', 'استفاده با این کاربر') : t('Start the service', 'روشن کردن سرویس')),
          ),
        ] else
          Notice(
            t(
              'Hedioum could not start. Restart the phone. If that does not help, save a report and send it.',
              'هدیوم بالا نیامد. گوشی را از نو روشن کنید. اگر درست نشد، گزارش را ذخیره کنید و بفرستید.',
            ),
          ),
        const SizedBox(height: 12),
        OutlinedButton(onPressed: model.saveReport, child: Text(t('Save report', 'ذخیره‌ی گزارش'))),
      ],
    ),
  );
}

class _Welcome extends StatelessWidget {
  const _Welcome(this.model, this.t);
  final Model model;
  final T t;

  @override
  Widget build(BuildContext context) => ListView(
    shrinkWrap: true,
    padding: const EdgeInsets.all(28),
    children: [
      Icon(Icons.dns_outlined, size: 64, color: Theme.of(context).colorScheme.primary),
      const SizedBox(height: 20),
      Text(t('Connect to your server', 'اتصال به سرور شما'), textAlign: TextAlign.center, style: Theme.of(context).textTheme.headlineSmall),
      const SizedBox(height: 8),
      Text(t('You need a server outside Iran.', 'به یک سرور خارج از ایران نیاز دارید.'), textAlign: TextAlign.center),
      const SizedBox(height: 32),
      FilledButton(onPressed: () => goTo(context, AddPage(model)), child: Text(t('I have a Hedioum server', 'سرور هدیوم دارم'))),
      const SizedBox(height: 12),
      OutlinedButton(onPressed: () => goTo(context, ServerPage(model)), child: Text(t('Set up a new server', 'سرور جدید بساز'))),
      if (model.message != null) Notice(model.message!),
    ],
  );
}

class _Connection extends StatefulWidget {
  const _Connection(this.model, this.t, this.details);
  final Model model;
  final T t;
  final bool details;

  @override
  State<_Connection> createState() => _ConnectionState();
}

class _ConnectionState extends State<_Connection> {
  late bool _details = widget.details;

  Model get model => widget.model;
  Status get s => model.status;
  T get t => widget.t;

  Color _tint(ColorScheme c) => switch (s.state) {
    'connected' => good,
    'connecting' || 'reconnecting' => warn,
    'error' => bad,
    _ => c.onSurfaceVariant,
  };

  @override
  Widget build(BuildContext context) {
    final c = Theme.of(context).colorScheme;
    final tint = _tint(c);
    final problem = t.problem(s.code, s.error);
    final connected = s.state == 'connected';
    return ListView(
      padding: const EdgeInsets.fromLTRB(20, 12, 20, 24),
      children: [
        const SizedBox(height: 12),
        Center(
          child: Semantics(
            button: true,
            label: model.isOn ? t('Disconnect', 'قطع') : t('Connect', 'اتصال'),
            child: Material(
              color: model.isOn ? tint : c.surfaceContainerHighest,
              shape: const CircleBorder(),
              clipBehavior: Clip.antiAlias,
              child: InkWell(
                onTap: model.busy ? null : model.toggle,
                child: SizedBox.square(
                  dimension: 148,
                  child: Icon(Icons.power_settings_new_rounded, size: 68, color: model.isOn ? Colors.white : tint),
                ),
              ),
            ),
          ),
        ),
        const SizedBox(height: 16),
        Text(
          t.state(s.state),
          textAlign: TextAlign.center,
          style: Theme.of(context).textTheme.titleLarge?.copyWith(fontWeight: FontWeight.w600),
        ),
        const SizedBox(height: 12),
        if (problem != null) Notice(problem),
        if (model.message != null) Notice(model.message!),
        if (s.locked && !connected)
          Notice(
            t(
              'The internet is blocked until the tunnel is back. To go online without it, turn Hedioum off.',
              'اینترنت تا برگشتن تانل بسته است. برای اینترنت بدون تانل، هدیوم را خاموش کنید.',
            ),
          )
        else if (s.state == 'reconnecting' && !s.killSwitch)
          Notice(
            t(
              'Until the tunnel is back, traffic may leave with your real address.',
              'تا برگشتن تانل، ممکن است ترافیک با آی‌پی واقعی شما بیرون برود.',
            ),
          ),
        if (!model.isOn && model.phone.lockdown)
          Notice(
            t(
              'Android blocks the internet while Hedioum is off, because of your “Block connections without VPN” setting.',
              'تا وقتی هدیوم خاموش است، اندروید اینترنت را بسته نگه می‌دارد؛ به خاطر تنظیم «مسدود کردن اتصال بدون VPN» خودتان.',
            ),
          ),
        _server(context),
        if (connected && s.place != null) _place(context, s.place!),
        if (connected) _numbers(context),
        if (connected || s.speed?.running == true) _speed(context, connected),
        if (s.ports.isNotEmpty) _more(context),
        if (connected && !model.phone.batteryFree) _battery(context),
      ],
    );
  }

  Widget _card(Widget child, {VoidCallback? onTap}) => Card(
    elevation: 0,
    color: Theme.of(context).colorScheme.surfaceContainerLow,
    margin: const EdgeInsets.symmetric(vertical: 6),
    clipBehavior: Clip.antiAlias,
    child: InkWell(
      onTap: onTap,
      child: Padding(padding: const EdgeInsets.all(14), child: child),
    ),
  );

  Widget _server(BuildContext context) => _card(
    onTap: model.busy ? null : () => _choose(context),
    Row(
      children: [
        Icon(Icons.dns_outlined, color: Theme.of(context).colorScheme.primary),
        const SizedBox(width: 12),
        Expanded(
          child: Text(s.active?.name ?? '', style: Theme.of(context).textTheme.titleMedium, maxLines: 1, overflow: TextOverflow.ellipsis),
        ),
        IconButton(
          visualDensity: VisualDensity.compact,
          icon: const Icon(Icons.share_outlined),
          tooltip: t('Share this server', 'اشتراک این سرور'),
          onPressed: model.busy || s.active == null ? null : () => goTo(context, SharePage(model, s.active!)),
        ),
        const Icon(Icons.unfold_more),
      ],
    ),
  );

  void _choose(BuildContext context) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    builder: (sheet) => SafeArea(
      child: ListView(
        shrinkWrap: true,
        children: [
          for (final srv in s.servers)
            ListTile(
              leading: Icon(
                srv.id == s.active?.id ? Icons.radio_button_checked : Icons.radio_button_off,
                color: Theme.of(context).colorScheme.primary,
              ),
              title: Text(srv.name, maxLines: 1, overflow: TextOverflow.ellipsis),
              subtitle: srv.domain == null ? null : Text(srv.domain!, maxLines: 1, overflow: TextOverflow.ellipsis),
              onTap: () {
                Navigator.pop(sheet);
                if (srv.id != s.active?.id) model.send({'cmd': 'use', 'id': srv.id});
              },
            ),
          const Divider(),
          ListTile(
            leading: const Icon(Icons.add),
            title: Text(t('Add server', 'افزودن سرور')),
            onTap: () {
              Navigator.pop(sheet);
              goTo(context, AddPage(model));
            },
          ),
        ],
      ),
    ),
  );

  Widget _place(BuildContext context, Place p) => _card(
    Row(
      children: [
        ExcludeSemantics(
          child: Text(p.flag, style: const TextStyle(fontSize: 34, fontFamily: 'sans-serif')),
        ),
        const SizedBox(width: 14),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(countryName(p.country, t.fa), style: Theme.of(context).textTheme.titleMedium),
              if (p.city.isNotEmpty) Text(p.city),
              if (p.network.isNotEmpty)
                Text(p.network, style: Theme.of(context).textTheme.bodySmall, maxLines: 1, overflow: TextOverflow.ellipsis),
            ],
          ),
        ),
      ],
    ),
  );

  Widget _numbers(BuildContext context) => _card(
    Column(
      children: [
        _row(t('Exit address', 'آی‌پی خروجی'), s.exitIp ?? '—'),
        if (s.active?.domain != null) _domain(s.active!.domain!),
        _row(t('Ping to the server', 'پینگ سرور'), t.ms(s.serverPing)),
        _row(t('Real ping', 'پینگ واقعی'), t.ms(s.realPing)),
        _row(t('Speed', 'سرعت'), '↓ ${bytes(model.down)}/s   ↑ ${bytes(model.up)}/s'),
        _row(t('Traffic', 'مصرف'), '↓ ${bytes(s.rx)}   ↑ ${bytes(s.tx)}'),
        _row(t('Connections', 'اتصال‌ها'), '${s.pipes}'),
        if (s.since != null) _row(t('Time', 'مدت'), _duration(s.since!)),
      ],
    ),
  );

  Widget _speed(BuildContext context, bool connected) {
    final sp = s.speed;
    final running = sp?.running == true;
    final problem = sp == null ? null : t.speedProblem(sp);
    String pair(double down, double up, String downPhase, String upPhase) {
      String one(double v, String phase) => running && sp?.phase == phase && v <= 0 ? '…' : t.mbit(v);
      return '↓ ${one(down, downPhase)}   ↑ ${one(up, upPhase)}';
    }

    return _card(
      Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(t('Speed test', 'تست سرعت'), style: Theme.of(context).textTheme.titleMedium),
          if (running) ...[
            const SizedBox(height: 10),
            const LinearProgressIndicator(),
            const SizedBox(height: 6),
            Text(t.speedPhase(sp!.phase), style: Theme.of(context).textTheme.bodySmall),
          ],
          if (sp != null) ...[
            const SizedBox(height: 4),
            _row(t('Line to the server', 'خط تا سرور'), pair(sp.lineDown, sp.lineUp, 'line_down', 'line_up')),
            _row(t('Through the tunnel', 'از داخل تانل'), pair(sp.tunnelDown, sp.tunnelUp, 'tunnel_down', 'tunnel_up')),
          ],
          if (problem != null) Note(problem),
          Note(t.speedHelp),
          const SizedBox(height: 8),
          if (running)
            OutlinedButton(onPressed: model.busy ? null : () => model.speedTest(stop: true), child: Text(t('Stop', 'توقف')))
          else
            OutlinedButton(
              onPressed: model.busy || !connected ? null : model.speedTest,
              child: Text(sp == null ? t('Test the speed', 'تست سرعت') : t('Test again', 'تست دوباره')),
            ),
        ],
      ),
    );
  }

  Widget _domain(String name) => Column(
    crossAxisAlignment: CrossAxisAlignment.end,
    children: [
      _row(
        t('Domain', 'دامنه'),
        name,
        mark: s.cert == 'valid' ? Icon(Icons.lock, size: 15, color: good, semanticLabel: t('Valid certificate', 'گواهی معتبر')) : null,
      ),
      if (s.cert == 'invalid')
        Text(t('No valid certificate yet', 'هنوز گواهی معتبر ندارد'), style: const TextStyle(color: warn, fontSize: 12)),
    ],
  );

  Widget _row(String name, String value, {Widget? mark}) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 5),
    child: Row(
      children: [
        Expanded(
          flex: 2,
          child: Text(name, style: TextStyle(color: Theme.of(context).colorScheme.onSurfaceVariant)),
        ),
        const SizedBox(width: 16),
        Expanded(
          flex: 3,
          child: Row(
            mainAxisAlignment: MainAxisAlignment.end,
            children: [
              if (mark != null) ...[mark, const SizedBox(width: 5)],
              Flexible(
                child: Ltr(
                  child: Text(
                    value,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(fontFeatures: [FontFeature.tabularFigures()]),
                  ),
                ),
              ),
            ],
          ),
        ),
      ],
    ),
  );

  Color _portColor(String state) => switch (state) {
    'up' => good,
    'ready' => Colors.blue,
    'unstable' => warn,
    'down' => bad,
    _ => Colors.grey,
  };

  Widget _more(BuildContext context) {
    final broken = s.ports.where((p) => p.state == 'down').length;
    final small = Theme.of(context).textTheme.bodySmall;
    return Card(
      elevation: 0,
      color: Theme.of(context).colorScheme.surfaceContainerLow,
      margin: const EdgeInsets.symmetric(vertical: 6),
      clipBehavior: Clip.antiAlias,
      child: Column(
        children: [
          ListTile(
            title: Text(t('Details', 'جزئیات')),
            onTap: () => setState(() => _details = !_details),
            trailing: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (broken > 0)
                  Text(t(broken == 1 ? '1 port down' : '$broken ports down', '$broken پورت قطع'), style: const TextStyle(color: bad)),
                const SizedBox(width: 8),
                Icon(_details ? Icons.expand_less : Icons.expand_more),
              ],
            ),
          ),
          if (_details)
            Padding(
              padding: const EdgeInsets.fromLTRB(14, 0, 14, 14),
              child: Column(
                children: [
                  _row(t('Reconnected', 'اتصال دوباره'), t.times(s.reconnects)),
                  if (s.lastDrop != null) _row(t('Last drop', 'آخرین قطعی'), _clock(context, s.lastDrop!)),
                  if (s.rxPackets != null && s.txPackets != null)
                    _row(t('Packets', 'پکت‌ها'), '↓ ${grouped(s.rxPackets!)}   ↑ ${grouped(s.txPackets!)}'),
                  const Divider(),
                  for (final p in s.ports)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 4),
                      child: Row(
                        children: [
                          Icon(Icons.circle, size: 10, color: _portColor(p.state)),
                          const SizedBox(width: 8),
                          Expanded(flex: 2, child: Text(T.mimic(p.mimic), maxLines: 1, overflow: TextOverflow.ellipsis)),
                          const SizedBox(width: 6),
                          Text('${p.port}', style: small),
                          const SizedBox(width: 10),
                          Expanded(
                            flex: 3,
                            child: Text(t.port(p), textAlign: TextAlign.end, style: small),
                          ),
                        ],
                      ),
                    ),
                  if (s.ports.every((p) => p.state == 'down'))
                    Note(
                      t(
                        'No port answers: this points to the server or your internet, not to one blocked port.',
                        'هیچ پورتی جواب نمی‌دهد: مشکل از سرور یا اینترنت شماست، نه فیلتر شدن یک پورت.',
                      ),
                    ),
                  const SizedBox(height: 10),
                  OutlinedButton(
                    onPressed: model.busy || s.probing || s.state != 'connected' ? null : () => model.send({'cmd': 'probe'}),
                    child: Text(s.probing ? t('Testing…', 'در حال تست…') : t('Test all ports', 'تست همه‌ی پورت‌ها')),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  Widget _battery(BuildContext context) => _card(
    Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          t(
            'To stay connected with the screen off, let Hedioum run in the background.',
            'برای وصل ماندن با صفحه‌ی خاموش، اجازه بدهید هدیوم در پس‌زمینه بماند.',
          ),
        ),
        Align(
          alignment: AlignmentDirectional.centerEnd,
          child: TextButton(onPressed: () => Android.call('battery'), child: Text(t('Allow', 'اجازه می‌دهم'))),
        ),
      ],
    ),
  );

  String _clock(BuildContext context, int at) =>
      MaterialLocalizations.of(context).formatTimeOfDay(TimeOfDay.fromDateTime(DateTime.fromMillisecondsSinceEpoch(at * 1000)));

  String _duration(int since) {
    final v = (DateTime.now().millisecondsSinceEpoch ~/ 1000 - since).clamp(0, 1 << 31);
    String two(int n) => n.toString().padLeft(2, '0');
    return '${v ~/ 3600}:${two(v ~/ 60 % 60)}:${two(v % 60)}';
  }
}
