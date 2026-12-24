import Foundation

enum Lang: String { case en, fa }

/// The two languages side by side, so neither can be forgotten.
struct T {
    let lang: Lang
    func callAsFunction(_ en: String, _ fa: String) -> String { lang == .fa ? fa : en }

    /// What the tunnel is; the button's action is action(_:).
    func state(_ s: String) -> String {
        switch s {
        case "connected": return self("Connected", "وصل است")
        case "connecting": return self("Connecting…", "در حال اتصال…")
        case "reconnecting": return self("Reconnecting…", "در حال اتصال دوباره…")
        case "error": return self("Not connected", "وصل نشد")
        default: return self("Disconnected", "قطع است")
        }
    }

    func action(_ on: Bool) -> String { on ? self("Disconnect", "قطع کردن") : self("Connect", "وصل شدن") }

    /// A count inside a sentence: Persian digits in Persian prose. Addresses, ports and
    /// measurements keep Latin digits everywhere.
    /// When the next speed test may start: "You can test again in 2:31."
    func speedAgain(_ s: Int) -> String {
        let m = String(format: "%d:%02d", s / 60, s % 60)
        let local = lang == .fa ? String(m.map { c in c.wholeNumberValue.map { Array("۰۱۲۳۴۵۶۷۸۹")[$0] } ?? c }) : m
        return self("You can test again in \(m).", "\(local) دیگر می‌توانید دوباره تست کنید.")
    }

    func n(_ v: Int) -> String {
        guard lang == .fa else { return String(v) }
        let fa = Array("۰۱۲۳۴۵۶۷۸۹")
        return String(String(v).map { c in c.wholeNumberValue.map { fa[$0] } ?? c })
    }

    /// Kept left to right inside right-to-left text.
    func ltr(_ s: String) -> String { "\u{2066}" + s + "\u{2069}" }

    /// The way the tunnel goes: "Relay · tehran-1" or "Direct".
    func route(_ r: ServerRoute) -> String { r.relay ? relay(r.name ?? "") : self("Direct", "مستقیم") }

    private func relay(_ name: String) -> String { self("Relay · ", "رله · ") + ltr(name) }

    /// One choice of the Route setting: "auto", "direct" or "relay:NAME".
    func routeChoice(_ key: String) -> String {
        switch key {
        case "auto": return self("Auto (recommended)", "خودکار (پیشنهادی)")
        case "direct": return self("Direct", "مستقیم")
        default: return relay(String(key.dropFirst("relay:".count)))
        }
    }

    var routeHelp: String {
        self("Auto picks the route that works and is faster, and sticks to it. Direct goes straight to the server. A relay goes through a server inside Iran.",
             "خودکار راهی را که کار می‌کند و سریع‌تر است انتخاب می‌کند و روی آن می‌ماند. مستقیم یک‌راست به سرور می‌رود. رله از یک سرور داخل ایران می‌گذرد.")
    }

    func ms(_ v: Int?) -> String { v.map { $0 > 0 ? ltr("\($0) ms") : "—" } ?? "…" }

    func portsOk(_ ok: Int, _ all: Int) -> String { self("\(ok) of \(all) ports OK", "\(n(ok)) از \(n(all)) پورت سالم") }

    var protectionOn: String { self("Protection: internet is blocked if the tunnel drops", "محافظت: اگر تانل قطع شود اینترنت بسته می‌شود") }
    var protectionOff: String { self("Protection off: your real address can leak", "محافظت خاموش: آی‌پی واقعی ممکن است لو برود") }
    var aboveSafe: String { self("Speed above the safe zone", "سرعت بالاتر از محدوده‌ی امن") }

    func preset(_ p: String) -> String {
        switch p {
        case "careful": return self("Careful", "محتاط")
        case "fast": return self("Fast", "سریع")
        default: return self("Balanced", "متعادل")
        }
    }

    var speedWarning: String {
        self("Above 75 Mbit/s the traffic is easier to detect. Your server may get blocked.",
             "بالاتر از ۷۵ مگابیت، ترافیک راحت‌تر شناسایی می‌شود و ممکن است سرور فیلتر شود.")
    }
    var noLimitWarning: String { self("Only for server-to-server or very fast links.", "فقط برای ارتباط سرور به سرور یا خط خیلی سریع.") }
    var speedTestCost: String {
        self("It uses about 50 MB and makes heavy traffic. Use it rarely.", "حدود ۵۰ مگابایت مصرف می‌کند و ترافیک پرحجمی می‌سازد. کم استفاده کنید.")
    }
    func verdict(_ percent: Int) -> String { self("The tunnel gives \(percent)% of your line", "تانل \(n(percent))٪ از خط شما را می‌دهد") }

    func updateReady(_ v: String) -> String { self("Version \(v) is ready", "نسخه‌ی \(v) آماده است") }

    func updateProblem(_ code: String?, _ error: String?) -> String? {
        switch code {
        case nil, "": return error
        case "offline": return self("The update server could not be reached.", "سرور به‌روزرسانی در دسترس نبود.")
        case "bad_signature": return self("The download did not carry Hedioum's signature and was thrown away.", "فایل دانلودشده امضای هدیوم را نداشت و پاک شد.")
        case "no_asset": return self("This version has no file for this device yet.", "این نسخه هنوز فایلی برای این دستگاه ندارد.")
        default: return self("The update failed: ", "به‌روزرسانی انجام نشد: ") + (error ?? "")
        }
    }

    func checkEvery(_ v: String) -> String {
        switch v {
        case "weekly": return self("Weekly", "هفتگی")
        case "never": return self("Never", "هرگز")
        default: return self("Daily", "روزانه")
        }
    }

    /// Which side must update so the two work together again.
    func compat(_ c: String?) -> String? {
        switch c {
        case "update_server": return self("This server runs a Hedioum too old for this app. The server must be updated.",
                                          "هدیوم روی این سرور برای این برنامه قدیمی است. سرور باید به‌روز شود.")
        case "update_app": return self("This server is newer than this app. Update the app.", "این سرور از این برنامه تازه‌تر است. برنامه را به‌روز کنید.")
        default: return nil
        }
    }

    /// The steps of setting up a server, in order; see step(_:).
    static let steps = ["connect", "download", "configure", "verify"]
    static let restartSteps = ["connect", "restart", "verify"]
    static let tunnelSteps = ["connect", "download", "verify"]  // an update through the tunnel

    func stepOf(_ i: Int, _ of: Int) -> String { self("Step \(i) of \(of)", "مرحله‌ی \(n(i)) از \(n(of))") }

    func step(_ s: String) -> String {
        switch s {
        case "download": return self("Downloading Hedioum on the server…", "دانلود هدیوم روی سرور…")
        case "configure": return self("Setting up the server…", "تنظیم سرور…")
        case "restart": return self("Restarting Hedioum on the server…", "ری‌استارت هدیوم روی سرور…")
        case "verify": return self("Testing the login and the tunnel…", "تست ورود و تانل…")
        default: return self("Connecting to the server…", "اتصال به سرور…")
        }
    }

    func setupProblem(_ e: SetupEvent) -> String {
        let more = e.error.map { "\n\n" + $0 } ?? ""
        switch e.code {
        case "unreachable": return self("The server does not answer at this address and port.", "سرور روی این آدرس و پورت جواب نمی‌دهد.")
        case "login_failed": return self("The server did not accept this user and password or key.", "سرور این نام کاربری و رمز یا کلید را قبول نکرد.") + (e.error.map { $0.contains("unable to authenticate") || $0.contains("message type 51") } == true ? "" : more)
        case "host_key_changed": return self("The server's key changed since you accepted it. Stop if you did not expect this.", "کلید سرور نسبت به چیزی که تأیید کردید عوض شده است. اگر انتظارش را نداشتید ادامه ندهید.")
        case "not_root": return self("This user cannot run commands as root without a password. Use root.", "این کاربر بدون رمز دسترسی root ندارد. با root وارد شوید.")
        case "password_expired": return self("The server wants a new password. Log in once in Terminal, change it, then come back.", "سرور رمز تازه می‌خواهد. یک بار از ترمینال وارد شوید، رمز را عوض کنید و برگردید.")
        case "unsupported_server": return self("This server is not supported. A fresh Ubuntu or Debian works.", "این سرور پشتیبانی نمی‌شود. یک اوبونتو یا دبیان تازه مناسب است.") + more
        case "ports_busy": return self("Other programs use ports the tunnel needs. Nothing was changed. Ports: ", "برنامه‌های دیگری از پورت‌های لازم استفاده می‌کنند. چیزی تغییر نکرد. پورت‌ها: ") + (e.error ?? "")
        case "server_is_hub": return self("This server is set up as an Iran hub, not as a foreign server.", "این سرور به عنوان هاب ایران تنظیم شده، نه سرور خارج.")
        case "bad_domain": return self("This is not a domain. Example: panel.example.com", "این یک دامنه نیست. نمونه: panel.example.com")
        case "domain_unset": return self("The domain has no address yet. At your domain provider, add an A record with the server's address, wait a few minutes and try again.",
                                         "این دامنه هنوز به جایی وصل نیست. در پنل دامنه یک رکورد A با آی‌پی سرور بسازید، چند دقیقه صبر کنید و دوباره امتحان کنید.") + more
        case "domain_elsewhere": return self("The domain points to another address. Its A record must be this server, with no AAAA record and no CDN proxy (in Cloudflare: gray cloud).",
                                             "این دامنه به آدرس دیگری وصل است. رکورد A باید آی‌پی همین سرور باشد، رکورد AAAA نداشته باشد و پروکسی CDN خاموش باشد (در کلودفلر: ابر خاکستری).") + more
        case "no_cert_port": return self("A certificate needs port 80 or 443, and Hedioum uses neither on this server.", "گرفتن گواهی پورت ۸۰ یا ۴۴۳ می‌خواهد و هدیوم روی این سرور از هیچ‌کدام استفاده نمی‌کند.")
        case "no_direct_route":
            return self("This connection has relays only, and a relay never carries changes of the server. The owner updates and restarts the server over its direct route.",
                        "این اتصال فقط رله دارد و رله هیچ‌وقت تغییرِ سرور را جابه‌جا نمی‌کند. صاحب سرور، سرور را از مسیر مستقیم به‌روز یا ری‌استارت می‌کند.")
        case "setup_reverted": return self("The setup did not pass its test, so it was undone.", "تنظیم سرور از تست رد نشد و تغییرات برگردانده شد.") + more
        case "server_busy": return self("The server changed a moment ago or is still busy with it. Try again in a few minutes.", "سرور همین الان تغییر کرده یا هنوز مشغول آن است. چند دقیقه‌ی دیگر دوباره امتحان کنید.")
        default: return e.error ?? self("The setup failed.", "تنظیم سرور انجام نشد.")
        }
    }

    /// The service a port poses as.
    func mimic(_ m: String) -> String {
        ["ssh": "SSH", "tls": "HTTPS", "https-alt": "HTTPS (alt)", "smtp": "SMTP", "smtps": "SMTPS", "imap": "IMAP", "imaps": "IMAPS",
         "directadmin": "DirectAdmin", "docker": "Docker", "grafana": "Grafana", "prometheus": "Prometheus", "cpanel": "cPanel",
         "whm": "WHM", "webmail": "Webmail", "postgres": "PostgreSQL", "mysql": "MySQL"][m] ?? m
    }

    func port(_ p: PortStatus) -> String {
        let why: String
        switch p.reason {
        case "refused": why = self("closed on the server", "روی سرور بسته است")
        case "silent": why = self("no answer, perhaps filtered", "جواب نمی‌دهد، شاید فیلتر است")
        case "handshake": why = self("cut off, perhaps filtered", "وصل و قطع می‌شود، شاید فیلتر است")
        default: why = self("not reachable", "در دسترس نیست")
        }
        switch p.state {
        case "up": return self("\(p.pipes) in use", "\(n(p.pipes)) اتصال") + (p.ping.map { $0 > 0 ? " · " + ltr("\($0) ms") : "" } ?? "")
        case "ready": return self("works, not in use", "سالم، بدون اتصال")
        case "unstable": return self("unstable: ", "ناپایدار: ") + why
        case "down": return why
        default: return self("not tried yet", "هنوز امتحان نشده")
        }
    }

    /// Megabits per second; digits and unit read left to right in both languages.
    func mbit(_ v: Double?) -> String {
        guard let v, v > 0 else { return "—" }
        return String(format: v >= 100 ? "%.0f Mbit/s" : "%.1f Mbit/s", v)
    }

    func speedPhase(_ p: String?) -> String {
        switch p {
        case "line_down": return self("Measuring the line: download…", "اندازه‌گیری خط: دانلود…")
        case "line_up": return self("Measuring the line: upload…", "اندازه‌گیری خط: آپلود…")
        case "tunnel_down": return self("Measuring the tunnel: download…", "اندازه‌گیری تانل: دانلود…")
        case "tunnel_up": return self("Measuring the tunnel: upload…", "اندازه‌گیری تانل: آپلود…")
        default: return self("Starting…", "شروع…")
        }
    }

    func speedProblem(_ s: SpeedTest) -> String? {
        switch s.code {
        case nil, "": return nil
        case "canceled": return self("Stopped before the end.", "پیش از پایان متوقف شد.")
        case "old_server": return self("The server is too old for this test. Update Hedioum on the server.",
                                       "سرور برای این تست قدیمی است. هدیوم را روی سرور به‌روز کنید.")
        default: return self("The test did not finish: ", "تست تمام نشد: ") + (s.error ?? "")
        }
    }

    var speedHelp: String {
        self("Line to the server: your internet to the server, on one connection of its own, without the tunnel's speed limits. "
             + "Through the tunnel: what your apps get now, over the tunnel's connections and their limits. "
             + "Neither includes the server's own internet, so web sites can be slower.",
             "خط تا سرور: سرعت اینترنت شما تا سرور، روی یک اتصال جدا و بدون محدودیت‌های تانل. "
             + "از داخل تانل: سرعتی که برنامه‌ها همین حالا می‌گیرند، روی اتصال‌های تانل و با محدودیت‌هایشان. "
             + "هیچ‌کدام اینترنت خود سرور را در بر نمی‌گیرد، پس سایت‌ها ممکن است کندتر باشند.")
    }

    func problem(_ code: String?, _ text: String?) -> String? {
        switch code {
        case nil, "": return text
        case "offline": return self("This Mac has no internet connection.", "مک به اینترنت وصل نیست.")
        case "unreachable":
            return self("The server does not answer. Check that it is running. On a public Wi-Fi, disconnect here and sign in to the network first.",
                        "سرور جواب نمی‌دهد. روشن بودن سرور را بررسی کنید. اگر وای‌فای عمومی است، اول اینجا قطع کنید و وارد صفحه‌ی ورود وای‌فای شوید.")
        case "other_vpn": return self("Another VPN is on. Turn it off and try again.", "یک VPN دیگر روشن است. خاموشش کنید و دوباره امتحان کنید.")
        case "relay_unreachable":
            return self("The relay does not answer on any port: it may be off or blocked. Hedioum keeps trying; if it lasts, tell the server's owner.",
                        "رله روی هیچ پورتی جواب نمی‌دهد: ممکن است خاموش یا مسدود باشد. هدیوم دوباره تلاش می‌کند؛ اگر ادامه داشت، به صاحب سرور خبر دهید.")
        case "relay_no_server":
            return self("The relay answers, but the server does not answer through it. Hedioum keeps trying; if it lasts, tell the server's owner.",
                        "رله جواب می‌دهد، ولی سرور از طریق آن جواب نمی‌دهد. هدیوم دوباره تلاش می‌کند؛ اگر ادامه داشت، به صاحب سرور خبر دهید.")
        case "bad_token": return self("The pairing token is not valid.", "توکن اتصال معتبر نیست.")
        case "account_disabled":
            return self("The server's owner has turned this connection off. Ask them to turn it on again.",
                        "صاحب سرور این اتصال را خاموش کرده است. از او بخواهید دوباره روشنش کند.")
        case "account_expired":
            return self("This connection has expired. Ask the server's owner to extend it.",
                        "مهلت این اتصال تمام شده است. از صاحب سرور بخواهید تمدیدش کند.")
        case "account_quota":
            return self("The traffic of this connection is used up. Ask the server's owner for more.",
                        "حجم این اتصال تمام شده است. از صاحب سرور بخواهید حجم بیشتری بدهد.")
        case "account_devices":
            return self("This connection is in use on as many devices as it allows. Disconnect one of them; this one tries again by itself.",
                        "این اتصال روی حداکثر تعداد دستگاه مجاز در حال استفاده است. یکی را قطع کنید؛ این دستگاه خودش دوباره تلاش می‌کند.")
        case "share_unreachable":
            return self("Sharing makes a separate user on the server, and the server does not answer from here. Try again when it is reachable.",
                        "اشتراک یک کاربر جدا روی سرور می‌سازد و سرور از اینجا جواب نمی‌دهد. وقتی سرور در دسترس بود دوباره امتحان کنید.")
        case "users_unsupported":
            return self("This server runs an older Hedioum: users need v0.13 or newer. Update the server first.",
                        "روی این سرور هدیوم قدیمی‌تری هست: کاربرها نسخه‌ی ۰.۱۳ یا جدیدتر می‌خواهند. اول سرور را به‌روز کنید.")
        case "users_not_owner":
            return self("This connection is a user's. Only the server's own token can manage its users.",
                        "این اتصال مال یک کاربر است. فقط توکن خود سرور می‌تواند کاربرها را مدیریت کند.")
        case "share_failed":
            return self("The server could not make a user to share with. Check its log, or update it.",
                        "سرور نتوانست برای اشتراک کاربر بسازد. لاگ سرور را ببینید یا به‌روزش کنید.")
        case "kill_switch":
            return self("The kill switch could not block the internet outside the tunnel, so the tunnel stays off. Turn the kill switch off in Settings to connect without it, or save a report and send it.",
                        "قطع خودکار اینترنت نتوانست اینترنتِ بیرون از تانل را ببندد، برای همین تانل خاموش ماند. برای وصل شدن بدون آن، قطع خودکار را در تنظیمات خاموش کنید، یا گزارش را ذخیره کنید و بفرستید.")
        case "permission": return self("macOS refused the network change. Save a report and send it to support.", "macOS اجازه‌ی تغییر شبکه را نداد. گزارش را ذخیره کنید و بفرستید.")
        default: return text
        }
    }
}

func bytes(_ n: Double) -> String {
    let units = ["B", "KB", "MB", "GB", "TB"]
    var v = n, i = 0
    while v >= 1000 && i < units.count - 1 { v /= 1000; i += 1 }
    return String(format: i == 0 || v >= 100 ? "%.0f %@" : "%.1f %@", v, units[i])
}
