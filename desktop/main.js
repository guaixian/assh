'use strict';

// assh desktop is a thin Chromium shell around the same local Go service the
// CLI and browser use. The service binds to loopback, keeps its own token, and
// is killed when the window closes.

const { app, BrowserWindow, Menu, dialog, shell } = require('electron');
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

app.setName('assh');

const isMac = process.platform === 'darwin';
const exeName = process.platform === 'win32' ? 'assh.exe' : 'assh';

let server = null;
let win = null;
let quitting = false;
let serverOrigin = '';
let serverLog = '';

function dataHome() {
  return process.env.ASSH_HOME || path.join(os.homedir(), '.assh');
}

function logPath() {
  return path.join(app.getPath('userData'), 'assh-server.log');
}

function appendLog(chunk) {
  const text = String(chunk);
  serverLog += text;
  if (serverLog.length > 200000) serverLog = serverLog.slice(-100000);
  try {
    fs.appendFileSync(logPath(), text);
  } catch (_) {
    // Logging must never take the app down.
  }
}

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
  });
}

function serverBinary() {
  if (app.isPackaged) return path.join(process.resourcesPath, exeName);
  const candidates = [
    path.join(__dirname, 'bin', exeName),
    path.join(__dirname, '..', exeName),
  ];
  return candidates.find((p) => fs.existsSync(p)) || candidates[0];
}

function readToken() {
  try {
    return fs.readFileSync(path.join(dataHome(), 'token'), 'utf8').trim();
  } catch (_) {
    return '';
  }
}

async function waitForServer(base, token, timeoutMs) {
  const started = Date.now();
  while (Date.now() - started < timeoutMs) {
    try {
      const res = await fetch(base + '/api/state', {
        headers: token ? { Authorization: 'Bearer ' + token } : {},
      });
      if (res.ok) return true;
    } catch (_) {
      // The listener may not be up yet.
    }
    await new Promise((r) => setTimeout(r, 200));
  }
  return false;
}

async function startServer() {
  const bin = serverBinary();
  if (!fs.existsSync(bin)) throw new Error('找不到 assh 服务端程序：' + bin);

  try {
    fs.mkdirSync(path.dirname(logPath()), { recursive: true });
  } catch (_) {}
  appendLog(`\n[assh] ${new Date().toISOString()} starting ${bin}\n`);

  const port = await freePort();
  server = spawn(bin, ['serve', '--addr', '127.0.0.1', '--port', String(port)], {
    env: { ...process.env, ASSH_DESKTOP: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });
  server.stdout.on('data', appendLog);
  server.stderr.on('data', appendLog);
  server.on('error', (err) => appendLog(`[assh] spawn error: ${err.message}\n`));
  server.on('exit', (code, signal) => {
    appendLog(`[assh] exited code=${code} signal=${signal}\n`);
    if (!quitting) {
      dialog.showErrorBox(
        'assh 服务已停止',
        `本地服务意外退出（code ${code ?? '—'}）。\n\n日志：${logPath()}`
      );
      app.quit();
    }
  });

  const base = `http://127.0.0.1:${port}`;
  let token = readToken();
  for (let i = 0; i < 50 && !token; i++) {
    await new Promise((r) => setTimeout(r, 100));
    token = readToken();
  }
  if (!(await waitForServer(base, token, 15000))) {
    throw new Error('本地服务启动超时。日志：' + logPath());
  }
  return { base, token };
}

function stopServer() {
  if (!server) return;
  const child = server;
  server = null;
  try {
    child.kill('SIGTERM');
  } catch (_) {}
  const timer = setTimeout(() => {
    try {
      child.kill('SIGKILL');
    } catch (_) {}
  }, 2500);
  if (timer.unref) timer.unref();
}

function isSameOrigin(target) {
  try {
    return new URL(target).origin === serverOrigin;
  } catch (_) {
    return false;
  }
}

function createWindow(base, token) {
  serverOrigin = new URL(base).origin;
  const url = token ? `${base}/?key=${encodeURIComponent(token)}` : `${base}/`;

  win = new BrowserWindow({
    width: 1440,
    height: 900,
    minWidth: 900,
    minHeight: 600,
    title: 'assh',
    backgroundColor: '#f4f4f6',
    show: false,
    autoHideMenuBar: !isMac,
    icon: path.join(__dirname, 'build', 'icon.png'),
    webPreferences: {
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      spellcheck: false,
    },
  });

  win.once('ready-to-show', () => win.show());
  win.on('closed', () => {
    win = null;
  });

  win.webContents.setWindowOpenHandler(({ url: target }) => {
    if (/^https?:/i.test(target) && !isSameOrigin(target)) shell.openExternal(target);
    return { action: 'deny' };
  });
  win.webContents.on('will-navigate', (event, target) => {
    if (isSameOrigin(target)) return;
    event.preventDefault();
    if (/^https?:/i.test(target)) shell.openExternal(target);
  });

  win.loadURL(url);
}

function buildMenu() {
  const template = [
    ...(isMac ? [{ role: 'appMenu' }] : []),
    { role: 'editMenu' },
    { role: 'viewMenu' },
    { role: 'windowMenu' },
    {
      role: 'help',
      submenu: [
        { label: '打开数据目录', click: () => shell.openPath(dataHome()) },
        { label: '查看服务日志', click: () => shell.openPath(logPath()) },
        {
          label: 'assh 项目主页',
          click: () => shell.openExternal('https://github.com/oulanxian/assh'),
        },
      ],
    },
  ];
  Menu.setApplicationMenu(Menu.buildFromTemplate(template));
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on('second-instance', () => {
    if (!win) return;
    if (win.isMinimized()) win.restore();
    win.focus();
  });

  app.whenReady().then(async () => {
    buildMenu();
    try {
      const { base, token } = await startServer();
      createWindow(base, token);
    } catch (err) {
      dialog.showErrorBox('assh 启动失败', `${err.message}\n\n日志：${logPath()}`);
      app.quit();
    }
  });

  app.on('before-quit', () => {
    quitting = true;
    stopServer();
  });
  app.on('window-all-closed', () => app.quit());
}
