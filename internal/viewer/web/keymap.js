const KEYMAP_STORAGE_KEY = "linzhuo.crossOSKeymap.v1";
const WHEEL_STORAGE_KEY = "linzhuo.crossOSWheelInvert.v1";

export const CROSS_OS_MODES = Object.freeze({
  habit: "habit",       // Default: Ctrl <-> Cmd across Win <-> Mac (plus Alt+Tab -> Cmd+Tab on Win -> Mac)
  physical: "physical", // 1:1 physical keys: Win -> Cmd, Alt -> Option, Ctrl -> Control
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
  return CROSS_OS_MODES.habit;
}

export function saveCrossOSKeymap(mode) {
  const next = mode === CROSS_OS_MODES.physical ? CROSS_OS_MODES.physical : CROSS_OS_MODES.habit;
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

export function isCrossOSPair(localIsMac, hostOS) {
  if (!hostOS) {
    return false;
  }
  const hostIsMac = hostOS === "darwin";
  return Boolean(localIsMac) !== hostIsMac;
}

const HABIT_SWAP = Object.freeze({
  ControlLeft: "MetaLeft",
  ControlRight: "MetaRight",
  MetaLeft: "ControlLeft",
  MetaRight: "ControlRight",
});

export function mapCrossOSKeyCode(code, localIsMac, hostOS, mode = loadCrossOSKeymap()) {
  if (!code || mode !== CROSS_OS_MODES.habit || !isCrossOSPair(localIsMac, hostOS)) {
    return code;
  }
  return HABIT_SWAP[code] || code;
}

export function shouldSwapAltTab(localIsMac, hostOS, mode = loadCrossOSKeymap()) {
  return mode === CROSS_OS_MODES.habit && !localIsMac && hostOS === "darwin";
}

// Determines whether a keydown's modifier combination represents the remote host's
// clipboard shortcut (Ctrl+C/V on Windows, Cmd+C/V on macOS) under the active keymap.
export function clipboardModifierMatches(event, localIsMac, hostOS, mode = loadCrossOSKeymap()) {
  const hostIsMac = hostOS === "darwin";
  if (localIsMac && hostIsMac) {
    // Mac -> Mac: Cmd+C/V; preserve Ctrl+C for macOS Terminal SIGINT.
    return Boolean(event.metaKey && !event.ctrlKey);
  }
  if (!localIsMac && !hostIsMac) {
    // Win -> Win: standard Ctrl+C/V.
    return Boolean(event.ctrlKey && !event.metaKey);
  }
  if (!localIsMac && hostIsMac) {
    // Win -> Mac:
    //   habit mode:    Ctrl -> Cmd (Ctrl+C/V syncs clipboard; Win+C stays real Mac Ctrl+C SIGINT!)
    //   physical mode: Win  -> Cmd (Win+C/V syncs clipboard; Ctrl+C stays real Mac Ctrl+C SIGINT!)
    return mode === CROSS_OS_MODES.physical
      ? Boolean(event.metaKey && !event.ctrlKey)
      : Boolean(event.ctrlKey && !event.metaKey);
  }
  // Mac -> Win:
  //   habit mode:    Cmd -> Ctrl (Cmd+C/V syncs clipboard)
  //   physical mode: Ctrl -> Ctrl (Ctrl+C/V syncs clipboard)
  return mode === CROSS_OS_MODES.physical
    ? Boolean(event.ctrlKey && !event.metaKey)
    : Boolean(event.metaKey && !event.ctrlKey);
}
