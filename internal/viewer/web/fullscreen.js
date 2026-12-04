const screen = document.querySelector("#screen");
const fullscreenTools = document.querySelector("#fullscreen-tools");
const exitButton = document.querySelector("#exit-fullscreen");
const clipboardTools = document.querySelector("#clipboard-tools");
const clipboardSlot = document.querySelector("#clipboard-slot");
const fileSlot = document.querySelector("#file-slot");
const audioButton = document.querySelector("#audio-toggle");
const downloadButton = document.querySelector("#file-download");
const targetFileSlot = document.querySelector("#target-file-slot");
const targetFileFeedback = document.querySelector("#target-file-feedback");
const titlebar = document.querySelector(".topbar");
const sessionBar = document.querySelector("#session-bar");
const footer = document.querySelector(".remote-toolbar");

export function makeFullscreen({ canCapture, capture, release, onError }) {
  let requested = false;
  let transitioning = false;
  let documentFullscreen = false;
  let nativeFullscreen = false;

  function show(mode) {
    if (mode) {
      document.body.dataset.fullscreen = mode;
      fullscreenTools.prepend(clipboardTools);
      fullscreenTools.prepend(fileSlot);
      fullscreenTools.prepend(audioButton);
      fullscreenTools.prepend(downloadButton);
      fullscreenTools.prepend(targetFileSlot);
      screen.append(targetFileFeedback);
    } else {
      delete document.body.dataset.fullscreen;
      clipboardSlot.prepend(clipboardTools);
      footer.insertBefore(fileSlot, document.querySelector("#fullscreen"));
      footer.insertBefore(audioButton, document.querySelector("#fullscreen"));
      footer.insertBefore(downloadButton, document.querySelector("#fullscreen"));
      titlebar.insertBefore(targetFileSlot, sessionBar);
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
