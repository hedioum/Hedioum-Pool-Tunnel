import 'package:flutter/material.dart';

import '../common.dart';
import '../countries.dart';
import '../desktop.dart';
import '../model.dart';
import '../power.dart';
import '../text.dart';
import '../tokens.dart';
import 'add.dart';
import 'route.dart';
import 'server.dart';
import 'settings.dart';
import 'share.dart';
import 'users.dart';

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
          title: const Text('Hedioum'),
          actions: [
            IconButton(
              icon: const Icon(Icons.settings_outlined),
              tooltip: t('Settings', 'تنظیمات'),
              onPressed: model.ready ? () => goTo(context, SettingsPage(model)) : null,
            ),
          ],
        ),
        body: SafeArea(
          child: Column(
            children: [
              if (model.ready) UpdateBanner(model, t),
              Expanded(
                child: !model.ready
                    ? Center(child: model.stuck || model.denied ? _Stuck(model, t) : const CircularProgressIndicator())
                    : s.servers.isEmpty
                    ? _Welcome(model, t)
                    : _Connection(model, t, details),
              ),
            ],
          ),
        ),
      );
    },
  );
}

/// A new version, pinned under the app bar until installed or closed.
class UpdateBanner extends StatelessWidget {
  const UpdateBanner(this.model, this.t, {super.key});
  final Model model;
  final T t;

  @override
  Widget build(BuildContext context) {
    final u = model.status.update;
    if (u == null || !u.enabled || !u.available || model.prefs.dismissedUpdate == u.version) return const SizedBox.shrink();
    final p = Palette.of(context);
    final c = u.critical ? p.warning : p.primary;
    final working = const {'downloading', 'installing', 'checking'}.contains(u.state);
    return Semantics(
      container: true,
      liveRegion: true,
      child: Container(
        constraints: const BoxConstraints(minHeight: 48),
        color: Color.alphaBlend(c.withValues(alpha: p.tint), p.bg),
        padding: const EdgeInsetsDirectional.only(start: Sp.l, end: Sp.xs),
        child: Row(
          children: [
            Icon(Icons.download_outlined, size: Sizes.iconInline, color: c),
            const SizedBox(width: Sp.m),
            Expanded(
              child: Wrap(
                alignment: WrapAlignment.spaceBetween,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: Sp.s),
                    child: Text(
                      u.state == 'downloading' && u.progress > 0
                          ? '${t.updateReady(u.version)} · ${t('Downloading', 'دانلود')} \u2066${u.progress}%\u2069'
                          : t.updateReady(u.version),
                      style: Typo.label.copyWith(color: p.text),
                    ),
                  ),
                  TextButton(
                    onPressed: working || model.busy ? null : () => _install(context, model, t),
                    child: Text(working ? t('Updating…', 'در حال به‌روزرسانی…') : t('Update', 'به‌روزرسانی')),
                  ),
                ],
              ),
            ),
            IconButton(
              icon: Icon(Icons.close, size: Sizes.iconInline, color: p.text2),
              tooltip: MaterialLocalizations.of(context).closeButtonTooltip,
              onPressed: () => model.remember((p) => p.dismissedUpdate = u.version),
            ),
          ],
        ),
      ),
    );
  }
}

/// Installs the new version, after saying that a running tunnel restarts.
Future<void> _install(BuildContext context, Model model, T t) async {
  if (model.isOn && Desktop.on) {
    final yes = await showDialog<bool>(
      context: context,
      builder: (d) => AlertDialog(
        content: Text(t('The tunnel stops for a moment while Hedioum restarts.', 'تانل تا راه‌اندازی دوباره‌ی هدیوم چند لحظه قطع می‌شود.')),
        actions: [
          TextButton(onPressed: () => Navigator.pop(d, false), child: Text(t('Cancel', 'انصراف'))),
          TextButton(onPressed: () => Navigator.pop(d, true), child: Text(t('Update', 'به‌روزرسانی'))),
        ],
      ),
    );
    if (yes != true) return;
  }
  final r = await model.installUpdate();
  if (r == 'permission' && context.mounted) {
    model.say(
      t(
        'Allow Hedioum to install apps in the screen that opened, then tap Update again.',
        'در صفحه‌ای که باز شد اجازه‌ی نصب برنامه را به هدیوم بدهید و دوباره به‌روزرسانی را بزنید.',
      ),
    );
  }
}

/// The service never came up; only its logs can say why.
class _Stuck extends StatelessWidget {
  const _Stuck(this.model, this.t);
  final Model model;
  final T t;

  @override
  Widget build(BuildContext context) => ConstrainedBox(
    constraints: const BoxConstraints(maxWidth: Sizes.maxNarrow),
    child: Padding(
      padding: const EdgeInsets.all(Sp.xxl),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (Desktop.on) ...[
            Notice(
              model.denied
                  ? t('Hedioum on this computer belongs to another user.', 'هدیوم این کامپیوتر مال یک کاربر دیگر است.')
                  : t('The Hedioum service is not running.', 'سرویس هدیوم روشن نیست.'),
              kind: NoticeKind.error,
            ),
            const SizedBox(height: Sp.m),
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
              kind: NoticeKind.error,
            ),
          const SizedBox(height: Sp.m),
          OutlinedButton(onPressed: model.saveReport, child: Text(t('Save report', 'ذخیره‌ی گزارش'))),
        ],
      ),
    ),
  );
}

/// The brand mark: the shield with an H, in the brand gradient.
class BrandMark extends StatelessWidget {
  const BrandMark({super.key, this.size = 72});
  final double size;

  @override
  Widget build(BuildContext context) => ExcludeSemantics(
    child: SizedBox.square(
      dimension: size,
      child: Stack(
        alignment: Alignment.center,
        children: [
          ShaderMask(
            shaderCallback: (r) =>
                const LinearGradient(begin: Alignment.topCenter, end: Alignment.bottomCenter, colors: [Palette.brandTop, Palette.brandBottom]).createShader(r),
            child: Icon(Icons.shield, size: size, color: Colors.white),
          ),
          Padding(
            padding: EdgeInsets.only(bottom: size * 0.06),
            child: Text(
              'H',
              textDirection: TextDirection.ltr,
              style: TextStyle(fontSize: size * 0.4, fontWeight: FontWeight.w700, fontVariations: const [FontVariation('wght', 700)], color: Colors.white, height: 1),
            ),
          ),
        ],
      ),
    ),
  );
}

class _Welcome extends StatelessWidget {
  const _Welcome(this.model, this.t);
  final Model model;
  final T t;

  Widget _choice(BuildContext context, Widget button, String caption) => Column(
    crossAxisAlignment: CrossAxisAlignment.stretch,
    children: [
      button,
      Padding(
        padding: const EdgeInsets.fromLTRB(Sp.xs, Sp.s, Sp.xs, 0),
        child: Text(caption, textAlign: TextAlign.center, style: Typo.caption.copyWith(color: Palette.of(context).text2)),
      ),
    ],
  );

  @override
  Widget build(BuildContext context) => Center(
    child: ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: Sizes.maxNarrow),
      child: ListView(
        shrinkWrap: true,
        padding: const EdgeInsets.all(Sp.xxl),
        children: [
          Center(child: LanguageSwitch(model)),
          const SizedBox(height: Sp.xxxl),
          const Center(child: BrandMark()),
          const SizedBox(height: Sp.xl),
          Text(t('Connect to your server', 'اتصال به سرور شما'), textAlign: TextAlign.center, style: Typo.title.copyWith(color: Palette.of(context).text)),
          const SizedBox(height: Sp.s),
          Text(
            t('You need a server outside Iran.', 'به یک سرور خارج از ایران نیاز دارید.'),
            textAlign: TextAlign.center,
            style: Typo.body.copyWith(color: Palette.of(context).text2),
          ),
          const SizedBox(height: Sp.xxxl),
          _choice(
            context,
            FilledButton(onPressed: () => goTo(context, AddPage(model)), child: Text(t('I have a Hedioum server', 'سرور هدیوم دارم'))),
            t('Someone sent you a text or QR code', 'کسی برایتان متن یا کد QR فرستاده'),
          ),
          const SizedBox(height: Sp.xl),
          _choice(
            context,
            OutlinedButton(onPressed: () => goTo(context, ServerPage(model)), child: Text(t('Set up a new server', 'سرور جدید بساز'))),
            t('You rented a VPS; Hedioum installs itself in a few minutes', 'سرور مجازی خریده‌اید؛ هدیوم خودش در چند دقیقه نصب می‌شود'),
          ),
          if (model.message != null) Notice(model.message!, kind: NoticeKind.error),
        ],
      ),
    ),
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
  Palette get p => Palette.of(context);
  bool get connected => s.state == 'connected';

  @override
  Widget build(BuildContext context) {
    final left = _left(context);
    final right = _right(context);
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: Sizes.maxNarrow),
        child: ListView(padding: const EdgeInsets.fromLTRB(Sp.page, Sp.m, Sp.page, Sp.xxl), children: [...left, ...right]),
      ),
    );
  }

  /// The button, the state, what needs saying, the server and where the exit is.
  List<Widget> _left(BuildContext context) {
    final problem = t.problem(s.code, s.error);
    final ver = s.activeVer;
    final compat = ver == null ? null : t.compat(ver.compat);
    final u = s.update;
    final reduced = Motion.reduced(context);
    return [
      const SizedBox(height: Sp.s),
      Center(
        child: PowerButton(
          state: s.state,
          on: model.isOn,
          label: t.action(model.isOn),
          value: t.state(s.state),
          onTap: model.busy ? null : model.toggle,
        ),
      ),
      const SizedBox(height: Sp.l),
      AnimatedSwitcher(
        duration: reduced ? Motion.reducedFade : const Duration(milliseconds: 200),
        child: Text(
          t.state(s.state),
          key: ValueKey(s.state),
          textAlign: TextAlign.center,
          style: Typo.title.copyWith(color: p.text),
        ),
      ),
      if (!model.isOn && s.state == 'disconnected')
        Text(
          t('Tap to connect', 'برای اتصال بزنید'),
          textAlign: TextAlign.center,
          style: Typo.caption.copyWith(color: p.text2),
        ),
      const SizedBox(height: Sp.m),
      if (problem != null) Notice(problem, kind: NoticeKind.error),
      if (model.message != null) Notice(model.message!, kind: NoticeKind.error, onDismiss: model.clearMessage),
      if (model.staleWindow)
        Notice(
          t(
            'Hedioum is updated to ${s.version}. Restart this window to finish.',
            'هدیوم به نسخه‌ی ${s.version} به‌روز شد. برای تمام شدن کار، این پنجره را دوباره باز کنید.',
          ),
          kind: NoticeKind.info,
          action: t('Restart', 'باز کردن دوباره'),
          onAction: Desktop.relaunch,
        )
      else if (model.updatedTo != null)
        Notice(
          t('Hedioum is now version ${model.updatedTo}.', 'هدیوم الان نسخه‌ی ${model.updatedTo} است.'),
          kind: NoticeKind.info,
          onDismiss: model.clearUpdated,
        ),
      if (compat != null)
        Notice(
          compat,
          kind: NoticeKind.error,
          action: ver!.compat == 'update_app'
              ? t('Check for updates', 'بررسی به‌روزرسانی')
              : s.active?.setup == true && s.active!.ownAddress.isNotEmpty
              ? t('Update server', 'به‌روزرسانی سرور')
              : null,
          onAction: ver.compat == 'update_app'
              ? model.checkUpdate
              : () => goTo(context, ServerPage(model, update: s.active?.ownAddress, tunnel: ver.owner ? s.active?.id : null)),
        ),
      if (compat != null && ver!.compat == 'update_server' && s.active?.setup != true)
        Note(t('Ask the server owner to update it.', 'از صاحب سرور بخواهید آن را به‌روز کند.')),
      if (u != null && u.offerRollback && u.rollbackTo != null)
        Notice(
          t('The new version has not connected yet. Go back to ${u.rollbackTo}?', 'نسخه‌ی تازه هنوز وصل نشده است. به نسخه‌ی ${u.rollbackTo} برگردید؟'),
          action: t('Go back', 'برگشت'),
          onAction: model.busy ? null : model.rollback,
        ),
      if (s.locked && !connected)
        Notice(
          t(
            'The internet is blocked until the tunnel is back. To go online without it, turn Hedioum off.',
            'اینترنت تا برگشتن تانل بسته است. برای اینترنت بدون تانل، هدیوم را خاموش کنید.',
          ),
          kind: NoticeKind.info,
        )
      else if (s.state == 'reconnecting' && !s.killSwitch)
        Notice(
          t(
            'Until the tunnel is back, traffic may leave with your real address.',
            'تا برگشتن تانل، ممکن است ترافیک با آی‌پی واقعی شما بیرون برود.',
          ),
        )
      else if (connected && s.killSwitch && !s.locked)
        Notice(t.protectionFailed, kind: NoticeKind.error),
      if (!model.isOn && model.phone.lockdown)
        Notice(
          t(
            'Android blocks the internet while Hedioum is off, because of your “Block connections without VPN” setting.',
            'تا وقتی هدیوم خاموش است، اندروید اینترنت را بسته نگه می‌دارد؛ به خاطر تنظیم «مسدود کردن اتصال بدون VPN» خودتان.',
          ),
          kind: NoticeKind.info,
        ),
      if (connected && !Desktop.on && !model.phone.batteryFree && !model.prefs.batteryDone)
        Notice(
          t(
            'To stay connected with the screen off, let Hedioum run in the background.',
            'برای وصل ماندن با صفحه‌ی خاموش، اجازه بدهید هدیوم در پس‌زمینه بماند.',
          ),
          kind: NoticeKind.info,
          icon: Icons.battery_saver_outlined,
          action: t('Allow', 'اجازه می‌دهم'),
          onAction: () {
            model.remember((p) => p.batteryDone = true);
            Android.call('battery');
          },
          onDismiss: () => model.remember((p) => p.batteryDone = true),
        ),
      const SizedBox(height: Sp.xs),
      _server(context),
      if (connected) _protection(context),
    ];
  }

  /// The numbers.
  List<Widget> _right(BuildContext context) => [
    if (connected) Arrive(index: 0, child: _numbers(context)),
    if (s.speed != null && (connected || s.speed!.running)) Arrive(index: 1, child: _speed(context)),
    if (s.ports.isNotEmpty) Arrive(index: 2, child: _more(context)),
  ];

  Widget _server(BuildContext context) => Panel(
    onTap: model.busy ? null : () => _choose(context),
    padding: const EdgeInsets.symmetric(horizontal: Sp.l, vertical: Sp.m),
    child: Semantics(
      button: true,
      hint: t('Choose a server', 'انتخاب سرور'),
      child: ConstrainedBox(
        constraints: const BoxConstraints(minHeight: Sizes.touch - Sp.m * 2 + Sp.xl),
        child: Row(
          children: [
            Icon(Icons.dns_outlined, color: p.primary),
            const SizedBox(width: Sp.m),
            Expanded(
              child: Text(s.active?.name ?? '', style: Typo.heading.copyWith(color: p.text), maxLines: 1, overflow: TextOverflow.ellipsis),
            ),
            Icon(Icons.unfold_more, color: p.text2),
          ],
        ),
      ),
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
              minTileHeight: Sizes.settingsRow,
              leading: Icon(srv.id == s.active?.id ? Icons.radio_button_checked : Icons.radio_button_off, color: p.primary),
              title: Text(srv.name, maxLines: 1, overflow: TextOverflow.ellipsis),
              subtitle: srv.domain == null ? null : Ltr(child: Text(srv.domain!, maxLines: 1, overflow: TextOverflow.ellipsis)),
              onTap: () {
                Navigator.pop(sheet);
                if (srv.id != s.active?.id) model.send({'cmd': 'use', 'id': srv.id});
              },
            ),
          const Divider(),
          if (s.active != null)
            ListTile(
              minTileHeight: Sizes.settingsRow,
              leading: const Icon(Icons.ios_share),
              title: Text(t('Share this server', 'اشتراک این سرور')),
              onTap: () {
                Navigator.pop(sheet);
                goTo(context, SharePage(model, s.active!));
              },
            ),
          if (s.active?.choosesRoute == true)
            ListTile(
              minTileHeight: Sizes.settingsRow,
              leading: const Icon(Icons.alt_route),
              title: Text(t('Route to this server', 'مسیر تا این سرور')),
              subtitle: Text(t.routeChoice(s.active!.route), maxLines: 1, overflow: TextOverflow.ellipsis),
              onTap: () {
                Navigator.pop(sheet);
                goTo(context, RoutePage(model, s.active!));
              },
            ),
          if (s.active != null)
            ListTile(
              minTileHeight: Sizes.settingsRow,
              leading: const Icon(Icons.group_outlined),
              title: Text(t('Users of this server', 'کاربران این سرور')),
              onTap: () {
                Navigator.pop(sheet);
                goTo(context, UsersPage(model, s.active!));
              },
            ),
          ListTile(
            minTileHeight: Sizes.settingsRow,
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

  /// Whether the kill switch protects the user; off is a warning that leads to Settings.
  Widget _protection(BuildContext context) {
    final on = s.killSwitch;
    final c = on ? p.success : p.warning;
    return Panel(
      onTap: () => goTo(context, SettingsPage(model)),
      padding: const EdgeInsets.symmetric(horizontal: Sp.l, vertical: Sp.m),
      child: Row(
        children: [
          Icon(on ? Icons.shield : Icons.shield_outlined, color: c, size: Sizes.iconInline),
          const SizedBox(width: Sp.m),
          Expanded(
            child: Text(on ? t.protectionOn : t.protectionOff, style: Typo.label.copyWith(color: on ? p.text : p.warning)),
          ),
          if (s.fastPipes)
            Tooltip(
              message: t.aboveSafe,
              child: Semantics(
                label: t.aboveSafe,
                child: Container(
                  width: Sizes.dot,
                  height: Sizes.dot,
                  margin: const EdgeInsetsDirectional.only(start: Sp.s),
                  decoration: BoxDecoration(shape: BoxShape.circle, color: p.warning),
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _tile(String label, double perSecond, List<double> history, IconData icon) {
    final parts = bytes(perSecond).split(' ');
    return Expanded(
      child: Container(
        padding: const EdgeInsets.all(Sp.m),
        decoration: BoxDecoration(color: p.surfaceAlt, borderRadius: BorderRadius.circular(Radii.control)),
        child: Semantics(
          label: '$label ${parts[0]} ${parts[1]}/s',
          excludeSemantics: true,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Icon(icon, size: Sizes.mark, color: p.text2),
                  const SizedBox(width: Sp.xs),
                  Flexible(child: Text(label, style: Typo.caption.copyWith(color: p.text2), maxLines: 1, overflow: TextOverflow.ellipsis)),
                ],
              ),
              const SizedBox(height: Sp.xs),
              Ltr(
                child: Text.rich(
                  TextSpan(
                    children: [
                      TextSpan(text: parts[0], style: Typo.title.copyWith(fontFeatures: Typo.tabular)),
                      TextSpan(text: ' ${parts[1]}/s', style: Typo.caption),
                    ],
                  ),
                  style: TextStyle(color: p.text),
                  maxLines: 1,
                ),
              ),
              if (history.length > 1) ...[
                const SizedBox(height: Sp.s),
                SizedBox(height: 40, child: CustomPaint(size: Size.infinite, painter: _Spark(history, p.primary))),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _numbers(BuildContext context) => Panel(
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            _tile(t('Download', 'دانلود'), model.down, model.downs, Icons.south),
            const SizedBox(width: Sp.m),
            _tile(t('Upload', 'آپلود'), model.up, model.ups, Icons.north),
          ],
        ),
        const SizedBox(height: Sp.s),
        if (s.place != null) _location(s.place!),
        _row(t('Exit address', 'آی‌پی خروجی'), s.exitIp ?? '—'),
        if (s.route != null && s.active?.hasRelays == true) _row(t('Route', 'مسیر'), t.route(s.route!), ltr: false),
        if (s.active?.domain != null) _domain(s.active!.domain!),
        if (s.serverVer != null) _version(context, s.serverVer!),
        // Through a relay the pipes end at the relay: both legs, each named for what it is.
        if (s.route?.relay == true) ...[
          _row(t('Ping to relay', 'پینگ تا رله'), t.ms(s.relayPing), warn: (s.relayPing ?? 0) > 800),
          _row(t('Ping to server via relay', 'پینگ تا سرور از راه رله'), t.ms(s.serverPing), warn: (s.serverPing ?? 0) > 800),
        ] else
          _row(t('Ping to server', 'پینگ تا سرور'), t.ms(s.serverPing), warn: (s.serverPing ?? 0) > 800),
        _row(t('Ping through tunnel', 'پینگ از داخل تانل'), t.ms(s.realPing), warn: (s.realPing ?? 0) > 800),
        Note(t('Ping through tunnel: to a website and back.', 'پینگ از داخل تانل: تا یک سایت و برگشت.')),
        _row(t('Traffic', 'مصرف'), '↓ ${bytes(s.rx)}   ↑ ${bytes(s.tx)}'),
        _row(t('Connections', 'اتصال‌ها'), '${s.pipes}'),
        if (s.since != null) _row(t('Time', 'مدت'), _duration(s.since!)),
      ],
    ),
  );

  Future<void> _startSpeedTest(BuildContext context) async {
    if (!model.prefs.speedConfirmed) {
      final yes = await showDialog<bool>(
        context: context,
        builder: (d) => AlertDialog(
          title: Text(t('Speed test', 'تست سرعت')),
          content: Text(t.speedTestCost),
          actions: [
            TextButton(onPressed: () => Navigator.pop(d, false), child: Text(t('Cancel', 'انصراف'))),
            TextButton(onPressed: () => Navigator.pop(d, true), child: Text(t('Start', 'شروع'))),
          ],
        ),
      );
      if (yes != true) return;
      await model.remember((p) => p.speedConfirmed = true);
    }
    await model.speedTest();
  }

  /// One side of the speed test: download large, upload below it.
  Widget _figure(String label, double down, double up, String downPhase, String upPhase, SpeedTest sp) {
    final measuring = sp.running && sp.phase == downPhase && down <= 0;
    final upText = sp.running && sp.phase == upPhase && up <= 0 ? '…' : t.mbit(up);
    return Expanded(
      child: Container(
        padding: const EdgeInsets.all(Sp.m),
        decoration: BoxDecoration(color: p.surfaceAlt, borderRadius: BorderRadius.circular(Radii.control)),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(label, style: Typo.caption.copyWith(color: p.text2), maxLines: 2),
            const SizedBox(height: Sp.xs),
            Ltr(
              child: TweenAnimationBuilder<double>(
                tween: Tween(end: down),
                duration: Motion.reduced(context) ? Duration.zero : Motion.pulse,
                builder: (_, v, _) => Text.rich(
                  TextSpan(
                    children: [
                      TextSpan(
                        text: measuring ? '…' : (v > 0 ? v.toStringAsFixed(v >= 100 ? 0 : 1) : '—'),
                        style: Typo.display.copyWith(fontFeatures: Typo.tabular),
                      ),
                      TextSpan(text: ' Mbit/s ↓', style: Typo.caption.copyWith(color: p.text2)),
                    ],
                  ),
                  style: TextStyle(color: p.text),
                  maxLines: 1,
                ),
              ),
            ),
            Ltr(child: Text('↑ $upText', style: Typo.caption.copyWith(color: p.text2, fontFeatures: Typo.tabular))),
          ],
        ),
      ),
    );
  }

  Widget _speed(BuildContext context) {
    final sp = s.speed;
    final running = sp?.running == true;
    final problem = sp == null ? null : t.speedProblem(sp);
    final share = sp == null || sp.lineDown <= 0 || sp.tunnelDown <= 0 ? null : (sp.tunnelDown / sp.lineDown).clamp(0.0, 1.0);
    return Panel(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(t('Speed test', 'تست سرعت'), style: Typo.heading.copyWith(color: p.text)),
          if (sp != null) ...[
            const SizedBox(height: Sp.m),
            Row(
              children: [
                _figure(t('Line to server', 'خط تا سرور'), sp.lineDown, sp.lineUp, 'line_down', 'line_up', sp),
                const SizedBox(width: Sp.m),
                _figure(t('Through tunnel', 'از داخل تانل'), sp.tunnelDown, sp.tunnelUp, 'tunnel_down', 'tunnel_up', sp),
              ],
            ),
            const SizedBox(height: Sp.m),
            ClipRRect(
              borderRadius: BorderRadius.circular(4),
              child: SizedBox(
                height: 8,
                child: running || share == null
                    ? (running ? LinearProgressIndicator(minHeight: 8, backgroundColor: p.outline) : ColoredBox(color: p.outline))
                    : TweenAnimationBuilder<double>(
                        tween: Tween(end: share),
                        duration: Motion.reduced(context) ? Duration.zero : Motion.pulse,
                        curve: Curves.easeOut,
                        builder: (_, v, _) => LinearProgressIndicator(value: v, minHeight: 8, backgroundColor: p.outline),
                      ),
              ),
            ),
            const SizedBox(height: Sp.s),
            if (running)
              Text(t.speedPhase(sp.phase), style: Typo.label.copyWith(color: p.text2))
            else if (share != null)
              Text(t.verdict((share * 100).round()), style: Typo.label.copyWith(color: p.text)),
          ],
          if (problem != null) Notice(problem),
          Note(t.speedHelp),
          if (!running && model.speedResting)
            Note(t('You can test again in a few minutes.', 'چند دقیقه‌ی دیگر می‌توانید دوباره تست کنید.')),
        ],
      ),
    );
  }

  /// Where the exit address is: its flag, its country in the app's language, its city.
  Widget _location(Place place) => _row(
    t('Location', 'موقعیت'),
    [countryName(place.country, t.fa), if (place.city.isNotEmpty) place.city].join(' · '),
    mark: ExcludeSemantics(child: Text(place.flag, style: const TextStyle(fontFamily: 'sans-serif'))),
    ltr: false,
  );

  /// The server's version, with what this device may do about it: update an older one,
  /// or restart it. With the server's own key that goes through the tunnel; otherwise, or
  /// when the server cannot, it asks for the server's SSH login.
  Widget _version(BuildContext context, ServerVer ver) {
    // Changes go to the server itself, never to a relay: its direct route's address.
    final address = s.active?.ownAddress ?? '';
    final relayOnly = s.active != null && s.active!.routes.isNotEmpty && address.isEmpty;
    final value = ver.release.isNotEmpty ? ver.release : t('older than 0.12', 'قدیمی‌تر از ۰.۱۲');
    // The notice at the top already offers this update.
    final noticed = ver.compat == 'update_server' && s.active?.setup == true;
    final relayed = s.route?.relay == true;
    Widget? action;
    if (address.isNotEmpty && s.manages && !noticed) {
      action = TextButton(
        onPressed: model.busy
            ? null
            : () => goTo(
                context,
                ServerPage(model, update: address, restart: !ver.outdated, tunnel: ver.owner ? s.active?.id : null, relayed: relayed),
              ),
        // Through a relay, say plainly that it is the server, not the relay.
        child: Text(
          relayed
              ? (ver.outdated ? t('Update server', 'به‌روزرسانی سرور') : t('Restart server', 'ری‌استارت سرور'))
              : (ver.outdated ? t('Update', 'به‌روزرسانی') : t('Restart', 'ری‌استارت')),
        ),
      );
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.end,
      children: [
        _row(t('Server version', 'نسخه‌ی سرور'), value, warn: ver.outdated, trailing: action),
        if (action != null && relayed)
          Text(
            t('This acts on the server itself, not on the relay.', 'این کار روی خود سرور انجام می‌شود، نه روی رله.'),
            style: Typo.caption.copyWith(color: p.text2),
          ),
        if (relayOnly && s.manages)
          Text(
            t(
              'This connection has relays only. The owner updates and restarts the server over its direct route.',
              'این اتصال فقط رله دارد. صاحب سرور، سرور را از مسیر مستقیم به‌روز یا ری‌استارت می‌کند.',
            ),
            style: Typo.caption.copyWith(color: p.text2),
          ),
        if (ver.outdated && !s.manages)
          Text(t('Ask the server owner to update it.', 'از صاحب سرور بخواهید آن را به‌روز کند.'), style: Typo.caption.copyWith(color: p.text2)),
      ],
    );
  }

  Widget _domain(String name) => Column(
    crossAxisAlignment: CrossAxisAlignment.end,
    children: [
      _row(
        t('Domain', 'دامنه'),
        name,
        mark: s.cert == 'valid'
            ? Icon(Icons.lock, size: Sizes.mark, color: p.success, semanticLabel: t('Valid certificate', 'گواهی معتبر'))
            : null,
      ),
      if (s.cert == 'invalid') Text(t('No valid certificate yet', 'هنوز گواهی معتبر ندارد'), style: Typo.caption.copyWith(color: p.warning)),
    ],
  );

  /// A label and its value: side by side, or the value under the label when large text
  /// leaves no room.
  Widget _row(String name, String value, {Widget? mark, Widget? trailing, bool warn = false, bool ltr = true}) {
    final label = Text(name, style: Typo.label.copyWith(fontWeight: FontWeight.w400, fontVariations: Typo.w400, color: p.text2));
    final v = Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (mark != null) ...[mark, const SizedBox(width: Sp.xs)],
        Flexible(child: ltr ? Ltr(child: Text(value, style: _value(warn))) : Text(value, style: _value(warn))),
        if (trailing != null) ...[const SizedBox(width: Sp.xs), trailing],
      ],
    );
    return ConstrainedBox(
      constraints: const BoxConstraints(minHeight: Sizes.statsRow),
      child: SizedBox(
        width: double.infinity,
        child: Wrap(
          alignment: WrapAlignment.spaceBetween,
          crossAxisAlignment: WrapCrossAlignment.center,
          runSpacing: 2,
          spacing: Sp.l,
          children: [label, v],
        ),
      ),
    );
  }

  TextStyle _value(bool warn) =>
      Typo.weight(Typo.body, FontWeight.w500).copyWith(color: warn ? p.warning : p.text, fontFeatures: Typo.tabular, height: 1.4);

  Color _portColor(String state) => switch (state) {
    'up' => p.success,
    'unstable' => p.warning,
    'down' => p.error,
    _ => p.outline,
  };

  Widget _dot(String state) {
    final c = state == 'ready' ? p.text2 : _portColor(state);
    return Container(
      width: Sizes.dot,
      height: Sizes.dot,
      decoration: state == 'ready'
          ? BoxDecoration(shape: BoxShape.circle, border: Border.all(color: c, width: 1.5))
          : BoxDecoration(shape: BoxShape.circle, color: c),
    );
  }

  Widget _more(BuildContext context) {
    final ok = s.ports.where((x) => x.state == 'up' || x.state == 'ready').length;
    final allDown = s.ports.every((x) => x.state == 'down');
    return Panel(
      padding: EdgeInsets.zero,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          InkWell(
            onTap: () => setState(() => _details = !_details),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: Sp.l, vertical: Sp.m),
              child: Row(
                children: [
                  Expanded(child: Text(t('Details', 'جزئیات'), style: Typo.heading.copyWith(color: p.text))),
                  Text(t.portsOk(ok, s.ports.length), style: Typo.caption.copyWith(color: allDown ? p.error : p.text2)),
                  const SizedBox(width: Sp.s),
                  Icon(_details ? Icons.expand_less : Icons.expand_more, color: p.text2),
                ],
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(Sp.l, 0, Sp.l, Sp.m),
            child: ExcludeSemantics(
              child: Row(
                children: [
                  for (final (i, port) in s.ports.indexed) ...[
                    if (i > 0) const SizedBox(width: 3),
                    Expanded(
                      child: Container(
                        height: 6,
                        decoration: BoxDecoration(
                          color: port.state == 'ready' ? p.text2 : _portColor(port.state),
                          borderRadius: BorderRadius.circular(3),
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ),
          if (_details)
            Padding(
              padding: const EdgeInsets.fromLTRB(Sp.l, 0, Sp.l, Sp.l),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  _row(t('Reconnected', 'اتصال دوباره'), t.times(s.reconnects)),
                  if (s.lastDrop != null) _row(t('Last drop', 'آخرین قطعی'), _clock(context, s.lastDrop!)),
                  if (s.rxPackets != null && s.txPackets != null)
                    _row(t('Packets', 'پکت‌ها'), '↓ ${grouped(s.rxPackets!)}   ↑ ${grouped(s.txPackets!)}'),
                  const Divider(),
                  for (final port in s.ports)
                    MergeSemantics(
                      child: Padding(
                        padding: const EdgeInsets.symmetric(vertical: Sp.s),
                        child: Row(
                          children: [
                            _dot(port.state),
                            const SizedBox(width: Sp.s),
                            Expanded(
                              child: Text(T.mimic(port.mimic), style: Typo.label.copyWith(color: p.text), maxLines: 1, overflow: TextOverflow.ellipsis),
                            ),
                            SizedBox(
                              width: 56,
                              child: Text(
                                '${port.port}',
                                textAlign: TextAlign.end,
                                textDirection: TextDirection.ltr,
                                style: Typo.caption.copyWith(color: p.text2, fontFeatures: Typo.tabular),
                              ),
                            ),
                            const SizedBox(width: Sp.m),
                            SizedBox(
                              width: 96,
                              child: Text(
                                t.port(port),
                                style: Typo.caption.copyWith(color: port.state == 'down' ? p.error : p.text2),
                                maxLines: 3,
                              ),
                            ),
                          ],
                        ),
                      ),
                    ),
                  if (allDown)
                    Note(
                      t(
                        'No port answers: this points to the server or your internet, not to one blocked port.',
                        'هیچ پورتی جواب نمی‌دهد: مشکل از سرور یا اینترنت شماست، نه فیلتر شدن یک پورت.',
                      ),
                    ),
                  const SizedBox(height: Sp.m),
                  Row(
                    children: [
                      Expanded(
                        child: OutlinedButton(
                          onPressed: model.busy || s.probing || !connected ? null : () => model.send({'cmd': 'probe'}),
                          child: Text(s.probing ? t('Testing…', 'در حال تست…') : t('Test all ports', 'تست همه‌ی پورت‌ها')),
                        ),
                      ),
                      const SizedBox(width: Sp.m),
                      Expanded(child: _speedButton(context)),
                    ],
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  Widget _speedButton(BuildContext context) {
    final running = s.speed?.running == true;
    if (running) {
      return OutlinedButton(onPressed: model.busy ? null : () => model.speedTest(stop: true), child: Text(t('Stop', 'توقف')));
    }
    return OutlinedButton(
      onPressed: model.busy || !connected || model.speedResting ? null : () => _startSpeedTest(context),
      child: Text(t('Speed test', 'تست سرعت')),
    );
  }

  String _clock(BuildContext context, int at) =>
      MaterialLocalizations.of(context).formatTimeOfDay(TimeOfDay.fromDateTime(DateTime.fromMillisecondsSinceEpoch(at * 1000)));

  String _duration(int since) {
    final v = (DateTime.now().millisecondsSinceEpoch ~/ 1000 - since).clamp(0, 1 << 31);
    String two(int n) => n.toString().padLeft(2, '0');
    return '${v ~/ 3600}:${two(v ~/ 60 % 60)}:${two(v % 60)}';
  }
}

/// The last minute of a speed, as a line.
class _Spark extends CustomPainter {
  _Spark(this.values, this.color);
  final List<double> values;
  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    final top = values.reduce((a, b) => a > b ? a : b);
    if (top <= 0) return;
    final path = Path();
    for (final (i, v) in values.indexed) {
      final x = size.width * i / 59;
      final y = size.height * (1 - v / top);
      i == 0 ? path.moveTo(x, y) : path.lineTo(x, y);
    }
    canvas.drawPath(
      path,
      Paint()
        ..color = color
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.5
        ..strokeJoin = StrokeJoin.round,
    );
  }

  @override
  bool shouldRepaint(_Spark old) => true;
}
