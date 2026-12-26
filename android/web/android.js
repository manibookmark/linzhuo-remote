import { reconnectNearby } from "./host.js";
import { initMobileRemoteControls } from "./mobile.js";
import { NearbyResume } from "./nearby-resume.js";

document.body.dataset.platform = "android";
const form = document.querySelector("#connection-form");
const connectPanel = form.closest(".settings-block");
connectPanel.querySelector("h3").textContent = "使用配对链接";
connectPanel.querySelector(".section-desc").textContent =
  "也可以粘贴对方手机或电脑上复制的邻桌配对链接。";
document.querySelector("#invite").enterKeyHint = "go";
document.querySelector("#device-list").setAttribute("aria-label", "可连接的设备");

const sharePanel = document.createElement("section");
sharePanel.className = "settings-block phone-share";
sharePanel.innerHTML = `
  <h3>共享手机屏幕</h3>
  <p class="section-desc">在另一台手机或电脑的「附近设备」中选择这台手机，再在这里确认连接。默认仅观看。</p>
  <label class="phone-consent"><input id="phone-allow-input" type="checkbox"> 允许对方操作这台手机</label>
  <div class="phone-actions">
    <button id="phone-enable-accessibility" type="button" class="btn-subtle" hidden>设置远程触控权限</button>
    <button id="phone-start" type="button" class="btn-primary">开启共享</button>
    <button id="phone-copy" type="button" class="btn-subtle" hidden>复制配对链接</button>
    <button id="phone-view-only" type="button" class="btn-subtle" hidden>改为仅观看</button>
    <button id="phone-stop" type="button" class="btn-ghost" hidden>停止共享</button>
  </div>
  <p id="phone-state" role="status" hidden></p>
  <p id="phone-link-warning" class="section-desc" hidden>持有配对链接的设备可直接连接，无需再次确认。请只发给信任的人。</p>`;
connectPanel.before(sharePanel);
const allowInput = sharePanel.querySelector("#phone-allow-input");
const accessibility = sharePanel.querySelector("#phone-enable-accessibility");
const start = sharePanel.querySelector("#phone-start");
const copy = sharePanel.querySelector("#phone-copy");
const viewOnly = sharePanel.querySelector("#phone-view-only");
const stop = sharePanel.querySelector("#phone-stop");
const state = sharePanel.querySelector("#phone-state");
let phone = { sharing: false, pending: false, accessibility: false };
const incoming = document.querySelector("#incoming");
const approve = document.querySelector("#allow-request");
const reject = document.querySelector("#reject-request");

function request(action) {
  window.linzhuoPhoneHost.request(action, action === "start" && allowInput.checked);
}

function renderShare() {
  const busy = phone.sharing || phone.pending;
  const needsAccess = allowInput.checked && !phone.accessibility;
  allowInput.disabled = busy;
  accessibility.hidden = busy || !needsAccess;
  start.hidden = busy;
  start.disabled = needsAccess;
  stop.hidden = !busy;
  copy.hidden = !phone.sharing || !phone.invite;
  viewOnly.hidden = !phone.sharing || !phone.controlRequested;
  sharePanel.querySelector("#phone-link-warning").hidden = copy.hidden;
  state.textContent = phone.message || (busy ? "正在准备屏幕共享…" : "");
  state.hidden = !state.textContent;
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
  start.addEventListener("click", () => request("start"));
  stop.addEventListener("click", () => request("stop"));
  viewOnly.addEventListener("click", () => request("viewOnly"));
  copy.addEventListener("click", () => request("copy"));
  request("status");
} else {
  sharePanel.hidden = true;
}

const nativeUi = window.linzhuoPhoneHost?.ui;
const mobileControls = initMobileRemoteControls({
  platform: "android",
  onKeepScreenOn: nativeUi?.keepScreenOn ? active => nativeUi.keepScreenOn(active) : null,
  onSetOrientation: nativeUi?.setOrientation ? mode => nativeUi.setOrientation(mode) : null,
  onWriteClipboard: nativeUi?.writeClipboard ? text => nativeUi.writeClipboard(text) : null,
});

window.linzhuoAndroidBack = () => mobileControls.handleBack();
