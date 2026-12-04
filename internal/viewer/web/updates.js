const panel = document.querySelector("#software-update");
const version = document.querySelector("#software-version");
const message = document.querySelector("#update-status");
const notesBox = document.querySelector("#update-notes");
const actionButton = document.querySelector("#update-action");
const revealButton = document.querySelector("#update-reveal");
const manualDownloadButton = document.querySelector("#update-manual-download");
const details = document.querySelector("#update-details");
const progress = document.querySelector("#update-progress");
const progressLabel = document.querySelector("#update-progress-label");
const errorText = document.querySelector("#update-error");

const updatePill = document.querySelector("#update-pill");
const updatePillText = document.querySelector("#update-pill-text");
const sidebarVersionBtn = document.querySelector("#sidebar-version-btn");
const sidebarVersion = document.querySelector("#sidebar-version");
const sidebarUpdateHint = document.querySelector("#sidebar-update-hint");

const downloadStates = new Set(["connecting", "downloading", "verifying"]);
const busyStates = new Set(["checking", "installing", ...downloadStates]);
const formatMB = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
let state;
let pendingAction = "";
let actionError = "";
let sessionBusy = true;

function setText(element, text) {
  if (element && element.textContent !== text) {
    element.textContent = text;
  }
}

function render() {
  if (!state) {
    return;
  }
  const unconfigured = state.state === "unconfigured";
  const phase = pendingAction === "check" ? "checking" : pendingAction === "install"
    ? (state.state === "ready" ? "installing" : "connecting") : state.state;
  const failure = actionError || state.message || "";
  panel.dataset.state = phase;
  panel.dataset.error = String(Boolean(failure));

  const verText = state.currentVersion ? "v" + state.currentVersion : "";
  setText(version, verText);
  if (sidebarVersionBtn) {
    sidebarVersionBtn.hidden = !verText;
    setText(sidebarVersion, verText);
  }

  let label = "检查更新";
  let statusText = unconfigured ? "当前为开发或未签名构建，可前往官网获取新版。" : "";
  let pillText = "";
  let sidebarHint = "检查更新";

  switch (phase) {
    case "checking":
      statusText = "正在检查新版本…";
      label = "正在检查…";
      sidebarHint = "检查中…";
      break;
    case "current":
      statusText = "当前已是最新版本。";
      sidebarHint = "已是最新";
      break;
    case "available":
      statusText = "发现新版本 v" + state.version + "，下载后将通过安装程序静默升级。";
      label = failure ? "重试下载" : "下载更新";
      pillText = "新版 v" + state.version;
      sidebarHint = "有新版本";
      break;
    case "connecting":
      statusText = "正在连接更新服务器…";
      label = "正在连接…";
      pillText = "正在下载…";
      sidebarHint = "正在下载";
      break;
    case "downloading": {
      const pct = state.totalBytes > 0 ? Math.floor(100 * state.receivedBytes / state.totalBytes) : 0;
      statusText = "正在下载 v" + state.version + " 安装包…";
      label = "正在下载…";
      pillText = `下载中 ${pct}%`;
      sidebarHint = `下载 ${pct}%`;
      break;
    }
    case "verifying":
      statusText = "正在校验安装包签名与哈希…";
      label = "正在校验…";
      pillText = "校验中…";
      sidebarHint = "正在校验";
      break;
    case "ready":
      statusText = "v" + state.version + " 安装包已校验完成，点击后将关闭邻桌并自动安装新版。";
      label = failure ? "重试安装" : "立即安装更新";
      pillText = "安装 v" + state.version;
      sidebarHint = "可安装";
      break;
    case "installing":
      statusText = "正在启动安装程序并退出邻桌…";
      label = "正在启动…";
      pillText = "正在安装…";
      sidebarHint = "正在安装";
      break;
    case "error":
      statusText = "检查更新失败，可重试或前往官网手动下载。";
      label = "重新检查";
      sidebarHint = "检查失败";
      break;
  }

  const installBlocked = phase === "ready" && sessionBusy;
  setText(message, installBlocked ? statusText + "（请先结束当前远控会话）" : statusText);
  setText(actionButton, label);
  actionButton.hidden = unconfigured;
  actionButton.disabled = Boolean(pendingAction) || busyStates.has(phase) || installBlocked;

  if (notesBox) {
    const notes = typeof state.notes === "string" ? state.notes.trim() : "";
    notesBox.hidden = !notes;
    setText(notesBox, notes);
  }

  if (revealButton) {
    revealButton.hidden = !state.canReveal || (phase !== "ready" && phase !== "installing");
  }

  if (updatePill) {
    updatePill.hidden = !pillText;
    setText(updatePillText, pillText);
  }
  if (sidebarUpdateHint) {
    setText(sidebarUpdateHint, sidebarHint);
  }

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

export function initializeUpdates(desktopKey, onOpenSettings) {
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
  revealButton?.addEventListener("click", () => {
    void request("reveal");
  });
  manualDownloadButton?.addEventListener("click", () => {
    void request("open-downloads");
  });
  updatePill?.addEventListener("click", () => onOpenSettings?.());
  sidebarVersionBtn?.addEventListener("click", () => onOpenSettings?.());

  function refresh() {
    if (!home.hidden && !document.hidden) {
      void request("status");
    }
  }
  const timer = setInterval(refresh, 500);
  window.addEventListener("pagehide", () => clearInterval(timer), { once: true });
  void request("status");
}
