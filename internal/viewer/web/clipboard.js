import { desktopKey } from "./host.js";
import { logClient } from "./logs.js";

const feedback = document.querySelector("#clipboard-feedback");
const sizeLimit = 60 * 1024;
const encoder = new TextEncoder();
const isMacClient = () => window.__linzhuoPlatform === "darwin" || /Mac/i.test(navigator.platform || "");

const contexts = new WeakMap();
let clipboard = null;
let messageTimer = 0;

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
  return context.job === job;
}

function finish(context, job, message, failed = false) {
  if (currentJob(context, job)) {
    clearTimeout(job.timer);
    context.job = null;
    if (clipboard === context) {
      showMessage(message, failed);
    }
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
  } else if (job.kind === "paste" || job.kind === "paste-files") {
    finish(context, job, job.fileCount ? `已粘贴 ${job.fileCount} 个文件到对方电脑` : "已粘贴到对方电脑");
  } else if (Array.isArray(message.files) && message.files.length > 0 && desktopKey && context.session?.id) {
    void pullRemoteFiles(context, job, message.files);
  } else if (typeof message.text === "string" && message.text) {
    void writeLocal(context, job, message.text);
  } else if (job.kind === "copy" && typeof message.text === "string") {
    finish(context, job, "已在对方电脑复制（非文本/文件保留在对方剪贴板）");
  } else {
    finish(context, job, "对方剪贴板没有可复制的文本或文件", true);
  }
}

async function pullRemoteFiles(context, job, files) {
  clearTimeout(job.timer);
  job.timer = setTimeout(() => finish(context, job, "拉取远端文件超时，请重试", true), 300_000);
  if (clipboard === context) {
    showMessage(`正在将 ${files.length} 个文件复制到本机剪贴板…`, false, true);
  }
  try {
    const response = await fetch("/api/host/clipboard/pull-files", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-LanRemote-Desktop": desktopKey,
      },
      body: JSON.stringify({
        invite: context.session.invite,
        session: context.session.id,
        files,
      }),
    });
    const result = await response.json();
    if (!response.ok) {
      throw new Error(result?.error || "拉取远端剪贴板文件失败");
    }
    finish(context, job, `已复制 ${result.count || files.length} 个文件到本机剪贴板，按 ${isMacClient() ? "Cmd+V" : "Ctrl+V"} 即可粘贴`);
  } catch (error) {
    finish(context, job, error instanceof Error && error.message ? error.message : "拉取远端剪贴板文件失败", true);
  }
}

function describeLocalClipboardError(error, op) {
  const detail = error instanceof Error ? error.message : String(error || "");
  const low = detail.toLowerCase();
  if (low.includes("busy") || detail.includes("占用")) {
    return "本机剪贴板正被其他程序占用，请稍后重试";
  }
  if (low.includes("no plain text")) {
    return "";
  }
  if (low.includes("notallowederror") || low.includes("permission")) {
    return op === "write" ? "浏览器或系统拒绝写入本机剪贴板，请重试" : "浏览器或系统拒绝读取本机剪贴板，请重试";
  }
  if (detail) {
    return (op === "write" ? "无法写入本机剪贴板：" : "无法读取本机剪贴板：") + detail;
  }
  return op === "write" ? "无法写入本机剪贴板，请重试" : "无法读取本机剪贴板，请重试";
}

async function writeLocal(context, job, text) {
  try {
    if (desktopKey && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", text, desktopKey);
    } else {
      await navigator.clipboard.writeText(text);
    }
    finish(context, job, "已复制到本机");
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error || "unknown");
    logClient("clipboard", `writeLocal failed: ${detail}`, context.session?.name || "", "warn");
    finish(context, job, describeLocalClipboardError(error, "write"), true);
  }
}

async function readLocal() {
  if (desktopKey && typeof window.lanremoteClipboard === "function") {
    return window.lanremoteClipboard("read", "", desktopKey);
  }
  return navigator.clipboard.readText();
}

export function attachClipboard(channel, session = null) {
  if (!channel) {
    clipboard = null;
    showMessage();
    return;
  }
  let ctx = contexts.get(channel);
  if (!ctx) {
    ctx = { channel, session, supported: false, filesSupported: false, hostOS: "", ready: false, job: null };
    contexts.set(channel, ctx);
  }
  clipboard = ctx;
  showMessage();
}

export function detachClipboard(channel) {
  if (!channel) {
    return;
  }
  const ctx = contexts.get(channel);
  if (ctx) {
    clearTimeout(ctx.job?.timer);
    ctx.job = null;
    contexts.delete(channel);
    if (clipboard === ctx) {
      clipboard = null;
      showMessage();
    }
  }
}

export function readyClipboard(channel, ready = true) {
  const ctx = contexts.get(channel);
  if (ctx) {
    ctx.ready = ready;
    if (!ready && ctx.job) {
      finish(ctx, ctx.job, "连接中断，剪贴板操作已取消", true);
    }
  }
}

export function clipboardMessage(channel, message, encoded) {
  const ctx = contexts.get(channel);
  if (!ctx) {
    return;
  }
  if (message.type === "capabilities") {
    ctx.supported = message.clipboard === true;
    ctx.filesSupported = message.clipboardFiles === true;
    ctx.hostOS = typeof message.hostOS === "string" ? message.hostOS : "";
  } else if (message.type === "clipboard-result" && encoder.encode(encoded).byteLength <= sizeLimit) {
    receiveResult(ctx, message);
  }
}

export function clipboardReading() {
  return Boolean(clipboard?.job?.reading);
}

export function clipboardShortcut(event) {
  if (!clipboard?.supported || !clipboard.ready || event.altKey || event.shiftKey) {
    return "";
  }
  const macLocal = isMacClient();
  const macHost = clipboard.hostOS === "darwin";
  let modifierMatch = false;
  if (macLocal && macHost) {
    // Mac -> Mac: use Cmd+C/V; preserve Ctrl+C for macOS Terminal SIGINT.
    modifierMatch = event.metaKey && !event.ctrlKey;
  } else if (macLocal || macHost) {
    // Cross-OS (Mac <-> Windows): accept either Cmd+C/V or Ctrl+C/V seamlessly.
    modifierMatch = (event.ctrlKey && !event.metaKey) || (event.metaKey && !event.ctrlKey);
  } else {
    // Windows -> Windows: standard Ctrl+C/V.
    modifierMatch = event.ctrlKey && !event.metaKey;
  }
  if (!modifierMatch) {
    return "";
  }
  if (event.code === "KeyC") {
    return "copy";
  }
  return event.code === "KeyV" ? "paste" : "";
}

export async function performClipboard(kind, onRemotePasteFallback = null) {
  const context = clipboard;
  if (!context?.supported || !context.ready || context.job || context.channel.readyState !== "open") {
    return;
  }
  const job = { id: crypto.randomUUID(), kind, reading: kind === "paste", posted: false };
  context.job = job;
  job.timer = setTimeout(() => finish(context, job, "剪贴板操作超时，请重试", true), 6000);
  showMessage(kind === "paste" ? "正在读取本机剪贴板…" : "正在复制到本机…", false, true);

  const request = { type: "clipboard-" + kind, id: job.id };
  if (job.reading) {
    if (desktopKey && context.filesSupported && context.session?.id) {
      clearTimeout(job.timer);
      job.timer = setTimeout(() => finish(context, job, "跨设备传输文件超时，请重试", true), 300_000);
      try {
        const fileRes = await fetch("/api/host/clipboard/paste-files", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "X-LanRemote-Desktop": desktopKey,
          },
          body: JSON.stringify({
            invite: context.session.invite,
            session: context.session.id,
          }),
        });
        const filePayload = await fileRes.json();
        if (!fileRes.ok) {
          logClient("clipboard", `paste-files failed status=${fileRes.status} err=${filePayload?.error || ""}`, context.session?.name || "", "warn");
          finish(context, job, filePayload?.error || "跨设备粘贴文件失败", true);
          return;
        }
        if (!filePayload?.empty && Array.isArray(filePayload?.files) && filePayload.files.length > 0) {
          if (!currentJob(context, job)) {
            return;
          }
          job.kind = "paste-files";
          job.fileCount = filePayload.count || filePayload.files.length;
          request.type = "clipboard-paste-files";
          request.files = filePayload.files;
          clearTimeout(job.timer);
          job.timer = setTimeout(() => finish(context, job, "等待对方粘贴文件超时，请重试", true), 6000);
        }
      } catch (error) {
        const detail = error instanceof Error ? error.message : String(error || "unknown");
        logClient("clipboard", `paste-files exception: ${detail}`, context.session?.name || "", "warn");
        finish(context, job, "跨设备粘贴文件失败，请重试", true);
        return;
      }
    }
    if (!request.files) {
      clearTimeout(job.timer);
      job.timer = setTimeout(() => finish(context, job, "剪贴板操作超时，请重试", true), 6000);
      try {
        request.text = await readLocal();
      } catch (error) {
        const detail = error instanceof Error ? error.message : String(error || "unknown");
        const friendly = describeLocalClipboardError(error, "read");
        if (friendly) {
          logClient("clipboard", `readLocal failed: ${detail}`, context.session?.name || "", "warn");
          finish(context, job, friendly, true);
          return;
        }
        request.text = "";
      }
      if (typeof request.text !== "string" || !request.text) {
        if (typeof onRemotePasteFallback === "function" && onRemotePasteFallback(context.channel)) {
          finish(context, job, "已在对方电脑粘贴（跨设备仅同步文本与文件）");
          return;
        }
        finish(context, job, "本机剪贴板没有可粘贴的文本或文件", true);
        return;
      }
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
    if (job.kind === "paste-files") {
      showMessage(`正在粘贴 ${job.fileCount} 个文件到对方电脑…`, false, true);
    } else if (kind === "paste") {
      showMessage("正在粘贴到对方电脑…", false, true);
    }
  } catch {
    finish(context, job, "无法发送剪贴板请求，请重新连接", true);
  }
}
