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
