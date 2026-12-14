// assh web console — vanilla JS on a quiet surface: pills, popovers and
// motion that explains what is happening.
(() => {
  'use strict';

  // ---------------------------------------------------------------- helpers
  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const clamp = (n, a, b) => Math.max(a, Math.min(b, n));

  function ago(iso) {
    if (!iso) return '—';
    const t = new Date(iso).getTime();
    if (!t) return '—';
    const d = (Date.now() - t) / 1000;
    if (d < 45) return '刚刚';
    if (d < 3600) return Math.floor(d / 60) + ' 分钟前';
    if (d < 86400) return Math.floor(d / 3600) + ' 小时前';
    if (d < 86400 * 7) return Math.floor(d / 86400) + ' 天前';
    return new Date(t).toLocaleDateString('zh-CN', { month: '2-digit', day: '2-digit' });
  }
  function clock(iso) {
    if (!iso) return '';
    return new Date(iso).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }
  function bytes(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    const u = ['KB', 'MB', 'GB', 'TB', 'PB'];
    let i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
    return n.toFixed(n >= 10 ? 0 : 1) + ' ' + u[i];
  }
  function dur(ms) {
    ms = Number(ms) || 0;
    if (ms < 1000) return ms + 'ms';
    if (ms < 60000) return (ms / 1000).toFixed(1) + 's';
    return Math.floor(ms / 60000) + 'm ' + Math.round((ms % 60000) / 1000) + 's';
  }
  function trunc(s, n) { s = String(s ?? ''); return s.length > n ? s.slice(0, n) + '…' : s; }
  function pct(n) { return clamp(Number(n) || 0, 0, 100); }
  function splitWords(v) {
    return String(v || '').split(/[\n,，;；]+/).map((x) => x.trim()).filter(Boolean);
  }
  function bytesToGo(v) { return v == null ? '—' : bytes(v); }

  // ---------------------------------------------------------------- state
  const S = {
    state: null,
    page: 'overview',
    arg: '',
    runs: [],
    runTotal: 0,
    histFilter: { q: '', hostId: '', status: '', via: '' },
    histSel: null,
    drawer: null,
    terminalHost: localStorage.getItem('assh.term') || '',
    quick: { hostId: '', output: '', runId: '', status: '' },
    chat: { sessions: [], id: '', msgs: [], selectedHosts: [], sending: false, streaming: null, masked: 0, sessionLoaded: false },
    probes: {},
    plugins: null,
    pluginQuery: '',
    masking: null,
    maskLog: [],
    aiModels: [],
    maskSel: null,
    maskOpen: '',
    maskRange: 30,
    setTab: 'general',
    settings: null,
    approvals: [],
    activity: [],
    activityOpen: false,
    hostLive: {},
    rt: { sel: '', pin: false, day: '', depth: 'all', group: '', source: '', hide: false, live: [], detail: {}, loading: {}, paths: {}, replay: null, replaySpeed: 1, bodies: false },
    live: { series: Array.from({ length: 60 }, () => ({ e: 0, c: 0 })), events: 0, cmds: 0, total: 0, seeded: false, timer: 0, wagTimer: 0, lastWag: 0, statePoll: 0 },
    palette: { open: false, idx: 0, items: [] },
    evRuns: new Map(),
  };

  function hostById(id) { return (S.state?.hosts || []).find((h) => h.id === id || h.name === id); }
  function isOnline(h) { return h.online || (h.lastStatus === 'online' && h.lastSeen && Date.now() - new Date(h.lastSeen).getTime() < 900000); }
  const PAGES = {
    overview: { title: '总览', sub: '所有服务器，一处掌握' },
    hosts: { title: '服务器', sub: '连接、诊断与日常维护' },
    routing: { title: '路由', sub: '所有服务器的实时交互状态' },
    groups: { title: '路由分组', sub: '按分组查看服务器与实时请求' },
    terminal: { title: '终端', sub: '真实 SSH 会话，输入即达' },
    history: { title: '命令历史', sub: '每一次执行的命令与输出' },
    chat: { title: '对话运维', sub: '用自然语言管理多台服务器' },
    insights: { title: '洞察', sub: '负载、内存、磁盘与运行状态' },
    plugins: { title: '插件', sub: '把团队自己的运维能力接进来' },
    masking: { title: '脱敏', sub: '真实凭据永不离开这台机器' },
    settings: { title: '设置', sub: 'AI、安全与本地数据' },
  };

  // ---------------------------------------------------------------- api
  async function api(path, opts = {}) {
    const init = Object.assign({ headers: {} }, opts);
    if (opts.body && typeof opts.body !== 'string' && !(opts.body instanceof FormData)) {
      init.body = JSON.stringify(opts.body);
      init.headers['Content-Type'] = 'application/json';
    }
    const r = await fetch('/api' + path, init);
    if (!r.ok) {
      let msg = 'HTTP ' + r.status;
      try { const j = await r.json(); if (j && j.error) msg = j.error; } catch (_) {}
      const e = new Error(msg);
      e.status = r.status;
      throw e;
    }
    const ct = r.headers.get('content-type') || '';
    if (ct.includes('application/json')) return r.json();
    return r.text();
  }

  // Toasts pause while hovered (so a long message can actually be read),
  // identical repeats merge into a count instead of stacking, lifetime
  // scales with text length, and an optional action button can ride along.
  function toast(title, desc = '', kind = 'info', action = null) {
    const root = $('#toasts');
    if (!root) return;
    const key = kind + '|' + title + '|' + desc;
    const icons = { ok: '✓', err: '✕', warn: '!', info: '·' };
    let el = [...root.children].find((c) => c.dataset.key === key);
    if (el) {
      const n = Number(el.dataset.n || 1) + 1;
      el.dataset.n = String(n);
      let badge = el.querySelector('.tcount');
      if (!badge) {
        badge = document.createElement('span');
        badge.className = 'tcount';
        el.querySelector('.tt')?.appendChild(badge);
      }
      badge.textContent = '×' + n;
      el._restart?.();
      return;
    }
    el = document.createElement('div');
    el.className = 'toast ' + kind;
    el.dataset.key = key;
    el.dataset.n = '1';
    el.innerHTML = `<span class="ti">${icons[kind] || '·'}</span><div class="tb"><div class="tt">${esc(title)}</div>${desc ? `<div class="td">${esc(desc)}</div>` : ''}</div>`
      + (action ? `<button class="toast-act">${esc(action.label)}</button>` : '');
    root.appendChild(el);
    const life = Math.max(3400, Math.min(8000, 2600 + (title.length + desc.length) * 55));
    let timer = 0, startedAt = 0, remaining = life;
    const dismiss = () => { el.classList.add('out'); setTimeout(() => el.remove(), 240); };
    const arm = () => { startedAt = Date.now(); timer = setTimeout(dismiss, remaining); };
    el._restart = () => { clearTimeout(timer); remaining = life; arm(); };
    el.addEventListener('pointerenter', () => { clearTimeout(timer); remaining -= Date.now() - startedAt; });
    el.addEventListener('pointerleave', arm);
    el.querySelector('.toast-act')?.addEventListener('click', () => { dismiss(); action.fn?.(); });
    arm();
  }

  // One shared tooltip: first hover waits a beat, sweeping across a row of
  // targets after that is instant. Position is clamped to the viewport.
  const tipState = { el: null, timer: 0, lastHide: 0, target: null };
  function tipEl() {
    if (!tipState.el) {
      tipState.el = document.createElement('div');
      tipState.el.id = 'tooltip';
      tipState.el.setAttribute('role', 'tooltip');
      document.body.appendChild(tipState.el);
    }
    return tipState.el;
  }
  function showTip(target) {
    const text = target.dataset.tip;
    if (!text) return;
    const el = tipEl();
    el.textContent = text;
    el.classList.add('on');
    const r = target.getBoundingClientRect();
    const w = el.offsetWidth, h = el.offsetHeight;
    const x = Math.max(8, Math.min(window.innerWidth - w - 8, r.left + r.width / 2 - w / 2));
    const y = r.top - h - 8 >= 8 ? r.top - h - 8 : r.bottom + 8;
    el.style.transform = `translate(${Math.round(x)}px, ${Math.round(y)}px)`;
    tipState.target = target;
  }
  function hideTip() {
    clearTimeout(tipState.timer);
    if (tipState.el?.classList.contains('on')) tipState.lastHide = Date.now();
    tipState.el?.classList.remove('on');
    tipState.target = null;
  }
  function bindTips() {
    document.addEventListener('pointerover', (e) => {
      const t = e.target.closest?.('[data-tip]');
      if (!t || t === tipState.target) return;
      clearTimeout(tipState.timer);
      const delay = Date.now() - tipState.lastHide < 700 ? 50 : 420;
      tipState.timer = setTimeout(() => showTip(t), delay);
    });
    document.addEventListener('pointerout', (e) => {
      const t = e.target.closest?.('[data-tip]');
      if (t && !t.contains(e.relatedTarget)) hideTip();
    });
    document.addEventListener('focusin', (e) => {
      const t = e.target.closest?.('[data-tip]');
      if (t) { clearTimeout(tipState.timer); tipState.timer = setTimeout(() => showTip(t), 120); }
    });
    document.addEventListener('focusout', hideTip);
    document.addEventListener('scroll', hideTip, true);
    document.addEventListener('pointerdown', hideTip, true);
  }

  // ---------------------------------------------------------------- modal
  function openModal(html) {
    const root = $('#modalRoot');
    root.innerHTML = `<div class="modal-back" data-backdrop><div class="modal" role="dialog" aria-modal="true">${html}</div></div>`;
    const back = $('[data-backdrop]', root);
    const dismiss = (e) => { if (e.target === back) closeModal(); };
    back.addEventListener('pointerdown', dismiss);
    back.addEventListener('click', dismiss);
    const input = root.querySelector('input, textarea, select');
    if (input) setTimeout(() => input.focus(), 30);
    return root.querySelector('.modal');
  }
  function openWide(html) {
    openModal(html);
    $('.modal', $('#modalRoot'))?.classList.add('wide');
  }
  function closeModal() { S.approvalSeq = (S.approvalSeq || 0) + 1; if (S.confirmResolve) { const r = S.confirmResolve; S.confirmResolve = null; r(false); } const el = $('#modalRoot'); if (el) el.innerHTML = ''; }

  function confirmModal(title, body, okLabel = '确认', danger = true) {
    return new Promise((resolve) => {
      openModal(`
        <div class="modal-head"><div><h2>${esc(title)}</h2></div></div>
        <div class="modal-body"><p style="margin:0;font-size:12.5px;color:var(--fg-2)">${body}</p></div>
        <div class="modal-foot"><span class="spacer"></span>
          <button class="btn" data-cancel>取消</button>
          <button class="btn ${danger ? 'danger' : 'primary'}" data-ok>${esc(okLabel)}</button>
        </div>`);
      S.confirmResolve = resolve;
      $('#modalRoot [data-ok]').onclick = () => { S.confirmResolve = null; closeModal(); resolve(true); };
      $('#modalRoot [data-cancel]').onclick = () => { S.confirmResolve = null; closeModal(); resolve(false); };
    });
  }

  // ---------------------------------------------------------------- activity
  const EV_META = {
    run_start: { ic: '▸', kind: 'run', label: '执行命令' },
    approval: { ic: '!', kind: 'warn', label: '等待审批' },
    host_probe: { ic: '◔', kind: 'ok', label: '采集主机信息' },
    hosts_changed: { ic: '▤', kind: '', label: '服务器变更' },
    terminal: { ic: '▸', kind: 'run', label: '终端会话' },
    chat_tool_start: { ic: '✳', kind: 'run', label: 'AI 调用工具' },
    chat_masked: { ic: '◍', kind: 'ok', label: '已脱敏' },
    run_end: { ic: '✓', kind: 'ok', label: '命令结束' },
    approval_decided: { ic: '✓', kind: 'warn', label: '审批已处理' },
  };

  function activityEvent(kind, data) {
    const meta = EV_META[kind] || { ic: '·', kind: '', label: kind };
    let title = meta.label, sub = '', cmd = '', host = '';
    if (kind === 'run_start' || kind === 'run_end') {
      host = data.hostName || data.host || '';
      cmd = data.command || '';
      title = kind === 'run_start' ? `在 ${host} 执行命令` : `${host} 执行${data.status === 'success' ? '完成' : '结束'}`;
      sub = kind === 'run_start' ? (data.risk || '') : (data.status || '');
    } else if (kind === 'approval') {
      host = data.hostName || '';
      cmd = data.command || '';
      title = `${host} 请求审批`;
      sub = data.risk || '';
    } else if (kind === 'host_probe') {
      host = data.host || '';
      title = `${host} 信息已采集`;
    } else if (kind === 'hosts_changed') {
      title = '服务器列表已更新';
      sub = data.reason || '';
    } else if (kind === 'terminal') {
      host = data.host || '';
      title = `${host} 终端${data.state === 'open' ? '已连接' : '已断开'}`;
    } else if (kind === 'chat_tool_start') {
      title = 'AI 调用 ' + (data.name || '工具');
      cmd = typeof data.arguments === 'string' ? data.arguments : '';
    } else if (kind === 'chat_masked') {
      title = `已脱敏 ${data.count || 0} 处敏感信息`;
    } else if (kind === 'approval_decided') {
      title = '审批已' + (data.status === 'approved' ? '通过' : '拒绝');
    }
    return { id: 'ev' + Math.random().toString(36).slice(2), kind, ic: meta.ic, tone: meta.kind, title, sub, cmd, host, actor: data.actor || '', at: new Date().toISOString(), stream: '', runId: data.runId || data.id || '', status: data.status || '' };
  }

  function noteLive(kind, data) {
    if (!data) data = {};
    // An approval decision carries no host, only the approval id. Resolve it
    // against the hosts that were waiting on that id.
    if (kind === 'approval_decided') {
      for (const x of Object.values(S.hostLive)) {
        if (x.approvals && data.id) x.approvals.delete(data.id);
        x.state = liveState(x);
      }
      return;
    }
    const name = data.hostName || data.host || '';
    if (!name) return;
    const x = S.hostLive[name] || (S.hostLive[name] = { running: 0, last: 0, cmd: '', state: 'idle', events: 0, source: '', lastStatus: '', approvals: new Set() });
    x.last = Date.now();
    x.events++;
    if (kind === 'run_start') {
      x.running++;
      x.cmd = data.command || '';
      x.source = data.via || data.source || 'web';
    } else if (kind === 'run_end') {
      x.running = Math.max(0, x.running - 1);
      x.lastStatus = data.status || '';
      x.cmd = '';
    } else if (kind === 'terminal') {
      x.termOpen = data.state === 'open';
      if (x.termOpen) x.source = 'terminal';
    } else if (kind === 'host_probe') {
      x.probeAt = Date.now();
      x.source = 'probe';
    } else if (kind === 'approval') {
      if (data.id) x.approvals.add(data.id);
      x.source = data.actor || 'ai';
    }
    x.state = liveState(x);
  }
  // A host's state is a priority, not a single last event: a command runs on
  // top of an open terminal, a probe is a short pulse, and an approval waits
  // until someone decides it.
  function liveState(x) {
    if (!x) return 'idle';
    if (x.running) return 'run';
    if (x.termOpen) return 'terminal';
    if (x.approvals && x.approvals.size) return 'approval';
    if (x.probeAt && Date.now() - x.probeAt < 5000) return 'probe';
    return 'idle';
  }
  function rebuildHostLive() {
    S.hostLive = {};
    for (const ev of S.activity.slice().reverse()) {
      const data = { host: ev.host, hostName: ev.host, command: ev.cmd, status: ev.status, via: 'web' };
      if (ev.kind === 'terminal') data.state = /已连接/.test(ev.title) ? 'open' : 'closed';
      noteLive(ev.kind, data);
    }
    syncApprovals();
  }
  // Keep each host's waiting approvals in step with the authoritative list,
  // so a decision made in another tab clears the routing badge too.
  function syncApprovals() {
    const ids = new Set((S.approvals || []).map((a) => a.id));
    for (const x of Object.values(S.hostLive)) {
      if (!x.approvals) continue;
      for (const id of [...x.approvals]) if (!ids.has(id)) x.approvals.delete(id);
    }
    for (const a of S.approvals || []) {
      if (!a.hostName) continue;
      const x = S.hostLive[a.hostName] || (S.hostLive[a.hostName] = { running: 0, last: 0, cmd: '', state: 'idle', events: 0, source: '', lastStatus: '', approvals: new Set() });
      if (a.id) x.approvals.add(a.id);
    }
    for (const x of Object.values(S.hostLive)) x.state = liveState(x);
    updateApprovalBadge();
  }

  // A standing place to confirm: the topbar shield appears as soon as a
  // request is waiting, and stays as a quiet mode light when auto-accept is on.
  function approvalMode() {
    return (S.settings?.approvalMode || S.state?.approvalMode) === 'auto' ? 'auto' : 'ask';
  }
  function updateApprovalBadge() {
    const n = (S.approvals || []).length;
    const auto = approvalMode() === 'auto';
    const b = $('#approvalsBtn');
    if (!b) return;
    b.hidden = n === 0 && !auto;
    b.classList.toggle('auto', auto && n === 0);
    b.title = n ? `${n} 个写操作等待审批` : auto ? '自动接受已开启 · 点击管理' : '审批队列';
    b.setAttribute('aria-label', b.title);
    const c = $('#approvalCount');
    if (c) { c.hidden = n === 0; c.textContent = n > 9 ? '9+' : String(n); }
  }

  function pushActivity(kind, data) {
    if (!data) data = {};
    S.live.events++;
    noteLive(kind, data);
    if (kind === 'run_start') { S.live.cmds++; wagLogo(); }
    if (kind === 'terminal') wagLogo();
    if (kind === 'run_output') {
      const ev = S.evRuns.get(data.runId);
      if (ev) { ev.stream = (ev.stream + (data.chunk || '')).slice(-4000); renderActivity(); }
      return;
    }
    if (kind === 'run_end') {
      const ev = S.evRuns.get(data.id || data.runId);
      if (ev) {
        ev.tone = data.status === 'success' ? 'ok' : 'err';
        ev.sub = data.status;
        ev.title = `${data.hostName || ev.host} ${data.status === 'success' ? '完成' : '失败'}`;
      } else {
        S.activity.unshift(activityEvent('run_end', data));
      }
      renderActivity();
      if (S.page === 'routing') rtLive('run_end', data);
      return;
    }
    const ev = activityEvent(kind, data);
    if (kind === 'run_start' && ev.runId) S.evRuns.set(ev.runId, ev);
    if (kind === 'run_start' || kind === 'approval' || kind === 'chat_tool_start') S.activity.unshift(ev);
    else S.activity.unshift(ev);
    if (S.activity.length > 120) S.activity.length = 120;
    renderActivity();
    if (S.page === 'routing') rtLive(kind, data);
  }

  function renderActivity() {
    const body = $('#activityBody');
    if (!body) return;
    if (!S.activity.length) {
      body.innerHTML = `<div class="empty" style="padding:26px 12px"><div class="icon">◌</div><p>还没有活动。连接服务器或与 AI 对话，这里会实时显示每一条命令。</p></div>`;
    } else {
      body.innerHTML = S.activity.slice(0, 80).map((ev) => `
        <div class="ev ${ev.tone || ''}">
          <div class="ev-ic">${esc(ev.ic)}</div>
          <div class="ev-main">
            <div class="ev-title"><b>${esc(trunc(ev.title, 46))}</b>${ev.sub ? ` <span class="faint">${esc(ev.sub)}</span>` : ''}</div>
            <div class="ev-meta">${ev.at ? `<span>${clock(ev.at)}</span>` : ''}${ev.runId ? `<span class="mono">${esc(trunc(ev.runId, 12))}</span>` : ''}</div>
            ${ev.cmd ? `<div class="ev-cmd">${esc(ev.cmd)}</div>` : ''}
            ${ev.stream ? `<div class="ev-stream">${esc(ev.stream)}</div>` : ''}
          </div>
        </div>`).join('');
    }
    const count = $('#activityCount');
    if (count) count.textContent = String(S.activity.length);
    const sub = $('#activitySub');
    if (sub) {
      const n = S.state?.stats?.hosts || 0;
      const online = S.state?.stats?.online || 0;
      sub.textContent = `${n} 台服务器 · ${online} 在线`;
    }
  }

  function setActivity(open) {
    S.activityOpen = open;
    const el = $('#activity');
    if (!el) return;
    el.classList.toggle('on', open);
    el.classList.toggle('off', !open);
    document.body.classList.toggle('activity-open', open);
  }

  // ---------------------------------------------------------------- live telemetry
  // The mark reacts the same way: the chevron nudges and the cursor blinks
  // when a command starts, not on a loop, so motion always means something
  // happened.
  function wagLogo() {
    const logo = $('#brandLogo');
    if (!logo) return;
    const now = Date.now();
    if (now - S.live.lastWag < 450) return;
    S.live.lastWag = now;
    logo.classList.remove('wag');
    void logo.offsetWidth; // force a reflow so the keyframes restart
    logo.classList.add('wag');
    clearTimeout(S.live.wagTimer);
    S.live.wagTimer = setTimeout(() => logo.classList.remove('wag'), 950);
  }

  // Seed the chart from the replayed activity so it is not empty on load.
  function seedLive() {
    if (S.live.seeded) return;
    S.live.seeded = true;
    const now = Date.now();
    for (const ev of S.activity) {
      const t = new Date(ev.at || 0).getTime();
      if (!t) continue;
      const age = (now - t) / 1000;
      if (age < 0 || age > 60) continue;
      const idx = clamp(59 - Math.floor(age), 0, 59);
      S.live.series[idx].e++;
      if (ev.kind === 'run_start') S.live.series[idx].c++;
    }
    S.live.total = S.live.series.reduce((n, s) => n + s.e, 0);
  }

  function sampleLive() {
    const series = S.live.series;
    series.push({ e: S.live.events, c: S.live.cmds });
    S.live.total += S.live.events;
    while (series.length > 60) series.shift();
    S.live.events = 0;
    S.live.cmds = 0;
    paintLive();
  }

  function linePath(pts) {
    if (!pts.length) return '';
    let d = 'M' + pts[0][0].toFixed(1) + ',' + pts[0][1].toFixed(1);
    for (let i = 1; i < pts.length; i++) {
      const a = pts[i - 1], b = pts[i], mx = (a[0] + b[0]) / 2;
      d += 'C' + mx.toFixed(1) + ',' + a[1].toFixed(1) + ' ' + mx.toFixed(1) + ',' + b[1].toFixed(1) + ' ' + b[0].toFixed(1) + ',' + b[1].toFixed(1);
    }
    return d;
  }

  function paintLive() {
    const svg = $('#liveChart');
    if (!svg) return;
    const series = S.live.series;
    const w = svg.clientWidth || 640;
    const h = svg.clientHeight || 148;
    const padT = 10, padB = 12, inner = h - padT - padB;
    let peak = 1;
    for (const s of series) peak = Math.max(peak, s.e, s.c);
    const max = Math.max(3, peak * 1.25);
    const pts = (key) => series.map((s, i) => [(i / 59) * w, padT + inner - (s[key] / max) * inner]);
    const ev = pts('e'), cm = pts('c');
    const base = (h - padB).toFixed(1);
    $('#liveArea')?.setAttribute('d', linePath(ev) + 'L' + w.toFixed(1) + ',' + base + ' L0,' + base + ' Z');
    $('#liveLine')?.setAttribute('d', linePath(ev));
    $('#liveCmd')?.setAttribute('d', linePath(cm));
    const last = ev[ev.length - 1] || [w, h - padB];
    for (const id of ['liveHead', 'liveRing']) {
      const c = document.getElementById(id);
      if (c) { c.setAttribute('cx', last[0].toFixed(1)); c.setAttribute('cy', last[1].toFixed(1)); }
    }
    const sumE = series.reduce((n, s) => n + s.e, 0);
    const sumC = series.reduce((n, s) => n + s.c, 0);
    const set = (id, v) => { const el = document.getElementById(id); if (el) el.textContent = v; };
    set('liveRate', String(sumE));
    set('liveRateBig', String(sumE));
    set('liveCmds', String(sumC));
    set('liveTotal', String(S.live.total));
    const active = series.slice(-3).some((s) => s.e > 0);
    $$('.flow-node, .flow-link').forEach((el) => el.classList.toggle('hot', active));
  }

  function startLive() {
    if (S.live.timer) return;
    S.live.timer = setInterval(sampleLive, 1000);
  }

  // ---------------------------------------------------------------- theme
  function syncThemeButton() {
    const dark = document.documentElement.dataset.theme === 'dark';
    const b = $('#themeBtn');
    if (b) b.innerHTML = dark
      ? '<svg viewBox="0 0 20 20" width="17" height="17" aria-hidden="true"><circle cx="10" cy="10" r="3.6" fill="none" stroke="currentColor" stroke-width="1.5"/><g stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M10 2.2v1.6M10 16.2v1.6M2.2 10h1.6M16.2 10h1.6M4.5 4.5l1.1 1.1M14.4 14.4l1.1 1.1M15.5 4.5l-1.1 1.1M5.6 14.4l-1.1 1.1"/></g></svg>'
      : '<svg viewBox="0 0 20 20" width="17" height="17" aria-hidden="true"><path d="M16.5 12.2A6.8 6.8 0 0 1 7.8 3.5 6.9 6.9 0 1 0 16.5 12.2Z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/></svg>';
    b.title = dark ? '切换到浅色' : '切换到深色';
  }

  // ---------------------------------------------------------------- data
  async function refreshState(soft = false) {
    if (S.refreshing) return;
    S.refreshing = true;
    try {
      const st = await api('/state');
      S.state = st;
      S.approvals = st.approvals || [];
      syncApprovals();
      const hc = $('#navHostCount');
      if (hc) hc.textContent = String(st.stats?.hosts ?? 0);
      const activityCount = $('#activityCount');
      if (activityCount) activityCount.textContent = String(S.activity.length);
      if (!S.activity.length && st.activity?.length) {
        S.activity = st.activity.slice().reverse().map((ev) => activityEvent(ev.type, ev.data || {}));
        rebuildHostLive();
      }
      renderActivity();
      if (S.page === 'routing' && soft) rtRefresh();
      if (S.page === 'overview' || S.page === 'hosts' || S.page === 'insights') {
        if (!soft) render();
      }
    } catch (e) {
      if (!soft) toast('无法连接服务', e.message, 'err');
    } finally {
      S.refreshing = false;
    }
  }
  // CLI and MCP run in other processes and share only the local database, so
  // their new requests and approvals can arrive without an SSE frame. A quiet
  // poll keeps routing and the approval badge honest while the tab is awake.
  function startStatePoll() {
    if (S.live.statePoll) return;
    S.live.statePoll = setInterval(() => {
      if (document.hidden) return;
      refreshState(true);
    }, 8000);
  }

  function debounce(fn, ms = 300) {
    let t;
    return (...args) => { clearTimeout(t); t = setTimeout(() => fn(...args), ms); };
  }
  const refreshSoon = debounce(() => refreshState(true), 350);
  const rtLogSoon = debounce(() => { if (S.page === 'routing') renderRoutingLog(); }, 180);

  // ---------------------------------------------------------------- SSE
  function connectEvents() {
    const es = new EventSource('/api/events');
    es.addEventListener('hello', () => {
      const foot = $('#activityFoot');
      if (foot) foot.innerHTML = '<span class="live-dot"></span><span>SSE 已连接</span>';
    });
    es.onerror = () => {
      const foot = $('#activityFoot');
      if (foot) foot.innerHTML = '<span class="dot" style="color:var(--red)"></span><span>连接中断，正在重试…</span>';
    };
    const on = (name, fn) => es.addEventListener(name, (e) => {
      let data = {};
      try { data = JSON.parse(e.data); } catch (_) { return; }
      try { fn(data); } catch (err) { console.error(name, err); }
    });

    on('run_start', (d) => {
      pushActivity('run_start', d);
      const dot = $('#activityDot'); if (dot) dot.hidden = false;
    });
    on('run_output', (d) => {
      pushActivity('run_output', d);
      if (S.page === 'routing' && S.rt.sel === d.runId) rtLogSoon();
      if (S.quick.runId === d.runId) {
        S.quick.output = (S.quick.output + (d.chunk || '')).slice(-60000);
        const out = $('#quickOut');
        if (out) { out.textContent = S.quick.output; out.scrollTop = out.scrollHeight; }
      }
    });
    on('run_end', (d) => {
      pushActivity('run_end', d);
      if (S.quick.runId === d.id) { S.quick.status = d.status; const st = $('#quickStatus'); if (st) st.innerHTML = runStatus(d.status, d.exitCode); }
      if (S.page === 'history') loadHistory().then(render);
      refreshSoon();
    });
    on('approval', (d) => {
      pushActivity('approval', d);
      if (!S.approvals.some((a) => a.id === d.id)) S.approvals.unshift(d);
      updateApprovalBadge();
      toast('需要审批', `${d.hostName || ''} · ${trunc(d.command || '', 60)}`, 'warn', { label: '处理', fn: () => openApprovals() });
      if (S.page === 'chat') { S.chat.pendingApproval = d; const v = $('#chatInput')?.value; render(); const ta = $('#chatInput'); if (ta && v) ta.value = v; }
      if (S.page === 'overview' || S.page === 'hosts') { const v = $('#quickCmd')?.value; render(); const q = $('#quickCmd'); if (q && v) { q.value = v; q.focus(); } }
      if ($('#modalRoot .modal.approval-inbox')) openApprovals();
      const dot = $('#activityDot'); if (dot) dot.hidden = false;
    });
    on('approval_decided', (d) => {
      pushActivity('approval_decided', d);
      S.approvals = S.approvals.filter((a) => a.id !== d.id);
      if (S.chat.pendingApproval?.id === d.id) { S.chat.pendingApproval = null; if (S.page === 'chat') render(); }
      updateApprovalBadge();
      refreshSoon();
      if ($('#modalRoot .modal.approval-inbox')) { if (S.approvals.length) openApprovals(); else closeModal(); }
      if (S.page === 'routing') { rtApprovalDecided(d); rtRefresh(); }
    });
    on('hosts_changed', () => { pushActivity('hosts_changed', {}); refreshSoon(); });
    on('host_probe', (d) => {
      pushActivity('host_probe', d);
      if (d.hostId) S.probes[d.hostId] = d.probe;
      if (S.page === 'insights') render();
    });
    on('terminal', (d) => pushActivity('terminal', d));
    on('chat_session', (d) => {
      if (d.id) { S.chat.id = d.id; }
    });
    on('chat_delta', (d) => {
      if (d.sessionId && S.chat.id && d.sessionId !== S.chat.id) return;
      if (!S.chat.streaming) S.chat.streaming = { text: '', steps: [] };
      S.chat.streaming.text += d.text || '';
      updateStreamBubble();
    });
    on('chat_tool_start', (d) => {
      if (d.sessionId && S.chat.id && d.sessionId !== S.chat.id) return;
      pushActivity('chat_tool_start', d);
      if (!S.chat.streaming) S.chat.streaming = { text: '', steps: [] };
      S.chat.streaming.steps.push({ name: d.name, arguments: d.arguments, status: 'running' });
      updateStreamBubble();
    });
    on('chat_tool_result', (d) => {
      if (d.sessionId && S.chat.id && d.sessionId !== S.chat.id) return;
      if (!S.chat.streaming) S.chat.streaming = { text: '', steps: [] };
      const step = S.chat.streaming.steps.find((x) => x.status === 'running' && x.name === d.name) || S.chat.streaming.steps[S.chat.streaming.steps.length - 1];
      if (step) Object.assign(step, d);
      updateStreamBubble();
      if (S.page === 'history') loadHistory();
    });
    on('masked', (d) => {
      S.chat.masked += d.count || 0;
      pushActivity('chat_masked', d);
      const hint = $('#chatMasked');
      if (hint) hint.textContent = S.chat.masked ? `已脱敏 ${S.chat.masked} 处` : '';
    });
    on('chat_error', (d) => {
      if (d.sessionId && S.chat.id && d.sessionId !== S.chat.id) return;
      S.chat.sending = false;
      S.chat.streaming = null;
      toast('AI 请求失败', d.message || '', 'err');
      renderChatMessages();
    });
    on('chat_done', () => { /* final message is handled by the POST response */ });
    on('settings_changed', (d) => {
      if (d.section === 'masking') loadMasking().then(() => { if (S.page === 'masking') render(); });
      if (d.section === 'security') {
        loadSettings().then(() => { if (S.page === 'settings') render(); updateApprovalBadge(); });
        refreshSoon();
      }
      if (d.section === 'plugins') loadPlugins().then(() => { if (S.page === 'plugins') render(); });
    });
    on('mask_recorded', (d) => {
      if (!d || !d.id) return;
      S.maskLog.unshift(d);
      if (S.maskLog.length > 120) S.maskLog.length = 120;
      if (S.page === 'masking') maskLiveInsert(d);
    });
    window.__asshES = es;
  }

  // ---------------------------------------------------------------- markdown
  function renderMarkdown(text) {
    if (!text) return '';
    const placeholders = [];
    let s = String(text).replace(/```([A-Za-z0-9_+-]*)\n?([\s\S]*?)```/g, (m, lang, code) => {
      placeholders.push(`<pre><code>${esc(code.replace(/\n$/, ''))}</code></pre>`);
      return `\u0000CODE${placeholders.length - 1}\u0000`;
    });
    s = esc(s);
    const lines = s.split('\n');
    const out = [];
    let list = null;
    const closeList = () => { if (list) { out.push(`</${list}>`); list = null; } };
    for (const raw of lines) {
      const line = raw.replace(/\u0000CODE(\d+)\u0000/g, (m, i) => `\u0000CODE${i}\u0000`);
      if (/^\s*$/.test(line)) { closeList(); continue; }
      if (/^\u0000CODE\d+\u0000$/.test(line.trim())) { closeList(); out.push(line.trim()); continue; }
      let mm;
      if ((mm = line.match(/^###\s+(.*)$/))) { closeList(); out.push(`<h4>${inline(mm[1])}</h4>`); continue; }
      if ((mm = line.match(/^##\s+(.*)$/))) { closeList(); out.push(`<h3>${inline(mm[1])}</h3>`); continue; }
      if ((mm = line.match(/^[-*]\s+(.*)$/))) { if (list !== 'ul') { closeList(); out.push('<ul>'); list = 'ul'; } out.push(`<li>${inline(mm[1])}</li>`); continue; }
      if ((mm = line.match(/^\d+[.)]\s+(.*)$/))) { if (list !== 'ol') { closeList(); out.push('<ol>'); list = 'ol'; } out.push(`<li>${inline(mm[1])}</li>`); continue; }
      closeList();
      out.push(`<p>${inline(line)}</p>`);
    }
    closeList();
    return out.join('').replace(/\u0000CODE(\d+)\u0000/g, (m, i) => placeholders[Number(i)] || '');
  }
  function inline(s) {
    return s
      .replace(/`([^`\n]+)`/g, '<code>$1</code>')
      .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
      .replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noreferrer">$1</a>');
  }

  // ---------------------------------------------------------------- shared bits
  function runStatus(status, exitCode) {
    if (status === 'running') return '<span class="pill accent"><span class="dot pulse"></span>运行中</span>';
    if (status === 'success') return '<span class="pill green"><span class="dot"></span>成功</span>';
    if (status === 'denied') return '<span class="pill red">已拒绝</span>';
    if (status === 'timeout') return '<span class="pill amber">超时</span>';
    if (status === 'error') return '<span class="pill red">连接错误</span>';
    if (status === 'failed') return `<span class="pill red">失败 ${exitCode ?? ''}</span>`;
    return `<span class="pill">${esc(status || '—')}</span>`;
  }
  function riskBadge(risk) {
    const label = risk === 'destructive' ? '破坏性' : risk === 'caution' ? '需确认' : '只读';
    return `<span class="risk ${esc(risk || 'safe')}">${label}</span>`;
  }
  function statusLine(h) {
    return isOnline(h)
      ? '<span class="status-line online"><span class="dot"></span>在线</span>'
      : '<span class="status-line offline"><span class="dot"></span>离线</span>';
  }
  const ICONS = {
    server: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="14" height="5" rx="1.5"/><rect x="3" y="11" width="14" height="5" rx="1.5"/><path d="M6 6.5h.01M6 13.5h.01"/></g>',
    terminal: '<g fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4 6l4 4-4 4M10 14h6"/></g>',
    history: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="10" cy="10" r="6.5"/><path d="M10 6.5V10l2.5 1.5"/></g>',
    chart: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M4 15.5v-7M8 15.5v-11M12 15.5v-5M16 15.5V6.5"/></g>',
    shield: '<path d="M8 1.8 13 3.6v4.1c0 3-2.1 5.4-5 6.5-2.9-1.1-5-3.5-5-6.5V3.6Z" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round"/>',
    plug: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3.5h4v2.5a1.5 1.5 0 0 0 3 0V3.5h1.5v13H4v-4h2.5a1.5 1.5 0 0 0 0-3H4v-6z"/></g>',
    file: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M5 2.5h6l4 4v11H5z"/><path d="M11 2.5v4h4"/></g>',
    process: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="10" cy="10" r="2.5"/><path d="M10 2.5v2M10 15.5v2M2.5 10h2M15.5 10h2M4.7 4.7l1.4 1.4M13.9 13.9l1.4 1.4M15.3 4.7l-1.4 1.4M6.1 13.9l-1.4 1.4"/></g>',
    service: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M10 3.2 16 6.5v7L10 16.8 4 13.5v-7z"/><path d="M4 6.5 10 10l6-3.5M10 10v6.8"/></g>',
    container: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 7 10 3.5 16.5 7v6L10 16.5 3.5 13z"/><path d="M3.5 7 10 10.5 16.5 7M10 10.5v6"/></g>',
    ai: '<g fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M10 2.5l1.6 4.4 4.4 1.6-4.4 1.6L10 14.5l-1.6-4.4L4 8.5l4.4-1.6z"/></g>',
  };
  function ic(name, size = 16) {
    return `<svg viewBox="0 0 20 20" width="${size}" height="${size}" aria-hidden="true">${ICONS[name] || ICONS.server}</svg>`;
  }
  function emptyState(icon, title, body, action = '') {
    return `<div class="empty-state"><div class="es-ic">${icon}</div><b>${esc(title)}</b><p>${esc(body)}</p>${action ? `<div class="text">${action}</div>` : ''}</div>`;
  }
  function approveRow(a) {
    const from = a.actor === 'cli' ? 'CLI' : a.actor === 'mcp' ? 'MCP' : '网页';
    return `<div class="row approval-row">
      <span class="risk ${esc(a.risk)}">${a.risk === 'destructive' ? '破坏性' : '需确认'}</span>
      <div class="who"><div class="name mono">${esc(a.command)}</div><div class="sub">${esc(a.hostName || '')} · ${from}${a.reason ? ' · ' + esc(a.reason) : ''}${a.createdAt ? ' · ' + ago(a.createdAt) : ''}</div></div>
      <button class="text" data-act="approval-deny" data-id="${a.id}">拒绝</button>
      <button class="text primary" data-act="approval-ok" data-id="${a.id}">接受</button>
    </div>`;
  }
  function statRow(label, value, meta, tone) {
    return `<div class="row stat ${tone || ''}"><span class="ic">${ic(tone === 'amber' ? 'shield' : tone === 'green' ? 'server' : 'chart', 18)}</span><div class="who"><div class="name">${esc(label)}</div><div class="sub">${esc(meta || '')}</div></div><div class="num"><b>${esc(value)}</b></div></div>`;
  }
  function hostRow(h) {
    return `<div class="row click host-row" data-act="host-detail" data-id="${h.id}">
      <span class="ic">${ic('server', 18)}</span>
      <div class="who">
        <div class="name">${esc(h.name)}${h.readOnly ? ' <span class="pm-chip soft">只读</span>' : ''}</div>
        <div class="sub mono">${esc(h.username)}@${esc(h.addr)}:${h.port}${h.lastLatencyMs ? ' · ' + h.lastLatencyMs + 'ms' : ''}</div>
        ${(h.tags || []).length ? `<div class="chips">${(h.tags || []).map((t) => `<span class="pm-chip">${esc(t)}</span>`).join('')}</div>` : ''}
      </div>
      ${h.group ? `<span class="pm-chip soft">${esc(h.group)}</span>` : ''}
      ${statusLine(h)}
      <div class="row-actions">
        <button class="text" data-act="host-terminal" data-id="${h.id}">终端</button>
        <button class="text" data-act="host-check" data-id="${h.id}">检查</button>
        <button class="text" data-act="host-edit" data-id="${h.id}">编辑</button>
      </div>
    </div>`;
  }
  function runRow(r) {
    return `<div class="row click" data-act="open-run" data-id="${r.id}">
      <span class="ic">${ic('terminal', 17)}</span>
      <div class="who"><div class="name mono">${esc(r.command)}</div><div class="sub">${esc(r.hostName)} · ${esc(r.via)} · ${clock(r.startedAt)}</div></div>
      ${riskBadge(r.risk)}
      ${runStatus(r.status, r.exitCode)}
      <span class="note">${dur(r.durationMs)}</span>
    </div>`;
  }

  // ---------------------------------------------------------------- overview
  function liveSection() {
    return `<div class="section">
      <div class="row-head"><span class="label">实时活动</span><span class="spacer"></span><span class="note">SSE 事件流 · 最近 60 秒</span><span class="status-line online"><span class="dot"></span>实时</span></div>
      <div class="list live-card">
        <div class="live-head">
          <div class="live-kpi"><b id="liveRateBig">0</b><span>事件/分</span></div>
          <div class="live-kpi"><b id="liveCmds">0</b><span>命令/分</span></div>
          <div class="live-kpi"><b id="liveTotal">0</b><span>近期事件</span></div>
          <div class="live-legend"><i class="lg-events"></i>活动<i class="lg-cmds"></i>命令</div>
        </div>
        <svg id="liveChart" class="live-chart" height="148" role="img" aria-label="实时活动折线图">
          <defs>
            <linearGradient id="liveGrad" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0" style="stop-color:var(--accent);stop-opacity:.28"/>
              <stop offset="1" style="stop-color:var(--accent);stop-opacity:0"/>
            </linearGradient>
          </defs>
          <g class="live-grid">
            <line x1="0" y1="10" x2="100%" y2="10"/>
            <line x1="0" y1="49" x2="100%" y2="49"/>
            <line x1="0" y1="88" x2="100%" y2="88"/>
            <line x1="0" y1="127" x2="100%" y2="127"/>
          </g>
          <path id="liveArea" class="live-area" d=""/>
          <path id="liveCmd" class="live-line cmds" d=""/>
          <path id="liveLine" class="live-line" d=""/>
          <circle id="liveRing" class="live-head-ring" cx="0" cy="0" r="3.2"/>
          <circle id="liveHead" class="live-head-dot" cx="0" cy="0" r="3.2"/>
        </svg>
        <div class="live-axis"><span>60 秒前</span><span>30 秒</span><span>现在</span></div>
        <div class="flow-strip" aria-hidden="true">
          <div class="flow-node"><span class="fn-ic">◈</span>本机</div>
          <div class="flow-link"><i></i></div>
          <div class="flow-node"><span class="fn-ic">◍</span>脱敏</div>
          <div class="flow-link"><i></i></div>
          <div class="flow-node"><span class="fn-ic">⌁</span>SSH</div>
          <div class="flow-link"><i></i></div>
          <div class="flow-node"><span class="fn-ic">▤</span>服务器</div>
        </div>
      </div>
    </div>`;
  }

  function viewOverview() {
    const st = S.state || {};
    const hosts = st.hosts || [];
    const stats = st.stats || {};
    const online = hosts.filter(isOnline).length;
    const approvals = S.approvals || [];
    const runs = st.recentRuns || [];
    const quickHost = S.quick.hostId || hosts[0]?.id || '';
    S.quick.hostId = quickHost;
    const hostCov = stats.hosts ? Math.round((online / stats.hosts) * 100) : 0;
    const failRate = stats.runsToday ? Math.round((stats.failedToday / stats.runsToday) * 100) : 0;

    return `<div class="page-enter">
      <div class="section">
        <div class="row-head"><span class="label">状态</span><span class="spacer"></span><span class="note">${stats.hosts ? online + ' / ' + stats.hosts + ' 在线' : '还没有服务器'}</span></div>
        <div class="list">
          ${statRow('服务器', String(stats.hosts ?? 0), `${online} 台在线 · ${hostCov}% 覆盖`, '')}
          ${statRow('在线率', hostCov + '%', hostCov >= 80 ? '连接健康' : '有主机离线', hostCov >= 80 ? 'green' : 'amber')}
          ${statRow('今日命令', String(stats.runsToday ?? 0), stats.failedToday ? `失败 ${stats.failedToday} 条` : '暂无失败', failRate > 30 ? 'amber' : '')}
          ${statRow('待审批', String(stats.pending ?? approvals.length), (stats.pending || approvals.length) ? '有操作等待你确认' : '队列为空', (stats.pending || approvals.length) ? 'amber' : 'green')}
        </div>
      </div>

      ${liveSection()}

      ${approvals.length ? `<div class="section">
        <div class="row-head"><span class="label">等待审批</span><span class="spacer"></span><span class="note">破坏性操作先停在这里</span></div>
        <div class="list">${approvals.map(approveRow).join('')}</div>
      </div>` : ''}

      <div class="section">
        <div class="row-head"><span class="label">快捷执行</span><span class="spacer"></span><span class="note">只读诊断直接运行，写操作会请求审批</span>
          <button class="text" data-act="chat-new">✳ 交给 AI</button>
        </div>
        <div class="list">
          <div class="quick">
            <span class="prompt">$</span>
            <select class="select" id="quickHost">
              ${hosts.length ? hosts.map((h) => `<option value="${h.id}" ${h.id === quickHost ? 'selected' : ''}>${esc(h.name)}</option>`).join('') : '<option value="">先添加服务器</option>'}
            </select>
            <input id="quickCmd" placeholder="例如：uptime && df -h   （Enter 执行）" autocomplete="off">
            <button class="text primary" data-act="quick-run" ${hosts.length ? '' : 'disabled'}>执行</button>
          </div>
          ${S.quick.output || S.quick.runId ? `<div class="quick-out">
            <div class="row" style="min-height:34px;padding:5px 12px"><span class="note">实时输出</span><span id="quickStatus">${S.quick.status ? runStatus(S.quick.status, 0) : ''}</span><span class="spacer"></span><button class="text" data-act="quick-clear">关闭</button></div>
            <pre id="quickOut" class="out-block">${esc(S.quick.output || '')}</pre>
          </div>` : ''}
        </div>
      </div>

      <div class="section">
        <div class="row-head"><span class="label">服务器</span><span class="spacer"></span><span class="note">${hosts.length} 台 · ${online} 在线</span>
          <button class="text action" data-act="host-add">＋ 添加</button>
          <button class="text" data-act="nav-hosts">全部 →</button>
        </div>
        <div class="list">
          ${hosts.length ? hosts.slice(0, 8).map(hostRow).join('') : emptyState('▤', '还没有服务器', '添加第一台服务器，或从 ~/.ssh/config 导入。', '<button class="text primary" data-act="host-add">添加服务器</button>')}
        </div>
      </div>

      <div class="section">
        <div class="row-head"><span class="label">最近命令</span><span class="spacer"></span><span class="note">来自网页、CLI 与 AI</span>
          <button class="text" data-act="nav-history">查看全部 →</button>
        </div>
        <div class="list">
          ${runs.length ? runs.slice(0, 10).map(runRow).join('') : emptyState('≡', '还没有执行记录', '在快捷执行里运行一条只读命令，或打开终端。')}
        </div>
      </div>
    </div>`;
  }

  // ---------------------------------------------------------------- hosts
  function viewHosts() {
    const hosts = S.state?.hosts || [];
    const q = (S.hostQuery || '').toLowerCase();
    const filtered = hosts.filter((h) => !q || [h.name, h.addr, h.username, h.group, ...(h.tags || [])].join(' ').toLowerCase().includes(q));
    const online = hosts.filter(isOnline).length;
    return `<div class="page-enter">
      <div class="toolbar">
        <div class="searchbox" style="width:min(300px,100%)"><span class="si">⌕</span><input id="hostSearch" value="${esc(S.hostQuery || '')}" placeholder="搜索名称、地址、标签…"></div>
        <span class="spacer"></span>
        <span class="note">${hosts.length} 台 · ${online} 在线</span>
        <button class="text action" data-act="host-check-all">检查全部</button>
        <button class="text action" data-act="import-ssh">从 SSH config 导入</button>
        <button class="text primary" data-act="host-add">＋ 添加服务器</button>
      </div>
      <div class="list">
        ${filtered.length ? filtered.map(hostRow).join('') :
          emptyState('▤', q ? '没有匹配的服务器' : '还没有服务器', q ? '换个关键词试试。' : '添加服务器后即可执行命令、打开终端，或让 AI 管理。', q ? '' : '<button class="text primary" data-act="host-add">添加服务器</button>')}
      </div>
    </div>`;
  }

  // ---------------------------------------------------------------- host form
  function openHostForm(host) {
    const h = host || { name: '', addr: '', port: 22, username: 'root', authType: 'password', keyPath: '', jump: '', group: '', tags: [], note: '', readOnly: false };
    openModal(`
      <div class="modal-head"><div><h2>${host ? '编辑服务器' : '添加服务器'}</h2><div class="sub">凭据在本机加密保存，网页永远不会读取明文。</div></div><span class="spacer"></span><button class="icon-btn tiny" data-close>✕</button></div>
      <form data-form="host" data-id="${h.id || ''}">
        <div class="modal-body">
          <div class="grid2">
            <div class="field"><label>名称</label><input class="input" name="name" value="${esc(h.name)}" placeholder="prod-web-1" required></div>
            <div class="field"><label>分组</label><input class="input" name="group" value="${esc(h.group || '')}" placeholder="生产 / 测试"></div>
            <div class="field"><label>地址</label><input class="input" name="addr" value="${esc(h.addr)}" placeholder="10.0.0.5 或 example.com" required></div>
            <div class="field"><label>端口</label><input class="input" name="port" type="number" min="1" max="65535" value="${h.port || 22}"></div>
            <div class="field"><label>用户名</label><input class="input" name="username" value="${esc(h.username)}" required></div>
            <div class="field"><label>认证方式</label>
              <select class="select" name="authType">
                <option value="password" ${h.authType === 'password' ? 'selected' : ''}>密码</option>
                <option value="key" ${h.authType === 'key' ? 'selected' : ''}>私钥</option>
                <option value="agent" ${h.authType === 'agent' ? 'selected' : ''}>SSH Agent</option>
              </select>
            </div>
          </div>
          <div id="authFields" style="margin-top:12px">
            <div class="field auth-password"><label>密码 ${host?.hasPassword ? '（留空保持不变）' : ''}</label><input class="input" type="password" name="password" autocomplete="new-password" placeholder="${host?.hasPassword ? '已保存，输入新密码可替换' : '服务器密码'}"></div>
            <div class="grid2 auth-key" style="display:none">
              <div class="field"><label>私钥路径</label><input class="input" name="keyPath" value="${esc(h.keyPath || '')}" placeholder="~/.ssh/id_ed25519"></div>
              <div class="field"><label>私钥口令 ${host?.hasKeyPass ? '（留空保持不变）' : ''}</label><input class="input" type="password" name="keyPass" autocomplete="new-password" placeholder="可选"></div>
            </div>
          </div>
          <div class="grid2" style="margin-top:12px">
            <div class="field"><label>跳板机</label><input class="input" name="jump" value="${esc(h.jump || '')}" placeholder="必须先添加为服务器"><div class="hint">支持 user@host:port</div></div>
            <div class="field"><label>标签</label><input class="input" name="tags" value="${esc((h.tags || []).join(','))}" placeholder="web,nginx,prod"></div>
          </div>
          <div class="field" style="margin-top:12px"><label>备注</label><textarea class="textarea" name="note" placeholder="这台机器是做什么的…">${esc(h.note || '')}</textarea></div>
          <div class="row wrap" style="margin-top:14px;gap:18px">
            <label class="check"><input type="checkbox" name="readOnly" ${h.readOnly ? 'checked' : ''}>只读模式（仅允许诊断命令）</label>
            ${host ? `<label class="check"><input type="checkbox" name="forgetKey">重置主机指纹</label>` : ''}
            <label class="check"><input type="checkbox" name="checkNow" checked>保存后连接测试</label>
          </div>
        </div>
        <div class="modal-foot"><span class="spacer"></span><button type="button" class="btn" data-close>取消</button><button type="submit" class="btn primary">${host ? '保存' : '添加'}</button></div>
      </form>`);
    const form = $('#modalRoot form');
    const authSel = form?.querySelector('[name="authType"]');
    const sync = () => {
      const v = authSel?.value || 'password';
      $('.auth-password', form).style.display = v === 'password' ? '' : 'none';
      $('.auth-key', form).style.display = v === 'key' ? '' : 'none';
    };
    authSel?.addEventListener('change', sync);
    sync();
  }

  // ---------------------------------------------------------------- import
  async function importSSHConfig() {
    try {
      const res = await api('/import/ssh-config', { method: 'POST', body: {} });
      toast('导入完成', res.count ? `新增 ${res.count} 台服务器` : '没有新的服务器', res.count ? 'ok' : 'info');
      await refreshState();
      if (S.page === 'hosts') render();
    } catch (e) { toast('导入失败', e.message, 'err'); }
  }

  // ---------------------------------------------------------------- drawer
  function openDrawer(hostId, tab = 'overview') {
    const h = hostById(hostId);
    if (!h) { toast('找不到服务器', hostId, 'err'); return; }
    closeDrawer();
    S.drawer = { hostId: h.id, tab, filesPath: '.', files: [], probe: S.probes[h.id] || null, procs: [], services: [], containers: [], history: null, loading: false, error: '' };
    const root = document.createElement('div');
    root.id = 'drawerRoot';
    root.innerHTML = `<div class="drawer-back" data-act="drawer-close"></div>
      <aside class="drawer">
        <div class="drawer-head">
          <div style="min-width:0"><div style="font-weight:650;font-size:14px;display:flex;align-items:center;gap:8px">${esc(h.name)} ${statusLine(h)}</div>
          <div class="small muted mono">${esc(h.username)}@${esc(h.addr)}:${h.port}</div></div>
          <span class="spacer"></span>
          <button class="btn sm" data-act="host-terminal" data-id="${h.id}">终端</button>
          <button class="btn sm" data-act="host-edit" data-id="${h.id}">编辑</button>
          <button class="icon-btn tiny" data-act="drawer-close" aria-label="关闭">✕</button>
        </div>
        <div class="drawer-body">
          <div class="tabs">
            ${[['overview', '概览'], ['files', '文件'], ['processes', '进程'], ['services', '服务'], ['containers', '容器'], ['history', '历史']].map(([k, v]) => `<button class="tab ${S.drawer.tab === k ? 'on' : ''}" data-act="drawer-tab" data-tab="${k}">${v}</button>`).join('')}
          </div>
          <div id="drawerContent">${drawerLoading()}</div>
        </div>
      </aside>`;
    document.body.appendChild(root);
    loadDrawer();
  }
  function drawerLoading() {
    return `<div class="drawer-skeleton" aria-hidden="true">
      <div class="skeleton" style="height:12px;width:38%;margin-bottom:13px"></div>
      <div class="skeleton" style="height:54px;margin-bottom:9px"></div>
      <div class="skeleton" style="height:54px;margin-bottom:9px"></div>
      <div class="skeleton" style="height:54px;width:74%"></div>
    </div>`;
  }
  function closeDrawer() {
    $('#drawerRoot')?.remove();
    S.drawer = null;
  }
  function drawerTab(tab) {
    if (!S.drawer) return;
    S.drawer.tab = tab;
    $$('.tabs .tab', $('#drawerRoot')).forEach((b) => b.classList.toggle('on', b.dataset.tab === tab));
    $('#drawerContent').innerHTML = drawerLoading();
    loadDrawer();
  }
  async function loadDrawer() {
    if (!S.drawer) return;
    const d = S.drawer;
    const h = hostById(d.hostId);
    if (!h) return;
    try {
      if (d.tab === 'overview') {
        if (!d.probe) { d.probe = await api(`/hosts/${h.id}/probe`, { method: 'POST' }); S.probes[h.id] = d.probe; }
      } else if (d.tab === 'files') {
        d.files = await api(`/hosts/${h.id}/files?path=${encodeURIComponent(d.filesPath)}`);
      } else if (d.tab === 'processes') {
        d.procs = await api(`/hosts/${h.id}/processes?limit=80`);
      } else if (d.tab === 'services') {
        d.services = await api(`/hosts/${h.id}/services`);
      } else if (d.tab === 'containers') {
        d.containers = await api(`/hosts/${h.id}/containers`);
      } else if (d.tab === 'history') {
        const r = await api(`/runs?hostId=${h.id}&limit=30`);
        d.history = r.runs || [];
      }
      d.error = '';
    } catch (e) { d.error = e.message; }
    const el = $('#drawerContent');
    if (el && S.drawer) el.innerHTML = drawerContent();
  }
  function drawerContent() {
    const d = S.drawer;
    if (!d) return '';
    const h = hostById(d.hostId);
    if (d.error) {
      return `<div class="callout dangers" style="border-left-color:var(--red)">无法加载：${esc(d.error)}</div>
        <div style="margin-top:10px"><button class="btn sm" data-act="drawer-refresh">重试</button></div>`;
    }
    if (d.tab === 'overview') return drawerOverview(h, d.probe);
    if (d.tab === 'files') return drawerFiles(h, d);
    if (d.tab === 'processes') return drawerProcesses(h, d.procs);
    if (d.tab === 'services') return drawerServices(h, d.services);
    if (d.tab === 'containers') return drawerContainers(h, d.containers);
    if (d.tab === 'history') return drawerHistory(h, d.history);
    return '';
  }
  function drawerOverview(h, p) {
    return `<div class="grid2" style="gap:14px">
      <div>
        <div class="section-head"><h2>连接</h2></div>
        <dl class="kv" style="gap:7px 14px">
          <dt>地址</dt><dd class="mono">${esc(h.addr)}:${h.port}</dd>
          <dt>用户</dt><dd class="mono">${esc(h.username)}</dd>
          <dt>认证</dt><dd>${h.authType === 'key' ? '私钥' : h.authType === 'agent' ? 'SSH Agent' : '密码'}${h.hasPassword ? ' · 已保存' : ''}</dd>
          <dt>分组</dt><dd>${esc(h.group || '—')}</dd>
          <dt>标签</dt><dd>${(h.tags || []).map((t) => `<span class="pill">${esc(t)}</span>`).join(' ') || '—'}</dd>
          <dt>跳板机</dt><dd>${esc(h.jump || '—')}</dd>
          <dt>主机指纹</dt><dd class="mono small" style="word-break:break-all">${esc(h.hostKey || '首次连接时信任')}</dd>
          <dt>备注</dt><dd>${esc(h.note || '—')}</dd>
        </dl>
        <div class="row" style="margin-top:12px">
          <button class="btn sm" data-act="host-check" data-id="${h.id}">重新检查</button>
          <button class="btn sm ghost" data-act="host-forget-key" data-id="${h.id}">重置指纹</button>
          <span class="spacer"></span>
          <button class="btn sm danger" data-act="host-delete" data-id="${h.id}">删除</button>
        </div>
      </div>
      <div>
        <div class="section-head"><h2>系统</h2><span class="spacer"></span><button class="btn sm ghost" data-act="drawer-probe">刷新</button></div>
        ${p ? `<div class="card card-pad" style="box-shadow:none;background:var(--card-2)">
          <div class="small faint">${esc(p.os || '')}</div>
          <div style="font-weight:600;margin:3px 0 9px">${esc(p.hostname || h.name)}</div>
          <div class="metric-row"><span style="width:34px">负载</span><span class="mono">${(p.load1 ?? 0).toFixed(2)} ${(p.load5 ?? 0).toFixed(2)} ${(p.load15 ?? 0).toFixed(2)}</span><span class="faint">/ ${p.cpus || '?'} 核</span></div>
          <div class="metric-row"><span style="width:34px">内存</span><div class="metric-bar ${p.memPercent > 85 ? 'red' : p.memPercent > 65 ? 'amber' : 'green'}"><i style="width:${pct(p.memPercent)}%"></i></div><span class="mono small">${pct(p.memPercent).toFixed(0)}%</span></div>
          <div class="metric-row"><span style="width:34px">磁盘</span><div class="metric-bar ${p.diskPercent > 85 ? 'red' : p.diskPercent > 65 ? 'amber' : 'green'}"><i style="width:${pct(p.diskPercent)}%"></i></div><span class="mono small">${pct(p.diskPercent).toFixed(0)}%</span></div>
          <dl class="kv" style="margin-top:10px">
            <dt>运行时长</dt><dd>${esc(p.uptime || '—')}</dd>
            <dt>内核</dt><dd class="mono small">${esc(trunc(p.kernel || '', 26))}</dd>
            <dt>内存</dt><dd>${bytes(p.memUsed)} / ${bytes(p.memTotal)}</dd>
            <dt>磁盘</dt><dd>${bytes(p.diskUsed)} / ${bytes(p.diskTotal)}</dd>
            <dt>IP</dt><dd class="mono small">${esc((p.ips || []).join(', ') || '—')}</dd>
            <dt>Docker</dt><dd>${p.hasDocker ? '可用' : '未安装'}</dd>
            <dt>systemd</dt><dd>${p.hasSystemd ? '可用' : '未检测到'}</dd>
          </dl>
        </div>` : `<div class="callout">尚未采集系统信息。<br><button class="btn sm" data-act="drawer-probe" style="margin-top:8px">立即采集</button></div>`}
      </div>
    </div>`;
  }
  function fileCrumbs(path) {
    const parts = path.replace(/\/$/, '').split('/').filter(Boolean);
    const root = `<button class="btn sm ghost" data-act="file-open" data-path="/">/</button>`;
    let acc = '';
    return root + parts.map((p) => { acc += '/' + p; return ` <span class="faint">/</span> <button class="btn sm ghost" data-act="file-open" data-path="${esc(acc)}">${esc(p)}</button>`; }).join('');
  }
  function drawerFiles(h, d) {
    return `<div class="row wrap" style="margin-bottom:10px">
      ${fileCrumbs(d.filesPath)}
      <span class="spacer"></span>
      <label class="btn sm" style="cursor:pointer">上传<input id="drawerUpload" type="file" style="display:none" data-change="upload" data-id="${h.id}"></label>
      <button class="btn sm" data-act="file-mkdir">新建目录</button>
      <button class="btn sm ghost" data-act="drawer-refresh">刷新</button>
    </div>
    <div class="card" style="overflow:hidden">
      <table class="table"><thead><tr><th>名称</th><th class="num">大小</th><th>权限</th><th>修改时间</th><th></th></tr></thead><tbody>
      ${d.files.length ? d.files.map((f) => `<tr>
        <td>${f.dir ? `<button class="btn ghost sm" data-act="file-open" data-path="${esc(f.path)}">▸ ${esc(f.name)}</button>` : `<span>${esc(f.name)}</span>`}</td>
        <td class="num small muted">${f.dir ? '—' : bytes(f.size)}</td>
        <td class="mono small muted">${esc(f.mode)}</td>
        <td class="small muted">${ago(f.modTime)}</td>
        <td class="row" style="justify-content:flex-end;gap:4px">
          ${f.dir ? '' : `<a class="btn sm ghost" href="/api/hosts/${h.id}/download?path=${encodeURIComponent(f.path)}" download>下载</a>`}
          <button class="btn sm ghost" data-act="file-delete" data-path="${esc(f.path)}" data-dir="${f.dir ? '1' : ''}">删除</button>
        </td></tr>`).join('') : `<tr><td colspan="5">${emptyState('▤', '目录为空', '这里还没有文件。')}</td></tr>`}
      </tbody></table>
    </div>`;
  }
  function drawerProcesses(h, ps) {
    return `<div class="row" style="margin-bottom:10px"><span class="small muted">按 CPU 排序，前 80 个进程</span><span class="spacer"></span><button class="btn sm ghost" data-act="drawer-refresh">刷新</button></div>
    <div class="card" style="overflow:hidden"><table class="table"><thead><tr><th class="num">PID</th><th>用户</th><th class="num">CPU</th><th class="num">内存</th><th class="num">RSS</th><th>运行</th><th>命令</th></tr></thead><tbody>
    ${ps.length ? ps.map((p) => `<tr><td class="num mono">${p.pid}</td><td class="small">${esc(p.user)}</td><td class="num">${p.cpu.toFixed(1)}%</td><td class="num">${p.mem.toFixed(1)}%</td><td class="num small muted">${bytes(p.rssKb * 1024)}</td><td class="small muted">${esc(p.elapsed)}</td><td class="mono small" style="max-width:300px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(p.command)}">${esc(trunc(p.command || p.name, 70))}</td></tr>`).join('') : `<tr><td colspan="7">${emptyState('◔', '没有进程数据', '当前无法读取 ps 输出。')}</td></tr>`}
    </tbody></table></div>`;
  }
  function drawerServices(h, svc) {
    return `<div class="row" style="margin-bottom:10px"><span class="small muted">${svc.length} 个 systemd 服务</span><span class="spacer"></span><button class="btn sm ghost" data-act="drawer-refresh">刷新</button></div>
    <div class="card" style="overflow:hidden"><table class="table"><thead><tr><th>服务</th><th>状态</th><th>描述</th><th></th></tr></thead><tbody>
    ${svc.length ? svc.map((s) => `<tr><td class="mono small">${esc(s.name)}</td><td>${s.active === 'active' ? '<span class="pill green"><span class="dot"></span>active</span>' : `<span class="pill">${esc(s.active)}</span>`}</td><td class="small muted" style="max-width:240px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(s.description || '')}</td>
      <td class="row" style="justify-content:flex-end;gap:3px">
        <button class="btn sm ghost" data-act="service-logs" data-name="${esc(s.name)}">日志</button>
        <button class="btn sm ghost" data-act="service-act" data-name="${esc(s.name)}" data-service-act="restart">重启</button>
        <button class="btn sm ghost" data-act="service-act" data-name="${esc(s.name)}" data-service-act="stop">停止</button>
      </td></tr>`).join('') : `<tr><td colspan="4">${emptyState('⚙', '没有服务列表', '可能未使用 systemd，或读取被拒绝。')}</td></tr>`}
    </tbody></table></div>`;
  }
  function drawerContainers(h, cs) {
    return `<div class="row" style="margin-bottom:10px"><span class="small muted">${cs.length} 个容器</span><span class="spacer"></span><button class="btn sm ghost" data-act="drawer-refresh">刷新</button></div>
    <div class="card" style="overflow:hidden"><table class="table"><thead><tr><th>容器</th><th>镜像</th><th>状态</th><th>端口</th></tr></thead><tbody>
    ${cs.length ? cs.map((c) => `<tr><td><div style="font-weight:550">${esc(c.name)}</div><div class="mono small faint">${esc(c.id.slice(0, 12))}</div></td><td class="mono small">${esc(c.image)}</td><td>${c.state === 'running' ? '<span class="pill green"><span class="dot"></span>running</span>' : `<span class="pill">${esc(c.status || c.state)}</span>`}</td><td class="mono small muted">${esc(c.ports || '—')}</td></tr>`).join('') : `<tr><td colspan="4">${emptyState('⬡', '没有容器', 'Docker 未安装，或尚未运行容器。')}</td></tr>`}
    </tbody></table></div>`;
  }
  function drawerHistory(h, runs) {
    return `<div class="row" style="margin-bottom:10px"><span class="small muted">最近 30 条</span><span class="spacer"></span><button class="btn sm ghost" data-act="drawer-refresh">刷新</button></div>
    <div class="card" style="overflow:hidden"><table class="table"><thead><tr><th>时间</th><th>命令</th><th>状态</th><th class="num">耗时</th></tr></thead><tbody>
    ${(runs || []).length ? runs.map((r) => `<tr class="click" data-act="open-run" data-id="${r.id}"><td class="small muted">${ago(r.startedAt)}</td><td class="mono small" style="max-width:320px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(trunc(r.command, 70))}</td><td>${runStatus(r.status, r.exitCode)}</td><td class="num small muted">${dur(r.durationMs)}</td></tr>`).join('') : `<tr><td colspan="4">${emptyState('≡', '还没有命令', '这台服务器上还没有执行记录。')}</td></tr>`}
    </tbody></table></div>`;
  }

  // ---------------------------------------------------------------- terminal
  let term = null, termFit = null, termWS = null, termObserver = null;

  function disposeTerminal() {
    try { termWS?.close(); } catch (_) {}
    termWS = null;
    termObserver?.disconnect();
    termObserver = null;
    try { term?.dispose(); } catch (_) {}
    term = null; termFit = null;
  }

  function viewTerminal() {
    const hosts = S.state?.hosts || [];
    if (!S.terminalHost || !hosts.some((h) => h.id === S.terminalHost)) S.terminalHost = hosts[0]?.id || '';
    return `<div class="page-enter">
      ${hosts.length ? `<div class="card" style="overflow:hidden">
        <div class="term-toolbar">
          <select class="select" id="termHostSelect" style="width:210px;height:29px;padding:3px 26px 3px 9px;font-size:11.5px">
            ${hosts.map((h) => `<option value="${h.id}" ${h.id === S.terminalHost ? 'selected' : ''}>${esc(h.name)} · ${esc(h.addr)}</option>`).join('')}
          </select>
          <button class="btn sm primary" data-act="term-connect">连接</button>
          <button class="btn sm" data-act="term-disconnect">断开</button>
          <button class="btn sm ghost" data-act="term-close">关闭</button>
          <span class="term-status" id="termStatus"><span class="dot" style="color:var(--muted)"></span>未连接</span>
        </div>
        <div class="term-wrap"><div id="termHost"></div></div>
      </div>` : `<div class="card">${emptyState('▸', '还没有服务器', '添加服务器后即可打开真实 SSH 终端。', '<button class="btn primary sm" data-act="host-add" style="margin-top:6px">添加服务器</button>')}</div>`}
    </div>`;
  }

  async function mountTerminal(hostId) {
    const h = hostById(hostId || S.terminalHost);
    if (!h) return;
    S.terminalHost = h.id;
    localStorage.setItem('assh.term', h.id);
    disposeTerminal();
    const el = $('#termHost');
    if (!el) return;
    const setStatus = (text, color = 'var(--muted)') => {
      const st = $('#termStatus');
      if (st) st.innerHTML = `<span class="dot" style="color:${color}"></span>${esc(text)}`;
    };
    setStatus('正在建立连接…', 'var(--amber)');
    let sessionId;
    try {
      const res = await api(`/hosts/${h.id}/terminal`, { method: 'POST', body: { cols: 120, rows: 34 } });
      sessionId = res.sessionId;
    } catch (e) { setStatus('连接失败：' + e.message, 'var(--red)'); toast('终端连接失败', e.message, 'err'); return; }
    if (S.page !== 'terminal') return;
    const dark = document.documentElement.dataset.theme === 'dark';
    term = new window.Terminal({
      fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, monospace',
      fontSize: 12.5, lineHeight: 1.35, cursorBlink: true, convertEol: true, scrollback: 6000,
      allowProposedApi: true,
      theme: {
        background: dark ? '#101013' : '#17171b', foreground: '#e7e7ee', cursor: '#a5b4fc',
        selectionBackground: 'rgba(165,180,252,.28)',
        black: '#3b3b45', red: '#f28b82', green: '#6fd99b', yellow: '#f2b544', blue: '#93b4ff',
        magenta: '#d6a8ff', cyan: '#67e8f9', white: '#e7e7ee',
      },
    });
    termFit = new window.FitAddon.FitAddon();
    term.loadAddon(termFit);
    term.open(el);
    try { termFit.fit(); } catch (_) {}
    const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/api/ws/terminal/${encodeURIComponent(sessionId)}`);
    termWS = ws;
    ws.onopen = () => {
      setStatus('已连接 · ' + h.name + '（' + h.username + '@' + h.addr + '）', 'var(--green)');
      sendSize();
    };
    ws.onmessage = (ev) => {
      let m; try { m = JSON.parse(ev.data); } catch (_) { return; }
      if (m.type === 'data') term?.write(m.data);
      else if (m.type === 'exit') { setStatus('会话已结束', 'var(--red)'); term?.write('\r\n\x1b[2m[assh] 会话已结束\x1b[0m\r\n'); }
      else if (m.type === 'error') { setStatus('连接失败', 'var(--red)'); term?.write('\r\n\x1b[31m' + m.data + '\x1b[0m\r\n'); }
    };
    ws.onclose = () => { if (S.page === 'terminal') setStatus('连接已断开', 'var(--red)'); };
    ws.onerror = () => setStatus('连接出错', 'var(--red)');
    term.onData((d) => { if (ws.readyState === 1) ws.send(JSON.stringify({ type: 'data', data: d })); });
    term.onResize(({ cols, rows }) => { if (ws.readyState === 1) ws.send(JSON.stringify({ type: 'resize', cols, rows })); });
    const fit = () => { try { termFit?.fit(); } catch (_) {} };
    termObserver = new ResizeObserver(fit);
    termObserver.observe(el);
    setTimeout(fit, 80);
  }
  function sendSize() {
    if (!term || !termWS || termWS.readyState !== 1) return;
    termWS.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
  }

  // ---------------------------------------------------------------- history
  async function loadHistory() {
    const f = S.histFilter;
    const q = new URLSearchParams();
    if (f.hostId) q.set('hostId', f.hostId);
    if (f.status) q.set('status', f.status);
    if (f.via) q.set('via', f.via);
    if (f.q) q.set('q', f.q);
    q.set('limit', '150');
    try {
      const r = await api('/runs?' + q.toString());
      S.runs = r.runs || [];
      S.runTotal = r.total || S.runs.length;
      if (S.histSel && !S.runs.some((x) => x.id === S.histSel.id)) S.histSel = null;
      if (!S.histSel && S.runs.length) S.histSel = S.runs[0];
    } catch (e) { toast('读取历史失败', e.message, 'err'); }
  }
  async function openRun(id) {
    try {
      const run = await api('/runs/' + id);
      S.histSel = run;
      if (S.page !== 'history') { navigate('history'); return; }
      render();
    } catch (e) { toast('读取详情失败', e.message, 'err'); }
  }
  function viewHistory() {
    const hosts = S.state?.hosts || [];
    const f = S.histFilter;
    return `<div class="page-enter hist-shell">
      <div class="list hist-list">
        <div class="filters">
          <div class="searchbox" style="flex:1;min-width:120px"><span class="si">⌕</span><input id="histQ" value="${esc(f.q)}" placeholder="搜索命令或输出…"></div>
          <select class="select" id="histHost" style="width:130px">
            <option value="">全部主机</option>
            ${hosts.map((h) => `<option value="${h.id}" ${f.hostId === h.id ? 'selected' : ''}>${esc(h.name)}</option>`).join('')}
          </select>
          <select class="select" id="histStatus" style="width:96px">
            <option value="">全部状态</option>
            ${['success', 'failed', 'timeout', 'error', 'denied'].map((s) => `<option value="${s}" ${f.status === s ? 'selected' : ''}>${s}</option>`).join('')}
          </select>
          <select class="select" id="histVia" style="width:86px">
            <option value="">全部来源</option>
            ${['web', 'ai', 'cli', 'mcp'].map((s) => `<option value="${s}" ${f.via === s ? 'selected' : ''}>${s}</option>`).join('')}
          </select>
        </div>
        <div class="hist-rows">
          ${S.runs.length ? S.runs.map((r) => `<div class="hist-row ${S.histSel?.id === r.id ? 'on' : ''}" data-act="hist-select" data-id="${r.id}">
            <span style="flex:0 0 38px">${runStatus(r.status, r.exitCode)}</span>
            <div class="hcmd">${esc(r.command)}</div>
            <div class="hmeta"><div>${esc(r.hostName)}</div><div>${ago(r.startedAt)}</div></div>
          </div>`).join('') : emptyState('≡', '没有记录', '换个筛选条件，或先执行一条命令。')}
        </div>
      </div>
      <div class="list hist-detail">
        ${S.histSel ? viewRunDetail(S.histSel) : `<div style="padding:20px">${emptyState('≡', '选择一条记录', '左侧列表展示命令、主机、状态与时间。')}</div>`}
      </div>
    </div>`;
  }
  function viewRunDetail(r) {
    return `<div class="hd-head">
      <div class="row" style="margin-bottom:6px"><span class="pill accent">${esc(r.hostName)}</span>${riskBadge(r.risk)}${runStatus(r.status, r.exitCode)}<span class="spacer"></span>
        <button class="btn sm" data-act="run-rerun" data-id="${r.id}">重新执行</button>
        <button class="btn sm ghost" data-act="run-delete" data-id="${r.id}">删除</button>
      </div>
      <div class="mono" style="font-size:12px;word-break:break-all">${esc(r.command)}</div>
    </div>
    <div class="hd-body">
      <dl class="hd-meta">
        <div><dt>开始</dt><dd>${new Date(r.startedAt).toLocaleString('zh-CN')}</dd></div>
        <div><dt>耗时</dt><dd>${dur(r.durationMs)}</dd></div>
        <div><dt>来源</dt><dd>${esc(r.via)} · ${esc(r.actor || '—')}</dd></div>
        <div><dt>退出码</dt><dd class="mono">${r.exitCode}</dd></div>
        <div><dt>记录 ID</dt><dd class="mono small">${esc(r.id)}</dd></div>
        <div><dt>截断</dt><dd>${r.truncated ? '是（输出过长）' : '否'}</dd></div>
      </dl>
      <div class="section-head" style="margin-top:4px"><h2>标准输出</h2><span class="spacer"></span><button class="btn sm ghost" data-act="copy" data-copy="${esc(r.stdout)}">复制</button></div>
      <pre class="out-block">${esc(r.stdout || '（无输出）')}</pre>
      ${r.stderr ? `<div class="section-head" style="margin-top:14px"><h2>标准错误</h2></div><pre class="out-block err">${esc(r.stderr)}</pre>` : ''}
    </div>`;
  }

  // ---------------------------------------------------------------- chat
  async function loadChat() {
    try {
      S.chat.sessions = await api('/chat/sessions');
      if (S.chat.id) {
        S.chat.msgs = await api('/chat/sessions/' + encodeURIComponent(S.chat.id) + '/messages');
      } else {
        S.chat.msgs = [];
      }
      S.chat.sessionLoaded = true;
    } catch (e) { toast('读取对话失败', e.message, 'err'); }
  }
  async function loadSessions() {
    try { S.chat.sessions = await api('/chat/sessions'); renderChatSessions(); } catch (_) {}
  }
  async function selectChatSession(id) {
    if (S.chat.id === id) return;
    S.chat.id = id; S.chat.sessionLoaded = false; S.chat.streaming = null;
    try { S.chat.msgs = await api('/chat/sessions/' + encodeURIComponent(id) + '/messages'); } catch (e) { toast('读取消息失败', e.message, 'err'); S.chat.msgs = []; }
    render();
  }
  async function newChatSession() {
    S.chat.id = ''; S.chat.msgs = []; S.chat.streaming = null; S.chat.masked = 0; S.chat.pendingApproval = null;
    if (S.page !== 'chat') navigate('chat'); else render();
  }
  async function deleteChatSession(id) {
    if (!await confirmModal('删除对话', '这段对话与全部工具记录将从本地删除。')) return;
    try {
      await api('/chat/sessions/' + encodeURIComponent(id), { method: 'DELETE' });
      if (S.chat.id === id) { S.chat.id = ''; S.chat.msgs = []; }
      await loadSessions();
      render();
    } catch (e) { toast('删除失败', e.message, 'err'); }
  }

  function viewChat() {
    const hosts = S.state?.hosts || [];
    const sel = S.chat.selectedHosts || [];
    const ai = S.state?.ai || {};
    const cur = S.chat.sessions.find((s) => s.id === S.chat.id);
    return `<div class="page-enter">
      <div class="list chat-shell">
        <div class="chat-side">
          <div class="chat-side-head"><span class="chat-side-title">对话</span><span class="spacer"></span><button class="btn sm primary" data-act="chat-new">＋ 新对话</button></div>
          <div class="chat-sessions" id="chatSessions">${chatSessionsHTML()}</div>
          <div style="border-top:1px solid var(--line-2);padding:10px 12px">
            <button class="btn sm ghost" style="width:100%;justify-content:flex-start" data-act="chat-context">◈ 主机上下文 (${sel.length})</button>
          </div>
        </div>
        <div class="chat-main">
          <div class="chat-head">
            <div class="title">${cur ? esc(cur.title) : '新的运维对话'}</div>
            <div class="hosts">${sel.length ? sel.map((id) => { const h = hostById(id); return h ? `<span class="host-chip">${esc(h.name)}</span>` : ''; }).join('') : '<span class="host-chip">未限定主机</span>'}</div>
            <span class="spacer"></span>
            ${S.state?.aiConfigured ? `<span class="pill green"><span class="dot"></span>${esc(ai.model || 'AI')}</span>` : '<span class="pill amber">未配置 AI</span>'}
            <button class="btn sm ghost" data-act="chat-context">上下文</button>
          </div>
          ${S.chat.pendingApproval ? `<div style="padding:9px 14px 0">${approveRow(S.chat.pendingApproval)}</div>` : ''}
          <div class="chat-scroll" id="chatScroll">${chatMessagesHTML()}</div>
          <div class="chat-composer">
            <div class="chat-menu" id="chatMenu" hidden></div>
            <div class="composer-box">
              <textarea id="chatInput" placeholder="${hosts.length ? '输入 / 看命令，@ 指定服务器，例如 /health @web1 或 @all 检查磁盘' : '先添加服务器，再来问 AI'}" rows="1"></textarea>
              <button class="btn primary" data-act="chat-send" ${S.chat.sending ? 'disabled' : ''}>${S.chat.sending ? '<span class="spinner"></span>' : '发送'}</button>
            </div>
            <div class="composer-hint"><span>Enter 发送 · / 命令 · @ 指定服务器</span><span id="chatMasked">${S.chat.masked ? `已脱敏 ${S.chat.masked} 处` : ''}</span><span class="spacer"></span><span>工具调用会显示在这里，破坏性操作需要审批</span></div>
          </div>
        </div>
      </div>
    </div>`;
  }
  function chatSessionsHTML() {
    return S.chat.sessions.length ? S.chat.sessions.map((s) => `<div class="session ${s.id === S.chat.id ? 'on' : ''}" data-act="chat-select" data-id="${s.id}">
      <span>${esc(s.title || '未命名对话')}</span><button class="x" data-act="chat-delete" data-id="${s.id}" data-tip="删除" aria-label="删除对话">✕</button>
    </div>`).join('') : `<div class="empty" style="padding:20px 8px"><p class="small">还没有对话</p></div>`;
  }
  function renderChatSessions() {
    const el = $('#chatSessions');
    if (el) el.innerHTML = chatSessionsHTML();
  }
  function msgSteps(m) {
    try {
      const meta = m.metaJson ? JSON.parse(m.metaJson) : null;
      return meta?.steps || [];
    } catch (_) { return []; }
  }
  function stepsHTML(steps) {
    if (!steps?.length) return '';
    return `<div class="tool-steps">${steps.map((s) => `<div class="tool-step">
      <span class="ts-name">${esc(s.name || 'tool')}</span>
      <span class="ts-cmd">${esc(trunc(s.command || s.arguments || s.path || '', 90))}</span>
      <span class="ts-status">${s.status === 'success' ? '<span class="pill green">成功</span>' : s.status === 'error' || s.status === 'denied' ? '<span class="pill red">' + (s.status === 'denied' ? '拒绝' : '失败') + '</span>' : s.status === 'awaiting_approval' ? '<span class="pill amber">待审批</span>' : '<span class="pill accent"><span class="dot pulse"></span>运行中</span>'}</span>
    </div>`).join('')}</div>`;
  }
  function chatMessagesHTML() {
    const parts = [];
    if (!S.chat.msgs.length && !S.chat.streaming) {
      parts.push(`<div class="chat-empty">
        <div class="mark">✳</div><h3>把运维工作交给 assh</h3>
        <p>先做只读诊断，再提出修复方案；破坏性命令会停下来等你审批。凭据在离开本机前已脱敏。</p>
        <div class="chat-suggest">
          ${['看看所有服务器的健康状态', '找出磁盘占用最大的目录', '检查最近失败的服务和日志', '哪些端口正在监听？'].map((t) => `<button data-act="chat-suggest" data-text="${esc(t)}">${esc(t)}</button>`).join('')}
        </div>
      </div>`);
    }
    S.chat.msgs.forEach((m, i) => {
      if (m.role === 'tool' || m.role === 'system') return;
      const user = m.role === 'user';
      parts.push(`<div class="msg ${user ? 'user' : 'assistant'}">
        <div class="avatar">${user ? '你' : '✳'}</div>
        <div class="msg-body">
          <div class="msg-name">${user ? '你' : 'assh · AI'}</div>
          <div class="msg-text">${user ? esc(m.content) : `<div class="md">${renderMarkdown(m.content)}</div>${stepsHTML(msgSteps(m))}`}</div>
        </div>
      </div>`);
    });
    if (S.chat.streaming) {
      parts.push(`<div class="msg assistant" id="streamMsg">
        <div class="avatar">✳</div>
        <div class="msg-body">
          <div class="msg-name">assh · AI</div>
          <div class="msg-text"><span id="streamText">${esc(S.chat.streaming.text)}</span>${S.chat.streaming.text ? '' : '<span class="typing"><i></i><i></i><i></i></span>'}</div>
          <div id="streamSteps">${stepsHTML(S.chat.streaming.steps)}</div>
        </div>
      </div>`);
    }
    if (S.chat.sending && !S.chat.streaming) {
      parts.push(`<div class="msg assistant"><div class="avatar">✳</div><div class="msg-body"><div class="msg-name">assh · AI</div><div class="msg-text"><span class="typing"><i></i><i></i><i></i></span></div></div></div>`);
    }
    return parts.join('');
  }
  function renderChatMessages() {
    const el = $('#chatScroll');
    if (!el) return;
    el.innerHTML = chatMessagesHTML();
    scrollChat();
  }
  function updateStreamBubble() {
    const el = $('#streamMsg');
    if (!el) { renderChatMessages(); return; }
    const t = $('#streamText', el);
    if (t) t.textContent = S.chat.streaming?.text || '';
    const typing = $('.typing', el);
    if (typing && S.chat.streaming?.text) typing.remove();
    const steps = $('#streamSteps', el);
    if (steps) steps.innerHTML = stepsHTML(S.chat.streaming?.steps);
    scrollChat();
  }
  function scrollChat() {
    const el = $('#chatScroll');
    if (el) el.scrollTop = el.scrollHeight;
  }
  function openChatContext() {
    const hosts = S.state?.hosts || [];
    const sel = new Set(S.chat.selectedHosts || []);
    openModal(`
      <div class="modal-head"><div><h2>选择主机上下文</h2><div class="sub">AI 会优先在这些服务器上工作；留空则由它自己选择。</div></div></div>
      <div class="modal-body">
        ${hosts.length ? `<div class="host-picker" style="gap:8px">${hosts.map((h) => `<label style="padding:6px 10px"><input type="checkbox" value="${h.id}" ${sel.has(h.id) ? 'checked' : ''}><span>${esc(h.name)}</span></label>`).join('')}</div>` : '<p class="muted small">还没有服务器。</p>'}
      </div>
      <div class="modal-foot"><span class="spacer"></span><button class="btn" data-close>取消</button><button class="btn primary" data-act="chat-context-save">应用</button></div>`);
  }
  const SLASH_COMMANDS = [
    ['help', '列出所有命令'], ['hosts', '列出服务器'], ['health', '服务器体检'],
    ['logs', '最近错误日志'], ['ports', '监听端口'], ['disk', '磁盘占用 Top'],
    ['docker', '容器状态'], ['security', '安全检查'], ['probe', '采集系统信息'],
    ['run', '直接执行命令'], ['service', 'systemd 服务'], ['history', '命令历史'],
  ];
  // Composer completion: "/" at the start lists commands, "@" anywhere
  // lists hosts/groups/tags so names never have to be memorized.
  function chatMenuItems(value, caret) {
    const before = value.slice(0, caret);
    const slash = before.match(/^\/([\w-]*)$/);
    if (slash) {
      return SLASH_COMMANDS
        .filter(([n]) => n.startsWith(slash[1].toLowerCase()))
        .map(([n, d]) => ({ label: '/' + n, desc: d, insert: '/' + n + ' ', from: 0 }));
    }
    const at = before.match(/@([^\s@]*)$/);
    if (at) {
      const q = at[1].toLowerCase();
      const hosts = S.state?.hosts || [];
      const items = [{ label: '@all', desc: '全部服务器', insert: '@all ' }];
      for (const h of hosts) items.push({ label: '@' + h.name, desc: `${h.group || ''} ${h.addr}`.trim(), insert: '@' + h.name + ' ' });
      for (const g of [...new Set(hosts.map((h) => h.group).filter(Boolean))]) {
        items.push({ label: '@group:' + g, desc: '分组', insert: '@group:' + g + ' ' });
      }
      for (const t of [...new Set(hosts.flatMap((h) => h.tags || []))]) {
        items.push({ label: '@tag:' + t, desc: '标签', insert: '@tag:' + t + ' ' });
      }
      return items
        .filter((i) => i.label.toLowerCase().includes(q))
        .slice(0, 9)
        .map((i) => ({ ...i, from: caret - at[0].length }));
    }
    return [];
  }
  function paintChatMenu() {
    const ta = $('#chatInput');
    const menu = $('#chatMenu');
    if (!ta || !menu) return;
    const items = chatMenuItems(ta.value, ta.selectionStart ?? ta.value.length);
    S.chat.menu = items;
    S.chat.menuIdx = Math.min(S.chat.menuIdx || 0, Math.max(0, items.length - 1));
    if (!items.length) { menu.hidden = true; menu.innerHTML = ''; return; }
    menu.hidden = false;
    menu.innerHTML = items.map((i, idx) => `<button class="chat-menu-item ${idx === S.chat.menuIdx ? 'on' : ''}" data-act="chat-menu-item" data-idx="${idx}"><b>${esc(i.label)}</b><span>${esc(i.desc)}</span></button>`).join('');
  }
  function applyChatMenu(idx) {
    const ta = $('#chatInput');
    const item = (S.chat.menu || [])[idx];
    if (!ta || !item) return;
    const caret = ta.selectionStart ?? ta.value.length;
    ta.value = ta.value.slice(0, item.from) + item.insert + ta.value.slice(caret);
    const pos = item.from + item.insert.length;
    ta.focus();
    try { ta.setSelectionRange(pos, pos); } catch (_) {}
    S.chat.menuIdx = 0;
    paintChatMenu();
  }

  async function sendChat(textArg) {
    if (S.chat.sending) return;
    const ta = $('#chatInput');
    const text = (textArg || ta?.value || '').trim();
    if (!text) return;
    if (!S.state?.aiConfigured && !text.startsWith('/')) { toast('AI 未配置', '请在「设置 → AI」填写协议、地址与模型。', 'warn'); navigate('settings'); return; }
    if (ta) ta.value = '';
    S.chat.menu = []; const cm = $('#chatMenu'); if (cm) { cm.hidden = true; cm.innerHTML = ''; }
    S.chat.sending = true;
    S.chat.streaming = { text: '', steps: [] };
    S.chat.masked = 0;
    const sendSession = S.chat.id;
    S.chat.msgs.push({ role: 'user', content: text, id: Date.now() });
    renderChatMessages();
    const btn = $('[data-act="chat-send"]');
    if (btn) { btn.disabled = true; btn.innerHTML = '<span class="spinner"></span>'; }
    try {
      const res = await api('/chat', { method: 'POST', body: { sessionId: S.chat.id, message: text, hostIds: S.chat.selectedHosts || [] } });
      const steps = S.chat.streaming?.steps || [];
      const streamed = S.chat.streaming?.text || '';
      if (res.sessionId) S.chat.id = res.sessionId;
      // Never let a short final payload clobber the full streamed reply.
      const content = (res.message || '').length >= streamed.length ? (res.message || '') : streamed;
      if (S.chat.id === sendSession || !sendSession) S.chat.msgs.push({ role: 'assistant', content, metaJson: JSON.stringify({ steps }), id: Date.now() + 1 });
      S.chat.streaming = null;
      S.chat.sending = false;
      S.chat.masked = res.masked || S.chat.masked;
      S.chat.pendingApproval = null;
      renderChatMessages();
      loadSessions().then(() => renderChatSessions());
      if (S.page === 'chat') { const sel = $('#chatSessions'); if (sel) sel.innerHTML = chatSessionsHTML(); }
      refreshSoon();
    } catch (e) {
      S.chat.sending = false;
      const partial = S.chat.streaming?.text || '';
      S.chat.streaming = null;
      S.chat.msgs.push({ role: 'assistant', content: partial || ('✗ ' + e.message), id: Date.now() + 1 });
      renderChatMessages();
      toast('AI 请求失败', e.message, 'err');
    } finally {
      S.chat.sending = false;
      const b = $('[data-act="chat-send"]');
      if (b) { b.disabled = false; b.textContent = '发送'; }
      $('#chatInput')?.focus();
    }
  }

  // ---------------------------------------------------------------- insights
  function viewInsights() {
    const hosts = S.state?.hosts || [];
    if (!hosts.length) return `<div class="page-enter"><div class="list">${emptyState('◔', '还没有可观察的服务器', '添加服务器后，可以一次采集全部主机的负载、内存与磁盘。', '<button class="text primary" data-act="host-add">添加服务器</button>')}</div></div>`;
    const loaded = hosts.filter((h) => S.probes[h.id]).length;
    return `<div class="page-enter">
      <div class="toolbar">
        <span class="note">${loaded}/${hosts.length} 台已采集</span>
        ${loaded ? '' : '<span class="pm-chip">尚未采集</span>'}
        <span class="spacer"></span>
        <button class="text action" data-act="probe-all">采集全部</button>
        <button class="text" data-act="refresh">刷新页面</button>
      </div>
      <div class="list">
        ${hosts.map((h) => {
          const p = S.probes[h.id];
          const tone = (v, warn, bad) => v > bad ? 'red' : v > warn ? 'amber' : 'green';
          return `<div class="row insight-row">
            <span class="ic">${ic('chart', 18)}</span>
            <div class="who">
              <div class="name">${esc(h.name)} ${statusLine(h)}</div>
              <div class="sub">${p ? esc(trunc(p.os || '', 46)) + ' · ' + esc(p.uptime || '') : '还没有采集数据'}</div>
            </div>
            ${p ? `<div class="meters">
              <div class="meter"><span>负载</span><i class="${p.load1 > (p.cpus || 1) ? 'amber' : 'green'}" style="width:${clamp((p.load1 / Math.max(1, p.cpus || 1)) * 100, 0, 100)}%"></i><b>${(p.load1 ?? 0).toFixed(2)}</b></div>
              <div class="meter"><span>内存</span><i class="${tone(p.memPercent, 65, 85)}" style="width:${pct(p.memPercent)}%"></i><b>${pct(p.memPercent).toFixed(0)}%</b></div>
              <div class="meter"><span>磁盘</span><i class="${tone(p.diskPercent, 65, 85)}" style="width:${pct(p.diskPercent)}%"></i><b>${pct(p.diskPercent).toFixed(0)}%</b></div>
            </div>` : `<span class="note">未采集</span>`}
            <button class="text" data-act="probe-one" data-id="${h.id}">${p ? '刷新' : '采集'}</button>
          </div>`;
        }).join('')}
      </div>
      <div class="note" style="padding:0 2px">负载按 CPU 核数归一；内存与磁盘超过 65% 变黄，85% 变红。点击服务器可查看完整系统信息。</div>
    </div>`;
  }

  async function probeAll() {
    const hosts = (S.state?.hosts || []).filter((h) => !S.probes[h.id]);
    if (!hosts.length) { toast('已是最新', '所有主机都已采集，可单独刷新。', 'info'); return; }
    toast('开始采集', `${hosts.length} 台服务器`, 'info');
    let done = 0;
    for (const h of hosts) {
      try { S.probes[h.id] = await api(`/hosts/${h.id}/probe`, { method: 'POST' }); done++; if (S.page === 'insights') render(); } catch (_) {}
    }
    toast('采集完成', `${done}/${hosts.length} 台成功`, done ? 'ok' : 'err');
  }
  async function probeOne(id) {
    const h = hostById(id);
    if (!h) return;
    try {
      const p = await api(`/hosts/${h.id}/probe`, { method: 'POST' });
      S.probes[h.id] = p;
      if (S.page === 'insights') render();
      if (S.drawer?.hostId === h.id) { S.drawer.probe = p; loadDrawer(); }
      toast('已采集', h.name, 'ok');
    } catch (e) { toast('采集失败', e.message, 'err'); }
  }

  // ---------------------------------------------------------------- plugins
  // ------------------------------------------------------------ self-update
  async function checkUpdate(manual) {
    try {
      const st = await api('/update/check');
      S.update = st;
      const dot = $('#updateDot');
      if (dot) dot.hidden = !st.available;
      const btn = $('#updateBtn');
      if (btn) btn.title = st.available ? `有新版本 v${st.latest.version}，点击更新` : '检查更新';
      if (manual) openUpdateModal(st);
      else if (st.available) toast('有新版本', `assh v${st.latest.version} 可用，点击顶栏更新按钮升级`, 'ok');
      return st;
    } catch (e) {
      if (manual) toast('检查更新失败', e.message, 'err');
      return null;
    }
  }
  function openUpdateModal(st) {
    st = st || S.update;
    if (!st) { checkUpdate(true); return; }
    if (st.error) { toast('检查更新失败', st.error, 'err'); return; }
    const rel = st.latest || {};
    openModal(`
      <div class="modal-head"><div><h2>${st.available ? '发现新版本' : '已是最新版本'}</h2>
      <div class="sub">当前 v${esc(st.current)}${rel.version ? ' · 最新 v' + esc(rel.version) : ''}${rel.publishedAt ? ' · ' + esc(new Date(rel.publishedAt).toLocaleDateString('zh-CN')) : ''}</div></div>
      <span class="spacer"></span><button class="icon-btn tiny" data-close aria-label="关闭">✕</button></div>
      <div class="modal-body">
        ${st.available ? `<p class="small">更新会从 GitHub 下载 <span class="code-inline">${esc(rel.assetName || '')}</span>，校验 SHA256 后替换本程序并自动重启，旧版保留为 .bak 备份。数据目录不受影响。</p>
        ${rel.notes ? `<div class="field"><label>更新说明</label><div class="small" style="white-space:pre-wrap;max-height:220px;overflow:auto">${esc(rel.notes.slice(0, 3000))}</div></div>` : ''}`
        : '<p class="small">你正在运行最新版本。</p>'}
      </div>
      <div class="modal-foot"><button class="btn" data-close>关闭</button><span class="spacer"></span>
      ${st.available ? '<button class="btn primary" data-act="update-apply">立即更新并重启</button>' : '<button class="btn" data-act="update-check">重新检查</button>'}</div>`);
  }
  async function applyUpdate() {
    if (S.updating) return;
    S.updating = true;
    toast('正在更新', '下载并校验中，完成后自动重启…', 'ok');
    try {
      const res = await api('/update/apply', { method: 'POST' });
      if (res.updated) {
        closeModal();
        toast('更新完成', '已升级到 v' + res.version + '，正在重启，页面将自动恢复', 'ok');
        const poll = async (n) => {
          try { const r = await fetch('/api/state'); if (r.ok) { location.reload(); return; } } catch (_) {}
          if (n < 40) setTimeout(() => poll(n + 1), 1000);
          else location.reload();
        };
        setTimeout(() => poll(0), 1500);
      } else {
        toast('已是最新版本', 'v' + res.version, 'ok');
      }
    } catch (e) { toast('更新失败', e.message, 'err'); }
    S.updating = false;
  }

  async function loadPlugins() {
    try { S.plugins = await api('/plugins'); } catch (e) { toast('读取插件失败', e.message, 'err'); S.plugins = { plugins: [], recipes: [], dir: '' }; }
  }
  async function loadMarket() {
    const seq = (S.marketSeq = (S.marketSeq || 0) + 1);
    S.marketLoading = true;
    if (S.page === 'plugins') render();
    let data;
    try { data = await api('/plugins/market?q=' + encodeURIComponent(S.marketQuery || '')); }
    catch (e) { data = { index: [], github: [], indexError: e.message }; }
    if (seq !== S.marketSeq) return; // a newer search superseded this one
    S.market = data;
    S.marketLoading = false;
    if (S.page === 'plugins') render();
  }
  function marketCard(e, fromGithub) {
    const installed = e.installed;
    const updatable = installed && e.version && installed !== e.version;
    const src = JSON.stringify(e.source || {});
    return `<div class="pm-card">
      <div class="pm-top">
        <div class="pm-logo">${esc((e.name || e.id || '?').trim().slice(0, 1).toUpperCase())}</div>
        <div class="pm-who">
          <div class="pm-name"><b>${esc(e.name || e.id)}</b>${e.version ? `<span class="pm-chip">v${esc(e.version)}</span>` : ''}${e.type ? `<span class="pm-chip soft">${esc(e.type)}</span>` : ''}</div>
          <div class="pm-by">${esc(e.author || '')}${e.stars ? ' · ★ ' + e.stars : ''}${fromGithub ? ' · GitHub' : ' · 官方索引'}</div>
        </div>
        ${updatable ? `<button class="pm-act primary" data-act="plugin-install" data-source='${esc(src)}'>更新</button>`
          : installed ? `<button class="pm-act" data-act="plugin-uninstall" data-id="${esc(e.id)}">卸载</button>`
          : `<button class="pm-act primary" data-act="plugin-preview" data-source='${esc(src)}'>安装</button>`}
      </div>
      <p class="pm-sum">${esc(e.description || '没有描述。')}</p>
      <div class="pm-meta">
        ${(e.commands || []).map((c) => `<span class="pm-chip">/${esc(c)}</span>`).join('')}
        ${(e.tags || []).map((t) => `<span class="pm-chip soft">${esc(t)}</span>`).join('')}
        ${installed ? `<span class="pm-chip up">已安装 v${esc(installed)}</span>` : ''}
      </div>
    </div>`;
  }
  async function previewPlugin(sourceJSON) {
    let mf;
    try { mf = await api('/plugins/preview', { method: 'POST', body: { entry: JSON.parse(sourceJSON) } }); }
    catch (e) { toast('读取插件信息失败', e.message, 'err'); return; }
    const perm = mf.permissions || {};
    const permLines = [
      perm.secrets === 'none' || !perm.secrets ? '不接触任何凭据' : '凭据：' + perm.secrets,
      (perm.network || []).length ? '网络：' + perm.network.join('、') : '不发起网络请求',
      mf.type === 'tool' ? '本地进程运行，安装后默认停用，确认后再启用' : '纯命令包，命令由 assh 代跑并走审批',
    ];
    openModal(`
      <div class="modal-head"><div><h2>安装 ${esc(mf.name)}</h2><div class="sub">v${esc(mf.version || '—')} · ${esc(mf.author || '')} · ${esc(mf.type || 'tool')}</div></div><span class="spacer"></span><button class="icon-btn tiny" data-close aria-label="关闭">✕</button></div>
      <div class="modal-body">
        <p class="small">${esc(mf.description || '')}</p>
        ${(mf.commands || []).length ? `<div class="field"><label>提供的 / 命令</label>${mf.commands.map((c) => `<div class="small"><span class="code-inline">/${esc(c.name)}</span> ${esc(c.description || '')} <span class="note">${esc(c.risk || 'safe')}</span></div>`).join('')}</div>` : ''}
        ${(mf.tools || []).length ? `<div class="field"><label>提供的工具</label>${mf.tools.map((t) => `<div class="small"><span class="code-inline">${esc(t.name)}</span> ${esc(t.description || '')}</div>`).join('')}</div>` : ''}
        <div class="field"><label>权限</label>${permLines.map((l) => `<div class="small">· ${esc(l)}</div>`).join('')}</div>
      </div>
      <div class="modal-foot"><button class="btn" data-close>取消</button><span class="spacer"></span>
        <button class="btn primary" data-act="plugin-install" data-source='${esc(sourceJSON)}'>确认安装</button></div>`);
  }
  async function installPlugin(sourceJSON) {
    try {
      const mf = await api('/plugins/install', { method: 'POST', body: { entry: JSON.parse(sourceJSON) } });
      closeModal();
      toast('已安装', mf.name + ' v' + (mf.version || '') + (mf.enabled ? '' : '（默认停用，确认后启用）'), 'ok');
      await loadPlugins(); await loadMarket();
    } catch (e) { toast('安装失败', e.message, 'err'); }
  }
  function pluginCard(p) {
    const initial = (p.name || p.id || '?').trim().slice(0, 1).toUpperCase();
    const tools = p.tools || [];
    return `<div class="pm-card">
      <div class="pm-top">
        <div class="pm-logo">${esc(initial)}</div>
        <div class="pm-who">
          <div class="pm-name"><b>${esc(p.name || p.id)}</b><span class="pm-chip">${esc(p.version || '—')}</span></div>
          <div class="pm-by">本地插件 · ${tools.length} 个工具${p.error ? ' · <span style="color:var(--red)">' + esc(p.error) + '</span>' : ''}</div>
        </div>
        <button class="pm-act ${p.enabled ? '' : 'get'}" data-act="plugin-toggle" data-id="${esc(p.id)}" data-enabled="${p.enabled ? '0' : '1'}">${p.enabled ? '停用' : '启用'}</button>
      </div>
      <p class="pm-sum">${esc(p.description || '没有描述。')}</p>
      <div class="pm-meta">
        <span class="pm-chip ${p.enabled ? 'up' : 'bad'}">${p.enabled ? '启用' : '停用'}</span>
        ${tools.map((t) => `<button class="pm-chip" data-tip="${esc(t.description || '')} · 风险 ${esc(t.risk || 'safe')}" data-act="plugin-tool" data-id="${esc(p.id)}" data-tool="${esc(t.name)}" data-plugin="${esc(p.name)}">${esc(t.name)}</button>`).join('')}
      </div>
    </div>`;
  }
  function recipeCard(r) {
    return `<div class="pm-card">
      <div class="pm-top">
        <div class="pm-logo">${ic('terminal', 17)}</div>
        <div class="pm-who">
          <div class="pm-name"><b>${esc(r.name)}</b>${riskBadge(r.risk)}</div>
          <div class="pm-by">内置配方 · 随 assh 提供</div>
        </div>
        <button class="pm-act primary" data-act="recipe-run" data-name="${esc(r.name)}" data-command="${esc(r.command)}">运行</button>
      </div>
      <p class="pm-sum">${esc(r.description || '')}</p>
      <div class="pm-meta">${(r.tags || []).map((t) => `<span class="pm-chip soft">${esc(t)}</span>`).join('') || '<span class="pm-chip soft">诊断</span>'}</div>
    </div>`;
  }
  function viewPlugins() {
    const data = S.plugins || { plugins: [], recipes: [], dir: '' };
    const q = (S.pluginQuery || '').toLowerCase();
    const recipes = (data.recipes || []).filter((r) => !q || [r.name, r.description, ...(r.tags || [])].join(' ').toLowerCase().includes(q));
    const plugins = (data.plugins || []).filter((p) => !q || [p.name, p.id, p.description, ...(p.tools || []).map((t) => t.name)].join(' ').toLowerCase().includes(q));
    return `<div class="page-enter">
      <div class="toolbar pm-head">
        <div class="pm-find"><span>⌕</span><input id="pluginFind" value="${esc(S.pluginQuery || '')}" placeholder="搜索插件与配方…" autocomplete="off"></div>
        <span class="spacer"></span>
        <span class="note">${plugins.length} 个插件 · ${recipes.length} 个配方</span>
        <button class="text action" data-act="plugins-reload">重新扫描</button>
      </div>
      <div class="pm-body">
        <section class="pm-sec">
          <div class="pm-sechead"><h3>已安装</h3><span>本地子进程，通过 JSON-RPC 暴露工具</span></div>
          ${plugins.length ? `<div class="pm-grid">${plugins.map(pluginCard).join('')}</div>` :
            `<div class="pm-empty">${ic('plug', 20)}<b>还没有安装插件</b><span>把插件目录放进 <span class="code-inline">${esc(data.dir || '~/.assh/plugins')}</span>，其中包含 plugin.json 与可执行文件。</span></div>`}
        </section>
        <section class="pm-sec">
          <div class="pm-sechead"><h3>插件市场</h3><span>官方索引 + GitHub topic:assh-plugin，安装前先看权限</span></div>
          <div class="pm-find" style="margin-bottom:10px"><span>⌕</span><input id="marketFind" value="${esc(S.marketQuery || '')}" placeholder="搜索市场，或粘贴 GitHub 仓库 URL 直接安装…" autocomplete="off">
            <button class="btn sm" data-act="market-search">搜索</button>
            <button class="btn sm primary" data-act="market-url-install">从 URL 安装</button></div>
          ${S.marketLoading ? '<div class="pm-empty">正在拉取索引…</div>'
            : S.market ? `
              ${S.market.indexError ? `<div class="pm-empty">官方索引拉取失败：${esc(S.market.indexError)}</div>` : ''}
              ${(S.market.index || []).length ? `<div class="pm-grid">${S.market.index.map((e) => marketCard(e, false)).join('')}</div>` : ''}
              ${(S.market.github || []).length ? `<div class="pm-sechead" style="margin-top:14px"><h3>GitHub</h3><span>topic:assh-plugin</span></div><div class="pm-grid">${S.market.github.map((e) => marketCard(e, true)).join('')}</div>` : ''}
              ${!(S.market.index || []).length && !(S.market.github || []).length && !S.market.indexError ? '<div class="pm-empty">没有匹配的插件。把你的插件仓库打上 topic <span class="code-inline">assh-plugin</span> 就会出现在这里。</div>' : ''}`
            : '<div class="pm-empty"><button class="btn sm" data-act="market-load">加载市场</button></div>'}
        </section>
        <section class="pm-sec">
          <div class="pm-sechead"><h3>内置配方</h3><span>一键执行常见诊断，零配置可用</span></div>
          <div class="pm-grid">${recipes.map(recipeCard).join('')}</div>
        </section>
        <div class="pm-foot">
          <p class="pm-trust">${ic('shield', 14)}插件以本地进程运行，权限与 assh 相同；只安装你信任的插件。破坏性工具调用仍会进入审批。</p>
          <span class="note">目录 ${esc(data.dir || '~/.assh/plugins')}</span>
        </div>
      </div>
    </div>`;
  }

  function openRecipe(name, command) {
    const hosts = S.state?.hosts || [];
    openModal(`
      <div class="modal-head"><div><h2>${esc(name)}</h2><div class="sub">在服务器上执行内置运维配方</div></div><span class="spacer"></span><button class="icon-btn tiny" data-close aria-label="关闭">✕</button></div>
      <form data-form="recipe" data-command="${esc(command)}">
        <div class="modal-body">
          <div class="field"><label>目标服务器</label><select class="select" name="hostId">${hosts.map((h) => `<option value="${h.id}">${esc(h.name)} · ${esc(h.addr)}</option>`).join('')}</select></div>
          <div class="field" style="margin-top:12px"><label>命令</label><textarea class="textarea" name="command" rows="5">${esc(command)}</textarea></div>
        </div>
        <div class="modal-foot"><span class="spacer"></span><button type="button" class="btn" data-close>取消</button><button type="submit" class="btn primary">执行</button></div>
      </form>`);
  }

  // ---------------------------------------------------------------- masking
  async function loadMasking() {
    try {
      S.masking = await api('/masking');
      S.maskLog = S.masking.recent || [];
    } catch (e) { toast('读取脱敏设置失败', e.message, 'err'); }
  }
  function maskKinds(kinds) {
    return (kinds || []).map((k) => `<span class="msk-kind hit">${esc(k)}</span>`).join('') || '<span class="msk-kind">已脱敏</span>';
  }
  const MASK_DEMO = [
    { id: 'secrets', name: '密钥与令牌', sub: '私钥、JWT、云厂商密钥、GitHub / OpenAI / Anthropic 令牌、password= 赋值', len: '密钥' },
    { id: 'personal', name: '个人数据', sub: '邮箱、手机号、身份证号、银行卡、UUID', len: '个人' },
    { id: 'custom', name: '自定义敏感词', sub: '项目代号、客户名称、租户标识，以及你写的正则规则', len: '自定义' },
  ];
  function maskWindow() {
    const days = S.maskRange === 7 ? 7 : 30;
    const cut = Date.now() - days * 86400000;
    const evs = (S.maskLog || []).filter((e) => new Date(e.at).getTime() >= cut);
    return { days, evs };
  }
  function maskDayBars(days) {
    const out = Array.from({ length: days }, () => 0);
    for (const e of S.maskLog || []) {
      const d = Math.floor((Date.now() - new Date(e.at).getTime()) / 86400000);
      const i = days - 1 - d;
      if (i >= 0 && i < days) out[i] += e.count || 0;
    }
    return out;
  }
  function maskRangeSeg() {
    const cur = S.maskRange === 7 ? 7 : 30;
    return `<div class="set-seg small">${[7, 30].map((d) => `<button type="button" class="${cur === d ? 'on' : ''}" data-act="mask-range" data-v="${d}">${d} 天</button>`).join('')}</div>`;
  }
  function maskSampleHTML(ev) {
    const sample = ev.sample || '';
    if (!sample) return '<div class="msk-text">这次只记录了规则，没有保留正文。</div>';
    return `<div class="msk-text">${esc(sample).replace(/\{\{[^{}\s]{1,64}\}\}/g, (m) => `<mark class="msk-ph">${m}</mark>`)}</div>`;
  }
  function maskDetailHTML(ev) {
    const hits = (ev.hits && ev.hits.length) ? ev.hits : (ev.kinds || []).map((k) => ({ kind: k, count: 0 }));
    return `<div class="msk-one" style="margin-bottom:8px">
      <div class="msk-onebar">
        <button class="text msk-back" data-act="mask-close">← 返回</button>
        <span class="msk-crumb">/</span>
        <span class="msk-when">${new Date(ev.at).toLocaleString('zh-CN')}</span>
        <span class="spacer"></span>
        <button class="text" data-act="mask-close">关闭</button>
      </div>
      <div class="msk-req">
        <div class="msk-who">
          <span class="msk-chip">${esc(ev.route || '对话运维')}</span>
          ${ev.model ? `<span class="msk-chip mono">${esc(ev.model)}</span>` : ''}
          <span class="msk-chip">${ev.count || 0} 处</span>
        </div>
      </div>
      <div class="msk-onegrid">
        <div>
          <div class="msk-chead"><h2>模型实际收到的内容</h2><span class="msk-hint">真实值只在本机内存里替换</span></div>
          <div class="msk-msgs"><div class="msk-msg"><div class="msk-mhead"><span class="msk-role">脱敏后</span></div>${maskSampleHTML(ev)}</div></div>
        </div>
        <div>
          <div class="msk-chead"><h2>命中的规则</h2></div>
          <div class="msk-msgs"><div class="msk-msg"><div class="msk-mhead"><span class="msk-role">kinds</span></div><div class="msk-text">${hits.map((h) => `<span class="msk-kind hit">${esc(h.kind)}${h.count ? ` ×${h.count}` : ''}</span>`).join('') || '<span class="msk-kind">已脱敏</span>'}</div></div></div>
          <ol class="msk-steps">
            <li><i class="msk-sdot"></i><div><div class="msk-st">在本机替换</div><div class="msk-ss">真实值写入本地加密映射，离开本机的是确定性占位符。</div></div></li>
            <li><i class="msk-sdot"></i><div><div class="msk-st">模型只看到占位符</div><div class="msk-ss">同一个值永远是同一个占位符，模型可以推理，但无法还原。</div></div></li>
            <li><i class="msk-sdot"></i><div><div class="msk-st">显示前恢复</div><div class="msk-ss">模型回复里的占位符在这台机器上换回原值。</div></div></li>
          </ol>
        </div>
      </div>
    </div>`;
  }
  function maskRowHTML(ev) {
    return `<button class="msk-row" data-key="mask:${esc(ev.id)}" data-act="mask-open" data-id="${esc(ev.id)}">
      <span class="msk-time">${clock(ev.at)}</span>
      <span class="msk-route">${esc(ev.route || '对话运维')}</span>
      <span class="msk-model">${esc(ev.model || '')}</span>
      <span class="msk-kinds">${maskKinds(ev.kinds)}</span>
      <span class="msk-n">${ev.count}</span>
      <span class="msk-chev">›</span>
    </button>`;
  }
  // A new masking event patches the list and rolls the counters instead of
  // re-rendering the whole page under the reader.
  function maskLiveInsert(d) {
    const list = $('#mskList');
    if (!list) { render(); return; }
    const empty = list.querySelector('.msk-none');
    if (empty) empty.remove();
    const tpl = document.createElement('template');
    tpl.innerHTML = maskRowHTML(d).trim();
    const row = tpl.content.firstElementChild;
    row.classList.add('enter');
    list.prepend(row);
    while (list.children.length > 60) list.lastElementChild.remove();
    const total = document.querySelector('[data-msk-total]');
    if (total) countUp(total, (Number(total.dataset.v ?? total.textContent) || 0) + (d.count || 0));
    const num = document.querySelector('.msk-num');
    if (num && S.masking) countUp(num, S.masking.masked || Number(num.dataset.v) || 0);
  }
  function viewMasking() {
    const data = S.masking;
    if (!data) return `<div class="page-enter msk-page" aria-hidden="true">
      <div class="msk-card">
        <div class="skeleton" style="height:20px;width:46%;margin-bottom:10px"></div>
        <div class="skeleton" style="height:12px;width:72%;margin-bottom:22px"></div>
        <div style="display:flex;gap:28px;align-items:flex-end">
          <div class="skeleton" style="height:44px;width:130px"></div>
          <div class="skeleton" style="height:30px;width:90px"></div>
          <div class="skeleton" style="height:30px;width:90px"></div>
        </div>
        <div class="skeleton" style="height:26px;margin-top:20px"></div>
        <div class="skeleton" style="height:34px;margin-top:16px;border-radius:20px"></div>
      </div>
      <div class="section"><div class="list">
        ${[0, 1, 2].map(() => '<div class="skeleton" style="height:38px;margin:8px 14px"></div>').join('')}
      </div></div>
    </div>`;
    const o = data.options || {};
    const { days, evs } = maskWindow();
    const recent = evs.slice(0, 60);
    const total = evs.reduce((n, e) => n + (e.count || 0), 0);
    const last = recent[0];
    const enabledRules = [o.secrets !== false, o.personal !== false, o.hostnames, (o.words || []).length, (o.rules || []).length].filter(Boolean).length;
    const routes = new Map();
    for (const e of evs) {
      const k = e.route || '对话运维';
      routes.set(k, (routes.get(k) || 0) + (e.count || 0));
    }
    const routeList = [...routes.entries()].sort((a, b) => b[1] - a[1]);
    const bars = maskDayBars(days);
    const peak = Math.max(1, ...bars);
    const sel = (S.maskLog || []).find((e) => e.id === S.maskSel?.id) || S.maskSel;
    return `<div class="page-enter msk-page">
      <div class="msk-card">
        <div class="msk-head">
          <div class="msk-title">
            <h2>真实凭据永不离开这台机器</h2>
            <div class="msk-sub">在发往 AI 之前，密码、令牌、私钥、邮箱等会被替换为本地占位符；回复里的占位符在显示前恢复。映射使用本机密钥加密保存。</div>
          </div>
          <span class="msk-off-ic">${ic('shield', 22)}</span>
        </div>
        <div class="msk-band">
          <div class="msk-nums"><span class="msk-num" data-count="${data.masked || 0}">${data.masked || 0}</span><span class="msk-unit">个本地映射</span></div>
          <div class="msk-stats">
            <div class="msk-stat"><b data-count="${total}" data-msk-total>${total}</b><span>${days} 天脱敏次数</span></div>
            <div class="msk-stat"><b>${enabledRules}</b><span>启用规则组</span></div>
            <div class="msk-stat"><b>${last ? ago(last.at) : '—'}</b><span>最近一次</span></div>
          </div>
        </div>
        <div class="msk-where">${routeList.length
          ? routeList.map(([r, n]) => `<span class="msk-chip">${esc(r)} <b>${n}</b></span>`).join('')
          : '<span class="msk-hint">还没有请求经过脱敏。与 AI 对话时命中的内容会出现在这里。</span>'}</div>
        <div class="msk-days">
          ${bars.map((v, i) => {
            const d = new Date(Date.now() - (bars.length - 1 - i) * 86400000);
            const label = `${d.getMonth() + 1}月${d.getDate()}日 · ${v} 处`;
            return `<span class="msk-day ${v ? '' : 'zero'} ${i === bars.length - 1 ? 'now' : ''}" tabindex="0" role="img" aria-label="${label}" data-tip="${label}" style="height:${v ? Math.max(5, (v / peak) * 26) : 3}px"></span>`;
          }).join('')}
        </div>
        <div class="msk-flow" style="--flow-w:${Math.min(4, 1 + Math.log10(total + 1)).toFixed(1)}px" data-tip="${days} 天共脱敏 ${total} 处">
          <div class="msk-flow-node"><b>本机</b></div><div class="msk-flow-link"><i style="animation-delay:0s"></i></div>
          <div class="msk-flow-node">脱敏</div><div class="msk-flow-link"><i style="animation-delay:.45s"></i></div>
          <div class="msk-flow-node">AI 提供商</div><div class="msk-flow-link"><i style="animation-delay:.9s"></i></div>
          <div class="msk-flow-node">回复还原</div>
        </div>
      </div>

      <div class="section">
        <div class="row-head"><span class="label">脱敏什么</span><span class="spacer"></span><span class="note">点击展开示例</span><button class="text" data-act="mask-settings">规则设置 ›</button></div>
        <div class="msk-demo">
          ${MASK_DEMO.map((d) => `<div>
            <button class="md-row" data-act="mask-demo" data-id="${d.id}" aria-expanded="${S.maskOpen === d.id ? 'true' : 'false'}">
              <span class="md-thumb">${ic('shield', 16)}</span>
              <span class="md-words"><span class="md-name">${d.name}</span><span class="md-sub">${d.sub}</span></span>
              <span class="md-len">${d.len}</span>
              <span class="md-chev">›</span>
            </button>
            ${S.maskOpen === d.id ? `<div class="md-body">
              <div class="md-step"><b>原文</b><p>password=Hunter2! · alice@example.com · sk-proj-AbCdEfGhIjKlMnOpQrStUv</p></div>
              <div class="md-step"><b>发给 AI</b><p><code>{{PASSWORD_7K2M}}</code> · <code>{{EMAIL_X9Q4}}</code> · <code>{{OPENAI_KEY_4F8P}}</code></p></div>
            </div>` : ''}
          </div>`).join('')}
        </div>
      </div>

      <div class="section">
        <div class="row-head"><span class="label">最近脱敏</span><span class="spacer"></span>${maskRangeSeg()}<span class="msk-live"><i></i>实时</span></div>
        ${sel ? maskDetailHTML(sel) : ''}
        <div class="msk-list" id="mskList">
          ${recent.length ? recent.map(maskRowHTML).join('') : `<div class="msk-none">这 ${days} 天还没有脱敏记录。与 AI 对话时，命中敏感内容的请求会出现在这里。</div>`}
        </div>
      </div>
    </div>`;
  }

  // ---------------------------------------------------------------- motion helpers
  // Keyed patch: reuse the existing node for each data-key so hover, focus,
  // scroll and running transitions survive a refresh. Only attributes and
  // inner HTML are synced, and nodes are moved only when out of order
  // (moving a node restarts its CSS animations).
  function patchKeyed(container, htmlList) {
    if (!container) return;
    const tpl = document.createElement('template');
    const existing = new Map();
    for (const ch of container.children) {
      if (ch.dataset?.key) existing.set(ch.dataset.key, ch);
    }
    const seen = new Set();
    // FLIP: remember where surviving nodes were, then slide them from
    // there to their new slot instead of teleporting on reorder.
    const before = new Map();
    if (!reducedMotion()) {
      for (const [k, el] of existing) before.set(k, el.getBoundingClientRect().top);
    }
    htmlList.forEach((html, i) => {
      tpl.innerHTML = String(html).trim();
      const fresh = tpl.content.firstElementChild;
      if (!fresh) return;
      const k = fresh.dataset.key || ('i' + i);
      seen.add(k);
      let el = existing.get(k);
      if (!el) {
        el = fresh;
        el.classList.add('enter');
        setTimeout(() => el.classList.remove('enter'), 450);
      } else if (el.outerHTML.replace(' enter', '') !== fresh.outerHTML) {
        for (const a of [...el.attributes]) if (!fresh.hasAttribute(a.name)) el.removeAttribute(a.name);
        for (const a of fresh.attributes) if (el.getAttribute(a.name) !== a.value) el.setAttribute(a.name, a.value);
        if (el.innerHTML !== fresh.innerHTML) el.innerHTML = fresh.innerHTML;
      }
      if (container.children[i] !== el) container.insertBefore(el, container.children[i] || null);
    });
    for (const [k, el] of existing) if (!seen.has(k)) el.remove();
    while (container.children.length > htmlList.length) container.lastElementChild.remove();
    if (before.size) {
      for (const [k, el] of existing) {
        if (!seen.has(k) || typeof el.animate !== 'function') continue;
        const dy = (before.get(k) || 0) - el.getBoundingClientRect().top;
        if (Math.abs(dy) > 1 && Math.abs(dy) < 600) {
          el.animate(
            [{ transform: `translateY(${dy}px)` }, { transform: 'none' }],
            { duration: 320, easing: 'cubic-bezier(.16,1,.3,1)' },
          );
        }
      }
    }
  }

  function reducedMotion() {
    return !!window.asshMotion?.get() || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
  }

  // Numbers roll to their new value instead of snapping; a refresh that
  // changes nothing animates nothing.
  function countUp(el, to) {
    if (!el) return;
    to = Number(to) || 0;
    const from = Number(el.dataset.v ?? el.textContent) || 0;
    el.dataset.v = String(to);
    if (from === to || reducedMotion()) { el.textContent = String(to); return; }
    const start = performance.now(), dur = 480;
    cancelAnimationFrame(el._countRaf);
    const step = (t) => {
      const p = Math.min(1, (t - start) / dur);
      const e = 1 - Math.pow(1 - p, 3);
      el.textContent = String(Math.round(from + (to - from) * e));
      if (p < 1) el._countRaf = requestAnimationFrame(step);
    };
    el._countRaf = requestAnimationFrame(step);
  }

  // ---------------------------------------------------------------- routing
  // The routing stage, played by assh's own decisions: every entry point
  // on the left, the local policy in the middle, and the servers a command
  // can land on to the right. The stage, the trace under it and the request
  // list all read the same records the rest of assh keeps.
  // The three real clients. AI chat and the web terminal are modes inside
  // the web app, so they are not separate entry points here.
  const RT_SRC = {
    web: { label: '网页', color: 'var(--accent)', glyph: '▤' },
    cli: { label: 'CLI', color: 'var(--cyan)', glyph: '>_' },
    mcp: { label: 'MCP', color: 'var(--amber)', glyph: '◈' },
  };
  const RT_DEPTH = { all: '全部服务器', active: '仅活跃', online: '仅在线' };
  const RT_NS = 'http://www.w3.org/2000/svg';
  function rtSrc(id) { return RT_SRC[id] || RT_SRC.web; }
  function rtDay(at) {
    const d = new Date(at);
    if (isNaN(d)) return '';
    const p = (n) => String(n).padStart(2, '0');
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate());
  }
  function rtToday() { return rtDay(new Date().toISOString()); }
  function rtDayLabel(k) {
    if (k === rtToday()) return '今天';
    if (k === rtDay(new Date(Date.now() - 86400000).toISOString())) return '昨天';
    return k.slice(5).replace('-', '/');
  }
  function rtGroupOf(h) { return String(h?.group || '').trim() || '未分组'; }
  function rtHostByName(name) { return (S.state?.hosts || []).find((h) => h.name === name); }
  function rtHostColor(id) {
    const i = Math.max(0, (S.state?.hosts || []).findIndex((h) => h.id === id));
    return ['var(--c1)', 'var(--c2)', 'var(--c3)', 'var(--c4)', 'var(--c5)', 'var(--c6)', 'var(--c7)'][i % 7];
  }
  function rtHiddenName(name) {
    const i = Math.max(0, (S.state?.hosts || []).findIndex((h) => h.name === name));
    return 'server-' + (i + 1);
  }
  function rtName(name) { return S.rt.hide ? rtHiddenName(name) : (name || '本机'); }
  function rtAddr(h) { return S.rt.hide ? '••••••' : `${h.username}@${h.addr}:${h.port}`; }
  function rtRunSource(r) {
    const via = String(r.via || '').toLowerCase();
    if (via === 'web' || via === 'cli' || via === 'mcp') return via;
    // Older runs used via=ai for every chat command; the actor still says
    // which client started it. Anything else came from the web console.
    if (via === 'ai') return r.actor === 'cli' ? 'cli' : r.actor === 'mcp' ? 'mcp' : 'web';
    return 'web';
  }
  function rtApprovalId(r) {
    if (r && r.approvalId) return r.approvalId;
    if (r && r.kind === 'approval') return r.ev?.approvalId || r.ev?.runId || '';
    return '';
  }
  // A pending approval in the request list may predate a page reload, where
  // the activity event has no id. Fall back to the command and host so the
  // row still offers a real accept button.
  function rtPendingApproval(r) {
    const list = S.approvals || [];
    const id = rtApprovalId(r);
    if (id) {
      const hit = list.find((a) => a.id === id);
      if (hit) return hit;
    }
    return list.find((a) => a.command === r.command && (!a.hostName || a.hostName === r.host)) || null;
  }
  function rtRunReq(r) {
    // A live run_end carries no start time; take it from the run already in
    // state so the request keeps the time it was asked, not the time it ended.
    if (!r.startedAt && !r.at) {
      const known = (S.state?.recentRuns || []).find((x) => x.id === r.id);
      if (known) r = Object.assign({}, known, r);
    }
    return {
      id: r.id, key: r.id, at: r.startedAt || r.at || r.endedAt || new Date().toISOString(), source: rtRunSource(r), host: r.hostName,
      hostId: r.hostId, command: r.command, status: r.status, risk: r.risk,
      durationMs: r.durationMs, exitCode: r.exitCode, approvalId: r.approvalId,
      redacted: r.redacted, run: r, kind: 'run',
    };
  }
  function rtKey(req) {
    const bucket = Math.floor(new Date(req.at).getTime() / 8000);
    if (req.kind !== 'run') return req.kind + '|' + (req.host || '') + '|' + bucket;
    return req.kind + '|' + (req.host || '') + '|' + (req.command || '') + '|' + bucket;
  }
  function rtFeed() {
    const map = new Map();
    for (const r of S.state?.recentRuns || []) map.set(r.id, rtRunReq(r));
    for (const r of S.rt.live || []) map.set(r.kind === 'run' ? r.id : rtKey(r), r);
    for (const ev of S.activity) {
      if (ev.kind.startsWith('run_') || ev.kind === 'hosts_changed' || ev.kind === 'approval_decided') continue;
      if (!['terminal', 'approval', 'host_probe'].includes(ev.kind)) continue;
      const terminalCmd = /已断开/.test(ev.title || '') ? '关闭终端' : '打开终端';
      const req = {
        id: ev.id, at: ev.at,
        source: ev.kind === 'approval' ? (ev.actor === 'cli' ? 'cli' : ev.actor === 'mcp' ? 'mcp' : 'web') : 'web',
        host: ev.host || '本机', hostId: '',
        command: ev.kind === 'terminal' ? terminalCmd : (ev.cmd || ev.title),
        status: ev.kind === 'approval' ? 'pending' : 'info', risk: ev.sub || '',
        approvalId: ev.kind === 'approval' ? (ev.approvalId || ev.runId || '') : '',
        durationMs: 0, kind: ev.kind, ev,
      };
      req.key = rtKey(req);
      if (!map.has(req.key)) map.set(req.key, req);
    }
    return [...map.values()].sort((a, b) => new Date(b.at) - new Date(a.at));
  }
  function rtVisible(feed) {
    let out = feed;
    if (S.rt.day) out = out.filter((r) => rtDay(r.at) === S.rt.day);
    if (S.rt.source) out = out.filter((r) => r.source === S.rt.source);
    if (S.rt.group) out = out.filter((r) => rtGroupOf(rtHostByName(r.host) || {}) === S.rt.group);
    return out;
  }
  function rtHosts() {
    let hs = S.state?.hosts || [];
    if (S.rt.group) hs = hs.filter((h) => rtGroupOf(h) === S.rt.group);
    if (S.rt.depth === 'online') hs = hs.filter(isOnline);
    if (S.rt.depth === 'active') hs = hs.filter((h) => isOnline(h) || liveState(S.hostLive[h.name]) !== 'idle');
    return hs;
  }
  function rtStatusOf(r) {
    if (r.kind === 'approval' || r.status === 'pending') return '待审批';
    if (r.kind === 'terminal') return r.command === '关闭终端' ? '已断开' : '已连接';
    if (r.kind === 'host_probe') return '已采集';
    if (r.status === 'running') return '执行中';
    if (r.status === 'success') return '完成';
    if (r.status === 'denied') return '已拒绝';
    if (r.status === 'timeout') return '超时';
    if (r.status === 'failed' || r.status === 'error') return '失败';
    return '事件';
  }
  function rtTone(r) {
    if (r.kind === 'approval' || r.status === 'pending' || r.status === 'running') return 'wait';
    if (['failed', 'timeout', 'denied', 'error'].includes(r.status)) return 'err';
    if (r.kind === 'terminal' && r.command === '关闭终端') return 'muted';
    return 'ok';
  }
  function rtStats(feed) {
    return {
      n: feed.length,
      pending: feed.filter((r) => r.kind === 'approval' || r.status === 'pending').length,
      err: feed.filter((r) => ['failed', 'timeout', 'denied', 'error'].includes(r.status)).length,
    };
  }
  function rtStatsHTML(s) {
    return `<span class="rt-stat" data-stat="n" data-act="rt-errors" data-tip="查看最近一条失败"><b data-count="${s.n}">${s.n}</b><span>请求</span></span>
      <span class="rt-stat ${s.pending ? 'warm' : ''}" data-stat="pending"><b data-count="${s.pending}">${s.pending}</b><span>审批</span></span>
      <span class="rt-stat ${s.err ? 'bad' : ''}" data-stat="err"><b data-count="${s.err}">${s.err}</b><span>失败</span></span>`;
  }
  function rtCaption(feed) {
    const r = feed[0];
    if (!r) return '等待第一条请求。入口会在首次使用时出现，所有交互都经过本机策略。';
    const s = rtSrc(r.source);
    const host = rtName(r.host || '本机');
    if (r.status === 'running') return `${s.label} 的请求正在送往 ${host}…`;
    if (r.kind === 'approval') return `${s.label} 在 ${host} 前停下，等待你批准。`;
    return `最近一条：${s.label} → ${host} · ${rtStatusOf(r)}。`;
  }
  // Narration queue: events are told one at a time in the caption, each
  // given a minimum dwell, instead of overwriting each other mid-sentence.
  // When the queue drains, the caption returns to the resting summary.
  function rtNarrate(text) {
    if (!text || S.page !== 'routing') return;
    if (!S.rt.narr) S.rt.narr = { q: [], timer: 0, active: false };
    const n = S.rt.narr;
    if (n.q[n.q.length - 1] === text) return;
    n.q.push(text);
    if (n.q.length > 4) n.q.splice(0, n.q.length - 4);
    if (!n.active) rtNarrateNext();
  }
  function rtNarrateNext() {
    const n = S.rt.narr;
    const cap = $('#rtCap');
    if (!n || !cap) { if (n) n.active = false; return; }
    const text = n.q.shift();
    if (!text) {
      n.active = false;
      const rest = rtCaption(rtVisible(rtFeed()));
      if (cap.textContent !== rest) cap.textContent = rest;
      return;
    }
    n.active = true;
    cap.textContent = text;
    cap.classList.remove('cap-in');
    void cap.offsetWidth;
    cap.classList.add('cap-in');
    clearTimeout(n.timer);
    n.timer = setTimeout(rtNarrateNext, Math.max(2200, Math.min(4200, text.length * 110)));
  }
  function rtSourceCounts(feed) {
    const c = {};
    for (const r of feed) c[r.source] = (c[r.source] || 0) + 1;
    return c;
  }
  // The entrance nodes follow the selected day: a client shows up once it has
  // carried a request in the window the reader is looking at, and not before.
  function rtWindowFeed(feed) {
    return S.rt.day ? feed.filter((r) => rtDay(r.at) === S.rt.day) : feed;
  }
  function rtSrcsList(feed) {
    const counts = rtSourceCounts(feed);
    // Only entrances that have actually carried a request earn a node. A new
    // client appears as soon as its first request arrives, and never before.
    const ids = ['web', 'cli', 'mcp'].filter((id) => (counts[id] || 0) > 0);
    if (!ids.length) {
      return [`<div class="rt-src-idle" data-key="src:idle"><span class="rt-ic" aria-hidden="true">◌</span><b>等待请求</b><small>网页、CLI 或 MCP 用过之后，入口会实时出现在这里。</small></div>`];
    }
    return ids.map((id) => {
      const s = rtSrc(id);
      const n = counts[id] || 0;
      const last = feed.find((r) => r.source === id);
      return `<div class="rt-node rt-src ${S.rt.source === id ? 'on' : ''} ${n ? 'live' : ''}" data-key="src:${id}" data-src="${id}" data-act="rt-source" style="--agent:${s.color}">
        <span class="rt-ic">${s.glyph}</span>
        <b>${s.label}</b>
        <small><span class="m">${n} 请求</span><span class="ef">${last ? ago(last.at) : '—'}</span></small>
      </div>`;
    });
  }
  function rtSrcsHTML(feed) { return rtSrcsList(feed).join(''); }
  function rtAcctsList(feed, hosts) {
    if (!hosts.length) return ['<li class="rt-idle" data-key="host:idle">没有符合条件的服务器</li>'];
    const today = S.rt.day || rtToday();
    const counts = hosts.map((h) => feed.filter((r) => r.host === h.name && rtDay(r.at) === today).length);
    const max = Math.max(1, ...counts);
    return hosts.map((h, i) => {
      const x = S.hostLive[h.name] || {};
      const st = liveState(x);
      const last = feed.find((r) => r.host === h.name);
      const word = st === 'run' ? '执行中' : st === 'terminal' ? '终端' : st === 'approval' ? '待审批'
        : st === 'probe' ? '已采集' : isOnline(h) ? '在线' : '离线';
      return `<li class="rt-acct ${st} ${isOnline(h) ? 'up' : ''}" data-key="host:${h.id}" data-host="${h.id}" data-act="rt-pick-host" tabindex="0" style="--agent:${rtHostColor(h.id)}">
        <span class="dot"></span>
        <b><span class="who">${esc(rtName(h.name))}</span><code class="mdl">${esc(rtAddr(h))}</code></b>
        <em>${word}</em>
        <span class="bar"><i style="width:${Math.round((counts[i] / max) * 100)}%"></i></span>
        <span class="pick">${last ? esc(trunc(last.command, 60)) : esc(h.group || '还没有交互')}</span>
      </li>`;
    });
  }
  function rtAcctsHTML(feed, hosts) { return rtAcctsList(feed, hosts).join(''); }
  function rtReqRow(r) {
    const s = rtSrc(r.source), tone = rtTone(r);
    return `<button class="rt-req ${tone} ${S.rt.sel === r.id ? 'on' : ''}" data-key="req:${esc(r.id)}" data-act="rt-select" data-id="${esc(r.id)}" data-src="${r.source}" data-host="${esc(r.hostId || rtHostByName(r.host)?.id || '')}">
      <span class="at">${clock(r.at)}</span>
      <span class="asked"><i class="ag" style="--agent:${s.color}"></i><span class="ri">${s.glyph}</span><span class="m">${s.label}</span></span>
      <span class="to"><i></i><span class="said">${esc(rtName(r.host || '本机'))} · <span class="mono">${esc(trunc(r.command, 76))}</span></span></span>
      <span class="meta"><span class="pill ${tone}">${rtStatusOf(r)}</span>${r.durationMs ? `<span class="num">${dur(r.durationMs)}</span>` : ''}</span>
    </button>`;
  }
  function rtReqsList(feed) {
    if (!feed.length) return [`<div class="rt-log-empty" data-key="req:empty">这一天还没有请求。换一个日期，或在上方入口里执行一条命令。</div>`];
    return feed.slice(0, 80).map(rtReqRow);
  }
  function rtReqsHTML(feed) { return rtReqsList(feed).join(''); }
  function rtDaysList(feed) {
    const keys = [...new Set(feed.map((r) => rtDay(r.at)).filter(Boolean))].slice(0, 7);
    return [`<button class="rt-day ${!S.rt.day ? 'on' : ''}" data-key="day:all" data-act="rt-day" data-day="">全部 <b>${feed.length}</b></button>`]
      .concat(keys.map((k) => `<button class="rt-day ${S.rt.day === k ? 'on' : ''}" data-key="day:${k}" data-act="rt-day" data-day="${k}">${rtDayLabel(k)} <b>${feed.filter((r) => rtDay(r.at) === k).length}</b></button>`));
  }
  function rtDaysHTML(feed) { return rtDaysList(feed).join(''); }
  function rtLogHTML(r) {
    if (!r) return `<div class="rt-log-empty">在下方选择一条请求，查看它如何经过本机策略、脱敏与 SSH。</div>`;
    const s = rtSrc(r.source), tone = rtTone(r);
    const run = r.run || S.rt.detail[r.id] || null;
    const host = rtHostByName(r.host);
    const steps = [['入口', `${s.label} · ${clock(r.at)}`, 'ok']];
    if (r.kind === 'run') {
      const riskWord = r.risk === 'destructive' ? '破坏性' : r.risk === 'caution' ? '需确认' : '只读';
      steps.push(['风险分类', riskWord, r.risk === 'destructive' || r.risk === 'caution' ? 'warn' : 'ok']);
      if (r.approvalId || r.status === 'pending') steps.push(['审批闸门', r.status === 'pending' ? '等待批准' : '已批准', r.status === 'pending' ? 'wait' : 'ok']);
      if (r.redacted) steps.push(['脱敏', `${r.redacted} 处已替换`, 'ok']);
      steps.push(['SSH 执行', host ? `${rtName(host.name)} · ${rtAddr(host)}` : rtName(r.host), r.status === 'running' ? 'wait' : tone]);
      steps.push(['完成', `${rtStatusOf(r)}${r.durationMs ? ' · ' + dur(r.durationMs) : ''}`, r.status === 'running' ? 'wait' : tone]);
    } else if (r.kind === 'approval') {
      steps.push(['审批闸门', '等待批准', 'wait']);
      steps.push(['SSH 执行', rtName(r.host), 'muted']);
    } else if (r.kind === 'terminal') {
      steps.push(['终端会话', r.command === '关闭终端' ? '双向 PTY 已断开' : '双向 PTY 已连接', r.command === '关闭终端' ? 'muted' : 'ok']);
    } else {
      steps.push(['事件', r.command, 'ok']);
    }
    const stepHTML = steps.map(([t, sub, cls]) => `<li class="${cls}"><i class="rt-sdot"></i><div><div class="rt-st">${esc(t)}</div><div class="rt-ss">${esc(sub)}</div></div></li>`).join('');
    const stream = S.evRuns.get(r.id)?.stream || '';
    const out = run ? [run.stdout, run.stderr].filter(Boolean).join('\n') : stream;
    const body = out ? esc(out) : (r.status === 'running' ? '命令仍在执行，输出会实时出现在这里。' : '输出尚未读取。');
    const pend = rtPendingApproval(r);
    if (r.kind === 'run' && r.status !== 'running' && !run && !S.rt.detail[r.id] && !S.rt.loading[r.id]) queueMicrotask(() => loadRunDetail(r.id));
    return `<div class="rt-log-head">
      <span class="rt-lh-src" style="--agent:${s.color}"><i></i>${s.label}</span>
      <code class="rt-lh-cmd">${esc(r.command)}</code>
      <span class="rt-lh-host">${esc(rtName(r.host || '本机'))}</span>
      <span class="spacer"></span>
      <span class="pill ${tone}">${rtStatusOf(r)}</span>
      <span class="note">${r.durationMs ? dur(r.durationMs) : clock(r.at)}</span>
      <button class="text" data-act="rt-bodies">${S.rt.bodies ? '收起' : '请求 / 响应'}</button>
      ${pend ? `<button class="text" data-act="approval-deny" data-id="${esc(pend.id)}">拒绝</button><button class="text primary" data-act="approval-ok" data-id="${esc(pend.id)}">接受</button>` : ''}
      ${r.kind === 'run' ? `<button class="text" data-act="open-run" data-id="${esc(r.id)}">历史详情</button>` : ''}
    </div>
    <ol class="rt-steps">${stepHTML}</ol>
    <div class="rt-bodies" ${S.rt.bodies ? '' : 'hidden'}>
      <div class="rt-body"><div class="rt-bhead"><span>请求</span><button class="text" data-act="copy" data-copy="${esc(r.command)}">复制</button></div><pre>${esc(r.command)}</pre></div>
      <div class="rt-body"><div class="rt-bhead"><span>响应</span>${r.exitCode ? `<span class="note">退出码 ${r.exitCode}</span>` : ''}</div><pre>${body}</pre></div>
    </div>`;
  }
  async function loadRunDetail(id) {
    if (S.rt.detail[id] || S.rt.loading[id]) return;
    S.rt.loading[id] = true;
    try { S.rt.detail[id] = await api('/runs/' + encodeURIComponent(id)); }
    catch (_) { S.rt.detail[id] = { error: true }; }
    S.rt.loading[id] = false;
    if (S.page === 'routing' && S.rt.sel === id) renderRoutingLog();
  }
  function renderRoutingLog() {
    const box = $('#rtLog');
    if (!box) return;
    const feed = rtFeed();
    const req = feed.find((r) => r.id === S.rt.sel) || rtVisible(feed)[0];
    if (req && !S.rt.sel) S.rt.sel = req.id;
    const html = rtLogHTML(req);
    if (box._html !== html) { box._html = html; box.innerHTML = html; }
  }
  function applyRoutingSelection() {
    const req = rtFeed().find((r) => r.id === S.rt.sel);
    const host = req ? (req.hostId || rtHostByName(req.host)?.id || '') : '';
    $$('.rt-req').forEach((b) => b.classList.toggle('on', b.dataset.id === req?.id));
    $$('.rt-src').forEach((n) => n.classList.toggle('on', n.dataset.src === req?.source));
    $$('.rt-acct').forEach((li) => li.classList.toggle('on', li.dataset.host === host));
    for (const p of $$('#rtWires path')) {
      const mine = !!req && (p.dataset.src === req.source || p.dataset.host === host);
      p.classList.toggle('lit', mine);
      p.classList.toggle('live', !!req && req.status === 'running' && mine);
    }
  }
  // Cross-element linked highlight: hovering or focusing a source, host or
  // request lights its wires and counterparts and dims the rest, so the
  // eye can follow one route across the whole stage.
  function rtHighlight(sel) {
    const stage = $('#rtStage');
    if (!stage) return;
    if (!sel) {
      stage.classList.remove('linking');
      $$('.rt-src, .rt-acct, .rt-req').forEach((el) => el.classList.remove('linked', 'dimmed'));
      $$('#rtWires path').forEach((p) => p.classList.remove('linked'));
      applyRoutingSelection();
      return;
    }
    stage.classList.add('linking');
    $$('.rt-src').forEach((n) => {
      const on = sel.src && n.dataset.src === sel.src;
      n.classList.toggle('linked', !!on);
      n.classList.toggle('dimmed', !on);
    });
    $$('.rt-acct').forEach((li) => {
      const on = sel.host && li.dataset.host === sel.host;
      li.classList.toggle('linked', !!on);
      li.classList.toggle('dimmed', !on);
    });
    $$('.rt-req').forEach((b) => {
      const on = sel.reqId ? b.dataset.id === sel.reqId
        : (sel.src && b.dataset.src === sel.src) || (sel.host && b.dataset.host === sel.host);
      b.classList.toggle('linked', !!on);
      b.classList.toggle('dimmed', !on);
    });
    $$('#rtWires path').forEach((p) => {
      const on = (sel.src && p.dataset.src === sel.src) || (sel.host && p.dataset.host === sel.host);
      p.classList.toggle('linked', !!on);
    });
  }
  function rtHighlightFrom(el) {
    if (!el || S.page !== 'routing') return;
    if (el.classList.contains('rt-src')) rtHighlight({ src: el.dataset.src });
    else if (el.classList.contains('rt-acct')) rtHighlight({ host: el.dataset.host });
    else if (el.classList.contains('rt-req')) rtHighlight({ reqId: el.dataset.id, src: el.dataset.src, host: el.dataset.host });
  }
  function selectRouting(id) {
    S.rt.sel = id;
    S.rt.pin = true;
    const req = rtFeed().find((r) => r.id === id);
    if (req && req.kind === 'run' && req.status !== 'running') loadRunDetail(id);
    renderRoutingLog();
    applyRoutingSelection();
  }
  function rtRefresh(spawn) {
    if (S.page !== 'routing') return;
    const feed = rtFeed();
    const srcFeed = rtWindowFeed(feed);
    if (S.rt.source && !((rtSourceCounts(srcFeed)[S.rt.source] || 0) > 0)) S.rt.source = '';
    const vis = rtVisible(feed);
    const hosts = rtHosts();
    if (!S.rt.sel && vis[0]) S.rt.sel = vis[0].id;
    // Keyed patches: nodes keep their identity across SSE events, so hover,
    // focus, scroll position and in-flight transitions are not reset.
    patchKeyed($('#rtSrcs'), rtSrcsList(srcFeed));
    patchKeyed($('#rtAccts'), rtAcctsList(vis, hosts));
    const stats = $('#rtStats');
    if (stats) {
      const st = rtStats(vis);
      if (!stats.querySelector('[data-stat]')) stats.innerHTML = rtStatsHTML(st);
      for (const k of ['n', 'pending', 'err']) {
        const wrap = stats.querySelector(`[data-stat="${k}"]`);
        if (!wrap) continue;
        wrap.classList.toggle('warm', k === 'pending' && st.pending > 0);
        wrap.classList.toggle('bad', k === 'err' && st.err > 0);
        countUp(wrap.querySelector('b'), st[k]);
      }
    }
    const cap = $('#rtCap');
    if (cap && !S.rt.narr?.active && cap.textContent !== rtCaption(vis)) cap.textContent = rtCaption(vis);
    const reqs = $('#rtReqs');
    if (reqs) {
      const top = reqs.scrollTop;
      patchKeyed(reqs, rtReqsList(vis));
      reqs.scrollTop = top;
    }
    patchKeyed($('#rtDays'), rtDaysList(feed));
    const chip = $('#rtHubChip');
    if (chip) chip.textContent = S.live.series.some((x) => x.e) ? '路由中' : '在线';
    renderRoutingLog();
    mountRouting(spawn);
  }
  function rtLive(kind, data) {
    if (!S.rt.live) S.rt.live = [];
    let entry = null;
    if (kind === 'run_start' && data.id) {
      entry = rtRunReq(data);
      entry.status = 'running';
      S.rt.live.unshift(entry);
    } else if (kind === 'run_end' && data.id) {
      entry = rtRunReq(data);
      const i = S.rt.live.findIndex((x) => x.id === entry.id);
      if (i >= 0) {
        entry.at = S.rt.live[i].at || entry.at;
        if (!entry.command) entry.command = S.rt.live[i].command;
        S.rt.live[i] = entry;
      } else S.rt.live.unshift(entry);
    } else if (kind === 'terminal' || kind === 'approval' || kind === 'host_probe') {
      entry = {
        id: 'ev' + Math.random().toString(36).slice(2), at: new Date().toISOString(),
        source: kind === 'approval' ? (data.actor === 'cli' ? 'cli' : data.actor === 'mcp' ? 'mcp' : 'web') : 'web',
        host: data.hostName || data.host || '',
        hostId: data.hostId || '',
        command: kind === 'terminal' ? (data.state === 'open' ? '打开终端' : '关闭终端')
          : kind === 'approval' ? (data.command || '等待审批') : '采集服务器信息',
        status: kind === 'approval' ? 'pending' : (kind === 'terminal' && data.state === 'closed' ? 'info' : 'success'),
        kind, ev: data, risk: data.risk || '', durationMs: 0,
        approvalId: kind === 'approval' ? (data.id || data.approvalId || '') : '',
      };
      S.rt.live.unshift(entry);
    }
    if (entry) {
      if (kind === 'approval') rtNarrate(`${rtSrc(entry.source).label} 在 ${rtName(entry.host || '本机')} 前停下，等待你批准。`);
      else if (kind === 'run_start') rtNarrate(`${rtSrc(entry.source).label} 的请求正在送往 ${rtName(entry.host || '本机')}…`);
      else if (kind === 'run_end') rtNarrate(entry.status === 'success'
        ? `${rtName(entry.host || '本机')} 执行完成，${dur(entry.durationMs)}。`
        : `${rtName(entry.host || '本机')} 执行${rtStatusOf(entry)}，已飞回。`);
    }
    if (S.rt.live.length > 160) S.rt.live.length = 160;
    if (entry) {
      if (!S.rt.pin && S.page === 'routing') S.rt.sel = entry.id;
      if (S.rt.day && !rtVisible(rtFeed()).some((r) => rtDay(r.at) === S.rt.day)) S.rt.day = '';
      rtRefresh(entry);
    }
  }

  // ---------- the stage: wires, flights and geometry ----------
  function rtWire(x1, y1, x2, y2) {
    const dx = Math.max(24, Math.abs(x2 - x1) * 0.5);
    return `M${x1},${y1} C${x1 + dx},${y1} ${x2 - dx},${y2} ${x2},${y2}`;
  }
  // Packets are a state machine bound to the real request lifecycle, not a
  // timed decoration: fly to the hub, hold there (amber) while approval is
  // pending, hold at the host with a ticking elapsed label while the command
  // runs, then fly back when it actually ends. Failure returns red.
  function rtPackets() {
    if (!S.rt.packets) S.rt.packets = new Map();
    return S.rt.packets;
  }
  function rtPacketEl(req) {
    const g = document.createElementNS(RT_NS, 'g');
    g.setAttribute('class', 'rt-flier');
    g.style.setProperty('--agent', rtSrc(req.source).color);
    const halo = document.createElementNS(RT_NS, 'circle');
    halo.setAttribute('class', 'pkt-halo');
    halo.setAttribute('r', '7');
    const pkt = document.createElementNS(RT_NS, 'circle');
    pkt.setAttribute('class', 'pkt');
    pkt.setAttribute('r', '3.2');
    const chev = document.createElementNS(RT_NS, 'path');
    chev.setAttribute('class', 'rt-chev');
    chev.setAttribute('d', 'M0 0 7 4.5 0 9 2.1 4.5Z');
    chev.setAttribute('transform', 'translate(4.5,-8) scale(.62)');
    const label = document.createElementNS(RT_NS, 'text');
    label.setAttribute('class', 'pkt-time');
    label.setAttribute('x', '9');
    label.setAttribute('y', '-6');
    g.append(halo, pkt, chev, label);
    return { g, label };
  }
  function rtPlace(pkt, path, atEnd) {
    if (!path) return;
    const len = path.getTotalLength();
    const pt = path.getPointAtLength(atEnd ? len : 0);
    pkt.el.setAttribute('transform', `translate(${pt.x},${pt.y})`);
  }
  function rtFlyAlong(path, pkt, reverse, dur = 620) {
    return new Promise((resolve) => {
      if (!path || reducedMotion()) { rtPlace(pkt, path, !reverse); resolve(); return; }
      const len = path.getTotalLength();
      const t0 = performance.now();
      const step = (t) => {
        if (!pkt.alive) { resolve(); return; }
        const p = Math.min(1, (t - t0) / dur);
        const e = 1 - Math.pow(1 - p, 3);
        const pt = path.getPointAtLength((reverse ? 1 - e : e) * len);
        pkt.el.setAttribute('transform', `translate(${pt.x},${pt.y})`);
        if (p < 1) requestAnimationFrame(step);
        else resolve();
      };
      requestAnimationFrame(step);
    });
  }
  // One shared ticker for held packets: elapsed labels and the hold pulse.
  function rtPacketTicker() {
    if (S.rt.pktRaf) return;
    const tick = () => {
      S.rt.pktRaf = 0;
      let holding = false;
      for (const pkt of rtPackets().values()) {
        if (!pkt.phase.startsWith('hold')) continue;
        holding = true;
        const sec = Math.max(0, Math.floor((Date.now() - pkt.since) / 1000));
        const txt = pkt.phase === 'hold-hub' ? `等待审批 ${sec}s` : `${sec}s`;
        if (pkt.label.textContent !== txt) pkt.label.textContent = txt;
      }
      if (holding && !document.hidden) S.rt.pktRaf = requestAnimationFrame(tick);
      else if (holding) S.rt.pktRaf = setTimeout(tick, 1000);
    };
    S.rt.pktRaf = requestAnimationFrame(tick);
  }
  function rtHold(pkt, phase, path) {
    pkt.phase = phase;
    pkt.since = Date.now();
    pkt.el.classList.add('hold');
    pkt.el.classList.toggle('waiting', phase === 'hold-hub');
    rtPlace(pkt, path, true);
    rtPacketTicker();
  }
  function rtDropPacket(pkt) {
    pkt.alive = false;
    pkt.el.remove();
    for (const [k, v] of rtPackets()) if (v === pkt) rtPackets().delete(k);
  }
  async function rtSpawn(req) {
    if (!req || S.page !== 'routing') return;
    const sky = $('#rtSky');
    if (!sky) return;
    const packets = rtPackets();
    // Adopt a packet held at the hub for this approval: the run that follows
    // is the same request continuing, not a second flight.
    if (req.status === 'running') {
      for (const pkt of packets.values()) {
        if (pkt.phase === 'hold-hub' && (pkt.approvalId && pkt.approvalId === req.approvalId
          || (pkt.req.host === req.host && pkt.req.command === req.command))) {
          packets.delete(pkt.req.id);
          pkt.req = req;
          packets.set(req.id, pkt);
          pkt.el.classList.remove('waiting');
          await rtFlyAlong((S.rt.paths || {})['h:' + (req.hostId || rtHostByName(req.host)?.id || '')], pkt, false);
          if (pkt.alive) rtHold(pkt, 'hold-host', (S.rt.paths || {})['h:' + (req.hostId || rtHostByName(req.host)?.id || '')]);
          return;
        }
      }
    }
    if (packets.has(req.id)) return;
    if (req.approvalId && [...packets.values()].some((p) => p.approvalId === req.approvalId)) return;
    const paths = S.rt.paths || {};
    const hostId = req.hostId || rtHostByName(req.host)?.id || '';
    const sp = paths['s:' + req.source];
    const hp = paths['h:' + hostId];
    const { g, label } = rtPacketEl(req);
    sky.appendChild(g);
    const pkt = { el: g, label, req, approvalId: req.approvalId || '', phase: 'fly', since: Date.now(), alive: true };
    packets.set(req.id, pkt);
    const pending = req.kind === 'approval' || req.status === 'pending';
    await rtFlyAlong(sp, pkt, false);
    if (!pkt.alive) return;
    if (pending) { rtHold(pkt, 'hold-hub', sp); return; }
    await rtFlyAlong(hp, pkt, false);
    if (!pkt.alive) return;
    if (req.status === 'running') { rtHold(pkt, 'hold-host', hp); return; }
    // One-shot events (terminal, probe, replay): arrive, linger a beat, fade.
    pkt.phase = 'done';
    setTimeout(() => { g.classList.add('fade'); setTimeout(() => rtDropPacket(pkt), 350); }, 420);
  }
  async function rtPacketFinish(req) {
    const packets = rtPackets();
    let pkt = packets.get(req.id);
    if (!pkt) {
      for (const p of packets.values()) if (p.approvalId && p.approvalId === req.approvalId) pkt = p;
    }
    const paths = S.rt.paths || {};
    const hostId = req.hostId || rtHostByName(req.host)?.id || '';
    const sp = paths['s:' + req.source];
    const hp = paths['h:' + hostId];
    const err = ['failed', 'timeout', 'denied', 'error'].includes(req.status);
    if (!pkt) {
      // Page opened after the command started: still show the return leg.
      const sky = $('#rtSky');
      if (!sky) return;
      const { g, label } = rtPacketEl(req);
      g.classList.add('back');
      if (err) g.classList.add('err');
      sky.appendChild(g);
      pkt = { el: g, label, req, approvalId: '', phase: 'back', since: Date.now(), alive: true };
      packets.set(req.id, pkt);
      rtPlace(pkt, hp, true);
    }
    pkt.phase = 'back';
    pkt.label.textContent = '';
    pkt.el.classList.remove('hold', 'waiting');
    pkt.el.classList.add('back');
    if (err) pkt.el.classList.add('err', 'shake');
    await rtFlyAlong(hp, pkt, true, 560);
    await rtFlyAlong(sp, pkt, true, 560);
    rtDropPacket(pkt);
  }
  function rtApprovalDecided(d) {
    if (S.page !== 'routing') return;
    for (const pkt of rtPackets().values()) {
      if (pkt.phase !== 'hold-hub') continue;
      if (d.id && pkt.approvalId && pkt.approvalId !== d.id) continue;
      if (d.status === 'denied') {
        rtPacketFinish({ ...pkt.req, status: 'denied' });
      }
      // Approved: stay held at the hub until the run_start adopts the packet.
      return;
    }
  }
  function mountRouting(spawn) {
    const stage = $('#rtStage');
    const wires = $('#rtWires');
    const sky = $('#rtSky');
    if (!stage || !wires || !sky) return;
    // Redraw wires when the stage itself resizes (window, sidebar, fonts),
    // not only when data changes.
    if (S.rt.roStage !== stage) {
      S.rt.ro?.disconnect();
      S.rt.roStage = stage;
      let queued = false;
      S.rt.ro = new ResizeObserver(() => {
        if (queued) return;
        queued = true;
        requestAnimationFrame(() => { queued = false; if (S.page === 'routing') mountRouting(); });
      });
      S.rt.ro.observe(stage);
    }
    const sr = stage.getBoundingClientRect();
    const hub = $('#rtHub');
    const hr = hub?.getBoundingClientRect();
    const hubL = { x: hr ? hr.left - sr.left : 0, y: hr ? hr.top - sr.top + hr.height / 2 : 0 };
    const hubR = { x: hr ? hr.right - sr.left : 0, y: hubL.y };
    // Wires are persistent too: reuse each path by key, update only its d.
    if (!S.rt.wireEls || S.rt.wireSvg !== wires) { S.rt.wireEls = new Map(); S.rt.wireSvg = wires; }
    const seen = new Set();
    const upsert = (key, d, dataset, color) => {
      seen.add(key);
      let p = S.rt.wireEls.get(key);
      if (!p) {
        p = document.createElementNS(RT_NS, 'path');
        Object.assign(p.dataset, dataset);
        p.style.setProperty('--agent', color);
        wires.appendChild(p);
        S.rt.wireEls.set(key, p);
      }
      if (p.getAttribute('d') !== d) p.setAttribute('d', d);
      S.rt.paths[key] = p;
    };
    S.rt.paths = {};
    for (const n of stage.querySelectorAll('.rt-src[data-src]')) {
      const r = n.getBoundingClientRect();
      upsert('s:' + n.dataset.src,
        rtWire(r.right - sr.left, r.top - sr.top + r.height / 2, hubL.x, hubL.y),
        { src: n.dataset.src }, rtSrc(n.dataset.src).color);
    }
    for (const li of stage.querySelectorAll('.rt-acct[data-host]')) {
      const r = li.getBoundingClientRect();
      upsert('h:' + li.dataset.host,
        rtWire(hubR.x, hubR.y, r.left - sr.left, r.top - sr.top + r.height / 2),
        { host: li.dataset.host }, rtHostColor(li.dataset.host));
    }
    for (const [key, p] of S.rt.wireEls) {
      if (!seen.has(key)) { p.remove(); S.rt.wireEls.delete(key); }
    }
    applyRoutingSelection();
    if (spawn) {
      if (spawn.status === 'running' || spawn.kind === 'approval' || spawn.status === 'pending') rtSpawn(spawn);
      else if (spawn.kind === 'run' && !S.rt.replaying) rtPacketFinish(spawn);
      else rtSpawn(spawn);
    } else {
      // Sync packets with reality on (re)draw: anything running or waiting
      // gets a held packet; finished ones are left alone.
      const live = rtVisible(rtFeed()).filter((r) => r.status === 'running'
        || ((r.kind === 'approval' || r.status === 'pending') && rtPendingApproval(r))).slice(0, 6);
      live.forEach((r, i) => setTimeout(() => rtSpawn(r), i * 110));
    }
  }

  // ---------- replay ----------
  // Scrubbable replay: a range slider seeks to any request, play/pause and
  // prev/next step through, and the dwell between events is mapped from
  // the real timestamp gap (log-compressed, with the skipped span named)
  // instead of a fixed metronome.
  function rpGapLabel(ms) {
    const sec = Math.round(ms / 1000);
    if (sec < 90) return `+${sec} 秒`;
    if (sec < 5400) return `+${Math.round(sec / 60)} 分钟`;
    if (sec < 172800) return `+${(sec / 3600).toFixed(1)} 小时`;
    return `+${Math.round(sec / 86400)} 天`;
  }
  function routingReplayHTML() {
    const rp = S.rt.replay;
    if (!rp) return '';
    const cur = rp.list[Math.min(rp.i, rp.list.length - 1)];
    return `<div class="rt-replay" id="rtReplay">
      <div class="rp-top"><span class="rp-tag ${rp.playing ? '' : 'paused'}">回放</span><b class="rp-clock">${clock(cur?.at)}</b><small class="rp-day">${rp.day ? rtDayLabel(rp.day) : '全部'}</small><span class="rp-skip" id="rpSkip"></span><span class="rp-pos" id="rpPos">${Math.min(rp.i + 1, rp.list.length)} / ${rp.list.length}</span><span class="spacer"></span>
      <button class="text" data-act="rt-replay-prev" data-tip="上一条">‹</button>
      <button class="text" data-act="rt-replay-toggle">${rp.playing ? '暂停' : '播放'}</button>
      <button class="text" data-act="rt-replay-next" data-tip="下一条">›</button>
      <button class="text" data-act="rt-replay-speed">${rp.speed}×</button>
      <button class="text" data-act="rt-replay-stop">停止</button></div>
      <input class="rp-scrub" id="rpScrub" type="range" min="0" max="${rp.list.length - 1}" step="1" value="${rp.i}" aria-label="回放进度">
    </div>`;
  }
  function paintReplay() {
    const rp = S.rt.replay;
    if (!rp) return;
    const cur = rp.list[Math.min(rp.i, rp.list.length - 1)];
    const clockEl = $('.rp-clock');
    if (clockEl) clockEl.textContent = clock(cur?.at);
    const pos = $('#rpPos');
    if (pos) pos.textContent = `${Math.min(rp.i + 1, rp.list.length)} / ${rp.list.length}`;
    const scrub = $('#rpScrub');
    if (scrub && document.activeElement !== scrub) scrub.value = String(rp.i);
    const toggle = $('[data-act="rt-replay-toggle"]');
    if (toggle) toggle.textContent = rp.playing ? '暂停' : '播放';
    $('.rp-tag')?.classList.toggle('paused', !rp.playing);
    const skip = $('#rpSkip');
    if (skip) {
      const prev = rp.list[rp.i - 1];
      const gap = prev && cur ? new Date(cur.at) - new Date(prev.at) : 0;
      skip.textContent = gap > 60000 ? rpGapLabel(gap) : '';
    }
  }
  function rpShow(i) {
    const rp = S.rt.replay;
    if (!rp) return;
    rp.i = Math.max(0, Math.min(rp.list.length - 1, i));
    const r = rp.list[rp.i];
    if (r) {
      S.rt.sel = r.id;
      rtRefresh(r);
      rtNarrate(`${clock(r.at)} · ${rtSrc(r.source).label} → ${rtName(r.host || '本机')} · ${rtStatusOf(r)}`);
    }
    paintReplay();
  }
  function rpSchedule() {
    const rp = S.rt.replay;
    if (!rp || !rp.playing) return;
    clearTimeout(rp.timer);
    if (rp.i >= rp.list.length - 1) {
      rp.timer = setTimeout(() => stopReplay(true), 1200 / rp.speed);
      return;
    }
    const cur = rp.list[rp.i];
    const next = rp.list[rp.i + 1];
    const gapSec = Math.max(0, (new Date(next.at) - new Date(cur.at)) / 1000);
    const dwell = Math.max(380, Math.min(2400, 420 + Math.log10(1 + gapSec) * 520)) / rp.speed;
    rp.timer = setTimeout(() => { rpShow(rp.i + 1); rpSchedule(); }, dwell);
  }
  function startReplay() {
    stopReplay(false);
    if (S.rt.day && !rtVisible(rtFeed()).some((r) => rtDay(r.at) === S.rt.day)) S.rt.day = '';
    const list = rtVisible(rtFeed()).slice().reverse();
    if (!list.length) { toast('没有可回放的请求', '', 'warn'); return; }
    S.rt.replay = { list, i: 0, speed: S.rt.replaySpeed || 1, day: S.rt.day, timer: 0, playing: true };
    S.rt.replaying = true;
    const slot = $('#rtReplaySlot');
    if (slot) slot.innerHTML = routingReplayHTML();
    rpShow(0);
    rpSchedule();
    requestAnimationFrame(() => $('#rtReplay')?.scrollIntoView({ block: 'center', behavior: 'smooth' }));
  }
  function stopReplay(keep) {
    const rp = S.rt.replay;
    if (rp?.timer) clearTimeout(rp.timer);
    S.rt.replay = null;
    S.rt.replaying = false;
    if (!keep) S.rt.sel = '';
    const slot = $('#rtReplaySlot');
    if (slot) slot.innerHTML = '';
    if (S.page === 'routing') applyRoutingSelection();
  }

  function rtGroups() {
    const hosts = S.state?.hosts || [];
    const map = new Map();
    for (const h of hosts) {
      const g = rtGroupOf(h);
      const x = map.get(g) || { name: g, hosts: [], online: 0, running: 0, pending: 0, tags: new Set() };
      x.hosts.push(h);
      if (isOnline(h)) x.online++;
      const st = liveState(S.hostLive[h.name]);
      if (st === 'run') x.running++;
      if (st === 'approval') x.pending++;
      for (const t of h.tags || []) x.tags.add(t);
      map.set(g, x);
    }
    return [...map.values()].sort((a, b) => b.hosts.length - a.hosts.length);
  }
  function viewGroups() {
    const groups = rtGroups();
    const hosts = S.state?.hosts || [];
    const online = hosts.filter(isOnline).length;
    const active = hosts.filter((h) => liveState(S.hostLive[h.name]) !== 'idle').length;
    const feed = rtFeed();
    return `<div class="page-enter rt-gpage">
      <div class="toolbar">
        <button class="text" data-act="nav-routing">← 返回路由</button>
        <span class="spacer"></span>
        <span class="note">${groups.length} 个分组 · ${hosts.length} 台服务器</span>
        <button class="text" data-act="rt-gshare">复制摘要</button>
        <button class="text" data-act="nav-hosts">管理服务器</button>
      </div>
      <div class="rt-gstats">
        <div class="rt-gstat"><span class="label">分组</span><b>${groups.length}</b><small>来自服务器的分组字段</small></div>
        <div class="rt-gstat"><span class="label">服务器</span><b>${hosts.length}</b><small>${online} 台在线</small></div>
        <div class="rt-gstat"><span class="label">活跃</span><b>${active}</b><small>执行、终端或待审批</small></div>
        <div class="rt-gstat"><span class="label">请求</span><b>${feed.length}</b><small>当前会话记录</small></div>
      </div>
      <div class="list">
        ${groups.length ? groups.map((g) => `<div class="row click rt-group-row" data-act="rt-group" data-group="${esc(g.name)}">
          <span class="ic">${ic('server', 18)}</span>
          <div class="who">
            <div class="name">${esc(g.name)} ${S.rt.group === g.name ? '<span class="pm-chip up">正在过滤</span>' : ''}</div>
            <div class="sub">${g.hosts.length} 台 · ${g.online} 在线${g.running ? ' · ' + g.running + ' 执行中' : ''}${g.pending ? ' · ' + g.pending + ' 待审批' : ''}</div>
            ${g.tags.size ? `<div class="chips">${[...g.tags].slice(0, 6).map((t) => `<span class="pm-chip">${esc(t)}</span>`).join('')}</div>` : ''}
          </div>
          <span class="spacer"></span>
          <button class="text" data-act="rt-gcheck" data-group="${esc(g.name)}">自检</button>
          <button class="text primary" data-act="rt-group" data-group="${esc(g.name)}">只看这一组</button>
        </div>`).join('') : emptyState('▤', '还没有分组', '在服务器编辑里填写“分组”，这里会自动汇总。', '<button class="text primary" data-act="nav-hosts">去服务器页</button>')}
      </div>
      <div class="note">分组来自服务器的“分组”字段；点进一组后，路由舞台、请求与统计都会只看该组。</div>
    </div>`;
  }

  function viewRouting() {
    const feed = rtFeed();
    const srcFeed = rtWindowFeed(feed);
    // A filter can only point at an entrance that still has traffic. When the
    // last CLI request rolls out of the window, its chip goes with it.
    if (S.rt.source && !((rtSourceCounts(srcFeed)[S.rt.source] || 0) > 0)) S.rt.source = '';
    const vis = rtVisible(feed);
    const hosts = rtHosts();
    if (!S.rt.sel && vis[0]) S.rt.sel = vis[0].id;
    const depth = RT_DEPTH[S.rt.depth] || RT_DEPTH.all;
    const groupChip = S.rt.group ? `<button class="rt-chip on" data-act="rt-group-clear">分组：${esc(S.rt.group)} ×</button>` : '';
    const srcChip = S.rt.source ? `<button class="rt-chip on" data-act="rt-source" data-src="${S.rt.source}">入口：${rtSrc(S.rt.source).label} ×</button>` : '';
    const today = S.rt.day || rtToday();
    return `<div class="page-enter rt-page">
      <div class="toolbar rt-toolbar">
        <span class="label">路由</span>
        <span class="rt-livedot ${S.live.events ? 'on' : ''}" aria-hidden="true"></span>
        <span class="note">实时，随 assh 的每次决策</span>
        <span class="spacer"></span>
        ${groupChip}${srcChip}
        <button class="text" data-act="rt-hide" aria-pressed="${S.rt.hide ? 'true' : 'false'}">${S.rt.hide ? '显示名称' : '隐藏主机名'}</button>
        <button class="text" data-act="nav-groups">路由分组 ›</button>
        <button class="text" data-act="nav-settings">设置 ›</button>
      </div>

      <section class="rt" id="rtStageWrap">
        <div class="rt-top">
          <div class="rt-toprow">
            <div class="rt-what">现在：<b>${S.rt.group ? esc(S.rt.group) : S.rt.source ? rtSrc(S.rt.source).label + ' 入口' : '全部入口与服务器'}</b>${S.rt.group ? ' · ' + hosts.length + ' 台服务器' : ''}</div>
            <button class="text rt-depth" data-act="rt-depth" data-tip="改变舞台上显示的服务器">${depth} <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="m5 6 3-3 3 3M5 10l3 3 3-3"/></svg></button>
          </div>
          <p class="rt-mode">来自网页、CLI 与 MCP 的请求共用同一套本机策略；使用过的入口才会出现在左侧。AI 对话与网页终端归到发起它的客户端。</p>
        </div>
        <div id="rtReplaySlot">${routingReplayHTML()}</div>
        <div class="rt-stage" id="rtStage">
          <svg class="rt-wires" id="rtWires" aria-hidden="true"></svg>
          <div class="rt-srcs" id="rtSrcs">${rtSrcsHTML(srcFeed)}</div>
          <div class="rt-node rt-hub" id="rtHub">
            <svg class="rt-mark" viewBox="0 0 24 24" aria-hidden="true"><rect class="mark-frame" x="2.7" y="2.7" width="18.6" height="18.6" rx="5.2" fill="none" stroke="currentColor" stroke-width="1.7"/><path class="mark-chev" d="M6.9 8 11 12l-4.1 4" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round"/><path class="mark-cursor" d="M13.4 16h4.1" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round"/></svg>
            <b>assh</b><small>本机策略</small><i id="rtHubChip">${S.live.series.some((x) => x.e) ? '路由中' : '在线'}</i>
          </div>
          <ol class="rt-accts" id="rtAccts">${rtAcctsHTML(vis, hosts)}</ol>
          <svg class="rt-sky" id="rtSky" aria-hidden="true"></svg>
        </div>
        <div class="rt-foot">
          <p class="rt-cap" id="rtCap">${esc(rtCaption(vis))}</p>
          <div class="rt-stats" id="rtStats">${rtStatsHTML(rtStats(vis))}</div>
        </div>
      </section>

      <div class="rt-log" id="rtLog">${rtLogHTML(vis.find((r) => r.id === S.rt.sel) || vis[0])}</div>

      <div class="row-head rt-req-head">
        <span class="label">请求</span><span class="note">${vis.length} 条 · 点击查看路由轨迹</span>
        <span class="spacer"></span>
        <button class="text" data-act="rt-replay">${S.rt.replay ? '回放中…' : '回放'}</button>
        <button class="text" data-act="rt-refresh">刷新</button>
      </div>
      <div class="rt-days" id="rtDays">${rtDaysHTML(feed)}</div>
      <div class="list rt-reqs" id="rtReqs">${rtReqsHTML(vis)}</div>

      <div class="section">
        <div class="row-head"><span class="label">服务器</span><span class="spacer"></span><span class="note">${hosts.length} 台 · ${rtDayLabel(today)}的命令与状态</span><button class="text" data-act="nav-hosts">管理 ›</button></div>
        <div class="list">
          ${hosts.length ? hosts.map((h) => {
            const x = S.hostLive[h.name] || {};
            const st = liveState(x);
            const n = vis.filter((r) => r.host === h.name && rtDay(r.at) === today).length;
            const fails = vis.filter((r) => r.host === h.name && ['failed', 'timeout', 'denied'].includes(r.status)).length;
            return `<div class="row click" data-act="host-detail" data-id="${h.id}">
              <span class="ic">${ic('server', 18)}</span>
              <div class="who">
                <div class="name">${esc(rtName(h.name))} ${rtStateBadge(st, isOnline(h))}</div>
                <div class="sub mono">${esc(rtAddr(h))}${h.group ? ' · ' + esc(h.group) : ''}${h.lastLatencyMs ? ' · ' + h.lastLatencyMs + 'ms' : ''}</div>
              </div>
              <span class="note">${n} 条命令${fails ? ' · ' + fails + ' 失败' : ''}</span>
              <span class="note">${h.lastSeen ? ago(h.lastSeen) : '从未连接'}</span>
            </div>`;
          }).join('') : emptyState('▤', '没有符合条件的服务器', '换一个分组或深度，或先添加服务器。', '<button class="text primary" data-act="host-add">添加服务器</button>')}
        </div>
      </div>
    </div>`;
  }
  function rtStateBadge(st, online) {
    if (st === 'run') return '<span class="status-line online"><span class="dot pulse"></span>执行中</span>';
    if (st === 'terminal') return '<span class="status-line online"><span class="dot pulse"></span>终端</span>';
    if (st === 'approval') return '<span class="status-line" style="color:var(--amber)"><span class="dot"></span>待审批</span>';
    if (st === 'probe') return '<span class="status-line" style="color:var(--cyan)"><span class="dot"></span>已采集</span>';
    if (!online) return '<span class="status-line offline"><span class="dot"></span>离线</span>';
    return '<span class="status-line online"><span class="dot"></span>在线</span>';
  }

  // ---------------------------------------------------------------- settings
  async function loadSettings() {
    try { S.settings = await api('/settings'); } catch (_) { S.settings = null; }
  }
  const SET_TABS = [['general', '通用'], ['models', '模型'], ['privacy', '隐私'], ['data', '数据'], ['about', '关于']];
  function setSeg(act, cur, opts) {
    return `<div class="set-seg">${opts.map(([v, label]) => `<button type="button" class="${cur === v ? 'on' : ''}" data-act="${act}" data-v="${v}">${label}</button>`).join('')}</div>`;
  }
  function setSwitch(act, on, title = '') {
    return `<label class="switch" ${title ? `data-tip="${esc(title)}"` : ''}><input type="checkbox" data-act="${act}" ${on ? 'checked' : ''}><i></i></label>`;
  }
  function aiModelOptions(cur) {
    const list = (S.aiModels || []).slice();
    if (cur && !list.some((m) => m.id === cur)) list.unshift({ id: cur, name: cur });
    if (!list.length) return '<option value="">先获取模型…</option>';
    return '<option value="">选择模型…</option>' + list.map((m) => `<option value="${esc(m.id)}" ${m.id === cur ? 'selected' : ''}>${esc(m.name && m.name !== m.id ? m.name + ' · ' + m.id : m.id)}</option>`).join('');
  }
  function settingsGeneral() {
    const st = S.settings || {};
    const theme = window.asshTheme?.get() || 'system';
    const size = window.asshSize?.get() || 'default';
    const motion = !!window.asshMotion?.get();
    const mode = approvalMode();
    const pending = (S.approvals || []).length;
    return `<div class="list prefs">
      <div class="row pref"><div class="who"><div class="name">外观</div><div class="sub">浅色、深色，或跟随系统</div></div>${setSeg('theme-set', theme, [['light', '浅色'], ['dark', '深色'], ['system', '跟随系统']])}</div>
      <div class="row pref"><div class="who"><div class="name">文本大小</div><div class="sub">影响整个工作台的阅读密度</div></div>${setSeg('size-set', size, [['small', '小'], ['default', '默认'], ['large', '大']])}</div>
      <div class="row pref"><div class="who"><div class="name">减少动效</div><div class="sub">关闭鸟、路由飞行与页面过渡</div></div>${setSwitch('pref-motion', motion)}</div>
      <div class="row pref"><div class="who"><div class="name">语言</div><div class="sub">界面文字</div></div><span class="pm-chip">简体中文</span></div>
      <div class="row pref"><div class="who"><div class="name">路由页隐藏主机名</div><div class="sub">共享屏幕时用编号代替名称与地址</div></div>${setSwitch('pref-hide', S.rt.hide)}</div>
    </div>
    <div class="row-head"><span class="label">安全与审批</span><span class="spacer"></span><span class="note">所有入口共用同一套策略</span></div>
    <form class="list" data-form="security">
      <div class="setting-row"><div class="sr-main"><div class="sr-title">全局只读模式</div><div class="sr-desc">所有人（包括 AI）只能执行只读诊断命令，写操作一律拒绝。</div></div><label class="switch"><input type="checkbox" name="readOnlyAll" ${st.readOnlyAll ? 'checked' : ''}><i></i></label></div>
      <div class="setting-row"><div class="sr-main"><div class="sr-title">写操作审批</div><div class="sr-desc">逐次确认：破坏性命令停在队列里等你；自动接受：直接执行并记录审计。</div></div>${setSeg('approval-set', mode, [['ask', '逐次确认'], ['auto', '自动接受']])}</div>
      <div class="setting-row"><div class="sr-main"><div class="sr-title">审批队列</div><div class="sr-desc">${pending ? pending + ' 个请求等待你处理。' : '当前没有等待确认的请求。'}</div></div><button type="button" class="text primary" data-act="open-approvals">${pending ? '去处理 ›' : '查看 ›'}</button></div>
      <div class="setting-row"><div class="sr-main"><div class="sr-title">访问令牌</div><div class="sr-desc">${st.authRequired ? 'API 与网页需要本地 256 位令牌。' : '<span style="color:var(--red)">令牌已关闭，仅建议在本机回环地址使用。</span>'}</div></div><span class="pm-chip ${st.authRequired ? 'up' : 'bad'}">${st.authRequired ? '已启用' : '已关闭'}</span></div>
      <div class="row"><span class="spacer"></span><button type="submit" class="text primary">保存安全设置</button></div>
    </form>`;
  }
  function settingsModels() {
    const ai = S.state?.ai || {};
    const st = S.settings || {};
    const model = ai.model || '';
    return `<form class="list" data-form="ai">
      <div class="row-head"><span class="label">AI 提供商</span><span class="spacer"></span>${S.state?.aiConfigured ? '<span class="status-line online"><span class="dot"></span>已配置</span>' : '<span class="pm-chip bad">未配置</span>'}<span class="note">OpenAI 兼容或 Anthropic Messages</span></div>
      <div class="set-form">
        <div class="grid2">
          <div class="field"><label>协议</label><select class="select" name="protocol">
            <option value="openai" ${ai.protocol !== 'anthropic' ? 'selected' : ''}>OpenAI 兼容</option>
            <option value="anthropic" ${ai.protocol === 'anthropic' ? 'selected' : ''}>Anthropic Messages</option>
          </select></div>
          <div class="field"><label>接口地址</label><input class="input" name="baseUrl" value="${esc(ai.baseUrl || '')}" placeholder="https://api.openai.com/v1"><div class="hint">留空使用官方地址；可填自建网关或中转站</div></div>
        </div>
        <div class="field"><label>API Key ${ai.apiKeySet ? '（已保存）' : ''}</label><input class="input" type="password" name="apiKey" autocomplete="new-password" placeholder="${ai.apiKeySet ? '已保存 ' + esc(ai.apiKeyHint || '') + '，留空不变' : 'sk-…'}"><div class="hint">密钥加密保存在本机，接口只返回掩码提示。</div></div>
        <div class="field"><label>模型</label>
          <div class="model-pick">
            <select class="select" name="model">${aiModelOptions(model)}</select>
            <button type="button" class="text action" data-act="ai-fetch">获取模型</button>
          </div>
          <div class="hint">填好地址与 Key 后点“获取模型”，assh 会读取提供商的 /models 列表，再从下拉里选择。 <button type="button" class="text" data-act="ai-manual">手动填写</button></div>
        </div>
        <div class="grid2">
          <div class="field"><label>温度</label><input class="input" name="temperature" type="number" min="0" max="2" step="0.05" value="${ai.temperature ?? 0.2}"></div>
          <div class="field"><label>最大输出 tokens</label><input class="input" name="maxTokens" type="number" min="256" max="32768" step="128" value="${ai.maxTokens ?? 4096}"></div>
        </div>
        <div class="field"><label>附加系统提示词</label><textarea class="textarea" name="systemPrompt" rows="3" placeholder="例如：所有生产环境变更前先检查备份。">${esc(ai.systemPrompt || '')}</textarea></div>
        <div class="row"><span class="note" id="aiTestNote">${S.aiTest ? esc(S.aiTest) : '保存后会自动发送 hello 测试协议是否互通。'}</span><span class="spacer"></span><button type="button" class="text action" data-act="ai-test">测试连接</button><button type="submit" class="text primary">保存模型设置</button></div>
      </div>
    </form>
    <div class="list">
      <div class="row"><span class="ic">${ic('ai', 18)}</span><div class="who"><div class="name">当前模型</div><div class="sub mono">${esc(model || '尚未选择')}</div></div><span class="pm-chip ${S.state?.aiConfigured ? 'up' : 'bad'}">${S.state?.aiConfigured ? '就绪' : '未配置'}</span></div>
      <div class="row"><span class="ic">${ic('shield', 18)}</span><div class="who"><div class="name">请求前脱敏</div><div class="sub">AI 请求始终强制脱敏密钥与凭据，个人数据按隐私设置处理。</div></div><span class="pm-chip up">始终开启</span></div>
      <div class="row"><span class="ic">${ic('chart', 18)}</span><div class="who"><div class="name">累计 tokens</div><div class="sub">本机记录，不发送到别处</div></div><span class="note">${S.state?.stats?.aiTokens ?? 0}</span></div>
    </div>`;
  }
  function settingsPrivacy() {
    const data = S.masking;
    if (!data) return '<div class="list"><div class="skeleton" style="height:120px;margin:14px"></div></div>';
    const o = data.options || {};
    const words = (o.words || []).join('\n');
    const allow = (o.allow || []).join('\n');
    const rules = (o.rules || []).map((r) => `${r.kind}=${r.regex}`).join('\n');
    return `<form class="list" data-form="masking">
      <div class="row"><div class="who"><div class="name">脱敏</div><div class="sub">保存后立即对 AI 请求生效</div></div><label class="switch"><input type="checkbox" name="enabled" ${o.enabled !== false ? 'checked' : ''}><i></i></label></div>
      <div class="setting-row"><div class="sr-main"><div class="sr-title">密钥与令牌</div><div class="sr-desc">私钥、JWT、云厂商密钥、GitHub / OpenAI / Anthropic 令牌、password= / api_key: 赋值</div></div><label class="switch"><input type="checkbox" name="secrets" ${o.secrets !== false ? 'checked' : ''}><i></i></label></div>
      <div class="setting-row"><div class="sr-main"><div class="sr-title">个人数据</div><div class="sr-desc">邮箱、手机号、身份证号、银行卡、UUID</div></div><label class="switch"><input type="checkbox" name="personal" ${o.personal !== false ? 'checked' : ''}><i></i></label></div>
      <div class="setting-row"><div class="sr-main"><div class="sr-title">内网 IP</div><div class="sr-desc">把 IPv4 地址也视作敏感信息</div></div><label class="switch"><input type="checkbox" name="hostnames" ${o.hostnames ? 'checked' : ''}><i></i></label></div>
      <div class="set-form">
        <div class="grid2">
          <div class="field"><label>自定义敏感词（每行一个）</label><textarea class="textarea" name="words" placeholder="项目代号&#10;客户名称">${esc(words)}</textarea></div>
          <div class="field"><label>白名单（不脱敏）</label><textarea class="textarea" name="allow" placeholder="admin@example.com">${esc(allow)}</textarea></div>
        </div>
        <div class="field"><label>自定义规则（每行 <span class="code-inline">KIND=正则</span>）</label><textarea class="textarea" name="rules" placeholder="TENANT=acme-[0-9]{6}">${esc(rules)}</textarea><div class="hint">规则区分大小写；KIND 会成为占位符前缀。</div></div>
        <div class="row wrap" style="gap:18px">
          <label class="check"><input type="checkbox" name="wordsAnyCase" ${o.wordsAnyCase !== false ? 'checked' : ''}>敏感词忽略大小写</label>
          <label class="check"><input type="checkbox" name="wordsWhole" ${o.wordsWhole ? 'checked' : ''}>仅匹配完整单词</label>
        </div>
        <div class="row"><span class="note">占位符是确定性的：同一个值永远是同一个占位符。</span><span class="spacer"></span><button type="submit" class="text primary">保存脱敏设置</button></div>
      </div>
    </form>
    <div class="set-grid">
      <div class="section">
        <div class="row-head"><span class="label">试一试</span><span class="spacer"></span><span class="note">不会保存或上传这段文本</span></div>
        <div class="list"><div class="set-form">
          <textarea class="textarea" id="maskPreviewIn" rows="5">服务器密码是 password=Hunter2!，邮箱 alice@example.com，令牌 sk-proj-AbCdEfGhIjKlMnOpQrStUv。</textarea>
          <div class="mask-preview" id="maskPreviewOut">点击“预览”查看脱敏结果。</div>
          <div class="note" id="maskPreviewHits"></div>
          <div class="row"><span class="spacer"></span><button type="button" class="text action" data-act="mask-preview">预览</button></div>
        </div></div>
      </div>
      <div class="section">
        <div class="row-head"><span class="label">记录</span></div>
        <div class="list">
          <div class="row click" data-act="mask-settings-link"><span class="ic">${ic('shield', 18)}</span><div class="who"><div class="name">脱敏记录</div><div class="sub">每条请求命中的规则与模型实际收到的文本</div></div><span class="note">打开脱敏页 →</span></div>
          <div class="row"><span class="ic">${ic('lock', 18)}</span><div class="who"><div class="name">本地映射</div><div class="sub">占位符与原值的对应关系用本机密钥加密保存</div></div><span class="note">${data.masked || 0} 条</span></div>
        </div>
      </div>
    </div>`;
  }
  function settingsData() {
    const st = S.settings || {};
    return `<div class="list prefs">
      <div class="row pref"><div class="who"><div class="name">版本</div><div class="sub">assh${S.update?.available ? ' · 有新版本 v' + esc(S.update.latest.version) : ''}</div></div><span class="note">v${esc(st.version || S.state?.server?.version || '')}</span><button type="button" class="text action" data-act="update-check">${S.update?.available ? '立即更新' : '检查更新'}</button></div>
      <div class="row pref"><div class="who"><div class="name">数据目录</div><div class="sub mono">${esc(st.dataDir || '~/.assh')}</div></div></div>
      <div class="row pref"><div class="who"><div class="name">脱敏映射</div><div class="sub">只保存在这台机器上</div></div><span class="note">${st.maskedCount ?? 0} 条</span></div>
      <div class="row pref"><div class="who"><div class="name">服务器</div></div><span class="note">${S.state?.stats?.hosts ?? 0} 台</span></div>
      <div class="row pref"><div class="who"><div class="name">启动于</div></div><span class="note">${S.state?.server?.started ? new Date(S.state.server.started).toLocaleString('zh-CN') : '—'}</span></div>
      <div class="row pref"><div class="who"><div class="name">导出数据</div><div class="sub">不含密码、私钥与 API Key</div></div><a class="text action" href="/api/export" download>导出</a></div>
    </div>
    <div class="section">
      <div class="row-head"><span class="label">给 AI Agent 的接口</span><span class="spacer"></span><span class="note">CLI 与 MCP 共用同一套策略</span></div>
      <div class="list">
        <div class="row"><span class="ic">${ic('terminal', 18)}</span><div class="who"><div class="name">MCP（stdio）</div><div class="sub">list_hosts / probe_host / run_command / read_file / list_dir / service_action / get_history</div></div><button class="text" data-act="copy" data-copy="assh mcp">复制</button></div>
        <div class="set-form"><pre class="mask-preview" style="min-height:0;margin:0">{
  "mcpServers": {
    "assh": { "command": "assh", "args": ["mcp"] }
  }
}</pre></div>
        <div class="row"><span class="ic">${ic('ai', 18)}</span><div class="who"><div class="name">CLI 对话</div><div class="sub">assh chat "检查所有服务器的磁盘并给出清理建议"</div></div><button class="text" data-act="copy" data-copy="assh chat &quot;检查所有服务器的磁盘并给出清理建议&quot;">复制</button></div>
      </div>
    </div>`;
  }
  function settingsAbout() {
    return `<div class="list prefs">
      <div class="row pref"><div class="who"><div class="name">assh</div><div class="sub">本地优先的 AI 原生 SSH 运维台。凭据只留在本机，浏览器与 AI 都拿不到明文；所有命令都先经过风险分类与脱敏。</div></div></div>
      <div class="row pref"><div class="who"><div class="name">界面与动效</div><div class="sub">品牌标记、路由舞台与卡片动效均为 assh 自绘；动作只在真正发生事情时出现。</div></div></div>
      <div class="row pref"><div class="who"><div class="name">快捷键</div><div class="sub">命令面板 ⌘K · 发送 ⌘↵ · 关闭弹层 Esc</div></div><span class="kbd">⌘K</span></div>
      <div class="row pref"><div class="who"><div class="name">许可</div><div class="sub">MIT · 详见仓库里的 LICENSE 与 ATTRIBUTION</div></div></div>
    </div>`;
  }
  function viewSettings() {
    if (!S.settings) return '<div class="page-enter"><div class="list"><div class="skeleton" style="height:120px;margin:14px"></div></div></div>';
    const tab = SET_TABS.some(([id]) => id === S.setTab) ? S.setTab : 'general';
    const pages = { general: settingsGeneral, models: settingsModels, privacy: settingsPrivacy, data: settingsData, about: settingsAbout };
    return `<div class="page-enter set-view">
      <div class="row-head set-head">
        <div class="warm-tabs set-tabs" role="tablist" aria-label="设置">
          ${SET_TABS.map(([id, label]) => `<button type="button" role="tab" class="${tab === id ? 'on' : ''}" aria-selected="${tab === id}" data-act="set-tab" data-v="${id}">${label}</button>`).join('')}
        </div>
        <input class="sess-filter set-q" id="setQ" type="search" spellcheck="false" autocomplete="off" placeholder="查找设置" aria-label="查找设置">
      </div>
      <section class="set-page" data-setpage="${tab}">${pages[tab]()}</section>
    </div>`;
  }


  // ---------------------------------------------------------------- approvals
  async function openApprovals() {
    // The queue is authoritative on the server: refresh before painting so a
    // dropped SSE frame never leaves the reader staring at an empty inbox.
    // Only the newest refresh may paint; a slow older response is discarded.
    const seq = (S.approvalSeq = (S.approvalSeq || 0) + 1);
    try {
      const list = await api('/approvals?status=pending');
      if (seq !== S.approvalSeq) return;
      S.approvals = Array.isArray(list) ? list : [];
      updateApprovalBadge();
    } catch (_) {}
    const apps = S.approvals || [];
    const mode = approvalMode();
    const m = openModal(`
      <div class="modal-head"><div><h2>审批队列</h2><div class="sub">${apps.length ? apps.length + ' 个写操作等待你确认' : '目前没有等待确认的请求'}</div></div><span class="spacer"></span><button class="icon-btn tiny" data-close aria-label="关闭">✕</button></div>
      <div class="modal-body">
        <div class="approval-mode">
          <div class="who"><div class="name">后续写请求</div><div class="sub">逐次确认会停在这里；自动接受会直接执行，并留下审计记录。</div></div>
          ${setSeg('approval-set', mode, [['ask', '逐次确认'], ['auto', '自动接受']])}
        </div>
        ${apps.length
          ? `<div class="list">${apps.map(approveRow).join('')}</div>`
          : `<div class="approval-empty">队列为空。破坏性命令会先停在这里，等你接受或拒绝。</div>`}
      </div>
      <div class="modal-foot"><span class="note">全局只读模式仍然优先；自动接受不会绕过它。</span><span class="spacer"></span>${apps.length ? '<button class="btn" data-act="approval-all">全部接受</button>' : ''}<button class="btn ghost" data-close>关闭</button></div>`);
    m.classList.add('approval-inbox');
  }
  // Accept every request currently in the queue and switch the standing mode
  // to auto. This is the "accept all" the interface promises: no hidden
  // batches, just the rows the reader can see.
  async function approveAllPending() {
    const apps = [...(S.approvals || [])];
    if (!apps.length) { toast('队列为空', '没有等待确认的请求。', 'ok'); return; }
    let done = 0, failed = 0, autoOn = false;
    for (const a of apps) {
      try {
        await api(`/approvals/${a.id}/approve`, { method: 'POST', body: {} });
        done++;
        S.approvals = S.approvals.filter((x) => x.id !== a.id);
      } catch (_) { failed++; }
    }
    try {
      await api('/settings', { method: 'PUT', body: { approvalMode: 'auto' } });
      if (S.state) S.state.approvalMode = 'auto';
      if (S.settings) S.settings.approvalMode = 'auto';
      autoOn = true;
    } catch (_) {}
    updateApprovalBadge();
    closeModal();
    toast(`已接受 ${done} 个请求${failed ? '，' + failed + ' 个失败' : ''}`,
      autoOn ? '自动接受已开启，后续写操作会直接执行并写入审计日志。' : '自动接受未能开启，后续请求仍会进入队列。',
      failed || !autoOn ? 'err' : 'warn');
    await refreshState(true);
    if (S.page === 'overview' || S.page === 'hosts' || S.page === 'settings' || S.page === 'routing') render();
    if (S.page === 'chat') renderChatMessages();
  }
  async function setApprovalMode(mode) {
    const next = mode === 'auto' ? 'auto' : 'ask';
    try {
      await api('/settings', { method: 'PUT', body: { approvalMode: next } });
      if (S.state) S.state.approvalMode = next;
      if (S.settings) S.settings.approvalMode = next;
      toast(next === 'auto' ? '已开启自动接受' : '已改为逐次确认',
        next === 'auto' ? '后续写操作会直接执行，并写入审计日志。' : '写操作会停在审批队列里。',
        next === 'auto' ? 'warn' : 'ok');
      updateApprovalBadge();
      if ($('#modalRoot .modal.approval-inbox')) openApprovals();
      if (S.page === 'settings') render();
    } catch (e) { toast('保存失败', e.message, 'err'); }
  }
  function openApprovalModal(a) {
    openModal(`
      <div class="modal-head"><div><h2>需要你的批准</h2><div class="sub">${esc(a.hostName || '')} · ${esc(a.actor || 'human')}</div></div><span class="spacer"></span>${riskBadge(a.risk)}<button class="icon-btn tiny" data-close aria-label="关闭">✕</button></div>
      <div class="modal-body">
        <div class="callout ${a.risk === 'destructive' ? 'danger' : 'warn'}"><b>${esc(a.reason || '该命令可能修改服务器状态')}</b><br>AI 或浏览器发起的写操作会停在这里，直到你明确接受。</div>
        <div style="margin-top:12px" class="field"><label>将要执行的命令</label><pre class="out-block" style="max-height:200px">${esc(a.command)}</pre></div>
        <label class="approval-auto"><input type="checkbox" id="approvalAuto"><span>同时自动接受后续请求</span><small>之后不再逐个确认，仍会写入审计日志。</small></label>
      </div>
      <div class="modal-foot"><button class="btn ghost" data-close>稍后处理</button><span class="spacer"></span><button class="btn" data-act="approval-deny" data-id="${a.id}">拒绝</button><button class="btn primary" data-act="approval-ok" data-id="${a.id}">接受本次</button></div>`);
  }
  async function decideApproval(id, ok, auto = false) {
    const inbox = !!$('#modalRoot .modal.approval-inbox');
    try {
      const res = await api(`/approvals/${id}/${ok ? 'approve' : 'deny'}`, { method: 'POST', body: {} });
      if (ok && auto) {
        try {
          await api('/settings', { method: 'PUT', body: { approvalMode: 'auto' } });
          if (S.state) S.state.approvalMode = 'auto';
          if (S.settings) S.settings.approvalMode = 'auto';
        } catch (_) {}
      }
      toast(ok ? (auto ? '已接受，并开启自动模式' : '已接受') : '已拒绝', auto ? '后续写操作会直接执行' : '', ok ? (auto ? 'warn' : 'ok') : 'warn');
      S.approvals = S.approvals.filter((a) => a.id !== id);
      updateApprovalBadge();
      if (S.chat.pendingApproval?.id === id) S.chat.pendingApproval = null;
      if (inbox && S.approvals.length) openApprovals(); else closeModal();
      if (S.page === 'chat') renderChatMessages();
      if (ok && res && res.runId) {
        S.quick = { hostId: S.quick.hostId, output: '', runId: res.runId, status: '' };
      }
      await refreshState(true);
      if (S.page === 'overview' || S.page === 'hosts' || S.page === 'settings' || S.page === 'routing') render();
      if (S.drawer) loadDrawer();
    } catch (e) { toast('审批失败', e.message, 'err'); }
  }

  // ---------------------------------------------------------------- palette
  function paletteItems() {
    const items = Object.entries(PAGES).map(([k, v]) => ({ icon: '→', label: v.title, desc: '页面', run: () => navigate(k) }));
    const pending = (S.approvals || []).length;
    items.unshift({ icon: '!', label: `审批队列${pending ? ' · ' + pending : ''}`, desc: pending ? '等待你确认' : approvalMode() === 'auto' ? '自动接受已开启' : '当前为空', run: () => openApprovals() });
    (S.state?.hosts || []).forEach((h) => items.push({ icon: '▤', label: h.name, desc: `${h.username}@${h.addr}`, run: () => openDrawer(h.id) }));
    items.push({ icon: '＋', label: '添加服务器', desc: '动作', run: () => openHostForm() });
    items.push({ icon: '✳', label: '新的 AI 对话', desc: '动作', run: () => newChatSession() });
    items.push({ icon: '▶', label: '打开终端', desc: '动作', run: () => navigate('terminal') });
    return items;
  }
  function openPalette() {
    S.palette.open = true;
    S.palette.idx = 0;
    $('#palette').hidden = false;
    const input = $('#paletteInput');
    input.value = '';
    renderPalette('');
    setTimeout(() => input.focus(), 20);
  }
  function closePalette() {
    S.palette.open = false;
    $('#palette').hidden = true;
    if ($('#paletteInput')) $('#paletteInput').value = '';
  }
  function renderPalette(q) {
    const all = paletteItems();
    const f = q.trim().toLowerCase();
    S.palette.items = all.filter((it) => !f || (it.label + ' ' + it.desc).toLowerCase().includes(f)).slice(0, 30);
    S.palette.idx = clamp(S.palette.idx, 0, Math.max(0, S.palette.items.length - 1));
    const list = $('#paletteList');
    if (!list) return;
    list.innerHTML = S.palette.items.length ? S.palette.items.map((it, i) => `<div class="palette-item ${i === S.palette.idx ? 'on' : ''}" data-act="palette-item" data-idx="${i}">
      <span class="pi">${esc(it.icon)}</span><span>${esc(it.label)}</span><span class="pd">${esc(it.desc)}</span>
    </div>`).join('') : `<div class="palette-empty">没有匹配项</div>`;
  }
  function runPaletteItem(i) {
    const it = S.palette.items[i];
    if (!it) return;
    closePalette();
    setTimeout(() => { try { it.run(); } catch (e) { toast('操作失败', e.message, 'err'); } }, 10);
  }

  // ---------------------------------------------------------------- forms
  async function handleHostSubmit(form) {
    const id = form.dataset.id;
    const fd = new FormData(form);
    const body = {
      name: String(fd.get('name') || '').trim(),
      addr: String(fd.get('addr') || '').trim(),
      port: Number(fd.get('port') || 22),
      username: String(fd.get('username') || '').trim(),
      authType: String(fd.get('authType') || 'password'),
      keyPath: String(fd.get('keyPath') || '').trim(),
      jump: String(fd.get('jump') || '').trim(),
      group: String(fd.get('group') || '').trim(),
      tags: splitWords(fd.get('tags')),
      note: String(fd.get('note') || ''),
      readOnly: fd.get('readOnly') != null,
      forgetKey: fd.get('forgetKey') != null,
    };
    const pw = String(fd.get('password') || '');
    const kp = String(fd.get('keyPass') || '');
    if (pw) body.password = pw;
    if (kp) body.keyPass = kp;
    if (!id && body.authType === 'password' && !pw) { toast('需要密码', '密码认证必须填写密码', 'warn'); return; }
    const checkNow = fd.get('checkNow') != null;
    try {
      const saved = id ? await api('/hosts/' + id, { method: 'PUT', body }) : await api('/hosts', { method: 'POST', body });
      closeModal();
      toast(id ? '已保存' : '服务器已添加', saved.name, 'ok');
      await refreshState(true);
      if (checkNow) {
        try {
          const r = await api(`/hosts/${saved.id}/check`, { method: 'POST', body: {} });
          if (r.ok) toast('连接成功', `${r.latencyMs}ms · ${trunc(r.fingerprint || '', 44)}`, 'ok');
          else toast('连接失败', r.error, 'err');
        } catch (e) { toast('连接失败', e.message, 'err'); }
      }
      await refreshState(true);
      if (['overview', 'hosts', 'insights'].includes(S.page)) render();
      if (S.drawer?.hostId === saved.id) openDrawer(saved.id, S.drawer.tab);
    } catch (e) { toast('保存失败', e.message, 'err'); }
  }

  async function saveAISettings(form) {
    const fd = new FormData(form);
    const body = {
      protocol: String(fd.get('protocol') || 'openai'),
      baseUrl: String(fd.get('baseUrl') || '').trim(),
      model: String(fd.get('model') || '').trim(),
      temperature: Number(fd.get('temperature') || 0.2),
      maxTokens: Number(fd.get('maxTokens') || 4096),
      systemPrompt: String(fd.get('systemPrompt') || ''),
      autoSafe: true,
    };
    const key = String(fd.get('apiKey') || '').trim();
    if (key) body.apiKey = key;
    try {
      await api('/ai/settings', { method: 'PUT', body });
      toast('已保存 AI 设置', body.model || '', 'ok');
      await refreshState(true);
      render();
      testAIConnection(body);
    } catch (e) { toast('保存失败', e.message, 'err'); }
  }
  async function testAIConnection(body) {
    // Manual test reads the live form so unsaved edits are what gets
    // tested, and never re-renders (which would wipe those edits).
    if (!body) {
      const form = $('form[data-form="ai"]');
      if (form) {
        const fd = new FormData(form);
        body = {
          protocol: String(fd.get('protocol') || 'openai'),
          baseUrl: String(fd.get('baseUrl') || '').trim(),
          model: String(fd.get('model') || '').trim(),
        };
        const key = String(fd.get('apiKey') || '').trim();
        if (key) body.apiKey = key;
      }
    }
    const note = $('#aiTestNote');
    if (note) note.textContent = '正在发送 hello 测试…';
    try {
      const res = await api('/ai/test', { method: 'POST', body: body || {} });
      S.aiTest = `✓ 互通：${res.protocol} · ${res.model} · ${res.latencyMs}ms · 回复「${res.reply}」`;
      toast('AI 测试通过', `${res.model} 回复：${res.reply}`, 'ok');
    } catch (e) {
      S.aiTest = '✗ 测试失败：' + e.message;
      toast('AI 测试失败', e.message, 'err');
    }
    const n2 = $('#aiTestNote');
    if (n2) n2.textContent = S.aiTest;
  }

  async function saveSecurity(form) {
    const fd = new FormData(form);
    try {
      await api('/settings', { method: 'PUT', body: { readOnlyAll: fd.get('readOnlyAll') != null } });
      toast('安全设置已保存', '', 'ok');
      await refreshState(true);
      render();
    } catch (e) { toast('保存失败', e.message, 'err'); }
  }

  async function saveMasking(form) {
    const fd = new FormData(form);
    const rules = String(fd.get('rules') || '').split('\n').map((line) => {
      const i = line.indexOf('=');
      if (i <= 0) return null;
      return { kind: line.slice(0, i).trim(), regex: line.slice(i + 1).trim() };
    }).filter((r) => r && r.kind && r.regex);
    const body = {
      enabled: fd.get('enabled') != null,
      secrets: fd.get('secrets') != null,
      personal: fd.get('personal') != null,
      hostnames: fd.get('hostnames') != null,
      words: splitWords(fd.get('words')),
      allow: splitWords(fd.get('allow')),
      wordsAnyCase: fd.get('wordsAnyCase') != null,
      wordsWhole: fd.get('wordsWhole') != null,
      rules,
    };
    try {
      await api('/masking', { method: 'PUT', body });
      S.masking = await api('/masking');
      S.maskLog = S.masking.recent || S.maskLog;
      toast('脱敏设置已保存', '', 'ok');
      render();
    } catch (e) { toast('保存失败', e.message, 'err'); }
  }

  async function previewMasking() {
    const text = $('#maskPreviewIn')?.value || '';
    try {
      const r = await api('/masking/preview', { method: 'POST', body: { text } });
      const out = $('#maskPreviewOut');
      if (out) out.innerHTML = esc(r.text || '').replace(/\{\{[^}\n]+\}\}/g, (m) => `<mark>${m}</mark>`);
      const hits = $('#maskPreviewHits');
      if (hits) hits.textContent = r.count ? `已脱敏 ${r.count} 处：` + (r.hits || []).map((h) => `${h.kind}×${h.count}`).join('，') : '没有发现敏感内容（占位符本身不会被再次处理）';
    } catch (e) { toast('预览失败', e.message, 'err'); }
  }

  // ---------------------------------------------------------------- actions
  const ACTIONS = {
    nav: (el) => navigate(el.dataset.page, el.dataset.arg || ''),
    'nav-hosts': () => navigate('hosts'),
    'nav-settings': () => navigate('settings'),
    'nav-history': () => navigate('history'),
    refresh: async () => { await refreshState(false); render(); },
    'routing-refresh': async () => { await refreshState(false); render(); },
    'rt-refresh': async () => { await refreshState(false); rtRefresh(); },
    'nav-routing': () => navigate('routing'),
    'nav-groups': () => navigate('groups'),
    'set-tab': (el) => {
      S.setTab = el.dataset.v || 'general';
      try { localStorage.setItem('assh.setTab', S.setTab); } catch (_) {}
      render();
    },
    'theme-set': (el) => { window.asshTheme?.set(el.dataset.v || 'system'); syncThemeButton(); render(); },
    'size-set': (el) => { window.asshSize?.set(el.dataset.v || 'default'); render(); },
    'pref-motion': (el) => { window.asshMotion?.set(!!el.checked); },
    'pref-hide': (el) => { S.rt.hide = !!el.checked; render(); },
    'ai-fetch': async (el) => {
      const form = el.closest('form');
      if (!form) return;
      const fd = new FormData(form);
      const body = {
        protocol: String(fd.get('protocol') || 'openai'),
        baseUrl: String(fd.get('baseUrl') || '').trim(),
        apiKey: String(fd.get('apiKey') || '').trim(),
      };
      const old = el.textContent;
      el.textContent = '获取中…';
      el.classList.add('refreshing');
      try {
        const r = await api('/ai/models', { method: 'POST', body });
        S.aiModels = r.models || [];
        const sel = form.querySelector('[name="model"]');
        const cur = sel?.value || S.state?.ai?.model || '';
        if (sel) sel.innerHTML = aiModelOptions(cur);
        if (sel && !sel.value && S.aiModels[0]) sel.value = S.aiModels[0].id;
        toast('已获取模型', `${S.aiModels.length} 个可选`, 'ok');
      } catch (e) { toast('获取模型失败', e.message, 'err'); }
      finally { el.textContent = old; el.classList.remove('refreshing'); }
    },
    'ai-manual': (el) => {
      const form = el.closest('form');
      const sel = form?.querySelector('select[name="model"]');
      if (!sel) return;
      const input = document.createElement('input');
      input.className = 'input';
      input.name = 'model';
      input.placeholder = 'gpt-4.1 / claude-sonnet-4-5';
      input.value = sel.value || S.state?.ai?.model || '';
      sel.replaceWith(input);
      input.focus();
      el.remove();
    },
    'mask-range': (el) => { S.maskRange = Number(el.dataset.v) === 7 ? 7 : 30; render(); },
    'mask-settings': () => { S.setTab = 'privacy'; try { localStorage.setItem('assh.setTab', 'privacy'); } catch (_) {} navigate('settings'); },
    'mask-settings-link': () => navigate('masking'),
    'rt-hide': () => { S.rt.hide = !S.rt.hide; render(); },
    'rt-depth': () => {
      S.rt.depth = S.rt.depth === 'all' ? 'online' : S.rt.depth === 'online' ? 'active' : 'all';
      render();
    },
    'rt-source': (el) => {
      const id = el.dataset.src || el.dataset.id || '';
      S.rt.source = S.rt.source === id ? '' : id;
      S.rt.pin = false;
      render();
    },
    'rt-day': (el) => { S.rt.day = el.dataset.day || ''; S.rt.pin = false; render(); },
    'rt-group': (el) => {
      const g = el.dataset.group || '';
      S.rt.group = S.rt.group === g ? '' : g;
      if (S.page === 'groups') navigate('routing');
      else render();
    },
    'rt-group-clear': () => { S.rt.group = ''; render(); },
    'rt-gcheck': async (el) => {
      const g = el.dataset.group || '';
      const hs = (S.state?.hosts || []).filter((h) => rtGroupOf(h) === g);
      if (!hs.length) return;
      toast('开始自检', `${g} · ${hs.length} 台服务器`, 'info');
      let ok = 0;
      for (const h of hs) {
        try { const r = await api(`/hosts/${h.id}/check`, { method: 'POST', body: {} }); if (r.ok) ok++; } catch (_) {}
      }
      toast('自检完成', `${ok}/${hs.length} 在线`, ok === hs.length ? 'ok' : ok ? 'warn' : 'err');
      await refreshState(true);
      if (S.page === 'groups' || S.page === 'routing') render();
    },
    'rt-gshare': async () => {
      const groups = rtGroups();
      const hosts = S.state?.hosts || [];
      const lines = [`assh 路由分组 · ${groups.length} 组 / ${hosts.length} 台`, ''];
      for (const g of groups) {
        lines.push(`${g.name} — ${g.hosts.length} 台 · ${g.online} 在线${g.running ? ' · ' + g.running + ' 执行中' : ''}${g.pending ? ' · ' + g.pending + ' 待审批' : ''}`);
        for (const h of g.hosts) lines.push(`  ${S.rt.hide ? rtHiddenName(h.name) : h.name}  ${S.rt.hide ? '••••••' : h.username + '@' + h.addr + ':' + h.port}`);
      }
      try { await navigator.clipboard.writeText(lines.join('\n')); toast('已复制摘要', `${groups.length} 个分组`, 'ok'); }
      catch (_) { toast('复制失败', '浏览器拒绝了剪贴板访问', 'err'); }
    },
    'rt-pick-host': (el) => {
      const id = el.dataset.host;
      const r = rtVisible(rtFeed()).find((x) => (x.hostId || rtHostByName(x.host)?.id) === id);
      if (r) selectRouting(r.id);
      else openDrawer(id);
    },
    'rt-select': (el) => selectRouting(el.dataset.id),
    'rt-bodies': () => { S.rt.bodies = !S.rt.bodies; renderRoutingLog(); },
    'rt-replay': () => startReplay(),
    'rt-replay-stop': () => stopReplay(false),
    'rt-replay-speed': () => {
      const rp = S.rt.replay;
      const next = (rp?.speed || S.rt.replaySpeed || 1) === 1 ? 2 : (rp?.speed || 1) === 2 ? 4 : 1;
      S.rt.replaySpeed = next;
      if (rp) rp.speed = next;
      const slot = $('#rtReplaySlot');
      if (slot) slot.innerHTML = routingReplayHTML();
      paintReplay();
      rpSchedule();
    },
    'rt-replay-toggle': () => {
      const rp = S.rt.replay;
      if (!rp) return;
      rp.playing = !rp.playing;
      if (!rp.playing) clearTimeout(rp.timer);
      const slot = $('#rtReplaySlot');
      if (slot) slot.innerHTML = routingReplayHTML();
      paintReplay();
      rpSchedule();
    },
    'rt-replay-prev': () => { const rp = S.rt.replay; if (rp) { rp.playing = false; clearTimeout(rp.timer); rpShow(rp.i - 1); const slot = $('#rtReplaySlot'); if (slot) slot.innerHTML = routingReplayHTML(); paintReplay(); } },
    'rt-replay-next': () => { const rp = S.rt.replay; if (rp) { rp.playing = false; clearTimeout(rp.timer); rpShow(rp.i + 1); const slot = $('#rtReplaySlot'); if (slot) slot.innerHTML = routingReplayHTML(); paintReplay(); } },
    'rt-errors': () => {
      const bad = rtVisible(rtFeed()).find((r) => ['failed', 'timeout', 'denied', 'error'].includes(r.status));
      if (bad) selectRouting(bad.id);
      else toast('没有失败请求', '最近一段时间内一切正常', 'ok');
    },
    'host-add': () => openHostForm(),
    'host-edit': (el) => openHostForm(hostById(el.dataset.id)),
    'host-detail': (el) => openDrawer(el.dataset.id),
    'host-terminal': (el) => { closeDrawer(); navigate('terminal', el.dataset.id); },
    'host-check': async (el) => {
      const h = hostById(el.dataset.id);
      const btn = el;
      btn.classList.add('refreshing');
      try {
        const r = await api(`/hosts/${el.dataset.id}/check`, { method: 'POST', body: {} });
        if (r.ok) toast('连接成功', `${h?.name || ''} · ${r.latencyMs}ms`, 'ok');
        else toast('连接失败', r.error, 'err');
        await refreshState(true);
        if (S.page === 'hosts' || S.page === 'overview') render();
        if (S.drawer) loadDrawer();
      } catch (e) { toast('检查失败', e.message, 'err'); }
      btn.classList.remove('refreshing');
    },
    'host-check-all': async () => {
      const hosts = S.state?.hosts || [];
      toast('开始检查', `${hosts.length} 台服务器`, 'info');
      let ok = 0;
      for (const h of hosts) {
        try { const r = await api(`/hosts/${h.id}/check`, { method: 'POST', body: {} }); if (r.ok) ok++; } catch (_) {}
      }
      toast('检查完成', `${ok}/${hosts.length} 在线`, ok ? 'ok' : 'err');
      await refreshState(true); render();
    },
    'host-delete': async (el) => {
      const h = hostById(el.dataset.id);
      if (!await confirmModal('删除服务器', `将删除 <b>${esc(h?.name || '')}</b> 及其凭据缓存。历史命令会保留。`, '删除')) return;
      try {
        await api('/hosts/' + el.dataset.id, { method: 'DELETE' });
        closeDrawer();
        toast('已删除', h?.name || '', 'ok');
        await refreshState(true); render();
      } catch (e) { toast('删除失败', e.message, 'err'); }
    },
    'host-forget-key': async (el) => {
      if (!await confirmModal('重置主机指纹', '下次连接将重新信任服务器提供的指纹。只有在你确认服务器没有被替换时才这样做。', '重置')) return;
      try {
        await api(`/hosts/${el.dataset.id}/forget-key`, { method: 'POST', body: {} });
        toast('指纹已重置', '', 'ok');
        if (S.drawer) loadDrawer();
        await refreshState(true);
      } catch (e) { toast('操作失败', e.message, 'err'); }
    },
    'import-ssh': importSSHConfig,
    'quick-run': async () => {
      const hostId = $('#quickHost')?.value;
      const cmd = ($('#quickCmd')?.value || '').trim();
      if (!hostId) { toast('先添加服务器', '', 'warn'); return; }
      if (!cmd) return;
      S.quick = { hostId, output: '', runId: '', status: '' };
      try {
        const r = await api('/exec', { method: 'POST', body: { hostId, command: cmd } });
        if (r.approval) {
          S.approvals.push(r.approval);
          openApprovalModal(r.approval);
          render();
          return;
        }
        S.quick.runId = r.runId;
        render();
        $('#quickOut')?.scrollIntoView({ block: 'nearest' });
      } catch (e) { toast('执行失败', e.message, 'err'); }
    },
    'quick-clear': () => { S.quick = { hostId: S.quick.hostId, output: '', runId: '', status: '' }; render(); },
    'chat-new': () => newChatSession(),
    'chat-select': (el) => selectChatSession(el.dataset.id),
    'chat-delete': async (el) => { await deleteChatSession(el.dataset.id); },
    'chat-context': () => openChatContext(),
    'chat-context-save': () => {
      S.chat.selectedHosts = $$('#modalRoot input[type=checkbox]:checked').map((x) => x.value);
      closeModal();
      if (S.page === 'chat') render();
      toast('上下文已更新', S.chat.selectedHosts.length ? `${S.chat.selectedHosts.length} 台服务器` : '未限定主机', 'ok');
    },
    'chat-send': () => sendChat(),
    'chat-menu-item': (el) => applyChatMenu(Number(el.dataset.idx)),
    'chat-suggest': (el) => sendChat(el.dataset.text),
    'drawer-close': () => closeDrawer(),
    'drawer-tab': (el) => drawerTab(el.dataset.tab),
    'drawer-refresh': () => { if (S.drawer) { $('#drawerContent').innerHTML = drawerLoading(); loadDrawer(); } },
    'drawer-probe': () => { if (S.drawer) probeOne(S.drawer.hostId); },
    'file-open': (el) => { if (!S.drawer) return; S.drawer.filesPath = el.dataset.path || '/'; S.drawer.files = []; $('#drawerContent').innerHTML = drawerLoading(); loadDrawer(); },
    'file-delete': async (el) => {
      if (!S.drawer) return;
      if (!await confirmModal('删除文件', `删除 <span class="mono">${esc(el.dataset.path)}</span>${el.dataset.dir ? ' 及其全部内容' : ''}？`, '删除')) return;
      try {
        await api(`/hosts/${S.drawer.hostId}/files/delete`, { method: 'POST', body: { path: el.dataset.path, recursive: !!el.dataset.dir } });
        toast('已删除', '', 'ok');
        $('#drawerContent').innerHTML = drawerLoading();
        loadDrawer();
      } catch (e) { toast('删除失败', e.message, 'err'); }
    },
    'file-mkdir': () => {
      if (!S.drawer) return;
      openModal(`<div class="modal-head"><div><h2>新建目录</h2><div class="sub">${esc(S.drawer.filesPath)}</div></div></div>
        <form data-form="mkdir"><div class="modal-body"><div class="field"><label>目录名</label><input class="input" name="name" placeholder="logs" autofocus></div></div>
        <div class="modal-foot"><span class="spacer"></span><button type="button" class="btn" data-close>取消</button><button type="submit" class="btn primary">创建</button></div></form>`);
    },
    'service-logs': async (el) => {
      if (!S.drawer) return;
      const name = el.dataset.name;
      try {
        const r = await api(`/hosts/${S.drawer.hostId}/services/logs?name=${encodeURIComponent(name)}&lines=160`);
        openModal(`<div class="modal-head"><div><h2>${esc(name)} 日志</h2><div class="sub">最近 160 行</div></div><span class="spacer"></span><button class="icon-btn tiny" data-close>✕</button></div>
          <div class="modal-body"><pre class="out-block" style="max-height:62vh">${esc(r.output || '（无日志）')}</pre></div>`);
        $('.modal', $('#modalRoot'))?.classList.add('wide');
      } catch (e) { toast('读取日志失败', e.message, 'err'); }
    },
    'service-act': async (el) => {
      if (!S.drawer) return;
      const name = el.dataset.name, action = el.dataset.serviceAct;
      if (!await confirmModal('服务操作', `对 <span class="mono">${esc(name)}</span> 执行 <b>${esc(action)}</b>？`, '继续')) return;
      try {
        const r = await api(`/hosts/${S.drawer.hostId}/services/action`, { method: 'POST', body: { service: name, action } });
        if (r.approval) { S.approvals.push(r.approval); openApprovalModal(r.approval); return; }
        toast('已提交', `${name} · ${action}`, 'ok');
        setTimeout(() => { if (S.drawer) { $('#drawerContent').innerHTML = drawerLoading(); loadDrawer(); } }, 900);
      } catch (e) { toast('操作失败', e.message, 'err'); }
    },
    'open-run': (el) => openRun(el.dataset.id),
    'hist-select': (el) => {
      const r = S.runs.find((x) => x.id === el.dataset.id);
      if (!r) return;
      S.histSel = r;
      render();
    },
    'run-rerun': async (el) => {
      const r = S.histSel?.id === el.dataset.id ? S.histSel : S.runs.find((x) => x.id === el.dataset.id);
      if (!r) return;
      try {
        const res = await api('/exec', { method: 'POST', body: { hostId: r.hostId, command: r.command } });
        if (res.approval) { S.approvals.push(res.approval); openApprovalModal(res.approval); return; }
        toast('已重新执行', r.hostName, 'ok');
        if (S.page === 'history') { await loadHistory(); render(); }
      } catch (e) { toast('执行失败', e.message, 'err'); }
    },
    'run-delete': async (el) => {
      if (!await confirmModal('删除记录', '只删除这条历史记录，不会影响服务器。', '删除')) return;
      try {
        await api('/runs/' + el.dataset.id, { method: 'DELETE' });
        S.histSel = null;
        await loadHistory(); render();
      } catch (e) { toast('删除失败', e.message, 'err'); }
    },
    copy: async (el) => {
      try { await navigator.clipboard.writeText(el.dataset.copy || ''); toast('已复制', '', 'ok'); }
      catch (_) { toast('复制失败', '浏览器拒绝了剪贴板访问', 'err'); }
    },
    'term-connect': () => { const id = $('#termHostSelect')?.value || S.terminalHost; mountTerminal(id); },
    'term-disconnect': () => { disposeTerminal(); const st = $('#termStatus'); if (st) st.innerHTML = '<span class="dot" style="color:var(--muted)"></span>已断开'; },
    'term-close': () => { disposeTerminal(); navigate('hosts'); },
    'probe-all': probeAll,
    'probe-one': (el) => probeOne(el.dataset.id),
    'plugins-reload': async () => { await loadPlugins(); render(); },
    'update-check': () => checkUpdate(true),
    'ai-test': () => testAIConnection(),
    'update-apply': () => applyUpdate(),
    'market-load': () => loadMarket(),
    'market-search': () => { S.marketQuery = $('#marketFind')?.value || ''; loadMarket(); },
    'market-url-install': async () => {
      const v = ($('#marketFind')?.value || '').trim();
      if (!v) { toast('先粘贴 GitHub 仓库 URL', '例如 https://github.com/owner/repo', 'err'); return; }
      try {
        const mf = await api('/plugins/preview', { method: 'POST', body: { source: v } });
        await previewPlugin(JSON.stringify(mf.source));
      } catch (e) { toast('读取插件信息失败', e.message, 'err'); }
    },
    'plugin-preview': (el) => previewPlugin(el.dataset.source),
    'plugin-install': (el) => installPlugin(el.dataset.source),
    'plugin-uninstall': async (el) => {
      if (!await confirmModal('卸载插件', '将删除插件目录 ' + el.dataset.id + '。')) return;
      try {
        await api('/plugins/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
        toast('已卸载', el.dataset.id, 'ok');
        await loadPlugins(); await loadMarket();
      } catch (e) { toast('卸载失败', e.message, 'err'); }
    },
    'plugin-toggle': async (el) => {
      try {
        await api(`/plugins/${encodeURIComponent(el.dataset.id)}/toggle`, { method: 'POST', body: { enabled: el.dataset.enabled === '1' } });
        await loadPlugins(); render();
      } catch (e) { toast('操作失败', e.message, 'err'); }
    },
    'recipe-run': (el) => openRecipe(el.dataset.name, el.dataset.command),
    'plugin-tool': (el) => openPluginTool(el.dataset.id, el.dataset.tool, el.dataset.plugin),
    'mask-preview': previewMasking,
    'mask-demo': (el) => { S.maskOpen = S.maskOpen === el.dataset.id ? '' : el.dataset.id; render(); },
    'mask-open': (el) => { S.maskSel = (S.maskLog || []).find((x) => x.id === el.dataset.id) || null; render(); },
    'mask-close': () => { S.maskSel = null; render(); },
    'approval-ok': (el) => decideApproval(el.dataset.id, true, !!$('#approvalAuto')?.checked),
    'approval-deny': (el) => decideApproval(el.dataset.id, false),
    'approval-all': () => approveAllPending(),
    'approval-set': (el) => setApprovalMode(el.dataset.v),
    'open-approvals': () => openApprovals(),
    'palette-item': (el) => runPaletteItem(Number(el.dataset.idx)),
    'palette-close': () => closePalette(),
  };

  // ---------------------------------------------------------------- routing
  function parseHash() {
    const raw = (location.hash || '').replace(/^#/, '');
    const parts = raw.split('/');
    const page = PAGES[parts[0]] ? parts[0] : 'overview';
    return { page, arg: parts.slice(1).join('/') };
  }

  function navigate(page, arg) {
    if (!PAGES[page]) page = 'overview';
    const target = '#' + page + (arg ? '/' + encodeURIComponent(arg) : '');
    if (location.hash === target) route();
    else location.hash = target;
  }

  let routing = false;
  let routeAgain = false;
  async function route() {
    if (routing) { routeAgain = true; return; }
    routing = true;
    // A page change is a context switch. Do not leave a drawer, dialog or
    // palette floating above the new page: from the user's point of view that
    // looks like a window that cannot be closed.
    closePalette();
    closeModal();
    closeDrawer();
    document.body.classList.remove('menu');
    if (S.activityOpen && window.innerWidth <= 1100) setActivity(false, false);
    const prevPage = S.page;
    const { page, arg } = parseHash();
    // xterm owns a detached DOM node; do not keep a dead terminal around when
    // the user leaves the page. Reconnect is explicit and fast.
    if (prevPage === 'terminal' && (page !== 'terminal' || (arg && arg !== S.terminalHost))) disposeTerminal();
    if (prevPage === 'routing' && page !== 'routing') stopReplay(true);
    S.page = page;
    S.arg = arg;
    if (page === 'terminal' && arg) {
      const h = hostById(arg);
      if (h) S.terminalHost = h.id;
    }
    try {
      if (page === 'history') await loadHistory();
      else if (page === 'chat') {
        if (!S.chat.sessions.length) await loadSessions();
        if (S.chat.id && !S.chat.sessionLoaded) await loadChat();
      } else if (page === 'plugins') {
        if (!S.plugins) await loadPlugins();
      } else if (page === 'routing') {
      } else if (page === 'masking') {
        if (!S.masking) await loadMasking();
      } else if (page === 'settings') {
        if (!S.settings) await loadSettings();
        if (!S.masking) await loadMasking();
      }
    } catch (e) {
      toast('加载失败', e.message, 'err');
    }
    routing = false;
    render();
    if (routeAgain) { routeAgain = false; route(); return; }
    if (page !== prevPage) wagLogo();
    if (page === 'terminal' && arg && !term) setTimeout(() => mountTerminal(arg), 30);
  }

  function moveNavHl() {
    const nav = $('#nav');
    const hl = $('#navHl');
    if (!nav || !hl) return;
    const on = $('.nav-item.on', nav);
    if (!on) { nav.classList.add('hl-off'); nav.classList.remove('hl-on'); return; }
    nav.classList.remove('hl-off');
    nav.classList.add('hl-on');
    hl.style.transform = 'translateY(' + on.offsetTop + 'px)';
    hl.style.height = on.offsetHeight + 'px';
  }

  function syncNav() {
    const navPage = S.page === 'groups' ? 'routing' : S.page;
    $$('#nav .nav-item').forEach((b) => b.classList.toggle('on', b.dataset.page === navPage));
    requestAnimationFrame(moveNavHl);
    const meta = PAGES[S.page] || PAGES.overview;
    $('#pageTitle').textContent = meta.title;
    $('#pageSub').textContent = meta.sub;
    document.title = 'assh · ' + meta.title;
    const stats = S.state?.stats || {};
    const hc = $('#navHostCount');
    if (hc) hc.textContent = String(stats.hosts ?? 0);
    const pending = S.approvals.length || stats.pending || 0;
    const chatDot = $('#chatDot');
    if (chatDot) chatDot.hidden = !pending;
  }

  const VIEWS = {
    overview: viewOverview,
    hosts: viewHosts,
    routing: viewRouting,
    groups: viewGroups,
    terminal: viewTerminal,
    history: viewHistory,
    chat: viewChat,
    insights: viewInsights,
    plugins: viewPlugins,
    masking: viewMasking,
    settings: viewSettings,
  };

  function render() {
    syncNav();
    const el = $('#page');
    if (!el) return;
    const view = VIEWS[S.page] || viewOverview;
    if (S.page === 'terminal') {
      if (!term) { el.innerHTML = view(); }
      return;
    }
    el.innerHTML = view();
    // Entrance stagger only when the page actually changed; a same-page
    // re-render must not replay it under the reader.
    if (S._renderedPage !== S.page) {
      S._renderedPage = S.page;
      const enter = el.querySelector('.page-enter');
      if (enter && !reducedMotion()) {
        enter.classList.add('stagger');
        [...enter.children].slice(0, 14).forEach((ch, i) => ch.style.setProperty('--i', String(i)));
      }
    }
    postRender();
  }

  function postRender() {
    if (S.page === 'hosts') {
      const s = $('#hostSearch');
      if (s && s.value) { s.focus(); const n = s.value.length; try { s.setSelectionRange(n, n); } catch (_) {} }
    }
    if (S.page === 'chat') {
      const ta = $('#chatInput');
      if (ta) { autoGrow(ta); if (!S.chat.sending) setTimeout(() => ta.focus(), 20); }
      scrollChat();
    }
    if (S.page === 'settings') {
      const q = $('#setQ');
      if (q) q.oninput = () => {
        const v = q.value.trim().toLowerCase();
        $$('.set-page .pref, .set-page .setting-row, .set-page .field').forEach((row) => {
          row.hidden = !!v && !row.textContent.toLowerCase().includes(v);
        });
      };
    }
    $$('[data-count]').forEach((el) => {
      if (el.dataset.v === undefined) { el.dataset.v = '0'; el.textContent = '0'; }
      countUp(el, Number(el.dataset.count) || 0);
    });
    if (S.page === 'overview') { seedLive(); paintLive(); }
    if (S.page === 'routing') mountRouting();
    if (S.page === 'insights') {
      // Fresh cards animate in via CSS; nothing else to do.
    }
  }

  function autoGrow(ta) {
    if (!ta) return;
    ta.style.height = 'auto';
    ta.style.height = Math.min(140, ta.scrollHeight) + 'px';
  }

  // ---------------------------------------------------------------- forms
  function openPluginTool(id, tool, pluginName) {
    const mf = (S.plugins?.plugins || []).find((x) => x.id === id);
    const meta = (mf?.tools || []).find((x) => x.name === tool) || {};
    openModal(`
      <div class="modal-head"><div><h2>${esc(pluginName || id)} · ${esc(tool)}</h2><div class="sub">${esc(meta.description || '调用本地插件工具')} · 风险 ${esc(meta.risk || 'safe')}</div></div><span class="spacer"></span>${riskBadge(meta.risk || 'safe')}</div>
      <form data-form="plugin-call" data-id="${esc(id)}" data-tool="${esc(tool)}">
        <div class="modal-body">
          <div class="callout" style="margin-bottom:12px">插件以本地进程运行，权限与 assh 相同。只安装你信任的插件。</div>
          <div class="field"><label>参数（JSON 对象）</label><textarea class="textarea" name="arguments" rows="7">{}</textarea></div>
        </div>
        <div class="modal-foot"><span class="spacer"></span><button type="button" class="btn" data-close>取消</button><button type="submit" class="btn primary">调用</button></div>
      </form>`);
  }

  async function handlePluginCall(form) {
    const id = form.dataset.id, tool = form.dataset.tool;
    let args = {};
    const raw = String(new FormData(form).get('arguments') || '{}').trim();
    if (raw) {
      try { args = JSON.parse(raw); } catch (e) { toast('参数不是合法 JSON', e.message, 'err'); return; }
      if (!args || typeof args !== 'object' || Array.isArray(args)) { toast('参数必须是 JSON 对象', '', 'warn'); return; }
    }
    closeModal();
    toast('正在调用插件', tool, 'info');
    try {
      const r = await api(`/plugins/${encodeURIComponent(id)}/call`, { method: 'POST', body: { tool, arguments: args } });
      const pretty = r.data ? JSON.stringify(r.data, null, 2) : '';
      openModal(`<div class="modal-head"><div><h2>${esc(tool)} 结果</h2><div class="sub">来自本地插件</div></div><span class="spacer"></span><button class="icon-btn tiny" data-close>✕</button></div>
        <div class="modal-body">
          <pre class="out-block" style="max-height:52vh">${esc(r.content || '(无输出)')}</pre>
          ${pretty ? `<div class="section-head" style="margin-top:13px"><h2>结构化数据</h2></div><pre class="out-block" style="max-height:24vh">${esc(pretty)}</pre>` : ''}
        </div>`);
      $('.modal', $('#modalRoot'))?.classList.add('wide');
    } catch (e) { toast('插件调用失败', e.message, 'err'); }
  }

  async function handleRecipeSubmit(form) {
    const fd = new FormData(form);
    const hostId = String(fd.get('hostId') || '');
    const command = String(fd.get('command') || '').trim();
    if (!hostId || !command) return;
    closeModal();
    try {
      const r = await api('/exec', { method: 'POST', body: { hostId, command } });
      if (r.approval) { S.approvals.push(r.approval); openApprovalModal(r.approval); return; }
      toast('命令已提交', '', 'ok');
      if (S.page === 'terminal') mountTerminal(hostId); else navigate('history');
    } catch (e) { toast('执行失败', e.message, 'err'); }
  }

  async function handleMkdir(form) {
    if (!S.drawer) return;
    const name = String(new FormData(form).get('name') || '').trim();
    if (!name) return;
    const base = S.drawer.filesPath.replace(/\/$/, '');
    const path = base + '/' + name.replace(/^\/+/, '');
    closeModal();
    try {
      await api(`/hosts/${S.drawer.hostId}/files/mkdir`, { method: 'POST', body: { path } });
      toast('已创建', path, 'ok');
      loadDrawer();
    } catch (e) { toast('创建失败', e.message, 'err'); }
  }

  async function uploadToDrawer(file) {
    if (!S.drawer || !file) return;
    const h = hostById(S.drawer.hostId);
    const fd = new FormData();
    fd.append('file', file);
    fd.append('path', S.drawer.filesPath || '.');
    try {
      const r = await fetch(`/api/hosts/${S.drawer.hostId}/upload`, { method: 'POST', body: fd });
      if (!r.ok) { let m = 'HTTP ' + r.status; try { const j = await r.json(); if (j?.error) m = j.error; } catch (_) {} throw new Error(m); }
      toast('上传完成', `${file.name} · ${bytes(file.size)}`, 'ok');
      loadDrawer();
    } catch (e) { toast('上传失败', e.message, 'err'); }
  }

  // ---------------------------------------------------------------- events
  function bindGlobal() {
    document.addEventListener('click', (e) => {
      const close = e.target.closest('[data-close]');
      if (close) { closeModal(); return; }
      const act = e.target.closest('[data-act]');
      if (act && act.dataset.act) {
        const fn = ACTIONS[act.dataset.act];
        if (fn) {
          e.preventDefault();
          try { const r = fn(act); if (r && typeof r.catch === 'function') r.catch((err) => toast('操作失败', err.message, 'err')); }
          catch (err) { toast('操作失败', err.message, 'err'); }
        }
        return;
      }
    });

    // Linked highlight follows pointer and keyboard focus alike.
    const linkSel = '.rt-src, .rt-acct, .rt-req';
    document.addEventListener('pointerover', (e) => {
      const el = e.target.closest?.(linkSel);
      if (el) rtHighlightFrom(el);
    });
    document.addEventListener('pointerout', (e) => {
      const el = e.target.closest?.(linkSel);
      if (el && !el.contains(e.relatedTarget)) rtHighlight(null);
    });
    document.addEventListener('focusin', (e) => {
      const el = e.target.closest?.(linkSel);
      if (el) rtHighlightFrom(el);
    });
    document.addEventListener('focusout', (e) => {
      const el = e.target.closest?.(linkSel);
      if (el && !el.contains(e.relatedTarget)) rtHighlight(null);
    });

    document.addEventListener('submit', (e) => {
      const form = e.target.closest('form[data-form]');
      if (!form) return;
      e.preventDefault();
      if (form.dataset.busy) return;
      form.dataset.busy = '1';
      setTimeout(() => { delete form.dataset.busy; }, 1200);
      const kind = form.dataset.form;
      try {
        if (kind === 'host') handleHostSubmit(form);
        else if (kind === 'recipe') handleRecipeSubmit(form);
        else if (kind === 'plugin-call') handlePluginCall(form);
        else if (kind === 'mkdir') handleMkdir(form);
        else if (kind === 'ai') saveAISettings(form);
        else if (kind === 'security') saveSecurity(form);
        else if (kind === 'masking') saveMasking(form);
      } catch (err) { toast('提交失败', err.message, 'err'); }
    });

    document.addEventListener('change', (e) => {
      const t = e.target;
      if (t.id === 'drawerUpload' && t.files?.[0]) { uploadToDrawer(t.files[0]); t.value = ''; return; }
      if (t.id === 'histHost') { S.histFilter.hostId = t.value; loadHistory().then(render); return; }
      if (t.id === 'histStatus') { S.histFilter.status = t.value; loadHistory().then(render); return; }
      if (t.id === 'histVia') { S.histFilter.via = t.value; loadHistory().then(render); return; }
      if (t.id === 'quickHost') { S.quick.hostId = t.value; return; }
      if (t.id === 'termHostSelect') { S.terminalHost = t.value; localStorage.setItem('assh.term', t.value); return; }
    });

    document.addEventListener('input', (e) => {
      const t = e.target;
      if (t.id === 'hostSearch') {
        S.hostQuery = t.value;
        const pos = t.selectionStart || t.value.length;
        render();
        const n = $('#hostSearch');
        if (n) { n.focus(); try { n.setSelectionRange(pos, pos); } catch (_) {} }
      } else if (t.id === 'histQ') {
        S.histFilter.q = t.value;
        clearTimeout(S.histQTimer);
        S.histQTimer = setTimeout(() => loadHistory().then(render), 320);
      } else if (t.id === 'rpScrub') {
        const rp = S.rt.replay;
        if (rp) { rp.playing = false; clearTimeout(rp.timer); rpShow(Number(t.value)); }
      } else if (t.id === 'chatInput') {
        autoGrow(t);
        paintChatMenu();
      } else if (t.id === 'paletteInput') {
        S.palette.idx = 0;
        renderPalette(t.value);
      } else if (t.id === 'pluginFind') {
        S.pluginQuery = t.value;
        const pos = t.selectionStart || t.value.length;
        render();
        const n = $('#pluginFind');
        if (n) { n.focus(); try { n.setSelectionRange(pos, pos); } catch (_) {} }
      }
    });

    document.addEventListener('keydown', (e) => {
      const mod = e.metaKey || e.ctrlKey;
      if (mod && (e.key === 'k' || e.key === 'K')) {
        e.preventDefault();
        if (S.palette.open) closePalette(); else openPalette();
        return;
      }
      if (e.key === 'Escape') {
        if (S.palette.open) { e.preventDefault(); closePalette(); return; }
        if ($('#modalRoot')?.firstChild) { e.preventDefault(); closeModal(); return; }
        if (S.drawer) { e.preventDefault(); closeDrawer(); return; }
        if (S.activityOpen) { e.preventDefault(); setActivity(false); return; }
        if (document.body.classList.contains('menu')) document.body.classList.remove('menu');
        return;
      }
      // Arrow-key navigation in the routing request/host lists: moving
      // focus also selects, so the log and stage follow the keyboard.
      const navEl = e.target.closest?.('.rt-req, .rt-acct');
      if (navEl && ['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) {
        e.preventDefault();
        const items = $$(navEl.classList.contains('rt-req') ? '.rt-req' : '.rt-acct');
        const i = items.indexOf(navEl);
        const next = e.key === 'Home' ? items[0]
          : e.key === 'End' ? items[items.length - 1]
          : items[Math.max(0, Math.min(items.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))];
        if (next) {
          next.focus();
          next.scrollIntoView({ block: 'nearest' });
          if (next.classList.contains('rt-req')) selectRouting(next.dataset.id);
        }
        return;
      }
      if (navEl?.classList.contains('rt-acct') && (e.key === 'Enter' || e.key === ' ')) {
        e.preventDefault();
        ACTIONS['rt-pick-host']?.(navEl);
        return;
      }
      if (t(e, 'paletteInput')) {
        if (e.key === 'ArrowDown') { e.preventDefault(); S.palette.idx = Math.min(S.palette.items.length - 1, S.palette.idx + 1); renderPalette($('#paletteInput').value); }
        else if (e.key === 'ArrowUp') { e.preventDefault(); S.palette.idx = Math.max(0, S.palette.idx - 1); renderPalette($('#paletteInput').value); }
        else if (e.key === 'Enter') { e.preventDefault(); runPaletteItem(S.palette.idx); }
        return;
      }
      if (t(e, 'chatInput')) {
        const menuOpen = (S.chat.menu || []).length && !$('#chatMenu')?.hidden;
        if (menuOpen && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
          e.preventDefault();
          const n = S.chat.menu.length;
          S.chat.menuIdx = ((S.chat.menuIdx || 0) + (e.key === 'ArrowDown' ? 1 : -1) + n) % n;
          paintChatMenu();
          return;
        }
        if (menuOpen && (e.key === 'Enter' || e.key === 'Tab') && !e.isComposing) {
          e.preventDefault();
          applyChatMenu(S.chat.menuIdx || 0);
          return;
        }
        if (menuOpen && e.key === 'Escape') { S.chat.menu = []; paintChatMenu(); return; }
        if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); sendChat(); }
        else if (e.key === 'Enter' && mod) { e.preventDefault(); sendChat(); }
        return;
      }
      if (t(e, 'marketFind') && e.key === 'Enter') { e.preventDefault(); S.marketQuery = e.target.value || ''; loadMarket(); return; }
      if (t(e, 'quickCmd') && e.key === 'Enter') { e.preventDefault(); ACTIONS['quick-run'](); return; }
    });

    $('#themeBtn')?.addEventListener('click', () => { window.asshTheme?.toggle(); syncThemeButton(); });
    $('#brandLogo')?.addEventListener('mouseenter', wagLogo);
    $('#sidebar')?.addEventListener('click', (e) => {
      const b = e.target.closest('.nav-item[data-page]');
      if (!b) return;
      document.body.classList.remove('menu');
      navigate(b.dataset.page);
    });
    $('#updateBtn')?.addEventListener('click', () => { document.body.classList.remove('menu'); if (S.update) openUpdateModal(); else checkUpdate(true); });
    $('#paletteBtn')?.addEventListener('click', () => { document.body.classList.remove('menu'); if (S.palette.open) closePalette(); else openPalette(); });
    $('#approvalsBtn')?.addEventListener('click', () => { document.body.classList.remove('menu'); openApprovals(); });
    $('#menuBtn')?.addEventListener('click', () => {
      if (S.activityOpen && window.innerWidth <= 1100) setActivity(false, false);
      document.body.classList.toggle('menu');
    });
    $('#menuBack')?.addEventListener('click', () => document.body.classList.remove('menu'));
    $('#activityBtn')?.addEventListener('click', () => {
      if (!S.activityOpen) document.body.classList.remove('menu');
      setActivity(!S.activityOpen);
    });
    $('#activityBtnFoot')?.addEventListener('click', () => { document.body.classList.remove('menu'); setActivity(true); });
    $('#activityBack')?.addEventListener('click', () => setActivity(false));
    $('#activityClose')?.addEventListener('click', () => setActivity(false));
    $('#palette')?.addEventListener('mousedown', (e) => { if (e.target.id === 'palette') closePalette(); });
    window.addEventListener('hashchange', route);
    window.addEventListener('resize', () => {
      requestAnimationFrame(moveNavHl);
      if (window.innerWidth <= 1100 && S.activityOpen) setActivity(false, false);
      // Coming back to a wide window restores the column the reader had open.
      if (window.innerWidth > 1100 && !S.activityOpen && localStorage.getItem('assh.activity') === '1') setActivity(true, false);
      if (window.innerWidth > 900) document.body.classList.remove('menu');
    });
    window.addEventListener('beforeunload', () => disposeTerminal());
    document.addEventListener('visibilitychange', () => {
      document.body.classList.toggle('tab-hidden', document.hidden);
      if (!document.hidden) rtPacketTicker();
    });
  }

  function t(e, id) { return e.target && e.target.id === id; }

  // ---------------------------------------------------------------- boot
  async function boot() {
    try { S.setTab = localStorage.getItem('assh.setTab') || 'general'; } catch (_) {}
    bindGlobal();
    bindTips();
    syncThemeButton();
    startLive();
    setTimeout(() => wagLogo(), 650);
    const savedActivity = localStorage.getItem('assh.activity');
    const wide = window.innerWidth > 1240;
    const wantActivity = savedActivity == null ? wide : savedActivity === '1';
    setActivity(wantActivity && window.innerWidth > 1100, false);
    connectEvents();
    setTimeout(() => checkUpdate(false), 2500);
    setInterval(() => checkUpdate(false), 6 * 3600 * 1000);
    await refreshState(false);
    startStatePoll();
    // Prefetch chat sessions quietly so pages are warm.
    loadSessions();
    await route();
    if (!(S.state?.hosts || []).length && S.page === 'overview') {
      // First run: open the add-host sheet once, so the tool never feels empty.
      setTimeout(() => { if (!S.state?.hosts?.length) openHostForm(); }, 550);
    }
  }

  // persist activity rail state
  const _setActivity = setActivity;
  setActivity = function (open, save = true) {
    _setActivity(open);
    if (save) localStorage.setItem('assh.activity', open ? '1' : '0');
  };

  boot();
})();
