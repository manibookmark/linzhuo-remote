const player = document.querySelector("#remote-audio");
const button = document.querySelector("#audio-toggle");
const feedback = document.querySelector("#audio-feedback");
let audio = null;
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
  const enabled = Boolean(audio?.enabled);
  button.hidden = !audio?.ready || !audio.supported;
  button.setAttribute("aria-pressed", String(enabled));
  button.textContent = enabled ? "关闭声音" : "开启声音";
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

function pause() {
  player.muted = true;
  player.pause();
}

function play(context) {
  if (!player.srcObject) {
    return;
  }
  const revision = context.revision;
  void player.play().catch(() => {
    if (audio === context && context.revision === revision && context.enabled) {
      toggle(false);
      show("本机未能播放声音，请检查浏览器播放权限");
    }
  });
}

function toggle(enabled) {
  if (!audio?.ready || !audio.supported) {
    return;
  }
  if (!send(audio, enabled)) {
    audio.enabled = false;
    pause();
    render();
    show("当前连接无法切换声音");
    return;
  }
  audio.enabled = enabled;
  audio.revision++;
  if (enabled) {
    player.muted = false;
    play(audio);
  } else {
    pause();
  }
  render();
}

export function attachAudio(session) {
  audio = session ? { session, ready: false, supported: false, enabled: false, revision: 0 } : null;
  pause();
  player.srcObject = null;
  render();
  show();
}

export function updateAudio(session, options) {
  if (audio?.session !== session) {
    return;
  }
  Object.assign(audio, options);
  if (!audio.ready || !audio.supported) {
    if (audio.enabled) {
      send(audio, false);
    }
    audio.enabled = false;
    audio.revision++;
    pause();
  }
  render();
}

export function receiveAudio(session, track) {
  if (audio?.session === session) {
    player.srcObject = new MediaStream([track]);
    if (audio.enabled) {
      play(audio);
    }
  }
}

export function audioError(session, message) {
  if (audio?.session === session) {
    updateAudio(session, { supported: false });
    show(typeof message === "string" && message ? message : "对方电脑未能共享声音");
  }
}

button.addEventListener("click", () => {
  show();
  toggle(!audio?.enabled);
});
