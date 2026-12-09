const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const { promisify } = require('node:util');
const vm = require('node:vm');

const source = readFileSync(path.join(__dirname, 'viewer.js'), 'utf8');
const target = 'http://127.0.0.1:48733/#share=TEST';
const available = { version: '2026.12.11' };

async function viewer({ args = [target], check = () => available, install = () => ({ started: true }),
  files = new Set() } = {}) {
  const state = { calls: [], dialogs: [], responses: [], quit: 0, host: 'idle',
    tabsHidden: true, connecting: false, enabled: true, events: {}, url: target };
  let ready;
  const app = {
    quit() { state.quit++; }, commandLine: { appendSwitch() {} }, setPath() {},
    getPath() { return 'profile'; }, on() {},
    whenReady: () => ({ then(callback) { ready = callback(); } })
  };
  class BrowserWindow {
    constructor(options) {
      state.options = options;
      this.webContents = {
        getURL: () => state.url,
        setWindowOpenHandler(handler) { state.openWindow = handler; },
        on(name, callback) { state.events[name] = callback; },
        executeJavaScript: code => vm.runInNewContext(code, {
          AbortSignal, fetch: async (endpoint, options) => {
            assert.equal(endpoint, '/api/host/status');
            assert.equal(options.headers['X-LanRemote-Desktop'], 'TEST');
            return { ok: true, json: async () => ({ state: state.host }) };
          },
          document: { getElementById: id => ({
            'session-tabs': { hidden: state.tabsHidden },
            connect: { disabled: state.connecting },
            'local-state': { dataset: { state: state.host } }
          })[id] }
        })
      };
    }
    async loadURL(url) { state.url = url; }
    isDestroyed() { return false; }
    setMenu() {}
    on(name, callback) { state.events[name] = callback; }
    setTitle(value) { state.title = value; }
    setEnabled(value) { state.enabled = value; }
    setProgressBar(value) { state.progress = value; }
  }
  const electron = {
    app, BrowserWindow,
    Menu: { buildFromTemplate(template) {
      [state.item, state.auto] = template[0].submenu;
      return { getMenuItemById: id => template[0].submenu.find(entry => entry.id === id) };
    } },
    dialog: { showMessageBox: async (_, options) => {
      state.dialogs.push(options);
      if (options.buttons.length === 1) return { response: 0 };
      const choice = state.responses.shift();
      return { response: typeof choice === 'function' ? await choice() : choice ?? 1 };
    } }
  };
  function execFile() {}
  execFile[promisify.custom] = async (file, argv, options) => {
    assert.equal(file, 'C:\\Linzhuo\\win7-update.exe');
    assert.equal(options.windowsHide, true);
    state.calls.push(Array.from(argv));
    const result = await (argv[0] === 'check' ? check : install)();
    return { stdout: JSON.stringify(result) };
  };
  vm.runInNewContext(source, {
    URL, URLSearchParams, process: { argv: args, execPath: 'C:\\Linzhuo\\viewer\\electron.exe' },
    require: name => ({ path: path.win32, util: { promisify }, electron,
      fs: { existsSync: file => files.has(file), writeFileSync: file => files.add(file),
        rmSync: file => files.delete(file) },
      child_process: { execFile } })[name],
    setTimeout(callback, delay) {
      const key = delay === 10000 ? 'startup' : 'idleRetry';
      state[key] = callback;
      return key;
    },
    setInterval(callback) { state.periodic = callback; return 2; },
    clearTimeout(key) { delete state[key]; }, clearInterval() { delete state.periodic; }
  });
  await ready;
  return state;
}

test('automatic startup and periodic checks stay silent when current', async () => {
  const s = await viewer({ check: () => ({ version: '' }) });
  await s.startup();
  await s.periodic();
  assert.deepEqual(s.calls, [['check'], ['check']]);
  assert.equal(s.dialogs.length, 0);
  await s.item.click();
  assert.equal(s.dialogs[0].message, '已是最新兼容版');
  s.events.closed();
  assert.equal(s.periodic, undefined);
});

test('postpone and retry from Help without terminating the current app', async () => {
  const s = await viewer();
  await s.startup();
  assert.equal(s.dialogs[0].defaultId, 1);
  assert.deepEqual(s.calls, [['check']]);
  assert.equal(s.quit, 0);
  s.responses.push(0);
  await s.item.click();
  assert.deepEqual(s.calls, [['check'], ['check'], ['install', available.version]]);
  assert.equal(s.quit, 1);
});

test('active viewer, waiting host and pending connections block installation', async () => {
  for (const patch of [{ tabsHidden: false }, { host: 'waiting' }, { host: 'connected' }, { connecting: true }]) {
    const s = await viewer();
    Object.assign(s, patch);
    await s.startup();
    assert.equal(s.dialogs.length, 0);
    await s.item.click();
    assert.match(s.dialogs[0].detail, /结束远控/);
    assert.deepEqual(s.calls, [['check'], ['check']]);
    assert.equal(s.quit, 0);
  }
});

test('a session starting during confirmation postpones the install', async () => {
  const s = await viewer();
  s.responses.push(() => { s.tabsHidden = false; return 0; });
  await s.item.click();
  assert.deepEqual(s.calls, [['check']]);
  assert.equal(s.quit, 0);
  assert.equal(s.enabled, true);
  assert.match(s.dialogs.at(-1).message, /暂缓/);
});

test('no overlapping checks or installs and no exit before a successful handoff', async () => {
  let finish;
  let started;
  const pending = new Promise(resolve => { started = resolve; });
  const s = await viewer({ install: () => { started(); return new Promise(resolve => { finish = resolve; }); } });
  s.responses.push(0);
  const first = s.item.click();
  await pending;
  await s.periodic();
  assert.equal(s.enabled, false);
  assert.equal(s.quit, 0);
  let prevented = false;
  s.events.close({ preventDefault() { prevented = true; } });
  assert.equal(prevented, true);
  finish({ started: true });
  await first;
  assert.deepEqual(s.calls, [['check'], ['install', available.version]]);
  assert.equal(s.quit, 1);
});

test('a helper failure leaves the session open and the update action retryable', async () => {
  let tries = 0;
  const s = await viewer({ install() {
    if (!tries++) throw new Error('校验失败');
    return { started: true };
  } });
  s.responses.push(0, 0);
  await s.startup();
  assert.equal(s.quit, 0);
  assert.equal(s.enabled, true);
  assert.equal(s.progress, -1);
  assert.equal(s.item.enabled, true);
  assert.match(s.dialogs.at(-1).detail, /校验失败/);
  await s.item.click();
  assert.equal(s.quit, 1);
});

test('invalid helper results never start setup or close a session', async () => {
  const malformed = await viewer({ check: () => ({ version: '--bad' }) });
  await malformed.item.click();
  assert.deepEqual(malformed.calls, [['check']]);
  assert.equal(malformed.quit, 0);
  const unstarted = await viewer({ install: () => ({ started: false }) });
  unstarted.responses.push(0);
  await unstarted.item.click();
  assert.equal(unstarted.quit, 0);
  assert.equal(unstarted.enabled, true);
});

test('automatic install requires explicit opt-in, persists it, and honors opt-out', async () => {
  const files = new Set();
  const first = await viewer({ files, check: () => ({ version: '' }) });
  assert.equal(first.auto.checked, false);
  first.auto.checked = true;
  await first.auto.click(first.auto);
  assert.equal(files.size, 1);
  const next = await viewer({ files });
  assert.equal(next.auto.checked, true);
  await next.startup();
  assert.deepEqual(next.calls, [['check'], ['install', available.version]]);
  assert.equal(next.dialogs.length, 0);
  assert.equal(next.quit, 1);
  const after = await viewer({ files });
  after.auto.checked = false;
  await after.auto.click(after.auto);
  assert.equal(files.size, 0);
  await after.startup();
  assert.equal(after.quit, 0);
  assert.equal(after.dialogs.length, 1);
});

test('pending automatic install resumes on idle without duplicate remote checks or downloads', async () => {
  const s = await viewer();
  s.host = 'connected';
  s.auto.checked = true;
  await s.auto.click(s.auto);
  await s.idleRetry();
  assert.deepEqual(s.calls, [['check']]);
  assert.equal(s.dialogs.length, 0);
  s.host = 'idle';
  await s.idleRetry();
  assert.deepEqual(s.calls, [['check'], ['install', available.version]]);
  assert.equal(s.quit, 1);
});

test('postponing an idle notification clears pending retries', async () => {
  const s = await viewer();
  s.tabsHidden = false;
  await s.startup();
  s.tabsHidden = true;
  await s.idleRetry();
  assert.equal(s.dialogs.length, 1);
  assert.equal(s.quit, 0);
  assert.equal(s.idleRetry, undefined);
  assert.deepEqual(s.calls, [['check']]);
});

test('only the local share page launches, and off-origin navigation stays blocked', async () => {
  assert.equal((await viewer({ args: ['https://example.org/#share=TEST'] })).quit, 1);
  const s = await viewer();
  assert.equal(s.options.webPreferences.sandbox, true);
  assert.equal(s.options.webPreferences.nodeIntegration, false);
  assert.equal(s.openWindow().action, 'deny');
  let blocked = false;
  s.events['will-navigate']({ preventDefault() { blocked = true; } }, 'http://127.0.0.1:1234/');
  assert.equal(blocked, true);
});
