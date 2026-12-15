import 'package:flutter/material.dart';

import '../common.dart';
import '../model.dart';

/// Which applications use the tunnel.
class AppsPage extends StatefulWidget {
  const AppsPage(this.model, {super.key});
  final Model model;

  @override
  State<AppsPage> createState() => _AppsPageState();
}

class _AppsPageState extends State<AppsPage> {
  late String _mode = widget.model.status.appsMode;
  late final Set<String> _chosen = widget.model.status.apps.toSet();
  List<InstalledApp>? _apps;
  String _search = '';

  @override
  void initState() {
    super.initState();
    widget.model.message = null;
    _load();
  }

  Future<void> _load() async {
    final raw = await Android.call<List<Object?>>('apps') ?? [];
    final apps = [
      for (final a in raw.cast<Map<Object?, Object?>>()) InstalledApp(a['id'] as String, a['name'] as String, a['icon'] as dynamic),
    ];
    // Chosen ones first, then by name.
    apps.sort((a, b) {
      final c = (_chosen.contains(a.id) ? 0 : 1) - (_chosen.contains(b.id) ? 0 : 1);
      return c != 0 ? c : a.name.toLowerCase().compareTo(b.name.toLowerCase());
    });
    if (mounted) setState(() => _apps = apps);
  }

  Future<void> _save() async {
    final ok = await widget.model.change({
      'apps_mode': _mode,
      'apps': _mode == '' ? <String>[] : _chosen.toList()
        ..sort(),
    });
    if (ok && mounted) Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) {
    final model = widget.model;
    return Sheet(
      model: model,
      title: (t) => t('Apps', 'برنامه‌ها'),
      bottom: (context, t) => FilledButton(
        onPressed: model.busy || (_mode != '' && _chosen.isEmpty) ? null : _save,
        child: Text(model.isOn ? t('Save and reconnect', 'ذخیره و اتصال دوباره') : t('Save', 'ذخیره')),
      ),
      children: (context, t) => [
        RadioGroup<String>(
          groupValue: _mode,
          onChanged: (m) => setState(() => _mode = m!),
          child: Column(
            children: [
              for (final (mode, name) in [
                ('', t('All apps use the tunnel', 'همه‌ی برنامه‌ها از تانل بروند')),
                ('only', t('Only the chosen apps', 'فقط برنامه‌های انتخاب‌شده')),
                ('except', t('All except the chosen apps', 'همه به جز برنامه‌های انتخاب‌شده')),
              ])
                RadioListTile(contentPadding: EdgeInsets.zero, value: mode, title: Text(name)),
            ],
          ),
        ),
        if (_mode != '')
          Note(
            t(
              'Apps outside the tunnel use the internet with your real address.',
              'برنامه‌های بیرون از تانل با آی‌پی واقعی شما به اینترنت وصل می‌شوند.',
            ),
          ),
        if (model.message != null) Notice(model.message!, kind: NoticeKind.error),
        if (_mode != '') ...[
          const SizedBox(height: 16),
          TextField(
            decoration: InputDecoration(prefixIcon: const Icon(Icons.search), hintText: t('Search', 'جستجو')),
            onChanged: (v) => setState(() => _search = v.trim().toLowerCase()),
          ),
          if (_apps == null)
            const Padding(
              padding: EdgeInsets.all(32),
              child: Center(child: CircularProgressIndicator()),
            ),
          for (final a in _apps ?? <InstalledApp>[])
            if (a.name.toLowerCase().contains(_search) || a.id.contains(_search))
              CheckboxListTile(
                key: ValueKey(a.id),
                contentPadding: EdgeInsets.zero,
                secondary: Image.memory(a.icon, width: 36, height: 36, gaplessPlayback: true),
                title: Text(a.name, maxLines: 1, overflow: TextOverflow.ellipsis),
                value: _chosen.contains(a.id),
                onChanged: (on) => setState(() => on! ? _chosen.add(a.id) : _chosen.remove(a.id)),
              ),
        ],
      ],
    );
  }
}
