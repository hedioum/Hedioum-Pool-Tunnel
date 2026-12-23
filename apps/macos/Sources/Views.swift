import AppKit
import SwiftUI

enum Page: String { case main, add, server, settings, share, users, route }

private struct HeightKey: PreferenceKey {
    static let defaultValue: CGFloat = 0
    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) { value = max(value, nextValue()) }
}

/// As tall as its content, but scrolls where the screen is too small for it.
struct Fitted<Content: View>: View {
    var limit = (NSScreen.main?.visibleFrame.height ?? 800) - 40
    @ViewBuilder let content: Content
    @State private var height: CGFloat = 300

    var body: some View {
        ScrollView {
            content.background(GeometryReader { Color.clear.preference(key: HeightKey.self, value: $0.size.height) })
        }
        .scrollDisabled(height <= limit)
        .frame(height: min(height, limit))
        .onPreferenceChange(HeightKey.self) { h in if h > 0 { height = h } }
    }
}

struct Panel: View {
    @ObservedObject var model: Model
    @AppStorage("language") private var language = Locale.preferredLanguages.first?.hasPrefix("fa") == true ? "fa" : "en"
    @State var page = Page.main
    var fitted = true  // false: full length, for pictures

    private var t: T { T(lang: Lang(rawValue: language) ?? .en) }

    var body: some View {
        if fitted { Fitted { pages }.frame(width: 320).background(Tk.bg) } else { pages.background(Tk.bg) }
    }

    private var pages: some View {
        Group {
            switch page {
            case .main: MainPage(model: model, t: t, page: $page, language: $language)
            case .add: AddPage(model: model, t: t, page: $page)
            case .server: ServerPage(model: model, t: t, page: $page)
            case .share: SharePage(model: model, t: t, page: $page)
            case .users: UsersPage(model: model, t: t, page: $page)
            case .route: RoutePage(model: model, t: t, page: $page)
            case .settings: SettingsPage(model: model, t: t, page: $page, language: $language)
            }
        }
        .padding(Tk.l)
        .frame(width: 320)
        .fixedSize(horizontal: false, vertical: true)
        .h(.body)
        .foregroundStyle(Tk.text)
        .tint(Tk.primary)
        .environment(\.layoutDirection, t.lang == .fa ? .rightToLeft : .leftToRight)
    }
}

/// The two languages as a two-part switch, each written in its own language.
struct LanguageSwitch: View {
    @Binding var language: String
    var body: some View {
        Picker("", selection: $language) {
            Text("فارسی").tag("fa")
            Text("English").tag("en")
        }
        .pickerStyle(.segmented).labelsHidden().fixedSize()
        .accessibilityLabel("Language / زبان")
    }
}

enum NoticeKind { case error, warning, info }

/// A message with a tint and an icon: an error, a warning, or information.
struct Notice: View {
    let text: String
    var kind = NoticeKind.warning
    var icon: String?
    var action: String?
    var onAction: (() -> Void)?
    var onDismiss: (() -> Void)?
    var dismissLabel = "Close"
    @Environment(\.colorScheme) private var scheme

    private var colour: Color {
        switch kind {
        case .error: return Tk.error
        case .warning: return Tk.warning
        case .info: return Tk.primary
        }
    }

    private var glyph: String {
        icon ?? {
            switch kind {
            case .error: return "exclamationmark.circle"
            case .warning: return "exclamationmark.triangle"
            case .info: return "info.circle"
            }
        }()
    }

    var body: some View {
        HStack(alignment: .top, spacing: Tk.m) {
            Image(systemName: glyph).foregroundStyle(colour).font(.system(size: 15)).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: Tk.s) {
                Text(text).h(.label).fontWeight(.regular).lineSpacing(3)
                    .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                if let action, let onAction {
                    Button(action, action: onAction).buttonStyle(.borderless).h(.label)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if let onDismiss {
                Button(action: onDismiss) { Image(systemName: "xmark").foregroundStyle(Tk.text2) }
                    .buttonStyle(.borderless).accessibilityLabel(dismissLabel)
            }
        }
        .padding(Tk.m)
        .background(RoundedRectangle(cornerRadius: Tk.rControl).fill(Tk.tint(colour, scheme)))
        .accessibilityElement(children: .contain)
    }
}

/// Secondary text.
struct Note: View {
    let text: String
    init(_ text: String) { self.text = text }
    var body: some View {
        Text(text).h(.caption).foregroundStyle(Tk.text2).fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// A settings section: a small header above a card of rows.
struct SettingsGroup<Content: View>: View {
    let title: String
    @ViewBuilder let content: Content
    var body: some View {
        VStack(alignment: .leading, spacing: Tk.s) {
            Text(title).h(.caption).fontWeight(.semibold).foregroundStyle(Tk.text2).padding(.horizontal, Tk.xs)
            VStack(alignment: .leading, spacing: Tk.m) { content }.card()
        }
    }
}

struct Header: View {
    let title: String
    let t: T
    @Binding var page: Page
    var back = Page.main
    var body: some View {
        HStack {
            Button { page = back } label: { Image(systemName: "chevron.backward").frame(width: 28, height: 28).contentShape(Rectangle()) }
                .buttonStyle(.borderless)
                .accessibilityLabel(t("Back", "بازگشت"))
            Text(title).h(.heading)
            Spacer()
        }
    }
}

/// The brand mark: the shield with an H, in the brand gradient.
struct BrandMark: View {
    var size: CGFloat = 72
    var body: some View {
        ZStack {
            Image(systemName: "shield.fill").font(.system(size: size * 0.9))
                .foregroundStyle(LinearGradient(colors: [Tk.brandTop, Tk.brandBottom], startPoint: .top, endPoint: .bottom))
            Text("H").font(.system(size: size * 0.38, weight: .bold)).foregroundStyle(.white).offset(y: -size * 0.03)
        }
        .frame(width: size, height: size)
        .environment(\.layoutDirection, .leftToRight)
        .accessibilityHidden(true)
    }
}

/// Presses in a little, unless the user asked for less motion.
struct PressStyle: ButtonStyle {
    @Environment(\.accessibilityReduceMotion) private var reduce
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed && !reduce ? 0.96 : 1)
            .animation(.easeOut(duration: configuration.isPressed ? Tk.press : Tk.fast), value: configuration.isPressed)
    }
}

/// The connect button: a disc with a ring around it.
///   off:        surfaceAlt, tinted outline, glyph primary
///   connecting: surfaceAlt, glyph warning, a turning arc
///   connected:  success disc, on-colour glyph, a faint success ring; one pulse on arrival
///   error:      surfaceAlt, glyph and ring error
struct PowerButton: View {
    let state: String
    let label: String
    let value: String
    let action: () -> Void
    @Environment(\.accessibilityReduceMotion) private var reduce
    @State private var spin = false
    @State private var pulse: CGFloat = 0  // 0..1 while the pulse runs

    private var moving: Bool { state == "connecting" || state == "reconnecting" }
    private var outer: CGFloat { Tk.disc + 2 * (Tk.ringGap + Tk.ring) }

    private var colours: (disc: Color, glyph: Color, ring: Color, border: Color) {
        switch state {
        case "connected": return (Tk.success, Tk.onColour, Tk.success.opacity(0.24), .clear)
        case "connecting", "reconnecting": return (Tk.surfaceAlt, Tk.warning, Tk.warning, .clear)
        case "error": return (Tk.surfaceAlt, Tk.error, Tk.error, .clear)
        default: return (Tk.surfaceAlt, Tk.primary, .clear, Tk.primary.opacity(0.5))
        }
    }

    private func turn() {
        if moving && !reduce {
            spin = false
            withAnimation(.linear(duration: Tk.spinner).repeatForever(autoreverses: false)) { spin = true }
        } else {
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) { spin = false }
        }
    }

    var body: some View {
        let c = colours
        let fade = Animation.easeInOut(duration: reduce ? Tk.reducedFade : Tk.state)
        Button(action: action) {
            ZStack {
                Circle().fill(Tk.success.opacity(0.24 * (1 - pulse)))
                    .scaleEffect(1 + 0.12 * pulse)
                    .opacity(pulse > 0 ? 1 : 0)
                Circle()
                    .trim(from: 0, to: moving && !reduce ? 0.75 : 1)
                    .stroke(c.ring, style: StrokeStyle(lineWidth: Tk.ring, lineCap: .round))
                    .rotationEffect(.degrees(spin ? 270 : -90))
                    .padding(Tk.ring / 2)
                Circle().fill(c.disc)
                    .overlay(Circle().stroke(c.border, lineWidth: 1.5))
                    .frame(width: Tk.disc, height: Tk.disc)
                Image(systemName: "power")
                    .font(.system(size: Tk.disc * 0.44 * 0.75, weight: .semibold))
                    .foregroundStyle(c.glyph)
            }
            .frame(width: outer, height: outer)
            .contentShape(Circle())
            .animation(fade, value: state)
        }
        .buttonStyle(PressStyle())
        .accessibilityLabel(label)
        .accessibilityValue(value)
        .onAppear(perform: turn)
        .onChange(of: moving) { _ in turn() }
        .onChange(of: state) { s in
            guard s == "connected" else { return }
            NSHapticFeedbackManager.defaultPerformer.perform(.levelChange, performanceTime: .now)
            guard !reduce else { return }
            pulse = 0.001
            withAnimation(.easeOut(duration: Tk.pulse)) { pulse = 1 }
            DispatchQueue.main.asyncAfter(deadline: .now() + Tk.pulse) { pulse = 0 }
        }
    }
}

struct MainPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @Binding var language: String
    @AppStorage("details") private var details = false
    @AppStorage("speedConfirmed") private var speedConfirmed = false
    @AppStorage("dismissedUpdate") private var dismissedUpdate = ""
    @State private var askSpeed = false
    @Environment(\.accessibilityReduceMotion) private var reduce
    @Environment(\.colorScheme) private var scheme

    private var s: Status { model.status }
    private var connected: Bool { s.state == "connected" }

    var body: some View {
        VStack(spacing: Tk.m) {
            switch model.service {
            case .unknown: ProgressView().frame(height: 80)
            case .missing, .outdated: setup
            case .ready: s.servers.isEmpty ? AnyView(welcome) : AnyView(connection)
            }
            if let m = model.message { Notice(text: m, kind: .error, onDismiss: { model.message = nil }, dismissLabel: t("Close", "بستن")) }
            Divider()
            HStack {
                if model.service == .ready {
                    Button { page = .settings } label: { Label(t("Settings", "تنظیمات"), systemImage: "gearshape") }
                } else {
                    Button { model.saveReport() } label: { Label(t("Save report", "ذخیره‌ی گزارش"), systemImage: "doc.text") }
                }
                Spacer()
                Button(t("Quit", "خروج")) { model.quit() }
            }
            .buttonStyle(.borderless)
            .disabled(model.busy)
        }
    }

    private var setup: some View {
        VStack(spacing: Tk.m) {
            BrandMark(size: 56)
            Text(model.service == .outdated ? t("Update the Hedioum service", "به‌روزرسانی سرویس هدیوم") : t("One-time setup", "راه‌اندازی، فقط یک بار"))
                .h(.heading)
            Text(t("To carry the traffic of every app, Hedioum installs a small background service. macOS will ask for your password.",
                   "برای عبور دادن ترافیک همه‌ی برنامه‌ها، هدیوم یک سرویس کوچک پس‌زمینه نصب می‌کند. مک رمز شما را می‌پرسد."))
                .h(.label).fontWeight(.regular).foregroundStyle(Tk.text2)
                .multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
            Button { model.install() } label: {
                Text(model.busy ? t("Installing…", "در حال نصب…") : model.service == .outdated ? t("Update", "به‌روزرسانی") : t("Install", "نصب"))
            }
            .buttonStyle(FilledStyle()).keyboardShortcut(.defaultAction).disabled(model.busy)
        }
    }

    private var welcome: some View {
        VStack(spacing: Tk.m) {
            LanguageSwitch(language: $language)
            BrandMark().padding(.top, Tk.s)
            Text(t("Connect to your server", "اتصال به سرور شما")).h(.title)
            Text(t("You need a server outside Iran.", "به یک سرور خارج از ایران نیاز دارید."))
                .foregroundStyle(Tk.text2).multilineTextAlignment(.center)
            VStack(spacing: Tk.s) {
                Button { page = .add } label: { Text(t("I have a Hedioum server", "سرور هدیوم دارم")) }
                    .buttonStyle(FilledStyle()).keyboardShortcut(.defaultAction)
                Text(t("Someone sent you a text or QR code", "کسی برایتان متن یا کد QR فرستاده"))
                    .h(.caption).foregroundStyle(Tk.text2).multilineTextAlignment(.center)
            }
            .padding(.top, Tk.s)
            VStack(spacing: Tk.s) {
                Button { page = .server } label: { Text(t("Set up a new server", "سرور جدید بساز")) }
                    .buttonStyle(OutlinedStyle())
                Text(t("You rented a VPS; Hedioum installs itself in a few minutes", "سرور مجازی خریده‌اید؛ هدیوم خودش در چند دقیقه نصب می‌شود"))
                    .h(.caption).foregroundStyle(Tk.text2).multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    // MARK: connected or not

    @ViewBuilder private var banner: some View {
        if let u = s.update, u.enabled, u.available, let v = u.version, dismissedUpdate != v {
            let working = ["downloading", "installing", "checking"].contains(u.state ?? "")
            HStack(spacing: Tk.s) {
                Image(systemName: "arrow.down.circle").foregroundStyle(u.critical == true ? Tk.warning : Tk.primary)
                Text(u.state == "downloading" && (u.progress ?? 0) > 0
                     ? t.updateReady(v) + " · " + t.ltr("\(u.progress ?? 0)%") : t.updateReady(v))
                    .h(.label).fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
                Button(working ? t("Updating…", "در حال به‌روزرسانی…") : t("Update", "به‌روزرسانی")) {
                    Task { await model.send(["update-install"]) }
                }
                .buttonStyle(.borderless).disabled(working || model.busy)
                Button { dismissedUpdate = v } label: { Image(systemName: "xmark").foregroundStyle(Tk.text2) }
                    .buttonStyle(.borderless).accessibilityLabel(t("Close", "بستن"))
            }
            .padding(.horizontal, Tk.m)
            .frame(minHeight: 40)
            .background(RoundedRectangle(cornerRadius: Tk.rControl).fill(Tk.tint(u.critical == true ? Tk.warning : Tk.primary, scheme)))
        }
    }

    private var connection: some View {
        VStack(spacing: Tk.m) {
            banner
            PowerButton(state: s.state, label: t.action(model.isOn), value: t.state(s.state)) { model.toggle() }
                .disabled(model.busy)
            VStack(spacing: 2) {
                Text(t.state(s.state)).h(.title).id(s.state)
                    .transition(.opacity)
                    .animation(.easeInOut(duration: reduce ? Tk.reducedFade : 0.2), value: s.state)
                if !model.isOn && s.state == "disconnected" {
                    Text(t("Click to connect", "برای اتصال کلیک کنید")).h(.caption).foregroundStyle(Tk.text2)
                }
            }
            notices
            serverRow
            // A stack takes at most 10 views before macOS 14: the cards go in a group.
            Group {
                if connected { protection }
                if connected { numbers }
                if let sp = s.speed, connected || sp.running == true { speed(sp) }
                if let ports = s.ports, !ports.isEmpty { more(ports) }
            }
            Text(s.settings.mode == "system"
                 ? t("All apps on this Mac", "همه‌ی برنامه‌های مک")
                 : t("Browsers and apps that use the system proxy", "مرورگرها و برنامه‌هایی که پروکسی سیستم را می‌خوانند"))
                .h(.caption).foregroundStyle(Tk.text2)
        }
        .alert(t("Speed test", "تست سرعت"), isPresented: $askSpeed) {
            Button(t("Start", "شروع")) { speedConfirmed = true; Task { await model.send(["speedtest"]) } }
            Button(t("Cancel", "انصراف"), role: .cancel) {}
        } message: {
            Text(t.speedTestCost)
        }
    }

    @ViewBuilder private var notices: some View {
        if let p = t.problem(s.code, s.error) { Notice(text: p, kind: .error) }
        if let ver = s.activeVer, let text = t.compat(ver.compat) {
            if ver.compat == "update_app" {
                Notice(text: text, kind: .error, action: t("Check for updates", "بررسی به‌روزرسانی"),
                       onAction: { Task { await model.send(["update-check"]) } })
            } else if let srv = s.activeServer, srv.setup == true, !srv.relayOnly {
                Notice(text: text, kind: .error, action: t("Update server", "به‌روزرسانی سرور"),
                       onAction: { model.startUpdate(srv); page = .server })
            } else {
                Notice(text: text + " " + t("Ask the server owner to update it.", "از صاحب سرور بخواهید آن را به‌روز کند."), kind: .error)
            }
        }
        if let v = model.updatedTo {
            Notice(text: t("Hedioum is now version \(v).", "هدیوم الان نسخه‌ی \(v) است."), kind: .info, onDismiss: { model.updatedTo = nil })
        }
        if let u = s.update, u.offerRollback == true, let to = u.rollback?.to {
            Notice(text: t("The new version has not connected yet. Go back to \(to)?", "نسخه‌ی تازه هنوز وصل نشده است. به نسخه‌ی \(to) برگردید؟"),
                   action: t("Go back", "برگشت"), onAction: { Task { await model.send(["update-rollback"]) } })
        }
        if model.locked && !connected {
            Notice(text: t("The internet is blocked until the tunnel is back. To go online without it, turn Hedioum off.",
                           "اینترنت تا برگشتن تانل بسته است. برای اینترنت بدون تانل، هدیوم را خاموش کنید."), kind: .info)
        } else if s.state == "reconnecting" && !s.settings.killSwitch {
            Notice(text: t("Until the tunnel is back, traffic may leave with your real address.",
                           "تا برگشتن تانل، ممکن است ترافیک با آی‌پی واقعی شما بیرون برود."))
        } else if connected && !model.locked && s.settings.killSwitch && s.settings.mode == "system" {
            Notice(text: t("The kill switch could not start. Save a report and send it.", "قطع خودکار اینترنت فعال نشد. گزارش را ذخیره کنید و بفرستید."), kind: .error)
        }
    }

    /// The server, under the state; add and share beside it.
    private var serverRow: some View {
        HStack(spacing: Tk.s) {
            Image(systemName: "server.rack").foregroundStyle(Tk.primary).accessibilityHidden(true)
            Picker(t("Server", "سرور"), selection: Binding(
                get: { s.active },
                set: { id in if id != s.active { Task { await model.send(["use", id]) } } })
            ) {
                ForEach(s.servers) { Text($0.name).tag($0.id) }
            }
            .labelsHidden()
            Spacer(minLength: 0)
            Button { page = .add } label: { Image(systemName: "plus").frame(width: 28, height: 28).contentShape(Rectangle()) }
                .buttonStyle(.borderless)
                .accessibilityLabel(t("Add server", "افزودن سرور")).help(t("Add server", "افزودن سرور"))
            Button { model.shareUser = nil; page = .share } label: { Image(systemName: "square.and.arrow.up").frame(width: 28, height: 28).contentShape(Rectangle()) }
                .buttonStyle(.borderless)
                .accessibilityLabel(t("Share this server", "اشتراک این سرور")).help(t("Share this server", "اشتراک این سرور"))
            Button { page = .users } label: { Image(systemName: "person.2").frame(width: 28, height: 28).contentShape(Rectangle()) }
                .buttonStyle(.borderless)
                .accessibilityLabel(t("Users of this server", "کاربران این سرور")).help(t("Users of this server", "کاربران این سرور"))
            if s.activeServer?.choosesRoute == true {
                Button { page = .route } label: { Image(systemName: "arrow.triangle.branch").frame(width: 28, height: 28).contentShape(Rectangle()) }
                    .buttonStyle(.borderless)
                    .accessibilityLabel(t("Route to this server", "مسیر تا این سرور")).help(t("Route to this server", "مسیر تا این سرور"))
            }
        }
        .disabled(model.busy)
        .card(padding: Tk.s)
    }

    /// Whether the kill switch protects the user; off is a warning that leads to Settings.
    private var protection: some View {
        let on = s.settings.killSwitch && s.settings.mode == "system"
        return Button { page = .settings } label: {
            HStack(spacing: Tk.s) {
                Image(systemName: on ? "checkmark.shield.fill" : "shield.slash").foregroundStyle(on ? Tk.success : Tk.warning)
                Text(on ? t.protectionOn : t.protectionOff).h(.label).foregroundStyle(on ? Tk.text : Tk.warning)
                    .multilineTextAlignment(.leading).fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
                if s.settings.fastPipes {
                    Circle().fill(Tk.warning).frame(width: Tk.dot, height: Tk.dot)
                        .help(t.aboveSafe).accessibilityLabel(t.aboveSafe)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .card()
    }

    /// Where the exit address is: its flag, its country in the app's language, its city.
    private func location(_ p: Place) -> some View {
        let country = Locale(identifier: t.lang.rawValue).localizedString(forRegionCode: p.country) ?? p.country
        let city = (p.city ?? "").isEmpty ? "" : " · " + t.ltr(p.city ?? "")
        return HStack(spacing: 5) {
            Text(t("Location", "موقعیت")).foregroundStyle(Tk.text2)
            Spacer()
            Text(p.flag).accessibilityHidden(true)
            Text(country + city).fontWeight(.medium).lineLimit(1).truncationMode(.tail).textSelection(.enabled)
        }
        .frame(minHeight: 22)
    }

    /// The server's version, with what this Mac may do about it: update an older one, or
    /// restart it. Both ask for the server's SSH login.
    @ViewBuilder private func version(_ ver: ServerVer) -> some View {
        let outdated = ver.outdated == true
        // The notice at the top already offers this update.
        let noticed = ver.compat == "update_server" && s.activeServer?.setup == true
        let release = ver.release ?? ""
        // Through a relay, say plainly that it is the server, not the relay.
        let relayed = s.route?.relay == true
        // Changes go to the server itself: its own address, never a relay's.
        let acts = s.activeServer.map { !$0.ownAddress.isEmpty && s.manages && !noticed } ?? false
        VStack(alignment: .trailing, spacing: 2) {
            HStack(spacing: 5) {
                Text(t("Server version", "نسخه‌ی سرور")).foregroundStyle(Tk.text2)
                Spacer()
                Text(release.isEmpty ? t("older than 0.12", "قدیمی‌تر از ۰.۱۲") : release)
                    .fontWeight(.medium).monospacedDigit().textSelection(.enabled)
                    .foregroundStyle(outdated ? Tk.warning : Tk.text)
                    .environment(\.layoutDirection, .leftToRight)
                if let srv = s.activeServer, !srv.ownAddress.isEmpty, s.manages, !noticed {
                    Button(relayed ? (outdated ? t("Update server", "به‌روزرسانی سرور") : t("Restart server", "ری‌استارت سرور"))
                           : (outdated ? t("Update", "به‌روزرسانی") : t("Restart", "ری‌استارت"))) {
                        model.startUpdate(srv, restart: !outdated)
                        page = .server
                    }
                    .buttonStyle(.link).disabled(model.busy)
                }
            }
            .frame(minHeight: 22)
            if outdated && !s.manages {
                Text(t("Ask the server owner to update it.", "از صاحب سرور بخواهید آن را به‌روز کند.")).h(.caption).foregroundStyle(Tk.text2)
            }
            if acts && relayed {
                Text(t("This acts on the server itself, not on the relay.", "این کار روی خود سرور انجام می‌شود، نه روی رله.")).h(.caption).foregroundStyle(Tk.text2)
            }
            if s.activeServer?.relayOnly == true && s.manages {
                Text(t("This connection has relays only. The owner updates and restarts the server over its direct route.",
                       "این اتصال فقط رله دارد. صاحب سرور، سرور را از مسیر مستقیم به‌روز یا ری‌استارت می‌کند.")).h(.caption).foregroundStyle(Tk.text2)
            }
        }
    }

    private func tile(_ label: String, _ perSecond: Double, _ icon: String) -> some View {
        let parts = bytes(perSecond).split(separator: " ").map(String.init)
        return VStack(alignment: .leading, spacing: 2) {
            Label(label, systemImage: icon).h(.caption).foregroundStyle(Tk.text2)
            HStack(alignment: .firstTextBaseline, spacing: 3) {
                Text(parts.first ?? "").font(.system(size: 20, weight: .semibold)).monospacedDigit()
                Text((parts.count > 1 ? parts[1] : "") + "/s").h(.caption).foregroundStyle(Tk.text2)
            }
            .environment(\.layoutDirection, .leftToRight)
        }
        .padding(Tk.s)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: Tk.rControl).fill(Tk.surfaceAlt))
        .accessibilityElement(children: .combine)
    }

    private var numbers: some View {
        VStack(spacing: Tk.xs) {
            HStack(spacing: Tk.s) {
                tile(t("Download", "دانلود"), model.down, "arrow.down")
                tile(t("Upload", "آپلود"), model.up, "arrow.up")
            }
            .padding(.bottom, Tk.xs)
            if let p = s.place { location(p) }
            row(t("Exit address", "آی‌پی خروجی"), s.exitIp ?? "—")
            if let r = s.route, s.activeServer?.hasRelays == true { row(t("Route", "مسیر"), t.route(r), ltr: false) }
            if let d = s.activeServer?.domain { domain(d) }
            if let v = s.serverVersion { version(v) }
            // A stack takes at most 10 views before macOS 14.
            Group {
                // Through a relay the pipes end at the relay: both legs, each named for what it is.
                if s.route?.relay == true {
                    row(t("Ping to relay", "پینگ تا رله"), t.ms(s.ping?.relay), warn: (s.ping?.relay ?? 0) > 800)
                    row(t("Ping to server via relay", "پینگ تا سرور از راه رله"), t.ms(s.ping?.server), warn: (s.ping?.server ?? 0) > 800)
                } else {
                    row(t("Ping to server", "پینگ تا سرور"), t.ms(s.ping?.server), warn: (s.ping?.server ?? 0) > 800)
                }
                row(t("Ping through tunnel", "پینگ از داخل تانل"), t.ms(s.ping?.real), warn: (s.ping?.real ?? 0) > 800)
                    .help(t("To a website and back, through the tunnel", "تا یک سایت و برگشت، از داخل تانل"))
                row(t("Traffic", "مصرف"), "↓ \(bytes(Double(s.rx)))   ↑ \(bytes(Double(s.tx)))")
                row(t("Connections", "اتصال‌ها"), "\(s.pipes)")
                if let since = s.since { row(t("Time", "مدت"), duration(since)) }
            }
        }
        .card()
    }

    private func domain(_ name: String) -> some View {
        VStack(alignment: .trailing, spacing: 2) {
            HStack(spacing: 5) {
                Text(t("Domain", "دامنه")).foregroundStyle(Tk.text2)
                Spacer()
                if s.cert == "valid" {
                    Image(systemName: "lock.fill").foregroundStyle(Tk.success).accessibilityLabel(t("Valid certificate", "گواهی معتبر"))
                }
                Text(name).lineLimit(1).truncationMode(.middle).textSelection(.enabled).environment(\.layoutDirection, .leftToRight)
            }
            if s.cert == "invalid" {
                Text(t("No valid certificate yet", "هنوز گواهی معتبر ندارد")).h(.caption).foregroundStyle(Tk.warning)
            }
        }
    }

    private func colour(_ state: String) -> Color {
        switch state {
        case "up": return Tk.success
        case "ready": return Tk.text2
        case "unstable": return Tk.warning
        case "down": return Tk.error
        default: return Tk.outline
        }
    }

    @ViewBuilder private func dot(_ state: String) -> some View {
        if state == "ready" {
            Circle().strokeBorder(Tk.text2, lineWidth: 1.5).frame(width: Tk.dot, height: Tk.dot)
        } else {
            Circle().fill(colour(state)).frame(width: Tk.dot, height: Tk.dot)
        }
    }

    private func more(_ ports: [PortStatus]) -> some View {
        let ok = ports.filter { $0.state == "up" || $0.state == "ready" }.count
        let allDown = ports.allSatisfy { $0.state == "down" }
        return VStack(spacing: Tk.s) {
            Button { details.toggle() } label: {
                HStack {
                    Text(t("Details", "جزئیات")).h(.heading)
                    Spacer()
                    Text(t.portsOk(ok, ports.count)).h(.caption).foregroundStyle(allDown ? Tk.error : Tk.text2)
                    Image(systemName: details ? "chevron.up" : "chevron.down").foregroundStyle(Tk.text2)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            HStack(spacing: 3) {
                ForEach(ports) { p in Capsule().fill(colour(p.state)).frame(height: 6) }
            }
            .accessibilityHidden(true)
            if details {
                VStack(spacing: Tk.xs) {
                    row(t("Reconnected", "اتصال دوباره"), s.reconnects == 1 ? t("once", "۱ بار") : t("\(s.reconnects ?? 0) times", "\(t.n(s.reconnects ?? 0)) بار"))
                    if let d = s.lastDrop { row(t("Last drop", "آخرین قطعی"), clock(d)) }
                    if let rx = s.rxPackets, let tx = s.txPackets {
                        row(t("Packets", "پکت‌ها"), "↓ \(rx.formatted())   ↑ \(tx.formatted())")
                    }
                    Divider()
                    ForEach(ports) { p in
                        HStack(alignment: .firstTextBaseline, spacing: Tk.s) {
                            dot(p.state)
                            Text(t.mimic(p.mimic)).h(.label).lineLimit(1).frame(maxWidth: .infinity, alignment: .leading)
                            Text(String(p.port)).h(.caption).foregroundStyle(Tk.text2).monospacedDigit()
                                .frame(width: 56, alignment: .trailing).environment(\.layoutDirection, .leftToRight)
                            Text(t.port(p)).h(.caption).foregroundStyle(p.state == "down" ? Tk.error : Tk.text2)
                                .frame(width: 96, alignment: .leading).fixedSize(horizontal: false, vertical: true)
                        }
                        .accessibilityElement(children: .combine)
                    }
                    if allDown {
                        Note(t("No port answers: this points to the server or your internet, not to one blocked port.",
                               "هیچ پورتی جواب نمی‌دهد: مشکل از سرور یا اینترنت شماست، نه فیلتر شدن یک پورت."))
                    }
                    HStack(spacing: Tk.s) {
                        Button(s.probing == true ? t("Testing…", "در حال تست…") : t("Test all ports", "تست همه‌ی پورت‌ها")) {
                            Task { await model.send(["probe"]) }
                        }
                        .buttonStyle(OutlinedStyle())
                        .disabled(model.busy || s.probing == true || !connected)
                        speedButton
                    }
                }
            }
        }
        .card()
    }

    /// A speed test makes heavy traffic, so not more than once every few minutes.
    private var speedResting: Bool { speedWait > 0 }

    /// Seconds until the next speed test may start; 0 = now.
    private var speedWait: Int {
        guard let d = s.speed?.done else { return 0 }
        return min(180, max(0, Int(d) + 180 - Int(Date().timeIntervalSince1970)))
    }

    @ViewBuilder private var speedButton: some View {
        if s.speed?.running == true {
            Button(t("Stop", "توقف")) { Task { await model.send(["speedtest-stop"]) } }
                .buttonStyle(OutlinedStyle()).disabled(model.busy)
        } else {
            Button(t("Speed test", "تست سرعت")) {
                if speedConfirmed { Task { await model.send(["speedtest"]) } } else { askSpeed = true }
            }
            .buttonStyle(OutlinedStyle())
            .disabled(model.busy || !connected || speedResting)
        }
    }

    /// One side of the speed test: download large, upload below it.
    private func figure(_ label: String, _ sp: SpeedTest, _ down: Double?, _ up: Double?, _ downPhase: String, _ upPhase: String) -> some View {
        let running = sp.running == true
        let dv: Double = down ?? 0
        var d = "—"
        if running && sp.phase == downPhase && dv <= 0 {
            d = "…"
        } else if dv > 0 {
            d = String(format: dv >= 100 ? "%.0f" : "%.1f", dv)
        }
        let u: String = running && sp.phase == upPhase && (up ?? 0) <= 0 ? "…" : t.mbit(up)
        return VStack(alignment: .leading, spacing: 2) {
            Text(label).h(.caption).foregroundStyle(Tk.text2)
            HStack(alignment: .firstTextBaseline, spacing: 3) {
                Text(d).font(.system(size: 26, weight: .semibold)).monospacedDigit()
                Text("Mbit/s ↓").h(.caption).foregroundStyle(Tk.text2)
            }
            .environment(\.layoutDirection, .leftToRight)
            Text("↑ " + u).h(.caption).foregroundStyle(Tk.text2).monospacedDigit().environment(\.layoutDirection, .leftToRight)
        }
        .padding(Tk.s)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: Tk.rControl).fill(Tk.surfaceAlt))
        .accessibilityElement(children: .combine)
    }

    private func speed(_ sp: SpeedTest) -> some View {
        let running = sp.running == true
        let line = sp.lineDown ?? 0, tunnel = sp.tunnelDown ?? 0
        let share: Double? = line > 0 && tunnel > 0 ? min(tunnel / line, 1) : nil
        return VStack(alignment: .leading, spacing: Tk.s) {
            Text(t("Speed test", "تست سرعت")).h(.heading)
            HStack(spacing: Tk.s) {
                figure(t("Line to server", "خط تا سرور"), sp, sp.lineDown, sp.lineUp, "line_down", "line_up")
                figure(t("Through tunnel", "از داخل تانل"), sp, sp.tunnelDown, sp.tunnelUp, "tunnel_down", "tunnel_up")
            }
            if running {
                ProgressView().progressViewStyle(.linear)
                Text(t.speedPhase(sp.phase)).h(.label).foregroundStyle(Tk.text2)
            } else if let share {
                ProgressView(value: share).progressViewStyle(.linear).tint(Tk.primary)
                    .animation(reduce ? nil : .easeOut(duration: Tk.pulse), value: share)
                Text(t.verdict(Int((share * 100).rounded()))).h(.label)
            }
            if let p = t.speedProblem(sp) { Notice(text: p) }
            Note(t.speedHelp)
            if !running && speedResting { Note(t.speedAgain(speedWait)) }
        }
        .card()
    }

    private func clock(_ at: Int64) -> String {
        Date(timeIntervalSince1970: Double(at)).formatted(date: .omitted, time: .shortened)
    }

    /// A label and its value; ltr: false keeps the value in the page's direction (words,
    /// not an address or a figure).
    private func row(_ name: String, _ value: String, warn: Bool = false, ltr: Bool = true) -> some View {
        let direction: LayoutDirection = ltr || t.lang != .fa ? .leftToRight : .rightToLeft
        return ViewThatFits(in: .horizontal) {
            HStack {
                Text(name).foregroundStyle(Tk.text2)
                Spacer()
                Text(value).fontWeight(.medium).monospacedDigit().textSelection(.enabled).foregroundStyle(warn ? Tk.warning : Tk.text)
                    .environment(\.layoutDirection, direction)
            }
            VStack(alignment: .leading, spacing: 0) {
                Text(name).foregroundStyle(Tk.text2)
                Text(value).fontWeight(.medium).monospacedDigit().textSelection(.enabled).foregroundStyle(warn ? Tk.warning : Tk.text)
                    .environment(\.layoutDirection, direction)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(minHeight: 22)
    }

    private func duration(_ since: Int64) -> String {
        let s = max(0, Int(Date().timeIntervalSince1970) - Int(since))
        return String(format: "%d:%02d:%02d", s / 3600, s / 60 % 60, s % 60)
    }
}

struct AddPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @State private var name = ""
    @State private var token = ""
    @State private var host = ""
    @State private var code = ""
    @State private var wrongCode = false
    @State private var missing: String?

    // A server shared from another device starts with a version byte; tokens start with "ey".
    private var shared: Bool { let k = token.trimmingCharacters(in: .whitespacesAndNewlines); return k.hasPrefix("A") && k.count > 60 }

    // A key from before v0.9: it does not say where the server is.
    private var old: Bool {
        let k = token.trimmingCharacters(in: .whitespacesAndNewlines)
        return k.count == 32 && k.allSatisfy(\.isHexDigit)
    }

    /// Any edit clears what the last Save said: it was about the text before.
    private func edited() {
        wrongCode = false
        missing = nil
        model.message = nil
    }

    private func save() {
        if token.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            missing = t("Paste the token or the shared text first.", "اول توکن یا متن اشتراکی را بچسبانید.")
        } else if shared && code.isEmpty {
            missing = t("Enter the code that came with the text.", "کدی را که همراه متن آمده وارد کنید.")
        } else if old && host.isEmpty {
            missing = t("Enter the server's address.", "آدرس سرور را وارد کنید.")
        } else {
            Task {
                let r = await model.ask(["add", "--name", name] + (old ? ["--host", host] : []) + (shared ? ["--code", code] : []), input: token)
                wrongCode = r?.code == "bad_code"
                if r?.ok == true { page = .main }
            }
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: Tk.m) {
            Header(title: t("Add server", "افزودن سرور"), t: t, page: $page)
            TextField(t("Name (optional)", "نام (اختیاری)"), text: $name).textFieldStyle(.roundedBorder).onChange(of: name) { _ in edited() }
            Text(t("Token, or the text shared from another device", "توکن، یا متنی که از دستگاه دیگر گرفته‌اید")).h(.label)
                .fixedSize(horizontal: false, vertical: true)
            TextEditor(text: $token)
                .font(.h(.mono))
                .environment(\.layoutDirection, .leftToRight)
                .frame(height: 90)
                .overlay(RoundedRectangle(cornerRadius: Tk.rChip).stroke(Tk.outline))
                .onChange(of: token) { _ in edited() }
            Group {
                if shared {
                    TextField(t("Code", "کد"), text: $code).textFieldStyle(.roundedBorder).font(.h(.mono))
                        .environment(\.layoutDirection, .leftToRight)
                        .onChange(of: code) { _ in edited() }
                }
                if old {
                    Note(t("This is an old token. Enter the server's address too.", "این توکن قدیمی است. آدرس سرور را هم وارد کنید."))
                    TextField(t("Server address", "آدرس سرور"), text: $host).textFieldStyle(.roundedBorder).onChange(of: host) { _ in edited() }
                }
            }
            if let missing {
                Notice(text: missing, kind: .error)
            } else if wrongCode {
                Notice(text: t("The code does not open this text. Check both.", "این کد، این متن را باز نمی‌کند. هر دو را بررسی کنید."), kind: .error)
            } else if let m = model.message { Notice(text: m, kind: .error) }
            if model.busy && old { ProgressView(t("Looking for the server's ports…", "پیدا کردن پورت‌های سرور…")).controlSize(.small) }
            HStack {
                Button(t("Paste", "چسباندن")) { token = pasted() ?? token }
                    .help(t("Also reads a copied picture of a QR code", "عکس کپی‌شده‌ی QR را هم می‌خواند"))
                Spacer()
            }
            Button(t("Save", "ذخیره"), action: save)
                .buttonStyle(FilledStyle())
                .keyboardShortcut(.defaultAction)
                .disabled(model.busy)
            Group {
                Divider()
                Button(t("No server yet? Set one up", "هنوز سرور ندارید؟ بسازید")) { page = .server }.buttonStyle(.link)
            }
        }
        .onAppear { model.message = nil }
    }
}

/// Hands the active server to another device: as a new user, as the server's own token,
/// or as the token of a user picked in Users.
struct SharePage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @State private var locked = true
    @State private var own = false
    @State private var text = ""
    @State private var code = ""
    @State private var copied = ""
    @State private var shared = ""

    private var server: Server? { model.status.activeServer }
    private var user: String? { model.shareUser }

    private func load() async {
        text = ""
        code = ""
        copied = ""
        shared = ""
        guard let id = server?.id else { return }
        let want = locked, mine = own
        var req: [String: Any] = ["cmd": "share", "id": id, "plain": !want]
        if let user { req["user"] = user } else if mine { req["owner"] = true }
        let r = await model.ask(request: req)
        guard want == locked, mine == own else { return }
        text = r?.share ?? ""
        code = r?.passcode ?? ""
        shared = r?.shared ?? ""
        if let r, !r.ok { model.message = t.problem(r.code, r.error) }
    }

    private func copyButton(_ title: String, _ value: String) -> some View {
        Button {
            copy(value)
            copied = value
        } label: {
            Label(copied == value ? t("Copied", "کپی شد") : title, systemImage: copied == value ? "checkmark" : "doc.on.doc")
        }
        .buttonStyle(OutlinedStyle())
    }

    var body: some View {
        VStack(alignment: .leading, spacing: Tk.m) {
            if let user {
                Header(title: t("Token of \(user)", "توکن \(user)"), t: t, page: $page, back: .users)
            } else {
                Header(title: t("Share \(server?.name ?? "")", "اشتراک \(server?.name ?? "")"), t: t, page: $page)
                Picker("", selection: $own) {
                    Text(t("A new user", "کاربر جدید")).tag(false)
                    Text(t("My own token", "توکن خودم")).tag(true)
                }
                .pickerStyle(.segmented).labelsHidden().disabled(model.busy)
                if own {
                    Notice(text: t("Full access, like you: whoever adds it connects without limits and can see and change your users. Give it only to someone who manages the server with you.",
                                   "دسترسی کامل، مثل خودتان: هر کس اضافه‌اش کند بدون محدودیت وصل می‌شود و کاربرهای شما را می‌بیند و تغییر می‌دهد. فقط به کسی بدهید که با شما سرور را مدیریت می‌کند."))
                }
            }
            Note(t("On the other device choose “I have a Hedioum server” and paste this text.", "در دستگاه دیگر «سرور هدیوم دارم» را بزنید و این متن را بچسبانید."))
            if !text.isEmpty {
                if let q = QR.image(text) {
                    Image(decorative: q, scale: 1).interpolation(.none).resizable().scaledToFit().frame(width: 190, height: 190)
                        .padding(Tk.m)
                        .background(RoundedRectangle(cornerRadius: Tk.rCard).fill(Color.white))
                        .frame(maxWidth: .infinity)
                        .accessibilityElement().accessibilityLabel(t("QR code", "کد QR"))
                }
                copyButton(t("Copy the text", "کپی متن"), text)
                if !code.isEmpty {
                    Text(code).font(.system(size: 20, weight: .semibold, design: .monospaced)).textSelection(.enabled)
                        .environment(\.layoutDirection, .leftToRight).frame(maxWidth: .infinity)
                    copyButton(t("Copy the code", "کپی کد"), code)
                    Note(t("The text opens only with this code. Send the code another way, for example by phone.", "متن فقط با این کد باز می‌شود. کد را از راه دیگری بفرستید، مثلاً تلفنی."))
                }
            } else if model.busy {
                ProgressView().frame(maxWidth: .infinity, minHeight: 190)
            }
            Toggle(t("Lock with a code", "قفل با کد"), isOn: $locked)
            if !locked {
                Notice(text: t("Anyone who sees this text can use your server.", "هر کس این متن را ببیند می‌تواند از سرور شما استفاده کند."))
            }
            if let m = model.message { Notice(text: m, kind: .error) }
            if !shared.isEmpty {
                Note(t("This is the user \(shared). Limit it, turn it off or remove it under Users of this server.",
                       "این کاربر \(shared) است. در «کاربران این سرور» می‌توانید محدودش کنید، غیرفعالش کنید یا حذفش کنید."))
            } else if !text.isEmpty {
                Note(t("Whoever adds this server keeps access until you change the server's token.", "هر کس این سرور را اضافه کند، تا وقتی توکن سرور را عوض نکنید دسترسی دارد."))
            }
        }
        .task(id: "\(locked) \(own)") { await load() }
    }
}

/// How the active server is reached: the route that works (auto), the server itself, or
/// one relay.
struct RoutePage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @State private var choice: String?

    private var server: Server? { model.status.activeServer }

    var body: some View {
        let current = server?.routeSetting ?? "auto"
        let chosen = choice ?? current
        VStack(alignment: .leading, spacing: Tk.m) {
            Header(title: t("Route to \(server?.name ?? "")", "مسیر تا \(server?.name ?? "")"), t: t, page: $page)
            Picker("", selection: Binding(get: { chosen }, set: { choice = $0 })) {
                ForEach(server?.routeChoices ?? ["auto"], id: \.self) { Text(t.routeChoice($0)).tag($0) }
            }
            .pickerStyle(.radioGroup).labelsHidden().disabled(model.busy)
            Note(t.routeHelp)
            if let m = model.message { Notice(text: m, kind: .error) }
            Button(model.isOn ? t("Save and reconnect", "ذخیره و اتصال دوباره") : t("Save", "ذخیره")) {
                guard let id = server?.id else { return }
                Task { if await model.send(["route", id, chosen]) { page = .main } }
            }
            .buttonStyle(FilledStyle()).keyboardShortcut(.defaultAction).disabled(model.busy || chosen == current)
        }
        .onAppear { model.message = nil }
    }
}

/// The users of the active server: who may connect, with how much traffic, until when,
/// on how many devices. Only the server's own token can see them.
struct UsersPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @State private var users: [ServerUser]?
    @State private var problem: String?
    @State private var problemCode: String?
    @State private var editing: ServerUser?
    @State private var adding = false
    @State private var name = ""
    @State private var quota = ""
    @State private var days = ""
    @State private var devices = ""
    @State private var off = false
    @State private var relays: [String] = []  // the server's relays, by name
    @State private var allRelays = true
    @State private var picked: Set<String> = []
    @State private var error: String?
    @State private var asking: String?  // the action waiting for a yes

    /// The relay picker shows when the server has relays and the user may use them (the
    /// owner's own device user is always on every relay).
    private var picksRelays: Bool { !relays.isEmpty && editing?.routes != "direct" && !(editing?.personal ?? false) }

    private var server: Server? { model.status.activeServer }

    private func admin(_ a: [String: Any]) async -> Response? {
        guard let id = server?.id else { return nil }
        let r = await model.ask(request: ["cmd": "users", "id": id, "admin": a])
        if let r, !r.ok { problem = t.problem(r.code, r.error) } else { problem = nil }
        problemCode = r?.ok == false ? r?.code : nil
        return r
    }

    private func load() async {
        let r = await admin(["op": "list"])
        if let r, r.ok {
            users = r.users ?? []
            relays = r.relays ?? []
        }
    }

    private func size(_ b: Int64) -> String {
        ByteCountFormatter.string(fromByteCount: b, countStyle: .binary)
    }

    private func day(_ d: Date) -> String {
        let f = DateFormatter()
        f.calendar = Calendar(identifier: .gregorian)
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd"
        return f.string(from: d)
    }

    private func state(_ u: ServerUser) -> (String, Color) {
        switch u.state ?? "" {
        case "disabled": return (t("Off", "غیرفعال"), Tk.error)
        case "expired": return (t("Ended", "تمام شده"), Tk.error)
        case "quota": return (t("Traffic used up", "حجم تمام شده"), Tk.error)
        case "devices": return (t("Too many devices", "دستگاه زیاد"), Tk.error)
        default: return (u.online ?? 0) > 0 ? (t("Online", "آنلاین"), Tk.success) : (t("Active", "فعال"), Tk.text2)
        }
    }

    private func details(_ u: ServerUser) -> String {
        var parts = [size(u.used ?? 0) + ((u.quotaBytes ?? 0) > 0 ? " / " + size(u.quotaBytes ?? 0) : "")]
        if let e = u.end { parts.append(t("until \(day(e))", "تا \(day(e))")) }
        if let d = u.maxDevices, d > 0 { parts.append(t("\(u.online ?? 0)/\(d) devices", "\(u.online ?? 0)/\(d) دستگاه")) }
        return parts.joined(separator: "  ·  ")
    }

    private func open(_ u: ServerUser?) {
        error = nil
        asking = nil
        name = u?.name ?? ""
        let q = u?.quotaBytes ?? 0
        quota = q > 0 ? String(format: q % (1 << 30) == 0 ? "%.0f" : "%.1f", Double(q) / Double(1 << 30)) : ""
        days = ""
        devices = (u?.maxDevices ?? 0) > 0 ? "\(u?.maxDevices ?? 0)" : ""
        off = u?.disabled ?? false
        allRelays = u == nil || (u?.allRelays ?? false)
        picked = Set(u?.relayNames ?? [])
        editing = u
        adding = u == nil
    }

    private func save() async {
        let n = name.trimmingCharacters(in: .whitespaces)
        let q = quota.trimmingCharacters(in: .whitespaces), d = days.trimmingCharacters(in: .whitespaces)
        let v = devices.trimmingCharacters(in: .whitespaces)
        guard n.range(of: "^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$", options: .regularExpression) != nil else {
            error = t("Name: English letters and digits, up to 32.", "نام: حروف انگلیسی و عدد، تا ۳۲ نویسه.")
            return
        }
        let gb = Double(q), dd = Int(d), dv = Int(v)
        if (!q.isEmpty && (gb ?? 0) <= 0) || (!d.isEmpty && (dd ?? 0) <= 0) || (!v.isEmpty && (dv ?? 0) <= 0) {
            error = t("Limits are positive numbers, or empty for none.", "محدودیت‌ها عدد مثبت هستند، یا خالی برای بدون محدودیت.")
            return
        }
        var limits: [String: Any] = [
            "quota_bytes": gb.map { Int64($0 * Double(1 << 30)) } ?? 0,
            "max_devices": dv ?? 0,
            "disabled": off,
        ]
        if picksRelays {
            if allRelays { limits["all_relays"] = true } else { limits["relays"] = relays.filter { picked.contains($0) } }
        }
        if adding || !d.isEmpty {
            limits["expires"] = dd.map { ISO8601DateFormatter().string(from: Date().addingTimeInterval(Double($0) * 86400)) } ?? "0001-01-01T00:00:00Z"
        }
        let r = await admin(["op": adding ? "add" : "set", "name": n, "limits": limits])
        guard let r, r.ok else { return }
        let made = adding
        editing = nil
        adding = false
        await load()
        if made { model.shareUser = n; page = .share }
    }

    private func act(_ op: String, _ u: ServerUser) async {
        asking = nil
        let r = await admin(["op": op, "name": u.name])
        guard let r, r.ok else { return }
        editing = nil
        await load()
        // A user of the owner's own device is never handed on: it takes its new key itself.
        if op == "reset_key" && !u.personal { model.shareUser = u.name; page = .share }
    }

    private func field(_ label: String, _ text: Binding<String>, _ hint: String) -> some View {
        VStack(alignment: .leading, spacing: Tk.xs) {
            Text(label).h(.caption).foregroundStyle(Tk.text2)
            TextField(hint, text: text).textFieldStyle(.roundedBorder)
        }
    }

    private func confirm(_ question: String, _ op: String, _ u: ServerUser) -> some View {
        VStack(alignment: .leading, spacing: Tk.s) {
            Text(question).h(.label).fixedSize(horizontal: false, vertical: true)
            HStack {
                Button(t("Cancel", "انصراف")) { asking = nil }.buttonStyle(OutlinedStyle())
                Button(t("Yes", "بله")) { Task { await act(op, u) } }.buttonStyle(FilledStyle())
            }
        }
    }

    @ViewBuilder private var editor: some View {
        let u = editing
        let end = u?.end.map { day($0) } ?? t("no end", "بدون پایان")
        VStack(alignment: .leading, spacing: Tk.m) {
            Text(u?.name ?? t("New user", "کاربر جدید")).h(.heading)
            if adding { field(t("Name (English)", "نام (انگلیسی)"), $name, "ali") }
            field(t("Traffic, GB", "حجم، گیگابایت"), $quota, t("empty: no limit", "خالی: بدون محدودیت"))
            field(u == nil ? t("Days", "روز") : t("Days from today (now: \(end))", "روز از امروز (الان: \(end))"),
                  $days, t("empty: no end", "خالی: بدون پایان"))
            field(t("Devices at once", "دستگاه هم‌زمان"), $devices, t("empty: any number", "خالی: هر تعداد"))
            if picksRelays {
                Toggle(t("Every relay (later ones too)", "همه‌ی رله‌ها (رله‌های بعدی هم)"), isOn: $allRelays)
                if !allRelays {
                    ForEach(relays, id: \.self) { r in
                        Toggle(r, isOn: Binding(get: { picked.contains(r) }, set: { on in if on { picked.insert(r) } else { picked.remove(r) } }))
                            .toggleStyle(.checkbox)
                    }
                }
            }
            if !adding { Toggle(t("Turned off", "غیرفعال"), isOn: $off) }
            if let error { Notice(text: error, kind: .error) }
            HStack {
                Button(t("Cancel", "انصراف")) { editing = nil; adding = false }.buttonStyle(OutlinedStyle())
                Button(adding ? t("Add", "افزودن") : t("Save", "ذخیره")) { Task { await save() } }.buttonStyle(FilledStyle())
            }
            .disabled(model.busy)
            if let u {
                if !u.personal {
                    Button { model.shareUser = u.name; page = .share } label: { Label(t("Show token", "نمایش توکن"), systemImage: "qrcode") }
                        .buttonStyle(OutlinedStyle())
                }
                switch asking ?? "" {
                case "reset_usage": confirm(t("Set \(u.name)'s used traffic back to zero?", "حجم مصرف‌شده‌ی \(u.name) صفر شود؟"), "reset_usage", u)
                case "reset_key": confirm(t("Give \(u.name) a new token? The old one stops working.", "به \(u.name) توکن جدید داده شود؟ توکن قبلی دیگر کار نمی‌کند."), "reset_key", u)
                case "remove":
                    if u.personal {
                        confirm(t("Remove \(u.name)? It is the user one of your own devices uses for the relays; that device makes it again on its next connect.",
                                  "\(u.name) حذف شود؟ این کاربری است که یکی از دستگاه‌های خودت برای رله‌ها می‌سازد؛ آن دستگاه در اتصال بعدی دوباره آن را می‌سازد."), "remove", u)
                    } else {
                        confirm(t("Remove \(u.name)? Their token stops working at once.", "\(u.name) حذف شود؟ توکنش همان لحظه از کار می‌افتد."), "remove", u)
                    }
                default:
                    HStack {
                        Button(t("Reset traffic", "صفر کردن حجم")) { asking = "reset_usage" }.buttonStyle(.borderless)
                        Spacer()
                        Button(t("New token", "توکن جدید")) { asking = "reset_key" }.buttonStyle(.borderless)
                    }
                    Button(t("Remove user", "حذف کاربر")) { asking = "remove" }.buttonStyle(.borderless).foregroundStyle(Tk.error)
                }
            }
        }
        .card()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: Tk.m) {
            Header(title: t("Users of \(server?.name ?? "")", "کاربران \(server?.name ?? "")"), t: t, page: $page)
            Note(t("Each user has a token of their own. Limit it, take it back or remove it here, without changing your own token.",
                   "هر کس توکن خودش را دارد. اینجا می‌توانید محدودش کنید، غیرفعالش کنید یا حذفش کنید، بدون اینکه توکن خودتان عوض شود."))
            if let problem, problemCode == "users_unsupported", let srv = server {
                // On a server older than users every key that works is its own.
                Notice(text: problem, kind: .error, action: t("Update server", "به‌روزرسانی سرور"),
                       onAction: { model.startUpdate(srv); page = .server })
            } else if let problem {
                Notice(text: problem, kind: .error)
            } else if editing != nil || adding {
                editor
            } else if let users {
                if users.isEmpty {
                    Text(t("No users yet.", "هنوز کاربری نیست.")).foregroundStyle(Tk.text2).frame(maxWidth: .infinity, minHeight: 60)
                }
                ForEach(users) { u in
                    Button { open(u) } label: {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(u.name).h(.heading).lineLimit(1).truncationMode(.middle).environment(\.layoutDirection, .leftToRight)
                            if u.personal {
                                Text(t("This owner's device", "دستگاهِ خودِ صاحب سرور")).h(.caption).foregroundStyle(Tk.text2)
                            }
                            Text(state(u).0).h(.label).foregroundStyle(state(u).1)
                            Text(details(u)).h(.caption).foregroundStyle(Tk.text2)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .card()
                }
                Button { open(nil) } label: { Label(t("Add user", "افزودن کاربر"), systemImage: "person.badge.plus") }
                    .buttonStyle(FilledStyle()).disabled(model.busy)
            } else {
                ProgressView().frame(maxWidth: .infinity, minHeight: 120)
            }
        }
        .task { await load() }
    }
}

struct ServerPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page

    var body: some View {
        VStack(alignment: .leading, spacing: Tk.m) {
            Header(title: model.restarting ? t("Restart server", "ری‌استارت سرور")
                   : model.updating ? t("Update server", "به‌روزرسانی سرور") : t("Set up a server", "ساخت سرور"), t: t, page: $page)
                .disabled(model.settingUp)
            switch model.stage {
            case .form: form
            case .checking: working("connect")
            case .hostKey(let key): hostKey(key)
            case .confirm(let found): confirm(found)
            case .running(let step): working(step)
            case .done(let result): done(result)
            }
        }
        .onDisappear { model.resetSetup(leaving: true) }
    }

    private func buttons(_ go: String, _ action: @escaping () -> Void) -> some View {
        HStack(spacing: Tk.s) {
            Button(t("Cancel", "انصراف")) { model.resetSetup() }.buttonStyle(OutlinedStyle())
            Button(go, action: action).buttonStyle(FilledStyle()).keyboardShortcut(.defaultAction)
        }
    }

    @ViewBuilder private var form: some View {
        if let srv = model.tunnelOffer { tunnelConfirm(srv) } else { loginForm }
    }

    /// The change through the tunnel, before it is sent: no login, but a yes.
    @ViewBuilder private func tunnelConfirm(_ srv: Server) -> some View {
        if model.restarting {
            Text(t("Restart Hedioum on this server?", "هدیوم روی این سرور ری‌استارت شود؟")).h(.heading)
            Note(t("Nothing on the server changes. The tunnel drops for a few seconds and comes back by itself.",
                   "چیزی روی سرور تغییر نمی‌کند. تانل چند ثانیه قطع می‌شود و خودش برمی‌گردد."))
        } else {
            Text(t("Update Hedioum on this server?", "هدیوم روی این سرور به‌روز شود؟")).h(.heading)
            if let v = model.status.activeVer?.latest, !v.isEmpty {
                Text(v).monospacedDigit().environment(\.layoutDirection, .leftToRight)
            }
            Note(t("The server downloads this version, checks Hedioum's signature and restarts with it; no login is needed. The tunnel stops for a moment. If the new version does not start, or this app cannot reach it, the server goes back to the old one by itself.",
                   "سرور این نسخه را دانلود می‌کند، امضای هدیوم را بررسی می‌کند و با آن از نو شروع می‌شود؛ ورود به سرور لازم نیست. تانل چند لحظه قطع می‌شود. اگر نسخه‌ی تازه بالا نیاید یا این برنامه به آن نرسد، سرور خودش به نسخه‌ی قبلی برمی‌گردد."))
        }
        if model.relayed {
            Note(t("You are connected through a relay. This goes to the server itself, over its own address; the relay never carries it.",
                   "شما از طریق رله وصل هستید. این کار مستقیم به خود سرور و آدرس خودش می‌رود؛ رله هیچ‌وقت آن را جابه‌جا نمی‌کند."))
        }
        HStack(spacing: Tk.s) {
            Button(t("Cancel", "انصراف")) { page = .main }.buttonStyle(OutlinedStyle())
            Button(model.restarting ? t("Restart", "ری‌استارت") : t("Update server", "به‌روزرسانی سرور")) { model.confirmTunnel() }
                .buttonStyle(FilledStyle()).keyboardShortcut(.defaultAction)
        }
    }

    @ViewBuilder private var loginForm: some View {
        if model.relayFallback {
            Note(t("A relay never carries changes of the server, and the server did not answer on its own address through the tunnel. Log in over SSH to the server's own address below.",
                   "رله هیچ‌وقت تغییرِ سرور را جابه‌جا نمی‌کند و سرور روی آدرس خودش از داخل تانل جواب نداد. با SSH به آدرس خود سرور (پایین) وارد شوید."))
        } else if model.viaSsh {
            Note(t("This server cannot do this through the tunnel yet. Log in over SSH instead; once updated, it can.",
                   "این سرور هنوز نمی‌تواند این کار را از داخل تانل انجام دهد. با SSH وارد شوید؛ بعد از به‌روزرسانی می‌تواند."))
        }
        Note(model.updating
             ? t("Log in to the server over SSH. The login is not saved.", "با SSH وارد سرور شوید. مشخصات ورود ذخیره نمی‌شود.")
             : t("Use a fresh Ubuntu or Debian server outside Iran. Enter the login your provider gave you; it is not saved.",
                 "یک سرور تازه‌ی اوبونتو یا دبیان خارج از ایران لازم است. مشخصات ورودی را که از فروشنده گرفته‌اید وارد کنید؛ ذخیره نمی‌شود."))
        Group {
            HStack {
                TextField(t("Server address", "آدرس سرور"), text: $model.form.host).environment(\.layoutDirection, .leftToRight)
                TextField("22", text: $model.form.port).frame(width: 52).accessibilityLabel(t("SSH port", "پورت SSH"))
            }
            TextField(t("User", "نام کاربری"), text: $model.form.user)
            Picker("", selection: $model.form.useKey) {
                Text(t("Password", "رمز")).tag(false)
                Text(t("SSH key", "کلید SSH")).tag(true)
            }
            .pickerStyle(.segmented).labelsHidden()
            if model.form.useKey {
                HStack {
                    Text(model.form.keyFile.isEmpty ? t("This Mac's usual keys", "کلیدهای معمول این مک") : (model.form.keyFile as NSString).lastPathComponent)
                        .lineLimit(1)
                    Spacer()
                    Button(t("Choose…", "انتخاب…")) { model.chooseKey() }
                }
                SecureField(t("Key passphrase, if it has one", "رمز کلید، اگر دارد"), text: $model.form.password)
            } else {
                SecureField(t("Password", "رمز"), text: $model.form.password)
            }
        }
        .textFieldStyle(.roundedBorder)
        if !model.updating {
            Toggle(t("I have a domain for this server", "برای این سرور دامنه دارم"), isOn: $model.form.hasDomain)
            if model.form.hasDomain {
                TextField("panel.example.com", text: $model.form.domain).textFieldStyle(.roundedBorder)
                    .environment(\.layoutDirection, .leftToRight).accessibilityLabel(t("Domain", "دامنه"))
                Note(t("First point the domain's A record to the server's address, without a CDN proxy. The server then gets a real certificate from Let's Encrypt and renews it by itself.",
                       "اول رکورد A دامنه را به آی‌پی سرور وصل کنید، بدون پروکسی CDN. بعد سرور خودش گواهی واقعی از Let's Encrypt می‌گیرد و تمدید می‌کند."))
            } else {
                Note(t("Without a domain the server uses a self-made certificate. It works, but is easier to recognise.",
                       "بدون دامنه، سرور از گواهی خودساخته استفاده می‌کند. کار می‌کند، ولی راحت‌تر شناخته می‌شود."))
            }
        }
        if let e = model.setupFailure { Notice(text: t.setupProblem(e), kind: .error) }
        Button(t("Continue", "ادامه")) { model.checkServer() }
            .buttonStyle(FilledStyle()).keyboardShortcut(.defaultAction).disabled(!model.form.ready)
    }

    @ViewBuilder private func hostKey(_ key: String) -> some View {
        Text(t("Is this your server?", "این سرور شماست؟")).h(.heading)
        Note(t("This is the server's key. If your provider shows one, compare them. Your password is sent only after you continue.",
               "این کلید سرور است. اگر فروشنده کلید را نشان می‌دهد مقایسه کنید. رمز شما فقط بعد از زدن ادامه فرستاده می‌شود."))
        Text(key).font(.h(.mono)).textSelection(.enabled)
            .environment(\.layoutDirection, .leftToRight).fixedSize(horizontal: false, vertical: true)
        Note(t("If unsure and this is a brand-new server, continue.", "اگر مطمئن نیستید و سرور تازه است، ادامه دهید."))
        buttons(t("Continue", "ادامه")) { model.checkServer(accept: key) }
    }

    @ViewBuilder private func confirm(_ found: SetupEvent) -> some View {
        if model.restarting {
            if found.token == nil {
                Text(t("Hedioum is not on this server", "هدیوم روی این سرور نیست")).h(.heading)
                Button(t("Back", "برگشت")) { model.resetSetup() }.buttonStyle(OutlinedStyle())
            } else {
                Text(t("Restart Hedioum on this server?", "هدیوم روی این سرور ری‌استارت شود؟")).h(.heading)
                Note(t("Nothing on the server changes. The tunnel drops for a few seconds and comes back by itself.",
                       "چیزی روی سرور تغییر نمی‌کند. تانل چند ثانیه قطع می‌شود و خودش برمی‌گردد."))
                buttons(t("Restart", "ری‌استارت")) { model.restartServer() }
            }
        } else if found.setsDomain == true {
            Text(t("Hedioum is already on this server", "هدیوم از قبل روی این سرور هست")).h(.heading)
            Note(t("It will get the domain \(model.form.domain). The tunnel restarts once, which takes a few seconds. If it does not come back, the server returns to its old settings by itself.",
                   "دامنه‌ی \(model.form.domain) به آن اضافه می‌شود. تانل یک بار از نو شروع می‌شود و چند ثانیه طول می‌کشد. اگر برنگردد، سرور خودش به تنظیم قبلی برمی‌گردد."))
            buttons(t("Set the domain", "تنظیم دامنه")) { model.finishServer(found) }
        } else if found.token != nil && found.outdated == true {
            Text(t("An older Hedioum is on this server", "هدیوم قدیمی‌تری روی این سرور هست")).h(.heading)
            if let v = found.installed { Text(v).font(.h(.mono)).environment(\.layoutDirection, .leftToRight) }
            Note(t("It will be replaced with the version this app knows. The tunnel stops for a moment. If the new one does not start, the server keeps the old one.",
                   "با نسخه‌ای که این برنامه می‌شناسد جایگزین می‌شود. تانل چند لحظه قطع می‌شود. اگر نسخه‌ی تازه بالا نیاید، سرور همان قبلی را نگه می‌دارد."))
            buttons(t("Update server", "به‌روزرسانی سرور")) { model.updateServer() }
            if !model.updating {
                Button(t("Only add it to this Mac", "فقط به این مک اضافه شود")) { model.finishServer(found) }.buttonStyle(.link)
            }
        } else if found.token != nil {
            Text(t("Hedioum is already on this server", "هدیوم از قبل روی این سرور هست")).h(.heading)
            Note(t("Nothing on the server will change. Its connection is added to this Mac.", "چیزی روی سرور تغییر نمی‌کند. فقط اتصالش به این مک اضافه می‌شود."))
            buttons(t("Add", "افزودن")) { model.finishServer(found) }
        } else {
            Text(t("Ready to install", "آماده‌ی نصب")).h(.heading)
            if let s = found.system { Text(s).environment(\.layoutDirection, .leftToRight) }
            Note(t("Hedioum will be installed on this server and run there from now on.", "هدیوم روی این سرور نصب می‌شود و از این به بعد آنجا اجرا می‌ماند."))
            if let p = found.movesSsh {
                Note(t("The server's own SSH moves to port \(p). Logging in on port 22 keeps working. If the new login fails, the server takes the change back by itself.",
                       "سرویس SSH سرور به پورت \(p) می‌رود. ورود از پورت ۲۲ مثل قبل کار می‌کند. اگر ورود دوباره موفق نشود، سرور خودش تغییر را برمی‌گرداند."))
            }
            buttons(t("Install", "نصب")) { model.finishServer(found) }
        }
    }

    /// The steps as a list: done, now, still to come.
    private func working(_ step: String) -> some View {
        let steps = model.restarting ? T.restartSteps : model.tunnelID != nil ? T.tunnelSteps : T.steps
        let now = max(0, steps.firstIndex(of: step) ?? 0)
        return VStack(alignment: .leading, spacing: Tk.s) {
            Text(t.stepOf(now + 1, steps.count)).h(.caption).foregroundStyle(Tk.text2)
            VStack(alignment: .leading, spacing: Tk.m) {
                ForEach(Array(steps.enumerated()), id: \.offset) { i, s in
                    HStack(spacing: Tk.s) {
                        if i < now {
                            Image(systemName: "checkmark.circle.fill").foregroundStyle(Tk.success)
                        } else if i == now {
                            ProgressView().controlSize(.small).frame(width: 16, height: 16)
                        } else {
                            Image(systemName: "circle").foregroundStyle(Tk.outline)
                        }
                        Text(t.step(s)).foregroundStyle(i <= now ? Tk.text : Tk.text2)
                    }
                }
            }
            .card()
            Note(t("This can take a few minutes.", "ممکن است چند دقیقه طول بکشد."))
        }
    }

    @ViewBuilder private func done(_ result: SetupEvent) -> some View {
        let closed = result.closed ?? []
        Label(model.restarting ? t("Your server restarted", "سرور شما ری‌استارت شد")
              : model.updating ? t("Your server is up to date", "سرور شما به‌روز شد") : t("Your server is ready", "سرور شما آماده است"),
              systemImage: "checkmark.circle.fill").h(.heading).foregroundStyle(Tk.success)
        if result.cert == "ready" {
            Label(t("The domain has a valid certificate", "دامنه گواهی معتبر گرفت"), systemImage: "lock.fill")
        } else if result.cert == "pending" {
            Note(t("The certificate has not arrived yet. The tunnel works without it and the server keeps trying. If ports 80 and 443 are closed in your provider's firewall, open them.",
                   "گواهی هنوز نرسیده است. تانل بدون آن هم کار می‌کند و سرور خودش دوباره تلاش می‌کند. اگر پورت ۸۰ و ۴۴۳ در فایروال فروشنده بسته است، بازشان کنید."))
        }
        if !closed.isEmpty {
            Note(t("It works, but these ports did not answer. Opening them in your provider's firewall makes the tunnel harder to block: ",
                   "کار می‌کند، ولی این پورت‌ها جواب ندادند. اگر در فایروال فروشنده بازشان کنید، بستن تانل سخت‌تر می‌شود: ") + closed.joined(separator: ", "))
        }
        Button { page = .main; model.toggleIfOff() } label: { Text(t("Connect", "اتصال")) }
            .buttonStyle(FilledStyle())
    }
}

/// How many connections the tunnel may open, and how fast each may go.
struct SpeedSection: View {
    @ObservedObject var model: Model
    let t: T
    @State private var pipes: Double?
    @State private var mbps: Double?
    @State private var askNoLimit = false
    @Environment(\.accessibilityReduceMotion) private var reduce

    private var s: Settings { model.status.settings }
    private var noLimit: Bool { (s.pipeMbps ?? 0) == Speed.noLimit && mbps == nil }
    private var savedMbps: Int { (s.pipeMbps ?? 0) == 0 ? Speed.defaultMbps : (s.pipeMbps ?? 0) }

    private func set(pipes p: Int? = nil, mbps m: Int? = nil) {
        let v = m ?? (s.pipeMbps ?? 0)
        model.change(["max_pipes": p ?? s.maxPipes, "pipe_mbps": v == Speed.defaultMbps ? 0 : v])
        pipes = nil
        mbps = nil
    }

    var body: some View {
        let shownPipes = pipes ?? Double(s.maxPipes)
        let shownMbps = mbps ?? Double(noLimit ? Speed.maxMbps : savedMbps)
        let fast = noLimit || shownMbps > Double(Speed.safe)
        VStack(alignment: .leading, spacing: Tk.s) {
            Picker("", selection: Binding(
                get: { Speed.preset(s.maxPipes, s.pipeMbps ?? 0) ?? "" },
                set: { k in if let p = Speed.presets.first(where: { $0.key == k }) { set(pipes: p.pipes, mbps: p.mbps == 0 ? Speed.defaultMbps : p.mbps) } })
            ) {
                ForEach(Speed.presets, id: \.key) { Text(t.preset($0.key)).tag($0.key) }
            }
            .pickerStyle(.segmented).labelsHidden()
            HStack {
                Text(t("Connections", "تعداد اتصال"))
                Spacer()
                Text("\(Int(shownPipes.rounded()))").h(.heading).monospacedDigit()
            }
            Slider(value: Binding(get: { shownPipes }, set: { pipes = $0 }),
                   in: Double(Speed.minPipes)...Double(Speed.maxPipes), step: 1,
                   onEditingChanged: { editing in if !editing, let p = pipes { set(pipes: Int(p.rounded())) } })
            .accessibilityLabel(t("Connections", "تعداد اتصال"))
            Note(t("Used only under load. Fewer draws less attention, more is faster on weak lines.",
                   "فقط زیر بار زیاد می‌شود. کمتر، کم‌جلب‌توجه‌تر است و بیشتر، روی خط ضعیف سریع‌تر."))
            Divider()
            HStack {
                Text(t("Speed per connection", "سرعت هر اتصال"))
                Spacer()
                Text(noLimit ? t("No limit", "بدون سقف") : "\(Int(shownMbps.rounded())) Mbit/s").h(.heading).monospacedDigit()
                    .foregroundStyle(fast ? Tk.warning : Tk.text).environment(\.layoutDirection, .leftToRight)
            }
            HStack(spacing: Tk.m) {
                Slider(value: Binding(get: { shownMbps }, set: { mbps = $0 }),
                       in: Double(Speed.minMbps)...Double(Speed.maxMbps), step: 5,
                       onEditingChanged: { editing in if !editing, let m = mbps { set(mbps: Int(m.rounded())) } })
                .tint(noLimit ? Tk.text2 : fast ? Tk.warning : Tk.success)
                .overlay(alignment: .leading) {
                    // The safe stop: a tick on the track.
                    GeometryReader { g in
                        let inset: CGFloat = 10
                        let f = CGFloat(Speed.safe - Speed.minMbps) / CGFloat(Speed.maxMbps - Speed.minMbps)
                        let x = inset + f * (g.size.width - 2 * inset)
                        Rectangle().fill(Tk.warning).frame(width: 2, height: 12)
                            .position(x: x, y: g.size.height / 2)
                    }
                    .allowsHitTesting(false)
                    .accessibilityHidden(true)
                }
                .accessibilityLabel(t("Speed per connection", "سرعت هر اتصال"))
                Toggle(t("No limit", "بدون سقف"), isOn: Binding(get: { noLimit }, set: { on in
                    if on { askNoLimit = true } else { set(mbps: Speed.defaultMbps) }
                }))
                .toggleStyle(.button)
                .overlay(RoundedRectangle(cornerRadius: Tk.rChip).stroke(Tk.error))
            }
            Group {
                Note(t("Green: looks like ordinary traffic, up to 75 Mbit/s.", "سبز: مثل ترافیک معمولی، تا ۷۵ مگابیت."))
                if fast {
                    Notice(text: noLimit ? t.noLimitWarning + " " + t.speedWarning : t.speedWarning)
                        .transition(.opacity.combined(with: .move(edge: .top)))
                }
                if s.fastPipes || s.maxPipes > 20 {
                    Button(t("Back to safe values", "برگشت به مقدار امن")) { set(pipes: 20, mbps: Speed.defaultMbps) }.buttonStyle(.link)
                }
            }
            Note(model.isOn ? t("A change reconnects the tunnel right away.", "هر تغییر، تانل را همان لحظه دوباره وصل می‌کند.")
                 : t("Applies from the next connection.", "از اتصال بعدی اعمال می‌شود."))
        }
        .animation(.easeInOut(duration: reduce ? Tk.reducedFade : 0.2), value: fast)
        .alert(t("No limit?", "بدون سقف؟"), isPresented: $askNoLimit) {
            Button(t("No limit", "بدون سقف"), role: .destructive) { set(mbps: Speed.noLimit) }
            Button(t("Cancel", "انصراف"), role: .cancel) {}
        } message: {
            Text(t.noLimitWarning + "\n\n" + t.speedWarning)
        }
    }
}

struct SettingsPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @Binding var language: String
    @State private var direct = ""
    @State private var confirmRemoval = false

    private var s: Settings { model.status.settings }

    private func toggle(_ title: String, _ value: Bool, _ key: String) -> some View {
        Toggle(title, isOn: Binding(get: { value }, set: { model.change([key: $0]) }))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: Tk.m) {
            Header(title: t("Settings", "تنظیمات"), t: t, page: $page)
            HStack {
                Text(t("Language", "زبان"))
                Spacer()
                LanguageSwitch(language: $language)
            }
            if let m = model.message { Notice(text: m, kind: .error) }
            Group {
                SettingsGroup(title: t("Protection", "محافظت")) {
                    Picker(t("Tunnel", "تانل"), selection: Binding(get: { s.mode }, set: { model.change(["mode": $0]) })) {
                        Text(t("Whole system", "کل سیستم")).tag("system")
                        Text(t("Proxy only", "فقط پروکسی")).tag("proxy")
                    }
                    .pickerStyle(.segmented)
                    if s.mode == "proxy" {
                        Note("SOCKS5  127.0.0.1:" + String(s.socksPort)).environment(\.layoutDirection, .leftToRight)
                    }
                    if s.mode == "system" {
                        toggle(t("Block the internet if the tunnel drops", "اگر تانل قطع شد، اینترنت را ببند"), s.killSwitch, "kill_switch")
                        Note(t("Until you turn Hedioum off, only the exceptions below leave with your real address.", "تا وقتی هدیوم را خاموش نکنید، فقط استثناهای پایین با آی‌پی واقعی شما بیرون می‌روند."))
                    }
                }
                SettingsGroup(title: t("Routing", "مسیر")) {
                    toggle(t("Iranian sites without the tunnel", "سایت‌های ایرانی بدون تانل"), s.bypassIran, "bypass_iran")
                    Note(t("Those sites will see your real address.", "این سایت‌ها آی‌پی واقعی شما را می‌بینند."))
                    Divider()
                    Text(t("Always without the tunnel", "همیشه بدون تانل"))
                    TextEditor(text: $direct)
                        .font(.h(.mono))
                        .environment(\.layoutDirection, .leftToRight)
                        .frame(height: 54)
                        .overlay(RoundedRectangle(cornerRadius: Tk.rChip).stroke(Tk.outline))
                    HStack {
                        Note(t("A domain or address per line", "هر خط یک دامنه یا آی‌پی"))
                        Button(t("Save", "ذخیره")) { Task { if await model.saveDirect(direct) { direct = s.direct.joined(separator: "\n") } } }
                            .disabled(direct == s.direct.joined(separator: "\n"))
                    }
                    Divider()
                    toggle(t("Block QUIC (try it if video is slow)", "بستن QUIC (اگر ویدیو کند است)"), s.blockQuic, "block_quic")
                }
                SettingsGroup(title: t("Speed", "سرعت")) { SpeedSection(model: model, t: t) }
            }
            .disabled(model.busy)

            SettingsGroup(title: t("Servers", "سرورها")) {
                ForEach(model.status.servers) { srv in
                    HStack {
                        Image(systemName: "server.rack").foregroundStyle(srv.id == model.status.active ? Tk.primary : Tk.text2)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(srv.name).lineLimit(1)
                            Text(srv.domain ?? srv.address).h(.caption).foregroundStyle(Tk.text2).lineLimit(1).truncationMode(.middle)
                                .environment(\.layoutDirection, .leftToRight)
                        }
                        Spacer()
                        Button { Task { await model.send(["remove", srv.id]) } } label: { Image(systemName: "trash").foregroundStyle(Tk.error) }
                            .buttonStyle(.borderless)
                            .accessibilityLabel(t("Delete \(srv.name)", "حذف \(srv.name)"))
                    }
                    .frame(minHeight: 32)
                }
            }
            .disabled(model.busy)

            SettingsGroup(title: t("App", "برنامه")) {
                update
                toggle(t("Connect when the Mac starts", "اتصال خودکار با روشن شدن مک"), s.autoConnect, "auto_connect")
                Toggle(t("Show in the menu bar after login", "نمایش در نوار بالا بعد از ورود"),
                       isOn: Binding(get: { model.loginItem }, set: { model.setLoginItem($0) }))
                Button(t("Save report", "ذخیره‌ی گزارش")) { model.saveReport() }.buttonStyle(.link)
                Divider()
                if confirmRemoval {
                    Note(t("This deletes the service and the saved servers.", "سرویس و سرورهای ذخیره‌شده پاک می‌شوند."))
                    HStack {
                        Button(t("Remove", "حذف"), role: .destructive) { confirmRemoval = false; page = .main; model.uninstall() }
                        Button(t("Cancel", "انصراف")) { confirmRemoval = false }
                    }
                } else {
                    Button { confirmRemoval = true } label: { Text(t("Remove Hedioum…", "حذف کامل هدیوم…")).foregroundStyle(Tk.error) }
                        .buttonStyle(.borderless)
                }
            }
        }
        .onAppear {
            model.message = nil
            direct = s.direct.joined(separator: "\n")
        }
    }

    /// The version, the newest one, and how the app looks for it.
    @ViewBuilder private var update: some View {
        let u = model.status.update
        HStack {
            VStack(alignment: .leading, spacing: 1) {
                Text("Hedioum " + model.status.version).environment(\.layoutDirection, .leftToRight)
                if let u, u.enabled {
                    Note(t.updateProblem(u.code, u.error)
                         ?? (u.available ? t.updateReady(u.version ?? "")
                             : u.state == "checking" ? t("Checking…", "در حال بررسی…") : t("This is the newest version", "این تازه‌ترین نسخه است")))
                }
            }
            Spacer()
            if let u, u.enabled {
                if u.available {
                    Button(t("Update", "به‌روزرسانی")) { Task { await model.send(["update-install"]) } }
                        .disabled(model.busy || ["downloading", "installing"].contains(u.state ?? ""))
                } else {
                    Button(t("Check for updates", "بررسی به‌روزرسانی")) { Task { await model.send(["update-check"]) } }
                        .disabled(model.busy || u.state == "checking")
                }
            }
        }
        if let u, u.enabled {
            Picker(t("Check for updates", "بررسی به‌روزرسانی"), selection: Binding(
                get: { (s.updateCheck ?? "").isEmpty ? "daily" : s.updateCheck ?? "daily" },
                set: { model.change(["update_check": $0]) })
            ) {
                ForEach(["daily", "weekly", "never"], id: \.self) { Text(t.checkEvery($0)).tag($0) }
            }
            Note(t("Asks only which version is newest. Through the tunnel when connected.", "فقط می‌پرسد تازه‌ترین نسخه کدام است. وقتی وصل است، از داخل تانل."))
            toggle(t("Update automatically", "به‌روزرسانی خودکار"), s.updateAuto ?? false, "update_auto")
            Note(t("Only while the tunnel is idle. Only versions signed by Hedioum.", "فقط وقتی تانل بیکار است. فقط نسخه‌هایی که هدیوم امضا کرده است."))
        }
    }
}
