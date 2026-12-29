import {
  Controller,
  events,
  type AppState,
  type DeviceView,
  type PermissionsStatus,
} from "./mygo";
import {
  acceleratorFromEvent,
  acceleratorLabel,
  hasModifier,
  keyCapLabel,
} from "./shortcuts";
import {
  applyDocumentI18n,
  localizeBackend,
  localizeDeviceName,
  t,
  tCount,
  toggleLang,
  type MessageKey,
} from "./i18n";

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
  themeToggle: byId<HTMLButtonElement>("theme-toggle"),
  themeLabel: byId<HTMLElement>("theme-toggle-label"),
  langToggle: byId<HTMLButtonElement>("lang-toggle"),
  langLabel: byId<HTMLElement>("lang-toggle-label"),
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
  shortcutToggleDisplay: byId<HTMLElement>("shortcut-toggle-display"),
  shortcutReleaseDisplay: byId<HTMLElement>("shortcut-release-display"),
  shortcutSettingsOpen: byId<HTMLButtonElement>("shortcut-settings-open"),
  shortcutModal: byId<HTMLElement>("shortcut-modal"),
  shortcutToggleInput: byId<HTMLInputElement>("shortcut-toggle-input"),
  shortcutReleaseInput: byId<HTMLInputElement>("shortcut-release-input"),
  shortcutReleaseClear: byId<HTMLButtonElement>("shortcut-release-clear"),
  shortcutError: byId<HTMLElement>("shortcut-error"),
  shortcutReset: byId<HTMLButtonElement>("shortcut-reset"),
  shortcutCancel: byId<HTMLButtonElement>("shortcut-cancel"),
  shortcutSave: byId<HTMLButtonElement>("shortcut-save"),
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
  | "paused"
  | "reconnecting"
  | "error";

const CONN_PRESENTATION: Record<
  ReadoutState,
  { stampKey: MessageKey; tag: string; lamp: string }
> = {
  disconnected: {
    stampKey: "conn.stamp.disconnected",
    tag: "STANDBY",
    lamp: "OFF",
  },
  connecting: { stampKey: "conn.stamp.connecting", tag: "CONNECTING", lamp: "SYNC" },
  connected: { stampKey: "conn.stamp.connected", tag: "LINKED", lamp: "LINK" },
  controlling: {
    stampKey: "conn.stamp.controlling",
    tag: "CAPTURING",
    lamp: "LIVE",
  },
  paused: { stampKey: "conn.stamp.paused", tag: "PAUSED", lamp: "HOLD" },
  reconnecting: {
    stampKey: "conn.stamp.reconnecting",
    tag: "RETRY",
    lamp: "RETRY",
  },
  error: { stampKey: "conn.stamp.error", tag: "FAULT", lamp: "ERR" },
};

const CONN_STATE_LABEL_KEY: Record<ReadoutState, MessageKey> = {
  disconnected: "conn.label.disconnected",
  connecting: "conn.label.connecting",
  connected: "conn.label.connected",
  controlling: "conn.label.controlling",
  paused: "conn.label.paused",
  reconnecting: "conn.label.reconnecting",
  error: "conn.label.error",
};

const PAIR_STEP_LABEL: Record<string, string> = {
  connecting: "CONNECTING",
  awaiting: "VERIFY",
  submitting: "WAITING",
};

type Theme = "light" | "dark";

const THEME_STORAGE_KEY = "laninput.theme";
const systemDarkQuery = window.matchMedia("(prefers-color-scheme: dark)");

function readStoredTheme(): Theme | null {
  try {
    const raw = window.localStorage.getItem(THEME_STORAGE_KEY);
    return raw === "light" || raw === "dark" ? raw : null;
  } catch {
    return null;
  }
}

let storedTheme: Theme | null = readStoredTheme();

function systemTheme(): Theme {
  return systemDarkQuery.matches ? "dark" : "light";
}

function currentTheme(): Theme {
  return storedTheme ?? systemTheme();
}

function applyTheme(theme: Theme): void {
  document.documentElement.dataset.theme = theme;
  const nextKey = theme === "dark" ? "theme.switchToLight" : "theme.switchToDark";
  dom.themeLabel.textContent = t(
    theme === "dark" ? "theme.label.dark" : "theme.label.light",
  );
  dom.themeToggle.title = t(nextKey);
  dom.themeToggle.setAttribute("aria-label", t(nextKey));
}

function toggleTheme(): void {
  const next: Theme = currentTheme() === "dark" ? "light" : "dark";
  storedTheme = next;
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, next);
  } catch {
    // Storage may be unavailable; keep the choice for this session.
  }
  applyTheme(next);
}

function initTheme(): void {
  applyTheme(currentTheme());
  systemDarkQuery.addEventListener("change", () => {
    if (!storedTheme) {
      applyTheme(systemTheme());
    }
  });
}

function applyLanguage(): void {
  applyDocumentI18n();
  applyTheme(currentTheme());
  dom.langLabel.textContent = t("lang.toggleLabel");
  dom.langToggle.title = t("lang.toggleTitle");
  dom.langToggle.setAttribute("aria-label", t("lang.toggleTitle"));
  // Drop cached render signatures so every dynamic string is rebuilt.
  lastDeviceSig = "";
  lastLogsKey = "";
  lastStampKey = "";
  lastCodeKey = "__init__";
  lastShortcutBarKey = "";
  if (shortcutModalOpen) {
    syncShortcutInputs();
    updateShortcutError("");
  }
  if (toastTimer !== undefined) {
    window.clearTimeout(toastTimer);
    toastTimer = undefined;
  }
  dom.toast.hidden = true;
  dom.toast.textContent = "";
  if (state) {
    render();
  }
}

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
let lastShortcutBarKey = "";
let shortcutModalOpen = false;
let shortcutLastFocus: HTMLElement | null = null;
let editingToggle = "";
let editingRelease = "";
let shortcutSaving = false;

const DEFAULT_SHORTCUT_TOGGLE = "Ctrl+Alt+Space";
const DEFAULT_SHORTCUT_RELEASE = "Ctrl+Alt+Escape";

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
  return localizeBackend(cleaned) || t("error.generic");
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

// The receiver can pause input at any time; present that as its own readout
// state even before the capture stop has finished unwinding.
function effectiveConnState(s: AppState): ReadoutState {
  const cs = normalizeConnState(s.connection.state);
  if (
    s.connection.receiverPaused &&
    (cs === "connected" || cs === "controlling")
  ) {
    return "paused";
  }
  return cs;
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

function connStateLabel(cs: ReadoutState): string {
  return t(CONN_STATE_LABEL_KEY[cs]);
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
  renderShortcutBar(s);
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
  chip.title = t("perm.chipTitle", {
    label,
    status: t(granted ? "perm.granted" : "perm.ungranted"),
  });
}

function renderHeader(s: AppState): void {
  dom.deviceName.textContent = s.deviceName;
  dom.deviceId.textContent = s.deviceId;
  dom.fpShort.textContent = shortFp(s.fingerprint);
  dom.fpChip.title = t("header.fpCopyTitle", { fp: formatFp(s.fingerprint) });
  dom.fullFp.textContent = formatFp(s.fingerprint);
  setPermissionChip(
    dom.chipAccessibility,
    s.permissions.accessibility,
    t("perm.accessibility"),
  );
  setPermissionChip(dom.chipListen, s.permissions.listenEvents, t("perm.listen"));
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
  stateEl.textContent = t(granted ? "perm.granted" : "perm.ungranted");
  button.disabled = granted;
  button.textContent = t(granted ? "perm.granted" : "perm.grant");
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
    ? t("perm.captureFailed", { error: localizeBackend(p.captureError) })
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
  dom.deviceCount.textContent = tCount(
    "devices.count.one",
    "devices.count.other",
    s.devices.length,
  );
  dom.deviceList.replaceChildren();
  if (s.devices.length === 0) {
    const empty = makeEl("div", "empty-state");
    empty.append(makeEl("div", "empty-title", t("empty.title")));
    empty.append(document.createTextNode(t("empty.desc")));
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
  title.append(
    makeEl(
      "span",
      "device-name",
      localizeDeviceName(d.name) || t("device.unnamed"),
    ),
  );
  if (d.trusted) {
    title.append(makeEl("span", "tag tag-trusted", t("device.tagTrusted")));
  } else {
    title.append(
      makeEl(
        "span",
        "tag tag-muted",
        t(
          d.source === "manual"
            ? "device.tagPendingManual"
            : "device.tagPendingLan",
        ),
      ),
    );
  }
  if (isActive) {
    title.append(
      makeEl("span", "tag tag-accent", connStateLabel(effectiveConnState(s))),
    );
  }

  const meta = makeEl("div", "device-meta");
  const metaLine1 = makeEl("div", "meta-line");
  if (d.endpoint) {
    metaLine1.append(makeEl("code", "endpoint", d.endpoint));
  }
  let availability = "";
  if (d.trusted) {
    availability = t(d.online ? "device.online" : "device.offline");
  } else if (d.source === "manual") {
    availability = t(d.online ? "device.discovered" : "device.manualAddress");
  } else {
    availability = t("device.mdns");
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
    metaLine2.append(makeEl("span", "", t("device.fpPending")));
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
      primary.textContent = t("device.retry");
      primary.addEventListener("click", (ev) => {
        ev.stopPropagation();
        selectedKey = d.key;
        void run(() => Controller.connectDevice(d.key));
      });
    } else {
      primary.classList.add("btn-outline");
      primary.textContent = t("device.disconnect");
      primary.addEventListener("click", (ev) => {
        ev.stopPropagation();
        void run(() => Controller.disconnect());
      });
    }
  } else if (d.trusted) {
    primary.classList.add("btn-outline-accent");
    primary.textContent = t("device.connect");
    primary.addEventListener("click", (ev) => {
      ev.stopPropagation();
      selectedKey = d.key;
      void run(() => Controller.connectDevice(d.key));
    });
  } else {
    primary.classList.add("btn-outline-accent");
    primary.textContent = t(pairingBusy ? "device.pairing" : "device.pair");
    primary.disabled = pairingBusy || !d.endpoint;
    if (!d.endpoint) {
      primary.title = t("device.noEndpointPair");
    }
    primary.addEventListener("click", (ev) => {
      ev.stopPropagation();
      selectedKey = d.key;
      void run(() => Controller.pairDevice(d.key));
    });
  }
  actions.append(primary);

  if (confirmForgetKey === d.key) {
    const confirmBtn = makeEl(
      "button",
      "btn btn-danger btn-row btn-confirm",
      t("device.confirmRemove"),
    );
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
    const removeBtn = makeEl("button", "link-button", t("device.remove"));
    removeBtn.type = "button";
    removeBtn.disabled = pairingBusy;
    removeBtn.title = d.trusted
      ? t("device.removeTrustedTitle")
      : d.source === "manual"
        ? t("device.removeManualTitle")
        : t("device.removeMdnsTitle");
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
  const cs = effectiveConnState(s);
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
    dom.stateStamp.textContent = t(pres.stampKey);
    dom.stateStamp.classList.remove("stamp-in");
    void dom.stateStamp.offsetWidth;
    dom.stateStamp.classList.add("stamp-in");
  }

  const activeDevice = active
    ? (s.devices.find((d) => d.key === conn.deviceKey) ?? null)
    : null;

  if (active) {
    dom.readoutDevice.textContent =
      localizeDeviceName(conn.deviceName) ||
      localizeDeviceName(activeDevice?.name ?? "") ||
      t("device.remote");
    dom.readoutEndpoint.textContent =
      conn.endpoint || activeDevice?.endpoint || "";
  } else if (eff) {
    dom.readoutDevice.textContent =
      localizeDeviceName(eff.name) || t("device.unnamed");
    dom.readoutEndpoint.textContent = eff.endpoint || "";
  } else {
    dom.readoutDevice.textContent = t("console.selectDevice");
    dom.readoutEndpoint.textContent = "";
  }

  const errorLine = localizeBackend(conn.lastError || s.lastError || "");
  dom.readoutError.hidden = !errorLine;
  dom.readoutError.textContent = errorLine;

  const hasSession =
    Boolean(conn.sessionId) &&
    (cs === "connected" || cs === "controlling" || cs === "paused");
  dom.metricLatency.textContent = hasSession
    ? formatLatency(conn.latencyMs)
    : "--";
  dom.metricEvents.textContent = formatCount(conn.eventsSent);
  dom.metricDropped.textContent = formatCount(conn.eventsDropped);
  dom.metricSession.textContent = conn.sessionId || "--";

  const toggleLabel = acceleratorLabel(s.shortcuts.toggle) || s.shortcuts.toggle;
  const releaseLabel = s.shortcuts.release
    ? acceleratorLabel(s.shortcuts.release) || s.shortcuts.release
    : toggleLabel;

  if (cs === "controlling") {
    setControlButton(
      t("control.stop"),
      "btn-stop",
      false,
      t("control.hint.capturing", { release: releaseLabel }),
      true,
      () => {
        void run(() => Controller.stopControl());
      },
    );
  } else if (cs === "paused") {
    // The receiver paused local input: injection is stopped and the button
    // stays disabled until the Windows side resumes input locally.
    setControlButton(
      t("control.resumePaused"),
      "btn-primary",
      true,
      t("control.hint.receiverPaused"),
      false,
      null,
    );
  } else if (cs === "connected" && conn.resumeRequired) {
    // The receiver resumed; the user must explicitly confirm before injection
    // restarts.
    if (s.permissions.ready) {
      setControlButton(
        t("control.continue"),
        "btn-primary",
        false,
        t("control.hint.resumeReady"),
        false,
        () => {
          void run(() => Controller.startControl());
        },
      );
    } else {
      setControlButton(
        t("control.continue"),
        "btn-primary",
        true,
        t("control.hint.needPermissions"),
        false,
        null,
      );
    }
  } else if (cs === "connected") {
    const targetName =
      localizeDeviceName(conn.deviceName) ||
      localizeDeviceName(activeDevice?.name ?? "") ||
      t("device.receiver");
    if (s.permissions.ready) {
      setControlButton(
        t("control.start"),
        "btn-primary",
        false,
        t("control.hint.connectedReady", { target: targetName, toggle: toggleLabel }),
        false,
        () => {
          void run(() => Controller.startControl());
        },
      );
    } else {
      setControlButton(
        t("control.start"),
        "btn-primary",
        true,
        t("control.hint.needPermissions"),
        false,
        null,
      );
    }
  } else if (cs === "connecting" || cs === "reconnecting") {
    const label = t(
      cs === "connecting" ? "control.connecting" : "control.reconnecting",
    );
    const hint =
      cs === "reconnecting" && conn.lastError
        ? t("control.hint.reconnecting")
        : t("control.hint.tls");
    setControlButton(label, "btn-primary", true, hint, false, null);
  } else if (cs === "error") {
    const targetKey = conn.deviceKey || eff?.key || "";
    if (targetKey) {
      setControlButton(
        t("control.retryConnect"),
        "btn-primary",
        false,
        t("control.hint.connectFailed"),
        false,
        () => {
          void run(() => Controller.connectDevice(targetKey));
        },
      );
    } else {
      setControlButton(
        t("control.connectDevice"),
        "btn-primary",
        true,
        t("control.hint.deviceGone"),
        false,
        null,
      );
    }
  } else if (!eff) {
    setControlButton(
      t("control.start"),
      "btn-primary",
      true,
      t("control.hint.noSelection"),
      false,
      null,
    );
  } else if (eff.trusted) {
    if (!eff.endpoint) {
      setControlButton(
        t("control.missingEndpoint"),
        "btn-primary",
        true,
        t("control.hint.missingEndpoint"),
        false,
        null,
      );
    } else {
      const targetName = localizeDeviceName(eff.name) || t("device.receiver");
      setControlButton(
        t("control.connectDevice"),
        "btn-primary",
        false,
        t("control.connectHint", { target: targetName }),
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
      ? t("control.hint.pairingBusy")
      : t("control.hint.pairingIntro");
    setControlButton(
      t(busy ? "control.pairingInProgress" : "control.pairDevice"),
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

function renderKbdSpan(
  container: HTMLElement,
  accel: string,
  labelKey: MessageKey,
  emptyKey?: MessageKey,
): void {
  container.replaceChildren();
  if (!accel && emptyKey) {
    container.append(makeEl("span", "shortcut-disabled", t(emptyKey)));
    return;
  }
  for (const token of accel.split("+")) {
    if (!token) continue;
    container.append(makeEl("kbd", undefined, keyCapLabel(token)));
  }
  container.append(makeEl("span", undefined, t(labelKey)));
}

function renderShortcutBar(s: AppState): void {
  const sig = `${s.shortcuts.toggle}|${s.shortcuts.release}`;
  if (sig === lastShortcutBarKey) return;
  lastShortcutBarKey = sig;
  renderKbdSpan(dom.shortcutToggleDisplay, s.shortcuts.toggle, "shortcut.toggle");
  renderKbdSpan(
    dom.shortcutReleaseDisplay,
    s.shortcuts.release,
    "shortcut.release",
    "shortcut.disabled",
  );
}

function syncShortcutInputs(): void {
  dom.shortcutToggleInput.value = editingToggle;
  dom.shortcutReleaseInput.value = editingRelease;
  dom.shortcutReleaseInput.placeholder = t("shortcut.disabled");
  dom.shortcutSave.disabled = shortcutSaving;
}

function updateShortcutError(message: string): void {
  dom.shortcutError.hidden = !message;
  dom.shortcutError.textContent = message;
}

function captureInto(target: "toggle" | "release", ev: KeyboardEvent): void {
  ev.preventDefault();
  ev.stopPropagation();
  if (ev.key === "Escape" && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
    closeShortcutModal();
    return;
  }
  if (
    target === "release" &&
    (ev.key === "Backspace" || ev.key === "Delete") &&
    !ev.ctrlKey &&
    !ev.metaKey &&
    !ev.altKey
  ) {
    editingRelease = "";
    syncShortcutInputs();
    updateShortcutError("");
    return;
  }
  const accel = acceleratorFromEvent(ev);
  if (!accel) return;
  if (target === "toggle") {
    editingToggle = accel;
  } else {
    editingRelease = accel;
  }
  syncShortcutInputs();
  updateShortcutError("");
}

function openShortcutModal(): void {
  if (shortcutModalOpen || !state) return;
  shortcutModalOpen = true;
  shortcutLastFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  editingToggle = state.shortcuts.toggle;
  editingRelease = state.shortcuts.release;
  syncShortcutInputs();
  updateShortcutError("");
  dom.shortcutModal.hidden = false;
  dom.shortcutToggleInput.focus();
}

function closeShortcutModal(): void {
  shortcutModalOpen = false;
  dom.shortcutModal.hidden = true;
  const target = shortcutLastFocus;
  shortcutLastFocus = null;
  if (target && document.contains(target)) {
    target.focus({ preventScroll: true });
  } else {
    dom.shortcutSettingsOpen.focus({ preventScroll: true });
  }
}

function validateEditingShortcuts(): string | null {
  if (!editingToggle) return t("shortcut.errEmptyToggle");
  if (!hasModifier(editingToggle)) return t("shortcut.errModifier");
  if (editingRelease) {
    if (!hasModifier(editingRelease)) return t("shortcut.errModifier");
    if (editingRelease === editingToggle) return t("shortcut.errConflict");
  }
  return null;
}

async function saveShortcuts(): Promise<void> {
  if (shortcutSaving) return;
  const err = validateEditingShortcuts();
  if (err) {
    updateShortcutError(err);
    return;
  }
  shortcutSaving = true;
  syncShortcutInputs();
  updateShortcutError("");
  let failureMessage = "";
  try {
    await Controller.updateShortcuts(editingToggle, editingRelease);
    if (state) {
      state = {
        ...state,
        shortcuts: { toggle: editingToggle, release: editingRelease },
      };
    }
  } catch (err) {
    failureMessage = errorText(err);
  }
  shortcutSaving = false;
  if (!failureMessage) {
    closeShortcutModal();
    showToast(t("shortcut.saved"));
    if (state) {
      renderShortcutBar(state);
      renderConsole(state, effectiveDevice(state));
    }
  } else {
    syncShortcutInputs();
    updateShortcutError(failureMessage);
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
  dom.logCount.textContent = tCount(
    "log.count.one",
    "log.count.other",
    logs.length,
  );
  dom.logLines.replaceChildren();
  if (logs.length === 0) {
    dom.logLines.append(makeEl("div", "log-empty", t("log.empty")));
    return;
  }
  const visible = logs.slice(-160);
  for (const line of visible) {
    const row = makeEl("div", "log-line");
    row.dataset.level = line.level;
    row.append(
      makeEl("span", "log-time", clockTime(line.time)),
      makeEl("span", "log-level", line.level),
      makeEl("span", "log-msg", localizeBackend(line.message)),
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
  const label = code ? code.split("").join(" ") : t("pair.codeWaiting");
  container.setAttribute("aria-label", t("pair.codeAria", { code: label }));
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
    dom.pairingPeer.textContent =
      localizeDeviceName(p.deviceName) || t("device.receiver");
    dom.pairingEndpoint.textContent = p.endpoint || "";
    dom.pairingFp.textContent = p.fingerprint
      ? formatFp(p.fingerprint)
      : t("pair.waitingCert");

    const awaiting = p.state === "awaiting";
    const submitting = p.state === "submitting";
    const fallbackMessage = awaiting
      ? t("pair.msg.awaiting")
      : p.state === "connecting"
        ? t("pair.msg.connecting")
        : t("pair.msg.submitting");
    dom.pairingMessage.textContent = p.message
      ? localizeBackend(p.message)
      : fallbackMessage;

    const code = p.code.replace(/[^0-9]/g, "");
    if (code !== lastCodeKey) {
      lastCodeKey = code;
      renderCodeDigits(code, code.length > 0);
    }

    dom.pairApprove.disabled = !awaiting || code.length === 0;
    dom.pairReject.disabled = !awaiting || code.length === 0;
    dom.pairCancel.disabled = false;
    dom.pairApprove.textContent = t(
      submitting ? "pair.approveSubmitting" : "pair.approve",
    );
    dom.pairCancel.textContent = t(
      p.state === "connecting" ? "pair.cancelConnect" : "pair.cancel",
    );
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
    showToast(t("toast.fpCopied"));
  } else {
    showToast(t("toast.fpCopyFailed"), "error");
  }
}

function bindStaticEvents(): void {
  dom.themeToggle.addEventListener("click", toggleTheme);
  dom.langToggle.addEventListener("click", () => {
    toggleLang();
    applyLanguage();
  });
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

  dom.shortcutSettingsOpen.addEventListener("click", openShortcutModal);
  dom.shortcutToggleInput.addEventListener("keydown", (ev) => {
    captureInto("toggle", ev);
  });
  dom.shortcutReleaseInput.addEventListener("keydown", (ev) => {
    captureInto("release", ev);
  });
  dom.shortcutReleaseClear.addEventListener("click", () => {
    editingRelease = "";
    syncShortcutInputs();
    updateShortcutError("");
  });
  dom.shortcutReset.addEventListener("click", () => {
    editingToggle = DEFAULT_SHORTCUT_TOGGLE;
    editingRelease = DEFAULT_SHORTCUT_RELEASE;
    syncShortcutInputs();
    updateShortcutError("");
  });
  dom.shortcutCancel.addEventListener("click", closeShortcutModal);
  dom.shortcutSave.addEventListener("click", () => {
    void saveShortcuts();
  });
  dom.shortcutModal.addEventListener("click", (ev) => {
    if (ev.target === dom.shortcutModal) closeShortcutModal();
  });
  dom.shortcutModal.addEventListener("keydown", (ev) => {
    if (!shortcutModalOpen) return;
    if (ev.key === "Tab") {
      const focusables = Array.from(
        dom.shortcutModal.querySelectorAll<HTMLElement>(
          "button:not([disabled]), input:not([disabled])",
        ),
      );
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      if (!first || !last) return;
      if (ev.shiftKey && document.activeElement === first) {
        ev.preventDefault();
        last.focus();
      } else if (!ev.shiftKey && document.activeElement === last) {
        ev.preventDefault();
        first.focus();
      }
    }
  });

  window.addEventListener("focus", () => {
    void Controller.refreshPermissions().catch(() => undefined);
  });
}

async function boot(): Promise<void> {
  initTheme();
  applyLanguage();
  bindStaticEvents();
  try {
    state = await Controller.getState();
    render();
  } catch (err) {
    showToast(t("toast.readState", { error: errorText(err) }), "error");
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
