import AppKit
import SwiftUI

// Walks the real views and model through the server setup against a stand-in for the
// command line tool, checks each stage and captures it. See scripts/macos-setup-flow.sh.
@MainActor
func walk(_ out: String) async {
    func stop(_ why: String) -> Never { print("FAIL  " + why); exit(1) }
    let model = Model()
    let host = NSHostingController(rootView: Panel(model: model, page: .server))
    host.sizingOptions = .preferredContentSize
    let window = NSWindow(contentViewController: host)
    window.title = "Hedioum"
    window.center()
    window.makeKeyAndOrderFront(nil)
    NSApp.activate(ignoringOtherApps: true)

    func reach(_ what: String, _ ok: (SetupStage) -> Bool) async {
        for _ in 0..<100 where !ok(model.stage) { try? await Task.sleep(nanoseconds: 100_000_000) }
        guard ok(model.stage) else { stop("\(what): \(model.stage) \(String(describing: model.setupFailure))") }
        try? await Task.sleep(nanoseconds: 700_000_000)
        _ = await Tool.run(["-x", "\(out)/flow-\(what).png"], program: "/usr/sbin/screencapture")
        print("PASS  app: " + what)
    }
    for lang in ["fa", "en"] {
        UserDefaults.standard.set(lang, forKey: "language")
        model.resetSetup()
        model.form.host = "203.0.113.7"
        model.form.password = "wrong"
        model.form.hasDomain = true
        model.form.domain = "panel.example.com"
        model.checkServer()
        await reach("key-" + lang) { $0 == .hostKey("SHA256:uNiVztksCsDhcc0u9e8BrJXVGDY0nmWDYUqCNvXr2pU") }
        guard case .hostKey(let key) = model.stage else { return }
        model.checkServer(accept: key)
        await reach("refused-" + lang) { $0 == .form }
        guard model.setupFailure?.code == "login_failed" else { stop("no login error") }
        model.form.password = "right"
        model.checkServer(accept: key)
        await reach("confirm-" + lang) { if case .confirm(let e) = $0 { return e.movesSsh == 2022 }; return false }
        guard case .confirm(let found) = model.stage else { return }
        model.finishServer(found)
        await reach("running-" + lang) { $0 == .running("configure") }
        await reach("done-" + lang) { if case .done(let e) = $0 { return e.closed == ["143", "587"] && e.cert == "pending" }; return false }
        guard model.form.password.isEmpty else { stop("the password stayed in memory") }
    }
    // The details section with every state a port can have.
    let ports = [("ssh", 22, "up", 2, 148, nil), ("tls", 443, "up", 3, 151, nil), ("imap", 143, "ready", 0, nil, nil),
                 ("smtps", 465, "unstable", 1, nil, "handshake"), ("smtp", 587, "down", 0, nil, "silent"), ("cpanel", 2083, "unknown", 0, nil, nil)]
        as [(String, Int, String, Int, Int?, String?)]
    model.service = .ready
    model.status = Status(state: "connected", exitIp: "203.0.113.7", place: Place(country: "DE", city: "Frankfurt am Main", network: "Example Hosting GmbH"), ping: Ping(server: 148, real: 163), pipes: 6, rx: 734_000_000, tx: 81_000_000, rxPackets: 612_345, txPackets: 301_222,
                          ports: ports.map { PortStatus(mimic: $0.0, port: $0.1, state: $0.2, pipes: $0.3, ping: $0.4, reason: $0.5) },
                          reconnects: 2, lastDrop: Int64(Date().timeIntervalSince1970) - 900, locked: true, since: Int64(Date().timeIntervalSince1970) - 4000,
                          active: "a", servers: [Server(id: "a", name: "My server", address: "203.0.113.7", domain: "panel.example.com")])
    UserDefaults.standard.set(true, forKey: "details")
    window.contentViewController = NSHostingController(rootView: Panel(model: model))
    for lang in ["fa", "en"] {
        UserDefaults.standard.set(lang, forKey: "language")
        try? await Task.sleep(nanoseconds: 1_000_000_000)
        _ = await Tool.run(["-x", "\(out)/details-\(lang).png"], program: "/usr/sbin/screencapture")
    }
    window.close()
    await gallery(out + "/readme")
    exit(0)
}

extension CGImage {
    /// As a screenshot of it would look.
    func enlarged(_ n: Int) -> CGImage {
        let c = CGContext(data: nil, width: width * n, height: height * n, bitsPerComponent: 8, bytesPerRow: 0, space: CGColorSpaceCreateDeviceRGB(),
                          bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
        c.interpolationQuality = .none
        c.draw(self, in: CGRect(x: 0, y: 0, width: width * n, height: height * n))
        return c.makeImage()!
    }
}

/// Pictures for the README: each page at double resolution, on its own, with made-up data.
@MainActor
func gallery(_ out: String) async {
    try? FileManager.default.createDirectory(atPath: out, withIntermediateDirectories: true)
    let model = Model()
    let now = Int64(Date().timeIntervalSince1970)
    let ports = [("ssh", 22, "up", 1, 148, nil), ("imap", 143, "ready", 0, nil, nil), ("tls", 443, "up", 3, 151, nil), ("smtps", 465, "up", 1, 149, nil),
                 ("smtp", 587, "down", 0, nil, "silent"), ("imaps", 993, "ready", 0, nil, nil), ("cpanel", 2083, "up", 1, 152, nil),
                 ("whm", 2087, "ready", 0, nil, nil), ("webmail", 2096, "ready", 0, nil, nil), ("https-alt", 8443, "up", 2, 147, nil)]
        as [(String, Int, String, Int, Int?, String?)]
    let servers = [Server(id: "a", name: "My server", address: "203.0.113.7", domain: "panel.example.com")]
    var connected = Status(state: "connected", exitIp: "203.0.113.7", place: Place(country: "DE", city: "Frankfurt am Main", network: "Example Hosting GmbH"), ping: Ping(server: 148, real: 163),
                           pipes: 8, rx: 734_000_000, tx: 81_000_000, rxPackets: 612_345, txPackets: 301_222,
                           ports: ports.map { PortStatus(mimic: $0.0, port: $0.1, state: $0.2, pipes: $0.3, ping: $0.4, reason: $0.5) },
                           reconnects: 1, lastDrop: now - 900, locked: true, since: now - 4000, active: "a", servers: servers)
    connected.settings.bypassIran = true
    connected.cert = "valid"
    model.service = .ready

    func picture(_ name: String, _ page: Page, _ lang: String, dark: Bool = false) async {
        UserDefaults.standard.set(lang, forKey: "language")
        let view = NSHostingView(rootView: Panel(model: model, page: page, fitted: false)
            .background(Color(nsColor: .windowBackgroundColor)).clipShape(RoundedRectangle(cornerRadius: 14)))
        let w = NSWindow(contentRect: .zero, styleMask: .borderless, backing: .buffered, defer: false)
        w.isReleasedWhenClosed = false
        w.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        w.isOpaque = false
        w.backgroundColor = .clear
        w.contentView = view
        w.setContentSize(view.fittingSize)
        w.makeKeyAndOrderFront(nil)
        try? await Task.sleep(nanoseconds: 900_000_000)
        w.setContentSize(view.fittingSize)
        view.layoutSubtreeIfNeeded()
        let size = view.bounds.size
        guard size.height > 100, let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(size.width) * 2, pixelsHigh: Int(size.height) * 2, bitsPerSample: 8,
                                         samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)
        else { print("FAIL  picture " + name); exit(1) }
        rep.size = size
        view.cacheDisplay(in: view.bounds, to: rep)
        try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: "\(out)/\(name)-\(lang).png"))
        w.close()
    }
    // A shared server survives the way through its QR code.
    let r = await Tool.call(["share", "a"])
    guard let text = r?.share, r?.passcode == "7KQ2-M9XT-4HBN", let code = QR.image(text), QR.read(code.enlarged(6)) == text else { print("FAIL  app: QR code"); exit(1) }
    print("PASS  app: the QR code reads back as the shared text")
    for lang in ["en", "fa"] {
        model.status = Status()
        await picture("welcome", .main, lang)
        model.form = ServerForm(host: "203.0.113.7", password: "example-password", hasDomain: true, domain: "panel.example.com")
        await picture("server", .server, lang)
        model.status = connected
        model.down = 6_200_000
        model.up = 410_000
        UserDefaults.standard.set(false, forKey: "details")
        await picture("connected", .main, lang)
        await picture("connected-dark", .main, lang, dark: true)
        UserDefaults.standard.set(true, forKey: "details")
        await picture("details", .main, lang)
        await picture("settings", .settings, lang)
        await picture("share", .share, lang)
        guard model.status.servers == connected.servers else { print("FAIL  app: share changed the servers"); exit(1) }
        await picture("add", .add, lang)
    }
    print("PASS  app: pictures for the README")
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.regular)
    Task { await walk(CommandLine.arguments[1]) }
    app.run()
}
