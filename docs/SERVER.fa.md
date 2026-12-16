🌐 **[🇬🇧 English](SERVER.md)** · **🇮🇷 فارسی** · **[🇷🇺 Русский](SERVER.ru.md)** · **[🇨🇳 中文](SERVER.zh.md)** · **[↩ بازگشت به README](../README.fa.md)**

# 🖥 سرور: نصب، مدیریت و Docker

<a id="install"></a>

## 🚀 نصب و به‌روزرسانی

باینری خودکفاست: خودش سرویس systemd را می‌سازد، فایروال را باز می‌کند و کانفیگ را مدیریت می‌کند — پس `install.sh` فقط یک لانچرِ نازک است (تشخیص معماری → دانلود → اجرای باینری). راهنمای کامل (شامل نصب غیرتعاملی و مسیر «گیت‌هاب بسته است») در **[docs/DEPLOY.md](DEPLOY.md)**.

**ترتیب نصب:** اول نود **خارج (Egress)** را نصب کن تا توکن ساخته شود؛ نود ایران به این توکن نیاز دارد.

### نصب تک‌خطی (وقتی گیت‌هاب در دسترس است)
روی هر VPS به‌صورت root اجرا کن (اول خارج):

    bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

### نصب دستی (وقتی گیت‌هاب بسته است)
باینریِ مطابق معماری (`hedioum-tunnel` برای x86 / `hedioum-tunnel-arm64` برای ARM) را روی سرور کپی کن، بعد:

    chmod +x hedioum-tunnel && ./hedioum-tunnel install && hedioum-tunnel

### نصب غیرتعاملی (برای اتوماسیون/اسکریپت)

    hedioum-tunnel install
    hedioum-tunnel setup-foreign --persona auto --move-ssh --domain vpn.example.com   # خارج؛ توکنِ pairing چاپ می‌کند
    hedioum-tunnel setup-iran   --alias DE-01 --token <PAIRING_TOKEN> --socks-port 40001   # توکن را بچسبان؛ برای اینترفیسِ TUN بزن --tun --dns
    systemctl start hedioum.service

`--persona auto|cpanel|directadmin|devops` یک هویتِ منسجم انتخاب می‌کند (SSH + ۹ استتار)؛
`--mimics all` (یا لیستِ کامادار) هم برای مجموعه‌ی صریح کار می‌کند. `setup-foreign` یک
**توکنِ pairingِ** خودبسنده چاپ می‌کند — آن را در `setup-iran` بچسبان و IP خروجی، پورت‌ها و
persona خودکار تنظیم می‌شوند (نیازی به `--target-ip`/`--mimics` نیست). `--domain` اختیاری است
(با اشاره‌ی DNS گواهیِ واقعیِ Let's Encrypt؛ وگرنه self-signed). روی هاب `--tun` (و `--dns`) بزن
تا یک اینترفیسِ TUN + resolverِ بدونِ نشتِ `:53` عرضه شود. به‌روزرسانی‌ها امن و با بازگشت خودکارند
(`hedioum-tunnel update`، یا `update --file <path>` وقتی گیت‌هاب بسته است).

**ویرایش نود در جا** (فقط فلگ‌هایی که می‌دهی عوض می‌شوند؛ توکن دست‌نخورده می‌ماند مگر
`--token`/`--rotate-token`):

    hedioum-tunnel edit-foreign --tls-port 2087 --decoy-style directadmin   # روی نود خارج
    hedioum-tunnel edit-node --alias DE-01 --bw 12                          # روی هاب ایران

### ابزار عیب‌یابی

    hedioum-tunnel probe     --node DE-01                 # دسترس‌پذیری هر استتار (روی هاب)
    hedioum-tunnel speedtest --node DE-01 --mimic tls     # سرعت واقعیِ خروجی، بدون شکل‌دهی (روی هاب)
    hedioum-tunnel check-ip                               # اعتبار آی‌پی خروجی: CLEAN / LIKELY-FLAGGED (روی خارج)

<a id="users"></a>

## 👥 کاربرها (سرور خارج، نسخه‌ی ۰.۱۳ به بعد)

به‌جای توکن خود سرور، به هر نفر یک کلید جدا بدهید. توکن کاربر در همه‌ی برنامه‌های هدیوم کار
می‌کند، ظاهر سرور را عوض نمی‌کند، و می‌شود جداگانه محدودش کرد یا حذفش کرد.

    sudo hedioum-tunnel users add ali --quota 50G --days 30 --devices 2   # توکن و QR کاربر ali را چاپ می‌کند
    sudo hedioum-tunnel users                                             # فهرست: وضعیت، حجم مصرف‌شده، محدودیت‌ها
    sudo hedioum-tunnel users show ali                                    # دوباره توکن و QR
    sudo hedioum-tunnel users set ali --quota 100G --expires 2027-03-01   # تغییر محدودیت‌ها (--disable / --enable)
    sudo hedioum-tunnel users reset-usage ali                             # شمارش حجم از صفر
    sudo hedioum-tunnel users reset-key ali                               # توکن جدید؛ توکن قبلی دیگر کار نمی‌کند
    sudo hedioum-tunnel users remove ali                                  # توکن همان لحظه از کار می‌افتد

- **محدودیت‌ها:** `--quota` حجم رفت و برگشت را با هم می‌شمارد (`500M`، `50G`، `none`)؛
  `--days` یا `--expires` (آخرین روز) تاریخ پایان را تعیین می‌کند؛ `--devices` تعداد دستگاه‌هایی را
  که هم‌زمان از این کاربر استفاده می‌کنند محدود می‌کند. هر دستگاه یک آدرس است که با /24 (IPv4)
  یا /64 (IPv6) شمرده می‌شود؛ دستگاهی که یک دقیقه ساکت بماند دیگر شمرده نمی‌شود. پشت ریلی‌ای که
  فقط اتصال‌ها را عبور می‌دهد، همه‌ی دستگاه‌ها آدرس ریلی را دارند؛ این دو را با هم استفاده نکنید.
- کاربری که به محدودیت رسیده باز هم وصل می‌شود و برنامه‌های ۰.۱۳ به بعد دلیلش را می‌گویند («حجم
  تمام شده»، «مهلت تمام شده»، «دستگاه‌ها زیاد است»)؛ برنامه‌های قدیمی‌تر «سرور جواب نمی‌دهد»
  نشان می‌دهند. کاربر حذف‌شده برای سرور یک غریبه است.
- سرورِ در حال اجرا تغییرات را در چند ثانیه و بدون ری‌استارت می‌گیرد. کاربرها و حجمشان در
  `/etc/hedioum/users/` نگه داشته می‌شوند (در Docker هم داخل volume است).
- دکمه‌ی **اشتراک این سرور** در برنامه‌ها، روی سرور ۰.۱۳ به بعد یک کاربر جدید می‌سازد؛ پس
  توکن خود سرور هیچ‌وقت از دستگاه صاحبش بیرون نمی‌رود. نام کاربر جدید `share-MMDD-xxxx` است؛
  با `users set` محدودش کنید. برای اشتراک، سرور باید از دستگاه صاحبش در دسترس باشد.
- هاب‌ها (ارتباط سرور به سرور) همچنان با توکن خود سرور کار می‌کنند.
- **قبل از ۰.۱۳ به اشتراک گذاشته‌اید؟** هر کسی که این سرور را با «اشتراک» در نسخه‌های قدیمی‌تر
  گرفته، توکن خود سرور را دارد: بدون محدودیت وصل می‌شود و می‌تواند کاربرها را مدیریت کند. اگر
  به او اعتماد ندارید، توکن را عوض کنید (`edit-foreign --rotate-token`): ظاهر سرور هم با آن عوض
  می‌شود و هاب‌ها و برنامه‌های خودتان توکن جدید لازم دارند.

<a id="dashboard"></a>

## ⚙️ پنل مدیریت

برای مدیریت سرورها، دیدن وضعیت زنده‌ی اتصال یا عملیات چرخه‌ی عمر، هر وقت خواستی پنل تعاملی را از ترمینال اجرا کن:

    hedioum-tunnel

**قابلیت‌های پنل:**
- دیدن استخرهای فعال خروجی، endpointهای هر نود (استتار → مقصد)، و پویاییِ زنده‌ی ضد DPI (سقف و نوسان).
- مانیتورِ لحظه‌ای لاگ‌ها برای رخدادهای Scale-Up/Down و مصرف پهنای‌باند.
- افزودن، **ویرایش** یا حذف نود خارج به‌صورت پویا (ویرایش هر فیلد را با مقدارِ فعلی پیش‌پر می‌کند — Enter بزنی همان می‌ماند)، و **ویرایشِ کانفیگِ نود خارج** در جا.
- اجرای **Speedtest** یا **Probe** (دسترس‌پذیری هر استتار)، و **بررسیِ اعتبارِ آی‌پیِ خروجی** مستقیم از منو.
- به‌روزرسانی امن (دریافت آخرین ریلیز گیت‌هاب).
- حذف کامل و پاک‌سازی دیمن.

<a id="docker"></a>

## 🐳 Docker و MikroTik

هدیوم به‌صورتِ یک ایمیجِ کوچکِ چندمعماری (`amd64/arm64/armv7`) و `FROM scratch` (~۱۷MB) روی
`ghcr.io/hedioum/pool-tunnel` عرضه می‌شود. هاب را داخلِ کانتینر اجرا کن:

    docker run -d --name hedioum --restart unless-stopped \
      --cap-add NET_ADMIN --device /dev/net/tun \
      -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest

(حالتِ فقط-SOCKS نه به cap نیاز دارد نه به device.) اول کانفیگ را با یک اجرای یک‌بارمصرف بنویس،
مثلاً `docker run --rm -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest setup-iran
--alias FR --token <PAIRING_TOKEN> --socks-port 40001 --tun --dns`. ایمیج شل ندارد، ولی همچنان هر
زیردستور را با `docker exec hedioum hedioum-tunnel test --node FR` اجرا می‌کنی (speedtest، probe،
edit-node، …)؛ بعد از ویرایشِ کانفیگ، `docker restart hedioum` تا اعمال شود.

**روی MikroTik/RouterOS** همان ایمیج داخلِ کانتینرِ RouterOS اجرا می‌شود — با کارکردِ TUN و
**حالتِ gateway**. `--gateway` را روشن کن، بعد در روتر فقط ترافیک را `mark` و به IP وِثِ کانتینر
`route` کن تا **کلِ یک LAN** از تونل برود (بدونِ تغییرِ هیچ دستگاه). راهنمای کاملِ گام‌به‌گام از یک
روترِ خام: **[docs/MIKROTIK.fa.md](MIKROTIK.fa.md)**.

<a id="build"></a>

## 🛠 ساخت از منبع

اگر خواستی خودت باینری استاتیک را کامپایل کنی:

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make build-linux        # x86_64  (برای هر دو معماری: make all)
