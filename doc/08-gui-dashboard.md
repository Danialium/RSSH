<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

# داشبورد گرافیکی RSSH (`rssh-ui` و `rssh ui`)

`rssh` علاوه بر رابط خط فرمان، یک رابط گرافیکی دوزبانه (فارسی/انگلیسی با پشتیبانی کامل چیدمان راست‌به‌چپ) دارد. این رابط یک سرویس محلی روی `127.0.0.1` با پورت تصادفی اجرا می‌کند و پنجره گرافیکی را در مرورگر پیش‌فرض سیستم باز می‌کند. بنابراین به WebView، Electron، Node.js یا نصب هرگونه وابستگی روی سیستم مقصد نیاز نیست؛ تمام فایل‌های رابط کاربری (از جمله `xterm.js` و فونت‌های Vazirmatn و JetBrains Mono) داخل خود باینری جاسازی شده‌اند و هیچ منبع خارجی یا CDN بارگذاری نمی‌شود.

## قابلیت‌ها

- **داشبورد دستگاه**: نمایش شناسه ۹ رقمی، اثر انگشت کلید، توکن دسترسی (با قابلیت نمایش/کپی)، وضعیت ایجنت میزبان، وضعیت زنده موتورهای انتقال (`LAN`، `CF-WSS`، `MQTT-WSS`، `NOSTR-443`) و گزارش فعالیت.
- **اتصال امن**: فرم اتصال به دستگاه دیگر با شناسه یا نام مستعار، توکن دسترسی، انتخاب موتور انتقال و دستور اجرایی اولیه.
- **ترمینال داخلی چندتبی**: هر تب یک نشست مستقل `SSH + PTY` روی تونل رمزنگاری‌شده `E2EE` است؛ پشتیبانی از تغییر اندازه پنجره، اتصال مجدد و بستن نشست.
- **مدیریت فایل `SFTP`**: مرور پوشه‌ها، رفتن به مسیر، ساخت پوشه، تغییر نام، حذف، دانلود و بارگذاری فایل (با نوار پیشرفت و پشتیبانی از کشیدن و رها کردن فایل).
- **تنظیمات**: نام مستعار دستگاه، توکن دسترسی، `NetKey`، آدرس/توکن Cloudflare، فهرست رله‌های MQTT و Nostr، روشن/خاموش کردن اجرای ایجنت همراه برنامه (`autoStart`) و اجرای خودکار در ورود به سیستم (`launchAtLogin`).
- **کلیدهای مجاز `SSH` و دستگاه‌های مورد اعتماد**: افزودن/حذف کلید عمومی و فراموش کردن کلیدهای `TOFU`.
- **سینی سیستم**: منوی دوزبانه شامل «باز کردن داشبورد»، «شروع/توقف ایجنت میزبان» و «خروج از RSSH».

## اجرا و گزینه‌ها

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```powershell
# Separate GUI executable (Windows: rssh-ui.exe, Linux: rssh-ui)
rssh-ui

# Or through the unified CLI
rssh ui
```

```text
--dir <path>        State directory (default ~/.rssh)
--transport <mode>  Host agent transport: auto|lan|cf|mqtt|nostr (default auto)
--no-auth           Agent skips SSH password auth (relies on NetKey + E2EE)
--listen <addr>     Local dashboard listener (default 127.0.0.1:0, loopback only)
--no-tray           Do not run the system tray icon
--no-browser        Do not open the dashboard URL automatically
--minimized         Start in the background without opening the browser
--version           Print version and exit (rssh-ui)
```

For headless Linux servers or SSH-only sessions, run:

```bash
rssh ui --no-tray --no-browser --transport lan
```

The dashboard URL containing the one-time launch token is printed to stderr when running through `rssh ui` / `rssh-ui` from a console.

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

## امنیت داشبورد محلی

- سرویس داشبورد فقط به `127.0.0.1` گوش می‌دهد و پورت آن در هر اجرا به‌صورت تصادفی انتخاب می‌شود؛ امکان اتصال از شبکه محلی یا اینترنت وجود ندارد.
- در هر اجرا یک توکن تصادفی ۱۲۸ بیتی تولید می‌شود و در نشانی اولیه (`/?token=...`) قرار می‌گیرد. فرانت‌اند بلافاصله توکن را از نوار نشانی حذف و در `sessionStorage` مرورگر ذخیره می‌کند.
- تمام درخواست‌های `API` نیازمند هدر `X-Rssh-Token` هستند و WebSocket ترمینال علاوه بر توکن، هم‌مبدأ بودن (`Origin`) را بررسی می‌کند. در صورت نبود یا نامعتبر بودن توکن، صفحه قفل نمایش داده می‌شود و باید از منوی سینی سیستم «باز کردن داشبورد» را انتخاب کنید تا نشانی دارای توکن دوباره باز شود.
- فایل‌های استاتیک (HTML/CSS/JS) بدون احراز هویت سرو می‌شوند ولی هیچ داده حساسی ندارند؛ همه داده‌های دستگاه، تنظیمات، فایل‌ها و ترمینال پشت توکن محافظت می‌شوند.
- بستن هر تب ترمینال، اتصال `SSH` مربوط به آن را می‌بندد. خروج از برنامه (`Quit RSSH` یا `/api/quit`) ایجنت میزبان و همه اتصال‌ها را متوقف می‌کند.
- رابط کاربری از فونت‌ها و اسکریپت‌های جاسازی‌شده محلی استفاده می‌کند و هیچ ارتباطی با دامنه‌های خارجی ندارد.

## اجرای خودکار در ورود به سیستم

- **ویندوز:** افزودن/حذف مقدار `RSSH` در `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` (بدون نیاز به دسترسی Administrator). فرمان اجرا شامل `--minimized` است تا برنامه در سینی سیستم و بدون باز کردن مرورگر شروع شود.
- **لینوکس:** ساخت/حذف فایل `~/.config/autostart/rssh-ui.desktop` (یا `$XDG_CONFIG_HOME/autostart/rssh-ui.desktop`) با `Exec` شامل `--minimized`.
- تیک «اجرای ایجنت همراه برنامه» (`autoStart`) جدا از اجرای خود برنامه است و در فایل `ui_settings.json` در پوشه وضعیت (`~/.rssh`) ذخیره می‌شود.

## سینی سیستم در لینوکس

آیکون سینی روی ویندوز بومی است. در لینوکس از طریق `DBus StatusNotifierItem` کار می‌کند و به نشست گرافیکی (`DISPLAY` یا `WAYLAND_DISPLAY`) و `DBus` نیاز دارد. اگر نشست گرافیکی یا `DBus` در دسترس نباشد (سرور بدون صفحه نمایش)، برنامه به‌صورت خودکار بدون آیکون سینی ادامه می‌دهد. در صورت نیاز می‌توانید با `--no-tray` یا متغیر محیطی `RSSH_NO_TRAY=1` آن را غیرفعال کنید.

## ساخت و نصب بسته‌ها

- در ویندوز: `.\build.ps1` (برای ساخت بسته‌های لینوکس از طریق WSL یا اجرای `build.sh` روی لینوکس).
- در لینوکس: `./build.sh`
- خروجی‌های قابل حمل در `dist/`:
  - `rssh-1.0.0-windows-amd64.zip`
  - `rssh-1.0.0-linux-amd64.tar.gz` / `linux-arm64` / `linux-armv7`
- خروجی‌های نصب‌کننده در `dist/`:
  - ویندوز: `rssh-setup-1.0.0-windows-amd64.exe` — نصب برای کاربر جاری در `%LOCALAPPDATA%\Programs\RSSH`، ساخت میان‌برهای منوی شروع و دسکتاپ و ثبت در «افزودن یا حذف برنامه‌ها». نصب سکوت با `/S` و انتخاب مسیر با `/D=<path>`.
  - لینوکس: `rssh_1.0.0_amd64.deb` / `_arm64.deb` / `_armhf.deb` — نصب با `sudo dpkg -i rssh_1.0.0_amd64.deb`؛ شامل `/usr/bin/rssh`، `/usr/bin/rssh-ui`، فایل `.desktop` و آیکون.

</div>
