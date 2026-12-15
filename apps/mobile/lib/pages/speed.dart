import 'package:flutter/material.dart';

import '../common.dart';
import '../model.dart';
import '../text.dart';
import '../tokens.dart';

/// How many connections the tunnel may open, and how fast each may go. Faster than
/// ordinary traffic is easier to spot, so above the safe zone it says so.
class SpeedSection extends StatefulWidget {
  const SpeedSection(this.model, this.t, {super.key});
  final Model model;
  final T t;

  @override
  State<SpeedSection> createState() => _SpeedSectionState();
}

class _SpeedSectionState extends State<SpeedSection> {
  double? _pipes, _mbps; // while a slider moves

  Model get model => widget.model;
  T get t => widget.t;
  Status get s => model.status;

  int get _savedMbps => s.pipeMbps == 0 ? Speed.defaultMbps : s.pipeMbps;
  bool get _noLimit => s.pipeMbps == Speed.noLimit && _mbps == null;

  Future<void> _set({int? pipes, int? mbps}) async {
    final m = mbps ?? s.pipeMbps;
    await model.change({'max_pipes': pipes ?? s.maxPipes, 'pipe_mbps': m == Speed.defaultMbps ? 0 : m});
    if (mounted) setState(() => _pipes = _mbps = null);
  }

  Future<void> _askNoLimit() async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (d) => AlertDialog(
        title: Text(t('No limit?', 'بدون سقف؟')),
        content: Text('${t.noLimitWarning}\n\n${t.speedWarning}'),
        actions: [
          TextButton(onPressed: () => Navigator.pop(d, false), child: Text(t('Cancel', 'انصراف'))),
          TextButton(onPressed: () => Navigator.pop(d, true), child: Text(t('No limit', 'بدون سقف'))),
        ],
      ),
    );
    if (yes == true) await _set(mbps: Speed.noLimit);
  }

  @override
  Widget build(BuildContext context) {
    final p = Palette.of(context);
    final busy = model.busy;
    final pipes = (_pipes ?? s.maxPipes.toDouble()).clamp(Speed.minPipes.toDouble(), Speed.maxPipes.toDouble());
    final mbps = (_mbps ?? (_noLimit ? Speed.maxMbps : _savedMbps).toDouble()).clamp(Speed.minMbps.toDouble(), Speed.maxMbps.toDouble());
    final fast = _noLimit || mbps > Speed.safe;
    final zone = fast ? p.warning : p.success;
    final preset = Speed.preset(s.maxPipes, s.pipeMbps);

    Widget head(String label, String value, {Color? colour}) => Padding(
      padding: const EdgeInsets.fromLTRB(Sp.l, Sp.m, Sp.l, 0),
      child: Row(
        children: [
          Expanded(child: Text(label, style: Typo.body.copyWith(color: p.text))),
          Ltr(
            child: Text(value, style: Typo.heading.copyWith(color: colour ?? p.text, fontFeatures: Typo.tabular)),
          ),
        ],
      ),
    );

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.all(Sp.l),
          child: SizedBox(
            height: 40,
            child: SegmentedButton<String>(
              showSelectedIcon: false,
              emptySelectionAllowed: true,
              segments: [for (final k in Speed.presets.keys) ButtonSegment(value: k, label: Text(t.preset(k)))],
              selected: {?preset},
              onSelectionChanged: busy
                  ? null
                  : (v) {
                      if (v.isEmpty) return;
                      final (n, m) = Speed.presets[v.first]!;
                      _set(pipes: n, mbps: m == 0 ? Speed.defaultMbps : m);
                    },
            ),
          ),
        ),
        const Divider(indent: Sp.l, endIndent: Sp.l),
        head(t('Connections', 'تعداد اتصال'), '${pipes.round()}'),
        Slider(
          value: pipes,
          min: Speed.minPipes.toDouble(),
          max: Speed.maxPipes.toDouble(),
          divisions: Speed.maxPipes - Speed.minPipes,
          semanticFormatterCallback: (v) => '${v.round()}',
          onChanged: busy ? null : (v) => setState(() => _pipes = v),
          onChangeEnd: busy ? null : (v) => _set(pipes: v.round()),
        ),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: Sp.l),
          child: Note(
            t(
              'Used only under load. Fewer draws less attention, more is faster on weak lines.',
              'فقط زیر بار زیاد می‌شود. کمتر، کم‌جلب‌توجه‌تر است و بیشتر، روی خط ضعیف سریع‌تر.',
            ),
          ),
        ),
        const Divider(indent: Sp.l, endIndent: Sp.l),
        head(
          t('Speed per connection', 'سرعت هر اتصال'),
          _noLimit ? t('No limit', 'بدون سقف') : '${mbps.round()} Mbit/s',
          colour: fast ? p.warning : null,
        ),
        Padding(
          padding: const EdgeInsetsDirectional.only(end: Sp.l),
          child: Row(
            children: [
              Expanded(
                child: SliderTheme(
                  data: SliderTheme.of(context).copyWith(
                    trackHeight: 6,
                    trackShape: _ZoneTrack(safe: Speed.safe, min: Speed.minMbps, max: Speed.maxMbps, safeColour: p.success, fastColour: p.warning, rest: p.outline, off: _noLimit),
                    thumbColor: _noLimit ? p.text2 : zone,
                    overlayColor: zone.withValues(alpha: 0.12),
                    thumbShape: const RoundSliderThumbShape(enabledThumbRadius: 12),
                  ),
                  child: Slider(
                    value: mbps,
                    min: Speed.minMbps.toDouble(),
                    max: Speed.maxMbps.toDouble(),
                    divisions: (Speed.maxMbps - Speed.minMbps) ~/ 5,
                    semanticFormatterCallback: (v) => '${v.round()} Mbit/s',
                    onChanged: busy ? null : (v) => setState(() => _mbps = v),
                    onChangeEnd: busy ? null : (v) => _set(mbps: v.round()),
                  ),
                ),
              ),
              const SizedBox(width: Sp.m),
              FilterChip(
                label: Text(t('No limit', 'بدون سقف')),
                selected: _noLimit,
                showCheckmark: false,
                side: BorderSide(color: p.error),
                selectedColor: Color.alphaBlend(p.error.withValues(alpha: p.tint), p.surface),
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(Radii.chip)),
                onSelected: busy
                    ? null
                    : (on) {
                        if (on) {
                          _askNoLimit();
                        } else {
                          _set(mbps: Speed.defaultMbps);
                        }
                      },
              ),
            ],
          ),
        ),
        // What the mark on the track means.
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: Sp.l),
          child: Note(t('Green: looks like ordinary traffic, up to 75 Mbit/s.', 'سبز: مثل ترافیک معمولی، تا ۷۵ مگابیت.')),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(Sp.l, Sp.xs, Sp.l, 0),
          child: Reveal(
            show: fast,
            child: Notice(_noLimit ? '${t.noLimitWarning} ${t.speedWarning}' : t.speedWarning),
          ),
        ),
        if (s.fastPipes || s.maxPipes > 20)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: Sp.l),
            child: Align(
              alignment: AlignmentDirectional.centerStart,
              child: TextButton(
                onPressed: busy ? null : () => _set(pipes: 20, mbps: Speed.defaultMbps),
                child: Text(t('Back to safe values', 'برگشت به مقدار امن')),
              ),
            ),
          ),
        Padding(
          padding: const EdgeInsets.fromLTRB(Sp.l, 0, Sp.l, Sp.m),
          child: Note(
            model.isOn
                ? t('A change reconnects the tunnel right away.', 'هر تغییر، تانل را همان لحظه دوباره وصل می‌کند.')
                : t('Applies from the next connection.', 'از اتصال بعدی اعمال می‌شود.'),
          ),
        ),
      ],
    );
  }
}

/// The speed track: green up to the safe stop, orange beyond, a tick at the stop.
class _ZoneTrack extends SliderTrackShape with BaseSliderTrackShape {
  const _ZoneTrack({
    required this.safe,
    required this.min,
    required this.max,
    required this.safeColour,
    required this.fastColour,
    required this.rest,
    required this.off,
  });
  final int safe, min, max;
  final Color safeColour, fastColour, rest;
  final bool off; // "No limit" is chosen: the slider has no say

  @override
  void paint(
    PaintingContext context,
    Offset offset, {
    required RenderBox parentBox,
    required SliderThemeData sliderTheme,
    required Animation<double> enableAnimation,
    required TextDirection textDirection,
    required Offset thumbCenter,
    Offset? secondaryOffset,
    bool isDiscrete = false,
    bool isEnabled = false,
  }) {
    final r = getPreferredRect(parentBox: parentBox, offset: offset, sliderTheme: sliderTheme, isEnabled: isEnabled, isDiscrete: isDiscrete);
    final c = context.canvas;
    final radius = Radius.circular(r.height / 2);
    double at(double f) => textDirection == TextDirection.ltr ? r.left + f * r.width : r.right - f * r.width;
    final safeX = at((safe - min) / (max - min));
    final thumb = thumbCenter.dx;
    c.drawRRect(RRect.fromRectAndRadius(r, radius), Paint()..color = rest);
    if (!off) {
      final start = at(0);
      // From the start to the thumb: green until the safe stop, orange after it.
      final greenEnd = textDirection == TextDirection.ltr ? (thumb < safeX ? thumb : safeX) : (thumb > safeX ? thumb : safeX);
      c.drawRRect(RRect.fromLTRBR(start < greenEnd ? start : greenEnd, r.top, start < greenEnd ? greenEnd : start, r.bottom, radius), Paint()..color = safeColour);
      final beyond = textDirection == TextDirection.ltr ? thumb > safeX : thumb < safeX;
      if (beyond) {
        c.drawRRect(RRect.fromLTRBR(safeX < thumb ? safeX : thumb, r.top, safeX < thumb ? thumb : safeX, r.bottom, radius), Paint()..color = fastColour);
      }
    }
    c.drawRect(Rect.fromCenter(center: Offset(safeX, r.center.dy), width: 2, height: r.height + 8), Paint()..color = fastColour);
  }
}
