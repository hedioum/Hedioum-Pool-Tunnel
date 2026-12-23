import 'package:flutter/material.dart';

import '../common.dart';
import '../model.dart';

/// How a server is reached: the route that works (auto), the server itself, or one relay.
class RoutePage extends StatefulWidget {
  const RoutePage(this.model, this.server, {super.key});
  final Model model;
  final Server server;

  @override
  State<RoutePage> createState() => _RoutePageState();
}

class _RoutePageState extends State<RoutePage> {
  late String _route = widget.server.route;

  Model get model => widget.model;

  /// The server as the service reports it now.
  Server get _server => model.status.servers.where((s) => s.id == widget.server.id).firstOrNull ?? widget.server;

  @override
  void initState() {
    super.initState();
    model.message = null;
  }

  Future<void> _save() async {
    final ok = await model.send({'cmd': 'route', 'id': widget.server.id, 'route': _route});
    if (ok && mounted) Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) => Sheet(
    model: model,
    title: (t) => t('Route to ${widget.server.name}', 'مسیر تا ${widget.server.name}'),
    bottom: (context, t) {
      // Changing the route of the server in use reconnects.
      final again = model.isOn && model.status.active?.id == widget.server.id;
      return FilledButton(
        onPressed: model.busy || _route == _server.route ? null : _save,
        child: Text(again ? t('Save and reconnect', 'ذخیره و اتصال دوباره') : t('Save', 'ذخیره')),
      );
    },
    children: (context, t) => [
      RadioGroup<String>(
        groupValue: _route,
        onChanged: (r) => setState(() => _route = r!),
        child: Column(
          children: [
            for (final key in [ServerRoute.auto, for (final r in _server.routes) r.key])
              RadioListTile(contentPadding: EdgeInsets.zero, value: key, title: Text(t.routeChoice(key))),
          ],
        ),
      ),
      Note(t.routeHelp),
      if (model.message != null) Notice(model.message!, kind: NoticeKind.error),
    ],
  );
}
