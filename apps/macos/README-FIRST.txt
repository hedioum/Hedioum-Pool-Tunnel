Hedioum for Mac (Apple Silicon, macOS 13 or newer)

1. Drag Hedioum to Applications and open it. macOS refuses the first time,
   because the app is not registered with Apple.
2. Open System Settings > Privacy & Security, scroll down, click "Open Anyway".
   If that button is missing, run this in Terminal and open the app again:
       xattr -dr com.apple.quarantine /Applications/Hedioum.app
3. Click the shield in the menu bar, then Install, then paste your pairing token.

If the internet stops working after a crash, run in Terminal:
       sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client repair


هدیوم برای مک (سری M، مک‌اواس ۱۳ به بالا)

۱. هدیوم را به Applications بکشید و باز کنید. بار اول مک اجازه نمی‌دهد،
   چون برنامه نزد اپل ثبت نشده است.
۲. به System Settings > Privacy & Security بروید و پایین صفحه Open Anyway
   را بزنید. اگر این دکمه نبود، دستور xattr بالا را در Terminal بزنید.
۳. روی سپر در نوار بالا کلیک کنید، Install را بزنید و توکن را وارد کنید.

اگر بعد از خطا اینترنت قطع ماند، دستور repair بالا را در Terminal بزنید.
