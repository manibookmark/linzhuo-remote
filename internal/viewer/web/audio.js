import { logClient } from "./logs.js";

const button = document.querySelector("#audio-toggle");
const feedback = document.querySelector("#audio-feedback");

const VOICE_KEY = "linzhuo.voiceInput.v3";

const contexts = new WeakMap();
let activeAudio = null;
let feedbackTimer = 0;
let stateListener = null;

// Remote voice input is on by default like dedicated remote desktop tools; the
// controller microphone only feeds the visible session and is released when
// the user turns it off (Ctrl+Alt+M) or no session is shown.
let voiceEnabled = loadVoicePreference();
let sourceMicTrack = null;
let micOwner = null;
let micQueue = Promise.resolve();

function loadVoicePreference() {
  try {
    return localStorage.getItem(VOICE_KEY) !== "off";
  } catch {
    return true;
  }
}

function saveVoicePreference(enabled) {
  try {
    localStorage.setItem(VOICE_KEY, enabled ? "on" : "off");
  } catch {
    // Ignore unavailable storage.
  }
}

function show(message = "") {
  if (!feedback) {
    return;
  }
  clearTimeout(feedbackTimer);
  feedback.textContent = message;
  feedback.hidden = !message;
  if (message) {
    feedbackTimer = setTimeout(() => show(), 7000);
  }
}

function notify(session = activeAudio?.session) {
  stateListener?.(session || null);
}

function render() {
  if (!button) {
    return;
  }
  const enabled = Boolean(activeAudio?.enabled);
  button.hidden = !activeAudio?.ready || !activeAudio.supported;
  button.setAttribute("aria-pressed", String(enabled));
  button.textContent = enabled ? "声音已开" : "声音已关";
}

function sendControl(context, type) {
  const channel = context.session.control;
  if (channel?.readyState !== "open") {
    return false;
  }
  try {
    channel.send(JSON.stringify({ type }));
    return true;
  } catch {
    return false;
  }
}

function send(context, enabled) {
  return sendControl(context, enabled ? "audio-start" : "audio-stop");
}

function pausePlayer(context) {
  context.player.muted = true;
  context.player.pause();
}

function playPlayer(context) {
  if (!context.player.srcObject) {
    return;
  }
  const revision = context.revision;
  void context.player.play().catch(() => {
    if (context.revision === revision && context.enabled) {
      setSessionAudio(context, false, false);
      if (activeAudio === context) {
        show("点击画面后将自动开启远端声音");
      }
    }
  });
}

function setSessionAudio(context, enabled, userInitiated = false) {
  if (!context) {
    return;
  }
  if (userInitiated) {
    context.manualMute = !enabled;
  }
  if (enabled && (!context.ready || !context.supported)) {
    return;
  }
  if (context.enabled === enabled) {
    if (enabled) {
      context.player.muted = false;
      playPlayer(context);
    }
    if (activeAudio === context) {
      render();
    }
    return;
  }
  if (!send(context, enabled)) {
    context.enabled = false;
    pausePlayer(context);
    if (activeAudio === context) {
      render();
      if (userInitiated) {
        show("当前连接无法切换声音");
      }
    }
    return;
  }
  context.enabled = enabled;
  context.revision++;
  if (enabled) {
    context.player.muted = false;
    playPlayer(context);
  } else {
    pausePlayer(context);
  }
  if (activeAudio === context) {
    render();
  }
}

// ---------- Controller microphone (remote voice input) ----------

function micTarget() {
  const ctx = activeAudio;
  if (!voiceEnabled || !ctx || document.hidden) {
    return null;
  }
  if (!ctx.ready || !ctx.micSupported || ctx.micPausedError || !ctx.micSender || !contexts.has(ctx.session)) {
    return null;
  }
  return ctx;
}

function micErrorText(error) {
  const name = error?.name || "";
  if (name === "NotFoundError" || name === "DevicesNotFoundError") {
    return "未检测到本机麦克风，无法向对方输入语音";
  }
  if (name === "NotAllowedError" || name === "PermissionDeniedError") {
    return "本机未允许麦克风权限，请在 Windows 隐私设置中允许后重试";
  }
  if (name === "NotReadableError" || name === "TrackStartError") {
    return "本机麦克风正被其他程序独占，暂无法输入语音";
  }
  return "无法打开本机麦克风，暂无法向对方输入语音";
}

async function openSourceMic() {
  if (sourceMicTrack?.readyState === "live") {
    return sourceMicTrack;
  }
  sourceMicTrack = null;
  if (!navigator.mediaDevices?.getUserMedia) {
    throw new Error("当前环境不支持麦克风采集");
  }
  let timer = 0;
  const request = navigator.mediaDevices.getUserMedia({
    audio: {
      // Echo cancellation and noise suppression stay on; automatic gain is
      // off because it amplifies speaker leakage into a howling loop when
      // the two computers sit next to each other.
      echoCancellation: true,
      noiseSuppression: true,
      autoGainControl: false,
      channelCount: 1,
    },
    video: false,
  });
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => {
      const error = new Error("获取本机麦克风超时，暂无法输入语音");
      error.linzhuo = true;
      reject(error);
    }, 4000);
  });
  let stream;
  try {
    stream = await Promise.race([request, timeout]);
  } catch (error) {
    void request.then((late) => late.getTracks().forEach((t) => t.stop())).catch(() => {});
    throw new Error(error?.linzhuo ? error.message : micErrorText(error));
  } finally {
    clearTimeout(timer);
  }
  const [track] = stream.getAudioTracks();
  if (!track) {
    throw new Error("未检测到本机麦克风，无法向对方输入语音");
  }
  track.addEventListener("ended", () => {
    if (sourceMicTrack === track) {
      sourceMicTrack = null;
      requestMicSync();
    }
  }, { once: true });
  sourceMicTrack = track;
  return track;
}

function releaseSourceMic() {
  if (sourceMicTrack) {
    try {
      sourceMicTrack.stop();
    } catch {
      // Ignore stop errors.
    }
    sourceMicTrack = null;
  }
}

async function detachMic(ctx) {
  if (!ctx) {
    return;
  }
  if (ctx.micEnabled) {
    sendControl(ctx, "mic-stop");
    ctx.micEnabled = false;
  }
  try {
    await ctx.micSender?.replaceTrack(null);
  } catch {
    // The peer may already be closed.
  }
  if (micOwner === ctx) {
    micOwner = null;
  }
  notify(ctx.session);
}

async function syncMicOnce() {
  const target = micTarget();
  if (micOwner && micOwner !== target) {
    await detachMic(micOwner);
  }
  if (!target) {
    releaseSourceMic();
    notify();
    return;
  }
  if (micOwner === target && target.micEnabled && sourceMicTrack?.readyState === "live") {
    return;
  }
  let track;
  try {
    track = await openSourceMic();
  } catch (error) {
    voiceEnabled = false;
    const msg = error instanceof Error && error.message ? error.message : "无法打开本机麦克风";
    logClient("mic", `openSourceMic failed: ${msg}`, target.session?.name || "", "error");
    show(msg);
    notify();
    return;
  }
  if (micTarget() !== target) {
    // The user switched sessions or turned voice off while the mic opened.
    requestMicSync();
    return;
  }
  try {
    await target.micSender.replaceTrack(track);
  } catch {
    show("当前连接无法发送麦克风语音，请重新连接后再试");
    return;
  }
  track.enabled = true;
  micOwner = target;
  if (!target.micEnabled && sendControl(target, "mic-start")) {
    target.micEnabled = true;
  }
  notify(target.session);
}

function requestMicSync() {
  micQueue = micQueue.then(syncMicOnce).catch(() => {});
  return micQueue;
}

export function voiceInputEnabled() {
  return voiceEnabled;
}

export function setVoiceInput(enabled) {
  voiceEnabled = Boolean(enabled);
  saveVoicePreference(voiceEnabled);
  if (voiceEnabled && activeAudio) {
    activeAudio.micPausedError = false;
  }
  if (voiceEnabled && activeAudio?.ready && !activeAudio.micSupported) {
    show(activeAudio.micProblem || "对方电脑暂不支持语音输入：需要在对方电脑安装 VB-Audio Virtual Cable（设置中可下载）");
  } else if (activeAudio?.ready) {
    show(voiceEnabled ? "麦克风语音输入已开启" : "麦克风语音输入已关闭（Ctrl+Alt+M 可重新开启）");
  } else {
    show();
  }
  notify();
  void requestMicSync();
}

export function toggleVoiceInput() {
  if (voiceEnabled && activeAudio?.micPausedError) {
    setVoiceInput(true);
    return;
  }
  setVoiceInput(!voiceEnabled);
}

export function onAudioStateChange(listener) {
  stateListener = listener;
}

export function isMicActive(session) {
  const ctx = session && contexts.get(session);
  return Boolean(ctx && ctx.micEnabled && micOwner === ctx && sourceMicTrack?.readyState === "live");
}

// ---------- Session lifecycle ----------

export function attachAudio(session) {
  if (!session) {
    if (activeAudio) {
      setSessionAudio(activeAudio, false, false);
      activeAudio = null;
    }
    render();
    show();
    void requestMicSync();
    return;
  }
  let ctx = contexts.get(session);
  if (!ctx) {
    const player = document.createElement("audio");
    player.preload = "none";
    player.muted = true;
    ctx = {
      session,
      player,
      ready: false,
      supported: false,
      enabled: false,
      manualMute: false,
      revision: 0,
      micSupported: false,
      micPausedError: false,
      micDevice: "",
      micProblem: "",
      micSender: null,
      micEnabled: false,
    };
    contexts.set(session, ctx);
  }
  if (activeAudio && activeAudio !== ctx) {
    setSessionAudio(activeAudio, false, false);
  }
  ctx.micPausedError = false;
  activeAudio = ctx;
  show();
  if (ctx.ready && ctx.supported && !ctx.manualMute) {
    setSessionAudio(ctx, true, false);
  } else {
    render();
  }
  void requestMicSync();
}

export function detachAudio(session) {
  const ctx = session && contexts.get(session);
  if (!ctx) {
    return;
  }
  pausePlayer(ctx);
  ctx.player.srcObject = null;
  contexts.delete(session);
  if (micOwner === ctx) {
    micOwner = null;
    ctx.micEnabled = false;
  }
  if (activeAudio === ctx) {
    activeAudio = null;
    render();
    show();
  }
  void requestMicSync();
}

export function updateAudio(session, options) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  Object.assign(ctx, options);
  if (!ctx.ready || !ctx.supported) {
    if (ctx.enabled) {
      send(ctx, false);
    }
    ctx.enabled = false;
    ctx.revision++;
    pausePlayer(ctx);
  } else if (activeAudio === ctx && !ctx.manualMute && !ctx.enabled) {
    // Automatically activate audio for whichever remote window is currently active.
    setSessionAudio(ctx, true, false);
  }
  if (activeAudio === ctx) {
    render();
  }
  void requestMicSync();
}

export function receiveAudio(session, track) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  ctx.player.srcObject = new MediaStream([track]);
  track.addEventListener?.("unmute", () => {
    if (activeAudio === ctx && ctx.enabled && ctx.player.paused) {
      playPlayer(ctx);
    }
  });
  if (activeAudio === ctx && ctx.enabled) {
    playPlayer(ctx);
  }
}

export function retryActiveAudio() {
  if (!activeAudio) {
    return;
  }
  if (activeAudio.ready && activeAudio.supported && !activeAudio.manualMute && !activeAudio.enabled) {
    setSessionAudio(activeAudio, true, false);
  }
}

export function audioError(session, message) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  ctx.enabled = false;
  ctx.manualMute = true;
  ctx.revision++;
  pausePlayer(ctx);
  logClient("audio", `audio-error: ${typeof message === "string" ? message : "unknown"}`, session?.name || "", "error");
  if (activeAudio === ctx) {
    render();
    show(typeof message === "string" && message ? message : "对方电脑未能共享声音");
  }
}

export function micError(session, message, reason = "") {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  ctx.micEnabled = false;
  logClient("mic", `mic-error reason=${reason || "none"}: ${typeof message === "string" ? message : "unknown"}`, session?.name || "", "error");
  if (reason === "feedback") {
    // Howling was detected on the host: switch voice input off for this run
    // so the loop stops; the user can turn it back on with Ctrl+Alt+M.
    voiceEnabled = false;
  } else {
    // Pause voice input for this session without permanently locking out retries
    // via Ctrl+Alt+M or switching sessions if the host error was transient.
    ctx.micPausedError = true;
  }
  if (activeAudio === ctx || reason === "feedback") {
    show(typeof message === "string" && message ? message : "对方电脑未能开启远端语音输入");
  }
  notify(session);
  void requestMicSync();
}

document.addEventListener("visibilitychange", () => {
  void requestMicSync();
});

navigator.mediaDevices?.addEventListener?.("devicechange", () => {
  void requestMicSync();
});

button?.addEventListener("click", () => {
  show();
  if (activeAudio) {
    setSessionAudio(activeAudio, !activeAudio.enabled, true);
  }
});
