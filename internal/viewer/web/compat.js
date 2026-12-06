// Compatibility helpers and lightweight polyfills for older WebKit engines
// such as macOS 12 Monterey (Safari 15.x), which lack AbortSignal.timeout,
// Object.hasOwn, and crypto.randomUUID.

const nativeTimeout = typeof AbortSignal !== "undefined" && typeof AbortSignal.timeout === "function"
  ? AbortSignal.timeout.bind(AbortSignal)
  : null;

const nativeRandomUUID = typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
  ? crypto.randomUUID.bind(crypto)
  : null;

export function hasOwn(obj, key) {
  return obj != null && Object.prototype.hasOwnProperty.call(obj, key);
}

export function timeoutSignal(ms) {
  if (nativeTimeout) {
    return nativeTimeout(ms);
  }
  if (typeof AbortController === "undefined") {
    return undefined;
  }
  const controller = new AbortController();
  const timer = setTimeout(() => {
    try {
      controller.abort(new DOMException("The operation timed out.", "TimeoutError"));
    } catch {
      controller.abort();
    }
  }, ms);
  if (typeof timer?.unref === "function") {
    timer.unref();
  }
  return controller.signal;
}

export function randomUUID() {
  if (nativeRandomUUID) {
    return nativeRandomUUID();
  }
  const bytes = new Uint8Array(16);
  if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < 16; i++) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

// Install global fallbacks as defense-in-depth for any caller.
if (typeof Object.hasOwn !== "function") {
  Object.defineProperty(Object, "hasOwn", {
    value: hasOwn,
    configurable: true,
    writable: true,
  });
}
if (typeof AbortSignal !== "undefined" && !nativeTimeout) {
  try {
    AbortSignal.timeout = timeoutSignal;
  } catch {
    // Read-only global in hardened contexts; direct timeoutSignal() imports still work.
  }
}
if (typeof crypto !== "undefined" && !nativeRandomUUID) {
  try {
    crypto.randomUUID = randomUUID;
  } catch {
    // Direct randomUUID() imports still work.
  }
}
