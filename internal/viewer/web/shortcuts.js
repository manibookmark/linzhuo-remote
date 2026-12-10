import { hasOwn } from "./compat.js";
import { metaKeyLabel, viewerPlatform } from "./keymap.js";

const LEGACY_SWITCH_STORAGE_KEY = "linzhuo.switchShortcuts.v1";
const STORAGE_KEY = "linzhuo.shortcuts.v2";

export const SHORTCUT_SLOTS = Object.freeze(["fullscreen", "release", "mic", "sas", "prev", "next"]);

export const SHORTCUT_LABELS = Object.freeze({
  fullscreen: "全屏 / 退出全屏",
  release: "释放远程键鼠",
  mic: "开关远程麦克风",
  sas: "发送 Ctrl+Alt+Del",
  prev: "切换到上一个设备",
  next: "切换到下一个设备",
});

export const DEFAULT_SWITCH_SHORTCUTS = Object.freeze({
  prev: Object.freeze({ code: "ArrowLeft", ctrl: true, alt: true, shift: false, meta: false }),
  next: Object.freeze({ code: "ArrowRight", ctrl: true, alt: true, shift: false, meta: false }),
});

export function defaultSwitchShortcuts(os = viewerPlatform()) {
  if (os === "darwin") {
    return {
      prev: { code: "ArrowLeft", ctrl: true, alt: false, shift: false, meta: true },
      next: { code: "ArrowRight", ctrl: true, alt: false, shift: false, meta: true },
    };
  }
  if (os === "linux") {
    return {
      prev: { code: "BracketLeft", ctrl: true, alt: true, shift: false, meta: false },
      next: { code: "BracketRight", ctrl: true, alt: true, shift: false, meta: false },
    };
  }
  return {
    prev: cloneSpec(DEFAULT_SWITCH_SHORTCUTS.prev),
    next: cloneSpec(DEFAULT_SWITCH_SHORTCUTS.next),
  };
}

export function defaultShortcuts(os = viewerPlatform()) {
  const sw = defaultSwitchShortcuts(os);
  if (os === "darwin") {
    return {
      fullscreen: { code: "KeyF", ctrl: true, alt: false, shift: false, meta: true },
      release: { code: "Escape", ctrl: true, alt: false, shift: false, meta: true },
      mic: { code: "KeyM", ctrl: true, alt: true, shift: false, meta: false },
      sas: { code: "Backspace", ctrl: true, alt: true, shift: false, meta: false },
      prev: sw.prev,
      next: sw.next,
    };
  }
  return {
    fullscreen: { code: "F11", ctrl: false, alt: false, shift: false, meta: false },
    release: { code: "F8", ctrl: false, alt: false, shift: false, meta: false },
    mic: { code: "KeyM", ctrl: true, alt: true, shift: false, meta: false },
    sas: { code: "End", ctrl: true, alt: true, shift: false, meta: false },
    prev: sw.prev,
    next: sw.next,
  };
}

export function platformShortcuts(os = viewerPlatform(), current = loadShortcuts(os)) {
  const effectiveOS = os || "windows";
  const fullscreen = formatShortcut(current.fullscreen, effectiveOS);
  const release = formatShortcut(current.release, effectiveOS);
  const mic = formatShortcut(current.mic, effectiveOS);
  const sas = formatShortcut(current.sas, effectiveOS);
  const defaults = defaultShortcuts(effectiveOS);
  const fullIsDefault = sameShortcut(current.fullscreen, defaults.fullscreen);
  const fullscreenTitle = effectiveOS === "linux" && fullIsDefault
    ? `按 ${fullscreen}（或 Ctrl+Alt+F）或点击切换全屏`
    : `按 ${fullscreen} 或点击切换全屏`;
  return {
    os: effectiveOS,
    fullscreen,
    fullscreenTitle,
    release,
    mic,
    sas,
    sasTitle: `向 Windows 发送 Ctrl+Alt+Del（${sas}）`,
  };
}

export function isFullscreenToggleEvent(event, code, os = viewerPlatform(), current = loadShortcuts(os)) {
  if (!event || !code) {
    return false;
  }
  if (matchesShortcutCode(event, code, current.fullscreen)) {
    return true;
  }
  // Keep secondary convenience fallbacks ONLY when the user has not customized
  // fullscreen away from the OS default (so rebinding frees the old key).
  const defaults = defaultShortcuts(os);
  if (!sameShortcut(current.fullscreen, defaults.fullscreen)) {
    return false;
  }
  if (os === "darwin" && code === "F11" && !event.ctrlKey && !event.altKey && !event.shiftKey && !event.metaKey) {
    return true;
  }
  if (os === "linux" && code === "KeyF" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey) {
    return true;
  }
  return false;
}

export function isReleaseInputEvent(event, code, os = viewerPlatform(), current = loadShortcuts(os)) {
  if (!event || !code) {
    return false;
  }
  if (matchesShortcutCode(event, code, current.release)) {
    return true;
  }
  const defaults = defaultShortcuts(os);
  if (!sameShortcut(current.release, defaults.release)) {
    return false;
  }
  if (os === "darwin" && code === "F8" && !event.ctrlKey && !event.altKey && !event.shiftKey && !event.metaKey) {
    return true;
  }
  if (os === "linux" && code === "KeyG" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey) {
    return true;
  }
  return false;
}

export function isMicToggleEvent(event, code, os = viewerPlatform(), current = loadShortcuts(os)) {
  return Boolean(event && code && matchesShortcutCode(event, code, current.mic));
}

export function isSendSasEvent(event, code, os = viewerPlatform(), current = loadShortcuts(os)) {
  if (!event || !code) {
    return false;
  }
  if (matchesShortcutCode(event, code, current.sas)) {
    return true;
  }
  const defaults = defaultShortcuts(os);
  if (os === "darwin" && sameShortcut(current.sas, defaults.sas)
      && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey
      && (code === "Delete" || code === "End")) {
    return true;
  }
  return false;
}

const MODIFIER_CODES = new Set([
  "ControlLeft", "ControlRight",
  "AltLeft", "AltRight",
  "ShiftLeft", "ShiftRight",
  "MetaLeft", "MetaRight",
]);

const KEY_LABELS = {
  ArrowLeft: "←",
  ArrowRight: "→",
  ArrowUp: "↑",
  ArrowDown: "↓",
  BracketLeft: "[",
  BracketRight: "]",
  Backquote: "`",
  Minus: "-",
  Equal: "=",
  Comma: ",",
  Period: ".",
  Slash: "/",
  Backslash: "\\",
  Semicolon: ";",
  Quote: "'",
  PageUp: "PgUp",
  PageDown: "PgDn",
  Space: "Space",
  Tab: "Tab",
  Home: "Home",
  End: "End",
  Escape: "Esc",
  Delete: "Del",
  Insert: "Ins",
  Enter: "Enter",
};

const CODE_TO_VK = {
  Backspace: 0x08,
  Tab: 0x09,
  Enter: 0x0D,
  Escape: 0x1B,
  Space: 0x20,
  PageUp: 0x21,
  PageDown: 0x22,
  End: 0x23,
  Home: 0x24,
  ArrowLeft: 0x25,
  ArrowUp: 0x26,
  ArrowRight: 0x27,
  ArrowDown: 0x28,
  Insert: 0x2D,
  Delete: 0x2E,
  Semicolon: 0xBA,
  Equal: 0xBB,
  Comma: 0xBC,
  Minus: 0xBD,
  Period: 0xBE,
  Slash: 0xBF,
  Backquote: 0xC0,
  BracketLeft: 0xDB,
  Backslash: 0xDC,
  BracketRight: 0xDD,
  Quote: 0xDE,
};

const listeners = new Set();
let recording = false;

function cloneSpec(spec) {
  return {
    code: String(spec.code || ""),
    ctrl: Boolean(spec.ctrl),
    alt: Boolean(spec.alt),
    shift: Boolean(spec.shift),
    meta: Boolean(spec.meta),
  };
}

function validSpec(spec) {
  if (!spec || typeof spec.code !== "string" || !spec.code || MODIFIER_CODES.has(spec.code)) {
    return false;
  }
  const hasModifier = Boolean(spec.ctrl || spec.alt || spec.meta);
  if (spec.code === "Escape" && !hasModifier) {
    return false;
  }
  const isFunctionKey = /^F([1-9]|1[0-2])$/.test(spec.code);
  return isFunctionKey || hasModifier;
}

export function codeToVK(code) {
  if (hasOwn(CODE_TO_VK, code)) {
    return CODE_TO_VK[code];
  }
  if (/^Key[A-Z]$/.test(code)) {
    return code.charCodeAt(3);
  }
  if (/^Digit[0-9]$/.test(code)) {
    return code.charCodeAt(5);
  }
  const fnMatch = /^F([1-9]|1[0-2])$/.exec(code);
  if (fnMatch) {
    return 0x6F + Number(fnMatch[1]);
  }
  const numMatch = /^Numpad([0-9])$/.exec(code);
  if (numMatch) {
    return 0x60 + Number(numMatch[1]);
  }
  return 0;
}

export function loadShortcuts(os = viewerPlatform()) {
  const fallback = defaultShortcuts(os);
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      const result = {};
      for (const slot of SHORTCUT_SLOTS) {
        result[slot] = validSpec(parsed?.[slot]) ? cloneSpec(parsed[slot]) : fallback[slot];
      }
      return result;
    }
    // Migrate previously saved custom prev/next switch shortcuts if present.
    const legacyRaw = localStorage.getItem(LEGACY_SWITCH_STORAGE_KEY);
    if (legacyRaw) {
      const legacy = JSON.parse(legacyRaw);
      if (validSpec(legacy?.prev)) {
        fallback.prev = cloneSpec(legacy.prev);
      }
      if (validSpec(legacy?.next)) {
        fallback.next = cloneSpec(legacy.next);
      }
    }
  } catch {
    // Ignore storage errors.
  }
  return fallback;
}

export function saveShortcuts(shortcuts, os = viewerPlatform()) {
  const fallback = defaultShortcuts(os);
  const normalized = {};
  for (const slot of SHORTCUT_SLOTS) {
    normalized[slot] = validSpec(shortcuts?.[slot]) ? cloneSpec(shortcuts[slot]) : fallback[slot];
  }
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(normalized));
  } catch {
    // Ignore unavailable storage.
  }
  syncNativeSwitchShortcuts(normalized);
  for (const listener of listeners) {
    listener(normalized);
  }
  return normalized;
}

export function resetShortcuts(os = viewerPlatform()) {
  try {
    localStorage.removeItem(STORAGE_KEY);
    localStorage.removeItem(LEGACY_SWITCH_STORAGE_KEY);
  } catch {
    // Ignore unavailable storage.
  }
  const defaults = defaultShortcuts(os);
  syncNativeSwitchShortcuts(defaults);
  for (const listener of listeners) {
    listener(defaults);
  }
  return defaults;
}

export function onShortcutsChange(listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function loadSwitchShortcuts(os = viewerPlatform()) {
  const all = loadShortcuts(os);
  return { prev: all.prev, next: all.next };
}

export function saveSwitchShortcuts(shortcuts, os = viewerPlatform()) {
  const current = loadShortcuts(os);
  const saved = saveShortcuts({ ...current, prev: shortcuts?.prev, next: shortcuts?.next }, os);
  return { prev: saved.prev, next: saved.next };
}

export function resetSwitchShortcuts(os = viewerPlatform()) {
  const reset = resetShortcuts(os);
  return { prev: reset.prev, next: reset.next };
}

export const onSwitchShortcutsChange = onShortcutsChange;

export function setShortcutRecording(active) {
  recording = Boolean(active);
}

export function isShortcutRecording() {
  return recording;
}

export function sameShortcut(a, b) {
  return Boolean(
    a && b && a.code === b.code
    && Boolean(a.ctrl) === Boolean(b.ctrl)
    && Boolean(a.alt) === Boolean(b.alt)
    && Boolean(a.shift) === Boolean(b.shift)
    && Boolean(a.meta) === Boolean(b.meta)
  );
}

function matchesShortcutCode(event, code, spec) {
  if (!event || !spec || code !== spec.code) {
    return false;
  }
  return Boolean(event.ctrlKey) === Boolean(spec.ctrl)
    && Boolean(event.altKey) === Boolean(spec.alt)
    && Boolean(event.shiftKey) === Boolean(spec.shift)
    && Boolean(event.metaKey) === Boolean(spec.meta);
}

export function matchesShortcut(event, spec) {
  return Boolean(event && matchesShortcutCode(event, event.code, spec));
}

export function shortcutFromEvent(event, slot = "") {
  const { code } = event;
  if (!code || MODIFIER_CODES.has(code)) {
    return { ignore: true };
  }
  const os = viewerPlatform();
  const spec = {
    code,
    ctrl: Boolean(event.ctrlKey),
    alt: Boolean(event.altKey),
    shift: Boolean(event.shiftKey),
    meta: Boolean(event.metaKey),
  };
  if (code === "Escape" && !spec.ctrl && !spec.alt && !spec.meta) {
    return { error: "单独按 Esc 为保留键（可配合 Ctrl / Cmd 组合使用）" };
  }
  if (!validSpec(spec)) {
    return {
      error: `请配合 Ctrl、${os === "darwin" ? "Option" : "Alt"} 或 ${metaKeyLabel(os)} 键使用（或使用 F1–F12 功能键）`,
    };
  }
  if ((slot === "prev" || slot === "next") && codeToVK(code) === 0) {
    return { error: "暂不支持此按键作为切换快捷键，请换用方向键、字母、数字或方括号等" };
  }
  return { spec };
}

export function keyLabel(code, os = viewerPlatform()) {
  if (code === "Backspace") {
    return os === "darwin" ? "Delete" : "Backspace";
  }
  if (hasOwn(KEY_LABELS, code)) {
    return KEY_LABELS[code];
  }
  if (/^Key[A-Z]$/.test(code)) {
    return code.slice(3);
  }
  if (/^Digit[0-9]$/.test(code)) {
    return code.slice(5);
  }
  if (/^Numpad[0-9]$/.test(code)) {
    return "Num" + code.slice(6);
  }
  return code;
}

function shortcutModifiers(spec, os = viewerPlatform()) {
  const parts = [];
  if (spec.ctrl) parts.push("Ctrl");
  if (spec.alt) parts.push(os === "darwin" ? "Option" : "Alt");
  if (spec.shift) parts.push("Shift");
  if (spec.meta) parts.push(metaKeyLabel(os));
  return parts;
}

export function formatShortcut(spec, os = viewerPlatform()) {
  if (!spec) {
    return "";
  }
  return [...shortcutModifiers(spec, os), keyLabel(spec.code, os)].join("+");
}

export function formatShortcutPair(prev, next, os = viewerPlatform()) {
  if (!prev || !next) {
    return "";
  }
  if (prev.ctrl === next.ctrl && prev.alt === next.alt && prev.shift === next.shift && prev.meta === next.meta) {
    return [...shortcutModifiers(prev, os), `${keyLabel(prev.code, os)}/${keyLabel(next.code, os)}`].join("+");
  }
  return `${formatShortcut(prev, os)} / ${formatShortcut(next, os)}`;
}

export function syncNativeSwitchShortcuts(shortcuts = loadShortcuts()) {
  if (typeof window.lanremoteSwitchShortcuts !== "function") {
    return;
  }
  const toNative = (spec) => ({
    vk: codeToVK(spec.code),
    ctrl: Boolean(spec.ctrl),
    alt: Boolean(spec.alt),
    shift: Boolean(spec.shift),
    meta: Boolean(spec.meta),
  });
  void Promise.resolve(window.lanremoteSwitchShortcuts(toNative(shortcuts.prev), toNative(shortcuts.next))).catch(() => {});
}
