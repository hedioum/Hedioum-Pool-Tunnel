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
        await reach("done-" + lang) { $0 == .done(["143", "587"]) }
        guard model.form.password.isEmpty else { stop("the password stayed in memory") }
    }
    exit(0)
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.regular)
    Task { await walk(CommandLine.arguments[1]) }
    app.run()
}
