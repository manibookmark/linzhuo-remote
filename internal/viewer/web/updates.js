const panel = document.querySelector("#software-update");
const version = document.querySelector("#software-version");
const message = document.querySelector("#update-status");
const actionButton = document.querySelector("#update-action");

const loadingStates = new Set(["checking", "downloading", "installing"]);
const installStates = new Set(["available", "ready"]);
let state;
let pending = false;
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
  panel.dataset.error = String(state.state === "error");
  setText(version, state.currentVersion ? "版本 " + state.currentVersion : "");

  let label = "检查更新";
  let statusText = "";
  switch (state.state) {
    case "checking": label = "正在检查…"; break;
    case "current": statusText = "已是最新版本"; break;
    case "available": statusText = "发现新版本 " + state.version; label = "下载更新"; break;
    case "downloading": label = "正在下载…"; break;
    case "ready": statusText = "已下载 " + state.version; label = "重启安装"; break;
    case "installing": label = "正在重启…"; break;
    case "error": statusText = state.message || "更新失败，请重试"; break;
  }
  const installBlocked = installStates.has(state.state) && sessionBusy;
  setText(message, installBlocked ? statusText + "，请先结束远程会话" : statusText);
  setText(actionButton, label);
  actionButton.disabled = pending || loadingStates.has(state.state) || installBlocked;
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

  async function request(action) {
    if (pending) {
      return;
    }
    pending = true;
    render();
    try {
      state = await window.linzhuoUpdate(action, desktopKey);
    } catch (error) {
      const description = typeof error === "string" ? error : error?.message;
      state = { ...state, state: "error", message: description || "检查或安装更新失败，请重试" };
    } finally {
      pending = false;
      render();
    }
  }

  actionButton.addEventListener("click", () => {
    const install = installStates.has(state?.state);
    if (!actionButton.disabled && !(install && sessionBusy)) {
      void request(install ? "install" : "check");
    }
  });
  function refresh() {
    if (!home.hidden && !document.hidden) {
      void request("status");
    }
  }
  const timer = setInterval(refresh, 1200);
  window.addEventListener("pagehide", () => clearInterval(timer), { once: true });
  void request("status");
}
