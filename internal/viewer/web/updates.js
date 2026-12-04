const panel = document.querySelector("#software-update");
const version = document.querySelector("#software-version");
const message = document.querySelector("#update-status");
const actionButton = document.querySelector("#update-action");
const details = document.querySelector("#update-details");
const progress = document.querySelector("#update-progress");
const progressLabel = document.querySelector("#update-progress-label");
const errorText = document.querySelector("#update-error");

const downloadStates = new Set(["connecting", "downloading", "verifying"]);
const busyStates = new Set(["checking", "installing", ...downloadStates]);
const formatMB = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
let state;
let pendingAction = "";
let actionError = "";
let sessionBusy = true;

function setText(element, text) {
  if (element.textContent !== text) {
    element.textContent = text;
  }
}

function render() {
  if (!state) {
    return;
  }
  panel.hidden = state.state === "unconfigured";
  const phase = pendingAction === "check" ? "checking" : pendingAction === "install"
    ? (state.state === "ready" ? "installing" : "connecting") : state.state;
  const failure = actionError || state.message || "";
  panel.dataset.state = phase;
  panel.dataset.error = String(Boolean(failure));
  setText(version, state.currentVersion ? "版本 " + state.currentVersion : "");

  let label = "检查更新";
  let statusText = "";
  switch (phase) {
    case "checking": statusText = "正在检查新版本"; label = "正在检查…"; break;
    case "current": statusText = "已是最新版本"; break;
    case "available": statusText = "发现新版本 " + state.version; label = failure ? "重试下载" : "下载更新"; break;
    case "connecting": statusText = "正在连接下载服务器"; label = "正在连接…"; break;
    case "downloading": statusText = "正在下载 " + state.version; label = "正在下载…"; break;
    case "verifying": statusText = "正在校验更新文件"; label = "正在校验…"; break;
    case "ready": statusText = "已下载 " + state.version; label = failure ? "重试安装" : "重启安装"; break;
    case "installing": statusText = "正在关闭邻桌并安装新版"; label = "正在重启…"; break;
    case "error": statusText = "检查更新失败"; label = "重新检查"; break;
  }
  const installBlocked = phase === "ready" && sessionBusy;
  setText(message, installBlocked ? statusText + "，会话结束后可重启安装" : statusText);
  setText(actionButton, label);
  actionButton.disabled = Boolean(pendingAction) || busyStates.has(phase) || installBlocked;
  errorText.hidden = !failure;
  setText(errorText, failure);

  details.hidden = !downloadStates.has(phase);
  if (!details.hidden) {
    const { receivedBytes = 0, totalBytes = 0 } = state;
    if (phase === "connecting" || totalBytes <= 0) {
      progress.removeAttribute("value");
      setText(progressLabel, totalBytes > 0 ? formatMB.format(totalBytes / 1_000_000) + " MB" : "等待服务器响应");
    } else {
      const percent = phase === "verifying" ? 100 : Math.floor(100 * receivedBytes / totalBytes);
      progress.value = percent;
      const size = `${formatMB.format(receivedBytes / 1_000_000)} / ${formatMB.format(totalBytes / 1_000_000)} MB`;
      setText(progressLabel, `${percent}% · ${size}`);
    }
  }
}

export function setUpdateBusy(busy) {
  if (sessionBusy !== busy) {
    sessionBusy = busy;
    render();
  }
}

export function initializeUpdates(desktopKey) {
  if (!desktopKey || typeof window.linzhuoUpdate !== "function") {
    return;
  }
  const home = document.querySelector("#workspace");
  let statusPending = false;
  let sequence = 0;

  async function request(action) {
    const statusOnly = action === "status";
    if (pendingAction || (statusOnly && statusPending)) {
      return;
    }
    const requestSequence = ++sequence;
    if (statusOnly) {
      statusPending = true;
    } else {
      pendingAction = action;
      actionError = "";
      state = { ...state, message: "" };
      render();
    }
    try {
      const nextState = await window.linzhuoUpdate(action, desktopKey);
      if (requestSequence === sequence) {
        state = nextState;
      }
    } catch (error) {
      if (requestSequence === sequence) {
        const description = typeof error === "string" ? error : error?.message;
        if (!statusOnly) {
          actionError = description || "更新操作未完成，请重试";
        } else if (!state) {
          state = { state: "error", message: description || "暂时无法读取更新状态" };
        }
      }
    } finally {
      if (statusOnly) {
        statusPending = false;
      } else {
        pendingAction = "";
      }
      if (requestSequence === sequence) {
        render();
      }
    }
  }

  actionButton.addEventListener("click", () => {
    const install = state?.state === "available" || state?.state === "ready";
    if (!actionButton.disabled) {
      void request(install ? "install" : "check");
    }
  });
  function refresh() {
    if (!home.hidden && !document.hidden) {
      void request("status");
    }
  }
  const timer = setInterval(refresh, 500);
  window.addEventListener("pagehide", () => clearInterval(timer), { once: true });
  void request("status");
}
