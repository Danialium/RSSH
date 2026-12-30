<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

# مستندات جامع معماری سامانه اتصال از راه دور بدون آی‌پی (مشابه AnyDesk برای SSH)

هدف این پروژه، طراحی و پیاده‌سازی یک سامانه اتصال امن خط فرمان و انتقال فایل است که تجربه کاربری نرم‌افزار `AnyDesk` را به دنیای استاندارد `SSH` بیاورد. در این معماری، هر سیستم مقصد (اعم از لینوکس، ویندوز، مک یا بردهای امبدد) تنها با اجرای یک فایل باینری سبک و بدون نیاز به آی‌پی استاتیک، تنظیمات مودم (`Port Forwarding`)، درایور شبکه مجازی (`VPN/TUN`) یا حتی نصب قبلی سرویس `sshd`، یک **شناسه یکتا** (مانند `482-910-334` یا نام مستعار `board-lab-01`) دریافت می‌کند و از هر جای دنیا از طریق کلاینت استاندارد `ssh` قابل دسترس می‌شود.

## چرا مدل سنتی در شبکه‌های امروزی شکست می‌خورد؟

پروتکل سنتی `SSH` بر پایه این فرض طراحی شده است که سیستم مقصد دارای یک آدرس آی‌پی مستقیم و یک پورت باز ورودی (پورت `22`) است. در دنیای واقعی، چهار مانع اصلی این فرض را از بین می‌برند:

- **قرارگیری پشت لایه‌های NAT و CGNAT مخابراتی**: بیشتر اینترنت‌های خانگی، سیم‌کارت‌های نسل چهارم و پنجم (`4G/5G`) و شبکه‌های سازمانی پشت `CGNAT` قرار دارند؛ یعنی یک آی‌پی عمومی بین صدها کاربر مشترک است و هیچ بسته ورودی ناخواسته‌ای (`Inbound Packet`) اجازه عبور از روتر اپراتور را ندارد.
- **پویایی مداوم آدرس آی‌پی**: جابه‌جایی دستگاه بین وای‌فای و هات‌اسپات یا ری‌استارت شدن مودم باعث تغییر آی‌پی می‌شود و سرویس‌های `DDNS` نیز در برابر `CGNAT` کاملاً بی‌اثر هستند.
- **محدودیت فایروال‌ها و بازرسی عمیق بسته (`DPI`)**: بسیاری از شبکه‌ها پورت‌های غیراستاندارد یا ترافیک خام `UDP` را مسدود یا مختل می‌کنند و تنها به ترافیک خروجی رمزنگاری‌شده روی پورت `443` اجازه عبور می‌دهند.
- **نبود سرویس `sshd` آماده روی مقصد**: در سیستم‌های ویندوزی یا بردهای امبدد سفارشی، نصب و پیکربندی امن `OpenSSH Server` و مدیریت دسترسی کاربران نیازمند دسترسی مدیریتی (`Root/Admin`) و تنظیمات دستی فراوان است.

## ایده محوری: انی‌دسک چطور این مشکل را حل می‌کند و معادل آن در SSH چیست؟

راز عملکرد بدون دردسر `AnyDesk` و `RustDesk` در **وارونه‌سازی جهت شروع اتصال** و **جداسازی هویت از مکان شبکه** نهفته است:

1. **تولید هویت رمزنگاری‌شده پایدار**: در اولین اجرا، ایجنت روی سیستم مقصد یک جفت‌کلید `Ed25519` می‌سازد که یک شناسه کوتاه عددی یا متنی به آن متناظر می‌شود. این شناسه با تغییر شبکه یا آی‌پی هرگز عوض نمی‌شود.
2. **اتصال خروجی پایدار (`Outbound-Only Presence`)**: ایجنت مقصد به‌جای گوش دادن روی پورت ورودی، خودش یک ارتباط خروجی سبک به سرور هماهنگ‌کننده (`Broker / Rendezvous`) برقرار می‌کند. چون فایروال‌های حالت‌مند (`Stateful Firewalls`) به ترافیک خروجی اجازه عبور می‌دهند، مسیر بازگشتی به‌صورت خودکار در جدول `NAT` باز می‌شود.
3. **حفظ سازگاری صددرصدی با کلاینت استاندارد `OpenSSH`**: در سمت مبدا، نیازی به کنار گذاشتن ابزارهای استاندارد نیست. با استفاده از قابلیت بومی `ProxyCommand` در `OpenSSH`، وقتی کاربر دستور آشنای زیر را اجرا می‌کند، تمام ابزارهای اکوسیستم بدون تغییر کار می‌کنند:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```bash
# Direct terminal login using Device ID instead of IP
ssh admin@482-910-334

# Native file transfer (SCP / SFTP / Rsync)
scp firmware.bin admin@482-910-334:/tmp/

# Local port forwarding (e.g., accessing remote web panel on port 80)
ssh -L 8080:127.0.0.1:80 admin@482-910-334

# Seamless compatibility with VS Code / Cursor / Antigravity Remote-SSH!
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

## نمای کلان معماری پیشنهادی (مدل ترکیبی Relay-First با ارتقای خودکار به P2P)

بررسی عمیق پروتکل‌های مدرن (مانند معماری `AnyDesk`، موتور `hbbs/hbbr` در `RustDesk`، مکانیزم `DERP` در `Tailscale` و پشته `Iroh`) نشان می‌دهد که بهترین معماری برای `SSH`، مدل **اتصال فوری از طریق رله کور و ارتقای نامحسوس به اتصال مستقیم نظیربه‌نظیر (`P2P`)** است:

</div>

<div dir="ltr" style="direction: ltr; text-align: left;">

```mermaid
flowchart LR
    subgraph ClientSide["Client Machine (Operator)"]
        SSH["Standard OpenSSH Client\n(ssh / scp / VS Code)"]
        PC["ProxyCommand Helper\n(rssh dial <ID>)"]
        SSH <-->|"stdin / stdout pipe"| PC
    end

    subgraph CloudInfra["Lightweight Self-Hosted VPS"]
        BRK["Broker / Rendezvous\n(ID Directory + STUN)"]
        RLY["Blind E2EE Relay\n(TLS 1.3 over TCP 443)"]
    end

    subgraph HostSide["Target Machine (Behind CGNAT / Firewall)"]
        AGT["Host Agent Binary\n(Outbound Presence + Hole Puncher)"]
        ESSH["Embedded SSHv2 Engine (PTY/ConPTY)\nOR Local sshd (127.0.0.1:22)"]
        AGT <--> ESSH
    end

    PC <-->|"1. Lookup & Signal"| BRK
    AGT <-->|"0. Outbound Heartbeat"| BRK
    PC <==>|"2. Instant Start (0-Wait Ciphertext)"| RLY
    RLY <==>|"2. Multiplexed Outbound TLS Stream"| AGT
    PC -.->|"3. Parallel Upgrade: Direct LAN or UDP/QUIC Hole Punch"| AGT
```

</div>

<div dir="rtl" style="direction: rtl; text-align: right; font-family: 'Segoe UI', Tahoma, Vazirmatn, sans-serif; line-height: 1.8;">

### یک تفاوت طلایی میان ترافیک SSH و ترافیک AnyDesk

نرم‌افزار `AnyDesk` تصویر دسکتاپ را با نرخ ۶۰ فریم بر ثانیه منتقل می‌کند که نیازمند ۵ تا ۲۰ مگابیت بر ثانیه پهنای باند است؛ بنابراین عبور دائمی آن از سرور واسط (`Relay`) هزینه سنگینی دارد. در مقابل، **یک نشست ترمینال `SSH` تنها حدود ۱ تا ۱۰ کیلوبایت بر ثانیه ترافیک مصرف می‌کند!** به همین دلیل:

- یک سرور مجازی بسیار کوچک و ارزان‌قیمت (۱ هسته پردازشی و ۵۱۲ مگابایت رم) می‌تواند به‌راحتی **بیش از ۱۰٬۰۰۰ دستگاه آنلاین آماده به کار** و **صدها نشست فعال همزمان `SSH`** را بدون افت سرعت مدیریت کند.
- با این حال، زمانی که کاربر فایل‌های حجیم (`scp`/`sftp`) منتقل می‌کند یا هر دو دستگاه در یک شبکه محلی (`LAN`) قرار دارند، مکانیزم ارتقای خودکار به مسیر مستقیم (`P2P / LAN Direct`) پهنای باند کامل خط و تاخیر زیر یک میلی‌ثانیه را فراهم می‌سازد.

## نقشه مطالعه مستندات فنی این پوشه

تمام نتایج بررسی عمیق فنی در چهار سند تخصصی زیر دسته‌بندی شده‌اند تا به‌عنوان مرجع طراحی و پیاده‌سازی مورد استفاده قرار گیرند:

1. **سند [01-network-and-nat-traversal.md](./01-network-and-nat-traversal.md) — معماری شبکه، عبور از NAT و مقایسه مدل‌های ارتباطی**:
   کالبدشکافی انواع `NAT` (از `Full Cone` تا `Symmetric CGNAT`)، ماتریس موفقیت `UDP/TCP Hole Punching`، مقایسه چهار معماری شبکه (رله مالتی‌پلکس، هیبرید انی‌دسک، بدون سرور `DHT` و شبکه مجازی) و راهکارهای عبور از فایروال‌های سخت‌گیر روی پورت `443`.
2. **سند [02-agent-and-ssh-integration.md](./02-agent-and-ssh-integration.md) — معماری ایجنت مقصد، سرور SSH توکار و یکپارچه‌سازی با OpenSSH**:
   نحوه اتصال شفاف کلاینت `OpenSSH` با `ProxyCommand`، طراحی سرور `SSHv2` توکار داخل خود فایل اجرایی ایجنت (پشتیبانی از `PTY` در لینوکس و `ConPTY` در ویندوز بدون نیاز به نصب `sshd` یا دسترسی `root`)، مالتی‌پلکس کردن کانال‌ها و پشتیبانی از `SFTP` و `Port Forwarding`.
3. **سند [03-identity-security-and-crypto.md](./03-identity-security-and-crypto.md) — هویت رمزنگاری‌شده، امنیت لایه‌ای و مدل اعتماد صفر**:
   طراحی شناسه‌های ۹ رقمی غیرقابل جعل متصل به کلید عمومی `Ed25519`، رمزنگاری سرتاسری دو لایه (`Noise Protocol` / `mTLS` قبل از دست‌تکانی `SSH`) برای کور کردن کامل سرور رله (`Zero-Trust Relay`)، جلوگیری از حملات حدس شناسه و مدیریت لیست کنترل دسترسی (`ACL`).
4. **سند [04-tech-stack-and-implementation-plan.md](./04-tech-stack-and-implementation-plan.md) — انتخاب تکنولوژی، ملاحظات سیستم‌های امبدد و نقشه پیاده‌سازی**:
   مقایسه مهندسی `Rust`، `Go` و `C` با تمرکز ویژه بر مصرف رم و حجم باینری روی بردهای امبدد، طراحی قاب‌بندی پروتکل باینری (`Wire Protocol`)، ساختار پیشنهادی مخزن کد و برنامه اجرایی سه‌فازی از نسخه اولیه (`MVP`) تا نسخه کامل صنعتی.
5. **سند [05-serverless-and-free-tier-options.md](./05-serverless-and-free-tier-options.md) — پیش‌نیازها و راهکارهای کاملاً رایگان بدون خرید سرور (گوگل، کلودفلر و P2P)**:
   بررسی دقیق استفاده از سرویس‌های رایگان گوگل (`Google STUN`، `Firebase Spark`، `Cloud Run`)، قابلیت خواب زمستانی `WebSocket` در پلن رایگان `Cloudflare Durable Objects` و شبکه‌های عمومی رایگان `Iroh / DHT` بدون نیاز به کارت اعتباری یا سرور مجازی.
6. **سند [06-multi-transport-free-architecture.md](./06-multi-transport-free-architecture.md) — نتایج بنچمارک عملی شبکه و معماری نهایی سه‌موتوره رایگان**:
   گزارش تست زنده تاخیر و دسترس‌پذیری روی شبکه واقعی و طراحی دقیق سه موتور منتخب برنامه نهایی (`Direct LAN/P2P`، `Cloudflare Hibernated WSS :443` با پینگ ۱۰۴ میلی‌ثانیه و `Zero-Signup Binary MQTT-WSS / Port-443 Pool` با پینگ ۱۱۸ میلی‌ثانیه و مخفی‌سازی رمزنگاری‌شده کانال).
7. **سند [07-usage-and-cross-os-guide.md](./07-usage-and-cross-os-guide.md) — راهنمای عملیاتی ساخت، اجرا و اتصال بین ویندوز و لینوکس**:
   دستورالعمل گام‌به‌گام کامپایل، راه‌اندازی در ۳۰ ثانیه در هر ۴ ترکیب (`Windows ↔ Linux`، `Linux ↔ Linux` و `Windows ↔ Windows`)، انتقال فایل با `SCP/SFTP`، استفاده در `VS Code Remote-SSH` و استقرار ورکر رایگان کلودفلر.
8. **سند [08-gui-dashboard.md](./08-gui-dashboard.md) — داشبورد گرافیکی دوزبانه (`rssh-ui` / `rssh ui`)**:
   امکانات داشبورد محلی، ترمینال داخلی چندتبی، مدیریت فایل `SFTP`، سینی سیستم ویندوز/لینوکس، امنیت توکن محلی، اجرای خودکار در ورود به سیستم، اجرای بدون رابط گرافیکی روی سرور و بسته‌های قابل حمل و نصب‌کننده ویندوز/لینوکس.

</div>
