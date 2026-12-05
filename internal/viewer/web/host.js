import { initializeWake, updateWake } from "./wake.js";
import { updateTargetShare } from "./file-inbox.js";
import { initializeUpdates, setNearbyPeerCount, setUpdateBusy } from "./updates.js";
import { initializeLanLogs, logClient } from "./logs.js";
import {
  formatShortcut, loadSwitchShortcuts, resetSwitchShortcuts,
  sameShortcut, saveSwitchShortcuts, setShortcutRecording, shortcutFromEvent,
  syncNativeSwitchShortcuts,
} from "./shortcuts.js";

export const desktopKey = new URLSearchParams(location.hash.slice(1)).get("desktop");
const localBar = document.querySelector("#local-bar");
const workspaceFooter = document.querySelector("#workspace-footer");
const cliManualHost = document.querySelector("#cli-manual-host");
const deviceCount = document.querySelector("#device-count");
const nearby = document.querySelector("#nearby");
const localName = document.querySelector("#local-name");
const localState = document.querySelector("#local-state");
const localStateText = document.querySelector("#local-state-text");
const deviceList = document.querySelector("#device-list");
const emptyDevices = document.querySelector("#empty-devices");
const emptyTitle = document.querySelector("#empty-title");
const emptyDetail = document.querySelector("#empty-detail");
const ffmpegProgressBox = document.querySelector("#ffmpeg-progress-box");
const ffmpegProgress = document.querySelector("#ffmpeg-progress");
const ffmpegProgressLabel = document.querySelector("#ffmpeg-progress-label");
const formatMB = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const outgoing = document.querySelector("#outgoing");
const outgoingState = document.querySelector("#outgoing-state");
const cancelButton = document.querySelector("#cancel-request");
const connectError = document.querySelector("#error");
const discoveryError = document.querySelector("#discovery-error");
const connectButton = document.querySelector("#connect");
const hostSettings = document.querySelector("#host-settings");
const startButton = document.querySelector("#host-start");
const stopButton = document.querySelector("#host-stop");
const hostCopyQuick = document.querySelector("#host-copy-quick");
const hostQuickFeedback = document.querySelector("#host-quick-feedback");
const hostError = document.querySelector("#host-error");
const hostLink = document.querySelector("#host-link");
const hostLinkEmpty = document.querySelector("#host-link-empty");
const hostInvite = document.querySelector("#host-invite");
const copyButton = document.querySelector("#host-copy");
const copyFeedback = document.querySelector("#copy-feedback");
const incoming = document.querySelector("#incoming");
const requesterName = document.querySelector("#requester-name");
const requesterAddress = document.querySelector("#requester-address");
const allowButton = document.querySelector("#allow-request");
const rejectButton = document.querySelector("#reject-request");
const approvalError = document.querySelector("#approval-error");
const windowControls = document.querySelector("#window-controls");
const dragRegion = document.querySelector("#title-drag");

const openSettingsBtn = document.querySelector("#open-settings");
const closeSettingsBtn = document.querySelector("#close-settings");
const settingsBackdrop = document.querySelector("#settings-backdrop");
const quitAppBtn = document.querySelector("#app-quit");
const openLogsBtn = document.querySelector("#open-logs");
const micBadge = document.querySelector("#mic-badge");
const micStatus = document.querySelector("#mic-status");
const micActions = document.querySelector("#mic-actions");
const installVBCableBtn = document.querySelector("#install-vbcable");
const micInstallMsg = document.querySelector("#mic-install-msg");
const openVBCableBtn = document.querySelector("#open-vbcable");
const shortcutPrevBtn = document.querySelector("#shortcut-prev-btn");
const shortcutNextBtn = document.querySelector("#shortcut-next-btn");
const shortcutResetBtn = document.querySelector("#shortcut-reset");
const shortcutError = document.querySelector("#shortcut-error");
const autoStartRow = document.querySelector("#autostart-row");
const autoStartToggle = document.querySelector("#autostart-toggle");
const autoStartError = document.querySelector("#autostart-error");

const openManualBtn = document.querySelector("#open-manual");
const openManualEmptyBtn = document.querySelector("#open-manual-empty");
const closeManualBtn = document.querySelector("#close-manual");
const manualBackdrop = document.querySelector("#manual-backdrop");
const manualContent = document.querySelector("#manual-content");
const inviteInput = document.querySelector("#invite");

const localLabels = {
  idle: "被控已暂停",
  starting: "正在启动",
  waiting: "可接收连接",
  connected: "正在被控制",
  stopping: "正在暂停",
};

let status = { state: "starting", devices: [] };
let statusVersion = 0;
let timer = 0;
let refreshing = false;
let devices = [];
let connectedDeviceIds = new Set();
let onSelectConnected = null;
let onDevicesChange = null;
let connectHandler = null;
let viewerActive = false;
let connectionRequest = null;
let approval = null;
let observedRequest = "";
let hostAction = "";
let hostActionError = "";
let micInstalling = false;
let initialized = false;
let pageAvailable = true;
let switchShortcuts = loadSwitchShortcuts();
let recordingSlot = "";

function renderShortcutControls() {
  if (shortcutPrevBtn) {
    shortcutPrevBtn.dataset.recording = String(recordingSlot === "prev");
    shortcutPrevBtn.textContent = recordingSlot === "prev" ? "请按下快捷键…" : formatShortcut(switchShortcuts.prev);
  }
  if (shortcutNextBtn) {
    shortcutNextBtn.dataset.recording = String(recordingSlot === "next");
    shortcutNextBtn.textContent = recordingSlot === "next" ? "请按下快捷键…" : formatShortcut(switchShortcuts.next);
  }
}

function stopShortcutRecording(clearErr = false) {
  if (recordingSlot) {
    recordingSlot = "";
    setShortcutRecording(false);
    renderShortcutControls();
  }
  if (clearErr) {
    showMessage(shortcutError);
  }
}

function beginShortcutRecording(slot) {
  if (recordingSlot === slot) {
    stopShortcutRecording(true);
    return;
  }
  recordingSlot = slot;
  setShortcutRecording(true);
  showMessage(shortcutError);
  renderShortcutControls();
}

function setSettingsOpen(open) {
  if (settingsBackdrop) {
    settingsBackdrop.hidden = !open;
    if (open) {
      switchShortcuts = loadSwitchShortcuts();
      renderShortcutControls();
      showMessage(shortcutError);
      void syncAutoStart();
    } else {
      stopShortcutRecording(true);
    }
  }
}

async function syncAutoStart() {
  if (!desktopKey || typeof window.linzhuoAutoStart !== "function" || !autoStartRow || !autoStartToggle) {
    return;
  }
  autoStartRow.hidden = false;
  showMessage(autoStartError);
  try {
    autoStartToggle.checked = Boolean(await window.linzhuoAutoStart("status", desktopKey));
  } catch (error) {
    showMessage(autoStartError, errorText(error, "无法读取开机自启状态"));
  }
}

function setManualOpen(open) {
  if (manualBackdrop) {
    manualBackdrop.hidden = !open;
    if (open) {
      inviteInput?.focus();
    }
  }
}

function showMessage(element, message = "") {
  if (element && element.textContent !== message) {
    element.textContent = message;
  }
  if (element) {
    element.hidden = !message;
  }
}

function errorText(error, fallback) {
  return error instanceof Error && error.name === "Error" ? error.message : fallback;
}

function windowAction(action) {
  if (typeof window.lanremoteWindow === "function") {
    void Promise.resolve(window.lanremoteWindow(action)).catch(() => {});
  }
}

function installWindowControls() {
  if (typeof window.lanremoteWindow !== "function" || !windowControls.hidden) {
    return;
  }
  windowControls.hidden = false;
  for (const button of windowControls.querySelectorAll("button")) {
    button.addEventListener("click", () => windowAction(button.dataset.windowAction));
  }
  dragRegion.addEventListener("pointerdown", (event) => {
    if (event.button === 0 && event.isPrimary) {
      windowAction("drag");
    }
  });
  dragRegion.addEventListener("dblclick", () => windowAction("toggleMaximize"));
}

function updateButtons() {
  const requesting = Boolean(connectionRequest);
  for (const button of deviceList.querySelectorAll("button")) {
    const isConnected = connectedDeviceIds.has(button.dataset.device);
    button.disabled = requesting && !isConnected;
    const badge = button.querySelector(".device-connect");
    if (badge) {
      badge.textContent = isConnected ? "切换" : "连接";
    }
  }
  connectButton.disabled = requesting;
  setUpdateBusy(viewerActive || requesting || status.state === "connected" || Boolean(status.request));
}

export function setViewerActive(active, deviceIds = []) {
  viewerActive = active;
  connectedDeviceIds = new Set(deviceIds);
  if (connectionRequest && connectedDeviceIds.has(connectionRequest.deviceId)) {
    endOutgoing();
  }
  if (active) {
    setManualOpen(false);
    setSettingsOpen(false);
  }
  updateButtons();
}

function updateDevices(next) {
  const unchanged = next.length === devices.length && next.every((device, index) =>
    device.id === devices[index].id && device.name === devices[index].name
    && device.address === devices[index].address && (device.mac || "") === (devices[index].mac || "")
  );
  if (unchanged) {
    onDevicesChange?.(devices);
    return;
  }

  devices = next;
  setNearbyPeerCount(devices.length);
  const cards = new DocumentFragment();
  for (const device of devices) {
    const item = document.createElement("li");
    const button = document.createElement("button");
    button.className = "device-card";
    button.type = "button";
    button.dataset.device = device.id;
    button.title = device.name;

    const icon = document.createElement("span");
    icon.className = "computer-icon";
    icon.setAttribute("aria-hidden", "true");
    const label = document.createElement("span");
    const name = document.createElement("span");
    name.className = "device-name";
    name.textContent = device.name;
    const address = document.createElement("span");
    address.className = "device-address";
    address.textContent = device.address;
    label.append(name, address);
    const connect = document.createElement("span");
    connect.className = "device-connect";
    connect.textContent = "连接";
    button.append(icon, label, connect);
    item.append(button);
    cards.append(item);
  }
  deviceList.replaceChildren(cards);
  onDevicesChange?.(devices);
}

function renderIncoming(request) {
  incoming.hidden = !request;
  if (!request) {
    observedRequest = "";
  } else {
    if (request.id !== observedRequest) {
      requesterName.textContent = request.name;
      requesterAddress.textContent = request.address;
      observedRequest = request.id;
      showMessage(approvalError);
      windowAction("attention");
    }
    allowButton.disabled = Boolean(approval);
    rejectButton.disabled = Boolean(approval);
  }
}

function render() {
  const phase = hostAction === "start" ? "starting" : hostAction === "stop" ? "stopping" : status.state;
  const accepting = phase === "waiting" || phase === "connected";
  const name = status.name || "本机";
  if (localName.textContent !== name) {
    localName.textContent = name;
    localName.title = name;
  }
  const label = localLabels[phase];
  if (localStateText.textContent !== label) {
    localStateText.textContent = label;
  }
  localState.dataset.state = phase;
  hostSettings.hidden = !status.available;
  startButton.hidden = phase !== "idle" && phase !== "starting";
  startButton.disabled = phase === "starting";
  startButton.textContent = phase === "starting" ? "开启中…" : "开启被控";
  stopButton.hidden = !accepting && phase !== "stopping";
  stopButton.disabled = phase === "stopping";
  stopButton.textContent = phase === "stopping" ? "暂停中…" : "暂停被控";

  const invite = accepting ? status.invite || "" : "";
  if (hostInvite.value !== invite) {
    hostInvite.value = invite;
    showMessage(copyFeedback);
    showMessage(hostQuickFeedback);
  }
  hostLink.hidden = !invite;
  if (hostLinkEmpty) {
    hostLinkEmpty.hidden = Boolean(invite);
  }
  if (hostCopyQuick) {
    hostCopyQuick.hidden = !invite;
  }
  showMessage(hostError, hostActionError || status.error);

  updateDevices(status.devices);
  updateButtons();
  if (deviceCount) {
    deviceCount.textContent = String(devices.length);
    deviceCount.hidden = devices.length === 0;
  }
  deviceList.hidden = !devices.length;
  emptyDevices.hidden = Boolean(devices.length);
  const rt = phase === "starting" ? status.runtimeProgress : null;
  const title = rt
    ? (rt.phase === "extracting" ? "正在解压视频组件…" : "正在下载 FFmpeg 视频组件…")
    : (phase === "starting" ? "正在查找附近设备…" : "暂未发现附近设备");
  const detail = status.error || (phase === "starting" ? status.detail : "") || (phase === "idle"
    ? "点击上方「开启被控」后可自动发现局域网设备。"
    : "在同一局域网的另一台电脑打开邻桌 Linzhuo 即可自动发现。");
  if (emptyTitle.textContent !== title) {
    emptyTitle.textContent = title;
  }
  if (emptyDetail.textContent !== detail) {
    emptyDetail.textContent = detail;
  }
  if (ffmpegProgressBox) {
    ffmpegProgressBox.hidden = !rt;
    if (rt) {
      const total = Number(rt.total) || 0;
      const received = Number(rt.received) || 0;
      if (rt.phase === "extracting") {
        ffmpegProgress.value = 100;
        ffmpegProgressLabel.textContent = "100% · 正在校验并解压 ffmpeg.exe…";
      } else if (total > 0) {
        const pct = Math.min(100, Math.floor((100 * received) / total));
        ffmpegProgress.value = pct;
        ffmpegProgressLabel.textContent = `${pct}% · ${formatMB.format(received / 1_048_576)} / ${formatMB.format(total / 1_048_576)} MiB`;
      } else {
        ffmpegProgress.removeAttribute("value");
        ffmpegProgressLabel.textContent = "正在连接下载服务器…";
      }
    }
  }
  showMessage(discoveryError, status.discoveryError);
  if (micBadge && micStatus && micActions) {
    if (status.micDevice && status.micProblem) {
      micBadge.textContent = "需调整设置";
      micBadge.style.color = "var(--warning)";
      micStatus.textContent = `作为被控端时：${status.micProblem}`;
      micActions.hidden = true;
    } else if (status.micDevice) {
      micBadge.textContent = "已就绪";
      micBadge.style.color = "var(--success)";
      micStatus.textContent = `已检测到虚拟麦克风驱动（${status.micDevice}）。作为主控端时直接使用本机麦克风；作为被控端时自动接收主控端语音输入，本机声音转到主控电脑播放，断开后自动还原。`;
      micActions.hidden = true;
    } else {
      micBadge.textContent = "仅被控时需要";
      micBadge.style.color = "var(--muted)";
      micStatus.textContent = "主控电脑无需安装任何驱动，连上对方即可直接说话。仅当这台电脑作为「被控端」需要接收远端语音时，点下方一键自动下载安装免费驱动（1.3 MB，在系统弹窗点一次「是」即可）。";
      micActions.hidden = false;
      if (installVBCableBtn) {
        installVBCableBtn.disabled = micInstalling;
        installVBCableBtn.textContent = micInstalling ? "正在下载并安装…" : "一键安装虚拟麦克风";
      }
    }
  }
  renderIncoming(status.request);
  updateWake(status);
  updateTargetShare(status, desktopKey);
}

async function hostRequest(path, payload, signal) {
  const headers = { "X-LanRemote-Desktop": desktopKey };
  if (payload) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch("/api/host/" + path, payload
    ? { method: "POST", headers, body: JSON.stringify(payload), signal }
    : { headers, signal });
  const result = await response.json();
  if (!response.ok) {
    throw new Error(result?.error || "本机远控服务请求失败。");
  }
  return result;
}

function updateStatus(result) {
  if (result?.available !== true || !Object.hasOwn(localLabels, result.state)) {
    throw new Error("无法读取本机远控状态。");
  }
  status = { ...result, devices: Array.isArray(result.devices) ? result.devices : [] };
  render();
}

async function refresh() {
  clearTimeout(timer);
  if (refreshing || !pageAvailable) {
    return;
  }
  refreshing = true;
  const version = statusVersion;
  try {
    const result = await hostRequest("status", null, AbortSignal.timeout(5000));
    if (version === statusVersion) {
      updateStatus(result);
    }
  } catch (error) {
    if (version === statusVersion) {
      showMessage(discoveryError, errorText(error, "无法读取附近设备，请尝试使用配对链接连接。"));
    }
  } finally {
    refreshing = false;
    if (pageAvailable) {
      timer = setTimeout(() => void refresh(), document.hidden ? 1500 : 950);
    }
  }
}

async function changeHost(action) {
  if (hostAction) {
    return;
  }
  hostAction = action;
  hostActionError = "";
  render();
  const version = ++statusVersion;
  try {
    const next = await hostRequest(action, {}, AbortSignal.timeout(10000));
    if (version === statusVersion) {
      statusVersion++;
      updateStatus(next);
    }
  } catch (error) {
    hostActionError = errorText(error, "无法更改本机被控状态。");
  } finally {
    hostAction = "";
    render();
    void refresh();
  }
}

async function approve(allow) {
  if (!status.request || approval) {
    return;
  }
  approval = status.request;
  showMessage(approvalError);
  renderIncoming(status.request);
  const version = ++statusVersion;
  try {
    const next = await hostRequest("approve", { id: approval.id, allow }, AbortSignal.timeout(8000));
    if (version === statusVersion) {
      statusVersion++;
      updateStatus(next);
    }
  } catch (error) {
    if (status.request?.id === approval.id) {
      showMessage(approvalError, errorText(error, "无法处理此请求，请重试。"));
    }
  } finally {
    approval = null;
    renderIncoming(status.request);
    void refresh();
  }
}

function endOutgoing() {
  const current = connectionRequest;
  connectionRequest = null;
  current?.abort.abort();
  outgoing.hidden = true;
  updateButtons();
}

async function requestDevice(device, connect) {
  if (connectedDeviceIds.has(device.id) && onSelectConnected) {
    onSelectConnected(device.id);
    return;
  }
  if (connectionRequest) {
    return;
  }
  const current = { deviceId: device.id, abort: new AbortController() };
  connectionRequest = current;
  showMessage(connectError);
  outgoingState.textContent = "正在连接 " + device.name + "…";
  outgoing.hidden = false;
  updateButtons();
  logClient("request", `requestDevice start address=${device.address}`, device.name);
  const timeout = setTimeout(() => current.abort.abort(new Error("连接对方设备超时。")), 15000);
  let invite;
  try {
    const result = await hostRequest("request", { id: device.id }, current.abort.signal);
    if (connectionRequest !== current) {
      return;
    }
    if (typeof result?.invite !== "string" || !result.invite.startsWith("lanremote://")) {
      throw new Error("对方返回了无效的配对链接。");
    }
    invite = result.invite;
  } catch (error) {
    const msg = errorText(error, "连接请求失败，请重试。");
    logClient("request", `requestDevice failed: ${msg}`, device.name, "error");
    if (connectionRequest === current) {
      showMessage(connectError, msg);
    }
  } finally {
    clearTimeout(timeout);
    if (connectionRequest === current) {
      endOutgoing();
    }
  }
  if (invite) {
    try {
      await connect(invite, { deviceId: device.id, name: device.name, mac: device.mac || "", address: device.address || "" });
    } catch (error) {
      const msg = errorText(error, "无法开启远程桌面。");
      logClient("request", `connect threw: ${msg}`, device.name, "error");
      showMessage(connectError, msg);
    }
  }
}

export async function connectDiscoveredDevice(device, presetOverride = "") {
  if (!device || !connectHandler) {
    return false;
  }
  try {
    const result = await hostRequest("request", { id: device.id }, AbortSignal.timeout(12000));
    if (typeof result?.invite !== "string" || !result.invite.startsWith("lanremote://")) {
      return false;
    }
    await connectHandler(result.invite, {
      deviceId: device.id,
      name: device.name,
      mac: device.mac || "",
      address: device.address || "",
      presetOverride,
    });
    return true;
  } catch (error) {
    logClient("reconnect", `auto-reconnect failed for ${device.name}: ${errorText(error, "request failed")}`, device.name, "warn");
    return false;
  }
}

async function copyInvite(feedbackTarget = copyFeedback) {
  const value = hostInvite.value;
  if (!value) {
    return;
  }
  let copied = false;
  try {
    if (desktopKey && typeof window.lanremoteClipboard === "function") {
      await window.lanremoteClipboard("write", value, desktopKey);
    } else {
      await navigator.clipboard.writeText(value);
    }
    copied = true;
  } catch {
    if (hostInvite.value === value) {
      hostInvite.select();
      try {
        copied = document.execCommand("copy");
      } catch {
        copied = false;
      }
    }
  }
  if (hostInvite.value === value && feedbackTarget) {
    feedbackTarget.dataset.error = String(!copied);
    showMessage(feedbackTarget, copied ? "已复制本机链接" : "链接已选中，按 Ctrl+C 复制");
    if (copied && feedbackTarget === hostQuickFeedback) {
      setTimeout(() => showMessage(hostQuickFeedback), 2400);
    }
  }
}

export function initializeDesktop(connect, selectConnected = null, options = {}) {
  if (initialized) {
    return;
  }
  initialized = true;
  connectHandler = connect;
  onSelectConnected = selectConnected;
  onDevicesChange = typeof options.onDevicesUpdated === "function" ? options.onDevicesUpdated : null;
  if (!desktopKey) {
    // CLI browser mode: place the pairing form directly inline.
    cliManualHost.hidden = false;
    cliManualHost.append(...manualContent.children);
    return;
  }

  localBar.hidden = false;
  nearby.hidden = false;
  workspaceFooter.hidden = false;
  if (openSettingsBtn) {
    openSettingsBtn.hidden = false;
  }

  openSettingsBtn?.addEventListener("click", () => setSettingsOpen(true));
  closeSettingsBtn?.addEventListener("click", () => setSettingsOpen(false));
  settingsBackdrop?.addEventListener("click", (event) => {
    if (event.target === settingsBackdrop) {
      setSettingsOpen(false);
    }
  });

  openManualBtn?.addEventListener("click", () => setManualOpen(true));
  openManualEmptyBtn?.addEventListener("click", () => setManualOpen(true));
  closeManualBtn?.addEventListener("click", () => setManualOpen(false));
  manualBackdrop?.addEventListener("click", (event) => {
    if (event.target === manualBackdrop) {
      setManualOpen(false);
    }
  });

  document.addEventListener("keydown", (event) => {
    if (recordingSlot) {
      event.preventDefault();
      event.stopPropagation();
      if (event.code === "Escape") {
        stopShortcutRecording(true);
        return;
      }
      const parsed = shortcutFromEvent(event);
      if (parsed.ignore) {
        return;
      }
      if (parsed.error) {
        showMessage(shortcutError, parsed.error);
        return;
      }
      const otherSlot = recordingSlot === "prev" ? "next" : "prev";
      if (sameShortcut(parsed.spec, switchShortcuts[otherSlot])) {
        showMessage(shortcutError, "上一个与下一个设备的快捷键不能相同");
        return;
      }
      switchShortcuts = saveSwitchShortcuts({ ...switchShortcuts, [recordingSlot]: parsed.spec });
      stopShortcutRecording(true);
      return;
    }
    if (event.key === "Escape") {
      if (settingsBackdrop && !settingsBackdrop.hidden) {
        setSettingsOpen(false);
      }
      if (manualBackdrop && !manualBackdrop.hidden) {
        setManualOpen(false);
      }
    }
  }, true);
  quitAppBtn?.addEventListener("click", () => windowAction("quit"));
  openLogsBtn?.addEventListener("click", () => windowAction("open-logs"));
  installVBCableBtn?.addEventListener("click", async () => {
    if (micInstalling) {
      return;
    }
    micInstalling = true;
    if (micInstallMsg) {
      micInstallMsg.dataset.error = "false";
      showMessage(micInstallMsg, "正在从官方源下载并安装虚拟声卡（请在弹出的管理员授权窗口点「是」）…");
    }
    render();
    try {
      const next = await hostRequest("mic/install", {}, AbortSignal.timeout(80000));
      updateStatus(next);
      if (micInstallMsg) {
        micInstallMsg.dataset.error = "false";
        showMessage(micInstallMsg, "虚拟麦克风驱动安装成功，已自动识别且原默认扬声器未受影响。");
      }
    } catch (error) {
      if (micInstallMsg) {
        micInstallMsg.dataset.error = "true";
        showMessage(micInstallMsg, errorText(error, "自动安装未完成，可点击「官网手动下载」安装。"));
      }
    } finally {
      micInstalling = false;
      render();
      void refresh();
    }
  });
  openVBCableBtn?.addEventListener("click", () => windowAction("open-vbcable"));
  shortcutPrevBtn?.addEventListener("click", () => beginShortcutRecording("prev"));
  shortcutNextBtn?.addEventListener("click", () => beginShortcutRecording("next"));
  shortcutResetBtn?.addEventListener("click", () => {
    switchShortcuts = resetSwitchShortcuts();
    stopShortcutRecording(true);
    renderShortcutControls();
  });
  renderShortcutControls();
  syncNativeSwitchShortcuts(switchShortcuts);
  window.addEventListener("load", () => syncNativeSwitchShortcuts(switchShortcuts), { once: true });
  autoStartToggle?.addEventListener("change", async () => {
    if (!desktopKey || typeof window.linzhuoAutoStart !== "function") {
      return;
    }
    const want = autoStartToggle.checked;
    autoStartToggle.disabled = true;
    showMessage(autoStartError);
    try {
      autoStartToggle.checked = Boolean(await window.linzhuoAutoStart(want ? "enable" : "disable", desktopKey));
    } catch (error) {
      autoStartToggle.checked = !want;
      showMessage(autoStartError, errorText(error, "无法修改开机自启设置"));
    } finally {
      autoStartToggle.disabled = false;
    }
  });

  initializeUpdates(desktopKey, () => setSettingsOpen(true), options.onBeforeLocalRestart);
  initializeLanLogs(desktopKey);
  installWindowControls();
  window.addEventListener("load", installWindowControls, { once: true });
  deviceList.addEventListener("click", (event) => {
    const card = event.target.closest(".device-card");
    const device = card && devices.find(({ id }) => id === card.dataset.device);
    if (device) {
      void requestDevice(device, connect);
    }
  });
  cancelButton.addEventListener("click", endOutgoing);
  startButton.addEventListener("click", () => void changeHost("start"));
  stopButton.addEventListener("click", () => void changeHost("stop"));
  copyButton.addEventListener("click", () => void copyInvite(copyFeedback));
  hostCopyQuick?.addEventListener("click", () => void copyInvite(hostQuickFeedback));
  initializeWake((payload) => hostRequest("wake", payload, AbortSignal.timeout(5000)));
  allowButton.addEventListener("click", () => void approve(true));
  rejectButton.addEventListener("click", () => void approve(false));
  window.addEventListener("focus", () => void refresh());
  document.addEventListener("visibilitychange", () => void refresh());
  document.addEventListener("fullscreenchange", () => {
    (document.fullscreenElement || document.body).append(incoming);
  });
  window.addEventListener("pagehide", () => {
    pageAvailable = false;
    clearTimeout(timer);
    endOutgoing();
  });
  window.addEventListener("pageshow", () => {
    pageAvailable = true;
    void refresh();
  });
  void refresh();
}
