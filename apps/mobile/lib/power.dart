import 'dart:math';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'tokens.dart';

/// The connect button: a disc with a ring around it.
///   off:        surfaceAlt, tinted outline, glyph primary
///   connecting: surfaceAlt, glyph warning, a turning arc
///   connected:  success disc, on-colour glyph, a faint success ring; one pulse on arrival
///   error:      surfaceAlt, glyph and ring error
class PowerButton extends StatefulWidget {
  const PowerButton({super.key, required this.state, required this.on, required this.label, required this.value, this.onTap, this.size = Sizes.disc});
  final String state; // the service's state
  final bool on; // the button turns the tunnel off
  final String label, value; // the action, and the state, for screen readers
  final VoidCallback? onTap;
  final double size;

  @override
  State<PowerButton> createState() => _PowerButtonState();
}

class _PowerButtonState extends State<PowerButton> with TickerProviderStateMixin {
  late final _spin = AnimationController(vsync: this, duration: Motion.spinner);
  late final _pulse = AnimationController(vsync: this, duration: Motion.pulse);
  bool _down = false;

  bool get _moving => widget.state == 'connecting' || widget.state == 'reconnecting';

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _animate();
  }

  @override
  void didUpdateWidget(PowerButton old) {
    super.didUpdateWidget(old);
    if (widget.state == 'connected' && old.state != 'connected') {
      HapticFeedback.mediumImpact();
      if (!Motion.reduced(context)) _pulse.forward(from: 0);
    }
    _animate();
  }

  void _animate() {
    if (_moving && !Motion.reduced(context)) {
      if (!_spin.isAnimating) _spin.repeat();
    } else {
      _spin.stop();
    }
  }

  @override
  void dispose() {
    _spin.dispose();
    _pulse.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = Palette.of(context);
    final reduced = Motion.reduced(context);
    final fade = reduced ? Motion.reducedFade : Motion.state;
    final (disc, glyph, ring, border) = switch (widget.state) {
      'connected' => (p.success, p.onColour, p.success.withValues(alpha: 0.24), Colors.transparent),
      'connecting' || 'reconnecting' => (p.surfaceAlt, p.warning, p.warning, Colors.transparent),
      'error' => (p.surfaceAlt, p.error, p.error, Colors.transparent),
      _ => (p.surfaceAlt, p.primary, Colors.transparent, p.primary.withValues(alpha: 0.5)),
    };
    final ringWidth = widget.size / Sizes.disc * Sizes.ring;
    final gap = widget.size / Sizes.disc * Sizes.ringGap;
    final outer = widget.size + 2 * (gap + ringWidth);
    // While connecting: an arc that turns, or with less motion a still ring.
    final arc = _moving && !reduced ? 270.0 : 360.0;

    return Semantics(
      button: true,
      label: widget.label,
      value: widget.value,
      enabled: widget.onTap != null,
      excludeSemantics: true,
      onTap: widget.onTap,
      child: SizedBox.square(
        dimension: outer,
        child: Stack(
          alignment: Alignment.center,
          children: [
            // The pulse: one ring that grows and fades as the tunnel comes up.
            AnimatedBuilder(
              animation: _pulse,
              builder: (_, _) {
                if (!_pulse.isAnimating) return const SizedBox.shrink();
                final v = Curves.easeOut.transform(_pulse.value);
                return Transform.scale(
                  scale: 1 + 0.12 * v,
                  child: Container(
                    width: outer,
                    height: outer,
                    decoration: BoxDecoration(shape: BoxShape.circle, color: p.success.withValues(alpha: 0.24 * (1 - v))),
                  ),
                );
              },
            ),
            RotationTransition(
              turns: _spin,
              child: TweenAnimationBuilder<Color?>(
                tween: ColorTween(end: ring),
                duration: fade,
                curve: Curves.easeInOutCubic,
                builder: (_, c, _) => CustomPaint(
                  size: Size.square(outer),
                  painter: _Ring(color: c ?? ring, width: ringWidth, sweep: arc),
                ),
              ),
            ),
            GestureDetector(
              onTapDown: widget.onTap == null ? null : (_) => setState(() => _down = true),
              onTapUp: widget.onTap == null ? null : (_) => setState(() => _down = false),
              onTapCancel: () => setState(() => _down = false),
              onTap: widget.onTap,
              child: AnimatedScale(
                scale: _down && !reduced ? 0.96 : 1,
                duration: _down ? Motion.press : Motion.fast,
                curve: Motion.standard,
                child: AnimatedContainer(
                  duration: fade,
                  curve: Curves.easeInOutCubic,
                  width: widget.size,
                  height: widget.size,
                  decoration: BoxDecoration(
                    shape: BoxShape.circle,
                    color: disc,
                    border: Border.all(color: border, width: 1.5),
                  ),
                  child: TweenAnimationBuilder<Color?>(
                    tween: ColorTween(end: glyph),
                    duration: fade,
                    builder: (_, c, _) => Icon(Icons.power_settings_new_rounded, size: widget.size * 0.44, color: c),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _Ring extends CustomPainter {
  _Ring({required this.color, required this.width, required this.sweep});
  final Color color;
  final double width, sweep;

  @override
  void paint(Canvas canvas, Size size) {
    if (color.a == 0) return;
    final r = Rect.fromLTWH(width / 2, width / 2, size.width - width, size.height - width);
    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = width
      ..strokeCap = StrokeCap.round;
    if (sweep >= 360) {
      canvas.drawOval(r, paint);
    } else {
      canvas.drawArc(r, -pi / 2, sweep * pi / 180, false, paint);
    }
  }

  @override
  bool shouldRepaint(_Ring old) => old.color != color || old.width != width || old.sweep != sweep;
}
