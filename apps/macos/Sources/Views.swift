import SwiftUI

enum Page: String { case main, add, settings }

struct Panel: View {
    @ObservedObject var model: Model
    @AppStorage("language") private var language = Locale.preferredLanguages.first?.hasPrefix("fa") == true ? "fa" : "en"
    @State var page = Page.main

    private var t: T { T(lang: Lang(rawValue: language) ?? .en) }

    var body: some View {
        Group {
            switch page {
            case .main: MainPage(model: model, t: t, page: $page)
            case .add: AddPage(model: model, t: t, page: $page)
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
            Text(t("Add your server", "سرورتان را اضافه کنید")).font(.headline)
            Text(t("Paste the pairing token your foreign server printed.", "توکن اتصالی را که سرور خارج نشان داده وارد کنید."))
                .font(.callout).foregroundStyle(.secondary).multilineTextAlignment(.center)
            Button { page = .add } label: { Text(t("Add server", "افزودن سرور")).frame(maxWidth: .infinity) }
                .controlSize(.large).buttonStyle(.borderedProminent)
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

            if model.status.state == "connected" {
                VStack(spacing: 6) {
                    row(t("Exit address", "آی‌پی خروجی"), model.status.exitIp ?? "—")
                    row(t("Speed", "سرعت"), "↓ \(bytes(model.down))/s   ↑ \(bytes(model.up))/s")
                    row(t("Traffic", "مصرف"), "↓ \(bytes(Double(model.status.rx)))   ↑ \(bytes(Double(model.status.tx)))")
                    if let s = model.status.since { row(t("Time", "مدت"), duration(s)) }
                }
                .font(.callout)
            }

            HStack {
                Picker(t("Server", "سرور"), selection: Binding(
                    get: { model.status.active },
                    set: { id in if id != model.status.active { Task { await model.send(["use", id]) } } })
                ) {
                    ForEach(model.status.servers) { Text($0.name).tag($0.id) }
                }
                Button { page = .add } label: { Image(systemName: "plus") }.accessibilityLabel(t("Add server", "افزودن سرور"))
            }
            .disabled(model.busy)

            Text(model.status.settings.mode == "system"
                 ? t("All apps on this Mac", "همه‌ی برنامه‌های مک")
                 : t("Browsers and apps that use the system proxy", "مرورگرها و برنامه‌هایی که پروکسی سیستم را می‌خوانند"))
                .font(.caption).foregroundStyle(.secondary)
        }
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

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Header(title: t("Add server", "افزودن سرور"), page: $page)
            TextField(t("Name (optional)", "نام (اختیاری)"), text: $name).textFieldStyle(.roundedBorder)
            Text(t("Pairing token", "توکن اتصال")).font(.callout)
            TextEditor(text: $token)
                .font(.system(.caption, design: .monospaced))
                .environment(\.layoutDirection, .leftToRight)
                .frame(height: 90)
                .overlay(RoundedRectangle(cornerRadius: 5).stroke(Color.secondary.opacity(0.4)))
            if let m = model.message { Notice(text: m) }
            HStack {
                Button(t("Paste", "چسباندن")) { token = NSPasteboard.general.string(forType: .string) ?? token }
                Spacer()
                Button(t("Save", "ذخیره")) {
                    Task { if await model.send(["add", "--name", name], input: token) { page = .main } }
                }
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(.defaultAction)
                .disabled(model.busy || token.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .onAppear { model.message = nil }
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
                toggle(t("Connect when the Mac starts", "اتصال خودکار با روشن شدن مک"), s.autoConnect, "auto_connect")
                Toggle(t("Show in the menu bar after login", "نمایش در نوار بالا بعد از ورود"),
                       isOn: Binding(get: { model.loginItem }, set: { model.setLoginItem($0) }))
            }
            .disabled(model.busy)

            Divider()
            ForEach(model.status.servers) { srv in
                HStack {
                    Text(srv.name).lineLimit(1)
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
