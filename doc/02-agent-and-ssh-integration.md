<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

# معماری ایجنت مقصد، سرور SSH توکار و یکپارچه‌سازی با OpenSSH

در این سند بررسی می‌کنیم که چطور در سمت کاربر (مبدا)، تجربه استاندارد دستور `ssh` و ابزارهایی مثل `VS Code Remote-SSH` و `scp` بدون کوچک‌ترین تغییری حفظ می‌شود، و چطور در سمت سیستم هدف (مقصد)، تنها با اجرای یک فایل باینری و **بدون نیاز به نصب بودن سرویس `sshd`**، امکان ورود کامل به خط فرمان، انتقال فایل و هدایت پورت فراهم می‌گردد.

## بخش اول: جادوی سمت کلاینت — یکپارچه‌سازی بومی با `ProxyCommand`

کلاینت استاندارد `OpenSSH` (که به‌صورت پیش‌فرض روی تمام توزیع‌های لینوکس، مک و ویندوز ۱۰ و ۱۱ نصب است) یک قابلیت بسیار قدرتمند به نام `ProxyCommand` دارد. وقتی برای یک الگو در فایل `~/.ssh/config` دستور `ProxyCommand` تعریف شود، برنامه `ssh` دیگر تلاش نمی‌کند نام میزبان را از `DNS` بپرسد یا سوکت `TCP` به پورت `22` باز کند!

در عوض، برنامه `ssh` ابزار خط فرمان ما را به‌عنوان زیرفرآیند (`Child Process`) اجرا می‌کند و استاندارد ورودی و خروجی (`stdin` و `stdout`) آن ابزار را مستقیماً به موتور پروتکل `SSH` خودش لوله (`Pipe`) می‌کند:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```ssh-config
# ~/.ssh/config on Operator's Machine

# Pattern 1: Connect using `.rssh` suffix, e.g. `ssh root@482-910-334.rssh` or `ssh pi@sensor-01.rssh`
Host *.rssh
    ProxyCommand rssh dial %h
    # Disable IP-based strict host key confusion by keying known_hosts on the exact logical ID
    HostKeyAlias %h
    ServerAliveInterval 20
    ServerAliveCountMax 3

# Pattern 2: Match 9-digit AnyDesk-style IDs directly, e.g. `ssh admin@482910334`
Host [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]
    ProxyCommand rssh dial %h
    HostKeyAlias rssh-%h
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

### دستاورد این معماری در سمت کلاینت چیست؟

با همین چند خط تنظیم (که دستور `rssh setup` می‌تواند به‌طور خودکار در `~/.ssh/config` کاربر بنویسد)، **صددرصد ابزارهای اکوسیستم `SSH` بلافاصله با شناسه دستگاه کار می‌کنند**:

- دستور `ssh user@482910334.rssh` مستقیماً ترمینال تعاملی باز می‌کند.
- دستورهای انتقال فایل `scp`، `sftp` و `rsync -e ssh` بدون هیچ ابزار جانبی کار می‌کنند.
- افزونه محبوب **VS Code / Cursor / Antigravity Remote-SSH** بدون نیاز به هیچ پلاگین اضافه‌ای می‌تواند روی سیستم مقصد پشت `CGNAT` پوشه باز کند، کد را ویرایش کند و دیباگر اجرا نماید!
- تونل‌زنی معکوس و محلی (`ssh -L` و `ssh -R` و پراکسی پویا `ssh -D 1080` برای `SOCKS5`) به‌صورت ذاتی کار می‌کنند.

## بخش دوم: معماری ایجنت روی سیستم مقصد (موتور دوگانه SSH)

وقتی کاربر می‌خواهد به «هر سیستمی که این نسخه رویش در حال اجراست» وصل شود، نباید فرض کنیم روی آن سیستم حتماً سرویس `OpenSSH Server` (`sshd`) نصب، فعال و درست پیکربندی شده است (به‌ویژه روی ویندوزها یا بردهای لینوکس امبدد سبک). بنابراین ایجنت مقصد (`rssh-agent`) باید دارای **دو حالت عملیاتی قابل انتخاب** باشد:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```mermaid
flowchart TD
    TUN["Incoming Decrypted Stream\n(From Relay or Direct P2P)"]
    ROUTER{"Agent Mode Configuration"}
    TUN --> ROUTER

    subgraph ModeA["Mode A: Built-in Embedded SSHv2 Server (Default / Zero-Dep)"]
        SSH_SRV["Internal SSHv2 Protocol Engine\n(Auth + Channel Multiplexer)"]
        PTY["Cross-Platform Pseudo-Terminal\nLinux: openpty() | Windows: ConPTY"]
        SFTP["Built-in SFTP Subsystem\n(Native File Read/Write)"]
        PFWD["TCP/Unix Port Forwarder\n(direct-tcpip / SOCKS)"]
        SHELL["OS Shell Process\n(/bin/bash, /bin/sh, powershell.exe, cmd.exe)"]

        SSH_SRV -->|"session (pty-req + shell/exec)"| PTY --> SHELL
        SSH_SRV -->|"subsystem (sftp)"| SFTP
        SSH_SRV -->|"direct-tcpip (-L)"| PFWD
    end

    subgraph ModeB["Mode B: Local sshd Bridge (Optional)"]
        LOCAL_TCP["Raw Byte Pipe to 127.0.0.1:22"]
        OS_SSHD["Existing OS OpenSSH / Dropbear Daemon"]
        LOCAL_TCP --> OS_SSHD
    end

    ROUTER -->|"mode = embedded"| SSH_SRV
    ROUTER -->|"mode = bridge_local_sshd"| LOCAL_TCP
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

### حالت اول (پیش‌فرض): سرور `SSHv2` توکار داخل خود فایل اجرایی (`Embedded SSH Server`)

در این حالت، کل پروتکل `SSHv2` داخل خود باینری ایجنت پیاده‌سازی شده است. یعنی به محض اینکه فایل اجرایی را روی یک ویندوز خام یا یک برد لینوکس امبدد کپی و اجرا کنید (حتی با دسترسی کاربر عادی و بدون نیاز به `root` یا نصب پکیج)، سیستم آماده پذیرش `SSH` است! اجزای فنی کلیدی که باید در این موتور توکار پیاده‌سازی شوند عبارت‌اند از:

1. **تخصیص شبه-ترمینال استاندارد (`PTY` در لینوکس و `ConPTY` در ویندوز)**:
   - برای اینکه برنامه‌های تعاملی مثل `htop`، `vim`، `nano`، رنگ‌های ترمینال و کلید `Ctrl+C` یا تکمیل خودکار با `Tab` کار کنند، اجرای ساده فرآیند با `stdin/stdout` کافی نیست و باید یک `Pseudo-Terminal` واقعی ساخته شود.
   - در **لینوکس و مک و سیستم‌های امبدد POSIX**: ایجنت با فراخوانی سیستمی `openpty()` (یا `/dev/ptmx`) یک جفت توصیف‌گر `master/slave` می‌سازد و شل سیستم (`/bin/bash` یا `/bin/sh`) را به آن متصل می‌کند.
   - در **ویندوز ۱۰ و ۱۱ و ویندوز سرور**: ایجنت از رابط مدرن بومی ویندوز به نام **`ConPTY` (`CreatePseudoConsole`)** استفاده می‌کند که خروجی کنسول ویندوز (`powershell.exe` یا `cmd.exe`) را به دنباله‌های استاندارد `ANSI/VT100` ترجمه می‌کند تا روی ترمینال لینوکس یا مک دقیقاً مثل یک سرور بومی رندر شود.
2. **مدیریت تغییر اندازه پنجره ترمینال (`window-change` / `SIGWINCH`)**:
   وقتی اپراتور اندازه پنجره ترمینال خود را کوچک یا بزرگ می‌کند، کلاینت `SSH` پیام استاندارد `window-change` حاوی تعداد ستون‌ها و سطرهای جدید می‌فرستد. ایجنت این پیام را دریافت کرده و در لینوکس با `ioctl(fd, TIOCSWINSZ, ...)` و در ویندوز با `ResizePseudoConsole()` بلافاصله ابعاد ترمینال مجازی را به‌روز می‌کند تا متن‌ها به هم نریزند.
3. **زیرسیستم داخلی `SFTP` و دستورهای غیرتعاملی (`exec`)**:
   وقتی کاربر دستور `ssh ID "uname -a"` یا انتقال فایل با `scp` / `sftp` یا باز کردن پروژه با `VS Code Remote-SSH` را اجرا می‌کند، کلاینت به‌جای درخواست `shell`، درخواست کانال `exec` یا زیرسیستم `sftp` می‌فرستد. پیاده‌سازی هندلر `exec` و ماژول سبک `SFTP v3` داخل ایجنت باعث می‌شود انتقال فایل و باز شدن `VS Code` روی مقصد بدون هیچ ابزار خارجی کار کند.
4. **پشتیبانی از هدایت پورت (`direct-tcpip`)**:
   وقتی کاربر دستور `ssh -L 8080:192.168.1.1:80 ID` را می‌زند، کلاینت یک کانال از نوع `direct-tcpip` درون نشست `SSH` باز می‌کند. ایجنت مقصد یک سوکت محلی به `192.168.1.1:80` (مثلاً پنل مودم یا یک پی‌ال‌سی صنعتی در شبکه محلی مقصد!) باز می‌کند و بایت‌ها را مستقیماً به داخل کانال `SSH` پیوند می‌زند.

### حالت دوم (اختیاری): پل زدن به سرویس `sshd` بومی سیستم‌عامل (`Bridge Mode`)

اگر سیستم مقصد از قبل یک سرور لینوکس کامل باشد که سرویس `OpenSSH` یا `Dropbear` با تنظیمات سازمانی، احراز هویت `PAM` و حساب‌های کاربری متعدد روی `127.0.0.1:22` دارد، ایجنت می‌تواند در حالت `bridge` تنظیم شود. در این حالت، ایجنت پس از بازگشایی رمزنگاری لایه انتقال (`Layer-1 E2EE`)، جریان بایت خام را مستقیماً به `127.0.0.1:22` تحویل می‌دهد (در حالی که پورت `22` روی کارت شبکه بیرونی کاملاً بسته است و هیچ اسکنری در اینترنت آن را نمی‌بیند!).

## بخش سوم: مالتی‌پلکس کردن جریان‌ها (`Stream Multiplexing`) روی یک اتصال واحد

یک ایجنت مقصد نباید برای هر نشست جدید `SSH` یک اتصال `TCP/TLS` جداگانه به سرور رله باز کند (چون دست‌تکانی `TLS` زمان‌بر است و منابع سرور را مصرف می‌کند). راهکار مهندسی، استفاده از یک مالتی‌پلکسر سبک جریان روی تنها اتصال خروجی پایدار است:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```
Single Outbound TLS 1.3 Socket (Host Agent <===> Relay Server :443)
 ├── Stream 0 (Control): Heartbeats, Presence, Hole-Punch Signaling
 ├── Stream 1 (Session #1): Operator A running `ssh` interactive shell + SFTP
 ├── Stream 2 (Session #2): Operator B running `VS Code Remote-SSH`
 └── Stream 3 (Session #3): Automated CI script running `scp firmware.bin`
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

- در بستر `TCP/TLS`: استفاده از پروتکل بسیار سبک **`Yamux`** یا **`Smux`** (که سرآیند هر قاب آن تنها ۸ تا ۱۲ بایت است و دارای کنترل جریان یا `Backpressure` مستقل برای هر جریان است تا انتقال یک فایل بزرگ در جریان شماره ۳ باعث قفل شدن تایپ کیبورد در جریان شماره ۱ نشود!).
- در بستر `UDP` (در فاز اتصال مستقیم `P2P`): پروتکل **`QUIC`** به‌صورت ذاتی مالتی‌پلکسینگ بدون مسدودیت سرصف (`Zero Head-of-Line Blocking`) و رمزنگاری `TLS 1.3` را در دل خود دارد.

</div>
