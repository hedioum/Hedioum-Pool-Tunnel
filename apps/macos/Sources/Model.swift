import AppKit
import CoreImage
import Foundation

struct Settings: Codable, Equatable {
    var mode = "system"
    var bypassIran = false
    var direct: [String] = []
    var blockQuic = false
    var autoConnect = false
    var socksPort = 10808
    var maxPipes = 20
    var killSwitch = true
    // Optional: the service leaves them out when they have their default, and an older
    // service does not know them.
    var pipeMbps: Int?  // nil or 0: the default 60; -1: no limit
    var updateCheck: String?  // nil or "": daily
    var updateAuto: Bool?

    /// Whether the speed settings are above what still looks like ordinary traffic.
    var fastPipes: Bool { (pipeMbps ?? 0) == Speed.noLimit || (pipeMbps ?? 0) > Speed.safe }
}

/// The Speed section's choices; see internal/client/node.go.
enum Speed {
    static let noLimit = -1, defaultMbps = 60, safe = 75
    static let minPipes = 3, maxPipes = 40, minMbps = 20, maxMbps = 200
    static let presets: [(key: String, pipes: Int, mbps: Int)] = [("careful", 8, 40), ("balanced", 20, 0), ("fast", 30, 75)]

    /// The preset these values are, or nil.
    static func preset(_ pipes: Int, _ mbps: Int) -> String? {
        presets.first { $0.pipes == pipes && ($0.mbps == mbps || ($0.mbps == 0 && mbps == defaultMbps)) }?.key
    }
}

/// What a server says about itself inside the tunnel; see internal/client/compat.go.
struct ServerVer: Codable, Equatable {
    var proto: Int
    var release: String?
    var compat: String?  // nil, "update_server" or "update_app"
    var latest: String?  // what an update of the server installs
    var outdated: Bool?  // older than latest, or too old to say
    var owner: Bool?  // the key in use is the server's own

    enum CodingKeys: String, CodingKey { case proto = "protocol", release, compat, latest, outdated, owner }
}

/// An update or restart of a server through the tunnel, as the service runs it; see
/// internal/client/server_tunnel.go.
struct ServerJob: Codable, Equatable {
    var id: String
    var action: String
    var seq: Int?  // which change: the "server-tunnel" answer names it
    var step: String?
    var done: Bool?
    var installed: String?
    var code: String?
    var error: String?
}

/// The updater's state; see the service's "update" status.
struct UpdateInfo: Codable, Equatable {
    struct Rollback: Codable, Equatable { var from: String; var to: String }
    var enabled: Bool
    var state: String?
    var version: String?
    var critical: Bool?
    var progress: Int?
    var checked: Int64?
    var code: String?
    var error: String?
    var rollback: Rollback?
    var offerRollback: Bool?

    var available: Bool { !(version ?? "").isEmpty && state != "current" }
}

struct Server: Codable, Identifiable, Equatable {
    var id: String
    var name: String
    var address: String
    var domain: String?
    var setup: Bool?  // this app installed it, so it can update it
    var seen: ServerVer?  // what it said about itself last time
    var routes: [ServerRoute]?  // the ways to it; none (an older service): the direct one
    var route: String?  // the user's choice: "auto", "direct" or "relay:NAME"

    /// The Route setting, auto when the service does not say.
    var routeSetting: String { (route ?? "").isEmpty ? "auto" : route! }
    /// Whether some way to it goes through a relay.
    var hasRelays: Bool { (routes ?? []).contains { $0.relay } }
    /// Whether there is a way to choose: more than one route.
    var choosesRoute: Bool { (routes ?? []).count > 1 }
    /// The server's own address, for changes of the server (the tunnel's direct route,
    /// then SSH): the direct route's, or the token's for an older service. Empty when every
    /// route is a relay: the owner manages the server over its direct route.
    var ownAddress: String {
        guard let rs = routes, !rs.isEmpty else { return address }
        return rs.first { !$0.relay }?.address ?? ""
    }
    /// Every route is a relay.
    var relayOnly: Bool { !(routes ?? []).isEmpty && ownAddress.isEmpty }
    /// The choices of the Route setting: auto, then each route.
    var routeChoices: [String] { ["auto"] + (routes ?? []).map(\.key) }
}

/// One way to reach a server: the server itself, or a relay inside Iran; see
/// internal/pairing/token.go. Every field may be missing, so one odd route never hides
/// the whole status.
struct ServerRoute: Codable, Equatable {
    var kind: String?
    var name: String?
    var host: String?
    var ips: [String]?  // tried after host

    var relay: Bool { kind == "relay" }
    /// What to dial or log in to: the host, else its first address.
    var address: String { (host ?? "").isEmpty ? (ips?.first ?? "") : host! }
    /// What the service calls it in the "route" command: "direct" or "relay:NAME".
    var key: String { relay ? "relay:" + (name ?? "") : "direct" }
}

/// One entry point of the server as seen from this Mac.
struct PortStatus: Codable, Equatable, Identifiable {
    var mimic: String
    var port: Int
    var state: String
    var pipes: Int
    var ping: Int?
    var reason: String?
    var id: String { mimic }
}

struct Place: Codable, Equatable {
    var country: String
    var city: String?
    var network: String?

    /// The two letters as regional indicators, which the system draws as a flag.
    var flag: String { String(String.UnicodeScalarView(country.unicodeScalars.compactMap { UnicodeScalar(0x1F1E6 - 65 + $0.value) })) }
}

struct Ping: Codable, Equatable {
    var server: Int  // through a relay: a question the server itself answers, via the relay
    var real: Int
    var relay: Int?  // on a relay route: to the relay and back
}

/// The last speed test, in Mbit/s; see internal/client/speed.go. nil or 0 is not measured.
struct SpeedTest: Codable, Equatable {
    var running: Bool?
    var phase: String?
    var lineDown: Double?
    var lineUp: Double?
    var tunnelDown: Double?
    var tunnelUp: Double?
    var code: String?
    var error: String?
    var done: Int64?
}

struct Status: Codable, Equatable {
    var state = "disconnected"
    var code: String?
    var error: String?
    var exitIp: String?
    var place: Place?
    var ping: Ping?
    var speed: SpeedTest?
    var pipes = 0
    var rx: Int64 = 0
    var tx: Int64 = 0
    var rxPackets: Int64?
    var txPackets: Int64?
    var ports: [PortStatus]?
    var probing: Bool?
    var cert: String?
    var reconnects: Int?
    var lastDrop: Int64?
    var version = ""
    var locked: Bool?
    var since: Int64?
    var active = ""
    var servers: [Server] = []
    var settings = Settings()
    var update: UpdateInfo?
    var serverJob: ServerJob?  // the last update or restart of a server through the tunnel
    var serverVersion: ServerVer?  // of the connected server
    var route: ServerRoute?  // the way the tunnel goes now, or is being tried

    var activeServer: Server? { servers.first { $0.id == active } }
    /// What the active server said about itself, now or last time.
    var activeVer: ServerVer? { serverVersion ?? activeServer?.seen }
    /// Whether this Mac may update or restart the active server: this app installed it,
    /// or the key in use is the server's own. The server's own key does it through the
    /// tunnel when the server can; otherwise it takes an SSH login.
    var manages: Bool { activeServer?.setup == true || activeVer?.owner == true }
}

struct Response: Codable {
    var ok: Bool
    var error: String?
    var code: String?
    var status: Status?
    var share: String?
    var passcode: String?
    var shared: String?  // the user a shared text belongs to
    var users: [ServerUser]?
    var relays: [String]?  // the server's relays, by name (a users list)
}

/// One user of a server, as the service reports it (never with the key).
struct ServerUser: Codable, Identifiable, Equatable {
    var name: String
    var disabled: Bool?
    var expires: String?
    var quotaBytes: Int64?
    var maxDevices: Int?
    var used: Int64?
    var lastSeen: String?
    var online: Int?
    var state: String?
    var routes: String?  // nil or "": every route; "relay"; "direct"
    var relayNames: [String]?  // the relays the user may come through, unless allRelays
    var allRelays: Bool?
    var id: String { name }

    /// A user an owner's device made for itself, for the relays (owner-<4 hex>; see
    /// internal/client/personal.go).
    var personal: Bool { name.range(of: "^owner-[0-9a-f]{4}$", options: .regularExpression) != nil }

    var end: Date? { ServerUser.date(expires) }

    static func date(_ s: String?) -> Date? {
        guard let s else { return nil }
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let d = f.date(from: s) ?? ISO8601DateFormatter().date(from: s)
        guard let d, Calendar(identifier: .gregorian).component(.year, from: d) > 1 else { return nil }
        return d
    }
}

enum QR {
    /// One pixel per module with the white edge scanners need.
    static func image(_ text: String) -> CGImage? {
        guard let f = CIFilter(name: "CIQRCodeGenerator") else { return nil }
        f.setValue(Data(text.utf8), forKey: "inputMessage")
        f.setValue("L", forKey: "inputCorrectionLevel")
        guard let code = f.outputImage else { return nil }
        let edge = code.extent.insetBy(dx: -3, dy: -3)
        return CIContext().createCGImage(code.composited(over: CIImage(color: .white).cropped(to: edge)), from: edge)
    }

    static func read(_ image: CGImage) -> String? {
        let d = CIDetector(ofType: CIDetectorTypeQRCode, context: nil, options: [CIDetectorAccuracy: CIDetectorAccuracyHigh])
        return d?.features(in: CIImage(cgImage: image)).lazy.compactMap { ($0 as? CIQRCodeFeature)?.messageString }.first
    }
}

/// What was copied: text, or a picture of a QR code.
func pasted() -> String? {
    let p = NSPasteboard.general
    if let s = p.string(forType: .string) { return s }
    return NSImage(pasteboard: p)?.cgImage(forProposedRect: nil, context: nil, hints: nil).flatMap(QR.read)
}

func copy(_ text: String) {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(text, forType: .string)
}

enum ServiceState { case unknown, missing, outdated, ready }

/// Runs the bundled command line tool; every decision is made there or in the service.
enum Tool {
    static let path = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/hedioum-client").path

    struct Output { var code: Int32; var out: Data; var err: String }

    static func run(_ args: [String], input: String? = nil, program: String = path) async -> Output {
        await withCheckedContinuation { done in
            DispatchQueue.global(qos: .userInitiated).async {
                let p = Process(), out = Pipe(), err = Pipe(), inp = Pipe()
                p.executableURL = URL(fileURLWithPath: program)
                p.arguments = args
                p.standardOutput = out
                p.standardError = err
                p.standardInput = input == nil ? FileHandle.nullDevice : inp
                do { try p.run() } catch {
                    done.resume(returning: Output(code: -1, out: Data(), err: error.localizedDescription))
                    return
                }
                if let input {
                    try? inp.fileHandleForWriting.write(contentsOf: Data(input.utf8))
                    try? inp.fileHandleForWriting.close()
                }
                var errData = Data()
                let group = DispatchGroup()
                DispatchQueue.global().async(group: group) { errData = err.fileHandleForReading.readDataToEndOfFile() }
                let outData = out.fileHandleForReading.readDataToEndOfFile()
                group.wait()
                p.waitUntilExit()
                done.resume(returning: Output(code: p.terminationStatus, out: outData, err: String(decoding: errData, as: UTF8.self)))
            }
        }
    }

    /// Runs the tool and hands over each line of JSON as it arrives; returns the last one.
    static func events(_ args: [String], input: String, each: @escaping @MainActor (SetupEvent) -> Void) async -> SetupEvent? {
        let p = Process(), out = Pipe(), inp = Pipe()
        p.executableURL = URL(fileURLWithPath: path)
        p.arguments = args
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        p.standardInput = inp
        do {
            try p.run()
            try inp.fileHandleForWriting.write(contentsOf: Data(input.utf8))
            try inp.fileHandleForWriting.close()
        } catch { return nil }
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        var last: SetupEvent?
        do {
            for try await line in out.fileHandleForReading.bytes.lines {
                guard let ev = try? d.decode(SetupEvent.self, from: Data(line.utf8)) else { continue }
                last = ev
                await each(ev)
            }
        } catch { return nil }
        return last?.done == true ? last : nil
    }

    static func call(_ args: [String], input: String? = nil) async -> Response? {
        let o = await run([args[0], "--json"] + args.dropFirst(), input: input)
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return try? d.decode(Response.self, from: o.out)
    }
}

/// One line of "server-check" and "server-setup".
struct SetupEvent: Codable, Equatable {
    var step: String?
    var done: Bool?
    var fingerprint: String?
    var system: String?
    var movesSsh: Int?
    var token: String?
    var setsDomain: Bool?
    var cert: String?
    var closed: [String]?
    var installed: String?  // Hedioum's version on the server
    var outdated: Bool?
    var code: String?
    var error: String?
}

/// What the user types about a new server. Kept in memory only until the setup ends.
struct ServerForm {
    var host = ""
    var port = "22"
    var user = "root"
    var useKey = false
    var password = ""
    var keyFile = ""
    var hostKey = ""
    var hasDomain = false
    var domain = ""

    var ready: Bool { !host.trimmingCharacters(in: .whitespaces).isEmpty && !user.isEmpty && Int(port) != nil && (useKey || !password.isEmpty)
        && (!hasDomain || !domain.trimmingCharacters(in: .whitespaces).isEmpty) }

    var json: String {
        let v: [String: Any] = ["host": host, "port": Int(port) ?? 22, "user": user, "password": password,
                                "use_key": useKey, "key_file": useKey ? keyFile : "", "host_key": hostKey,
                                "domain": hasDomain ? domain : ""]
        return String(decoding: (try? JSONSerialization.data(withJSONObject: v)) ?? Data(), as: UTF8.self)
    }
}

enum SetupStage: Equatable { case form, checking, hostKey(String), confirm(SetupEvent), running(String), done(SetupEvent) }

@MainActor
final class Model: ObservableObject {
    @Published var service = ServiceState.unknown
    @Published var status = Status()
    @Published var busy = false
    @Published var message: String?
    @Published var shareUser: String?  // Share shows this user's token instead of making one
    @Published var down: Double = 0  // bytes per second
    @Published var up: Double = 0
    @Published var loginItem = FileManager.default.fileExists(atPath: Model.loginPlist)

    @Published var form = ServerForm()
    @Published var stage = SetupStage.form
    @Published var setupFailure: SetupEvent?
    @Published var updating = false  // the form updates an existing server
    @Published var restarting = false  // or restarts it, changing nothing
    @Published private(set) var tunnelID: String?  // the server updated or restarted through the tunnel
    @Published var viaSsh = false  // the server cannot do it through the tunnel: log in instead
    @Published var tunnelOffer: Server?  // to change through the tunnel, once the owner says yes
    @Published var relayed = false  // the tunnel ran through a relay when the change began
    @Published var relayFallback = false  // through a relay, the try through the tunnel failed: SSH to the server
    private var tunnelMisses = 0  // status updates without the job
    private var tunnelSeq: Int?  // the change the page follows
    /// The version Hedioum was updated to since it was last seen, until the notice is closed.
    @Published var updatedTo: String?

    var show: (() -> Void)?
    /// Made-up answers for the documentation pictures ("--demo FILE"): with them the app
    /// asks the service nothing and changes nothing.
    var demo: Response?
    var visible = false { didSet { if visible { poll() } } }
    var onChange: (() -> Void)?

    private static let loginPlist = NSHomeDirectory() + "/Library/LaunchAgents/com.hedioum.app.plist"
    private let version = Bundle.main.object(forInfoDictionaryKey: "HedioumClientVersion") as? String ?? ""
    private var last: (time: Date, rx: Int64, tx: Int64)?
    private var timer: Timer?
    private var polling = false
    private var pinged = Date.distantPast

    var locked: Bool { status.locked ?? false }
    // While the kill switch holds the network the button must turn it off, error or not.
    var isOn: Bool { locked || (status.state != "disconnected" && status.state != "error") }

    func start() { poll() }

    private func schedule() {
        timer?.invalidate()
        let moving = status.state == "connecting" || status.state == "reconnecting"
        timer = Timer.scheduledTimer(withTimeInterval: visible || moving ? 1 : 5, repeats: false) { _ in
            Task { @MainActor in self.poll() }
        }
    }

    func poll() {
        if let d = demo { return apply(d) }
        guard !polling else { return }
        polling = true
        Task {
            // Only while somebody looks, so the tunnel carries no steady beat of its own.
            let look = visible && status.state == "connected" && Date().timeIntervalSince(pinged) > 10
            if look { pinged = Date() }
            let r = await Tool.call([look ? "ping" : "status"])
            polling = false
            if !busy { apply(r) }
            schedule()
        }
    }

    private var relaunching = false

    /// After an update the service put a new app where this one was and restarted with
    /// it. This window is still the old program: it opens the new one and ends.
    private func relaunchIfUpdated(to running: String) -> Bool {
        if relaunching { return true }
        let plist = Bundle.main.bundleURL.appendingPathComponent("Contents/Info.plist")
        guard !running.isEmpty, running != version,
              let info = NSDictionary(contentsOf: plist),
              info["HedioumClientVersion"] as? String == running else { return false }
        relaunching = true
        let config = NSWorkspace.OpenConfiguration()
        config.createsNewApplicationInstance = true
        NSWorkspace.shared.openApplication(at: Bundle.main.bundleURL, configuration: config) { _, error in
            let failed = error != nil
            Task { @MainActor in
                if failed { self.relaunching = false } else { NSApp.terminate(nil) }
            }
        }
        return true
    }

    private func apply(_ r: Response?) {
        guard let r else {
            service = .missing
            status = Status()
            onChange?()
            return
        }
        guard let s = r.status else {  // answers, but not to this user
            service = .missing
            message = r.error
            return
        }
        service = demo != nil || s.version == version ? .ready : .outdated
        if service == .outdated && relaunchIfUpdated(to: s.version) { return }
        let now = Date()
        if let l = last, s.state == "connected", s.rx >= l.rx, s.tx >= l.tx {
            let dt = max(now.timeIntervalSince(l.time), 0.2)
            down = Double(s.rx - l.rx) / dt
            up = Double(s.tx - l.tx) / dt
        } else {
            down = 0
            up = 0
        }
        last = (now, s.rx, s.tx)
        if s != status { status = s }
        followTunnel()
        if demo == nil, service == .ready, !s.version.isEmpty {
            let seen = UserDefaults.standard.string(forKey: "seenVersion") ?? ""
            if seen != s.version {
                if !seen.isEmpty { updatedTo = s.version }
                UserDefaults.standard.set(s.version, forKey: "seenVersion")
            }
        }
        onChange?()
    }

    @discardableResult
    func send(_ args: [String], input: String? = nil) async -> Bool { await ask(args, input: input)?.ok ?? false }

    /// A request in the service's own words, for what has no command line of its own.
    func ask(request: [String: Any]) async -> Response? {
        guard let d = try? JSONSerialization.data(withJSONObject: request), let s = String(data: d, encoding: .utf8) else { return nil }
        return await ask(["ask"], input: s)
    }

    func ask(_ args: [String], input: String? = nil) async -> Response? {
        if let d = demo { return d }
        busy = true
        message = nil
        defer { busy = false }
        let r = await Tool.call(args, input: input)
        apply(r)
        if let r, !r.ok { message = r.error }
        return r
    }

    // MARK: setting up a new server

    var settingUp: Bool {
        switch stage {
        case .checking, .running: return true
        default: return false
        }
    }

    func resetSetup(leaving: Bool = false) {
        guard !settingUp else { return }
        if leaving {
            updating = false
            restarting = false
            tunnelOffer = nil
            viaSsh = false
        }
        stage = .form
        setupFailure = nil
        form.password = ""
        form.hostKey = ""
    }

    /// First call: shows the server's key. After the user accepts it: logs in and looks.
    func checkServer(accept key: String = "") {
        form.hostKey = key
        stage = .checking
        setupFailure = nil
        Task {
            let ev = await Tool.events(["server-check"], input: form.json) { _ in }
            if let fp = ev?.fingerprint { stage = .hostKey(fp) } else if let ev, ev.error == nil { stage = .confirm(ev) } else { fail(ev) }
        }
    }

    /// Adds a server that is already set up, or sets up a fresh one and adds it.
    func finishServer(_ found: SetupEvent) {
        stage = .running("connect")
        Task {
            var ev: SetupEvent? = found
            if found.token == nil || found.setsDomain == true {
                ev = await Tool.events(["server-setup"], input: form.json) { e in
                    if let s = e.step { self.stage = .running(s) }
                }
            }
            guard let ev, let token = ev.token else { return fail(ev) }
            // Added with --setup: this app can log in as root there, so it may update it later.
            guard await send(["add", "--setup", "--name", form.host], input: token) else {
                return fail(SetupEvent(error: message))
            }
            form = ServerForm()
            updating = false
            restarting = false
            stage = .done(ev)
        }
    }

    private func fail(_ ev: SetupEvent?) {
        setupFailure = ev ?? SetupEvent(code: "internal", error: "the setup ended unexpectedly")
        stage = .form
    }

    func chooseKey() {
        let p = NSOpenPanel()
        p.directoryURL = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".ssh")
        p.showsHiddenFiles = true
        if p.runModal() == .OK, let u = p.url { form.keyFile = u.path }
        show?()  // the dialog closed the panel
    }

    /// Replaces Hedioum on a server that has an older one; its token stays the same.
    func updateServer() {
        stage = .running("connect")
        Task {
            let ev = await Tool.events(["server-update"], input: form.json) { e in
                if let s = e.step { self.stage = .running(s) }
            }
            guard let ev, ev.code == nil, ev.error == nil else { return fail(ev) }
            form = ServerForm()
            updating = true
            stage = .done(ev)
        }
    }

    /// Restarts Hedioum on the server; nothing there changes.
    func restartServer() {
        stage = .running("connect")
        Task {
            let ev = await Tool.events(["server-restart"], input: form.json) { e in
                if let s = e.step { self.stage = .running(s) }
            }
            guard let ev, ev.code == nil, ev.error == nil else { return fail(ev) }
            form = ServerForm()
            stage = .done(ev)
        }
    }

    /// Opens the login form for a server, to update it (or, with restart, to restart it).
    /// With the server's own key it goes through the tunnel first, with no login.
    func startUpdate(_ server: Server, restart: Bool = false) {
        guard !settingUp else { return }
        form = ServerForm()
        // Changes go to the server itself, never to a relay: its direct route's address.
        form.host = server.ownAddress
        stage = .form
        setupFailure = nil
        viaSsh = false
        relayed = status.route?.relay == true
        relayFallback = false
        updating = true
        restarting = restart
        tunnelOffer = status.activeServer?.id == server.id && status.activeVer?.owner == true ? server : nil
    }

    /// The owner said yes to the change through the tunnel.
    func confirmTunnel() {
        guard let s = tunnelOffer else { return }
        tunnelOffer = nil
        viaTunnel(s)
    }

    /// Updates or restarts the server through the tunnel: the service does it with the
    /// server's own key, and its status follows. A server that cannot falls back to the
    /// login form.
    private func viaTunnel(_ server: Server) {
        tunnelID = server.id
        tunnelMisses = 0
        tunnelSeq = nil
        stage = .running("connect")
        Task {
            let r = await ask(request: ["cmd": "server-tunnel", "id": server.id, "action": restarting ? "restart" : "update"])
            guard let r, r.ok else {
                tunnelID = nil
                return tunnelEnded(SetupEvent(code: r?.code ?? "internal", error: r?.error ?? message))
            }
            tunnelSeq = r.status?.serverJob?.seq
            followTunnel()
        }
    }

    private func followTunnel() {
        guard let id = tunnelID else { return }
        guard let j = status.serverJob, j.id == id, tunnelSeq == nil || j.seq == tunnelSeq else {
            // The service restarted and forgot the job: the server's version row tells the rest.
            tunnelMisses += 1
            if tunnelMisses > 5 {
                tunnelID = nil
                let lang = UserDefaults.standard.string(forKey: "language") ?? (Locale.preferredLanguages.first?.hasPrefix("fa") == true ? "fa" : "en")
                let t = T(lang: Lang(rawValue: lang) ?? .en)
                tunnelEnded(SetupEvent(code: "internal", error: t("The app lost track of the change. Check the server's version.",
                                                                   "برنامه پیگیری تغییر را از دست داد. نسخه‌ی سرور را بررسی کنید.")))
            }
            return
        }
        tunnelMisses = 0
        guard j.done == true else {
            let step = j.step ?? "connect"
            if stage != .running(step) { stage = .running(step) }
            return
        }
        tunnelID = nil
        tunnelEnded(SetupEvent(installed: j.installed, code: j.code, error: j.error))
    }

    private func tunnelEnded(_ ev: SetupEvent) {
        message = nil
        relayFallback = relayed && ev.code != nil
        if ev.code == "tunnel_unsupported" {
            viaSsh = true
            stage = .form
            return
        }
        if ev.code != nil { return fail(ev) }
        stage = .done(ev)
    }

    func toggleIfOff() { if !isOn { toggle() } }

    func toggle() { Task { await send([isOn ? "down" : "up"]) } }

    func change(_ values: [String: Any]) {
        guard let d = try? JSONSerialization.data(withJSONObject: values) else { return }
        Task { await send(["settings", String(decoding: d, as: UTF8.self)]) }
    }

    func saveDirect(_ text: String) async -> Bool {
        let list = text.split(whereSeparator: { $0.isWhitespace || $0 == "," }).map(String.init)
        guard let d = try? JSONSerialization.data(withJSONObject: ["direct": list]) else { return false }
        return await send(["settings", String(decoding: d, as: UTF8.self)])
    }

    /// Runs the tool as administrator. macOS shows its own password dialog; the app
    /// never sees the password.
    private func asAdmin(_ arguments: String) async -> Bool {
        busy = true
        message = nil
        defer { busy = false }
        let o = await Tool.run([
            "-e", "on run argv",
            "-e", "do shell script quoted form of (item 1 of argv) & \" \" & (item 2 of argv) with administrator privileges",
            "-e", "end run", Tool.path, arguments,
        ], program: "/usr/bin/osascript")
        if o.code != 0 && !o.err.contains("-128") { message = o.err }  // -128: the user cancelled
        return o.code == 0
    }

    func install() {
        Task {
            _ = await asAdmin("install --uid \(getuid())")
            apply(await Tool.call(["status"]))
        }
    }

    func uninstall() {
        Task {
            guard await asAdmin("uninstall") else { return }
            setLoginItem(false)
            apply(nil)
        }
    }

    func setLoginItem(_ on: Bool) {
        Task {
            let o = await Tool.run(["login-item", on ? "on" : "off", Bundle.main.bundlePath])
            if o.code != 0 { message = o.err }
            loginItem = FileManager.default.fileExists(atPath: Model.loginPlist)
        }
    }

    func saveReport() {
        Task {
            busy = true
            let o = await Tool.run(["diag"])
            busy = false
            let f = DateFormatter()
            f.locale = Locale(identifier: "en_US_POSIX")
            f.dateFormat = "yyyyMMdd-HHmmss"
            let url = FileManager.default.homeDirectoryForCurrentUser
                .appendingPathComponent("Downloads/hedioum-report-\(f.string(from: Date())).txt")
            do {
                try (o.out + Data(o.err.utf8)).write(to: url)
                NSWorkspace.shared.activateFileViewerSelecting([url])
            } catch { message = error.localizedDescription }
        }
    }

    func quit() {
        Task {
            if isOn { await send(["down"]) }
            NSApp.terminate(nil)
        }
    }
}
