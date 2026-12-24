# هدیوم — Hedioum Pool Tunnel

[![Latest release](https://img.shields.io/github/v/release/hedioum/Hedioum-Pool-Tunnel?color=blue&label=release)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/total?color=brightgreen&label=downloads)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)
[![License: GPL-3.0](https://img.shields.io/github/license/hedioum/Hedioum-Pool-Tunnel?color=blue)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/hedioum/Hedioum-Pool-Tunnel/ci.yml?branch=main&label=CI)](https://github.com/hedioum/Hedioum-Pool-Tunnel/actions/workflows/ci.yml)
[![Stars](https://img.shields.io/github/stars/hedioum/Hedioum-Pool-Tunnel?style=flat)](https://github.com/hedioum/Hedioum-Pool-Tunnel/stargazers)

🌐 **[🇬🇧 English](README.md)** · **🇮🇷 فارسی** · **[🇷🇺 Русский](README.ru.md)** · **[🇨🇳 中文](README.zh.md)** · **[وب‌سایت](https://hedioum.github.io/Hedioum-Pool-Tunnel/)**

هدیوم ترافیک تو را از فیلترینگ مبتنی بر DPI پنهان می‌کند. تونل رمزشده‌اش شبیه ترافیک
معمولی SSH، HTTPS، ایمیل، دیتابیس یا پنل هاستینگ دیده می‌شود. سه جور کار می‌کند:

- **سرور ↔ سرور:** یک هاب داخل شبکه‌ی فیلترشده به یک سرور خارج تونل می‌زند؛ برای کاربران
  ایکس‌یوآی (X-UI) / SOCKS، یک اینترفیس TUN، کل یک LAN (حالت Gateway) یا روتر میکروتیک.
- **دستگاه → سرور:** برنامه‌های اندروید، ویندوز، مک و لینوکس گوشی یا کامپیوتر را مستقیم
  به سرور خارج وصل می‌کنند. هاب لازم نیست.
- **دستگاه → رله → سرور (نسخه‌ی ۰.۱۴ به بالا):** یک رله داخل شبکه‌ی فیلترشده ترافیک
  برنامه‌ها را به سرور خارج می‌رساند، بدون اینکه بتواند آن را بخواند.

```text
Server ↔ server   users ─▶ [ hub ] ══ disguised tunnel ══▶ [ foreign server ] ─▶ internet
                  (X-UI, SOCKS, TUN, whole LAN, MikroTik)
Device → server   [ Hedioum app ]  ══ disguised tunnel ══▶ [ foreign server ] ─▶ internet
                  (Android, Windows, macOS, Linux)
With a relay      [ Hedioum app ]  ══▶ [ relay, cannot read it ] ══▶ [ foreign server ] ─▶ internet
```

<a id="quick-access"></a>

## 🧭 دسترسی سریع

| چه می‌خواهی؟ | برای |
|---|---|
| 📱 **[برنامه‌ها](#download)** · اندروید · ویندوز · مک · لینوکس | وصل کردن گوشی یا کامپیوتر به سرورت |
| 🖥 **[سرور](docs/SERVER.fa.md)** · نصب تک‌خطی، CLI، پنل | راه‌اندازی سرور خارج، و اگر خواستی یک هاب |
| 🔁 **[رله](docs/SERVER.fa.md#relays)** · `setup-relay` | یک سرور داخل کشور، بین برنامه‌ها و سرور خارج |
| 📡 **[میکروتیک](docs/MIKROTIK.fa.md)** · کانتینر RouterOS | فرستادن کل یک LAN از دل تونل، از خود روتر |
| 🐳 **[Docker](docs/SERVER.fa.md#docker)** · `ghcr.io/hedioum/pool-tunnel` | اجرای هاب داخل کانتینر |
| 🔧 **[ساخت از منبع](docs/SERVER.fa.md#build)** | کامپایل باینری به دست خودت |

<a id="download"></a>

## ⬇️ دانلود

| سیستم | دانلود (با تعداد دانلود) | پیش‌نیاز |
|---|---|---|
| 🤖 **اندروید** | [![arm64 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-0.13.1-android-arm64.apk?displayAssetName=false&label=arm64%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-0.13.1-android-arm64.apk) [![armv7 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-0.13.1-android-armv7.apk?displayAssetName=false&label=armv7%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-0.13.1-android-armv7.apk) | اندروید ۹ به بالا (armv7 برای گوشی‌های قدیمی) |
| 🪟 **ویندوز** | [![x64 installer](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-windows-x64-setup.exe?displayAssetName=false&label=x64%20installer&color=0078D4&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-windows-x64-setup.exe) | ویندوز ۱۰ نسخه‌ی 1809 یا ۱۱، ۶۴ بیتی |
| 🍎 **مک** | [![DMG](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/Hedioum-0.13.1.dmg?displayAssetName=false&label=universal%20DMG&logo=apple&color=555555&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/Hedioum-0.13.1.dmg) | مک‌اواس ۱۳ به بالا، سری M یا اینتل |
| 🐧 **لینوکس amd64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-amd64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-amd64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-amd64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-amd64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-amd64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-amd64.tar.gz) | systemd؛ اوبونتو، دبیان، فدورا، آرچ |
| 🐧 **لینوکس arm64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-arm64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-arm64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-arm64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-arm64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-arm64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-arm64.tar.gz) | systemd؛ اوبونتو، دبیان، فدورا، آرچ |
| 🖥 **سرور** | `bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)` <br> یا باینری: [![amd64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-tunnel?displayAssetName=false&label=amd64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-tunnel) [![arm64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-tunnel-arm64?displayAssetName=false&label=arm64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-tunnel-arm64) [![armv7](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-tunnel-armv7?displayAssetName=false&label=armv7&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-tunnel-armv7) | سرور لینوکسی با systemd، با دسترسی root |

نسخه‌های قدیمی‌تر و همه‌ی فایل‌ها: **[همه‌ی انتشارها](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)** ·
هر انتشار امضا شده است: **[بررسی درستی فایل](docs/CLIENTS.fa.md#verify)** ·
راهنمای نصب برای هر سیستم: **[برنامه‌های کاربر](docs/CLIENTS.fa.md#install)**.

<a id="quick-start"></a>

## 🚀 شروع سریع

۱. **سرور را نصب کن**، روی یک VPS بیرون از شبکه‌ی فیلترشده، با دسترسی root:

       bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

   بعد در راه‌اندازی که باز می‌شود **Foreign Egress Node (Target)** را انتخاب کن.

۲. **توکن اتصال (pairing token) را بگیر**، روی همان سرور:

       sudo hedioum-tunnel pairing-token

۳. **در برنامه اضافه‌اش کن**: توکن را بچسبان (یا کد QR را از برنامه‌ی هدیوم دیگری اسکن کن)
   و دکمه‌ی بزرگ را بزن. هنوز سرور نداری؟ در برنامه «هنوز سرور ندارید؟ بسازید» را بزن تا
   سرور را از راه SSH برایت نصب و راه‌اندازی کند.

برای تونل سرور ↔ سرور (هاب، ایکس‌یوآی، حالت Gateway) **[راهنمای سرور](docs/SERVER.fa.md)** را ببین.

<a id="features"></a>

## 🌟 ویژگی‌ها

- **۱۶ استتار در قالب شخصیت‌های منسجم:** SSH، HTTPS، ایمیل، دیتابیس و پنل‌های هاستینگ/دِوآپس
  (cPanel، WHM، DirectAdmin، Grafana و…) که در قالب هویت‌هایی چیده می‌شوند که هر ادمین واقعی
  می‌شناسد. پروب غیرمجاز به `sshd` واقعی، لاگین یک پنل یا یک decoyِ وبِ مخصوص هر نصب می‌رسد.
- **گواهی واقعی:** با دامنه، گواهی Let's Encrypt با تمدید خودکار؛ بدون دامنه، گواهی
  self-signed یا شخصیت پنل DirectAdmin.
- **رمزنگاری مدرن:** ChaCha20-Poly1305 با کلیدی که با HKDF از توکنت ساخته می‌شود. توکن هیچ‌وقت
  روی سیم نمی‌رود؛ احراز وابسته به کانال جلوی MITM را می‌گیرد.
- **سخت برای شناسایی:** سقف پهنای‌باند نوسانی برای هر اتصال، عمر اتصالِ پروتکل‌آگاه و ترکیب
  استتارِ مخصوص هر نصب؛ هیچ دو سروری شبیه هم نیستند.
- **سریع و خودترمیم:** استخرهای Chaos Mesh بر اساس پهنای‌باند واقعی بزرگ و کوچک می‌شوند و بدون
  قطعی drain می‌شوند؛ مسابقه‌ی اتصالِ چندپورته از پورتِ بسته عبور می‌کند؛ BBR پیش‌فرض روشن است.
- **TCP و UDP کامل، بدون نشتی DNS:** QUIC/HTTP3 و تماس صوتی/تصویری کار می‌کنند، DNS روی سرور
  خارج resolve می‌شود، IPv6 اختیاری است.
- **رله کور:** یک سرور داخل کشور بین برنامه‌ها و سرور خارج بگذار. هر اتصال بین برنامه و سرور
  خارج جداگانه رمز می‌شود، پس رله نه مقصد را می‌بیند و نه محتوا را. برنامه خودش مسیر را
  انتخاب می‌کند و اگر یکی از کار افتاد، سراغ بعدی می‌رود.
- **کاربران:** به هر نفر توکن خودش را بده، با سقف حجم، دستگاه و زمان، و تعیین کن از کدام
  رله‌ها استفاده کند.
- **کل شبکه:** اینترفیس TUN، حالت Gatewayِ شفاف، میکروتیک/RouterOS و یک ایمیج Docker
  کوچک چندمعماری.
- **برنامه‌ها با قطع اینترنت هنگام قطعی (kill switch):** اندروید، ویندوز، مک و لینوکس؛
  به‌روزرسانی امضاشده با یک کلیک؛ برنامه حتی می‌تواند سرورت را از راه SSH راه
  بیندازد و از داخل تونل به‌روز یا ری‌استارتش کند.
- **مدیریت آسان:** نصب تک‌خطی، اتصال با چسباندن یک توکن، پنل ترمینالی، به‌روزرسانی امن با
  بازگشت خودکار، speedtest/probe/بررسی اعتبار آی‌پی، اشتراک پورت ۴۴۳ با سرویسی دیگر، و سپردن
  ترافیک به یک پراکسی محلی (3x-ui / WARP).

<p>
  <img src="docs/screenshots/android-connected-fa.png" height="320" alt="اندروید: وصل است">
  <img src="docs/screenshots/android-server-setup-fa.png" height="320" alt="اندروید: ساخت سرور از راه SSH">
  <img src="docs/screenshots/macos-menubar-fa.png" height="320" alt="نوار منوی مک">
  <img src="docs/screenshots/linux-connected-fa.png" height="320" alt="لینوکس: وصل است">
</p>

<a id="docs"></a>

## 📚 مستندات

| صفحه | محتوا |
|---|---|
| 📱 **[برنامه‌های کاربر](docs/CLIENTS.fa.md)** | شروع کار، نصب روی هر سیستم، به‌روزرسانی، حذف، رفع اشکال، بررسی درستی فایل |
| 🖥 **[سرور](docs/SERVER.fa.md)** | نصب و به‌روزرسانی (حتی وقتی گیت‌هاب بسته است)، کاربران، رله، نصب غیرتعاملی، عیب‌یابی، پنل، Docker، ساخت از منبع |
| 🏗 **[چطور کار می‌کند](docs/ARCHITECTURE.fa.md)** | معماری، توپولوژی و همه‌ی ویژگی‌ها با جزئیات |
| 📡 **[میکروتیک](docs/MIKROTIK.fa.md)** | Gateway برای کل LAN در کانتینر RouterOS، گام‌به‌گام |
| 🚀 [Deployment](docs/DEPLOY.md) · [Disguises](docs/MIMICS.md) · [Port 443 / front proxy](docs/FRONT_PROXY.md) · [Local proxy egress](docs/EGRESS_UPSTREAM.md) · [CDN fronting](docs/CDN_FRONTING.md) · [Updates and signing](docs/UPDATES.md) | راهنماهای تفصیلی (انگلیسی) |

<a id="support"></a>

## ☕ حمایت و کمک مالی

اگر این پروژه برای حفظ اینترنت آزاد به دردت خورد و خواستی از ادامه‌ی توسعه‌اش حمایت کنی، می‌توانی به تیم یک قهوه مهمان بدهی!

**آدرس‌های کیف پول (USDT / Tether):**
- **TRC20 (ترون):** TRhwZFoHRZ9oux4emFXTj63aib9nuC2J2J
- **BEP20 (BSC):** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **ERC20 (اتریوم):** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **TON (The Open Network):** UQCqq0wYNDVhq9AXAZ5vOQ2ZgMmP6O0UTgvU1YhNeIpkUp1s

ممنون از حمایتت! 🙏

## 📄 مجوز

[GPL-3.0](LICENSE).
