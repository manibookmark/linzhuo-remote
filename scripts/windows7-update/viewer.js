const { app, BrowserWindow, dialog, Menu } = require('electron');
const { execFile } = require('child_process');
const fs = require('fs');
const path = require('path');
const { promisify } = require('util');

const runFile = promisify(execFile);
const helper = path.resolve(path.dirname(process.execPath), '..', 'win7-update.exe');
const title = 'Windows 7 兼容版更新';
const checkLabel = '检查 Windows 7 兼容版更新…';
const sixHours = 6 * 60 * 60 * 1000;

async function runHelper(args) {
  const { stdout } = await runFile(helper, args, {
    windowsHide: true, encoding: 'utf8', maxBuffer: 65536,
    timeout: args[0] === 'check' ? 60000 : 30 * 60000
  });
  return JSON.parse(stdout);
}

// Require an idle host as well as an idle viewer. A waiting host could accept
// a new connection while an already-authorized update downloads.
async function safeToRestart(win, launch) {
  if (new URL(win.webContents.getURL()).origin !== launch.origin) return false;
  const key = new URLSearchParams(launch.hash.slice(1)).get('share');
  return win.webContents.executeJavaScript(`(async () => {
    const response = await fetch('/api/host/status', { cache: 'no-store',
      headers: { 'X-LanRemote-Desktop': ${JSON.stringify(key)} },
      signal: AbortSignal.timeout(5000) });
    if (!response.ok) return false;
    const host = await response.json();
    const tabs = document.getElementById('session-tabs');
    const connect = document.getElementById('connect');
    const local = document.getElementById('local-state');
    return host.state === 'idle' && !host.request && tabs?.hidden === true &&
      connect?.disabled === false && local?.dataset.state === 'idle';
  })()`);
}

function enableUpdates(win, launch) {
  let busy = false;
  let installing = false;
  let pendingVersion = '';
  let idleRetry;
  const preference = path.join(app.getPath('userData'), 'auto-install-updates.enabled');
  const menu = Menu.buildFromTemplate([{ label: '帮助', submenu: [
    { id: 'update', label: checkLabel, accelerator: 'F1', click: () => check(true) },
    { id: 'auto-install', label: '空闲时自动安装更新', type: 'checkbox',
      checked: fs.existsSync(preference), click: changePreference }
  ] }]);
  const item = menu.getMenuItemById('update');
  const autoInstall = menu.getMenuItemById('auto-install');
  win.setMenu(menu);
  const show = (message, detail) => dialog.showMessageBox(win, {
    type: 'info', title, message, detail, buttons: ['确定']
  });
  const pauseMessage = '结束远控会话并暂停本机共享后，邻桌会再次提示安装。也可在「帮助」中手动检查。';

  async function changePreference(setting) {
    try {
      if (setting.checked) fs.writeFileSync(preference, '');
      else fs.rmSync(preference, { force: true });
    } catch (error) {
      setting.checked = fs.existsSync(preference);
      await show('无法保存自动更新设置', error.message);
      return;
    }
    clearTimeout(idleRetry);
    if (setting.checked) await check(false, pendingVersion);
  }

  function retryWhenIdle() {
    // Only poll local session state. The install helper rechecks the signed
    // release before downloading, even when the version was found hours ago.
    clearTimeout(idleRetry);
    idleRetry = setTimeout(() => check(false, pendingVersion), 60000);
  }

  async function check(manual, knownVersion = '') {
    if (busy || win.isDestroyed()) return;
    busy = true;
    item.enabled = false;
    autoInstall.enabled = false;
    let accepted = false;
    let started = false;
    try {
      const version = knownVersion || (await runHelper(['check'])).version;
      if (win.isDestroyed()) return;
      if (version === '') {
        pendingVersion = '';
        clearTimeout(idleRetry);
        item.label = checkLabel;
        if (manual) await show('已是最新兼容版', '目前没有适用于此电脑的较新版本。');
        return;
      }
      if (typeof version !== 'string' || !/^\d{1,4}\.\d{1,3}\.\d{1,3}$/.test(version)) {
        throw new Error('更新检查返回了无效的版本号。');
      }
      pendingVersion = version;
      item.label = 'Windows 7 兼容版 ' + version + ' 可更新…';
      autoInstall.checked = fs.existsSync(preference);
      if (!await safeToRestart(win, launch)) {
        if (manual) await show('发现兼容版 ' + version, autoInstall.checked
          ? '当前远控或共享结束后，将自动安装。' : pauseMessage);
        retryWhenIdle();
        return;
      }
      clearTimeout(idleRetry);
      if (!autoInstall.checked) {
        const choice = await dialog.showMessageBox(win, {
          type: 'info', title, message: '发现 Windows 7 兼容版 ' + version,
          detail: '安装器会下载并校验适用于本机的更新。安装完成后将重新打开邻桌。',
          buttons: ['下载并重启', '稍后'], defaultId: 1, cancelId: 1, noLink: true
        });
        if (choice.response !== 0) return;
      }
      if (win.isDestroyed()) return;
      accepted = true;
      // Freeze local input before the final check so a new session cannot start.
      win.setEnabled(false);
      if (!await safeToRestart(win, launch)) {
        win.setEnabled(true);
        retryWhenIdle();
        if (!autoInstall.checked) await show('已暂缓安装', pauseMessage);
        return;
      }
      installing = true;
      win.setTitle('邻桌 · 正在下载并校验更新…');
      win.setProgressBar(2);
      const result = await runHelper(['install', version]);
      if (result.started !== true) throw new Error('安装器尚未启动。');
      started = true;
      installing = false;
      app.quit();
    } catch (error) {
      if (!win.isDestroyed() && (manual || accepted)) {
        win.setEnabled(true);
        await show('更新暂未完成', '请检查网络后从「帮助」重试。\n' +
          (error.stderr?.trim() || error.message));
      }
    } finally {
      installing = false;
      busy = false;
      if (!started && !win.isDestroyed()) {
        item.enabled = true;
        autoInstall.enabled = true;
        if (accepted) {
          win.setEnabled(true);
          win.setTitle('邻桌 Linzhuo');
          win.setProgressBar(-1);
        }
      }
    }
  }

  const first = setTimeout(() => check(false), 10000);
  const periodic = setInterval(() => check(false), sixHours);
  win.on('close', event => { if (installing) event.preventDefault(); });
  win.on('closed', () => {
    clearTimeout(first);
    clearTimeout(idleRetry);
    clearInterval(periodic);
  });
}

// Go starts a loopback server on an available port for each session.
const target = process.argv.find(arg => /^http:\/\/127\.0\.0\.1:\d+\/#share=[A-Za-z0-9]+$/.test(arg));
if (!target) {
  app.quit();
} else {
  const launch = new URL(target);
  app.setPath('userData', path.join(app.getPath('appData'), 'Linzhuo', 'Windows7Viewer'));
  app.commandLine.appendSwitch('disable-background-networking');
  app.commandLine.appendSwitch('autoplay-policy', 'no-user-gesture-required');
  app.whenReady().then(async () => {
    const win = new BrowserWindow({
      title: '邻桌 Linzhuo',
      width: 1120, height: 780,
      autoHideMenuBar: false,
      webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false }
    });
    win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
    win.webContents.on('will-navigate', (event, url) => {
      try {
        if (new URL(url).origin !== launch.origin) event.preventDefault();
      } catch { event.preventDefault(); }
    });
    try {
      await win.loadURL(target);
      enableUpdates(win, launch);
    } catch (error) {
      dialog.showErrorBox('无法打开邻桌界面', error.message);
      app.quit();
    }
  });
  app.on('window-all-closed', () => app.quit());
}
