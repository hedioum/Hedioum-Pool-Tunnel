import AppKit
import SwiftUI

/// The design tokens; the phone and Linux app has the same in tokens.dart.
enum Tk {
    /// A colour with a light and a dark value, following the system's appearance.
    private static func pair(_ light: UInt32, _ dark: UInt32) -> Color {
        func ns(_ v: UInt32) -> NSColor {
            NSColor(srgbRed: CGFloat((v >> 16) & 0xFF) / 255, green: CGFloat((v >> 8) & 0xFF) / 255, blue: CGFloat(v & 0xFF) / 255, alpha: 1)
        }
        return Color(nsColor: NSColor(name: nil) { appearance in
            appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? ns(dark) : ns(light)
        })
    }

    static let bg = pair(0xF6F7F9, 0x111418)
    static let surface = pair(0xFFFFFF, 0x1A1E24)
    static let surfaceAlt = pair(0xEEF0F3, 0x232830)
    static let outline = pair(0xD5D9E0, 0x343A44)  // decorative only in dark
    static let text = pair(0x14181F, 0xE8EBF0)
    static let text2 = pair(0x5B6472, 0xA3ACB9)
    static let primary = pair(0x1D5FD1, 0x7FB0FF)
    static let success = pair(0x15803D, 0x4ADE80)
    static let warning = pair(0xB45309, 0xFBBF24)
    static let error = pair(0xC62828, 0xF87171)
    static let onColour = pair(0xFFFFFF, 0x0B1220)
    /// The brand gradient, for the icon and the welcome mark only.
    static let brandTop = Color(red: 0x1D / 255, green: 0x71 / 255, blue: 0xE3 / 255)
    static let brandBottom = Color(red: 0x14 / 255, green: 0x3F / 255, blue: 0x8E / 255)

    /// How strong a state colour is behind a notice: 12% light, 20% dark.
    static func tint(_ c: Color, _ scheme: ColorScheme) -> Color { c.opacity(scheme == .dark ? 0.20 : 0.12) }

    // Spacing on a 4 point grid; the panel's own padding is 16.
    static let xs: CGFloat = 4, s: CGFloat = 8, m: CGFloat = 12, l: CGFloat = 16, xl: CGFloat = 20, xxl: CGFloat = 24, xxxl: CGFloat = 32

    // Radii: chips and inputs 8, buttons and notices 12, cards and the QR code 16.
    static let rChip: CGFloat = 8, rControl: CGFloat = 12, rCard: CGFloat = 16

    // Sizes.
    static let button: CGFloat = 48, row: CGFloat = 44, dot: CGFloat = 10, icon: CGFloat = 20, mark: CGFloat = 16
    static let disc: CGFloat = 96, ring: CGFloat = 3, ringGap: CGFloat = 7  // 116 across

    // Durations in seconds.
    static let press = 0.1, fast = 0.16, base = 0.24, state = 0.3, pulse = 0.6, spinner = 1.2, reducedFade = 0.15
}

/// Type roles, 2 points below the phone's; never under 12.
enum Role {
    case display, title, heading, body, label, caption, mono

    var size: CGFloat {
        switch self {
        case .display: return 26
        case .title: return 20
        case .heading: return 15
        case .body: return 13
        case .label, .caption, .mono: return 12
        }
    }

    var weight: Font.Weight {
        switch self {
        case .display, .title, .heading: return .semibold
        case .label: return .medium
        default: return .regular
        }
    }

    var style: Font.TextStyle {
        switch self {
        case .display: return .largeTitle
        case .title: return .title2
        case .heading: return .headline
        case .body: return .body
        case .label: return .callout
        case .caption, .mono: return .caption
        }
    }
}

extension Font {
    /// A role in Vazirmatn for Persian, the system font otherwise; it grows with the
    /// user's text size. Codes and tokens are always monospaced.
    static func h(_ role: Role, persian: Bool = false) -> Font {
        if role == .mono { return .system(size: role.size, design: .monospaced) }
        if persian { return .custom("Vazirmatn", size: role.size, relativeTo: role.style).weight(role.weight) }
        return .system(size: role.size, weight: role.weight)
    }
}

/// Sets a role's font in the current language: right to left means Persian.
struct HFont: ViewModifier {
    let role: Role
    @Environment(\.layoutDirection) private var direction
    func body(content: Content) -> some View { content.font(.h(role, persian: direction == .rightToLeft)) }
}

extension View {
    func h(_ role: Role) -> some View { modifier(HFont(role: role)) }

    /// A card: surface on the page, a thin outline, no shadow.
    func card(padding: CGFloat = Tk.m) -> some View {
        self.padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: Tk.rCard).fill(Tk.surface))
            .overlay(RoundedRectangle(cornerRadius: Tk.rCard).stroke(Tk.outline))
    }
}

/// The filled button: 48 high, corners of 12.
struct FilledStyle: ButtonStyle {
    var colour = Tk.primary
    @Environment(\.isEnabled) private var enabled
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .h(.label)
            .foregroundStyle(Tk.onColour)
            .frame(maxWidth: .infinity, minHeight: Tk.button)
            .background(RoundedRectangle(cornerRadius: Tk.rControl).fill(colour.opacity(enabled ? (configuration.isPressed ? 0.85 : 1) : 0.4)))
            .contentShape(Rectangle())
    }
}

/// The outlined button: same size, an outline and the primary colour.
struct OutlinedStyle: ButtonStyle {
    var colour = Tk.primary
    @Environment(\.isEnabled) private var enabled
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .h(.label)
            .foregroundStyle(enabled ? colour : Tk.text2)
            .frame(maxWidth: .infinity, minHeight: Tk.button)
            .background(RoundedRectangle(cornerRadius: Tk.rControl).fill(configuration.isPressed ? Tk.surfaceAlt : Color.clear))
            .overlay(RoundedRectangle(cornerRadius: Tk.rControl).stroke(Tk.outline))
            .contentShape(Rectangle())
    }
}
