const KEYMAP_STORAGE_KEY = "linzhuo.crossOSKeymap.v1";
const WHEEL_STORAGE_KEY = "linzhuo.crossOSWheelInvert.v1";

export const CROSS_OS_MODES = Object.freeze({
  habit: "habit",       // Swap Ctrl and Cmd between a Mac and a Windows or Linux PC.
  physical: "physical", // Ctrl, Alt/Option and Win/Super/Cmd keep their DOM key codes.
});

const listeners = new Set();

export function loadCrossOSKeymap() {
  try {
    const raw = localStorage.getItem(KEYMAP_STORAGE_KEY);
    if (raw === CROSS_OS_MODES.physical || raw === CROSS_OS_MODES.habit) {
      return raw;
    }
  } catch {
    // Ignore storage errors.
  }
  return CROSS_OS_MODES.physical;
}

export function saveCrossOSKeymap(mode) {
  const next = mode === CROSS_OS_MODES.habit ? CROSS_OS_MODES.habit : CROSS_OS_MODES.physical;
  try {
    localStorage.setItem(KEYMAP_STORAGE_KEY, next);
  } catch {
    // Ignore storage errors.
  }
  notifyChange();
  return next;
}

export function loadCrossOSWheelInvert() {
  try {
    return localStorage.getItem(WHEEL_STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

export function saveCrossOSWheelInvert(invert) {
  const next = Boolean(invert);
  try {
    localStorage.setItem(WHEEL_STORAGE_KEY, next ? "1" : "0");
  } catch {
    // Ignore storage errors.
  }
  notifyChange();
  return next;
}

function notifyChange() {
  const snapshot = {
    mode: loadCrossOSKeymap(),
    wheelInvert: loadCrossOSWheelInvert(),
  };
  for (const fn of listeners) {
    try {
      fn(snapshot);
    } catch {
      // Ignore listener errors.
    }
  }
}

export function onKeymapChange(listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function viewerPlatform() {
  const native = window.__linzhuoPlatform;
  if (native === "linux" || native === "windows" || native === "darwin") {
    return native;
  }
  const agent = navigator.userAgent || "";
  if (/android|cros|iphone|ipad|ipod/i.test(agent)) return "";
  for (const platform of [navigator.userAgentData?.platform, navigator.platform, agent]) {
    if (/mac|darwin/i.test(platform)) return "darwin";
    if (/windows|win32|win64/i.test(platform)) return "windows";
    if (/linux|ubuntu/i.test(platform)) return "linux";
  }
  return "";
}

export function metaKeyLabel(localOS) {
  switch (localOS) {
    case "linux": return "Super";
    case "windows": return "Win";
    case "darwin": return "Cmd";
    default: return "Meta";
  }
}

export function isMacPCPair(localOS, hostOS) {
  return (localOS === "darwin" && (hostOS === "windows" || hostOS === "linux"))
    || (hostOS === "darwin" && (localOS === "windows" || localOS === "linux"));
}

const HABIT_SWAP = Object.freeze({
  ControlLeft: "MetaLeft",
  ControlRight: "MetaRight",
  MetaLeft: "ControlLeft",
  MetaRight: "ControlRight",
});

export function mapCrossOSKeyCode(code, localOS, hostOS, mode = loadCrossOSKeymap()) {
  if (!code || mode !== CROSS_OS_MODES.habit || !isMacPCPair(localOS, hostOS)) {
    return code;
  }
  return HABIT_SWAP[code] || code;
}

export function shouldSwapAltTab(localOS, hostOS, mode = loadCrossOSKeymap()) {
  return mode === CROSS_OS_MODES.habit && hostOS === "darwin" && isMacPCPair(localOS, hostOS);
}

// Find the local modifier that produces the host's copy/paste shortcut.
export function clipboardModifier(localOS, hostOS, mode = loadCrossOSKeymap()) {
  const hostModifier = hostOS === "darwin" ? "MetaLeft" : "ControlLeft";
  return mapCrossOSKeyCode("ControlLeft", localOS, hostOS, mode) === hostModifier ? "ctrlKey" : "metaKey";
}

export function clipboardModifierMatches(event, localOS, hostOS, mode = loadCrossOSKeymap()) {
  return Boolean(event[clipboardModifier(localOS, hostOS, mode)]) && !(event.ctrlKey && event.metaKey);
}
