// The invitation carries a bearer token. Only use its endpoint in diagnostics.
export function pairingEndpoint(invite) {
  try {
    const url = new URL(invite);
    return url.protocol === "lanremote:" && url.port ? url.host : "";
  } catch {
    return "";
  }
}

export function waitForIce(peer, signal) {
  return new Promise((resolve, reject) => {
    // The answer contains the host's fixed UDP endpoint. Even with no local
    // candidate in this snapshot, the browser can check that endpoint as its
    // interfaces come up; Pion learns the source of those authenticated checks.
    // Bound this wait so a one-time discovery grant can be redeemed in time.
    const timer = setTimeout(finish, 6000);

    function cleanup() {
      clearTimeout(timer);
      peer.removeEventListener("icegatheringstatechange", check);
      signal.removeEventListener("abort", abort);
    }

    function check() {
      if (peer.iceGatheringState === "complete") {
        finish();
      }
    }

    function finish() {
      cleanup();
      resolve();
    }

    function abort() {
      cleanup();
      reject(signal.reason || new DOMException("连接已取消", "AbortError"));
    }

    peer.addEventListener("icegatheringstatechange", check);
    signal.addEventListener("abort", abort, { once: true });
    if (signal.aborted) {
      abort();
    } else {
      check();
    }
  });
}

export function connectionProblem(session) {
  const endpoint = session.endpoint || "被控端";
  switch (session.setupStage) {
    case "local":
      if (session.peer?.iceGatheringState === "gathering") {
        return "浏览器收集局域网 UDP 地址超时。请检查本机网络接口和局域网访问权限。";
      }
      return "浏览器准备本机 WebRTC 连接超时。";
    case "signaling":
      return `等待 ${endpoint} 的配对信令超时。请确认已开启被控，并检查该 TCP 端口的连通性。`;
    case "ice": {
      if (["connected", "completed"].includes(session.peer.iceConnectionState)) {
        return "已找到 UDP 路径，WebRTC 安全连接未能建立。请检查两端的会话日志。";
      }
      // The signaling endpoint can be forwarded while the host advertises a
      // different address inside a VM. Show the actual IPv4 UDP candidate.
      const candidate = /^a=candidate:\S+ 1 udp \d+ (\d+(?:\.\d+){3}) (\d+) typ host\b/im.exec(session.peer.remoteDescription?.sdp || "");
      const target = candidate ? `被控端公布的 UDP 地址为 ${candidate[1]}:${candidate[2]}` : `配对地址为 ${endpoint}`;
      return `配对信令已完成，未能建立 UDP 路径。${target}。请检查路由及该端口的 UDP 入站规则。`;
    }
    case "media":
      if (session.hasFrame) {
        return "已收到远程画面，控制通道未就绪。请检查两端的会话日志。";
      }
      if (session.prevStats?.decoded > 0) {
        return "已解码远程视频，浏览器尚未显示首帧。请检查浏览器的播放状态。";
      }
      if (session.prevStats?.pktsRx > 0) {
        return "已收到 H.264 视频包，尚未解码首帧。请检查被控端编码与主控浏览器的解码日志。";
      }
      if (!session.prevStats) {
        return "WebRTC 已连通，等待视频首帧超时。请检查两端的会话日志。";
      }
      return "WebRTC 已连通，尚未收到视频包。请检查被控端的桌面采集与编码日志。";
    default:
      return "远程连接已中断，请重新连接。";
  }
}
