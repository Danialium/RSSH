/* RSSH Remote — bilingual dictionary (English / Persian) and DOM localization helpers. */
(function () {
  "use strict";

  const dict = {
    en: {
      "app.tagline": "Remote SSH, anywhere",
      "nav.dashboard": "Dashboard",
      "nav.terminal": "Terminal",
      "nav.files": "Files",
      "nav.settings": "Settings",
      "sidebar.version": "Version",
      "actions.quickConnect": "Quick connect",
      "actions.connect": "Connect",
      "actions.disconnect": "Disconnect",
      "actions.newConnection": "New connection",
      "actions.up": "Parent folder",
      "actions.go": "Go",
      "actions.refresh": "Refresh",
      "actions.newFolder": "New folder",
      "actions.upload": "Upload",
      "actions.save": "Save changes",
      "actions.show": "Show",
      "actions.hide": "Hide",
      "actions.quit": "Quit RSSH",
      "actions.close": "Close",
      "actions.cancel": "Cancel",
      "actions.confirm": "Confirm",
      "actions.delete": "Delete",

      "pages.dashboard.title": "Dashboard",
      "pages.dashboard.subtitle": "Control this device, watch the host agent and connect to peers",
      "pages.terminal.title": "Terminal",
      "pages.terminal.subtitle": "Encrypted interactive shells over the RSSH mesh",
      "pages.files.title": "File manager",
      "pages.files.subtitle": "Browse, upload and download files over SFTP",
      "pages.settings.title": "Settings",
      "pages.settings.subtitle": "Identity, relays, startup and trusted devices",

      "dashboard.device.title": "This device",
      "dashboard.device.subtitle": "Share this ID to receive secure E2EE connections",
      "dashboard.device.idLabel": "Device ID",
      "dashboard.device.copyId": "Copy device ID",
      "dashboard.device.e2eeLabel": "X25519 + ChaCha20-Poly1305",
      "dashboard.device.accessToken": "Access token",
      "dashboard.device.showToken": "Show token",
      "dashboard.device.hideToken": "Hide token",
      "dashboard.device.copyToken": "Copy token",
      "dashboard.device.shareHint": "The device ID is public. Keep the access token secret — it is the SSH password for this device.",

      "dashboard.agent.title": "Host agent",
      "dashboard.agent.subtitle": "Accepts incoming RSSH connections on this device",
      "dashboard.agent.activeSessions": "active sessions",
      "dashboard.agent.needRunning": "The agent must be running to receive connections. Transport engines connect automatically.",
      "agent.running": "Running",
      "agent.stopped": "Stopped",
      "agent.uptime": "Up for {t}",
      "agent.start": "Start agent",
      "agent.stop": "Stop agent",
      "transport.lan": "LAN Direct",
      "transport.cf": "Cloudflare",
      "transport.mqtt": "MQTT",
      "transport.nostr": "Nostr",
      "transport.online": "online",
      "transport.connecting": "connecting",
      "transport.starting": "starting",
      "transport.offline": "offline",

      "dashboard.connect.title": "Connect to a device",
      "dashboard.connect.subtitle": "Open an encrypted SSH session to any online RSSH device",
      "connect.modalTitle": "New connection",
      "connect.modalSubtitle": "Open an encrypted SSH session over the RSSH mesh",
      "connect.targetLabel": "Device ID or alias",
      "connect.tokenLabel": "Access token",
      "connect.tokenPlaceholder": "Target SSH password",
      "connect.transportLabel": "Transport",
      "connect.transport.auto": "Auto (recommended)",
      "connect.transport.lan": "LAN direct",
      "connect.transport.cf": "Cloudflare",
      "connect.transport.mqtt": "MQTT",
      "connect.transport.nostr": "Nostr",
      "connect.commandLabel": "Startup command (optional)",
      "connect.commandPlaceholder": "e.g. htop",
      "connect.connecting": "Connecting to {target}…",
      "connect.failed": "Connection failed",

      "dashboard.logs.title": "Live activity",
      "dashboard.logs.subtitle": "Agent and session events update automatically",
      "dashboard.logs.live": "Live",
      "logs.empty": "No activity yet. Start the agent or connect to a device.",

      "terminal.newTabTitle": "New terminal tab",
      "terminal.empty.title": "No open terminal",
      "terminal.empty.desc": "Connect to an RSSH device to start an encrypted interactive shell. Each tab is an independent session.",
      "terminal.tabTitle": "Terminal",
      "terminal.connecting": "Establishing encrypted session…",
      "terminal.connected": "Connected",
      "terminal.exited": "Session ended (exit code {code})",
      "terminal.disconnected": "Disconnected from {target}",
      "terminal.connectionLost": "Connection closed",
      "terminal.reconnect": "Reconnect",
      "terminal.remoteClosed": "Remote shell closed",

      "files.connectionLabel": "Connection",
      "files.pathPlaceholder": "/home/user",
      "files.drop": "Drop files to upload",
      "files.emptyNoConn.title": "No connection selected",
      "files.emptyNoConn.desc": "Connect to a device to browse and transfer files over SFTP.",
      "files.emptyConn.title": "No active connection",
      "files.emptyConn.desc": "Open a new connection to this device to browse its files.",
      "files.name": "Name",
      "files.size": "Size",
      "files.modified": "Modified",
      "files.actions": "Actions",
      "files.emptyDir": "This folder is empty.",
      "files.download": "Download",
      "files.rename": "Rename",
      "files.delete": "Delete",
      "files.newFolderTitle": "New folder",
      "files.newFolderLabel": "Folder name",
      "files.renameTitle": "Rename",
      "files.renameLabel": "New name",
      "files.deleteTitle": "Delete {name}?",
      "files.deleteMessage": "This permanently removes “{name}” from the remote device. This action cannot be undone.",
      "files.downloading": "Downloading {name}…",
      "files.uploading": "Uploading {name}…",
      "files.uploaded": "{name} uploaded",
      "files.failed": "Transfer failed",
      "files.noConnOption": "— No connection —",
      "files.connBusy": "Connect first to browse files",

      "settings.identity.title": "Identity & access",
      "settings.identity.desc": "Device identity is derived from your Ed25519 key and never changes",
      "settings.alias": "Device alias",
      "settings.aliasPlaceholder": "board-lab-01",
      "settings.aliasHint": "Optional friendly name, usable as alias.rssh when connecting.",
      "settings.token": "Access token (SSH password)",
      "settings.tokenHint": "Used by remote clients to authenticate to this device.",
      "settings.netkey": "Network key (NetKey)",
      "settings.netkeyHint": "Shared secret for your devices. Every peer must use the exact same NetKey.",
      "settings.transports.title": "Relay transports",
      "settings.transports.desc": "Zero-config defaults work out of the box; customize for private relays",
      "settings.cfUrl": "Cloudflare WSS URL",
      "settings.cfToken": "Cloudflare token",
      "settings.mqtt": "MQTT-WSS brokers",
      "settings.mqttPlaceholder": "wss://broker.hivemq.com:8884/mqtt",
      "settings.mqttHint": "One URL per line. Empty uses the built-in zero-signup broker.",
      "settings.nostr": "Nostr WSS relays",
      "settings.nostrPlaceholder": "wss://nos.lol",
      "settings.nostrHint": "One URL per line. Empty uses the built-in port-443 relay pool.",
      "settings.startup.title": "Startup & background",
      "settings.startup.desc": "Run the host agent and keep RSSH available in the system tray",
      "settings.autoAgent": "Start host agent with RSSH",
      "settings.autoAgentHint": "Immediately accept incoming connections when the app starts.",
      "settings.launchAtLogin": "Launch at login",
      "settings.launchAtLoginHint": "Start minimized in the system tray when you sign in to your computer.",
      "settings.saved": "Saved",
      "settings.saving": "Saving…",
      "settings.saveFailed": "Could not save settings",
      "settings.keys.title": "Authorized SSH keys",
      "settings.keys.desc": "Public keys allowed to log in without the access token",
      "settings.keys.addLabel": "Add public key",
      "settings.keys.addPlaceholder": "ssh-ed25519 AAAA... user@host",
      "settings.keys.addBtn": "Add key",
      "settings.keys.empty": "No authorized keys yet.",
      "settings.keys.removeTitle": "Remove this key?",
      "settings.keys.removeMessage": "Clients using this public key will no longer be able to log in.",
      "settings.known.title": "Trusted devices",
      "settings.known.desc": "Trust-on-first-use pinned Ed25519 keys of devices you connected to",
      "settings.known.empty": "No trusted devices yet. They appear after your first connection.",
      "settings.known.forgetTitle": "Forget this device?",
      "settings.known.forgetMessage": "The pinned key for {id} will be forgotten. You will be asked to trust it again on the next connection.",
      "settings.about.title": "About & data",
      "settings.about.desc": "Local state and application lifecycle",
      "settings.about.version": "Version",
      "settings.about.platform": "Platform",
      "settings.about.configDir": "Data directory",
      "settings.about.quitHint": "Quitting stops the host agent and closes all active sessions.",
      "settings.about.quitTitle": "Quit RSSH?",
      "settings.about.quitMessage": "The host agent and all active SSH sessions will be stopped. If RSSH is running in the tray, it will exit completely.",

      "gate.title": "Reopen RSSH from the tray",
      "gate.desc": "This dashboard needs the one-time launch token. Open “Dashboard” from the RSSH tray menu, or start RSSH again from the application.",

      "toast.copied": "Copied to clipboard",
      "toast.copyFailed": "Could not copy to clipboard",
      "toast.configSaved": "Settings saved",
      "toast.keyAdded": "Public key added",
      "toast.keyRemoved": "Public key removed",
      "toast.forgotten": "Device forgotten",
      "toast.connected": "Connected to {target}",
      "toast.disconnected": "Disconnected",
      "toast.agentStarted": "Host agent started",
      "toast.agentStopped": "Host agent stopped",
      "toast.folderCreated": "Folder created",
      "toast.renamed": "Renamed",
      "toast.deleted": "Deleted",
      "toast.quitSent": "RSSH is shutting down…",
      "errors.generic": "Something went wrong",
      "errors.network": "Cannot reach the RSSH service. Is the app still running?",
      "errors.uploadFailed": "Upload failed",
      "errors.downloadFailed": "Download failed",
      "errors.mkdirFailed": "Could not create folder",
      "errors.renameFailed": "Could not rename",
      "errors.deleteFailed": "Could not delete"
    },

    fa: {
      "app.tagline": "SSH راه دور، از هر کجا",
      "nav.dashboard": "داشبورد",
      "nav.terminal": "ترمینال",
      "nav.files": "فایل‌ها",
      "nav.settings": "تنظیمات",
      "sidebar.version": "نسخه",
      "actions.quickConnect": "اتصال سریع",
      "actions.connect": "اتصال",
      "actions.disconnect": "قطع اتصال",
      "actions.newConnection": "اتصال جدید",
      "actions.up": "پوشه والد",
      "actions.go": "برو",
      "actions.refresh": "بازخوانی",
      "actions.newFolder": "پوشه جدید",
      "actions.upload": "بارگذاری",
      "actions.save": "ذخیره تغییرات",
      "actions.show": "نمایش",
      "actions.hide": "پنهان کردن",
      "actions.quit": "خروج از RSSH",
      "actions.close": "بستن",
      "actions.cancel": "انصراف",
      "actions.confirm": "تأیید",
      "actions.delete": "حذف",

      "pages.dashboard.title": "داشبورد",
      "pages.dashboard.subtitle": "این دستگاه را کنترل کنید، عامل میزبان را ببینید و به دستگاه‌ها وصل شوید",
      "pages.terminal.title": "ترمینال",
      "pages.terminal.subtitle": "شل‌های تعاملی رمزنگاری‌شده روی شبکه RSSH",
      "pages.files.title": "مدیریت فایل",
      "pages.files.subtitle": "مرور، بارگذاری و دانلود فایل‌ها با SFTP",
      "pages.settings.title": "تنظیمات",
      "pages.settings.subtitle": "هویت، رله‌ها، راه‌اندازی و دستگاه‌های مورد اعتماد",

      "dashboard.device.title": "این دستگاه",
      "dashboard.device.subtitle": "این شناسه را به اشتراک بگذارید تا اتصالات امن E2EE دریافت کنید",
      "dashboard.device.idLabel": "شناسه دستگاه",
      "dashboard.device.copyId": "کپی شناسه دستگاه",
      "dashboard.device.e2eeLabel": "X25519 + ChaCha20-Poly1305",
      "dashboard.device.accessToken": "توکن دسترسی",
      "dashboard.device.showToken": "نمایش توکن",
      "dashboard.device.hideToken": "پنهان کردن توکن",
      "dashboard.device.copyToken": "کپی توکن",
      "dashboard.device.shareHint": "شناسه دستگاه عمومی است. توکن دسترسی را محرمانه نگه دارید — این همان رمز SSH این دستگاه است.",

      "dashboard.agent.title": "عامل میزبان",
      "dashboard.agent.subtitle": "اتصالات ورودی RSSH را روی این دستگاه می‌پذیرد",
      "dashboard.agent.activeSessions": "نشست فعال",
      "dashboard.agent.needRunning": "برای دریافت اتصالات، عامل باید در حال اجرا باشد. موتورهای انتقال به‌صورت خودکار متصل می‌شوند.",
      "agent.running": "در حال اجرا",
      "agent.stopped": "متوقف",
      "agent.uptime": "مدت اجرا: {t}",
      "agent.start": "اجرای عامل",
      "agent.stop": "توقف عامل",
      "transport.lan": "شبکه محلی",
      "transport.cf": "کلادفلر",
      "transport.mqtt": "MQTT",
      "transport.nostr": "Nostr",
      "transport.online": "متصل",
      "transport.connecting": "در حال اتصال",
      "transport.starting": "در حال شروع",
      "transport.offline": "آفلاین",

      "dashboard.connect.title": "اتصال به دستگاه",
      "dashboard.connect.subtitle": "یک نشست SSH رمزنگاری‌شده به هر دستگاه آنلاین RSSH باز کنید",
      "connect.modalTitle": "اتصال جدید",
      "connect.modalSubtitle": "یک نشست SSH رمزنگاری‌شده روی شبکه RSSH باز کنید",
      "connect.targetLabel": "شناسه دستگاه یا نام مستعار",
      "connect.tokenLabel": "توکن دسترسی",
      "connect.tokenPlaceholder": "رمز SSH دستگاه مقصد",
      "connect.transportLabel": "مسیر انتقال",
      "connect.transport.auto": "خودکار (پیشنهادی)",
      "connect.transport.lan": "مستقیم در شبکه محلی",
      "connect.transport.cf": "کلادفلر",
      "connect.transport.mqtt": "MQTT",
      "connect.transport.nostr": "Nostr",
      "connect.commandLabel": "دستور شروع (اختیاری)",
      "connect.commandPlaceholder": "مثلاً htop",
      "connect.connecting": "در حال اتصال به {target}…",
      "connect.failed": "اتصال ناموفق بود",

      "dashboard.logs.title": "فعالیت زنده",
      "dashboard.logs.subtitle": "رویدادهای عامل و نشست‌ها به‌طور خودکار به‌روز می‌شوند",
      "dashboard.logs.live": "زنده",
      "logs.empty": "هنوز فعالیتی نیست. عامل را اجرا کنید یا به یک دستگاه وصل شوید.",

      "terminal.newTabTitle": "تب ترمینال جدید",
      "terminal.empty.title": "ترمینالی باز نیست",
      "terminal.empty.desc": "برای شروع یک شل تعاملی رمزنگاری‌شده به یک دستگاه RSSH وصل شوید. هر تب یک نشست مستقل است.",
      "terminal.tabTitle": "ترمینال",
      "terminal.connecting": "در حال برقراری نشست رمزنگاری‌شده…",
      "terminal.connected": "متصل شد",
      "terminal.exited": "نشست پایان یافت (کد خروج {code})",
      "terminal.disconnected": "اتصال به {target} قطع شد",
      "terminal.connectionLost": "اتصال بسته شد",
      "terminal.reconnect": "اتصال مجدد",
      "terminal.remoteClosed": "شل راه دور بسته شد",

      "files.connectionLabel": "اتصال",
      "files.pathPlaceholder": "/home/user",
      "files.drop": "فایل‌ها را برای بارگذاری رها کنید",
      "files.emptyNoConn.title": "اتصالی انتخاب نشده",
      "files.emptyNoConn.desc": "برای مرور و انتقال فایل‌ها با SFTP به یک دستگاه وصل شوید.",
      "files.emptyConn.title": "اتصال فعالی وجود ندارد",
      "files.emptyConn.desc": "برای مرور فایل‌های این دستگاه یک اتصال جدید باز کنید.",
      "files.name": "نام",
      "files.size": "حجم",
      "files.modified": "تاریخ تغییر",
      "files.actions": "عملیات",
      "files.emptyDir": "این پوشه خالی است.",
      "files.download": "دانلود",
      "files.rename": "تغییر نام",
      "files.delete": "حذف",
      "files.newFolderTitle": "پوشه جدید",
      "files.newFolderLabel": "نام پوشه",
      "files.renameTitle": "تغییر نام",
      "files.renameLabel": "نام جدید",
      "files.deleteTitle": "حذف {name}؟",
      "files.deleteMessage": "«{name}» برای همیشه از دستگاه راه دور حذف می‌شود. این کار قابل بازگشت نیست.",
      "files.downloading": "در حال دانلود {name}…",
      "files.uploading": "در حال بارگذاری {name}…",
      "files.uploaded": "{name} بارگذاری شد",
      "files.failed": "انتقال ناموفق بود",
      "files.noConnOption": "— بدون اتصال —",
      "files.connBusy": "برای مرور فایل‌ها ابتدا متصل شوید",

      "settings.identity.title": "هویت و دسترسی",
      "settings.identity.desc": "هویت دستگاه از کلید Ed25519 شما مشتق می‌شود و هرگز تغییر نمی‌کند",
      "settings.alias": "نام مستعار دستگاه",
      "settings.aliasPlaceholder": "board-lab-01",
      "settings.aliasHint": "نام دلخواه اختیاری که هنگام اتصال می‌توانید به‌صورت alias.rssh استفاده کنید.",
      "settings.token": "توکن دسترسی (رمز SSH)",
      "settings.tokenHint": "کلاینت‌های راه دور با این توکن به دستگاه احراز هویت می‌کنند.",
      "settings.netkey": "کلید شبکه (NetKey)",
      "settings.netkeyHint": "راز مشترک دستگاه‌های شما. همه همتایان باید دقیقاً از یک NetKey استفاده کنند.",
      "settings.transports.title": "مسیرهای انتقال رله",
      "settings.transports.desc": "پیش‌فرض‌ها بدون تنظیم کار می‌کنند؛ برای رله‌های خصوصی سفارشی‌سازی کنید",
      "settings.cfUrl": "نشانی Cloudflare WSS",
      "settings.cfToken": "توکن کلادفلر",
      "settings.mqtt": "بروکرهای MQTT-WSS",
      "settings.mqttPlaceholder": "wss://broker.hivemq.com:8884/mqtt",
      "settings.mqttHint": "هر خط یک نشانی. خالی بودن یعنی استفاده از بروکر داخلی بدون ثبت‌نام.",
      "settings.nostr": "رله‌های Nostr WSS",
      "settings.nostrPlaceholder": "wss://nos.lol",
      "settings.nostrHint": "هر خط یک نشانی. خالی بودن یعنی استفاده از استخر رله داخلی روی پورت ۴۴۳.",
      "settings.startup.title": "راه‌اندازی و پس‌زمینه",
      "settings.startup.desc": "عامل میزبان را اجرا کنید و RSSH را در سیستم‌تری در دسترس نگه دارید",
      "settings.autoAgent": "اجرای عامل میزبان همراه RSSH",
      "settings.autoAgentHint": "به‌محض شروع برنامه اتصالات ورودی را بپذیر.",
      "settings.launchAtLogin": "اجرا هنگام ورود به سیستم",
      "settings.launchAtLoginHint": "هنگام ورود به کامپیوتر، به‌صورت کمینه در سینی سیستم اجرا شود.",
      "settings.saved": "ذخیره شد",
      "settings.saving": "در حال ذخیره…",
      "settings.saveFailed": "ذخیره تنظیمات ممکن نشد",
      "settings.keys.title": "کلیدهای SSH مجاز",
      "settings.keys.desc": "کلیدهای عمومی‌ای که می‌توانند بدون توکن دسترسی وارد شوند",
      "settings.keys.addLabel": "افزودن کلید عمومی",
      "settings.keys.addPlaceholder": "ssh-ed25519 AAAA... user@host",
      "settings.keys.addBtn": "افزودن کلید",
      "settings.keys.empty": "هنوز کلید مجازی وجود ندارد.",
      "settings.keys.removeTitle": "این کلید حذف شود؟",
      "settings.keys.removeMessage": "کلاینت‌هایی که از این کلید عمومی استفاده می‌کنند دیگر نمی‌توانند وارد شوند.",
      "settings.known.title": "دستگاه‌های مورد اعتماد",
      "settings.known.desc": "کلیدهای Ed25519 دستگاه‌هایی که به آن‌ها وصل شده‌اید (اعتماد در اولین اتصال)",
      "settings.known.empty": "هنوز دستگاه مورد اعتمادی ثبت نشده. پس از اولین اتصال اینجا نمایش داده می‌شود.",
      "settings.known.forgetTitle": "فراموش کردن این دستگاه؟",
      "settings.known.forgetMessage": "کلید ثبت‌شده برای {id} فراموش می‌شود و در اتصال بعدی دوباره از شما تأیید خواسته می‌شود.",
      "settings.about.title": "درباره و داده‌ها",
      "settings.about.desc": "وضعیت محلی و چرخه عمر برنامه",
      "settings.about.version": "نسخه",
      "settings.about.platform": "پلتفرم",
      "settings.about.configDir": "پوشه داده‌ها",
      "settings.about.quitHint": "خروج، عامل میزبان را متوقف و همه نشست‌های فعال را می‌بندد.",
      "settings.about.quitTitle": "از RSSH خارج شود؟",
      "settings.about.quitMessage": "عامل میزبان و همه نشست‌های SSH فعال متوقف می‌شوند. اگر RSSH در سینی سیستم در حال اجراست، کاملاً بسته می‌شود.",

      "gate.title": "RSSH را از سینی سیستم باز کنید",
      "gate.desc": "این داشبورد به توکن یک‌بارمصرف راه‌اندازی نیاز دارد. از منوی سینی سیستم گزینه «داشبورد» را باز کنید یا RSSH را دوباره از برنامه اجرا کنید.",

      "toast.copied": "در کلیپ‌بورد کپی شد",
      "toast.copyFailed": "کپی در کلیپ‌بورد ممکن نشد",
      "toast.configSaved": "تنظیمات ذخیره شد",
      "toast.keyAdded": "کلید عمومی اضافه شد",
      "toast.keyRemoved": "کلید عمومی حذف شد",
      "toast.forgotten": "دستگاه فراموش شد",
      "toast.connected": "به {target} متصل شدید",
      "toast.disconnected": "اتصال قطع شد",
      "toast.agentStarted": "عامل میزبان اجرا شد",
      "toast.agentStopped": "عامل میزبان متوقف شد",
      "toast.folderCreated": "پوشه ساخته شد",
      "toast.renamed": "تغییر نام داده شد",
      "toast.deleted": "حذف شد",
      "toast.quitSent": "RSSH در حال خاموش شدن است…",
      "errors.generic": "خطایی رخ داد",
      "errors.network": "ارتباط با سرویس RSSH برقرار نشد. آیا برنامه هنوز در حال اجراست؟",
      "errors.uploadFailed": "بارگذاری ناموفق بود",
      "errors.downloadFailed": "دانلود ناموفق بود",
      "errors.mkdirFailed": "ساخت پوشه ممکن نشد",
      "errors.renameFailed": "تغییر نام ممکن نشد",
      "errors.deleteFailed": "حذف ممکن نشد"
    }
  };

  const STORAGE_KEY = "rssh.lang";
  let current = "en";

  function detect() {
    let saved = null;
    try { saved = localStorage.getItem(STORAGE_KEY); } catch (e) { /* ignore */ }
    if (saved === "en" || saved === "fa") return saved;
    const nav = (navigator.language || navigator.userLanguage || "").toLowerCase();
    const langs = (navigator.languages || []).map(function (l) { return String(l).toLowerCase(); });
    if (nav.indexOf("fa") === 0 || nav.indexOf("per") === 0 || langs.some(function (l) { return l.indexOf("fa") === 0 || l.indexOf("per") === 0; })) {
      return "fa";
    }
    return "en";
  }

  function t(key, vars) {
    let s = dict[current] && dict[current][key];
    if (s == null) s = dict.en[key];
    if (s == null) return key;
    if (vars) {
      Object.keys(vars).forEach(function (k) {
        s = s.split("{" + k + "}").join(String(vars[k]));
      });
    }
    return s;
  }

  function apply(root) {
    const scope = root || document;
    scope.querySelectorAll("[data-i18n]").forEach(function (el) {
      el.textContent = t(el.getAttribute("data-i18n"));
    });
    scope.querySelectorAll("[data-i18n-title]").forEach(function (el) {
      el.setAttribute("title", t(el.getAttribute("data-i18n-title")));
    });
    scope.querySelectorAll("[data-i18n-placeholder]").forEach(function (el) {
      el.setAttribute("placeholder", t(el.getAttribute("data-i18n-placeholder")));
    });
    scope.querySelectorAll("[data-i18n-aria-label]").forEach(function (el) {
      el.setAttribute("aria-label", t(el.getAttribute("data-i18n-aria-label")));
    });
  }

  function setLang(lang) {
    current = lang === "fa" ? "fa" : "en";
    document.documentElement.lang = current;
    document.documentElement.dir = current === "fa" ? "rtl" : "ltr";
    try { localStorage.setItem(STORAGE_KEY, current); } catch (e) { /* ignore */ }
    apply(document);
    return current;
  }

  window.I18N = {
    t: t,
    apply: apply,
    setLang: setLang,
    getLang: function () { return current; },
    init: function () {
      current = detect();
      document.documentElement.lang = current;
      document.documentElement.dir = current === "fa" ? "rtl" : "ltr";
      apply(document);
      return current;
    }
  };
})();
