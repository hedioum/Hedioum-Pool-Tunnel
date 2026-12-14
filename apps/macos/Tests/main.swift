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
    model.status = Status(state: "connected", exitIp: "203.0.113.7", place: Place(country: "DE", city: "Frankfurt am Main", network: "Example Hosting GmbH"), pipes: 6, rx: 734_000_000, tx: 81_000_000, rxPackets: 612_345, txPackets: 301_222,
                          ports: ports.map { PortStatus(mimic: $0.0, port: $0.1, state: $0.2, pipes: $0.3, ping: $0.4, reason: $0.5) },
                          reconnects: 2, lastDrop: Int64(Date().timeIntervalSince1970) - 900, locked: true, since: Int64(Date().timeIntervalSince1970) - 4000,
                          active: "a", servers: [Server(id: "a", name: "My server", address: "203.0.113.7")])
    UserDefaults.standard.set(true, forKey: "details")
    window.contentViewController = NSHostingController(rootView: Panel(model: model))
    for lang in ["fa", "en"] {
        UserDefaults.standard.set(lang, forKey: "language")
        try? await Task.sleep(nanoseconds: 1_000_000_000)
        _ = await Tool.run(["-x", "\(out)/details-\(lang).png"], program: "/usr/sbin/screencapture")
    }
    exit(0)
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.regular)
    Task { await walk(CommandLine.arguments[1]) }
    app.run()
}
