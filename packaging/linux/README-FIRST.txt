Hedioum for Linux (64-bit, with systemd)

1. Ubuntu, Debian, Mint: sudo apt install ./hedioum-client-*.deb
   Fedora:               sudo dnf install ./hedioum-client-*.rpm
   Others, such as Arch: install nftables and gtk3, unpack the .tar.gz file and run
                         sudo ./install.sh in its folder
2. Open Hedioum from the list of applications. Paste the token of your Hedioum server,
   or let Hedioum set up a new server for you. Then press the big button.

Closing the window does not disconnect. While the tunnel is down Hedioum blocks the
internet on purpose; turn it off to go online without it.
Without a window: hedioum-client help
If the internet stays blocked after a failure: sudo hedioum-client repair


هدیوم برای لینوکس (۶۴ بیتی، با systemd)

۱. اوبونتو، دبیان و مینت: دستور apt بالا. فدورا: دستور dnf بالا.
   بقیه مثل آرچ: nftables و gtk3 را نصب کنید، فایل tar.gz را باز کنید و در پوشه‌اش
   install.sh را با sudo اجرا کنید.
۲. هدیوم را از لیست برنامه‌ها باز کنید. توکن سرورتان را بچسبانید یا بگذارید هدیوم یک
   سرور جدید برایتان بسازد. بعد دکمه‌ی بزرگ را بزنید.

بستن پنجره اتصال را قطع نمی‌کند. وقتی تانل قطع است، هدیوم عمداً اینترنت را می‌بندد؛
برای باز شدن خاموشش کنید.
اگر بعد از یک خرابی اینترنت بسته ماند: sudo hedioum-client repair
