<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

# پروژه RSSH — اتصال امن SSH بدون آی‌پی (مشابه AnyDesk برای ویندوز و لینوکس)

ابزار **`rssh`** یک سامانه تک‌باینری، بدون وابستگی و رمزنگاری‌شده سرتاسری (`ChaCha20-Poly1305` + `Ed25519` + `SSHv2`) است که امکان اتصال استاندارد `ssh`، انتقال فایل `scp`/`sftp`، هدایت پورت و اتصال `VS Code Remote-SSH` را از طریق یک **شناسه ۹ رقمی** (مانند `482-910-334`) بدون نیاز به آی‌پی استاتیک، تنظیم مودم یا نصب بودن سرویس `sshd` در هر چهار جهت (**ویندوز به ویندوز**، **ویندوز به لینوکس**، **لینوکس به ویندوز** و **لینوکس به لینوکس**) فراهم می‌سازد.

## ویژگی‌های کلیدی

- **سه موتور ارتباطی صددرصد رایگان و پرسرعت**:
  1. موتور **شبکه محلی مستقیم (`Direct LAN`)**: کشف خودکار با سرعت گیگابیت و تاخیر زیر ۱ میلی‌ثانیه در وای‌فای و شبکه داخلی.
  2. موتور **لبه کلودفلر (`Cloudflare Workers + Durable Objects WSS :443`)**: رله خصوصی رایگان بدون نیاز به کارت اعتباری با تاخیر حدود `104ms` و خواب زمستانی سوکت.
  3. موتور **صفر-ثبت‌نام آنی (`Zero-Signup Binary MQTT-WSS + Nostr WSS :443`)**: آماده به کار از ثانیه اول اجرا بدون نیاز به ساخت هیچ اکانتی با مخفی‌سازی ساعتی کانال (`HMAC-SHA256`).
- **سرور `SSHv2` توکار دوسیستم‌عامله**: مجهز به `Win32 ConPTY` در ویندوز و `/dev/ptmx` در لینوکس به همراه زیرسیستم داخلی `SCP` و `SFTP v3`.
- **داشبورد گرافیکی دوزبانه (فارسی/انگلیسی) بدون وابستگی اضافی**: اجرای `rssh-ui` یا `rssh ui` شامل داشبورد دستگاه، ترمینال داخلی چندتبی (`xterm.js` جاسازی‌شده)، مدیریت فایل `SFTP`، مدیریت کلیدها و تنظیمات، آیکون سینی سیستم و اجرای خودکار در ورود به سیستم؛ رابط کاربری در مرورگر خود سیستم باز می‌شود و به WebView، Node.js یا اینترنت نیازی ندارد.
- **تک‌فایل اجرایی استاتیک (`CGO_ENABLED=0`)**: کامپایل همزمان برای ویندوز و لینوکس (`amd64`، `arm64` و بردهای امبدد `armv7`).

## شروع سریع

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```powershell
# 1. Build static binaries for Windows & Linux
.\build.ps1

# 2. Start Agent on Target Machine (Windows or Linux)
.\bin\rssh.exe agent

# 3. Connect from Operator Machine (Windows or Linux)
.\bin\rssh.exe ssh <9-DIGIT-ID>

# 4. GUI dashboard (browser UI + tray + background host agent)
.\bin\rssh-ui.exe
#    or through the CLI:
.\bin\rssh.exe ui
#    headless-friendly flags: --no-tray --no-browser --minimized
```

```bash
# Linux GUI
./rssh-ui
./rssh ui
```

## بسته‌های خروجی اسکریپت ساخت

- **ویندوز (قابل حمل):** `dist/rssh-1.0.0-windows-amd64.zip`
- **ویندوز (نصب‌کننده):** `dist/rssh-setup-1.0.0-windows-amd64.exe` (نصب برای کاربر جاری، ساخت میان‌بر، ثبت حذف برنامه؛ گزینه‌های سکوت `/S` و `/D=<path>`)
- **لینوکس (قابل حمل):** `dist/rssh-1.0.0-linux-<amd64|arm64|armv7>.tar.gz`
- **لینوکس (نصب‌کننده):** `dist/rssh_1.0.0_<amd64|arm64|armhf>.deb` (شامل فایل `.desktop`، آیکون و مستندات)

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

## مستندات کامل مهندسی و راهنمای استفاده

مجموعه کامل مستندات معماری، امنیت، بنچمارک شبکه و راهنمای گام‌به‌گام استفاده در پوشه [`doc/README.md`](./doc/README.md) و راهنمای عملیاتی در [`doc/07-usage-and-cross-os-guide.md`](./doc/07-usage-and-cross-os-guide.md) قرار دارد. راهنمای کامل داشبورد گرافیکی، امنیت آن و بسته‌های نصب در [`doc/08-gui-dashboard.md`](./doc/08-gui-dashboard.md) آمده است.

</div>
