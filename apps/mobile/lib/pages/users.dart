import 'package:flutter/material.dart';

import '../common.dart';
import '../model.dart';
import '../text.dart';
import '../tokens.dart';
import 'server.dart';
import 'share.dart';

/// One user of a server, as the service reports it (never with the key).
class ServerUser {
  ServerUser(Map<String, dynamic> j)
    : name = j['name'] ?? '',
      disabled = j['disabled'] ?? false,
      expires = _time(j['expires']),
      quota = (j['quota_bytes'] ?? 0) as int,
      devices = (j['max_devices'] ?? 0) as int,
      used = (j['used'] ?? 0) as int,
      lastSeen = _time(j['last_seen']),
      online = (j['online'] ?? 0) as int,
      state = j['state'] ?? 'ok',
      routes = j['routes'] ?? '',
      relays = [for (final r in (j['relay_names'] as List? ?? [])) '$r'],
      allRelays = j['all_relays'] ?? false;
  final String name, state;
  final String routes; // '' every route, 'relay' or 'direct'
  final List<String> relays; // the relays the user may come through, unless allRelays
  final bool allRelays;
  final bool disabled;
  final DateTime? expires, lastSeen;
  final int quota, devices, used, online;

  /// A user an owner's device made for itself, for the relays (owner-<4 hex>; see
  /// internal/client/personal.go).
  bool get personal => RegExp(r'^owner-[0-9a-f]{4}$').hasMatch(name);

  static DateTime? _time(Object? v) {
    final t = v is String ? DateTime.tryParse(v) : null;
    return t == null || t.year < 2 ? null : t.toLocal();
  }
}

String _size(int b) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  var v = b.toDouble();
  var i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return '${v < 10 && i > 0 ? v.toStringAsFixed(1) : v.round()} ${units[i]}';
}

String _date(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// The users of a server: who may connect, with how much traffic, until when, on how
/// many devices. Only the server's own token can see them.
class UsersPage extends StatefulWidget {
  const UsersPage(this.model, this.server, {super.key});
  final Model model;
  final Server server;

  @override
  State<UsersPage> createState() => _UsersPageState();
}

class _UsersPageState extends State<UsersPage> {
  List<ServerUser>? _users;
  List<String> _relays = const []; // the server's relays, by name
  String? _noUsers; // users_unsupported (an older server) or users_not_owner (a user's token)
  bool get _unsupported => _noUsers != null;

  Model get model => widget.model;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _load());
  }

  Future<Map<String, dynamic>> _admin(Map<String, dynamic> admin) => model.ask({'cmd': 'users', 'id': widget.server.id, 'admin': admin});

  Future<void> _load() async {
    final r = await _admin({'op': 'list'});
    if (!mounted) return;
    setState(() {
      _noUsers = const {'users_unsupported', 'users_not_owner'}.contains(r['code']) ? r['code'] : null;
      if (r['ok'] == true) {
        _users = [for (final u in (r['users'] as List? ?? [])) ServerUser(Map<String, dynamic>.from(u as Map))];
        _relays = [for (final x in (r['relays'] as List? ?? [])) '$x'];
      }
    });
  }

  Future<void> _change(Map<String, dynamic> admin) async {
    final r = await _admin(admin);
    if (r['ok'] != true) return;
    await _load();
    // A user of the owner's own device is never handed on: it takes its new key itself.
    final personal = RegExp(r'^owner-[0-9a-f]{4}$').hasMatch('${admin['name']}');
    if (admin['op'] == 'reset_key' && mounted && !personal) goTo(context, SharePage(model, widget.server, user: admin['name']));
  }

  Future<void> _add(T t) async {
    final made = await showModalBottomSheet<_Edit>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => _EditSheet(t: t, relays: _relays),
    );
    if (made == null || !mounted) return;
    final r = await _admin({'op': 'add', 'name': made.name, 'limits': made.limits()});
    if (r['ok'] != true || !mounted) return;
    await _load();
    if (mounted) goTo(context, SharePage(model, widget.server, user: made.name));
  }

  Future<void> _open(T t, ServerUser u) async {
    final edit = await showModalBottomSheet<_Edit>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => _EditSheet(t: t, user: u, model: model, server: widget.server, onChange: _change, relays: _relays),
    );
    if (edit != null) await _change({'op': 'set', 'name': u.name, 'limits': edit.limits()});
  }

  String _state(T t, ServerUser u) => switch (u.state) {
    'disabled' => t('Off', 'غیرفعال'),
    'expired' => t('Ended', 'تمام شده'),
    'quota' => t('Traffic used up', 'حجم تمام شده'),
    'devices' => t('Too many devices', 'دستگاه زیاد'),
    _ => u.online > 0 ? t('Online', 'آنلاین') : t('Active', 'فعال'),
  };

  Color _colour(Palette p, ServerUser u) => switch (u.state) {
    'ok' => u.online > 0 ? p.success : p.text2,
    _ => p.error,
  };

  @override
  Widget build(BuildContext context) => Sheet(
    model: model,
    title: (t) => t('Users of ${widget.server.name}', 'کاربران ${widget.server.name}'),
    children: (context, t) {
      final p = Palette.of(context);
      final users = _users;
      return [
        Note(
          t(
            'Each user has a token of their own. Limit it, take it back or remove it here, without changing your own token.',
            'هر کاربر توکن خودش را دارد. اینجا می‌توانید محدودش کنید، غیرفعالش کنید یا حذفش کنید، بدون اینکه توکن خودتان عوض شود.',
          ),
        ),
        const SizedBox(height: Sp.m),
        if (_noUsers != null)
          // On a server older than users every key that works is its own, so whoever
          // sees this may update it (with the server's SSH login).
          Notice(
            t.problem(_noUsers, null)!,
            action: _noUsers == 'users_unsupported' ? t('Update server', 'به‌روزرسانی سرور') : null,
            onAction: () => goTo(context, ServerPage(model, update: widget.server.ownAddress)),
          )
        else if (model.message != null)
          Notice(model.message!, kind: NoticeKind.error)
        else if (users == null)
          const SizedBox(height: 160, child: Center(child: CircularProgressIndicator()))
        else if (users.isEmpty)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: Sp.xxl),
            child: Text(
              t('No users yet.', 'هنوز کاربری نیست.'),
              textAlign: TextAlign.center,
              style: Typo.body.copyWith(color: p.text2),
            ),
          )
        else
          for (final u in users)
            Panel(
              onTap: model.busy ? null : () => _open(t, u),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Ltr(
                    child: Text(u.name, style: Typo.heading, maxLines: 1, overflow: TextOverflow.ellipsis),
                  ),
                  if (u.personal)
                    Text(t('This owner\'s device', 'دستگاهِ خودِ صاحب سرور'), style: Typo.caption.copyWith(color: p.text2)),
                  const SizedBox(height: Sp.xs),
                  Text(_state(t, u), style: Typo.label.copyWith(color: _colour(p, u))),
                  Text(
                    [
                      '${_size(u.used)}${u.quota > 0 ? ' / ${_size(u.quota)}' : ''}',
                      if (u.expires != null) t('until ${_date(u.expires!)}', 'تا ${_date(u.expires!)}'),
                      if (u.devices > 0) t('${u.online}/${u.devices} devices', '${u.online}/${u.devices} دستگاه'),
                    ].join('  ·  '),
                    style: Typo.caption.copyWith(color: p.text2, fontFeatures: Typo.tabular),
                  ),
                ],
              ),
            ),
      ];
    },
    bottom: _unsupported
        ? null
        : (context, t) => FilledButton.icon(
            icon: const Icon(Icons.person_add_alt),
            label: Text(t('Add user', 'افزودن کاربر')),
            onPressed: model.busy || _users == null ? null : () => _add(t),
          ),
  );
}

/// What the edit sheet asks the service to set.
class _Edit {
  _Edit(this.name, this.quotaGB, this.days, this.devices, this.disabled, {this.keepEnd = false, this.relays});
  final String name;
  final double? quotaGB; // null: no limit
  final int? days; // null: no end
  final int? devices; // null: any number
  final bool disabled, keepEnd;
  final List<String>? relays; // null: every relay (later ones too)
  bool pickedRelays = false; // the sheet showed the relays: send the choice

  Map<String, dynamic> limits() => {
    'quota_bytes': quotaGB == null ? 0 : (quotaGB! * 1024 * 1024 * 1024).round(),
    'max_devices': devices ?? 0,
    'disabled': disabled,
    if (!keepEnd) 'expires': days == null ? '0001-01-01T00:00:00Z' : DateTime.now().toUtc().add(Duration(days: days!)).toIso8601String(),
    if (pickedRelays && relays == null) 'all_relays': true,
    if (pickedRelays && relays != null) 'relays': relays,
  };
}

/// Adds a user (user == null) or changes one, with the actions on it.
class _EditSheet extends StatefulWidget {
  const _EditSheet({required this.t, this.user, this.model, this.server, this.onChange, this.relays = const []});
  final T t;
  final List<String> relays; // the server's relays
  final ServerUser? user;
  final Model? model;
  final Server? server;
  final Future<void> Function(Map<String, dynamic>)? onChange;

  @override
  State<_EditSheet> createState() => _EditSheetState();
}

class _EditSheetState extends State<_EditSheet> {
  final _name = TextEditingController(), _quota = TextEditingController(), _days = TextEditingController();
  final _devices = TextEditingController();
  bool _disabled = false, _endTouched = false;
  bool _allRelays = true;
  final Set<String> _picked = {};
  String? _error;

  /// The relay picker shows when the server has relays and the user may use them (the
  /// owner's own device user is always on every relay).
  bool get _picksRelays => widget.relays.isNotEmpty && widget.user?.routes != 'direct' && !(widget.user?.personal ?? false);

  @override
  void initState() {
    super.initState();
    final u = widget.user;
    if (u == null) return;
    _name.text = u.name;
    if (u.quota > 0) _quota.text = (u.quota / (1024 * 1024 * 1024)).toStringAsFixed(u.quota % (1 << 30) == 0 ? 0 : 1);
    if (u.devices > 0) _devices.text = '${u.devices}';
    _disabled = u.disabled;
    _allRelays = u.allRelays;
    _picked.addAll(u.relays);
  }

  @override
  void dispose() {
    for (final c in [_name, _quota, _days, _devices]) {
      c.dispose();
    }
    super.dispose();
  }

  void _save() {
    final t = widget.t;
    final name = _name.text.trim();
    final quota = _quota.text.trim().isEmpty ? null : double.tryParse(_quota.text.trim());
    final days = _days.text.trim().isEmpty ? null : int.tryParse(_days.text.trim());
    final devices = _devices.text.trim().isEmpty ? null : int.tryParse(_devices.text.trim());
    if (!RegExp(r'^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$').hasMatch(name)) {
      setState(() => _error = t('Name: English letters and digits, up to 32.', 'نام: حروف انگلیسی و عدد، تا ۳۲ نویسه.'));
      return;
    }
    if ((_quota.text.trim().isNotEmpty && (quota == null || quota <= 0)) ||
        (_days.text.trim().isNotEmpty && (days == null || days <= 0)) ||
        (_devices.text.trim().isNotEmpty && (devices == null || devices <= 0))) {
      setState(() => _error = t('Limits are positive numbers, or empty for none.', 'محدودیت‌ها عدد مثبت هستند، یا خالی برای بدون محدودیت.'));
      return;
    }
    final keep = widget.user != null && !_endTouched;
    final relays = _allRelays ? null : [for (final r in widget.relays) if (_picked.contains(r)) r];
    Navigator.pop(context, _Edit(name, quota, days, devices, _disabled, keepEnd: keep, relays: relays)..pickedRelays = _picksRelays);
  }

  Future<void> _act(Map<String, dynamic> admin, {String? confirm}) async {
    final t = widget.t;
    if (confirm != null) {
      final yes = await showDialog<bool>(
        context: context,
        builder: (d) => AlertDialog(
          content: Text(confirm),
          actions: [
            TextButton(onPressed: () => Navigator.pop(d, false), child: Text(t('Cancel', 'انصراف'))),
            TextButton(onPressed: () => Navigator.pop(d, true), child: Text(t('Yes', 'بله'))),
          ],
        ),
      );
      if (yes != true) return;
    }
    if (!mounted) return;
    final change = widget.onChange;
    Navigator.pop(context);
    await change?.call(admin);
  }

  Widget _field(TextEditingController c, String label, {String? hint, TextInputType? type, ValueChanged<String>? onChanged}) => Padding(
    padding: const EdgeInsets.only(bottom: Sp.m),
    child: TextField(
      controller: c,
      keyboardType: type,
      onChanged: onChanged,
      decoration: InputDecoration(labelText: label, hintText: hint, border: const OutlineInputBorder()),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final t = widget.t;
    final u = widget.user;
    const number = TextInputType.numberWithOptions(decimal: true);
    final end = u?.expires == null ? t('no end', 'بدون پایان') : _date(u!.expires!);
    return Padding(
      padding: EdgeInsets.fromLTRB(Sp.page, 0, Sp.page, MediaQuery.viewInsetsOf(context).bottom + Sp.l),
      child: SingleChildScrollView(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(u == null ? t('New user', 'کاربر جدید') : u.name, style: Typo.title),
            const SizedBox(height: Sp.l),
            if (u == null) _field(_name, t('Name (English)', 'نام (انگلیسی)'), hint: 'ali'),
            _field(_quota, t('Traffic, GB', 'حجم، گیگابایت'), hint: t('empty: no limit', 'خالی: بدون محدودیت'), type: number),
            _field(
              _days,
              u == null ? t('Days', 'روز') : t('Days from today (now: $end)', 'روز از امروز (الان: $end)'),
              hint: t('empty: no end', 'خالی: بدون پایان'),
              type: TextInputType.number,
              onChanged: (_) => _endTouched = true,
            ),
            _field(_devices, t('Devices at once', 'دستگاه هم‌زمان'), hint: t('empty: any number', 'خالی: هر تعداد'), type: TextInputType.number),
            if (_picksRelays) ...[
              SwitchListTile(
                key: const Key('all-relays'),
                contentPadding: EdgeInsets.zero,
                title: Text(t('Every relay', 'همه‌ی رله‌ها')),
                subtitle: Text(t('Relays added later too', 'رله‌هایی که بعداً اضافه شوند هم')),
                value: _allRelays,
                onChanged: (v) => setState(() => _allRelays = v),
              ),
              if (!_allRelays)
                Padding(
                  padding: const EdgeInsets.only(bottom: Sp.m),
                  child: Wrap(
                    spacing: Sp.s,
                    children: [
                      for (final r in widget.relays)
                        FilterChip(
                          label: Text(r),
                          selected: _picked.contains(r),
                          onSelected: (v) => setState(() => v ? _picked.add(r) : _picked.remove(r)),
                        ),
                    ],
                  ),
                ),
            ],
            if (u != null)
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                title: Text(t('Turned off', 'غیرفعال')),
                value: _disabled,
                onChanged: (v) => setState(() => _disabled = v),
              ),
            if (_error != null) Notice(_error!, kind: NoticeKind.error),
            const SizedBox(height: Sp.s),
            FilledButton(onPressed: _save, child: Text(u == null ? t('Add', 'افزودن') : t('Save', 'ذخیره'))),
            if (u != null) ...[
              if (!u.personal) ...[
                const SizedBox(height: Sp.s),
                OutlinedButton.icon(
                  icon: const Icon(Icons.qr_code),
                  label: Text(t('Show token', 'نمایش توکن')),
                  onPressed: () {
                    Navigator.pop(context);
                    goTo(context, SharePage(widget.model!, widget.server!, user: u.name));
                  },
                ),
              ],
              const SizedBox(height: Sp.s),
              Row(
                children: [
                  Expanded(
                    child: TextButton(
                      onPressed: () => _act({
                        'op': 'reset_usage',
                        'name': u.name,
                      }, confirm: t('Set ${u.name}\'s used traffic back to zero?', 'حجم مصرف‌شده‌ی ${u.name} صفر شود؟')),
                      child: Text(t('Reset traffic', 'صفر کردن حجم')),
                    ),
                  ),
                  Expanded(
                    child: TextButton(
                      onPressed: () => _act({
                        'op': 'reset_key',
                        'name': u.name,
                      }, confirm: t('Give ${u.name} a new token? The old one stops working.', 'به ${u.name} توکن جدید داده شود؟ توکن قبلی دیگر کار نمی‌کند.')),
                      child: Text(t('New token', 'توکن جدید')),
                    ),
                  ),
                ],
              ),
              TextButton(
                style: TextButton.styleFrom(foregroundColor: Palette.of(context).error),
                onPressed: () => _act({
                  'op': 'remove',
                  'name': u.name,
                }, confirm: u.personal
                    ? t(
                        'Remove ${u.name}? It is the user one of your own devices uses for the relays; that device makes it again on its next connect.',
                        '${u.name} حذف شود؟ این کاربری است که یکی از دستگاه‌های خودت برای رله‌ها می‌سازد؛ آن دستگاه در اتصال بعدی دوباره آن را می‌سازد.',
                      )
                    : t('Remove ${u.name}? Their token stops working at once.', '${u.name} حذف شود؟ توکنش همان لحظه از کار می‌افتد.')),
                child: Text(t('Remove user', 'حذف کاربر')),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
