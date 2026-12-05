const button = document.querySelector("#audio-toggle");
const feedback = document.querySelector("#audio-feedback");

const contexts = new WeakMap();
let activeAudio = null;
let feedbackTimer = 0;
let stateListener = null;

let sourceMicTrack = null;
let pendingMicPromise = null;
let micCloneCount = 0;

function show(message = "") {
  if (!feedback) {
    return;
  }
  clearTimeout(feedbackTimer);
  feedback.textContent = message;
  feedback.hidden = !message;
  if (message) {
    feedbackTimer = setTimeout(() => show(), 6000);
  }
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

function sendMic(context, enabled) {
  return sendControl(context, enabled ? "mic-start" : "mic-stop");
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

function setSessionMic(context, enabled) {
  if (!context) {
    return;
  }
  const canEnable = Boolean(
    enabled && context.ready && context.micSupported
    && context.micTrack && context.micTrack.readyState === "live"
  );
  if (context.micTrack) {
    context.micTrack.enabled = canEnable;
  }
  if (context.micEnabled === canEnable) {
    return;
  }
  if (!sendMic(context, canEnable)) {
    if (context.micTrack) {
      context.micTrack.enabled = false;
    }
    context.micEnabled = false;
    stateListener?.(context.session);
    return;
  }
  context.micEnabled = canEnable;
  stateListener?.(context.session);
}

function syncMic(context) {
  if (!context) {
    return;
  }
  const wantMic = activeAudio === context && !document.hidden;
  setSessionMic(context, wantMic);
  if (wantMic && context.ready && context.micSupported && !context.micTrack
      && context.micAcquireError && !context.micHintShown) {
    context.micHintShown = true;
    show(context.micAcquireError);
  }
}

function formatMicError(error) {
  const name = error?.name || "";
  if (name === "NotFoundError" || name === "DevicesNotFoundError") {
    return "未检测到本机麦克风，暂无法向对方输入语音";
  }
  if (name === "NotAllowedError" || name === "PermissionDeniedError") {
    return "本机未允许麦克风权限，请在系统隐私设置中开启后重试";
  }
  if (name === "NotReadableError" || name === "TrackStartError") {
    return "本机麦克风正被其他程序独占，暂无法输入语音";
  }
  return "无法打开本机麦克风，暂无法向对方输入语音";
}

async function openSourceMic() {
  if (sourceMicTrack && sourceMicTrack.readyState === "live") {
    return { track: sourceMicTrack, error: "" };
  }
  sourceMicTrack = null;
  if (!navigator.mediaDevices?.getUserMedia) {
    return { track: null, error: "当前浏览器不支持麦克风采集" };
  }
  if (!pendingMicPromise) {
    pendingMicPromise = (async () => {
      let settled = false;
      let timer = 0;
      const gum = navigator.mediaDevices.getUserMedia({
        audio: {
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
        video: false,
      });
      const timeout = new Promise((resolve) => {
        timer = setTimeout(() => resolve({ timedOut: true }), 3000);
      });
      try {
        const result = await Promise.race([
          gum.then((stream) => ({ stream })).catch((error) => ({ error })),
          timeout,
        ]);
        settled = true;
        clearTimeout(timer);
        if (result.timedOut) {
          void gum.then((stream) => {
            for (const t of stream.getTracks()) {
              t.stop();
            }
          }).catch(() => {});
          return { track: null, error: "获取本机麦克风超时，暂无法输入语音" };
        }
        if (result.error) {
          return { track: null, error: formatMicError(result.error) };
        }
        const [audioTrack] = result.stream.getAudioTracks();
        if (!audioTrack) {
          return { track: null, error: "未检测到本机麦克风，暂无法向对方输入语音" };
        }
        sourceMicTrack = audioTrack;
        audioTrack.addEventListener("ended", () => {
          if (sourceMicTrack === audioTrack) {
            sourceMicTrack = null;
          }
        }, { once: true });
        return { track: audioTrack, error: "" };
      } finally {
        if (!settled) {
          clearTimeout(timer);
        }
        pendingMicPromise = null;
      }
    })();
  }
  return pendingMicPromise;
}

export async function acquireMicTrack() {
  const { track, error } = await openSourceMic();
  if (!track || track.readyState !== "live") {
    return { track: null, error };
  }
  const clone = track.clone();
  clone.enabled = false;
  micCloneCount++;
  return { track: clone, error: "" };
}

export function releaseMicTrack(track) {
  if (!track) {
    return;
  }
  try {
    track.stop();
  } catch {
    // Ignore already-stopped tracks.
  }
  micCloneCount = Math.max(0, micCloneCount - 1);
  if (micCloneCount === 0 && sourceMicTrack) {
    try {
      sourceMicTrack.stop();
    } catch {
      // Ignore stop errors.
    }
    sourceMicTrack = null;
  }
}

export function onAudioStateChange(listener) {
  stateListener = listener;
}

export function isMicActive(session) {
  return Boolean(session && contexts.get(session)?.micEnabled);
}

export function attachAudio(session) {
  if (!session) {
    if (activeAudio) {
      setSessionAudio(activeAudio, false, false);
      setSessionMic(activeAudio, false);
      activeAudio = null;
    }
    render();
    show();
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
      micDevice: "",
      micTrack: null,
      micEnabled: false,
      micAcquireError: "",
      micHintShown: false,
    };
    contexts.set(session, ctx);
  }
  if (activeAudio && activeAudio !== ctx) {
    setSessionAudio(activeAudio, false, false);
    setSessionMic(activeAudio, false);
  }
  activeAudio = ctx;
  show();
  if (ctx.ready && ctx.supported && !ctx.manualMute) {
    setSessionAudio(ctx, true, false);
  } else {
    render();
  }
  syncMic(ctx);
}

export function detachAudio(session) {
  const ctx = session && contexts.get(session);
  if (!ctx) {
    return;
  }
  setSessionMic(ctx, false);
  if (ctx.micTrack) {
    releaseMicTrack(ctx.micTrack);
    ctx.micTrack = null;
  }
  pausePlayer(ctx);
  ctx.player.srcObject = null;
  contexts.delete(session);
  if (activeAudio === ctx) {
    activeAudio = null;
    render();
    show();
  }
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
  syncMic(ctx);
  if (activeAudio === ctx) {
    render();
  }
}

export function receiveAudio(session, track) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  ctx.player.srcObject = new MediaStream([track]);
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
  syncMic(activeAudio);
}

export function audioError(session, message) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  updateAudio(session, { supported: false });
  if (activeAudio === ctx) {
    show(typeof message === "string" && message ? message : "对方电脑未能共享声音");
  }
}

export function micError(session, message) {
  const ctx = contexts.get(session);
  if (!ctx) {
    return;
  }
  updateAudio(session, { micSupported: false });
  if (activeAudio === ctx) {
    show(typeof message === "string" && message ? message : "对方电脑未能开启远端语音输入");
  }
}

document.addEventListener("visibilitychange", () => {
  if (activeAudio) {
    syncMic(activeAudio);
  }
});

button?.addEventListener("click", () => {
  show();
  if (activeAudio) {
    setSessionAudio(activeAudio, !activeAudio.enabled, true);
  }
});
