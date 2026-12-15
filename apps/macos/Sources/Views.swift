import SwiftUI

enum Page: String { case main, add, server, settings, share }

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
        if fitted { Fitted { pages }.frame(width: 320) } else { pages }
    }

    private var pages: some View {
        Group {
            switch page {
            case .main: MainPage(model: model, t: t, page: $page)
            case .add: AddPage(model: model, t: t, page: $page)
            case .server: ServerPage(model: model, t: t, page: $page)
            case .share: SharePage(model: model, t: t, page: $page)
            case .settings: SettingsPage(model: model, t: t, page: $page, language: $language)
            }
        }
        .padding(16)
        .frame(width: 320)
        .fixedSize(horizontal: false, vertical: true)
        .environment(\.layoutDirection, t.lang == .fa ? .rightToLeft : .leftToRight)
    }
}

struct Notice: View {
    let text: String
    var body: some View {
        Label(text, systemImage: "exclamationmark.triangle.fill")
            .font(.callout)
            .foregroundStyle(.orange)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
            .textSelection(.enabled)
    }
}

struct Header: View {
    let title: String
    @Binding var page: Page
    var body: some View {
        HStack {
            Button { page = .main } label: { Image(systemName: "chevron.backward") }
                .buttonStyle(.borderless)
                .accessibilityLabel("Back")
            Text(title).font(.headline)
            Spacer()
        }
    }
}

struct MainPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @AppStorage("details") private var details = false

    private var tint: Color {
        switch model.status.state {
        case "connected": return .green
        case "connecting", "reconnecting": return .orange
        case "error": return .red
        default: return .secondary
        }
    }

    var body: some View {
        VStack(spacing: 14) {
            switch model.service {
            case .unknown: ProgressView().frame(height: 80)
            case .missing, .outdated: setup
            case .ready: model.status.servers.isEmpty ? AnyView(welcome) : AnyView(connection)
            }
            if let m = model.message { Notice(text: m) }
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
        VStack(spacing: 10) {
            Image(systemName: "lock.shield").font(.system(size: 36)).foregroundStyle(.tint)
            Text(model.service == .outdated ? t("Update the Hedioum service", "به‌روزرسانی سرویس هدیوم") : t("One-time setup", "راه‌اندازی، فقط یک بار"))
                .font(.headline)
            Text(t("To carry the traffic of every app, Hedioum installs a small background service. macOS will ask for your password.",
                   "برای عبور دادن ترافیک همه‌ی برنامه‌ها، هدیوم یک سرویس کوچک پس‌زمینه نصب می‌کند. مک رمز شما را می‌پرسد."))
                .font(.callout).foregroundStyle(.secondary)
                .multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
            Button { model.install() } label: {
                Text(model.busy ? t("Installing…", "در حال نصب…") : model.service == .outdated ? t("Update", "به‌روزرسانی") : t("Install", "نصب"))
                    .frame(maxWidth: .infinity)
            }
            .controlSize(.large).buttonStyle(.borderedProminent).disabled(model.busy)
        }
    }

    private var welcome: some View {
        VStack(spacing: 10) {
            Image(systemName: "server.rack").font(.system(size: 34)).foregroundStyle(.tint)
            Text(t("Connect to your server", "اتصال به سرور شما")).font(.headline)
            Text(t("You need a server outside Iran.", "به یک سرور خارج از ایران نیاز دارید."))
                .font(.callout).foregroundStyle(.secondary).multilineTextAlignment(.center)
            Button { page = .add } label: { Text(t("I have a Hedioum server", "سرور هدیوم دارم")).frame(maxWidth: .infinity) }
                .controlSize(.large).buttonStyle(.borderedProminent)
            Button { page = .server } label: { Text(t("Set up a new server", "سرور جدید بساز")).frame(maxWidth: .infinity) }
                .controlSize(.large)
        }
    }

    private var connection: some View {
        VStack(spacing: 12) {
            Button { model.toggle() } label: {
                Image(systemName: "power")
                    .font(.system(size: 34, weight: .semibold))
                    .foregroundStyle(model.isOn ? .white : tint)
                    .frame(width: 84, height: 84)
                    .background(Circle().fill(model.isOn ? tint : Color.secondary.opacity(0.15)))
            }
            .buttonStyle(.plain)
            .disabled(model.busy)
            .accessibilityLabel(model.isOn ? t("Disconnect", "قطع") : t("Connect", "اتصال"))

            Text(t.state(model.status.state)).font(.title3.weight(.semibold))
            if let p = t.problem(model.status.code, model.status.error) { Notice(text: p) }

            if model.locked && model.status.state != "connected" {
                Notice(text: t("The internet is blocked until the tunnel is back. To go online without it, turn Hedioum off.",
                               "اینترنت تا برگشتن تانل بسته است. برای اینترنت بدون تانل، هدیوم را خاموش کنید."))
            } else if model.status.state == "reconnecting" && !model.status.settings.killSwitch {
                Notice(text: t("Until the tunnel is back, traffic may leave with your real address.",
                               "تا برگشتن تانل، ممکن است ترافیک با آی‌پی واقعی شما بیرون برود."))
            } else if model.status.state == "connected" && !model.locked && model.status.settings.killSwitch && model.status.settings.mode == "system" {
                Notice(text: t("The kill switch could not start. Save a report and send it.", "قطع خودکار اینترنت فعال نشد. گزارش را ذخیره کنید و بفرستید."))
            }

            if model.status.state == "connected" {
                if let p = model.status.place {
                    HStack(spacing: 10) {
                        Text(p.flag).font(.system(size: 32)).accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(Locale(identifier: t.lang.rawValue).localizedString(forRegionCode: p.country) ?? p.country).font(.headline)
                            if let c = p.city, !c.isEmpty { Text(c).font(.callout) }
                            if let n = p.network, !n.isEmpty { Text(n).font(.caption).foregroundStyle(.secondary).lineLimit(1) }
                        }
                        Spacer(minLength: 0)
                    }
                    .padding(10)
                    .background(RoundedRectangle(cornerRadius: 8).fill(Color.secondary.opacity(0.1)))
                }
                VStack(spacing: 6) {
                    row(t("Exit address", "آی‌پی خروجی"), model.status.exitIp ?? "—")
                    if let d = model.status.servers.first(where: { $0.id == model.status.active })?.domain { domain(d) }
                    row(t("Ping to the server", "پینگ سرور"), ms(model.status.ping?.server))
                    row(t("Real ping", "پینگ واقعی"), ms(model.status.ping?.real))
                        .help(t("To a website and back, through the tunnel", "تا یک سایت و برگشت، از داخل تانل"))
                    row(t("Speed", "سرعت"), "↓ \(bytes(model.down))/s   ↑ \(bytes(model.up))/s")
                    row(t("Traffic", "مصرف"), "↓ \(bytes(Double(model.status.rx)))   ↑ \(bytes(Double(model.status.tx)))")
                    row(t("Connections", "اتصال‌ها"), "\(model.status.pipes)")
                    if let s = model.status.since { row(t("Time", "مدت"), duration(s)) }
                }
                .font(.callout)
                speed(model.status.speed)
            }
            if let ports = model.status.ports, !ports.isEmpty { more(ports) }

            HStack {
                Picker(t("Server", "سرور"), selection: Binding(
                    get: { model.status.active },
                    set: { id in if id != model.status.active { Task { await model.send(["use", id]) } } })
                ) {
                    ForEach(model.status.servers) { Text($0.name).tag($0.id) }
                }
                Button { page = .add } label: { Image(systemName: "plus") }.accessibilityLabel(t("Add server", "افزودن سرور"))
                Button { page = .share } label: { Image(systemName: "square.and.arrow.up") }
                    .accessibilityLabel(t("Share this server", "اشتراک این سرور")).help(t("Share this server", "اشتراک این سرور"))
            }
            .disabled(model.busy)

            Text(model.status.settings.mode == "system"
                 ? t("All apps on this Mac", "همه‌ی برنامه‌های مک")
                 : t("Browsers and apps that use the system proxy", "مرورگرها و برنامه‌هایی که پروکسی سیستم را می‌خوانند"))
                .font(.caption).foregroundStyle(.secondary)
        }
    }

    private func domain(_ name: String) -> some View {
        VStack(alignment: .trailing, spacing: 2) {
            HStack(spacing: 5) {
                Text(t("Domain", "دامنه")).foregroundStyle(.secondary)
                Spacer()
                if model.status.cert == "valid" {
                    Image(systemName: "lock.fill").foregroundStyle(.green).accessibilityLabel(t("Valid certificate", "گواهی معتبر"))
                }
                Text(name).lineLimit(1).truncationMode(.middle).textSelection(.enabled)
            }
            if model.status.cert == "invalid" {
                Text(t("No valid certificate yet", "هنوز گواهی معتبر ندارد")).font(.caption).foregroundStyle(.orange)
            }
        }
    }

    private func color(_ state: String) -> Color {
        switch state {
        case "up": return .green
        case "ready": return .blue
        case "unstable": return .orange
        case "down": return .red
        default: return Color.secondary.opacity(0.4)
        }
    }

    @ViewBuilder private func more(_ ports: [PortStatus]) -> some View {
        Button { details.toggle() } label: {
            HStack {
                Text(t("Details", "جزئیات"))
                Spacer()
                let broken = ports.filter { $0.state == "down" }.count
                if broken > 0 { Text(t(broken == 1 ? "1 port down" : "\(broken) ports down", "\(broken) پورت قطع")).foregroundStyle(.red) }
                Image(systemName: details ? "chevron.up" : "chevron.down")
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain).font(.callout.weight(.medium))
        if details {
            VStack(spacing: 6) {
                row(t("Reconnected", "اتصال دوباره"), t(model.status.reconnects == 1 ? "once" : "\(model.status.reconnects ?? 0) times", "\(model.status.reconnects ?? 0) بار"))
                if let d = model.status.lastDrop { row(t("Last drop", "آخرین قطعی"), clock(d)) }
                if let rx = model.status.rxPackets, let tx = model.status.txPackets {
                    row(t("Packets", "پکت‌ها"), "↓ \(rx.formatted())   ↑ \(tx.formatted())")
                }
                Divider()
                ForEach(ports) { p in
                    HStack(spacing: 6) {
                        Circle().fill(color(p.state)).frame(width: 8, height: 8)
                        Text(t.mimic(p.mimic))
                        Text(String(p.port)).foregroundStyle(.secondary).monospacedDigit()
                        Spacer()
                        Text(t.port(p)).foregroundStyle(.secondary).multilineTextAlignment(.trailing)
                    }
                    .accessibilityElement(children: .combine)
                }
                if ports.allSatisfy({ $0.state == "down" }) {
                    Text(t("No port answers: this points to the server or your internet, not to one blocked port.",
                           "هیچ پورتی جواب نمی‌دهد: مشکل از سرور یا اینترنت شماست، نه فیلتر شدن یک پورت."))
                        .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                }
                Button { Task { await model.send(["probe"]) } } label: {
                    Text(model.status.probing == true ? t("Testing…", "در حال تست…") : t("Test all ports", "تست همه‌ی پورت‌ها")).frame(maxWidth: .infinity)
                }
                .disabled(model.busy || model.status.probing == true)
            }
            .font(.caption)
        }
    }

    private func speed(_ sp: SpeedTest?) -> some View {
        VStack(spacing: 6) {
            Divider()
            HStack {
                Text(t("Speed test", "تست سرعت")).font(.callout.weight(.medium))
                Spacer()
                if sp?.running == true {
                    Button(t("Stop", "توقف")) { Task { await model.send(["speedtest-stop"]) } }
                } else {
                    Button(sp == nil ? t("Test", "تست") : t("Test again", "تست دوباره")) { Task { await model.send(["speedtest"]) } }
                        .disabled(model.status.state != "connected")
                }
            }
            .disabled(model.busy)
            if let sp {
                if sp.running == true {
                    ProgressView().progressViewStyle(.linear)
                    Text(t.speedPhase(sp.phase)).font(.caption).foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                row(t("Line to the server", "خط تا سرور"), pair(sp, sp.lineDown, sp.lineUp, "line_down", "line_up"))
                row(t("Through the tunnel", "از داخل تانل"), pair(sp, sp.tunnelDown, sp.tunnelUp, "tunnel_down", "tunnel_up"))
                if let p = t.speedProblem(sp) {
                    Text(p).font(.caption).foregroundStyle(.orange)
                        .fixedSize(horizontal: false, vertical: true).frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            Text(t.speedHelp).font(.caption).foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true).frame(maxWidth: .infinity, alignment: .leading)
        }
        .font(.callout)
    }

    /// Download and upload of one kind; "…" for the figure being measured now.
    private func pair(_ sp: SpeedTest, _ down: Double?, _ up: Double?, _ downPhase: String, _ upPhase: String) -> String {
        func one(_ v: Double?, _ phase: String) -> String {
            sp.running == true && sp.phase == phase && (v ?? 0) <= 0 ? "…" : t.mbit(v)
        }
        return "↓ \(one(down, downPhase))   ↑ \(one(up, upPhase))"
    }

    private func ms(_ v: Int?) -> String { v.map { $0 > 0 ? "\($0) ms" : "—" } ?? "…" }

    private func clock(_ at: Int64) -> String {
        Date(timeIntervalSince1970: Double(at)).formatted(date: .omitted, time: .shortened)
    }

    private func row(_ name: String, _ value: String) -> some View {
        HStack {
            Text(name).foregroundStyle(.secondary)
            Spacer()
            Text(value).monospacedDigit().textSelection(.enabled).environment(\.layoutDirection, .leftToRight)
        }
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

    // A server shared from another device starts with a version byte; tokens start with "ey".
    private var shared: Bool { let k = token.trimmingCharacters(in: .whitespacesAndNewlines); return k.hasPrefix("A") && k.count > 60 }

    // A key from before v0.9: it does not say where the server is.
    private var old: Bool {
        let k = token.trimmingCharacters(in: .whitespacesAndNewlines)
        return k.count == 32 && k.allSatisfy(\.isHexDigit)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Header(title: t("Add server", "افزودن سرور"), page: $page)
            TextField(t("Name (optional)", "نام (اختیاری)"), text: $name).textFieldStyle(.roundedBorder)
            Text(t("Token, or the text shared from another device", "توکن، یا متنی که از دستگاه دیگر گرفته‌اید")).font(.callout)
                .fixedSize(horizontal: false, vertical: true)
            TextEditor(text: $token)
                .font(.system(.caption, design: .monospaced))
                .environment(\.layoutDirection, .leftToRight)
                .frame(height: 90)
                .overlay(RoundedRectangle(cornerRadius: 5).stroke(Color.secondary.opacity(0.4)))
            if shared {
                TextField(t("Code", "کد"), text: $code).textFieldStyle(.roundedBorder).font(.system(.body, design: .monospaced))
                    .environment(\.layoutDirection, .leftToRight)
                    .onChange(of: code) { _ in wrongCode = false }
            }
            if old {
                Text(t("This is an old token. Enter the server's address too.", "این توکن قدیمی است. آدرس سرور را هم وارد کنید."))
                    .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                TextField(t("Server address", "آدرس سرور"), text: $host).textFieldStyle(.roundedBorder)
            }
            if wrongCode {
                Notice(text: t("The code does not open this text. Check both.", "این کد، این متن را باز نمی‌کند. هر دو را بررسی کنید."))
            } else if let m = model.message { Notice(text: m) }
            if model.busy && old { ProgressView(t("Looking for the server's ports…", "پیدا کردن پورت‌های سرور…")).controlSize(.small) }
            HStack {
                Button(t("Paste", "چسباندن")) { token = pasted() ?? token }
                    .help(t("Also reads a copied picture of a QR code", "عکس کپی‌شده‌ی QR را هم می‌خواند"))
                Spacer()
                Button(t("Save", "ذخیره")) {
                    Task {
                        let r = await model.ask(["add", "--name", name] + (old ? ["--host", host] : []) + (shared ? ["--code", code] : []), input: token)
                        wrongCode = r?.code == "bad_code"
                        if r?.ok == true { page = .main }
                    }
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(.defaultAction)
                .disabled(model.busy || token.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || (old && host.isEmpty) || (shared && code.isEmpty))
            }
            Group {
                Divider()
                Button(t("No server yet? Set one up", "هنوز سرور ندارید؟ بسازید")) { page = .server }.buttonStyle(.link)
            }
        }
        .onAppear { model.message = nil }
    }
}

/// Hands the active server to another device.
struct SharePage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page
    @State private var locked = true
    @State private var text = ""
    @State private var code = ""
    @State private var copied = ""

    private var server: Server? { model.status.servers.first { $0.id == model.status.active } }

    private func note(_ s: String) -> some View {
        Text(s).font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
    }

    private func load() async {
        text = ""
        code = ""
        copied = ""
        guard let id = server?.id else { return }
        let want = locked
        let r = await model.ask(["share"] + (want ? [] : ["--plain"]) + [id])
        guard want == locked else { return }
        text = r?.share ?? ""
        code = r?.passcode ?? ""
    }

    private func copyButton(_ title: String, _ value: String) -> some View {
        Button {
            copy(value)
            copied = value
        } label: {
            Label(copied == value ? t("Copied", "کپی شد") : title, systemImage: copied == value ? "checkmark" : "doc.on.doc").frame(maxWidth: .infinity)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Header(title: t("Share \(server?.name ?? "")", "اشتراک \(server?.name ?? "")"), page: $page)
            note(t("On the other device choose “I have a Hedioum server” and paste this text.", "در دستگاه دیگر «سرور هدیوم دارم» را بزنید و این متن را بچسبانید."))
            if !text.isEmpty {
                if let q = QR.image(text) {
                    Image(decorative: q, scale: 1).interpolation(.none).resizable().scaledToFit().frame(width: 190, height: 190)
                        .clipShape(RoundedRectangle(cornerRadius: 6)).frame(maxWidth: .infinity)
                        .accessibilityElement().accessibilityLabel("QR")
                }
                copyButton(t("Copy the text", "کپی متن"), text).controlSize(.large)
                if !code.isEmpty {
                    Text(code).font(.system(.title3, design: .monospaced).weight(.semibold)).textSelection(.enabled)
                        .environment(\.layoutDirection, .leftToRight).frame(maxWidth: .infinity)
                    copyButton(t("Copy the code", "کپی کد"), code)
                    note(t("The text opens only with this code. Send the code another way, for example by phone.", "متن فقط با این کد باز می‌شود. کد را از راه دیگری بفرستید، مثلاً تلفنی."))
                }
            } else if model.busy {
                ProgressView().frame(maxWidth: .infinity, minHeight: 190)
            }
            Toggle(t("Lock with a code", "قفل با کد"), isOn: $locked)
            if !locked {
                Notice(text: t("Anyone who sees this text can use your server.", "هر کس این متن را ببیند می‌تواند از سرور شما استفاده کند."))
            }
            if let m = model.message { Notice(text: m) }
            Text(t("Whoever adds this server keeps access until you change the server's token.", "هر کس این سرور را اضافه کند، تا وقتی توکن سرور را عوض نکنید دسترسی دارد."))
                .font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        }
        .task(id: locked) { await load() }
    }
}

struct ServerPage: View {
    @ObservedObject var model: Model
    let t: T
    @Binding var page: Page

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Header(title: t("Set up a server", "ساخت سرور"), page: $page).disabled(model.settingUp)
            switch model.stage {
            case .form: form
            case .checking: working(t("Connecting to the server…", "اتصال به سرور…"))
            case .hostKey(let key): hostKey(key)
            case .confirm(let found): confirm(found)
            case .running(let step): working(t.step(step))
            case .done(let result): done(result)
            }
        }
        .onDisappear { model.resetSetup() }
    }

    private func text(_ s: String) -> some View {
        Text(s).font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
    }

    private func buttons(_ go: String, _ action: @escaping () -> Void) -> some View {
        HStack {
            Button(t("Cancel", "انصراف")) { model.resetSetup() }
            Spacer()
            Button(go, action: action).buttonStyle(.borderedProminent).keyboardShortcut(.defaultAction)
        }
    }

    @ViewBuilder private var form: some View {
        text(t("Use a fresh Ubuntu or Debian server outside Iran. Enter the login your provider gave you; it is not saved.",
               "یک سرور تازه‌ی اوبونتو یا دبیان خارج از ایران لازم است. مشخصات ورودی را که از فروشنده گرفته‌اید وارد کنید؛ ذخیره نمی‌شود."))
        Group {
            HStack {
                TextField(t("Server address", "آدرس سرور"), text: $model.form.host)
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
                        .font(.callout).lineLimit(1)
                    Spacer()
                    Button(t("Choose…", "انتخاب…")) { model.chooseKey() }
                }
                SecureField(t("Key passphrase, if it has one", "رمز کلید، اگر دارد"), text: $model.form.password)
            } else {
                SecureField(t("Password", "رمز"), text: $model.form.password)
            }
        }
        .textFieldStyle(.roundedBorder)
        Toggle(t("I have a domain for this server", "برای این سرور دامنه دارم"), isOn: $model.form.hasDomain)
        if model.form.hasDomain {
            TextField("panel.example.com", text: $model.form.domain).textFieldStyle(.roundedBorder)
                .environment(\.layoutDirection, .leftToRight).accessibilityLabel(t("Domain", "دامنه"))
            text(t("First point the domain's A record to the server's address, without a CDN proxy. The server then gets a real certificate from Let's Encrypt and renews it by itself.",
                   "اول رکورد A دامنه را به آی‌پی سرور وصل کنید، بدون پروکسی CDN. بعد سرور خودش گواهی واقعی از Let's Encrypt می‌گیرد و تمدید می‌کند."))
        } else {
            text(t("Without a domain the server uses a self-made certificate. It works, but is easier to recognise.",
                   "بدون دامنه، سرور از گواهی خودساخته استفاده می‌کند. کار می‌کند، ولی راحت‌تر شناخته می‌شود."))
        }
        if let e = model.setupFailure { Notice(text: t.setupProblem(e)) }
        HStack {
            Spacer()
            Button(t("Continue", "ادامه")) { model.checkServer() }
                .buttonStyle(.borderedProminent).keyboardShortcut(.defaultAction).disabled(!model.form.ready)
        }
    }

    @ViewBuilder private func hostKey(_ key: String) -> some View {
        Text(t("Is this your server?", "این سرور شماست؟")).font(.headline)
        text(t("This is the server's key. If your provider shows one, compare them. Your password is sent only after you continue.",
               "این کلید سرور است. اگر فروشنده کلید را نشان می‌دهد مقایسه کنید. رمز شما فقط بعد از زدن ادامه فرستاده می‌شود."))
        Text(key).font(.system(.caption, design: .monospaced)).textSelection(.enabled)
            .environment(\.layoutDirection, .leftToRight).fixedSize(horizontal: false, vertical: true)
        buttons(t("Continue", "ادامه")) { model.checkServer(accept: key) }
    }

    @ViewBuilder private func confirm(_ found: SetupEvent) -> some View {
        if found.setsDomain == true {
            Text(t("Hedioum is already on this server", "هدیوم از قبل روی این سرور هست")).font(.headline)
            text(t("It will get the domain \(model.form.domain). The tunnel restarts once, which takes a few seconds. If it does not come back, the server returns to its old settings by itself.",
                   "دامنه‌ی \(model.form.domain) به آن اضافه می‌شود. تانل یک بار از نو شروع می‌شود و چند ثانیه طول می‌کشد. اگر برنگردد، سرور خودش به تنظیم قبلی برمی‌گردد."))
            buttons(t("Set the domain", "تنظیم دامنه")) { model.finishServer(found) }
        } else if found.token != nil {
            Text(t("Hedioum is already on this server", "هدیوم از قبل روی این سرور هست")).font(.headline)
            text(t("Nothing on the server will change. Its connection is added to this Mac.", "چیزی روی سرور تغییر نمی‌کند. فقط اتصالش به این مک اضافه می‌شود."))
            buttons(t("Add", "افزودن")) { model.finishServer(found) }
        } else {
            Text(t("Ready to install", "آماده‌ی نصب")).font(.headline)
            if let s = found.system { Text(s).font(.callout).environment(\.layoutDirection, .leftToRight) }
            text(t("Hedioum will be installed on this server and run there from now on.", "هدیوم روی این سرور نصب می‌شود و از این به بعد آنجا اجرا می‌ماند."))
            if let p = found.movesSsh {
                text(t("The server's own SSH moves to port \(p). Logging in on port 22 keeps working. If the new login fails, the server takes the change back by itself.",
                       "سرویس SSH سرور به پورت \(p) می‌رود. ورود از پورت ۲۲ مثل قبل کار می‌کند. اگر ورود دوباره موفق نشود، سرور خودش تغییر را برمی‌گرداند."))
            }
            buttons(t("Install", "نصب")) { model.finishServer(found) }
        }
    }

    private func working(_ what: String) -> some View {
        VStack(spacing: 10) {
            ProgressView()
            Text(what).font(.callout)
            text(t("This can take a few minutes.", "ممکن است چند دقیقه طول بکشد."))
        }
        .frame(maxWidth: .infinity, minHeight: 110)
    }

    @ViewBuilder private func done(_ result: SetupEvent) -> some View {
        let closed = result.closed ?? []
        Label(t("Your server is ready", "سرور شما آماده است"), systemImage: "checkmark.circle.fill").font(.headline).foregroundStyle(.green)
        if result.cert == "ready" {
            Label(t("The domain has a valid certificate", "دامنه گواهی معتبر گرفت"), systemImage: "lock.fill").font(.callout)
        } else if result.cert == "pending" {
            text(t("The certificate has not arrived yet. The tunnel works without it and the server keeps trying. If ports 80 and 443 are closed in your provider's firewall, open them.",
                   "گواهی هنوز نرسیده است. تانل بدون آن هم کار می‌کند و سرور خودش دوباره تلاش می‌کند. اگر پورت ۸۰ و ۴۴۳ در فایروال فروشنده بسته است، بازشان کنید."))
        }
        if !closed.isEmpty {
            text(t("It works, but these ports did not answer. Opening them in your provider's firewall makes the tunnel harder to block: ",
                   "کار می‌کند، ولی این پورت‌ها جواب ندادند. اگر در فایروال فروشنده بازشان کنید، بستن تانل سخت‌تر می‌شود: ") + closed.joined(separator: ", "))
        }
        Button { page = .main; model.toggleIfOff() } label: { Text(t("Connect", "اتصال")).frame(maxWidth: .infinity) }
            .controlSize(.large).buttonStyle(.borderedProminent)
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

    private func note(_ text: String) -> some View {
        Text(text).font(.caption).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Header(title: t("Settings", "تنظیمات"), page: $page)
            Group {
                Picker(t("Tunnel", "تانل"), selection: Binding(get: { s.mode }, set: { model.change(["mode": $0]) })) {
                    Text(t("Whole system", "کل سیستم")).tag("system")
                    Text(t("Proxy only", "فقط پروکسی")).tag("proxy")
                }
                .pickerStyle(.segmented)
                if s.mode == "proxy" {
                    note("SOCKS5  127.0.0.1:" + String(s.socksPort))
                }
                if s.mode == "system" {
                    toggle(t("Block the internet if the tunnel drops", "اگر تانل قطع شد، اینترنت را ببند"), s.killSwitch, "kill_switch")
                    note(t("Until you turn Hedioum off, only the exceptions below leave with your real address.", "تا وقتی هدیوم را خاموش نکنید، فقط استثناهای پایین با آی‌پی واقعی شما بیرون می‌روند."))
                }
                toggle(t("Iranian sites without the tunnel", "سایت‌های ایرانی بدون تانل"), s.bypassIran, "bypass_iran")
                note(t("Those sites will see your real address.", "این سایت‌ها آی‌پی واقعی شما را می‌بینند."))
                Text(t("Always without the tunnel", "همیشه بدون تانل"))
                TextEditor(text: $direct)
                    .font(.system(.caption, design: .monospaced))
                    .environment(\.layoutDirection, .leftToRight)
                    .frame(height: 54)
                    .overlay(RoundedRectangle(cornerRadius: 5).stroke(Color.secondary.opacity(0.4)))
                HStack {
                    note(t("A domain or address per line", "هر خط یک دامنه یا آی‌پی"))
                    Spacer()
                    Button(t("Save", "ذخیره")) { Task { if await model.saveDirect(direct) { direct = s.direct.joined(separator: "\n") } } }
                        .disabled(direct == s.direct.joined(separator: "\n"))
                }
                toggle(t("Block QUIC (try it if video is slow)", "بستن QUIC (اگر ویدیو کند است)"), s.blockQuic, "block_quic")
                Picker(t("Most connections", "سقف اتصال‌ها"), selection: Binding(get: { s.maxPipes }, set: { model.change(["max_pipes": $0]) })) {
                    ForEach(Array(Set([6, 12, 20, 25, s.maxPipes])).sorted(), id: \.self) { Text("\($0)").tag($0) }
                }
                note(t("Used only under load. Fewer draws less attention, more is faster on weak lines.",
                       "فقط زیر بار زیاد می‌شود. کمتر، کم‌جلب‌توجه‌تر است و بیشتر، روی خط ضعیف سریع‌تر."))
                toggle(t("Connect when the Mac starts", "اتصال خودکار با روشن شدن مک"), s.autoConnect, "auto_connect")
                Toggle(t("Show in the menu bar after login", "نمایش در نوار بالا بعد از ورود"),
                       isOn: Binding(get: { model.loginItem }, set: { model.setLoginItem($0) }))
            }
            .disabled(model.busy)

            Divider()
            ForEach(model.status.servers) { srv in
                HStack {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(srv.name).lineLimit(1)
                        if let d = srv.domain { Text(d).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle) }
                    }
                    Spacer()
                    Button { Task { await model.send(["remove", srv.id]) } } label: { Image(systemName: "trash") }
                        .buttonStyle(.borderless)
                        .accessibilityLabel(t("Delete server", "حذف سرور"))
                }
            }
            if let m = model.message { Notice(text: m) }
            Divider()
            HStack {
                Picker("", selection: $language) { Text("English").tag("en"); Text("فارسی").tag("fa") }.labelsHidden().frame(width: 100)
                Spacer()
                Button(t("Save report", "ذخیره‌ی گزارش")) { model.saveReport() }
            }
            if confirmRemoval {
                note(t("This deletes the service and the saved servers.", "سرویس و سرورهای ذخیره‌شده پاک می‌شوند."))
                HStack {
                    Button(t("Remove", "حذف"), role: .destructive) { confirmRemoval = false; page = .main; model.uninstall() }
                    Button(t("Cancel", "انصراف")) { confirmRemoval = false }
                }
            } else {
                HStack {
                    Button(t("Remove Hedioum…", "حذف کامل هدیوم…")) { confirmRemoval = true }.buttonStyle(.link)
                    Spacer()
                    note(model.status.version)
                }
            }
        }
        .onAppear {
            model.message = nil
            direct = s.direct.joined(separator: "\n")
        }
    }
}
