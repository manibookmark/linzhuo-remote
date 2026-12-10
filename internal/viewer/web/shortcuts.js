import { hasOwn } from "./compat.js";
import { metaKeyLabel, viewerPlatform } from "./keymap.js";

const STORAGE_KEY = "linzhuo.switchShortcuts.v1";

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

export function platformShortcuts(os = viewerPlatform()) {
  if (os === "darwin") {
    return {
      os,
      fullscreen: "Ctrl+Cmd+F",
      fullscreenTitle: "按 Ctrl+Cmd+F 或点击切换全屏",
      release: "Ctrl+Cmd+Esc",
      mic: "Ctrl+Option+M",
      sas: "Ctrl+Option+Delete",
      sasTitle: "向 Windows 发送 Ctrl+Alt+Del（Ctrl+Option+Delete）",
    };
  }
  if (os === "linux") {
    return {
      os,
      fullscreen: "F11",
      fullscreenTitle: "按 F11（或 Ctrl+Alt+F）或点击切换全屏",
      release: "F8",
      mic: "Ctrl+Alt+M",
      sas: "Ctrl+Alt+End",
      sasTitle: "向 Windows 发送 Ctrl+Alt+Del（Ctrl+Alt+End）",
    };
  }
  return {
    os: os || "windows",
    fullscreen: "F11",
    fullscreenTitle: "按 F11 或点击切换全屏",
    release: "F8",
    mic: "Ctrl+Alt+M",
    sas: "Ctrl+Alt+End",
    sasTitle: "向 Windows 发送 Ctrl+Alt+Del（Ctrl+Alt+End）",
  };
}

export function isFullscreenToggleEvent(event, code, os = viewerPlatform()) {
  if (!event || !code) {
    return false;
  }
  if (code === "F11") {
    return true;
  }
  if (os === "darwin") {
    return code === "KeyF" && event.ctrlKey && event.metaKey && !event.altKey && !event.shiftKey;
  }
  if (os === "linux") {
    return code === "KeyF" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey;
  }
  return false;
}

export function isReleaseInputEvent(event, code, os = viewerPlatform()) {
  if (!event || !code) {
    return false;
  }
  if (code === "F8") {
    return true;
  }
  if (os === "darwin") {
    return code === "Escape" && event.ctrlKey && event.metaKey && !event.altKey && !event.shiftKey;
  }
  if (os === "linux") {
    return code === "KeyG" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey;
  }
  return false;
}

export function isMicToggleEvent(event, code) {
  return Boolean(event && code === "KeyM" && event.ctrlKey && event.altKey && !event.shiftKey && !event.metaKey);
}

export function isSendSasEvent(event, code, os = viewerPlatform()) {
  if (!event || !event.ctrlKey || !event.altKey || event.shiftKey || event.metaKey) {
    return false;
  }
  if (code === "End") {
    return true;
  }
  return os === "darwin" && (code === "Backspace" || code === "Delete");
}

const MODIFIER_CODES = new Set([
  "ControlLeft", "ControlRight",
  "AltLeft", "AltRight",
  "ShiftLeft", "ShiftRight",
  "MetaLeft", "MetaRight",
]);

const RESERVED_CODES = new Set(["F8", "F11", "Escape"]);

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
};

const CODE_TO_VK = {
  Tab: 0x09,
  Space: 0x20,
  PageUp: 0x21,
  PageDown: 0x22,
  End: 0x23,
  Home: 0x24,
  ArrowLeft: 0x25,
  ArrowUp: 0x26,
  ArrowRight: 0x27,
  ArrowDown: 0x28,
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
  if (!spec || typeof spec.code !== "string" || !spec.code || MODIFIER_CODES.has(spec.code) || RESERVED_CODES.has(spec.code)) {
    return false;
  }
  const isFunctionKey = /^F([1-9]|1[0-2])$/.test(spec.code);
  const hasModifier = Boolean(spec.ctrl || spec.alt || spec.meta);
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

export function loadSwitchShortcuts() {
  const fallback = defaultSwitchShortcuts();
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) {
      return fallback;
    }
    const parsed = JSON.parse(raw);
    return {
      prev: validSpec(parsed?.prev) ? cloneSpec(parsed.prev) : fallback.prev,
      next: validSpec(parsed?.next) ? cloneSpec(parsed.next) : fallback.next,
    };
  } catch {
    return fallback;
  }
}

export function saveSwitchShortcuts(shortcuts) {
  const fallback = defaultSwitchShortcuts();
  const normalized = {
    prev: validSpec(shortcuts?.prev) ? cloneSpec(shortcuts.prev) : fallback.prev,
    next: validSpec(shortcuts?.next) ? cloneSpec(shortcuts.next) : fallback.next,
  };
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

export function resetSwitchShortcuts() {
  return saveSwitchShortcuts(defaultSwitchShortcuts());
}

export function onSwitchShortcutsChange(listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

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

export function matchesShortcut(event, spec) {
  if (!event || !spec || event.code !== spec.code) {
    return false;
  }
  return Boolean(event.ctrlKey) === Boolean(spec.ctrl)
    && Boolean(event.altKey) === Boolean(spec.alt)
    && Boolean(event.shiftKey) === Boolean(spec.shift)
    && Boolean(event.metaKey) === Boolean(spec.meta);
}

export function shortcutFromEvent(event) {
  const { code } = event;
  if (!code || MODIFIER_CODES.has(code)) {
    return { ignore: true };
  }
  const os = viewerPlatform();
  if (RESERVED_CODES.has(code) || isFullscreenToggleEvent(event, code, os) || isReleaseInputEvent(event, code, os)) {
    const keys = platformShortcuts(os);
    const reserved = os === "darwin"
      ? `${keys.fullscreen}、${keys.release}、F8、F11 和 Esc`
      : "F8、F11 和 Esc";
    return { error: `${reserved} 为保留按键，请换用其他组合键` };
  }
  const spec = {
    code,
    ctrl: Boolean(event.ctrlKey),
    alt: Boolean(event.altKey),
    shift: Boolean(event.shiftKey),
    meta: Boolean(event.metaKey),
  };
  if (!validSpec(spec)) {
    return {
      error: `请配合 Ctrl、${os === "darwin" ? "Option" : "Alt"} 或 ${metaKeyLabel(os)} 键使用（或使用 F1–F12 功能键）`,
    };
  }
  if (codeToVK(code) === 0) {
    return { error: "暂不支持此按键作为切换快捷键，请换用方向键、字母、数字或方括号等" };
  }
  return { spec };
}

export function keyLabel(code) {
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

function shortcutModifiers(spec) {
  const os = viewerPlatform();
  const parts = [];
  if (spec.ctrl) parts.push("Ctrl");
  if (spec.alt) parts.push(os === "darwin" ? "Option" : "Alt");
  if (spec.shift) parts.push("Shift");
  if (spec.meta) parts.push(metaKeyLabel(os));
  return parts;
}

export function formatShortcut(spec) {
  if (!spec) {
    return "";
  }
  return [...shortcutModifiers(spec), keyLabel(spec.code)].join("+");
}

export function formatShortcutPair(prev, next) {
  if (!prev || !next) {
    return "";
  }
  if (prev.ctrl === next.ctrl && prev.alt === next.alt && prev.shift === next.shift && prev.meta === next.meta) {
    return [...shortcutModifiers(prev), `${keyLabel(prev.code)}/${keyLabel(next.code)}`].join("+");
  }
  return `${formatShortcut(prev)} / ${formatShortcut(next)}`;
}

export function syncNativeSwitchShortcuts(shortcuts = loadSwitchShortcuts()) {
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
