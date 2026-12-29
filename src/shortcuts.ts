// Accelerator formatting and KeyboardEvent capture for the shortcut settings UI.

const NAMED_KEYS: Record<string, string> = {
  " ": "Space",
  spacebar: "Space",
  enter: "Enter",
  tab: "Tab",
  escape: "Escape",
  esc: "Escape",
  backspace: "Backspace",
  delete: "Delete",
  insert: "Insert",
  home: "Home",
  end: "End",
  pageup: "PageUp",
  pagedown: "PageDown",
  arrowup: "Up",
  arrowdown: "Down",
  arrowleft: "Left",
  arrowright: "Right",
  "-": "-",
  "=": "=",
  "+": "=",
  "[": "[",
  "]": "]",
  "\\": "\\",
  ";": ";",
  "'": "'",
  "`": "`",
  ",": ",",
  ".": ".",
  "/": "/",
};

const KEY_LABEL: Record<string, string> = {
  Alt: "Option",
  Escape: "Esc",
};

export function isModifierKey(key: string): boolean {
  return key === "Control" || key === "Shift" || key === "Alt" || key === "Meta";
}

/** Converts a KeyboardEvent into a canonical accelerator ("" if incomplete). */
export function acceleratorFromEvent(ev: KeyboardEvent): string {
  if (isModifierKey(ev.key)) {
    return "";
  }
  const key = normalizeKey(ev.key);
  if (!key) {
    return "";
  }
  const parts: string[] = [];
  if (ev.ctrlKey) parts.push("Ctrl");
  if (ev.shiftKey) parts.push("Shift");
  if (ev.altKey) parts.push("Alt");
  if (ev.metaKey) parts.push("Cmd");
  parts.push(key);
  return parts.join("+");
}

function normalizeKey(raw: string): string | null {
  if (raw.length === 1 && raw >= "a" && raw <= "z") {
    return raw.toUpperCase();
  }
  if (raw.length === 1 && raw >= "A" && raw <= "Z") {
    return raw;
  }
  if (raw.length === 1 && raw >= "0" && raw <= "9") {
    return raw;
  }
  const lower = raw.toLowerCase();
  if (lower in NAMED_KEYS) {
    return NAMED_KEYS[lower]!;
  }
  if (/^f([1-9]|1\d|20)$/.test(lower)) {
    return lower.toUpperCase();
  }
  return null;
}

/** Returns true when the accelerator contains at least one modifier. */
export function hasModifier(accel: string): boolean {
  const parts = accel.split("+");
  return parts.some((p) => p === "Ctrl" || p === "Shift" || p === "Alt" || p === "Cmd");
}

/** Short key cap label for <kbd> chips (e.g. Ctrl, Option, Esc). */
export function keyCapLabel(token: string): string {
  return KEY_LABEL[token] ?? token;
}

/** Compact human-readable label for hints, e.g. Ctrl+Option+Esc. */
export function acceleratorLabel(accel: string): string {
  if (!accel) return "";
  return accel
    .split("+")
    .map((token) => (token === "Cmd" ? "Cmd" : KEY_LABEL[token] ?? token))
    .join("+");
}
