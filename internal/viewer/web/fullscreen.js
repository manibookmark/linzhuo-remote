const screen = document.querySelector("#screen");
const enterButton = document.querySelector("#fullscreen");
const exitButton = document.querySelector("#exit-fullscreen");
const hud = document.querySelector("#remote-hud");
const hudCollapse = document.querySelector("#hud-collapse");
const hudHotzone = document.querySelector("#hud-hotzone");
const targetFileFeedback = document.querySelector("#target-file-feedback");

export function makeFullscreen({ canCapture, capture, release, onError }) {
  let requested = false;
  let transitioning = false;
  let documentFullscreen = false;
  let nativeFullscreen = false;
  let autoHide = false;
  let hideTimer = 0;

  function setAutoHide(enabled) {
    autoHide = enabled;
    clearTimeout(hideTimer);
    if (enabled) {
      hud.dataset.autohide = "true";
      delete hud.dataset.peek;
      if (hudHotzone) {
        hudHotzone.hidden = false;
      }
      if (hudCollapse) {
        hudCollapse.textContent = "▼";
        hudCollapse.title = "固定显示工具栏";
      }
    } else {
      delete hud.dataset.autohide;
      delete hud.dataset.peek;
      if (hudHotzone) {
        hudHotzone.hidden = true;
      }
      if (hudCollapse) {
        hudCollapse.textContent = "▲";
        hudCollapse.title = "收起（鼠标移至顶部自动显示）";
      }
    }
  }

  function peekHud() {
    if (!autoHide) {
      return;
    }
    clearTimeout(hideTimer);
    hud.dataset.peek = "true";
  }

  function scheduleHideHud() {
    if (!autoHide) {
      return;
    }
    clearTimeout(hideTimer);
    hideTimer = setTimeout(() => {
      if (autoHide) {
        delete hud.dataset.peek;
      }
    }, 450);
  }

  function show(mode) {
    if (mode) {
      document.body.dataset.fullscreen = mode;
      enterButton.hidden = true;
      exitButton.hidden = false;
      screen.append(targetFileFeedback);
    } else {
      delete document.body.dataset.fullscreen;
      enterButton.hidden = false;
      exitButton.hidden = true;
      document.body.append(targetFileFeedback);
    }
  }

  async function restoreWindow() {
    if (document.fullscreenElement === screen) {
      try {
        await document.exitFullscreen();
      } catch {
        onError("无法退出浏览器全屏，请按 Esc 重试");
        return false;
      }
    }
    if (nativeFullscreen) {
      try {
        if (await window.lanremoteFullscreen(false) !== true) {
          throw new Error();
        }
        nativeFullscreen = false;
      } catch {
        onError("无法还原窗口，请再次尝试退出全屏");
        return false;
      }
    }
    return true;
  }

  async function finishLeaving() {
    if (await restoreWindow()) {
      show("");
    } else {
      requested = true;
      show(document.fullscreenElement === screen ? "document" : "native");
    }
  }

  async function leave() {
    if (!requested && !nativeFullscreen && document.fullscreenElement !== screen) {
      return;
    }
    requested = false;
    release();
    if (!transitioning) {
      transitioning = true;
      try {
        await finishLeaving();
      } finally {
        transitioning = false;
      }
    }
  }

  async function enter() {
    if (requested || transitioning || !canCapture()) {
      return;
    }
    requested = true;
    transitioning = true;
    release();
    try {
      if (typeof screen.requestFullscreen === "function") {
        try {
          await screen.requestFullscreen();
        } catch {
          // The desktop shell can still fill the monitor.
        }
      }
      if (requested && typeof window.lanremoteFullscreen === "function") {
        nativeFullscreen = await window.lanremoteFullscreen(true) === true;
        if (!nativeFullscreen) {
          throw new Error("系统未能进入全屏");
        }
      }
      if (requested) {
        const mode = document.fullscreenElement === screen ? "document" : nativeFullscreen && "native";
        if (!mode) {
          throw new Error("当前环境无法进入全屏");
        }
        show(mode);
        capture();
      }
    } catch (error) {
      requested = false;
      onError(error instanceof Error && error.message ? error.message : "无法进入全屏");
    } finally {
      if (!requested) {
        await finishLeaving();
      }
      transitioning = false;
    }
  }

  hudCollapse?.addEventListener("click", () => {
    setAutoHide(!autoHide);
  });
  hudHotzone?.addEventListener("pointerenter", peekHud);
  hud?.addEventListener("pointerenter", peekHud);
  hud?.addEventListener("pointerleave", scheduleHideHud);
  screen.addEventListener("pointermove", (event) => {
    if (!autoHide) {
      return;
    }
    const rect = screen.getBoundingClientRect();
    if (event.clientY - rect.top <= 8) {
      peekHud();
    } else if (hud.dataset.peek === "true" && !event.target.closest("#remote-hud")) {
      scheduleHideHud();
    }
  });

  document.addEventListener("fullscreenchange", () => {
    const fullscreen = document.fullscreenElement === screen;
    if (!fullscreen && documentFullscreen) {
      documentFullscreen = false;
      void leave();
    } else {
      documentFullscreen = fullscreen;
    }
  });
  exitButton.addEventListener("click", () => void leave());
  return {
    get active() { return requested; },
    enter,
    leave,
    available: () => typeof screen.requestFullscreen === "function"
      || typeof window.lanremoteFullscreen === "function",
  };
}
