import {
  canSendRemoteInput,
  getActiveSessionInfo,
  releaseRemoteInput,
  sendRemoteKeyCombo,
  sendRemotePointer,
  setTouchMode,
} from "./app.js";
import { reconnectNearby } from "./host.js";
import { initMobileRemoteControls } from "./mobile.js";
import { NearbyResume } from "./nearby-resume.js";
import {
  MAX_ZOOM,
  MIN_ZOOM,
  ZOOM_ACTIVE_THRESHOLD,
  attachAndroidTouchpad,
  getQuickKeys,
  resolveAndroidBackAction,
} from "./touchpad.js";

document.body.dataset.platform = "android";
const form = document.querySelector("#connection-form");
const connectPanel = form.closest(".settings-block");
const invite = document.querySelector("#invite");
invite.enterKeyHint = "go";
connectPanel.querySelector(".settings-block-head").hidden = true;
connectPanel.querySelector(".section-desc").textContent = "也可以粘贴对方手机或电脑上复制的邻桌配对链接。";
document.querySelector("#device-list")?.setAttribute("aria-label", "可连接的设备");

const manual = document.createElement("details");
manual.className = "phone-panel";
const summary = document.createElement("summary");
summary.textContent = "使用配对链接连接";
connectPanel.before(manual);
manual.append(summary, connectPanel);
manual.open = !window.linzhuoPhoneHost?.nearby || !!invite.value;

const warning = form.querySelector("#manual-connect-error");
const errorBanner = document.querySelector("#error");
const openManualOnAlert = (el) => {
  if (!el) return;
  new MutationObserver(() => {
    if (!el.hidden && el.textContent) manual.open = true;
  }).observe(el, { attributes: true, attributeFilter: ["hidden"], childList: true });
};
openManualOnAlert(warning);
openManualOnAlert(errorBanner);
form.addEventListener("invalid", () => { manual.open = true; }, true);
invite.addEventListener("input", () => { warning.hidden = true; });

function isXiaomiFamily(info) {
  const vendor = `${info?.manufacturer || ""} ${info?.brand || ""}`.toLowerCase();
  return /xiaomi|redmi|poco/.test(vendor);
}

function buildPermissionGuideHtml(info) {
  const sdk = Number(info?.sdkInt) || 0;
  const xiaomi = isXiaomiFamily(info);
  const osTag = info?.androidRelease ? `Android ${info.androidRelease}` : (sdk >= 33 ? "Android 13+" : sdk > 0 ? "Android 10–12" : "当前系统");

  if (sdk >= 33) {
    const oemNote = xiaomi
      ? "小米 / 红米澎湃 OS 如提示「未通过商店认证 / 安全守护 / 纯净模式」，安装包已内置官方发布签名，按下方步骤在应用信息中放行即可。"
      : "手动安装的 APK 并非未签名，而是 Android 13+ 默认启用「受限设置」拦截无障碍权限。";
    return `
      <strong class="phone-guide-title">开启远程触控指引（${osTag}）</strong>
      <p class="phone-guide-lead">${oemNote}</p>
      <ol class="phone-guide-steps">
        <li>先点下方「设置远程触控权限」→「已下载的应用」→ 尝试点击「邻桌远程操作」。</li>
        <li>若开关置灰或提示「受限设置 / 出于安全考虑不可用」：点「打开应用信息」→ 右上角 <strong>⋮</strong>（或底部更多）→ 打开<strong>「允许受限设置」</strong>。</li>
        <li>返回「设置远程触控权限」启用「邻桌远程操作」，再回到邻桌点「开启共享」。</li>
      </ol>`;
  }

  if (sdk > 0 && sdk < 33) {
    const oemNote = xiaomi
      ? "小米 / 红米 MIUI（低于 Android 14）开启无障碍时可能弹出 10 秒安全确认，并会在切后台后限制服务运行。"
      : "Android 10–12（低于 Android 14）可直接开启无障碍；部分机型会对非商店安装包弹出安全确认或后台省电拦截。";
    return `
      <strong class="phone-guide-title">开启远程触控指引（${osTag}）</strong>
      <p class="phone-guide-lead">${oemNote}</p>
      <ol class="phone-guide-steps">
        <li>点下方「设置远程触控权限」→「已下载的应用 / 已安装的服务」→ 开启「邻桌远程操作」（如有安全倒计时提示，确认允许）。</li>
        <li>若系统提示未通过商店认证或切后台断控：点「打开应用信息」→ 放行通知与后台运行，并将省电策略设为「无限制」。</li>
        <li>安装包已内置官方签名，授权完成后回到邻桌点「开启共享」即可被电脑发现并操作。</li>
      </ol>`;
  }

  return `
    <strong class="phone-guide-title">开启远程触控指引</strong>
    <p class="phone-guide-lead">安装包已内置官方签名；若无障碍开关置灰或被系统拦截，请按系统版本处理：</p>
    <ol class="phone-guide-steps">
      <li><strong>Android 13 / 14 / 15（含小米澎湃 OS）</strong>：先点「打开应用信息」→ 右上角 <strong>⋮</strong> 或底部更多 → 开启「允许受限设置」，再点「设置远程触控权限」启用「邻桌远程操作」。</li>
      <li><strong>Android 10–12（低于 14）</strong>：直接点「设置远程触控权限」→「已下载的应用」启用「邻桌远程操作」，并在应用信息中关闭省电限制。</li>
    </ol>`;
}

const sharePanel = document.createElement("details");
sharePanel.className = "phone-panel phone-share";
sharePanel.innerHTML = `
  <summary>共享手机屏幕</summary>
  <div class="settings-block">
  <p class="section-desc">点「开启共享」后，同一局域网的电脑或另一台手机才能在「附近设备」中发现这台手机。默认仅观看。</p>
  <label class="phone-consent"><input id="phone-allow-input" type="checkbox"> 允许对方操作这台手机</label>
  <div id="phone-access-guide" class="phone-guide" hidden></div>
  <div class="phone-actions">
    <button id="phone-enable-accessibility" type="button" class="btn-subtle" hidden>设置远程触控权限</button>
    <button id="phone-open-app-settings" type="button" class="btn-subtle" hidden>打开应用信息</button>
    <button id="phone-start-view-only" type="button" class="btn-ghost" hidden>先仅观看共享</button>
    <button id="phone-start" type="button" class="btn-primary">开启共享</button>
    <button id="phone-copy" type="button" class="btn-subtle" hidden>复制配对链接</button>
    <button id="phone-view-only" type="button" class="btn-subtle" hidden>改为仅观看</button>
    <button id="phone-stop" type="button" class="btn-ghost" hidden>停止共享</button>
  </div>
  <p id="phone-state" role="status" hidden></p>
  <p id="phone-link-warning" class="section-desc" hidden>持有配对链接的设备可直接连接，无需再次确认。请只发给信任的人。</p>
  <details id="phone-share-help" class="phone-help-tips">
    <summary>开启不了共享、提示受限或电脑找不到手机？</summary>
    <div class="phone-help-body">
      <ul>
        <li><strong>电脑找不到手机</strong>：手机必须先点「开启共享」成功后才会向局域网广播。若路由器开启了 AP 隔离或分属不同网段，请点「复制配对链接」到电脑端「手动连接」粘贴。</li>
        <li><strong>只看画面无需无障碍</strong>：如果无障碍暂时被系统拦截，取消勾选「允许对方操作这台手机」即可先开启只读共享。</li>
        <li><strong>Android 13 / 14 / 15（红米 / 小米澎湃 OS 等）</strong>：手动安装的 APK 会触发「受限设置」，请点下方「打开应用信息」→ 允许受限设置，再开启「邻桌远程操作」。</li>
        <li><strong>Android 10–12（低于 14）与低端机型</strong>：若遇 10 秒安全确认、后台断控或录屏被拒，请在应用信息中允许通知、后台弹出并将省电策略设为「无限制」，同时避免开启全局 VPN 代理。</li>
      </ul>
      <div class="phone-actions">
        <button id="phone-help-app-settings" type="button" class="btn-subtle btn-xs">打开应用信息</button>
      </div>
    </div>
  </details>
  </div>`;
sharePanel.open = !window.linzhuoPhoneHost?.nearby;
manual.after(sharePanel);

const updateBanner = document.createElement("section");
updateBanner.id = "phone-update-banner";
updateBanner.className = "phone-update-banner";
updateBanner.setAttribute("aria-live", "polite");
updateBanner.hidden = true;
updateBanner.innerHTML = `
  <div class="phone-update-head">
    <strong id="phone-update-title">发现新版本</strong>
    <span id="phone-update-badge" class="phone-update-badge" hidden></span>
  </div>
  <p id="phone-update-message" class="phone-update-message"></p>
  <p id="phone-update-notes" class="phone-update-notes" hidden></p>
  <div id="phone-update-progress-wrap" class="phone-update-progress-wrap" hidden>
    <progress id="phone-update-progress" max="100" value="0"></progress>
    <span id="phone-update-progress-label">0%</span>
  </div>
  <div class="phone-actions">
    <button id="phone-update-action" type="button" class="btn-primary btn-sm">立即更新</button>
    <button id="phone-update-perm" type="button" class="btn-primary btn-sm" hidden>去授权安装</button>
    <button id="phone-update-cancel" type="button" class="btn-ghost btn-sm" hidden>取消</button>
    <button id="phone-update-open" type="button" class="btn-subtle btn-sm" hidden>浏览器下载</button>
  </div>`;

const appFooter = document.createElement("footer");
appFooter.id = "phone-app-footer";
appFooter.className = "phone-app-footer";
appFooter.innerHTML = `
  <span id="phone-app-version" class="phone-app-version">邻桌 Android</span>
  <span id="phone-update-foot-status" class="phone-update-foot-status" hidden></span>
  <button id="phone-check-update" type="button" class="link-btn" hidden>检查更新</button>`;

const panels = manual.parentElement;
const nearby = document.querySelector("#nearby");
panels.prepend(updateBanner);
if (nearby && !nearby.hidden) {
  nearby.before(panels);
}
sharePanel.after(appFooter);

const allowInput = sharePanel.querySelector("#phone-allow-input");
const accessGuide = sharePanel.querySelector("#phone-access-guide");
const accessibility = sharePanel.querySelector("#phone-enable-accessibility");
const openAppSettings = sharePanel.querySelector("#phone-open-app-settings");
const helpAppSettings = sharePanel.querySelector("#phone-help-app-settings");
const startViewOnly = sharePanel.querySelector("#phone-start-view-only");
const start = sharePanel.querySelector("#phone-start");
const copy = sharePanel.querySelector("#phone-copy");
const viewOnlyBtn = sharePanel.querySelector("#phone-view-only");
const stop = sharePanel.querySelector("#phone-stop");
const state = sharePanel.querySelector("#phone-state");
const linkWarning = sharePanel.querySelector("#phone-link-warning");
const appVersionLabel = appFooter.querySelector("#phone-app-version");
const updateFootStatus = appFooter.querySelector("#phone-update-foot-status");
const checkUpdateBtn = appFooter.querySelector("#phone-check-update");

const updateTitle = updateBanner.querySelector("#phone-update-title");
const updateBadge = updateBanner.querySelector("#phone-update-badge");
const updateMessage = updateBanner.querySelector("#phone-update-message");
const updateNotes = updateBanner.querySelector("#phone-update-notes");
const updateProgressWrap = updateBanner.querySelector("#phone-update-progress-wrap");
const updateProgress = updateBanner.querySelector("#phone-update-progress");
const updateProgressLabel = updateBanner.querySelector("#phone-update-progress-label");
const updateActionBtn = updateBanner.querySelector("#phone-update-action");
const updatePermBtn = updateBanner.querySelector("#phone-update-perm");
const updateCancelBtn = updateBanner.querySelector("#phone-update-cancel");
const updateOpenBtn = updateBanner.querySelector("#phone-update-open");

let phone = { sharing: false, pending: false, accessibility: false };
let updateState = { state: "idle" };
const incoming = document.querySelector("#incoming");
const approve = document.querySelector("#allow-request");
const reject = document.querySelector("#reject-request");

function request(action) {
  window.linzhuoPhoneHost.request(action, action === "start" && allowInput.checked);
}

function formatBytesMB(bytes) {
  const value = Number(bytes) || 0;
  if (value <= 0) return "";
  return `${(value / (1024 * 1024)).toFixed(1)} MB`;
}

function renderShare() {
  const busy = phone.sharing || phone.pending;
  if (busy) sharePanel.open = true;
  sharePanel.querySelector("summary").textContent = phone.sharing ? "正在共享手机屏幕" :
    phone.pending ? "正在准备共享…" : "共享手机屏幕";
  const needsAccess = allowInput.checked && !phone.accessibility;
  allowInput.disabled = busy;
  accessGuide.hidden = busy || !needsAccess;
  if (!accessGuide.hidden) {
    accessGuide.innerHTML = buildPermissionGuideHtml(phone);
  }
  accessibility.hidden = busy || !needsAccess;
  openAppSettings.hidden = busy || !needsAccess;
  startViewOnly.hidden = busy || !needsAccess;
  start.hidden = busy;
  start.disabled = needsAccess;
  stop.hidden = !busy;
  copy.hidden = !phone.sharing || !phone.invite;
  viewOnlyBtn.hidden = !phone.sharing || !phone.controlRequested;
  linkWarning.hidden = copy.hidden;
  state.textContent = phone.message || (busy ? "正在准备屏幕共享…" : "");
  state.hidden = !state.textContent;
  if (phone.appVersion) {
    appVersionLabel.textContent = `邻桌 Android v${phone.appVersion}`;
  }
  const visitor = phone.sharing && phone.pendingRequest;
  incoming.hidden = !visitor;
  if (visitor) {
    const control = phone.controlRequested ?? phone.inputEnabled;
    document.querySelector("#incoming-title").textContent = control ? "对方请求操作这台手机" : "对方请求观看手机屏幕";
    document.querySelector("#requester-name").textContent = visitor.name;
    document.querySelector("#requester-address").textContent = visitor.address;
    approve.textContent = control ? "允许操作" : "允许观看";
    approve.disabled = reject.disabled = false;
  }
}

function renderUpdate() {
  const supportsUpdate = typeof window.linzhuoPhoneHost?.update === "function";
  checkUpdateBtn.hidden = !supportsUpdate;
  if (!supportsUpdate) {
    updateBanner.hidden = true;
    return;
  }
  if (updateState.currentVersion) {
    appVersionLabel.textContent = `邻桌 Android v${updateState.currentVersion}`;
  }
  const st = updateState.state || "idle";
  const busy = st === "checking" || st === "downloading" || st === "verifying" || st === "installing";
  checkUpdateBtn.disabled = busy;
  checkUpdateBtn.textContent = st === "checking" ? "正在检查…" : "检查更新";

  const showBanner = ["available", "downloading", "verifying", "needPermission", "ready", "installing", "error"].includes(st);
  updateBanner.hidden = !showBanner;
  updateFootStatus.hidden = showBanner || !updateState.message;
  if (!updateFootStatus.hidden) {
    updateFootStatus.textContent = updateState.message;
  }
  if (!showBanner) return;

  const verText = updateState.version ? `v${updateState.version}` : "";
  updateTitle.textContent = st === "downloading" ? `正在下载 ${verText}`
    : st === "verifying" ? `正在校验 ${verText}`
    : st === "needPermission" ? `需要安装权限（${verText}）`
    : st === "ready" ? `已就绪 ${verText}`
    : st === "installing" ? `正在升级 ${verText}`
    : st === "error" ? "检查更新遇到问题"
    : `发现新版本 ${verText}`;

  const sizeLabel = formatBytesMB(updateState.size);
  updateBadge.textContent = updateState.signed
    ? (sizeLabel ? `官方签名 · ${sizeLabel}` : "官方签名")
    : sizeLabel;
  updateBadge.hidden = !updateBadge.textContent;

  updateMessage.textContent = updateState.message || "";
  updateMessage.hidden = !updateMessage.textContent;
  updateNotes.textContent = updateState.notes || "";
  updateNotes.hidden = !updateNotes.textContent || st === "error";

  const showProgress = st === "downloading" || st === "verifying";
  updateProgressWrap.hidden = !showProgress;
  if (showProgress) {
    const pct = st === "verifying" ? 100 : Math.max(0, Math.min(100, Number(updateState.percent) || 0));
    updateProgress.value = pct;
    const recv = formatBytesMB(updateState.received);
    const total = formatBytesMB(updateState.total);
    updateProgressLabel.textContent = st === "verifying"
      ? "校验中…"
      : (recv && total ? `${pct}% (${recv} / ${total})` : `${pct}%`);
  }

  updateActionBtn.hidden = !(st === "available" || st === "ready" || st === "error");
  updateActionBtn.textContent = st === "ready" ? "立即安装" : st === "error" ? "重试检查" : "立即更新";
  updatePermBtn.hidden = st !== "needPermission";
  updateCancelBtn.hidden = st !== "downloading";
  updateOpenBtn.hidden = !(st === "available" || st === "ready" || st === "error");
}

if (typeof window.linzhuoPhoneHost?.request === "function") {
  if (window.linzhuoPhoneHost.nearby) {
    window.linzhuoPhoneHost.resume = new NearbyResume(localStorage, reconnectNearby, () => !document.hidden);
    form.addEventListener("submit", () => window.linzhuoPhoneHost.resume.forget(), true);
  }
  function respond(action) {
    const id = phone.pendingRequest?.id;
    if (!id || !phone.sharing) return;
    approve.disabled = reject.disabled = true;
    window.linzhuoPhoneHost.request(action, false, id);
  }
  approve.addEventListener("click", () => respond("approve"));
  reject.addEventListener("click", () => respond("reject"));
  window.addEventListener("linzhuo-phone-host", ({ detail }) => {
    if (!detail) return;
    if ((phone.sharing || phone.pending) && !detail.sharing && !detail.pending) allowInput.checked = false;
    if (detail.sharing) allowInput.checked = Boolean(detail.controlRequested ?? detail.inputEnabled);
    phone = detail;
    renderShare();
  });
  allowInput.addEventListener("change", renderShare);
  accessibility.addEventListener("click", () => request("accessibility"));
  openAppSettings.addEventListener("click", () => request("appSettings"));
  helpAppSettings.addEventListener("click", () => request("appSettings"));
  startViewOnly.addEventListener("click", () => {
    allowInput.checked = false;
    renderShare();
    request("start");
  });
  start.addEventListener("click", () => request("start"));
  stop.addEventListener("click", () => request("stop"));
  viewOnlyBtn.addEventListener("click", () => request("viewOnly"));
  copy.addEventListener("click", () => request("copy"));
  request("status");
} else {
  sharePanel.hidden = true;
}

if (typeof window.linzhuoPhoneHost?.update === "function") {
  window.addEventListener("linzhuo-phone-update", ({ detail }) => {
    if (!detail) return;
    updateState = detail;
    renderUpdate();
  });
  checkUpdateBtn.addEventListener("click", () => window.linzhuoPhoneHost.update("check"));
  updateActionBtn.addEventListener("click", () => {
    window.linzhuoPhoneHost.update(updateState.state === "error" ? "check" : "download");
  });
  updatePermBtn.addEventListener("click", () => window.linzhuoPhoneHost.update("installPermission"));
  updateCancelBtn.addEventListener("click", () => window.linzhuoPhoneHost.update("cancel"));
  updateOpenBtn.addEventListener("click", () => window.linzhuoPhoneHost.update("openPage", updateState.pageUrl || ""));
  window.linzhuoPhoneHost.update("status");
}
renderUpdate();

const remote = document.querySelector("#remote");
const screen = document.querySelector("#screen");
const screenStage = document.querySelector("#screen-stage");

let inputMode = "touchpad";
let directTouchMode = "left";
let quickKeysOpen = false;
let zoomBarOpen = false;
let lastHostOS = "";
let mobileControls = null;

const quickKeysBar = document.createElement("div");
quickKeysBar.id = "android-quick-keys";
quickKeysBar.className = "phone-quick-keys";
quickKeysBar.setAttribute("role", "toolbar");
quickKeysBar.setAttribute("aria-label", "快捷按键");
quickKeysBar.dataset.viewerUi = "";
quickKeysBar.hidden = true;

function renderQuickKeys(hostOS = "") {
  const keys = getQuickKeys(hostOS);
  const frag = new DocumentFragment();
  for (const item of keys) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "phone-qkey";
    btn.dataset.quickKey = item.id;
    btn.textContent = item.label;
    btn.addEventListener("pointerdown", (ev) => {
      ev.preventDefault();
    });
    btn.addEventListener("click", () => {
      sendRemoteKeyCombo(item.codes);
    });
    frag.append(btn);
  }
  quickKeysBar.replaceChildren(frag);
}
renderQuickKeys();

const zoomBar = document.createElement("div");
zoomBar.id = "android-zoom-bar";
zoomBar.className = "phone-zoom-bar";
zoomBar.setAttribute("role", "toolbar");
zoomBar.setAttribute("aria-label", "画面缩放与适配");
zoomBar.dataset.viewerUi = "";
zoomBar.hidden = true;
zoomBar.innerHTML = `
  <button id="android-zoom-out" type="button" class="phone-qkey" aria-label="缩小画面">−</button>
  <button id="android-zoom-level" type="button" class="phone-qkey phone-zoom-level" title="点击还原 1×">1.0×</button>
  <button id="android-zoom-in" type="button" class="phone-qkey" aria-label="放大画面">+</button>
  <button id="android-zoom-fill" type="button" class="phone-qkey">撑满</button>
  <button id="android-zoom-pan" type="button" class="phone-qkey" aria-pressed="false" hidden>拖动画面</button>
  <span id="android-zoom-hint" class="phone-zoom-hint">双指可捏合缩放</span>`;
for (const btn of zoomBar.querySelectorAll("button")) {
  btn.addEventListener("pointerdown", (ev) => ev.preventDefault());
}
const zoomOutBtn = zoomBar.querySelector("#android-zoom-out");
const zoomLevelBtn = zoomBar.querySelector("#android-zoom-level");
const zoomInBtn = zoomBar.querySelector("#android-zoom-in");
const zoomFillBtn = zoomBar.querySelector("#android-zoom-fill");
const zoomPanBtn = zoomBar.querySelector("#android-zoom-pan");
const zoomHintEl = zoomBar.querySelector("#android-zoom-hint");

const modeSwitch = document.createElement("div");
modeSwitch.className = "phone-mode-switch";
modeSwitch.setAttribute("role", "group");
modeSwitch.setAttribute("aria-label", "操控方式");
const inputModes = [["touchpad", "触控板"], ["direct", "直触"]];
const inputModeButtons = inputModes.map(([mode, label]) => {
  const button = document.createElement("button");
  button.type = "button";
  button.id = `android-mode-${mode}`;
  button.className = "hud-btn phone-mode-btn";
  button.dataset.inputMode = mode;
  button.textContent = label;
  button.addEventListener("click", () => selectInputMode(mode));
  modeSwitch.append(button);
  return button;
});

const directGroup = document.createElement("div");
directGroup.className = "phone-direct-modes";
directGroup.setAttribute("role", "group");
directGroup.setAttribute("aria-label", "直触操作");
const directModes = [["left", "左键"], ["right", "右键"], ["scroll", "滚动"], ["middle", "中键"]];
const directButtons = directModes.map(([mode, label]) => {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "hud-btn";
  button.dataset.touchMode = mode;
  button.textContent = label;
  button.addEventListener("click", () => selectDirectMode(mode));
  directGroup.append(button);
  return button;
});

const quickKeysToggle = document.createElement("button");
quickKeysToggle.type = "button";
quickKeysToggle.id = "android-quick-keys-toggle";
quickKeysToggle.className = "hud-btn";
quickKeysToggle.textContent = "快捷键";
quickKeysToggle.setAttribute("aria-controls", "android-quick-keys");
quickKeysToggle.setAttribute("aria-expanded", "false");
quickKeysToggle.setAttribute("aria-pressed", "false");
quickKeysToggle.addEventListener("pointerdown", (ev) => {
  ev.preventDefault();
});
quickKeysToggle.addEventListener("click", () => {
  setQuickKeysOpen(!quickKeysOpen);
});

const zoomToggle = document.createElement("button");
zoomToggle.type = "button";
zoomToggle.id = "android-zoom-toggle";
zoomToggle.className = "hud-btn phone-zoom-toggle";
zoomToggle.textContent = "缩放";
zoomToggle.setAttribute("aria-controls", "android-zoom-bar");
zoomToggle.setAttribute("aria-expanded", "false");
zoomToggle.setAttribute("aria-pressed", "false");
zoomToggle.addEventListener("pointerdown", (ev) => {
  ev.preventDefault();
});
zoomToggle.addEventListener("click", () => {
  setZoomBarOpen(!zoomBarOpen);
});

function syncZoomControls(zoom = 1, stateObj = null) {
  const currentZoom = Number.isFinite(zoom) ? zoom : MIN_ZOOM;
  const zoomed = currentZoom > ZOOM_ACTIVE_THRESHOLD;
  const fillZoom = stateObj?.fillZoom ?? touchpad?.getFillZoom?.() ?? 1;
  const panActive = Boolean(stateObj?.panMode ?? touchpad?.isPanMode?.());
  const viewOnly = remote.dataset.viewOnly === "true";

  zoomToggle.textContent = zoomed ? `${currentZoom.toFixed(1)}×` : "缩放";
  zoomToggle.setAttribute("aria-pressed", String(zoomBarOpen || zoomed));
  zoomLevelBtn.textContent = `${currentZoom.toFixed(1)}×`;
  zoomOutBtn.disabled = currentZoom <= MIN_ZOOM + 0.02;
  zoomInBtn.disabled = currentZoom >= MAX_ZOOM - 0.02;
  const isNearFill = fillZoom > ZOOM_ACTIVE_THRESHOLD && zoomed && Math.abs(currentZoom - fillZoom) < 0.08;
  zoomFillBtn.textContent = isNearFill ? "适应" : "撑满";
  zoomFillBtn.setAttribute("aria-pressed", String(isNearFill));
  zoomPanBtn.hidden = !zoomed || viewOnly;
  zoomPanBtn.setAttribute("aria-pressed", String(panActive));
  zoomHintEl.hidden = zoomed;
}

const touchpad = attachAndroidTouchpad({
  remote,
  screen,
  screenStage,
  canControl: () => remote.dataset.viewOnly !== "true" && canSendRemoteInput(),
  getInputMode: () => (getActiveSessionInfo().hostOS === "android" ? "direct" : inputMode),
  isAndroidHost: () => getActiveSessionInfo().hostOS === "android",
  isRemotePinch: () => getActiveSessionInfo().remotePinch === true,
  sendPointer: sendRemotePointer,
  releaseDirectInput: releaseRemoteInput,
  onZoomChange: (zoom, stateObj) => syncZoomControls(zoom, stateObj),
});

zoomOutBtn.addEventListener("click", () => touchpad.stepZoom(-1));
zoomInBtn.addEventListener("click", () => touchpad.stepZoom(1));
zoomLevelBtn.addEventListener("click", () => touchpad.resetZoom());
zoomFillBtn.addEventListener("click", () => touchpad.toggleFillZoom());
zoomPanBtn.addEventListener("click", () => touchpad.setPanMode(!touchpad.isPanMode()));

function setQuickKeysOpen(open) {
  const blocked = remote.hidden || remote.dataset.viewOnly === "true" || document.body.dataset.pip === "true";
  quickKeysOpen = Boolean(open) && !blocked;
  if (quickKeysOpen) {
    setZoomBarOpen(false);
    mobileControls?.closeDrawerIfOpen?.();
  }
  quickKeysBar.hidden = !quickKeysOpen;
  quickKeysToggle.setAttribute("aria-expanded", String(quickKeysOpen));
  quickKeysToggle.setAttribute("aria-pressed", String(quickKeysOpen));
}

function setZoomBarOpen(open) {
  const blocked = remote.hidden || document.body.dataset.pip === "true";
  zoomBarOpen = Boolean(open) && !blocked;
  if (zoomBarOpen) {
    if (quickKeysOpen) setQuickKeysOpen(false);
    mobileControls?.closeDrawerIfOpen?.();
  }
  zoomBar.hidden = !zoomBarOpen;
  zoomToggle.setAttribute("aria-expanded", String(zoomBarOpen));
  syncZoomControls(touchpad.getZoom());
}

function selectDirectMode(mode) {
  if (!["left", "right", "scroll", "middle"].includes(mode)) return;
  directTouchMode = mode;
  for (const button of directButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.touchMode === mode));
  }
  if (inputMode === "direct" || getActiveSessionInfo().hostOS === "android") {
    setTouchMode(mode);
  }
}

function selectInputMode(mode) {
  const next = mode === "direct" ? "direct" : "touchpad";
  inputMode = next;
  touchpad.cancelGestures();
  remote.dataset.androidInputMode = next;
  for (const button of inputModeButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.inputMode === next));
  }
  const phoneHost = getActiveSessionInfo().hostOS === "android";
  directGroup.hidden = phoneHost || next !== "direct";
  setTouchMode(phoneHost ? "left" : (next === "touchpad" ? "touchpad" : directTouchMode));
  touchpad.refresh();
}

selectDirectMode("left");
selectInputMode("touchpad");

const nativeUi = window.linzhuoPhoneHost?.ui;
mobileControls = initMobileRemoteControls({
  platform: "android",
  onKeepScreenOn: nativeUi?.keepScreenOn ? active => nativeUi.keepScreenOn(active) : null,
  onSetOrientation: nativeUi?.setOrientation ? mode => nativeUi.setOrientation(mode) : null,
  onWriteClipboard: nativeUi?.writeClipboard ? text => nativeUi.writeClipboard(text) : null,
  touchpad: {
    quickKeysBar,
    zoomBar,
    modeSwitch,
    directGroup,
    quickKeysToggle,
    zoomToggle,
    getInputMode: () => inputMode,
    selectDirectMode,
    getQuickKeysOpen: () => quickKeysOpen,
    setQuickKeysOpen,
    getZoomBarOpen: () => zoomBarOpen,
    setZoomBarOpen,
    getZoom: () => touchpad.getZoom(),
    resetZoom: () => touchpad.resetZoom(),
    setPipActive: (active) => touchpad.setPipActive(active),
    resolveBackAction: resolveAndroidBackAction,
    enterPhoneHost() {
      touchpad.cancelGestures();
      setTouchMode("left");
      touchpad.refresh();
    },
    leavePhoneHost(prevMode) {
      selectInputMode(prevMode || "touchpad");
    },
    onDisconnect() {
      setQuickKeysOpen(false);
      setZoomBarOpen(false);
      selectDirectMode("left");
      selectInputMode("touchpad");
      touchpad.resetSession();
    },
    onActiveSync(info) {
      const hostOS = info.hostOS || "";
      if (hostOS !== lastHostOS) {
        lastHostOS = hostOS;
        renderQuickKeys(hostOS);
      }
      if (info.viewOnly) {
        setQuickKeysOpen(false);
        touchpad.cancelGestures();
      }
      touchpad.refresh();
      syncZoomControls(touchpad.getZoom());
    },
  },
});

window.linzhuoAndroidBack = () => mobileControls.handleBack();

window.addEventListener("linzhuo-phone-pip", ({ detail }) => {
  mobileControls.handlePipChange(Boolean(detail?.active));
});
