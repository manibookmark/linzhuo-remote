import { desktopKey } from "./host.js";

const tools = document.querySelector("#clipboard-tools");
const notice = document.querySelector("#clipboard-notice");
const menuToggle = document.querySelector("#clipboard-menu-toggle");
const popover = document.querySelector("#clipboard-popover");
const feedback = document.querySelector("#clipboard-feedback");
const pasteButton = document.querySelector("#clipboard-paste");
const readButton = document.querySelector("#clipboard-read");
const sizeLimit = 60 * 1024;
const encoder = new TextEncoder();

let clipboard = null;
let messageTimer = 0;

function closePopover() {
  if (popover) {
    popover.hidden = true;
  }
  if (menuToggle) {
    menuToggle.setAttribute("aria-expanded", "false");
  }
}

menuToggle?.addEventListener("click", () => {
  if (!popover) {
    return;
  }
  const open = popover.hidden;
  popover.hidden = !open;
  menuToggle.setAttribute("aria-expanded", String(open));
});

document.addEventListener("pointerdown", (event) => {
  if (popover && !popover.hidden && !event.target.closest("#clipboard-slot")) {
    closePopover();
  }
});

function updateControls() {
  const ready = clipboard?.ready && clipboard.channel.readyState === "open";
  const available = ready && clipboard.supported;
  if (menuToggle) {
    menuToggle.hidden = !ready;
  }
  if (!ready) {
    closePopover();
  }
  tools.hidden = !available;
  notice.hidden = !ready || available;
  pasteButton.disabled = readButton.disabled = Boolean(clipboard?.job);
}

function showMessage(text = "", failed = false, keep = false) {
  clearTimeout(messageTimer);
  feedback.textContent = text;
  feedback.dataset.error = String(failed);
  feedback.hidden = !text;
  if (text && !keep) {
    messageTimer = setTimeout(() => showMessage(), failed ? 6000 : 2400);
  }
}

function currentJob(context, job) {
  return clipboard === context && clipboard.job === job;
}

function finish(context, job, message, failed = false) {
  if (currentJob(context, job)) {
    clearTimeout(job.timer);
    clipboard.job = null;
    updateControls();
    showMessage(message, failed);
  }
}

function receiveResult(context, message) {
  const job = context.job;
  if (!job || !job.posted || job.id !== message.id) {
    return;
  }
  job.posted = false;
  if (typeof message.error === "string" && message.error) {
    finish(context, job, message.error, true);
  } else if (job.kind === "paste") {
    finish(context, job, "已粘贴到对方电脑");
  } else if (typeof message.text === "string" && message.text) {
    void writeLocal(context, job, message.text);
  } else {
    finish(context, job, "对方剪贴板没有可复制的文本", true);
  }
}

async function writeLocal(context, job, text) {
  try {
    if (desktopKey && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", text, desktopKey);
    } else {
      await navigator.clipboard.writeText(text);
    }
    finish(context, job, "已复制到本机");
  } catch {
    finish(context, job, "无法写入本机剪贴板，请检查剪贴板权限后重试", true);
  }
}

async function readLocal() {
  if (desktopKey && typeof window.lanremoteClipboard === "function") {
    return window.lanremoteClipboard("read", "", desktopKey);
  }
  return navigator.clipboard.readText();
}

export function attachClipboard(channel) {
  clearTimeout(clipboard?.job?.timer);
  clipboard = channel ? { channel, supported: false, ready: false, job: null } : null;
  updateControls();
  showMessage();
}

export function readyClipboard(channel, ready = true) {
  if (clipboard?.channel === channel) {
    clipboard.ready = ready;
    if (!ready && clipboard.job) {
      finish(clipboard, clipboard.job, "连接中断，剪贴板操作已取消", true);
    }
    updateControls();
  }
}

export function clipboardMessage(channel, message, encoded) {
  if (clipboard?.channel !== channel) {
    return;
  }
  if (message.type === "capabilities") {
    clipboard.supported = message.clipboard === true;
    updateControls();
  } else if (message.type === "clipboard-result" && encoder.encode(encoded).byteLength <= sizeLimit) {
    receiveResult(clipboard, message);
  }
}

export function clipboardReading() {
  return Boolean(clipboard?.job?.reading);
}

export function clipboardShortcut(event) {
  if (!clipboard?.supported || !clipboard.ready || !event.ctrlKey || event.altKey
      || event.metaKey || event.shiftKey) {
    return "";
  }
  if (event.code === "KeyC") {
    return "copy";
  }
  return event.code === "KeyV" ? "paste" : "";
}

export async function performClipboard(kind) {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.job || context.channel.readyState !== "open") {
    return;
  }
  const job = { id: crypto.randomUUID(), kind, reading: kind === "paste", posted: false };
  context.job = job;
  job.timer = setTimeout(() => finish(context, job, "剪贴板操作超时，请重试", true), 6000);
  updateControls();
  showMessage(kind === "paste" ? "正在读取本机剪贴板…" : "正在读取对方文本…", false, true);

  const request = { type: "clipboard-" + kind, id: job.id };
  if (job.reading) {
    try {
      request.text = await readLocal();
    } catch {
      finish(context, job, "无法读取本机剪贴板，请检查权限或使用剪贴板按钮重试", true);
      return;
    }
    if (typeof request.text !== "string" || !request.text) {
      finish(context, job, "本机剪贴板没有可粘贴的文本", true);
      return;
    }
  }
  if (!currentJob(context, job)) {
    return;
  }
  const encoded = JSON.stringify(request);
  if (encoder.encode(encoded).byteLength > sizeLimit) {
    finish(context, job, "文本太长，单次剪贴板传输上限为 60 KiB", true);
    return;
  }
  try {
    context.channel.send(encoded);
    job.reading = false;
    job.posted = true;
    if (kind === "paste") {
      showMessage("正在粘贴到对方电脑…", false, true);
    }
  } catch {
    finish(context, job, "无法发送剪贴板请求，请重新连接", true);
  }
}

pasteButton.addEventListener("click", () => void performClipboard("paste"));
readButton.addEventListener("click", () => void performClipboard("read"));
