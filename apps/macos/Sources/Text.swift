import Foundation

enum Lang: String { case en, fa }

/// The two languages side by side, so neither can be forgotten.
struct T {
    let lang: Lang
    func callAsFunction(_ en: String, _ fa: String) -> String { lang == .fa ? fa : en }

    func state(_ s: String) -> String {
        switch s {
        case "connected": return self("Connected", "وصل")
        case "connecting": return self("Connecting…", "در حال اتصال…")
        case "reconnecting": return self("Reconnecting…", "در حال اتصال دوباره…")
        case "error": return self("Not connected", "وصل نشد")
        default: return self("Disconnected", "قطع")
        }
    }

    func step(_ s: String) -> String {
        switch s {
        case "download": return self("Downloading Hedioum on the server…", "دانلود هدیوم روی سرور…")
        case "configure": return self("Setting up the server…", "تنظیم سرور…")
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
        case "setup_reverted": return self("The setup did not pass its test, so it was undone.", "تنظیم سرور از تست رد نشد و تغییرات برگردانده شد.") + more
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
        case "up": return self("\(p.pipes) in use", "\(p.pipes) اتصال") + (p.ping.map { $0 > 0 ? " · \($0) ms" : "" } ?? "")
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
        case "bad_token": return self("The pairing token is not valid.", "توکن اتصال معتبر نیست.")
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
