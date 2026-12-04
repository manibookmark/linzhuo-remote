const panel = document.querySelector("#wake-settings");
const form = document.querySelector("#wake-form");
const recent = document.querySelector("#wake-recent");
const picker = document.querySelector("#wake-device");
const macField = document.querySelector("#wake-mac");
const addressField = document.querySelector("#wake-address");
const button = document.querySelector("#wake-send");
const feedback = document.querySelector("#wake-feedback");
const remembered = new Map();

let choices = "";

function macAddress(value) {
  const address = value.trim().toLowerCase().replaceAll("-", ":");
  const hex = address.replaceAll(":", "");
  if (!/^(?:[0-9a-f]{2}:){5}[0-9a-f]{2}$|^[0-9a-f]{12}$/.test(address)
      || hex === "000000000000" || (Number.parseInt(hex.slice(0, 2), 16) & 1)) {
    return "";
  }
  return hex.match(/.{2}/g).join(":");
}

function validIPv4(value) {
  const [address, port, extra] = value.split(":");
  const octets = address.split(".");
  return extra === undefined && (port === undefined || (/^[0-9]{1,5}$/.test(port) && +port > 0 && +port <= 65535))
    && octets.length === 4 && octets.every((octet) => /^[0-9]{1,3}$/.test(octet) && +octet <= 255);
}

function show(message, failed = false) {
  feedback.textContent = message;
  feedback.dataset.error = String(failed);
  feedback.hidden = !message;
}

export function updateWake(status) {
  panel.hidden = status.wake !== true;
  if (panel.hidden) {
    return;
  }
  const online = new Set();
  for (const device of status.devices) {
    const mac = macAddress(typeof device.mac === "string" ? device.mac : "");
    if (mac) {
      online.add(mac);
      remembered.delete(mac);
      remembered.set(mac, { name: device.name, address: device.address || "" });
    }
  }
  while (remembered.size > 32) {
    remembered.delete(remembered.keys().next().value);
  }
  const offline = [...remembered].filter(([mac]) => !online.has(mac));
  const next = JSON.stringify(offline);
  if (next !== choices) {
    choices = next;
    const current = picker.value;
    picker.replaceChildren(new Option("选择设备", ""));
    for (const [mac, device] of offline) {
      picker.add(new Option(device.name, mac));
    }
    if (offline.some(([mac]) => mac === current)) {
      picker.value = current;
    }
    recent.hidden = !offline.length;
  }
}

export function initializeWake(send) {
  picker.addEventListener("change", () => {
    const device = remembered.get(picker.value);
    if (device) {
      macField.value = picker.value;
      addressField.value = device.address;
      show("");
    }
  });

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (button.disabled || panel.hidden) {
      return;
    }
    const mac = macAddress(macField.value);
    const address = addressField.value.trim();
    if (!mac) {
      show("请输入目标电脑的有线网卡 MAC 地址。", true);
      macField.focus();
      return;
    }
    if (address && !validIPv4(address)) {
      show("请输入有效的 IPv4 地址，或留空。", true);
      addressField.focus();
      return;
    }
    button.disabled = true;
    try {
      const result = await send(address ? { mac, address } : { mac });
      if (result?.sent !== true) {
        throw new Error("未能发送唤醒请求。");
      }
      show("已发送唤醒请求。电脑上线后会出现在附近设备中。");
    } catch (error) {
      show(error instanceof Error && error.name === "Error" ? error.message : "未能发送唤醒请求，请重试。", true);
    } finally {
      button.disabled = false;
    }
  });
}
