import { initializeDesktop, setViewerActive } from "./host.js";
import {
  attachClipboard, clipboardMessage, clipboardReading, clipboardShortcut,
  performClipboard, readyClipboard,
} from "./clipboard.js";
import { attachFiles, updateFiles } from "./files.js";
import { attachInbox, updateInbox } from "./file-inbox.js";
import { attachAudio, audioError, receiveAudio, updateAudio } from "./audio.js";
import { makeFullscreen } from "./fullscreen.js";

const workspace = document.querySelector("#workspace");
const form = document.querySelector("#connection-form");
const inviteField = document.querySelector("#invite");
const presetField = document.querySelector("#preset");
const connectButton = document.querySelector("#connect");
const disconnectButton = document.querySelector("#disconnect");
const sessionBar = document.querySelector("#session-bar");
const errorMessage = document.querySelector("#error");
const status = document.querySelector("#status");
const remote = document.querySelector("#remote");
const screen = document.querySelector("#screen");
const picture = document.querySelector("#picture");
const video = document.querySelector("#video");
const loading = document.querySelector("#loading");
const fullscreenButton = document.querySelector("#fullscreen");
const inputHint = document.querySelector("#input-hint");
const stats = document.querySelector("#stats");

let active = null;
let captured = false;
let moveFrame = 0;
let pendingMove = null;
let dragPointer = null;
const pressedKeys = new Set();
const pressedButtons = new Set();
const physicalControls = new Set();
const controlKeys = new Set(["ControlLeft", "ControlRight"]);
const mouseButtons = [[0, 1], [1, 4], [2, 2]];
const fullscreen = makeFullscreen({
  canCapture,
  capture: captureInput,
  release: releaseInput,
  onError: (message) => showStatus(message, Boolean(active?.hasFrame)),
});

function showStatus(label, live = false) {
  status.textContent = label;
  status.dataset.live = String(live);
}

function showError(message = "") {
  errorMessage.textContent = message;
  errorMessage.hidden = !message;
}

function updateInputHint() {
  picture.dataset.captured = String(captured);
  inputHint.textContent = captured
    ? "键鼠已连接，按 F8 释放"
    : "点击画面后即可操作键鼠";
}

function setNativeKeyboardHook(enabled) {
  if (typeof window.lanremoteKeyboardHook === "function") {
    void Promise.resolve(window.lanremoteKeyboardHook(Boolean(enabled))).catch(() => {});
  }
}

function captureInput() {
  if (canCapture()) {
    screen.focus({ preventScroll: true });
    captured = true;
    setNativeKeyboardHook(true);
    updateInputHint();
  }
}

function sizePicture() {
  const { width, height } = screen.getBoundingClientRect();
  if (!width || !height || !video.videoWidth || !video.videoHeight) {
    picture.hidden = true;
    return;
  }
  const scale = Math.min(width / video.videoWidth, height / video.videoHeight);
  picture.style.width = video.videoWidth * scale + "px";
  picture.style.height = video.videoHeight * scale + "px";
  picture.hidden = false;
}

function waitForIce(peer, signal) {
  if (signal.aborted) {
    return Promise.reject(signal.reason);
  }
  if (peer.iceGatheringState === "complete") {
    return Promise.resolve();
  }
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => settle(new Error("收集局域网连接地址超时")), 6000);

    function settle(error) {
      clearTimeout(timeout);
      peer.removeEventListener("icegatheringstatechange", check);
      signal.removeEventListener("abort", abort);
      if (error) {
        reject(error);
      } else {
        resolve();
      }
    }

    function check() {
      if (peer.iceGatheringState === "complete") {
        settle();
      }
    }

    function abort() {
      settle(signal.reason);
    }

    peer.addEventListener("icegatheringstatechange", check);
    signal.addEventListener("abort", abort, { once: true });
    check();
  });
}

function postDisconnect(session) {
  if (session.id) {
    void fetch("/api/disconnect", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      keepalive: true,
      body: JSON.stringify({ invite: session.invite, session: session.id }),
    }).catch(() => {});
  }
}

function endSession(session, message = "", focus = true) {
  if (active !== session) {
    return;
  }
  releaseInput();
  active = null;
  attachClipboard(null);
  attachFiles(null);
  attachInbox(null);
  attachAudio(null);
  clearTimeout(session.setupTimer);
  clearTimeout(session.recoveryTimer);
  clearInterval(session.statsTimer);
  session.abort.abort();
  session.peer.close();
  postDisconnect(session);

  void fullscreen.leave();
  video.srcObject = null;
  picture.hidden = true;
  remote.hidden = true;
  stats.hidden = true;
  stats.textContent = "";
  loading.hidden = false;
  fullscreenButton.disabled = true;
  workspace.hidden = false;
  delete document.body.dataset.remote;
  setViewerActive(false);
  sessionBar.hidden = true;
  disconnectButton.hidden = true;
  inviteField.disabled = false;
  presetField.disabled = false;
  connectButton.disabled = false;
  showStatus("未连接");
  showError(message);
  if (focus) {
    const next = document.querySelector(".device-card:not(:disabled)") || inviteField;
    next?.focus();
  }
}

function enableInputWhenReady(session) {
  if (active !== session || !session.hasFrame || session.control.readyState !== "open") {
    return;
  }
  clearTimeout(session.setupTimer);
  loading.hidden = true;
  fullscreenButton.disabled = !fullscreen.available();
  disconnectButton.textContent = "断开";
  showStatus("已连接", true);
  readyClipboard(session.control);
  updateFiles(session, { ready: true });
  updateInbox(session, { ready: true });
  updateAudio(session, { ready: true });
  if (!session.statsTimer) {
    session.statsTimer = setInterval(() => void updateStats(session), 1500);
  }
  if (!captured && document.hasFocus()) {
    captureInput();
  }
}

async function updateStats(session) {
  let report;
  try {
    report = await session.peer.getStats();
  } catch {
    return;
  }
  if (active !== session || !session.hasFrame) {
    return;
  }

  const inbound = [...report.values()].find((entry) =>
    entry.type === "inbound-rtp" && (entry.kind === "video" || entry.mediaType === "video")
  );
  const transport = [...report.values()].find((entry) =>
    entry.type === "transport" && entry.selectedCandidatePairId
  );
  const pair = transport ? report.get(transport.selectedCandidatePairId) : undefined;
  const values = [video.videoWidth + " × " + video.videoHeight];
  if (Number.isFinite(inbound?.framesPerSecond)) {
    values.push(Math.round(inbound.framesPerSecond) + " 帧/秒");
  }
  if (Number.isFinite(pair?.currentRoundTripTime)) {
    values.push("往返 " + Math.round(pair.currentRoundTripTime * 1000) + " ms");
  }
  stats.textContent = values.join(" · ");
  stats.hidden = false;
}

function monitorSession(session) {
  session.peer.addEventListener("connectionstatechange", () => {
    if (active !== session) {
      return;
    }
    clearTimeout(session.recoveryTimer);
    switch (session.peer.connectionState) {
      case "connected":
        showStatus(session.hasFrame ? "已连接" : "等待画面", session.hasFrame);
        if (session.hasFrame) {
          enableInputWhenReady(session);
        }
        break;
      case "disconnected":
        releaseInput();
        readyClipboard(session.control, false);
        updateFiles(session, { ready: false });
        updateInbox(session, { ready: false });
        updateAudio(session, { ready: false });
        showStatus("连接中断，等待恢复");
        session.recoveryTimer = setTimeout(() => endSession(session, "连接已中断，请重新连接"), 5000);
        break;
      case "failed":
        endSession(session, "远程连接未建立。请确认两台电脑在同一局域网，并检查主机防火墙");
        break;
      case "closed":
        endSession(session, "远程连接已关闭");
        break;
    }
  });

  session.peer.addEventListener("track", (event) => {
    if (active !== session) {
      return;
    }
    if (event.track.kind === "audio") {
      receiveAudio(session, event.track);
    } else if (event.track.kind === "video") {
      session.stream = new MediaStream([event.track]);
      video.srcObject = session.stream;
      void video.play().catch(() => {});
    }
  });

  session.control.addEventListener("open", () => enableInputWhenReady(session));
  session.control.addEventListener("close", () => endSession(session, "被控电脑已断开连接"));
  session.control.addEventListener("message", (event) => {
    if (active !== session || typeof event.data !== "string" || event.data.length > 60 * 1024) {
      return;
    }
    try {
      const message = JSON.parse(event.data);
      if (message.type === "error" && typeof message.message === "string") {
        endSession(session, message.message);
      } else if (message.type === "audio-error") {
        audioError(session, message.message);
      } else if (message.type === "capabilities" || message.type === "clipboard-result") {
        if (message.type === "capabilities") {
          session.positionedWheel = message.positionedWheel === true;
          updateFiles(session, { supported: message.files === true });
          updateInbox(session, { supported: message.fileReceive === true });
          updateAudio(session, { supported: message.audio === true });
        }
        clipboardMessage(session.control, message, event.data);
      }
    } catch {
      // Unknown control messages are ignored.
    }
  });
}

async function connect(invite, preset) {
  if (!globalThis.RTCPeerConnection) {
    throw new Error("此浏览器无法使用 WebRTC，请用最新版 Chrome、Edge 或 Safari 打开");
  }

  const peer = new RTCPeerConnection({ iceServers: [], bundlePolicy: "max-bundle" });
  const session = {
    peer,
    invite,
    abort: new AbortController(),
    control: peer.createDataChannel("control"),
    pointer: peer.createDataChannel("pointer", { ordered: false, maxRetransmits: 0 }),
    sequence: 0,
    lastControlSequence: 0,
  };

  active = session;
  attachClipboard(session.control, session);
  attachFiles(session);
  attachInbox(session);
  attachAudio(session);
  monitorSession(session);
  session.setupTimer = setTimeout(() => endSession(session, "建立连接或等待远程画面超时"), 25000);
  showError();
  showStatus("正在连接");
  setViewerActive(true);
  sessionBar.hidden = false;
  disconnectButton.textContent = "取消";
  disconnectButton.hidden = false;
  inviteField.disabled = true;
  presetField.disabled = true;
  connectButton.disabled = true;

  try {
    const transceiver = peer.addTransceiver("video", { direction: "recvonly" });
    peer.addTransceiver("audio", { direction: "recvonly" });
    const capabilities = globalThis.RTCRtpReceiver?.getCapabilities?.("video");
    if (capabilities && transceiver.setCodecPreferences) {
      const codecs = capabilities.codecs.filter((codec) => codec.mimeType.toLowerCase() === "video/h264");
      if (!codecs.length) {
        throw new Error("当前浏览器没有 H.264 解码能力，请换用 Chrome、Edge 或 Safari");
      }
      transceiver.setCodecPreferences(codecs);
    }

    await peer.setLocalDescription(await peer.createOffer());
    await waitForIce(peer, session.abort.signal);
    const response = await fetch("/api/connect", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      signal: session.abort.signal,
      body: JSON.stringify({ invite, preset, offer: peer.localDescription }),
    });
    const result = await response.json();
    if (!response.ok) {
      throw new Error(result.error || "被控电脑拒绝了连接");
    }

    session.id = result.session;
    if (active !== session) {
      postDisconnect(session);
      return;
    }

    workspace.hidden = true;
    document.body.dataset.remote = "true";
    remote.hidden = false;
    await peer.setRemoteDescription(result.answer);
  } catch (error) {
    endSession(session, error instanceof Error ? error.message : "连接失败");
  }
}

function send(channel, message) {
  if (channel?.readyState !== "open") {
    return false;
  }
  try {
    channel.send(JSON.stringify(message));
    return true;
  } catch {
    return false;
  }
}

function releaseInput() {
  discardMove();
  releasePointer();
  if (captured) {
    send(active?.control, { type: "release" });
  }
  captured = false;
  setNativeKeyboardHook(false);
  pressedKeys.clear();
  pressedButtons.clear();
  physicalControls.clear();
  updateInputHint();
}

function canCapture() {
  return active?.hasFrame && active.peer.connectionState === "connected"
    && active.control.readyState === "open";
}

function getPosition(event, clamp = false) {
  const bounds = picture.getBoundingClientRect();
  if (!bounds.width || !bounds.height) {
    return null;
  }
  const x = (event.clientX - bounds.left) / bounds.width;
  const y = (event.clientY - bounds.top) / bounds.height;
  if (!clamp && (x < 0 || x > 1 || y < 0 || y > 1)) {
    return null;
  }
  return { x: Math.min(1, Math.max(0, x)), y: Math.min(1, Math.max(0, y)) };
}

function sendPosition(type, position, fields = {}, reliable = false) {
  if (!active || !position) {
    return false;
  }
  const usePointer = type === "move" && !reliable
    && active.pointer.readyState === "open";
  const channel = usePointer ? active.pointer : active.control;
  if (type === "move" && channel.bufferedAmount > 8192) {
    return false;
  }
  const seq = ++active.sequence;
  const message = { type, ...position, ...fields, seq };
  if (usePointer) {
    message.afterControl = active.lastControlSequence;
  }
  const sent = send(channel, message);
  if (sent && !usePointer) {
    active.lastControlSequence = seq;
  }
  return sent;
}

function discardMove() {
  cancelAnimationFrame(moveFrame);
  moveFrame = 0;
  pendingMove = null;
}

function flushDrag() {
  if (pendingMove && pressedButtons.size) {
    sendPosition("move", pendingMove, {}, true);
  }
  discardMove();
}

function releasePointer() {
  const id = dragPointer;
  dragPointer = null;
  if (id !== null && screen.hasPointerCapture(id)) {
    screen.releasePointerCapture(id);
  }
}

function synchronizeButtons(buttons, position) {
  let moved = false;
  for (const [button, mask] of mouseButtons) {
    const down = Boolean(buttons & mask);
    if (down === pressedButtons.has(button) || (down && clipboardReading())) {
      continue;
    }
    if (!moved) {
      flushDrag();
      moved = true;
    }
    if (!sendPosition("button", position, { button, down }, true)) {
      releaseInput();
      return;
    }
    if (down) {
      pressedButtons.add(button);
    } else {
      pressedButtons.delete(button);
    }
  }
}

function viewerControl(target) {
  return target instanceof Element && target.closest("[data-viewer-ui]");
}

function changeKey(code, down) {
  if (send(active?.control, { type: "key", code, down })) {
    if (down) {
      pressedKeys.add(code);
    } else {
      pressedKeys.delete(code);
    }
  }
}

form.addEventListener("submit", (event) => {
  event.preventDefault();
  const invite = inviteField.value.trim();
  try {
    const url = new URL(invite);
    if (url.protocol !== "lanremote:") {
      throw new Error();
    }
  } catch {
    showError("请粘贴被控电脑显示的完整配对链接");
    return;
  }
  if (!active) {
    void connect(invite, presetField.value).catch((error) => showError(error.message));
  }
});

disconnectButton.addEventListener("click", () => {
  if (active) {
    endSession(active);
  }
});

video.addEventListener("playing", () => {
  if (active?.stream && video.srcObject === active.stream) {
    active.hasFrame = true;
    sizePicture();
    enableInputWhenReady(active);
  }
});
video.addEventListener("resize", sizePicture);
new ResizeObserver(sizePicture).observe(screen);

fullscreenButton.addEventListener("click", () => void fullscreen.enter());

screen.addEventListener("pointerdown", (event) => {
  if (!canCapture() || event.pointerType !== "mouse" || !event.isPrimary || viewerControl(event.target)
      || !mouseButtons.some(([button]) => button === event.button)) {
    return;
  }
  const position = getPosition(event);
  if (!position) {
    return;
  }
  event.preventDefault();
  if (!clipboardReading()) {
    captureInput();
    dragPointer = event.pointerId;
    screen.setPointerCapture(event.pointerId);
    synchronizeButtons(event.buttons, position);
  }
});

window.addEventListener("pointermove", (event) => {
  if (!captured || event.pointerType !== "mouse" || !event.isPrimary) {
    return;
  }
  const dragging = dragPointer === event.pointerId;
  if (!dragging && (viewerControl(event.target) || clipboardReading())) {
    return;
  }
  pendingMove = getPosition(event, dragging);
  if (dragging && pendingMove) {
    const position = pendingMove;
    synchronizeButtons(event.buttons, position);
    if (!pressedButtons.size) {
      releasePointer();
    }
    if (!captured) {
      return;
    }
    pendingMove = position;
  }
  if (!moveFrame) {
    moveFrame = requestAnimationFrame(() => {
      moveFrame = 0;
      sendPosition("move", pendingMove, {}, Boolean(pressedButtons.size));
      pendingMove = null;
    });
  }
});

window.addEventListener("pointerup", (event) => {
  if (event.pointerId !== dragPointer) {
    return;
  }
  synchronizeButtons(event.buttons, getPosition(event, true));
  if (!pressedButtons.size) {
    releasePointer();
  }
  event.preventDefault();
});

function cancelPointer(event) {
  if (event.pointerId === dragPointer) {
    releaseInput();
  }
}

screen.addEventListener("pointercancel", cancelPointer);
screen.addEventListener("lostpointercapture", cancelPointer);
for (const type of ["contextmenu", "auxclick"]) {
  screen.addEventListener(type, (event) => {
    if (!viewerControl(event.target) && getPosition(event)) {
      event.preventDefault();
    }
  });
}

screen.addEventListener("wheel", (event) => {
  const position = getPosition(event);
  if (!captured || !position || viewerControl(event.target)) {
    return;
  }
  event.preventDefault();
  if (clipboardReading()) {
    return;
  }
  const scale = [1, 16, screen.clientHeight][event.deltaMode] || 1;
  const delta = { deltaX: event.deltaX * scale, deltaY: event.deltaY * scale };
  flushDrag();
  if (active.positionedWheel) {
    sendPosition("wheel", position, delta, true);
  } else if (sendPosition("move", position, {}, true)) {
    send(active.control, { type: "wheel", ...delta });
  }
}, { passive: false });

window.__linzhuoNativeKey = (code, down) => {
  if (!captured || !code || clipboardReading()) {
    return;
  }
  if (down) {
    if (!pressedKeys.has(code)) {
      changeKey(code, true);
    }
  } else if (pressedKeys.has(code)) {
    changeKey(code, false);
  }
};

function isEditableTarget(target) {
  return target instanceof Element && Boolean(target.closest("input, textarea, select, [contenteditable]"));
}

window.addEventListener("keydown", (event) => {
  const { code } = event;
  if (code === "F11" && (canCapture() || fullscreen.active)) {
    event.preventDefault();
    if (!event.repeat) {
      void (fullscreen.active ? fullscreen.leave() : fullscreen.enter());
    }
    return;
  }
  if (code === "F8" && (captured || fullscreen.active)) {
    event.preventDefault();
    if (fullscreen.active) {
      void fullscreen.leave();
    } else {
      releaseInput();
    }
    return;
  }
  if (!captured || !code || isEditableTarget(event.target)) {
    return;
  }
  event.preventDefault();
  if (controlKeys.has(code)) {
    physicalControls.add(code);
  }
  const shortcut = clipboardShortcut(event);
  if (shortcut) {
    if (!event.repeat) {
      for (const control of physicalControls) {
        if (pressedKeys.has(control)) {
          changeKey(control, false);
        }
      }
      void performClipboard(shortcut);
    }
    return;
  }
  if (clipboardReading()) {
    return;
  }
  if (event.ctrlKey && !controlKeys.has(code)) {
    for (const control of physicalControls) {
      if (!pressedKeys.has(control)) {
        changeKey(control, true);
      }
    }
  }
  if (!pressedKeys.has(code) || (event.repeat && !event.ctrlKey && !event.altKey && !event.metaKey)) {
    changeKey(code, true);
  }
});

window.addEventListener("keyup", (event) => {
  physicalControls.delete(event.code);
  if (pressedKeys.has(event.code)) {
    changeKey(event.code, false);
    event.preventDefault();
  }
});

screen.addEventListener("blur", releaseInput);
window.addEventListener("blur", releaseInput);
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    releaseInput();
  }
});
window.addEventListener("pagehide", () => {
  if (active) {
    endSession(active, "", false);
  }
});

initializeDesktop((invite) => connect(invite, presetField.value));
