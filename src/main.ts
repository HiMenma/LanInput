import {
  Controller,
  events,
  type AppState,
  type DeviceView,
  type PermissionsStatus,
} from "./mygo";

function byId<T extends HTMLElement>(id: string): T {
  const node = document.getElementById(id);
  if (!node) {
    throw new Error(`missing element #${id}`);
  }
  return node as T;
}

const dom = {
  deviceName: byId<HTMLElement>("device-name"),
  deviceId: byId<HTMLElement>("device-id"),
  fpShort: byId<HTMLElement>("fp-short"),
  fpChip: byId<HTMLButtonElement>("fp-chip"),
  chipAccessibility: byId<HTMLElement>("chip-accessibility"),
  chipListen: byId<HTMLElement>("chip-listen"),
  permGate: byId<HTMLElement>("perm-gate"),
  permError: byId<HTMLElement>("perm-error"),
  stepAccessibility: byId<HTMLElement>("step-accessibility"),
  stepAccessibilityState: byId<HTMLElement>("step-accessibility-state"),
  btnAccessibility: byId<HTMLButtonElement>("btn-accessibility"),
  stepListen: byId<HTMLElement>("step-listen"),
  stepListenState: byId<HTMLElement>("step-listen-state"),
  btnListen: byId<HTMLButtonElement>("btn-listen"),
  deviceCount: byId<HTMLElement>("device-count"),
  manualForm: byId<HTMLFormElement>("manual-form"),
  manualInput: byId<HTMLInputElement>("manual-input"),
  deviceList: byId<HTMLElement>("device-list"),
  fullFp: byId<HTMLElement>("full-fp"),
  copyFp: byId<HTMLButtonElement>("copy-fp"),
  linkTag: byId<HTMLElement>("link-tag"),
  readout: byId<HTMLElement>("readout"),
  stateStamp: byId<HTMLElement>("state-stamp"),
  readoutDevice: byId<HTMLElement>("readout-device"),
  readoutEndpoint: byId<HTMLElement>("readout-endpoint"),
  readoutError: byId<HTMLElement>("readout-error"),
  signal: byId<HTMLElement>("signal"),
  signalLabel: byId<HTMLElement>("signal-label"),
  primaryControl: byId<HTMLButtonElement>("primary-control"),
  controlHint: byId<HTMLElement>("control-hint"),
  metricLatency: byId<HTMLElement>("metric-latency"),
  metricEvents: byId<HTMLElement>("metric-events"),
  metricDropped: byId<HTMLElement>("metric-dropped"),
  metricSession: byId<HTMLElement>("metric-session"),
  logCount: byId<HTMLElement>("log-count"),
  logLines: byId<HTMLElement>("log-lines"),
  footerDataDir: byId<HTMLElement>("data-dir"),
  footerVersion: byId<HTMLElement>("version"),
  pairingModal: byId<HTMLElement>("pairing-modal"),
  pairingTicket: byId<HTMLElement>("pairing-ticket-container"),
  pairingStep: byId<HTMLElement>("pairing-step"),
  pairingPeer: byId<HTMLElement>("pairing-peer"),
  pairingEndpoint: byId<HTMLElement>("pairing-endpoint"),
  pairingCode: byId<HTMLElement>("pairing-code"),
  pairingMessage: byId<HTMLElement>("pairing-message"),
  pairingFp: byId<HTMLElement>("pairing-fp"),
  pairApprove: byId<HTMLButtonElement>("pair-approve"),
  pairReject: byId<HTMLButtonElement>("pair-reject"),
  pairCancel: byId<HTMLButtonElement>("pair-cancel"),
  toast: byId<HTMLElement>("toast"),
};

type ToastKind = "info" | "error";
type ReadoutState =
  | "disconnected"
  | "connecting"
  | "connected"
  | "controlling"
  | "reconnecting"
  | "error";

const CONN_PRESENTATION: Record<
  ReadoutState,
  { stamp: string; tag: string; lamp: string }
> = {
  disconnected: { stamp: "未连接", tag: "STANDBY", lamp: "OFF" },
  connecting: { stamp: "正在连接", tag: "CONNECTING", lamp: "SYNC" },
  connected: { stamp: "已连接", tag: "LINKED", lamp: "LINK" },
  controlling: { stamp: "正在控制", tag: "CAPTURING", lamp: "LIVE" },
  reconnecting: { stamp: "重新连接中", tag: "RETRY", lamp: "RETRY" },
  error: { stamp: "连接失败", tag: "FAULT", lamp: "ERR" },
};

const PAIR_STEP_LABEL: Record<string, string> = {
  connecting: "CONNECTING",
  awaiting: "VERIFY",
  submitting: "WAITING",
};

let state: AppState | null = null;
let selectedKey: string | null = null;
let lastDeviceSig = "";
let lastLogsKey = "";
let lastCodeKey = "__init__";
let modalOpen = false;
let lastFocus: HTMLElement | null = null;
let confirmForgetKey: string | null = null;
let confirmTimer: number | undefined;
let toastTimer: number | undefined;
let lastStampKey = "";

function makeEl<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  className?: string,
  text?: string,
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (className) {
    node.className = className;
  }
  if (text !== undefined) {
    node.textContent = text;
  }
  return node;
}

function errorText(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  const cleaned = raw.replace(/^Error:\s*/, "").trim();
  return cleaned || "操作失败";
}

async function run(action: () => Promise<unknown>): Promise<boolean> {
  try {
    await action();
    return true;
  } catch (err) {
    showToast(errorText(err), "error");
    return false;
  }
}

function showToast(message: string, kind: ToastKind = "info"): void {
  dom.toast.textContent = message;
  dom.toast.dataset.kind = kind;
  dom.toast.hidden = false;
  if (toastTimer !== undefined) {
    window.clearTimeout(toastTimer);
  }
  toastTimer = window.setTimeout(
    () => {
      dom.toast.hidden = true;
      toastTimer = undefined;
    },
    kind === "error" ? 5200 : 3200,
  );
}

function formatFp(raw: string): string {
  const clean = raw.trim().toLowerCase();
  if (!clean) {
    return "";
  }
  const groups = clean.match(/.{1,4}/g);
  return groups ? groups.join(" ") : clean;
}

function shortFp(raw: string): string {
  const clean = raw.trim().toLowerCase();
  if (!clean) {
    return "";
  }
  return formatFp(clean.slice(0, 12));
}

function formatCount(n: number): string {
  if (!Number.isFinite(n) || n <= 0) {
    return "0";
  }
  return new Intl.NumberFormat("en-US").format(Math.trunc(n));
}

function formatLatency(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) {
    return "--";
  }
  if (ms < 10) {
    return ms.toFixed(1);
  }
  return String(Math.round(ms));
}

function clockTime(t: string): string {
  if (t.length >= 19 && t[10] === " ") {
    return t.slice(11, 19);
  }
  return t;
}

function normalizeConnState(raw: string): ReadoutState {
  switch (raw) {
    case "connecting":
    case "connected":
    case "controlling":
    case "reconnecting":
    case "error":
      return raw;
    default:
      return "disconnected";
  }
}

function activeConnection(s: AppState): boolean {
  return s.connection.state !== "disconnected";
}

function normalizeSelection(s: AppState): void {
  if (
    activeConnection(s) &&
    s.connection.deviceKey &&
    s.devices.some((d) => d.key === s.connection.deviceKey)
  ) {
    selectedKey = s.connection.deviceKey;
    return;
  }
  if (!selectedKey || !s.devices.some((d) => d.key === selectedKey)) {
    selectedKey = s.devices[0]?.key ?? null;
  }
}

function effectiveDevice(s: AppState): DeviceView | null {
  if (!selectedKey) {
    return null;
  }
  return s.devices.find((d) => d.key === selectedKey) ?? null;
}

function connStateLabel(raw: string): string {
  switch (raw) {
    case "controlling":
      return "控制中";
    case "connected":
      return "已连接";
    case "connecting":
      return "连接中";
    case "reconnecting":
      return "重连中";
    case "error":
      return "连接失败";
    default:
      return "未连接";
  }
}

function render(): void {
  if (!state) {
    return;
  }
  const s = state;
  normalizeSelection(s);
  renderHeader(s);
  renderPermissions(s);
  const eff = effectiveDevice(s);
  renderDevices(s, eff);
  renderConsole(s, eff);
  renderLogs(s);
  renderPairing(s);
  dom.footerDataDir.textContent = s.dataDir;
  dom.footerVersion.textContent = `v${s.version}`;
}

function setPermissionChip(
  chip: HTMLElement,
  granted: boolean,
  label: string,
): void {
  chip.classList.toggle("granted", granted);
  chip.classList.toggle("missing", !granted);
  chip.title = `${label}：${granted ? "已授权" : "未授权"}`;
}

function renderHeader(s: AppState): void {
  dom.deviceName.textContent = s.deviceName;
  dom.deviceId.textContent = s.deviceId;
  dom.fpShort.textContent = shortFp(s.fingerprint);
  dom.fpChip.title = `复制完整设备指纹\n${formatFp(s.fingerprint)}`;
  dom.fullFp.textContent = formatFp(s.fingerprint);
  setPermissionChip(dom.chipAccessibility, s.permissions.accessibility, "辅助功能");
  setPermissionChip(dom.chipListen, s.permissions.listenEvents, "输入监控");
}

function updatePermissionStep(
  step: HTMLElement,
  stateEl: HTMLElement,
  button: HTMLButtonElement,
  granted: boolean,
): void {
  const value = granted ? "granted" : "missing";
  step.dataset.state = value;
  stateEl.dataset.state = value;
  stateEl.textContent = granted ? "已授权" : "未授权";
  button.disabled = granted;
  button.textContent = granted ? "已授权" : "去授权";
}

function renderPermissions(s: AppState): void {
  const p = s.permissions;
  dom.permGate.hidden = p.ready && !p.captureError;
  updatePermissionStep(
    dom.stepAccessibility,
    dom.stepAccessibilityState,
    dom.btnAccessibility,
    p.accessibility,
  );
  updatePermissionStep(
    dom.stepListen,
    dom.stepListenState,
    dom.btnListen,
    p.listenEvents,
  );
  dom.permError.hidden = !p.captureError;
  dom.permError.textContent = p.captureError
    ? `捕获启动失败：${p.captureError}`
    : "";
}

function deviceSignature(s: AppState, eff: DeviceView | null): string {
  return JSON.stringify({
    devices: s.devices,
    eff: eff?.key ?? "",
    connKey: s.connection.deviceKey,
    connState: s.connection.state,
    pairing: s.pairing.active,
    confirm: confirmForgetKey,
  });
}

function renderDevices(s: AppState, eff: DeviceView | null): void {
  const sig = deviceSignature(s, eff);
  if (sig === lastDeviceSig) {
    return;
  }
  lastDeviceSig = sig;
  dom.deviceCount.textContent = `${s.devices.length} 台`;
  dom.deviceList.replaceChildren();
  if (s.devices.length === 0) {
    const empty = makeEl("div", "empty-state");
    empty.append(makeEl("div", "empty-title", "尚未发现接收端"));
    empty.append(
      document.createTextNode(
        "确认 Windows 端正在运行并与本机处于同一网段，稍候数秒；也可以在上方手动输入 IP 或 host:port。",
      ),
    );
    dom.deviceList.append(empty);
    return;
  }
  for (const d of s.devices) {
    dom.deviceList.append(buildDeviceRow(s, d, eff?.key ?? null));
  }
}

function focusRow(key: string): void {
  const rows = document.querySelectorAll<HTMLElement>(".device-row");
  for (const row of rows) {
    if (row.dataset.key === key) {
      row.focus();
      return;
    }
  }
}

function focusConfirmButton(key: string): void {
  const buttons = document.querySelectorAll<HTMLButtonElement>(".btn-confirm");
  for (const btn of buttons) {
    const row = btn.closest(".device-row");
    if (row instanceof HTMLElement && row.dataset.key === key) {
      btn.focus();
      return;
    }
  }
}

function clearConfirmTimer(): void {
  if (confirmTimer !== undefined) {
    window.clearTimeout(confirmTimer);
    confirmTimer = undefined;
  }
}

function startConfirmTimer(): void {
  clearConfirmTimer();
  confirmTimer = window.setTimeout(
    () => {
      confirmForgetKey = null;
      confirmTimer = undefined;
      render();
    },
    3200,
  );
}

function buildDeviceRow(
  s: AppState,
  d: DeviceView,
  selected: string | null,
): HTMLElement {
  const row = makeEl("div", "device-row");
  row.setAttribute("role", "listitem");
  row.dataset.key = d.key;
  row.tabIndex = 0;

  const isActive = activeConnection(s) && s.connection.deviceKey === d.key;
  if (isActive) {
    row.classList.add("active");
  }
  if (d.key === selected) {
    row.classList.add("selected");
    row.setAttribute("aria-current", "true");
  }

  const lamp = makeEl("span", "device-lamp");
  lamp.setAttribute("aria-hidden", "true");
  if (d.online) {
    lamp.classList.add("online");
  }
  if (isActive) {
    lamp.classList.add("active");
  }

  const main = makeEl("div", "device-main");
  const title = makeEl("div", "device-title");
  title.append(makeEl("span", "device-name", d.name || "未命名设备"));
  if (d.trusted) {
    title.append(makeEl("span", "tag tag-trusted", "已信任"));
  } else {
    title.append(
      makeEl(
        "span",
        "tag tag-muted",
        d.source === "manual" ? "待配对 · 手动" : "待配对 · 局域网",
      ),
    );
  }
  if (isActive) {
    title.append(
      makeEl("span", "tag tag-accent", connStateLabel(s.connection.state)),
    );
  }

  const meta = makeEl("div", "device-meta");
  const metaLine1 = makeEl("div", "meta-line");
  if (d.endpoint) {
    metaLine1.append(makeEl("code", "endpoint", d.endpoint));
  }
  let availability = "";
  if (d.trusted) {
    availability = d.online ? "在线" : "离线";
  } else if (d.source === "manual") {
    availability = d.online ? "已发现" : "手动地址";
  } else {
    availability = "mDNS 发现";
  }
  if (metaLine1.childElementCount > 0) {
    metaLine1.append(makeEl("span", "dot", "·"));
  }
  metaLine1.append(makeEl("span", "", availability));
  meta.append(metaLine1);

  const metaLine2 = makeEl("div", "meta-line");
  if (d.fingerprint) {
    const fp = makeEl("code", "fp-short", shortFp(d.fingerprint));
    fp.title = formatFp(d.fingerprint);
    metaLine2.append(fp);
  } else if (d.source === "manual") {
    metaLine2.append(makeEl("span", "", "证书指纹配对时验证"));
  }
  if (metaLine2.childElementCount > 0) {
    meta.append(metaLine2);
  }
  main.append(title, meta);

  const actions = makeEl("div", "device-actions");
  const pairingBusy = s.pairing.active;
  const primary = makeEl("button", "btn btn-row");
  primary.type = "button";

  if (isActive) {
    if (s.connection.state === "error") {
      primary.classList.add("btn-outline-accent");
      primary.textContent = "重试";
      primary.addEventListener("click", (ev) => {
        ev.stopPropagation();
        selectedKey = d.key;
        void run(() => Controller.connectDevice(d.key));
      });
    } else {
      primary.classList.add("btn-outline");
      primary.textContent = "断开";
      primary.addEventListener("click", (ev) => {
        ev.stopPropagation();
        void run(() => Controller.disconnect());
      });
    }
  } else if (d.trusted) {
    primary.classList.add("btn-outline-accent");
    primary.textContent = "连接";
    primary.addEventListener("click", (ev) => {
      ev.stopPropagation();
      selectedKey = d.key;
      void run(() => Controller.connectDevice(d.key));
    });
  } else {
    primary.classList.add("btn-outline-accent");
    primary.textContent = pairingBusy ? "配对中" : "配对";
    primary.disabled = pairingBusy || !d.endpoint;
    if (!d.endpoint) {
      primary.title = "设备缺少可用地址，无法配对";
    }
    primary.addEventListener("click", (ev) => {
      ev.stopPropagation();
      selectedKey = d.key;
      void run(() => Controller.pairDevice(d.key));
    });
  }
  actions.append(primary);

  if (confirmForgetKey === d.key) {
    const confirmBtn = makeEl("button", "btn btn-danger btn-row btn-confirm", "确认移除");
    confirmBtn.type = "button";
    confirmBtn.disabled = pairingBusy;
    confirmBtn.addEventListener("click", (ev) => {
      ev.stopPropagation();
      confirmForgetKey = null;
      clearConfirmTimer();
      if (selectedKey === d.key) {
        selectedKey = null;
      }
      render();
      void run(() => Controller.forgetDevice(d.key));
    });
    actions.append(confirmBtn);
  } else {
    const removeBtn = makeEl("button", "link-button", "移除");
    removeBtn.type = "button";
    removeBtn.disabled = pairingBusy;
    removeBtn.title = d.trusted
      ? "从信任列表移除该设备"
      : d.source === "manual"
        ? "移除手动添加的地址"
        : "忽略本次 mDNS 发现";
    removeBtn.addEventListener("click", (ev) => {
      ev.stopPropagation();
      if (d.trusted) {
        confirmForgetKey = d.key;
        startConfirmTimer();
        render();
        focusConfirmButton(d.key);
      } else {
        if (selectedKey === d.key) {
          selectedKey = null;
        }
        void run(() => Controller.forgetDevice(d.key));
      }
    });
    actions.append(removeBtn);
  }

  const selectRow = (): void => {
    if (activeConnection(s) && s.connection.deviceKey !== d.key) {
      return;
    }
    if (selectedKey === d.key) {
      return;
    }
    const hadFocus = document.activeElement === row;
    selectedKey = d.key;
    render();
    if (hadFocus) {
      focusRow(d.key);
    }
  };

  row.addEventListener("click", () => {
    selectRow();
  });
  row.addEventListener("keydown", (ev) => {
    if (ev.target !== row) {
      return;
    }
    if (ev.key === "Enter" || ev.key === " ") {
      ev.preventDefault();
      selectRow();
    }
  });

  row.append(lamp, main, actions);
  return row;
}

function setControlButton(
  label: string,
  variant: string,
  disabled: boolean,
  hint: string,
  live: boolean,
  action: (() => void) | null,
): void {
  const btn = dom.primaryControl;
  btn.textContent = label;
  btn.className = `btn btn-large ${variant}`;
  btn.disabled = disabled;
  btn.onclick = action
    ? (ev) => {
        ev.preventDefault();
        action();
      }
    : null;
  dom.controlHint.textContent = hint;
  dom.controlHint.classList.toggle("hint-live", live);
}

function renderConsole(s: AppState, eff: DeviceView | null): void {
  const conn = s.connection;
  const cs = normalizeConnState(conn.state);
  const pres = CONN_PRESENTATION[cs];
  const active = cs !== "disconnected";

  dom.linkTag.dataset.state = cs;
  dom.linkTag.textContent = pres.tag;
  dom.readout.dataset.state = cs;
  dom.signal.dataset.state = cs;
  dom.signalLabel.textContent = pres.lamp;

  const stampKey = `${cs}:${conn.deviceKey}:${conn.sessionId}`;
  if (stampKey !== lastStampKey) {
    lastStampKey = stampKey;
    dom.stateStamp.textContent = pres.stamp;
    dom.stateStamp.classList.remove("stamp-in");
    void dom.stateStamp.offsetWidth;
    dom.stateStamp.classList.add("stamp-in");
  }

  const activeDevice = active
    ? (s.devices.find((d) => d.key === conn.deviceKey) ?? null)
    : null;

  if (active) {
    dom.readoutDevice.textContent =
      conn.deviceName || activeDevice?.name || "远程设备";
    dom.readoutEndpoint.textContent =
      conn.endpoint || activeDevice?.endpoint || "";
  } else if (eff) {
    dom.readoutDevice.textContent = eff.name || "未命名设备";
    dom.readoutEndpoint.textContent = eff.endpoint || "";
  } else {
    dom.readoutDevice.textContent = "从左侧选择一台接收端";
    dom.readoutEndpoint.textContent = "";
  }

  const errorLine = conn.lastError || s.lastError || "";
  dom.readoutError.hidden = !errorLine;
  dom.readoutError.textContent = errorLine;

  const hasSession =
    Boolean(conn.sessionId) && (cs === "connected" || cs === "controlling");
  dom.metricLatency.textContent = hasSession
    ? formatLatency(conn.latencyMs)
    : "--";
  dom.metricEvents.textContent = formatCount(conn.eventsSent);
  dom.metricDropped.textContent = formatCount(conn.eventsDropped);
  dom.metricSession.textContent = conn.sessionId || "--";

  if (cs === "controlling") {
    setControlButton(
      "停止远程控制",
      "btn-stop",
      false,
      "正在捕获本机键盘、鼠标与触控板，本地指针已锁定并隐藏。按 Ctrl+Option+Esc 可立即释放。",
      true,
      () => {
        void run(() => Controller.stopControl());
      },
    );
  } else if (cs === "connected") {
    const targetName = conn.deviceName || activeDevice?.name || "接收端";
    if (s.permissions.ready) {
      setControlButton(
        "开始远程控制",
        "btn-primary",
        false,
        `已连接 ${targetName}。开始后将锁定本地光标并转发全部键鼠输入，按 Ctrl+Option+Space 或点击停止释放。`,
        false,
        () => {
          void run(() => Controller.startControl());
        },
      );
    } else {
      setControlButton(
        "开始远程控制",
        "btn-primary",
        true,
        "需要先完成上方「辅助功能」与「输入监控」授权，才能捕获输入。",
        false,
        null,
      );
    }
  } else if (cs === "connecting" || cs === "reconnecting") {
    const label = cs === "connecting" ? "正在连接…" : "正在重新连接…";
    const hint =
      cs === "reconnecting" && conn.lastError
        ? "会话中断，正在按退避间隔自动重连；恢复后可继续控制。"
        : "正在建立 TLS 1.3 加密会话，就绪后即可开始远程控制。";
    setControlButton(label, "btn-primary", true, hint, false, null);
  } else if (cs === "error") {
    const targetKey = conn.deviceKey || eff?.key || "";
    if (targetKey) {
      setControlButton(
        "重试连接",
        "btn-primary",
        false,
        "连接未建立。确认接收端在线、地址无误且已配对，然后重试。",
        false,
        () => {
          void run(() => Controller.connectDevice(targetKey));
        },
      );
    } else {
      setControlButton(
        "连接设备",
        "btn-primary",
        true,
        "设备已不在名册中，请重新添加地址。",
        false,
        null,
      );
    }
  } else if (!eff) {
    setControlButton(
      "开始远程控制",
      "btn-primary",
      true,
      "先从左侧名册选择已配对设备，或添加一台接收端地址。",
      false,
      null,
    );
  } else if (eff.trusted) {
    if (!eff.endpoint) {
      setControlButton(
        "设备缺少地址",
        "btn-primary",
        true,
        "该设备没有可用地址，请重新添加地址或等待 mDNS 发现。",
        false,
        null,
      );
    } else {
      setControlButton(
        "连接设备",
        "btn-primary",
        false,
        `与 ${eff.name || "接收端"} 建立加密会话。首次使用前请确认已完成配对。`,
        false,
        () => {
          selectedKey = eff.key;
          void run(() => Controller.connectDevice(eff.key));
        },
      );
    }
  } else {
    const busy = s.pairing.active;
    const canPair = Boolean(eff.endpoint) && !busy;
    const hint = busy
      ? "已有配对流程进行中。"
      : "首次连接需要双方核对 6 位验证码，配对成功后会自动连接。";
    setControlButton(
      busy ? "配对进行中…" : "配对设备",
      "btn-primary",
      !canPair,
      hint,
      false,
      () => {
        selectedKey = eff.key;
        void run(() => Controller.pairDevice(eff.key));
      },
    );
  }
}

function renderLogs(s: AppState): void {
  const logs = s.logs;
  const tail = logs[logs.length - 1];
  const key = `${logs.length}:${tail ? `${tail.time}|${tail.level}|${tail.message}` : ""}`;
  if (key === lastLogsKey) {
    return;
  }
  lastLogsKey = key;
  dom.logCount.textContent = `${logs.length} 行`;
  dom.logLines.replaceChildren();
  if (logs.length === 0) {
    dom.logLines.append(makeEl("div", "log-empty", "暂无日志。连接、配对与权限事件会记录在这里。"));
    return;
  }
  const visible = logs.slice(-160);
  for (const line of visible) {
    const row = makeEl("div", "log-line");
    row.dataset.level = line.level;
    row.append(
      makeEl("span", "log-time", clockTime(line.time)),
      makeEl("span", "log-level", line.level),
      makeEl("span", "log-msg", line.message),
    );
    dom.logLines.append(row);
  }
  dom.logLines.scrollTop = dom.logLines.scrollHeight;
}

function renderCodeDigits(code: string, animate: boolean): void {
  const container = dom.pairingCode;
  container.replaceChildren();
  container.classList.remove("animate");
  for (let i = 0; i < 6; i++) {
    if (i === 3) {
      container.append(makeEl("span", "code-gap"));
    }
    const ch = code[i];
    const box = makeEl("div", `digit${ch ? "" : " empty"}`, ch ?? "·");
    box.style.setProperty("--i", String(i));
    box.setAttribute("aria-hidden", "true");
    container.append(box);
  }
  if (animate) {
    void container.offsetWidth;
    container.classList.add("animate");
  }
  const label = code ? code.split("").join(" ") : "等待验证码";
  container.setAttribute("aria-label", `6 位验证码：${label}`);
}

function renderPairing(s: AppState): void {
  const p = s.pairing;
  if (!p.active) {
    if (modalOpen) {
      closePairingModal();
    }
    return;
  }
  if (!modalOpen) {
    modalOpen = true;
    lastFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    dom.pairingModal.hidden = false;
    dom.pairingTicket.focus();
  }

  {
    dom.pairingStep.textContent = PAIR_STEP_LABEL[p.state] ?? p.state.toUpperCase();
    dom.pairingPeer.textContent = p.deviceName || "接收端";
    dom.pairingEndpoint.textContent = p.endpoint || "";
    dom.pairingFp.textContent = p.fingerprint
      ? formatFp(p.fingerprint)
      : "等待对端证书…";

    const awaiting = p.state === "awaiting";
    const submitting = p.state === "submitting";
    const fallbackMessage = awaiting
      ? "请核对接收端屏幕上显示的同一组数字。"
      : p.state === "connecting"
        ? "正在与接收端建立加密连接并获取验证码…"
        : "等待接收端确认，请让对方管理员批准本次配对…";
    dom.pairingMessage.textContent = p.message || fallbackMessage;

    const code = p.code.replace(/[^0-9]/g, "");
    if (code !== lastCodeKey) {
      lastCodeKey = code;
      renderCodeDigits(code, code.length > 0);
    }

    dom.pairApprove.disabled = !awaiting || code.length === 0;
    dom.pairReject.disabled = !awaiting || code.length === 0;
    dom.pairCancel.disabled = false;
    dom.pairApprove.textContent = submitting ? "等待接收端确认…" : "一致，确认配对";
    dom.pairCancel.textContent =
      p.state === "connecting" ? "取消连接" : "取消本次配对";
  }
}

function closePairingModal(): void {
  modalOpen = false;
  dom.pairingModal.hidden = true;
  lastCodeKey = "__init__";
  const target = lastFocus;
  lastFocus = null;
  if (target && document.contains(target)) {
    target.focus({ preventScroll: true });
  } else {
    dom.primaryControl.focus({ preventScroll: true });
  }
}

function applyPermissionSnapshot(p: PermissionsStatus): void {
  if (!state) {
    return;
  }
  state = {
    ...state,
    permissions: { ...p, captureError: state.permissions.captureError },
  };
  renderHeader(state);
  renderPermissions(state);
}

async function copyFingerprint(): Promise<void> {
  if (!state) {
    return;
  }
  const text = state.fingerprint;
  if (!text) {
    return;
  }
  let copied = false;
  try {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      await navigator.clipboard.writeText(text);
      copied = true;
    }
  } catch {
    copied = false;
  }
  if (!copied) {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    try {
      copied = document.execCommand("copy");
    } catch {
      copied = false;
    }
    ta.remove();
  }
  if (copied) {
    showToast("已复制本机指纹");
  } else {
    showToast("无法写入剪贴板，请手动选择指纹文本复制", "error");
  }
}

function bindStaticEvents(): void {
  dom.fpChip.addEventListener("click", () => {
    void copyFingerprint();
  });
  dom.copyFp.addEventListener("click", () => {
    void copyFingerprint();
  });

  dom.manualForm.addEventListener("submit", (ev) => {
    ev.preventDefault();
    const raw = dom.manualInput.value.trim();
    if (!raw) {
      dom.manualInput.focus();
      return;
    }
    void run(async () => {
      await Controller.addManualDevice(raw);
      dom.manualInput.value = "";
      dom.manualInput.focus();
    });
  });

  dom.btnAccessibility.addEventListener("click", () => {
    void (async () => {
      try {
        await Controller.promptAccessibility();
        await Controller.openPermissionSettings("accessibility");
      } catch (err) {
        showToast(errorText(err), "error");
      }
    })();
  });

  dom.btnListen.addEventListener("click", () => {
    void (async () => {
      try {
        const p = await Controller.requestListenEvents();
        applyPermissionSnapshot(p);
        await Controller.openPermissionSettings("listen");
      } catch (err) {
        showToast(errorText(err), "error");
      }
    })();
  });

  dom.pairApprove.addEventListener("click", () => {
    dom.pairApprove.disabled = true;
    dom.pairReject.disabled = true;
    void run(() => Controller.respondPairing(true)).then((ok) => {
      if (!ok && state) {
        renderPairing(state);
      }
    });
  });

  dom.pairReject.addEventListener("click", () => {
    dom.pairApprove.disabled = true;
    dom.pairReject.disabled = true;
    void run(() => Controller.respondPairing(false)).then((ok) => {
      if (!ok && state) {
        renderPairing(state);
      }
    });
  });

  dom.pairCancel.addEventListener("click", () => {
    void run(() => Controller.cancelPairing());
  });

  dom.pairingModal.addEventListener("keydown", (ev) => {
    if (!modalOpen) {
      return;
    }
    if (ev.key === "Escape") {
      ev.preventDefault();
      void run(() => Controller.cancelPairing());
      return;
    }
    if (ev.key !== "Tab") {
      return;
    }
    const focusables = Array.from(
      dom.pairingModal.querySelectorAll<HTMLElement>(
        ".pairing-ticket button:not([disabled]):not([hidden]), .pairing-ticket [href], .pairing-ticket input:not([disabled])",
      ),
    ).filter((node) => node.offsetParent !== null);
    if (focusables.length === 0) {
      ev.preventDefault();
      dom.pairingTicket.focus();
      return;
    }
    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    if (!first || !last) {
      return;
    }
    const activeEl = document.activeElement;
    if (ev.shiftKey) {
      if (activeEl === first || activeEl === dom.pairingTicket) {
        ev.preventDefault();
        last.focus();
      }
    } else if (activeEl === last || activeEl === dom.pairingTicket) {
      ev.preventDefault();
      first.focus();
    }
  });

  window.addEventListener("focus", () => {
    void Controller.refreshPermissions().catch(() => undefined);
  });
}

async function boot(): Promise<void> {
  bindStaticEvents();
  try {
    state = await Controller.getState();
    render();
  } catch (err) {
    showToast(`无法读取应用状态：${errorText(err)}`, "error");
  }
  events.status.on((next) => {
    state = next;
    render();
  });
  try {
    const p = await Controller.refreshPermissions();
    if (!state) {
      applyPermissionSnapshot(p);
    }
  } catch {
    // The status event and polling keep permissions current.
  }
}

void boot();
