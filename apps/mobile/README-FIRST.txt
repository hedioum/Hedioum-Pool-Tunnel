Hedioum for Android (Android 9 or newer)

1. Install the "arm64" file. If the phone says it does not fit, use "armv7".
   Android asks once to allow installing from the app you open the file with. If Play
   Protect warns, choose "More details" and then "Install anyway": the app does not
   come from the Play Store.
2. Open Hedioum. Paste the pairing token of your foreign server (on the server:
   sudo hedioum-tunnel pairing-token), or scan the QR code that another Hedioum app
   shows under "Share this server". No server yet? Let Hedioum set one up for you.
   Then press the big button and allow the VPN.
3. Allow Hedioum to run in the background when it asks. On Xiaomi, Huawei, Oppo and
   Vivo also allow "Autostart" for it in the phone's settings.

While the tunnel is down Hedioum blocks the internet on purpose. Turn it off to go
online without it. Settings > "Full protection by Android" keeps the block even after a
restart.

Check the file before installing: its SHA-256 is in SHA256SUMS and in the signed
hedioum-manifest.json of the same release.


هدیوم برای اندروید (اندروید ۹ به بالا)

۱. فایل arm64 را نصب کنید. اگر گوشی گفت سازگار نیست، فایل armv7 را بزنید.
   اندروید یک بار اجازه‌ی نصب از آن برنامه را می‌پرسد. اگر Play Protect هشدار داد،
   اول More details و بعد Install anyway را بزنید؛ چون برنامه از پلی‌استور نیست.
۲. هدیوم را باز کنید. توکن اتصالِ سرور خارجتان را بچسبانید (روی سرور:
   sudo hedioum-tunnel pairing-token)، یا کد QR را که برنامه‌ی هدیوم دیگری در «اشتراک
   این سرور» نشان می‌دهد اسکن کنید. سرور ندارید؟ بگذارید هدیوم برایتان بسازد.
   بعد دکمه‌ی بزرگ را بزنید و اجازه‌ی VPN را بدهید.
۳. وقتی پرسید، اجازه‌ی کار در پس‌زمینه را بدهید. در شیائومی، هوآوی، اوپو و ویوو
   از تنظیمات گوشی Autostart را هم برای هدیوم روشن کنید.

وقتی تانل قطع است، هدیوم عمداً اینترنت را می‌بندد؛ برای باز شدن خاموشش کنید.
از «تنظیمات > محافظت کامل با خود اندروید» این محافظت بعد از روشن شدن گوشی هم می‌ماند.

پیش از نصب، فایل را بررسی کنید: SHA-256 آن در SHA256SUMS و در فایل امضاشده‌ی
hedioum-manifest.json همان انتشار است.
