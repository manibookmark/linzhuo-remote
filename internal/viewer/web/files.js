const slot = document.querySelector("#file-slot");
const sendButton = document.querySelector("#file-send");
const input = document.querySelector("#file-input");
const feedback = document.querySelector("#file-feedback");
const status = document.querySelector("#file-status");
const cancelButton = document.querySelector("#file-cancel");
export const fileSizeLimit = 512 * 1024 * 1024;

let files = null;
let statusTimer = 0;

function show(message = "", failed = false, busy = false) {
  clearTimeout(statusTimer);
  feedback.hidden = !message;
  feedback.dataset.error = String(failed);
  status.textContent = message;
  cancelButton.hidden = !busy;
  if (message && !busy) {
    statusTimer = setTimeout(() => show(), 7000);
  }
}

function refresh() {
  if (slot) {
    slot.hidden = !files?.supported || !files.ready;
  }
  if (sendButton) {
    sendButton.disabled = Boolean(files?.transfer);
  }
}

export function attachFiles(session) {
  const previous = files?.transfer;
  files = session ? { session, ready: false, supported: false, transfer: null } : null;
  previous?.abort();
  if (input) {
    input.value = "";
  }
  show();
  refresh();
}

export function updateFiles(session, options) {
  if (files?.session !== session) {
    return;
  }
  Object.assign(files, options);
  if (!files.ready || !files.supported) {
    files.transfer?.abort();
  }
  refresh();
}

export function startRawUpload(request, path, file, headers) {
  request.open("POST", path);
  request.responseType = "json";
  for (const [name, value] of Object.entries(headers)) {
    request.setRequestHeader(name, value);
  }
  request.setRequestHeader("X-LanRemote-Filename", encodeURIComponent(file.name));
  request.setRequestHeader("Content-Type", "application/octet-stream");
  request.send(file);
}

function transfer(file) {
  const context = files;
  if (!context?.ready || !context.supported || context.transfer || !context.session.id) {
    return;
  }
  if (file.size > fileSizeLimit) {
    show("文件超过单次发送上限 512 MiB", true);
    return;
  }

  const request = new XMLHttpRequest();
  context.transfer = request;
  let lastProgress = -1;
  refresh();
  show("正在发送 " + file.name + "…", false, true);

  function finish(message, failed = false) {
    if (files === context && context.transfer === request) {
      context.transfer = null;
      refresh();
      show(message, failed);
    }
  }

  request.upload.addEventListener("progress", (event) => {
    if (files !== context || context.transfer !== request || !event.lengthComputable || !event.total) {
      return;
    }
    const progress = Math.floor(100 * event.loaded / event.total);
    if (progress >= lastProgress + 5 || progress === 100 && progress !== lastProgress) {
      lastProgress = progress;
      show(progress === 100 ? "等待对方保存文件…" : "发送进度 " + progress + "%", false, true);
    }
  });
  request.addEventListener("load", () => {
    const result = request.response;
    if (request.status >= 200 && request.status < 300 && typeof result?.name === "string") {
      finish("已发送 " + result.name + "，对方可在 Downloads/Linzhuo 找到");
    } else {
      finish(typeof result?.error === "string" ? result.error : "文件发送失败，请重试", true);
    }
  });
  request.addEventListener("error", () => finish("无法传输文件，请检查连接", true));
  request.addEventListener("abort", () => finish("已取消发送文件"));

  try {
    startRawUpload(request, "/api/files/upload", file, {
      "X-LanRemote-Invite": context.session.invite,
      "X-LanRemote-Session": context.session.id,
    });
  } catch {
    finish("无法发起文件传输，请重试", true);
  }
}

sendButton?.addEventListener("click", () => input?.click());
input?.addEventListener("change", () => {
  const file = input.files?.[0];
  input.value = "";
  if (file) {
    transfer(file);
  }
});
cancelButton?.addEventListener("click", () => files?.transfer?.abort());
