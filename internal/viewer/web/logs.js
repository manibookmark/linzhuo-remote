// Client-side diagnostic logger and LAN multi-device log viewer modal.
import { timeoutSignal } from "./compat.js";

export function logClient(tag, message, session = "", level = "info") {
  if (typeof fetch !== "function" || !message) {
    return;
  }
  try {
    void fetch("/api/logs/client", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      keepalive: true,
      body: JSON.stringify({
        level: String(level || "info"),
        tag: String(tag || "ui"),
        session: String(session || ""),
        message: String(message),
      }),
    }).catch(() => {});
  } catch {
    // Never let diagnostic logging disrupt remote control.
  }
}

export function initializeLanLogs(desktopKey) {
  const openBtn = document?.querySelector?.("#open-lan-logs");
  const backdrop = document?.querySelector?.("#logs-backdrop");
  const closeBtn = document?.querySelector?.("#close-logs");
  const refreshBtn = document?.querySelector?.("#logs-refresh");
  const copyBtn = document?.querySelector?.("#logs-copy");
  const downloadBtn = document?.querySelector?.("#logs-download");
  const modeSelect = document?.querySelector?.("#logs-mode");
  const tabsEl = document?.querySelector?.("#logs-tabs");
  const metaEl = document?.querySelector?.("#logs-meta");
  const contentEl = document?.querySelector?.("#logs-content");
  const feedbackEl = document?.querySelector?.("#logs-feedback");
  if (!openBtn || !backdrop || !desktopKey) {
    return;
  }

  let reports = [];
  let formatted = "";
  let selectedIdx = 0;
  let loading = false;
  let feedbackTimer = 0;

  function showFeedback(text = "", isError = false) {
    if (!feedbackEl) {
      return;
    }
    clearTimeout(feedbackTimer);
    feedbackEl.textContent = text;
    feedbackEl.dataset.error = String(isError);
    feedbackEl.hidden = !text;
    if (text) {
      feedbackTimer = setTimeout(() => showFeedback(), isError ? 5000 : 2800);
    }
  }

  function renderSelected() {
    if (!tabsEl || !metaEl || !contentEl) {
      return;
    }
    const frag = new DocumentFragment();
    reports.forEach((rep, idx) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "logs-tab";
      btn.setAttribute("aria-selected", String(idx === selectedIdx));
      const dot = document.createElement("span");
      dot.className = "logs-tab-dot";
      dot.dataset.state = rep.error ? "error" : "ok";
      const title = document.createElement("span");
      const prefix = rep.local ? "本机 · " : "";
      const ver = rep.version ? ` v${rep.version}` : "";
      title.textContent = `${prefix}${rep.device || rep.address || "设备"}${ver}`;
      btn.append(dot, title);
      btn.addEventListener("click", () => {
        selectedIdx = idx;
        renderSelected();
      });
      frag.append(btn);
    });
    tabsEl.replaceChildren(frag);

    const cur = reports[selectedIdx];
    if (!cur) {
      metaEl.textContent = loading ? "正在向局域网内所有设备拉取日志…" : "暂无可显示的设备日志。";
      contentEl.textContent = "";
      return;
    }
    if (cur.error) {
      metaEl.textContent = `${cur.device || "远端设备"} (${cur.address || "未知地址"}) · 拉取失败`;
      contentEl.textContent = `无法获取该设备的日志：\n${cur.error}`;
      return;
    }
    const parts = [
      cur.local ? "本机" : "远端设备",
      `v${cur.version || "?"}`,
      `${cur.os || ""}/${cur.arch || ""}`.replace(/^\/|\/$/g, ""),
      cur.address || "",
      cur.link ? `网络:${cur.link}` : "",
      cur.state ? `状态:${cur.state}` : "",
      cur.serviceMode ? "系统服务" : "",
      cur.activePeer ? `当前主控:${cur.activePeer}` : "",
      cur.display ? `桌面:${cur.display}` : "",
      cur.vdd ? `虚拟屏:${cur.vdd}` : "",
      Array.isArray(cur.peers) ? `已发现${cur.peers.length}台` : "",
      `${Array.isArray(cur.lines) ? cur.lines.length : 0}/${cur.totalLines || 0}行`,
    ].filter(Boolean);
    metaEl.textContent = parts.join(" · ");
    contentEl.textContent = Array.isArray(cur.lines) && cur.lines.length > 0
      ? cur.lines.join("\n")
      : "（该设备当前暂无日志记录）";
    contentEl.scrollTop = contentEl.scrollHeight;
  }

  async function fetchAll() {
    if (loading) {
      return;
    }
    loading = true;
    if (refreshBtn) {
      refreshBtn.disabled = true;
      refreshBtn.textContent = "拉取中…";
    }
    showFeedback("正在并发拉取局域网内所有设备的日志…");
    renderSelected();
    try {
      const mode = modeSelect?.value === "raw" ? "raw" : "summary";
      const response = await fetch(`/api/host/logs?target=all&mode=${encodeURIComponent(mode)}&lines=400`, {
        headers: { "X-LanRemote-Desktop": desktopKey },
        signal: timeoutSignal(10000),
      });
      const result = await response.json();
      if (!response.ok) {
        throw new Error(result?.error || "拉取局域网日志失败");
      }
      const prevAddr = reports[selectedIdx]?.address;
      reports = Array.isArray(result.reports) ? result.reports : [];
      formatted = typeof result.formatted === "string" ? result.formatted : "";
      const keptIdx = prevAddr ? reports.findIndex((r) => r.address === prevAddr) : -1;
      selectedIdx = keptIdx >= 0 ? keptIdx : 0;
      const okCount = reports.filter((r) => !r.error).length;
      showFeedback(`已拉取 ${okCount}/${reports.length} 台设备日志`);
    } catch (error) {
      showFeedback(error instanceof Error && error.message ? error.message : "拉取日志失败", true);
    } finally {
      loading = false;
      if (refreshBtn) {
        refreshBtn.disabled = false;
        refreshBtn.textContent = "刷新全部";
      }
      renderSelected();
    }
  }

  function setOpen(open) {
    backdrop.hidden = !open;
    if (open) {
      void fetchAll();
    }
  }

  openBtn.addEventListener("click", () => setOpen(true));
  closeBtn?.addEventListener("click", () => setOpen(false));
  backdrop.addEventListener("click", (event) => {
    if (event.target === backdrop) {
      setOpen(false);
    }
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && !backdrop.hidden) {
      setOpen(false);
    }
  }, true);
  refreshBtn?.addEventListener("click", () => void fetchAll());
  modeSelect?.addEventListener("change", () => void fetchAll());
  copyBtn?.addEventListener("click", async () => {
    if (!formatted) {
      showFeedback("暂无可复制的日志", true);
      return;
    }
    try {
      if (typeof window.lanremoteClipboard === "function") {
        await window.lanremoteClipboard("write", formatted, desktopKey);
      } else {
        await navigator.clipboard.writeText(formatted);
      }
      showFeedback("已复制全部设备诊断日志到剪贴板");
    } catch {
      showFeedback("复制失败，请点击导出报告", true);
    }
  });
  downloadBtn?.addEventListener("click", () => {
    if (!formatted) {
      showFeedback("暂无可导出的日志", true);
      return;
    }
    const blob = new Blob([formatted], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
    a.href = url;
    a.download = `linzhuo-lan-logs-${stamp}.txt`;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    showFeedback("已导出全网诊断日志报告");
  });
}
