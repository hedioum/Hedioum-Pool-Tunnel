import AppKit
import SwiftUI

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSPopoverDelegate {
    private let model = Model()
    private var item: NSStatusItem!
    private let popover = NSPopover()
    private var window: NSWindow?

    func applicationDidFinishLaunching(_ note: Notification) {
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        item.button?.target = self
        item.button?.action = #selector(togglePanel)
        let host = NSHostingController(rootView: Panel(model: model))
        host.sizingOptions = .preferredContentSize
        popover.contentViewController = host
        popover.behavior = .transient
        popover.delegate = self
        model.onChange = { [weak self] in self?.updateIcon() }
        model.show = { [weak self] in if self?.window == nil { self?.show() } }
        // Pictures for the documentation: made-up status and a chosen look; see
        // scripts/macos-screenshots.sh.
        let args = CommandLine.arguments
        if let i = args.firstIndex(of: "--demo"), i + 1 < args.count,
           let data = FileManager.default.contents(atPath: args[i + 1]) {
            let d = JSONDecoder()
            d.keyDecodingStrategy = .convertFromSnakeCase
            do { model.demo = try d.decode(Response.self, from: data) } catch { FileHandle.standardError.write(Data("demo: \(error)\n".utf8)); exit(2) }
        }
        if let i = args.firstIndex(of: "--appearance"), i + 1 < args.count {
            NSApp.appearance = NSAppearance(named: args[i + 1] == "dark" ? .darkAqua : .aqua)
        }
        updateIcon()
        model.start()

        // "--window PAGE" shows the panel as a plain window: for the automated
        // screenshots, and for Macs whose menu bar has no room for the icon.
        if let i = args.firstIndex(of: "--window") {
            let page = i + 1 < args.count ? Page(rawValue: args[i + 1]) ?? .main : .main
            let c = NSHostingController(rootView: Panel(model: model, page: page))
            c.sizingOptions = .preferredContentSize
            let w = NSWindow(contentViewController: c)
            w.styleMask = [.titled, .closable]
            w.title = "Hedioum"
            w.center()
            w.makeKeyAndOrderFront(nil)
            window = w
            model.visible = true
            NSApp.activate(ignoringOtherApps: true)
        } else if !UserDefaults.standard.bool(forKey: "opened") {
            // A menu bar app looks like nothing happened; open the panel the first time.
            UserDefaults.standard.set(true, forKey: "opened")
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) { self.show() }
        }
    }

    // Opening the app again from Finder shows the panel.
    func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows: Bool) -> Bool {
        show()
        return false
    }

    private func updateIcon() {
        let name: String
        switch model.status.state {
        case "connected": name = "shield.fill"
        case "connecting", "reconnecting": name = "shield.lefthalf.filled"
        case "error": name = "exclamationmark.shield"
        default: name = "shield.slash"
        }
        let image = NSImage(systemSymbolName: name, accessibilityDescription: "Hedioum: \(model.status.state)")
        image?.isTemplate = true
        item.button?.image = image
    }

    @objc private func togglePanel() { popover.isShown ? popover.performClose(nil) : show() }

    private func show() {
        guard let b = item.button, !popover.isShown else { return }
        model.visible = true
        popover.show(relativeTo: b.bounds, of: b, preferredEdge: .minY)
        NSApp.activate(ignoringOtherApps: true)
        popover.contentViewController?.view.window?.makeKey()
    }

    func popoverDidClose(_ note: Notification) { model.visible = window != nil }
}

/// Without a main menu the standard editing shortcuts (⌘V in the token field) do nothing.
@MainActor
private func editMenu() -> NSMenu {
    let edit = NSMenu(title: "Edit")
    edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
    edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
    edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
    edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
    let holder = NSMenuItem()
    holder.submenu = edit
    let main = NSMenu()
    main.addItem(NSMenuItem())
    main.addItem(holder)
    return main
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    let delegate = AppDelegate()
    app.delegate = delegate
    app.setActivationPolicy(.accessory)
    app.mainMenu = editMenu()
    withExtendedLifetime(delegate) { app.run() }
}
