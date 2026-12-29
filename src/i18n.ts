// Bilingual (zh/en) UI copy. Chinese is the default language; the choice is
// persisted in localStorage under STORAGE_KEY.

export type Lang = "zh" | "en";

const STORAGE_KEY = "laninput.lang";

const zh = {
  // Brand & header
  "brand.sub": "局域网输入控制",
  "header.localMac": "本机 / THIS MAC",
  "header.fpCopyLabel": "复制完整设备指纹",
  "header.fpCopyTitle": "复制完整设备指纹\n{fp}",
  "header.permissionsAria": "系统权限状态",
  "fp.label": "指纹",
  "common.copy": "复制",
  "common.save": "保存",

  // Theme & language switches
  "theme.label.light": "浅色",
  "theme.label.dark": "深色",
  "theme.switchToLight": "切换到浅色主题",
  "theme.switchToDark": "切换到深色主题",
  "lang.toggleLabel": "中文",
  "lang.toggleTitle": "切换到英文",

  // Permission gate
  "permGate.section": "00 / 系统权限",
  "permGate.title": "允许 LanInput 捕获键鼠输入",
  "permGate.desc":
    "macOS 通过 CGEventTap 拦截键盘、鼠标与触控板事件，需要「辅助功能」与「输入监控」两项授权。 授权后回到本窗口；若状态未刷新，请退出并重新打开应用。",
  "perm.accessibility": "辅助功能",
  "perm.accessibilityEn": "Accessibility",
  "perm.accessibilityDesc": "拦截并转发本机键鼠事件",
  "perm.listen": "输入监控",
  "perm.listenEn": "Input Monitoring",
  "perm.listenDesc": "读取键盘与触控板输入流",
  "perm.granted": "已授权",
  "perm.ungranted": "未授权",
  "perm.grant": "去授权",
  "perm.chipTitle": "{label}：{status}",
  "perm.captureFailed": "捕获启动失败：{error}",

  // Device roster
  "roster.section": "01 / 接收端",
  "roster.title": "设备名册",
  "roster.fpLabel": "本机指纹 / SHA-256",
  "manual.label": "手动添加地址",
  "manual.placeholder": "192.168.1.20 或 host:42051",
  "manual.add": "加入",
  "devices.count.one": "{count} 台",
  "devices.count.other": "{count} 台",
  "empty.title": "尚未发现接收端",
  "empty.desc":
    "确认 Windows 端正在运行并与本机处于同一网段，稍候数秒；也可以在上方手动输入 IP 或 host:port。",
  "device.unnamed": "未命名设备",
  "device.namedTrusted": "已配对设备",
  "device.remote": "远程设备",
  "device.receiver": "接收端",
  "device.tagTrusted": "已信任",
  "device.tagPendingManual": "待配对 · 手动",
  "device.tagPendingLan": "待配对 · 局域网",
  "device.online": "在线",
  "device.offline": "离线",
  "device.discovered": "已发现",
  "device.manualAddress": "手动地址",
  "device.mdns": "mDNS 发现",
  "device.fpPending": "证书指纹配对时验证",
  "device.retry": "重试",
  "device.disconnect": "断开",
  "device.connect": "连接",
  "device.pairing": "配对中",
  "device.pair": "配对",
  "device.noEndpointPair": "设备缺少可用地址，无法配对",
  "device.confirmRemove": "确认移除",
  "device.remove": "移除",
  "device.removeTrustedTitle": "从信任列表移除该设备",
  "device.removeManualTitle": "移除手动添加的地址",
  "device.removeMdnsTitle": "忽略本次 mDNS 发现",

  // Connection states
  "conn.stamp.disconnected": "未连接",
  "conn.stamp.connecting": "正在连接",
  "conn.stamp.connected": "已连接",
  "conn.stamp.controlling": "正在控制",
  "conn.stamp.paused": "已暂停",
  "conn.stamp.reconnecting": "重新连接中",
  "conn.stamp.error": "连接失败",
  "conn.label.disconnected": "未连接",
  "conn.label.connecting": "连接中",
  "conn.label.connected": "已连接",
  "conn.label.controlling": "控制中",
  "conn.label.paused": "已暂停",
  "conn.label.reconnecting": "重连中",
  "conn.label.error": "连接失败",

  // Console
  "console.section": "02 / 链路与控制",
  "console.title": "控制台",
  "console.selectDevice": "从左侧选择一台接收端",
  "metrics.aria": "链路指标",
  "metrics.latency": "延迟 / RTT",
  "metrics.sent": "已发送 / SENT",
  "metrics.dropped": "丢弃 / DROPPED",
  "metrics.session": "会话 / SESSION",
  "shortcut.toggle": "切换远程控制",
  "shortcut.release": "紧急释放",
  "shortcut.customize": "自定义",
  "shortcut.settingsSection": "HOTKEYS / 热键设置",
  "shortcut.settingsTitle": "自定义快捷键",
  "shortcut.settingsDesc":
    "点击输入框后按下新的组合键（需包含 Ctrl、Option、Shift 或 Command）。全局释放热键留空可禁用。",
  "shortcut.toggleLabel": "切换远程控制",
  "shortcut.releaseLabel": "全局释放热键（可选）",
  "shortcut.releaseHint": "控制中按下可立即释放并停止本地捕获",
  "shortcut.clearRelease": "禁用",
  "shortcut.disabled": "已禁用",
  "shortcut.resetDefaults": "恢复默认",
  "shortcut.pressKeys": "请按下快捷键…",
  "shortcut.saved": "快捷键已保存",
  "shortcut.errEmptyToggle": "切换热键不能为空",
  "shortcut.errModifier": "快捷键至少需要一个修饰键（Ctrl / Option / Shift / Command）",
  "shortcut.errUnsupportedKey": "不支持该按键：{key}，请使用字母、数字、F1-F20 或常用功能键",
  "shortcut.errConflict": "切换热键与全局释放热键不能相同",
  "control.start": "开始远程控制",
  "control.stop": "停止远程控制",
  "control.resumePaused": "恢复控制",
  "control.continue": "继续控制",
  "control.hint.receiverPaused":
    "Windows 端已暂停输入，已停止注入。请在 Windows 托盘点击「恢复输入」后再继续控制。",
  "control.hint.resumeReady":
    "Windows 端已恢复输入。点击「继续控制」确认后才会重新开始注入。",
  "control.hint.capturing":
    "正在捕获本机键盘、鼠标与触控板，本地指针已锁定并隐藏。按 {release} 可立即释放。",
  "control.hint.connectedReady":
    "已连接 {target}。开始后将锁定本地光标并转发全部键鼠输入，按 {toggle} 或点击停止释放。",
  "control.hint.needPermissions":
    "需要先完成上方「辅助功能」与「输入监控」授权，才能捕获输入。",
  "control.connecting": "正在连接…",
  "control.reconnecting": "正在重新连接…",
  "control.hint.reconnecting":
    "会话中断，正在按退避间隔自动重连；恢复后可继续控制。",
  "control.hint.tls":
    "正在建立 TLS 1.3 加密会话，就绪后即可开始远程控制。",
  "control.retryConnect": "重试连接",
  "control.hint.connectFailed":
    "连接未建立。确认接收端在线、地址无误且已配对，然后重试。",
  "control.connectDevice": "连接设备",
  "control.hint.deviceGone": "设备已不在名册中，请重新添加地址。",
  "control.hint.noSelection":
    "先从左侧名册选择已配对设备，或添加一台接收端地址。",
  "control.missingEndpoint": "设备缺少地址",
  "control.hint.missingEndpoint":
    "该设备没有可用地址，请重新添加地址或等待 mDNS 发现。",
  "control.connectHint": "与 {target} 建立加密会话。首次使用前请确认已完成配对。",
  "control.hint.pairingBusy": "已有配对流程进行中。",
  "control.hint.pairingIntro":
    "首次连接需要双方核对 6 位验证码，配对成功后会自动连接。",
  "control.pairingInProgress": "配对进行中…",
  "control.pairDevice": "配对设备",

  // Logs & footer
  "log.section": "03 / 活动记录",
  "log.count.one": "{count} 行",
  "log.count.other": "{count} 行",
  "log.empty": "暂无日志。连接、配对与权限事件会记录在这里。",
  "footer.dataDir": "数据目录",

  // Pairing modal
  "pair.section": "PAIR VERIFY / 配对校验",
  "pair.title": "核对接收端的 6 位验证码",
  "pair.codeLabel": "6 位验证码",
  "pair.codeAria": "6 位验证码：{code}",
  "pair.codeWaiting": "等待验证码",
  "pair.fpLabel": "对端证书指纹",
  "pair.reject": "不一致，拒绝",
  "pair.approve": "一致，确认配对",
  "pair.cancel": "取消本次配对",
  "pair.cancelModal": "取消",
  "pair.cancelConnect": "取消连接",
  "pair.waitingCert": "等待对端证书…",
  "pair.msg.awaiting": "请核对接收端屏幕上显示的同一组数字。",
  "pair.msg.connecting": "正在与接收端建立加密连接并获取验证码…",
  "pair.msg.submitting": "等待接收端确认，请让对方管理员批准本次配对…",
  "pair.approveSubmitting": "等待接收端确认…",

  // Toasts & errors
  "toast.fpCopied": "已复制本机指纹",
  "toast.fpCopyFailed": "无法写入剪贴板，请手动选择指纹文本复制",
  "toast.readState": "无法读取应用状态：{error}",
  "error.generic": "操作失败",
} as const;

export type MessageKey = keyof typeof zh;

const en: Record<MessageKey, string> = {
  // Brand & header
  "brand.sub": "LAN Input Control",
  "header.localMac": "LOCAL / THIS MAC",
  "header.fpCopyLabel": "Copy full device fingerprint",
  "header.fpCopyTitle": "Copy full device fingerprint\n{fp}",
  "header.permissionsAria": "System permission status",
  "fp.label": "Fingerprint",
  "common.copy": "Copy",
  "common.save": "Save",

  // Theme & language switches
  "theme.label.light": "Light",
  "theme.label.dark": "Dark",
  "theme.switchToLight": "Switch to light theme",
  "theme.switchToDark": "Switch to dark theme",
  "lang.toggleLabel": "EN",
  "lang.toggleTitle": "Switch to Chinese",

  // Permission gate
  "permGate.section": "00 / SYSTEM PERMISSIONS",
  "permGate.title": "Allow LanInput to capture keyboard and mouse input",
  "permGate.desc":
    "macOS uses CGEventTap to intercept keyboard, mouse, and trackpad events, which requires both Accessibility and Input Monitoring permissions. Grant them and return to this window; if the status does not refresh, quit and reopen the app.",
  "perm.accessibility": "Accessibility",
  "perm.accessibilityEn": "",
  "perm.accessibilityDesc": "Intercept and forward local keyboard and mouse events",
  "perm.listen": "Input Monitoring",
  "perm.listenEn": "",
  "perm.listenDesc": "Read keyboard and trackpad input streams",
  "perm.granted": "Granted",
  "perm.ungranted": "Not granted",
  "perm.grant": "Grant access",
  "perm.chipTitle": "{label}: {status}",
  "perm.captureFailed": "Capture failed to start: {error}",

  // Device roster
  "roster.section": "01 / RECEIVERS",
  "roster.title": "Device roster",
  "roster.fpLabel": "LOCAL FINGERPRINT / SHA-256",
  "manual.label": "Add address manually",
  "manual.placeholder": "192.168.1.20 or host:42051",
  "manual.add": "Add",
  "devices.count.one": "{count} device",
  "devices.count.other": "{count} devices",
  "empty.title": "No receivers found yet",
  "empty.desc":
    "Make sure the Windows app is running on the same subnet and wait a few seconds; you can also enter an IP or host:port above.",
  "device.unnamed": "Unnamed device",
  "device.namedTrusted": "Paired device",
  "device.remote": "Remote device",
  "device.receiver": "Receiver",
  "device.tagTrusted": "Trusted",
  "device.tagPendingManual": "Unpaired · Manual",
  "device.tagPendingLan": "Unpaired · LAN",
  "device.online": "Online",
  "device.offline": "Offline",
  "device.discovered": "Discovered",
  "device.manualAddress": "Manual address",
  "device.mdns": "mDNS discovery",
  "device.fpPending": "Fingerprint verified during pairing",
  "device.retry": "Retry",
  "device.disconnect": "Disconnect",
  "device.connect": "Connect",
  "device.pairing": "Pairing…",
  "device.pair": "Pair",
  "device.noEndpointPair": "This device has no usable address and cannot be paired",
  "device.confirmRemove": "Confirm removal",
  "device.remove": "Remove",
  "device.removeTrustedTitle": "Remove this device from the trusted list",
  "device.removeManualTitle": "Remove this manually added address",
  "device.removeMdnsTitle": "Ignore this mDNS discovery",

  // Connection states
  "conn.stamp.disconnected": "Disconnected",
  "conn.stamp.connecting": "Connecting",
  "conn.stamp.connected": "Connected",
  "conn.stamp.controlling": "Controlling",
  "conn.stamp.paused": "Paused",
  "conn.stamp.reconnecting": "Reconnecting",
  "conn.stamp.error": "Connection failed",
  "conn.label.disconnected": "Disconnected",
  "conn.label.connecting": "Connecting",
  "conn.label.connected": "Connected",
  "conn.label.controlling": "Controlling",
  "conn.label.paused": "Paused",
  "conn.label.reconnecting": "Reconnecting",
  "conn.label.error": "Connection failed",

  // Console
  "console.section": "02 / LINK & CONTROL",
  "console.title": "Console",
  "console.selectDevice": "Select a receiver on the left",
  "metrics.aria": "Link metrics",
  "metrics.latency": "LATENCY / RTT",
  "metrics.sent": "SENT",
  "metrics.dropped": "DROPPED",
  "metrics.session": "SESSION",
  "shortcut.toggle": "Toggle remote control",
  "shortcut.release": "Emergency release",
  "shortcut.customize": "Customize",
  "shortcut.settingsSection": "HOTKEYS",
  "shortcut.settingsTitle": "Custom shortcuts",
  "shortcut.settingsDesc":
    "Click a field and press a new combination (must include Ctrl, Option, Shift, or Command). Leave the release hotkey empty to disable it.",
  "shortcut.toggleLabel": "Toggle remote control",
  "shortcut.releaseLabel": "Global release hotkey (optional)",
  "shortcut.releaseHint": "Press while controlling to release immediately",
  "shortcut.clearRelease": "Disable",
  "shortcut.disabled": "Disabled",
  "shortcut.resetDefaults": "Reset defaults",
  "shortcut.pressKeys": "Press a key combination…",
  "shortcut.saved": "Shortcuts saved",
  "shortcut.errEmptyToggle": "Toggle shortcut cannot be empty",
  "shortcut.errModifier": "Shortcut needs at least one modifier (Ctrl / Option / Shift / Command)",
  "shortcut.errUnsupportedKey": "Unsupported key: {key}. Use letters, digits, F1–F20, or common navigation keys",
  "shortcut.errConflict": "Toggle and release shortcuts must be different",
  "control.start": "Start remote control",
  "control.stop": "Stop remote control",
  "control.resumePaused": "Resume control",
  "control.continue": "Continue control",
  "control.hint.receiverPaused":
    "The Windows receiver paused input, so injection has stopped. Click Resume input in the Windows tray before continuing control.",
  "control.hint.resumeReady":
    "The Windows receiver resumed input. Injection restarts only after you click Continue control.",
  "control.hint.capturing":
    "Capturing local keyboard, mouse, and trackpad input. The local pointer is locked and hidden. Press {release} to release immediately.",
  "control.hint.connectedReady":
    "Connected to {target}. Starting locks the local cursor and forwards all keyboard and mouse input. Press {toggle} or click Stop to release.",
  "control.hint.needPermissions":
    "Grant Accessibility and Input Monitoring permissions above before capturing input.",
  "control.connecting": "Connecting…",
  "control.reconnecting": "Reconnecting…",
  "control.hint.reconnecting":
    "The session was interrupted and is reconnecting with backoff; control resumes once it recovers.",
  "control.hint.tls":
    "Establishing an encrypted TLS 1.3 session. Remote control becomes available once it is ready.",
  "control.retryConnect": "Retry connection",
  "control.hint.connectFailed":
    "The connection was not established. Make sure the receiver is online, the address is correct, and pairing is complete, then retry.",
  "control.connectDevice": "Connect device",
  "control.hint.deviceGone":
    "The device is no longer in the roster. Add its address again.",
  "control.hint.noSelection":
    "Select a paired device from the roster on the left, or add a receiver address.",
  "control.missingEndpoint": "Device has no address",
  "control.hint.missingEndpoint":
    "This device has no usable address. Add its address again or wait for mDNS discovery.",
  "control.connectHint":
    "Open an encrypted session with {target}. Make sure pairing is complete before first use.",
  "control.hint.pairingBusy": "A pairing is already in progress.",
  "control.hint.pairingIntro":
    "First-time connections require both sides to verify a 6-digit code. The app connects automatically after pairing succeeds.",
  "control.pairingInProgress": "Pairing in progress…",
  "control.pairDevice": "Pair device",

  // Logs & footer
  "log.section": "03 / ACTIVITY",
  "log.count.one": "{count} line",
  "log.count.other": "{count} lines",
  "log.empty":
    "No logs yet. Connection, pairing, and permission events will be recorded here.",
  "footer.dataDir": "DATA DIRECTORY",

  // Pairing modal
  "pair.section": "PAIR VERIFY",
  "pair.title": "Verify the 6-digit code on the receiver",
  "pair.codeLabel": "6-digit verification code",
  "pair.codeAria": "6-digit verification code: {code}",
  "pair.codeWaiting": "Waiting for code",
  "pair.fpLabel": "PEER CERTIFICATE FINGERPRINT",
  "pair.reject": "Mismatch, reject",
  "pair.approve": "Match, confirm pairing",
  "pair.cancel": "Cancel pairing",
  "pair.cancelModal": "Cancel",
  "pair.cancelConnect": "Cancel connection",
  "pair.waitingCert": "Waiting for peer certificate…",
  "pair.msg.awaiting":
    "Check that the same digits are shown on the receiver's screen.",
  "pair.msg.connecting":
    "Establishing an encrypted connection with the receiver and requesting the code…",
  "pair.msg.submitting":
    "Waiting for the receiver to confirm. Ask the receiver's administrator to approve this pairing…",
  "pair.approveSubmitting": "Waiting for receiver confirmation…",

  // Toasts & errors
  "toast.fpCopied": "Local fingerprint copied",
  "toast.fpCopyFailed":
    "Could not write to the clipboard. Select the fingerprint text and copy it manually.",
  "toast.readState": "Unable to read app state: {error}",
  "error.generic": "Operation failed",
};

// ---- Chinese messages emitted by the Go controller (controller.go) ----

const BACKEND_EN_EXACT: Record<string, string> = {
  "此构建不支持打开系统权限设置":
    "Opening system permission settings is not supported in this build",
  "该地址已在设备列表中": "This address is already in the device list",
  "该地址已通过 mDNS 发现，无需手动添加":
    "This address was already discovered via mDNS and does not need to be added manually",
  "该地址已是已配对设备": "This address is already a paired device",
  "设备不存在，请刷新后重试": "Device not found. Refresh and try again",
  "设备已配对，直接连接即可": "Device is already paired; connect to it directly",
  "设备缺少可用地址": "The device has no usable address",
  "已有配对流程进行中": "A pairing is already in progress",
  "应用尚未就绪": "The app is not ready yet",
  "正在连接并请求配对…": "Connecting and requesting pairing…",
  "核对接收端显示的验证码是否一致":
    "Check that the code matches the one shown on the receiver",
  "配对超时，请重试": "Pairing timed out. Try again",
  "当前没有等待确认的验证码":
    "There is no verification code awaiting confirmation",
  "已确认，等待接收端确认…": "Confirmed. Waiting for the receiver to confirm…",
  "已拒绝，正在通知接收端…": "Rejected. Notifying the receiver…",
  "请先完成配对，再连接设备": "Complete pairing before connecting to this device",
  "正在连接设备，请稍候": "Connecting to the device, please wait",
  "尚未连接设备": "No device is connected yet",
  "接收端已暂停输入，请在 Windows 托盘点击「恢复输入」后再继续控制":
    "The receiver paused input. Click Resume input in the Windows tray before continuing control",
  "缺少辅助功能或输入监控权限，请在权限面板中授权后重试":
    "Accessibility or Input Monitoring permission is missing. Grant it in the permission panel and try again",
  "连接已断开": "The connection was lost",
  "已配对设备": "Paired device",
  "未命名设备": "Unnamed device",
  "请输入接收端地址，例如 192.168.1.20:42051":
    "Enter a receiver address, e.g. 192.168.1.20:42051",
};

const BACKEND_EN_PREFIX: ReadonlyArray<readonly [string, string]> = [
  ["保存手动地址失败：", "Failed to save manual address: "],
  ["配对失败：", "Pairing failed: "],
  ["保存信任列表失败：", "Failed to save the trusted list: "],
  ["移除信任失败：", "Failed to remove trusted device: "],
  ["无法连接设备：", "Unable to connect to device: "],
  ["激活远程控制失败：", "Failed to activate remote control: "],
  ["初始化远程指针失败：", "Failed to initialize remote pointer: "],
  ["保存快捷键配置失败：", "Failed to save shortcut configuration: "],
];

const BACKEND_EN_PATTERNS: ReadonlyArray<readonly [RegExp, string]> = [
  [/^地址格式无效：(.*?)，示例 (.*)$/, "Invalid address format: $1 (example: $2)"],
  [/^地址格式无效：(.*)$/, "Invalid address format: $1"],
  [/^地址缺少主机名或 IP：(.*)$/, "Address is missing a hostname or IP: $1"],
  [/^端口无效：(.*)$/, "Invalid port: $1"],
  [/^快捷键不能为空$/, "Shortcut cannot be empty"],
  [/^快捷键格式无效：(.*)$/, "Invalid shortcut format: $1"],
  [/^快捷键至少需要一个修饰键.*$/, "Shortcut requires at least one modifier (Ctrl / Option / Shift / Command)"],
  [/^切换热键与全局释放热键冲突：(.*)$/, "Toggle and release shortcuts conflict: $1"],
  [/^快捷键与 macOS 系统快捷键冲突：(.*)$/, "Shortcut conflicts with a macOS system shortcut: $1"],
  [/^切换热键 (.*?) 注册失败（可能被系统或其他应用占用）：(.*)$/, "Failed to register toggle hotkey $1 (may be used by another app): $2"],
  [/^释放热键 (.*?) 注册失败（可能被系统或其他应用占用）：(.*)$/, "Failed to register release hotkey $1 (may be used by another app): $2"],
  [/^保存快捷键配置失败：(.*)$/, "Failed to save shortcut configuration: $1"],
];

const BACKEND_EN_EXACT_BY_LENGTH = Object.entries(BACKEND_EN_EXACT).sort(
  ([a], [b]) => b.length - a.length,
);

function translateEmbeddedEn(text: string): string {
  let out = text;
  for (const [zhText, enText] of BACKEND_EN_EXACT_BY_LENGTH) {
    if (out.includes(zhText)) {
      out = out.split(zhText).join(enText);
    }
  }
  for (const [zhPrefix, enPrefix] of BACKEND_EN_PREFIX) {
    if (out.includes(zhPrefix)) {
      out = out.split(zhPrefix).join(enPrefix);
    }
  }
  return out;
}

function translateBackendEn(text: string, depth = 0): string {
  if (!text || depth > 4) {
    return text;
  }
  const exact = BACKEND_EN_EXACT[text];
  if (exact !== undefined) {
    return exact;
  }
  for (const [zhPrefix, enPrefix] of BACKEND_EN_PREFIX) {
    if (text.startsWith(zhPrefix)) {
      const rest = translateBackendEn(text.slice(zhPrefix.length).trim(), depth + 1);
      return rest ? enPrefix + rest : enPrefix.trimEnd();
    }
  }
  for (const [pattern, replacement] of BACKEND_EN_PATTERNS) {
    if (pattern.test(text)) {
      return text.replace(pattern, replacement);
    }
  }
  // Controller messages can be embedded inside English log lines, e.g.
  // "cannot start control: 缺少辅助功能…".
  return translateEmbeddedEn(text);
}

// ---- State & persistence ----

function readStoredLang(): Lang | null {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    return raw === "zh" || raw === "en" ? raw : null;
  } catch {
    return null;
  }
}

let currentLang: Lang = readStoredLang() ?? "zh";

export function toggleLang(): Lang {
  const next: Lang = currentLang === "zh" ? "en" : "zh";
  currentLang = next;
  try {
    window.localStorage.setItem(STORAGE_KEY, next);
  } catch {
    // Storage may be unavailable; keep the choice for this session.
  }
  return next;
}

function dict(): Record<MessageKey, string> {
  return currentLang === "en" ? en : zh;
}

export function t(
  key: MessageKey,
  params?: Record<string, string | number>,
): string {
  const template = dict()[key];
  if (!params) {
    return template;
  }
  return template.replace(/\{(\w+)\}/g, (match, name: string) => {
    const value = params[name];
    return value === undefined ? match : String(value);
  });
}

export function tCount(
  one: MessageKey,
  other: MessageKey,
  count: number,
): string {
  return t(count === 1 ? one : other, { count });
}

function lookup(key: string | undefined): string | null {
  if (!key) {
    return null;
  }
  const value = (dict() as Record<string, string | undefined>)[key];
  return value === undefined ? null : value;
}

// Applies the dictionary to static markup marked with data-i18n* attributes.
export function applyDocumentI18n(): void {
  document.documentElement.lang = currentLang === "zh" ? "zh-CN" : "en";
  document.querySelectorAll<HTMLElement>("[data-i18n]").forEach((node) => {
    const text = lookup(node.dataset.i18n);
    if (text !== null) {
      node.textContent = text;
    }
  });
  document.querySelectorAll<HTMLElement>("[data-i18n-title]").forEach((node) => {
    const text = lookup(node.dataset.i18nTitle);
    if (text !== null) {
      node.title = text;
    }
  });
  document
    .querySelectorAll<HTMLElement>("[data-i18n-aria-label]")
    .forEach((node) => {
      const text = lookup(node.dataset.i18nAriaLabel);
      if (text !== null) {
        node.setAttribute("aria-label", text);
      }
    });
  document
    .querySelectorAll<HTMLElement>("[data-i18n-placeholder]")
    .forEach((node) => {
      const text = lookup(node.dataset.i18nPlaceholder);
      if (text !== null && node instanceof HTMLInputElement) {
        node.placeholder = text;
      }
    });
}

// Translates a message produced by the Go side (controller.go, capture errors)
// into the active language. Chinese mode returns the original text untouched.
export function localizeBackend(text: string): string {
  if (!text || currentLang === "zh") {
    return text;
  }
  return translateBackendEn(text)
    .replaceAll("Accessibility (辅助功能)", "Accessibility")
    .replaceAll("Input Monitoring (输入监控)", "Input Monitoring");
}

// Maps backend placeholder device names ("未命名设备" etc.) to the active
// language. Returns "" for an empty name so callers can pick a fallback.
export function localizeDeviceName(raw: string): string {
  const name = raw.trim();
  switch (name) {
    case "":
      return "";
    case "已配对设备":
      return t("device.namedTrusted");
    case "未命名设备":
      return t("device.unnamed");
    case "远程设备":
      return t("device.remote");
    default:
      return name;
  }
}
