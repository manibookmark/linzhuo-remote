const button = document.querySelector("#audio-toggle");
const feedback = document.querySelector("#audio-feedback");

const contexts = new WeakMap();
let activeAudio = null;
let feedbackTimer = 0;

function show(message = "") {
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

function send(context, enabled) {
  const channel = context.session.control;
  if (channel.readyState !== "open") {
    return false;
  }
  try {
    channel.send(JSON.stringify({ type: enabled ? "audio-start" : "audio-stop" }));
    return true;
  } catch {
    return false;
  }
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

export function attachAudio(session) {
  if (!session) {
    if (activeAudio) {
      setSessionAudio(activeAudio, false, false);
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
    };
    contexts.set(session, ctx);
  }
  if (activeAudio && activeAudio !== ctx) {
    setSessionAudio(activeAudio, false, false);
  }
  activeAudio = ctx;
  show();
  if (ctx.ready && ctx.supported && !ctx.manualMute) {
    setSessionAudio(ctx, true, false);
  } else {
    render();
  }
}

export function detachAudio(session) {
  const ctx = session && contexts.get(session);
  if (!ctx) {
    return;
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
    return;
  }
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
  if (activeAudio && activeAudio.ready && activeAudio.supported && !activeAudio.manualMute && !activeAudio.enabled) {
    setSessionAudio(activeAudio, true, false);
  }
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

button?.addEventListener("click", () => {
  show();
  if (activeAudio) {
    setSessionAudio(activeAudio, !activeAudio.enabled, true);
  }
});
