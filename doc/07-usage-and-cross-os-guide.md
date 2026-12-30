<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

# راهنمای جامع اجرا، اتصال بین ویندوز و لینوکس و تنظیم ۳ موتور رایگان

این سند راهنمای عملیاتی برنامه `rssh` است که امکان اتصال استاندارد `SSH`، انتقال فایل (`SCP` / `SFTP`) و هدایت پورت (`Port Forwarding`) را بدون نیاز به آی‌پی، بدون تنظیم مودم و بدون نیاز به نصب بودن سرویس `sshd` روی مقصد در هر چهار جهت (**ویندوز به ویندوز**، **ویندوز به لینوکس**، **لینوکس به ویندوز** و **لینوکس به لینوکس**) فراهم می‌کند.

## بخش اول: ساخت فایل‌های اجرایی استاتیک برای ویندوز و لینوکس

با اجرای اسکریپت ساخت موجود در ریشه پروژه، هر چهار فایل اجرایی بدون هیچ وابستگی خارجی در پوشه `bin/` تولید می‌شوند:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```powershell
# On Windows PowerShell:
.\build.ps1

# Outputs in .\bin\:
#   rssh-windows-amd64.exe   (Windows 10 / 11 / Server x64)
#   rssh-linux-amd64         (Linux Ubuntu / Debian / Arch / CentOS x86_64)
#   rssh-linux-arm64         (Raspberry Pi 4/5, Orange Pi, ARM64 servers)
#   rssh-linux-armv7         (32-bit Embedded ARMv7 Linux boards)
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

## بخش دوم: شروع سریع در ۳۰ ثانیه (صفر ثبت‌نام و بدون هیچ تنظیم قبلی)

### گام اول — اجرا روی سیستم مقصد (ویندوز یا لینوکس)

فایل اجرایی مناسب سیستم‌عامل مقصد را روی آن کپی کرده و دستور `agent` را اجرا کنید (در ویندوز حتی با دابل‌کلیک روی `rssh.exe` نیز همین حالت اجرا می‌شود):

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
# On Linux target:
chmod +x ./rssh-linux-amd64
./rssh-linux-amd64 agent

# On Windows target:
.\rssh.exe agent
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

برنامه بلافاصله یک کلید رمزنگاری `Ed25519` دائمی می‌سازد و داشبورد زیر را نمایش می‌دهد:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```text
==================================================================
 RSSH Remote Agent v1.0.0 Online
------------------------------------------------------------------
 Device ID     : 482-910-334   (or 482910334.rssh)
 Access Token  : k9m4-p7x2     (SSH Password)
 Key Fingerpr. : ed25519:7a1c9f0e2b4d81aa
 SSH Engine    : Embedded SSHv2 (linux/amd64)
------------------------------------------------------------------
 Quick Connect : rssh ssh 482-910-334
 Native SSH    : ssh rssh@482-910-334.rssh   (after 'rssh setup')
 Native SCP    : scp file.txt rssh@482-910-334.rssh:~/
==================================================================
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

### گام دوم — اتصال از سیستم مبدا (در هر ۴ ترکیب سیستم‌عامل)

روی سیستم مبدا (چه لینوکس و چه ویندوز)، دو روش برای اتصال دارید:

- **روش مستقیم بدون دست زدن به تنظیمات سیستم**: استفاده از دستور `rssh ssh` و وارد کردن `Access Token` نمایش‌داده‌شده در مقصد به‌عنوان رمز عبور:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
# Interactive terminal (Linux -> Windows, Windows -> Linux, Linux -> Linux, Windows -> Windows)
./rssh ssh 482-910-334

# Execute single remote command directly
./rssh ssh 482-910-334 "whoami"

# Copy files directly
./rssh scp ./firmware.bin rssh@482-910-334:~/firmware.bin
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

- **روش یکپارچه با `OpenSSH` سیستم و `VS Code Remote-SSH`**: تنها یک‌بار دستور `rssh setup` را روی سیستم مبدا بزنید تا بلوک `ProxyCommand` در `~/.ssh/config` ثبت شود؛ پس از آن تمام ابزارهای استاندارد با پسوند `.rssh` مستقیماً کار می‌کنند:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
# Run once on operator machine:
rssh setup

# Now standard OpenSSH commands & VS Code Remote-SSH work natively!
ssh 482-910-334.rssh
scp -r ./my-folder 482-910-334.rssh:~/
sftp 482-910-334.rssh
ssh -L 8080:127.0.0.1:80 482-910-334.rssh
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

## بخش سوم: جدول رفتار اتصال در ۴ ترکیب بین لینوکس و ویندوز

| جهت اتصال | کلاینت مبدا | موتور ترمینال مقصد | شل پیش‌فرض بازشده | انتقال فایل (`scp` / `sftp`) |
| :--- | :--- | :--- | :--- | :--- |
| **اتصال لینوکس به لینوکس** | ابزار استاندارد `OpenSSH` لینوکس | هسته بومی `/dev/ptmx` | شل `/bin/bash` یا `/bin/sh` | پشتیبانی کامل دوطرفه (`SCP` و `SFTP v3`) |
| **اتصال لینوکس به ویندوز** | ابزار استاندارد `OpenSSH` لینوکس | موتور بومی `Win32 ConPTY` | محیط `PowerShell` تعاملی | پشتیبانی کامل (تبدیل خودکار مسیرهای `~/` و `/C:/...`) |
| **اتصال ویندوز به لینوکس** | ابزار `ssh.exe` توکار ویندوز ۱۰/۱۱ | هسته بومی `/dev/ptmx` | شل `/bin/bash` یا `/bin/sh` | پشتیبانی کامل دوطرفه (`scp.exe` و `sftp.exe`) |
| **اتصال ویندوز به ویندوز** | ابزار `ssh.exe` توکار ویندوز ۱۰/۱۱ | موتور بومی `Win32 ConPTY` | محیط `PowerShell` تعاملی | پشتیبانی کامل دوطرفه بدون نیاز به `OpenSSH Server` |

## بخش چهارم: نحوه انتخاب و تنظیم هر ۳ موتور رایگان

در حالت پیش‌فرض (`--transport auto`)، برنامه هوشمندانه سریع‌ترین مسیر را انتخاب می‌کند (ابتدا شبکه محلی `LAN` زیر ۱ میلی‌ثانیه، سپس رله کلودفلر در صورت تنظیم بودن، و سپس موتور صفر-ثبت‌نام `MQTT-WSS` و پشتیبان پورت ۴۴۳ `Nostr-WSS`). شما می‌توانید هر موتور را به‌طور اختصاصی نیز انتخاب یا سفارشی کنید:

### موتور اول — شبکه محلی مستقیم (`--transport lan`)

- نیازمند هیچ اینترنتی نیست؛ اگر دو دستگاه در یک مودم، وای‌فای، هات‌اسپات یا شبکه محلی شرکت باشند با سرعت گیگابیت و تاخیر کمتر از ۱ میلی‌ثانیه وصل می‌شوند:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
rssh ssh --transport lan 482-910-334
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

### موتور دوم — رله خصوصی رایگان لبه کلودفلر (`--transport cf`)

برای داشتن یک رله صددرصد خصوصی روی پورت `443` با تاخیر حدود `104ms` و مصرف پردازنده صفر در حالت بیکاری (بدون نیاز به کارت اعتباری):

1. وارد پوشه `deploy/cloudflare-worker` شوید و اسکریپت را روی اکانت رایگان کلودفلر خود منتشر کنید:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
cd deploy/cloudflare-worker
npx wrangler login
npx wrangler deploy
# Outputs URL: https://rssh-relay.<your-subdomain>.workers.dev
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

2. آدرس ورکر را روی ایجنت مقصد و سیستم مبدا یک‌بار ذخیره کنید:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
rssh config --cf-url wss://rssh-relay.<your-subdomain>.workers.dev --net-key "my-private-secret-2026"
```

</div>

<div dir="rtl" style="direction: ltr; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

### موتور سوم — جریان باینری آنی بدون ثبت‌نام (`--transport mqtt` و `--transport nostr`)

- به‌صورت پیش‌فرض بدون هیچ تنظیمی از `wss://broker.hivemq.com:8884/mqtt` با کانال‌های مخفی‌شده ساعتی (`HMAC-SHA256`) استفاده می‌کند و اگر پورت `8884` بسته باشد به رله‌های پورت `443` (`wss://nos.lol`) سوییچ می‌نماید.
- همچنین می‌توانید در سایت `HiveMQ Cloud` یک کلاستر خصوصی رایگان (تا ۱۰۰ دستگاه، بدون کارت اعتباری) بسازید و آدرس آن را ثبت کنید:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
rssh config --mqtt-url "wss://myuser:mypass@xxxxxx.s1.eu.hivemq.cloud:8884/mqtt"
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

## بخش پنجم: ورود بدون رمز با کلید عمومی SSH و ایزوله‌سازی ناوگان (`--net-key`)

- **افزودن کلید عمومی شما به دستگاه مقصد (حذف نیاز به تایپ رمز عبور)**:
  مقصد به‌طور خودکار کلیدهای موجود در `~/.ssh/authorized_keys` و `~/.rssh/authorized_keys` را می‌پذیرد. برای افزودن کلید جدید کافی است روی مقصد بزنید:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
rssh config --add-key ~/.ssh/id_ed25519.pub
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

- **تعیین کلید خصوصی شبکه (`--net-key`) و نام مستعار (`--alias`)**:
  با تعیین یک `--net-key` اختصاصی روی دستگاه‌های خودتان، دستگاه‌ها حتی از دید سایر کاربران نسخه عمومی برنامه کاملاً نامرئی می‌شوند و می‌توانید به‌جای عدد ۹ رقمی، نام دلخواه مثل `ssh lab-ubuntu.rssh` نیز تعیین کنید:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
# On Target:
rssh agent --net-key "team-alpha-9981" --alias "lab-ubuntu"

# On Client:
rssh config --net-key "team-alpha-9981"
ssh lab-ubuntu.rssh
```

</div>
