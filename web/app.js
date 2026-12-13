// assh web console — vanilla JS in the spirit of magpie: one quiet surface,
// pills, popovers and motion that explains what is happening.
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
    masking: null,
    settings: null,
    approvals: [],
    activity: [],
    activityOpen: false,
    live: { series: Array.from({ length: 60 }, () => ({ e: 0, c: 0 })), events: 0, cmds: 0, total: 0, seeded: false, timer: 0, wagTimer: 0, lastWag: 0 },
    palette: { open: false, idx: 0, items: [] },
    evRuns: new Map(),
  };

  function hostById(id) { return (S.state?.hosts || []).find((h) => h.id === id || h.name === id); }
  function isOnline(h) { return h.online || (h.lastStatus === 'online' && h.lastSeen && Date.now() - new Date(h.lastSeen).getTime() < 900000); }
  const PAGES = {
    overview: { title: '总览', sub: '所有服务器，一处掌握' },
    hosts: { title: '服务器', sub: '连接、诊断与日常维护' },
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

  function toast(title, desc = '', kind = 'info') {
    const root = $('#toasts');
    if (!root) return;
    const icons = { ok: '✓', err: '✕', warn: '!', info: '·' };
    const el = document.createElement('div');
    el.className = 'toast ' + kind;
    el.innerHTML = `<span class="ti">${icons[kind] || '·'}</span><div class="tb"><div class="tt">${esc(title)}</div>${desc ? `<div class="td">${esc(desc)}</div>` : ''}</div>`;
    root.appendChild(el);
    setTimeout(() => { el.classList.add('out'); setTimeout(() => el.remove(), 240); }, 4200);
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
  function closeModal() { const r = $('#modalRoot'); if (r) r.innerHTML = ''; }

  function confirmModal(title, body, okLabel = '确认', danger = true) {
    return new Promise((resolve) => {
      openModal(`
        <div class="modal-head"><div><h2>${esc(title)}</h2></div></div>
        <div class="modal-body"><p style="margin:0;font-size:12.5px;color:var(--fg-2)">${body}</p></div>
        <div class="modal-foot"><span class="spacer"></span>
          <button class="btn" data-cancel>取消</button>
          <button class="btn ${danger ? 'danger' : 'primary'}" data-ok>${esc(okLabel)}</button>
        </div>`);
      $('#modalRoot [data-ok]').onclick = () => { closeModal(); resolve(true); };
      $('#modalRoot [data-cancel]').onclick = () => { closeModal(); resolve(false); };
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
    return { id: 'ev' + Math.random().toString(36).slice(2), kind, ic: meta.ic, tone: meta.kind, title, sub, cmd, host, at: new Date().toISOString(), stream: '', runId: data.runId || data.id || '', status: data.status || '' };
  }

  function pushActivity(kind, data) {
    if (!data) data = {};
    S.live.events++;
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
      return;
    }
    const ev = activityEvent(kind, data);
    if (kind === 'run_start' && ev.runId) S.evRuns.set(ev.runId, ev);
    if (kind === 'run_start' || kind === 'approval' || kind === 'chat_tool_start') S.activity.unshift(ev);
    else S.activity.unshift(ev);
    if (S.activity.length > 120) S.activity.length = 120;
    renderActivity();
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
    $('#activity')?.classList.toggle('off', !open);
  }

  // ---------------------------------------------------------------- live telemetry
  // The bird reacts like magpie's: it flaps when a command starts, not on a
  // loop, so motion always means something happened.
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
    const dark = window.asshTheme?.get() === 'dark';
    const b = $('#themeBtn');
    if (b) b.innerHTML = dark
      ? '<svg viewBox="0 0 20 20" width="17" height="17" aria-hidden="true"><circle cx="10" cy="10" r="3.6" fill="none" stroke="currentColor" stroke-width="1.5"/><g stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M10 2.2v1.6M10 16.2v1.6M2.2 10h1.6M16.2 10h1.6M4.5 4.5l1.1 1.1M14.4 14.4l1.1 1.1M15.5 4.5l-1.1 1.1M5.6 14.4l-1.1 1.1"/></g></svg>'
      : '<svg viewBox="0 0 20 20" width="17" height="17" aria-hidden="true"><path d="M16.5 12.2A6.8 6.8 0 0 1 7.8 3.5 6.9 6.9 0 1 0 16.5 12.2Z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/></svg>';
    b.title = dark ? '切换到浅色' : '切换到深色';
  }

  // ---------------------------------------------------------------- data
  async function refreshState(soft = false) {
    try {
      const st = await api('/state');
      S.state = st;
      S.approvals = st.approvals || [];
      const hc = $('#navHostCount');
      if (hc) hc.textContent = String(st.stats?.hosts ?? 0);
      const activityCount = $('#activityCount');
      if (activityCount) activityCount.textContent = String(S.activity.length);
      if (!S.activity.length && st.activity?.length) {
        S.activity = st.activity.slice().reverse().map((ev) => activityEvent(ev.type, ev.data || {}));
      }
      renderActivity();
      if (S.page === 'overview' || S.page === 'hosts' || S.page === 'insights') {
        if (!soft) render();
      }
    } catch (e) {
      if (!soft) toast('无法连接服务', e.message, 'err');
    }
  }

  function debounce(fn, ms = 300) {
    let t;
    return (...args) => { clearTimeout(t); t = setTimeout(() => fn(...args), ms); };
  }
  const refreshSoon = debounce(() => refreshState(true), 350);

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
      toast('需要审批', `${d.hostName || ''} · ${trunc(d.command || '', 60)}`, 'warn');
      if (S.page === 'chat') { S.chat.pendingApproval = d; renderChatMessages(); }
      if (S.page === 'overview' || S.page === 'hosts') render();
      const dot = $('#activityDot'); if (dot) dot.hidden = false;
    });
    on('approval_decided', (d) => {
      pushActivity('approval_decided', d);
      S.approvals = S.approvals.filter((a) => a.id !== d.id);
      refreshSoon();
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
      pushActivity('chat_tool_start', d);
      if (!S.chat.streaming) S.chat.streaming = { text: '', steps: [] };
      S.chat.streaming.steps.push({ name: d.name, arguments: d.arguments, status: 'running' });
      updateStreamBubble();
    });
    on('chat_tool_result', (d) => {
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
      S.chat.sending = false;
      S.chat.streaming = null;
      toast('AI 请求失败', d.message || '', 'err');
      renderChatMessages();
    });
    on('chat_done', () => { /* final message is handled by the POST response */ });
    on('settings_changed', (d) => {
      if (d.section === 'masking') loadMasking().then(() => { if (S.page === 'masking') render(); });
      if (d.section === 'plugins') loadPlugins().then(() => { if (S.page === 'plugins') render(); });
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
  function statCard(label, value, meta, glyph, tone, bar) {
    return `<div class="card stat ${tone || ''}"><div class="label">${esc(label)}</div><div class="value">${esc(value)}</div><div class="meta">${esc(meta || '')}</div><div class="glyph">${glyph || ''}</div>${bar != null ? `<div class="bar" style="width:${clamp(bar, 0, 100)}%"></div>` : ''}</div>`;
  }
  function emptyState(icon, title, body, action = '') {
    return `<div class="empty"><div class="icon">${icon}</div><h3>${esc(title)}</h3><p>${esc(body)}</p>${action}</div>`;
  }
  function approveRow(a) {
    return `<div class="badge-approval">
      <span class="risk ${esc(a.risk)}">${a.risk === 'destructive' ? '破坏性' : '需确认'}</span>
      <div class="ba-main"><div class="ba-cmd">${esc(a.command)}</div><div class="tiny faint">${esc(a.hostName || '')} · ${esc(a.reason || '')}</div></div>
      <button class="btn sm" data-act="approval-deny" data-id="${a.id}">拒绝</button>
      <button class="btn sm primary" data-act="approval-ok" data-id="${a.id}">批准</button>
    </div>`;
  }

  // ---------------------------------------------------------------- overview
  function liveSection() {
    return `<div class="section">
      <div class="section-head"><h2>实时活动</h2><span class="sub">SSE 事件流 · 最近 60 秒</span><span class="spacer"></span><span class="status-line online"><span class="dot"></span>实时</span></div>
      <div class="card live-card">
        <div class="live-chart-head">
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
          <circle id="liveHead" class="live-head" cx="0" cy="0" r="3.2"/>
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
      <div class="stats stagger">
        ${statCard('服务器', stats.hosts ?? 0, `${online} 台在线`, '▤', '', hostCov)}
        ${statCard('在线率', hostCov + '%', hostCov >= 80 ? '连接健康' : '有主机离线', '◉', hostCov >= 80 ? 'green' : 'amber', hostCov)}
        ${statCard('今日命令', stats.runsToday ?? 0, stats.failedToday ? `失败 ${stats.failedToday} 条` : '暂无失败', '≡', '', failRate > 30 ? 'red' : '')}
        ${statCard('待审批', stats.pending ?? approvals.length, (stats.pending || approvals.length) ? '有操作等待你确认' : '队列为空', '!', (stats.pending || approvals.length) ? 'amber' : 'green', 0)}
      </div>

      ${liveSection()}

      ${approvals.length ? `<div class="section">
        <div class="section-head"><h2>等待审批</h2><span class="sub">破坏性操作先停在这里</span></div>
        <div class="stagger" style="display:flex;flex-direction:column;gap:8px">${approvals.map((a, i) => `<div style="--i:${i}">${approveRow(a)}</div>`).join('')}</div>
      </div>` : ''}

      <div class="section">
        <div class="section-head"><h2>快捷执行</h2><span class="sub">只读诊断直接运行，写操作会请求审批</span><span class="spacer"></span>
          <button class="btn sm ghost" data-act="chat-new">✳ 交给 AI</button>
        </div>
        <div class="card quick">
          <span class="prompt">$</span>
          <select class="select" id="quickHost" style="max-width:190px;height:30px;padding:4px 26px 4px 9px;font-size:11.5px">
            ${hosts.length ? hosts.map((h) => `<option value="${h.id}" ${h.id === quickHost ? 'selected' : ''}>${esc(h.name)}</option>`).join('') : '<option value="">先添加服务器</option>'}
          </select>
          <input id="quickCmd" placeholder="例如：uptime && df -h   （Enter 执行）" autocomplete="off">
          <button class="btn primary" data-act="quick-run" ${hosts.length ? '' : 'disabled'}>执行</button>
        </div>
        ${S.quick.output || S.quick.runId ? `<div class="card" style="margin-top:9px;overflow:hidden">
          <div class="row" style="padding:8px 12px;border-bottom:1px solid var(--line-2)"><span class="small faint">实时输出</span><span id="quickStatus">${S.quick.status ? runStatus(S.quick.status, 0) : ''}</span><span class="spacer"></span><button class="btn sm ghost" data-act="quick-clear" title="关闭输出">✕ 关闭</button></div>
          <pre id="quickOut" class="out-block" style="border-radius:0;max-height:260px">${esc(S.quick.output || '')}</pre>
        </div>` : ''}
      </div>

      <div class="section">
        <div class="section-head"><h2>服务器</h2><span class="sub">${hosts.length} 台 · ${online} 在线</span><span class="spacer"></span>
          <button class="btn sm" data-act="host-add">＋ 添加</button>
          <button class="btn sm ghost" data-act="nav-hosts">全部 →</button>
        </div>
        ${hosts.length ? `<div class="host-grid stagger">${hosts.slice(0, 8).map((h, i) => `<div style="--i:${i}">${hostCard(h)}</div>`).join('')}</div>` :
          `<div class="card">${emptyState('▤', '还没有服务器', '添加第一台服务器，或从 ~/.ssh/config 导入。', '<button class="btn primary sm" data-act="host-add" style="margin-top:6px">添加服务器</button>')}</div>`}
      </div>

      <div class="section">
        <div class="section-head"><h2>最近命令</h2><span class="sub">来自网页、CLI 与 AI</span><span class="spacer"></span>
          <button class="btn sm ghost" data-act="nav-history">查看全部 →</button>
        </div>
        <div class="card" style="overflow:hidden">
          ${runs.length ? `<table class="table"><thead><tr><th>时间</th><th>服务器</th><th>命令</th><th>来源</th><th>风险</th><th>状态</th><th class="num">耗时</th></tr></thead><tbody>
            ${runs.slice(0, 10).map((r) => `<tr class="click" data-act="open-run" data-id="${r.id}">
              <td class="num small muted">${clock(r.startedAt)}</td>
              <td><span class="pill">${esc(r.hostName)}</span></td>
              <td class="mono" style="max-width:320px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(trunc(r.command, 90))}</td>
              <td class="small muted">${esc(r.via)}</td>
              <td>${riskBadge(r.risk)}</td>
              <td>${runStatus(r.status, r.exitCode)}</td>
              <td class="num small muted">${dur(r.durationMs)}</td>
            </tr>`).join('')}
          </tbody></table>` : emptyState('≡', '还没有执行记录', '在快捷执行里运行一条只读命令，或打开终端。')}
        </div>
      </div>
    </div>`;
  }

  function hostCard(h) {
    const online = isOnline(h);
    const tags = (h.tags || []).map((t) => `<span class="pill">${esc(t)}</span>`).join('');
    return `<div class="card host-card">
      <div class="host-top">
        <div style="min-width:0;flex:1">
          <div class="host-name trunc">${esc(h.name)} ${h.readOnly ? '<span class="pill">只读</span>' : ''}</div>
          <div class="host-addr trunc">${esc(h.username)}@${esc(h.addr)}:${h.port}</div>
        </div>
        ${statusLine(h)}
      </div>
      <div class="host-meta">
        ${h.group ? `<span class="pill accent">${esc(h.group)}</span>` : ''}
        ${tags}
        ${h.lastLatencyMs ? `<span class="pill">${h.lastLatencyMs}ms</span>` : ''}
        ${h.jump ? `<span class="pill violet">跳板 ${esc(h.jump)}</span>` : ''}
      </div>
      <div class="host-foot">
        <button class="btn" data-act="host-terminal" data-id="${h.id}">终端</button>
        <button class="btn" data-act="host-detail" data-id="${h.id}">详情</button>
        <button class="btn ghost" data-act="host-check" data-id="${h.id}">检查</button>
        <span class="spacer"></span>
        <button class="btn ghost sm" data-act="host-edit" data-id="${h.id}">编辑</button>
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
      <div class="row wrap" style="margin-bottom:14px">
        <div class="searchbox" style="width:260px"><span class="si">⌕</span><input id="hostSearch" value="${esc(S.hostQuery || '')}" placeholder="搜索名称、地址、标签…"></div>
        <span class="spacer"></span>
        <button class="btn sm" data-act="host-check-all">检查全部</button>
        <button class="btn sm" data-act="import-ssh">从 SSH config 导入</button>
        <button class="btn sm primary" data-act="host-add">＋ 添加服务器</button>
      </div>
      <div class="row small muted" style="margin-bottom:10px">
        <span>${hosts.length} 台服务器</span><span>·</span><span>${online} 在线</span>
        ${S.state?.server?.readOnly ? '<span class="pill amber">全局只读</span>' : ''}
      </div>
      ${filtered.length ? `<div class="host-grid stagger">${filtered.map((h, i) => `<div style="--i:${i}">${hostCard(h)}</div>`).join('')}</div>` :
        `<div class="card">${emptyState('▤', q ? '没有匹配的服务器' : '还没有服务器', q ? '换个关键词试试。' : '添加服务器后即可执行命令、打开终端，或让 AI 管理。', q ? '' : '<button class="btn primary sm" data-act="host-add" style="margin-top:6px">添加服务器</button>')}</div>`}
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
    const sync = () => {
      const v = form.authType.value;
      $('.auth-password', form).style.display = v === 'password' ? '' : 'none';
      $('.auth-key', form).style.display = v === 'key' ? '' : 'none';
    };
    form.authType.addEventListener('change', sync);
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
    const dark = window.asshTheme?.get() === 'dark';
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
      <div class="card hist-list">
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
      <div class="card hist-detail">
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
      <div class="card chat-shell">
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
            <div class="composer-box">
              <textarea id="chatInput" placeholder="${hosts.length ? '例如：检查 web1 的磁盘，找出占用最大的目录，并给出清理建议' : '先添加服务器，再来问 AI'}" rows="1"></textarea>
              <button class="btn primary" data-act="chat-send" ${S.chat.sending ? 'disabled' : ''}>${S.chat.sending ? '<span class="spinner"></span>' : '发送'}</button>
            </div>
            <div class="composer-hint"><span>Enter 发送 · Shift+Enter 换行</span><span id="chatMasked">${S.chat.masked ? `已脱敏 ${S.chat.masked} 处` : ''}</span><span class="spacer"></span><span>工具调用会显示在这里，破坏性操作需要审批</span></div>
          </div>
        </div>
      </div>
    </div>`;
  }
  function chatSessionsHTML() {
    return S.chat.sessions.length ? S.chat.sessions.map((s) => `<div class="session ${s.id === S.chat.id ? 'on' : ''}" data-act="chat-select" data-id="${s.id}">
      <span>${esc(s.title || '未命名对话')}</span><button class="x" data-act="chat-delete" data-id="${s.id}" title="删除">✕</button>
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
  async function sendChat(textArg) {
    if (S.chat.sending) return;
    const ta = $('#chatInput');
    const text = (textArg || ta?.value || '').trim();
    if (!text) return;
    if (!S.state?.aiConfigured) { toast('AI 未配置', '请在「设置 → AI」填写协议、地址与模型。', 'warn'); navigate('settings'); return; }
    if (ta) ta.value = '';
    S.chat.sending = true;
    S.chat.streaming = { text: '', steps: [] };
    S.chat.masked = 0;
    S.chat.msgs.push({ role: 'user', content: text, id: Date.now() });
    renderChatMessages();
    const send = $('#chatInput') ? null : null;
    const btn = $('[data-act="chat-send"]'); if (btn) btn.disabled = true;
    try {
      const res = await api('/chat', { method: 'POST', body: { sessionId: S.chat.id, message: text, hostIds: S.chat.selectedHosts || [] } });
      const steps = S.chat.streaming?.steps || [];
      if (res.sessionId) S.chat.id = res.sessionId;
      S.chat.msgs.push({ role: 'assistant', content: res.message || '', metaJson: JSON.stringify({ steps }), id: Date.now() + 1 });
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
      S.chat.streaming = null;
      S.chat.msgs.push({ role: 'assistant', content: '✗ ' + e.message, id: Date.now() + 1 });
      renderChatMessages();
      toast('AI 请求失败', e.message, 'err');
    }
  }

  // ---------------------------------------------------------------- insights
  function viewInsights() {
    const hosts = S.state?.hosts || [];
    if (!hosts.length) return `<div class="page-enter"><div class="card">${emptyState('◔', '还没有可观察的服务器', '添加服务器后，可以一次采集全部主机的负载、内存与磁盘。', '<button class="btn primary sm" data-act="host-add" style="margin-top:6px">添加服务器</button>')}</div></div>`;
    const loaded = hosts.filter((h) => S.probes[h.id]).length;
    return `<div class="page-enter">
      <div class="row wrap" style="margin-bottom:13px">
        <span class="small muted">${loaded}/${hosts.length} 台已采集</span>
        ${loaded ? '' : '<span class="pill amber">尚未采集</span>'}
        <span class="spacer"></span>
        <button class="btn sm" data-act="probe-all">采集全部</button>
        <button class="btn sm ghost" data-act="refresh">刷新页面</button>
      </div>
      <div class="insight-grid stagger">
        ${hosts.map((h, i) => { const p = S.probes[h.id]; return `<div style="--i:${i}"><div class="card metric">
          <div class="metric-head">
            <span class="name">${esc(h.name)}</span>${statusLine(h)}
            <span class="spacer"></span>
            <button class="btn sm ghost" data-act="probe-one" data-id="${h.id}">${p ? '刷新' : '采集'}</button>
          </div>
          ${p ? `
            <div class="small faint" style="margin-bottom:7px">${esc(trunc(p.os || '', 48))} · ${esc(p.uptime || '')}</div>
            <div class="metric-row"><span style="width:32px">负载</span><span class="mono small">${(p.load1 ?? 0).toFixed(2)} / ${p.cpus || '?'} 核</span><span class="spacer"></span><span class="faint small">${p.load1 > (p.cpus || 1) ? '偏高' : '正常'}</span></div>
            <div class="metric-row"><span style="width:32px">内存</span><div class="metric-bar ${p.memPercent > 85 ? 'red' : p.memPercent > 65 ? 'amber' : 'green'}"><i style="width:${pct(p.memPercent)}%"></i></div><span class="mono small">${pct(p.memPercent).toFixed(0)}%</span></div>
            <div class="metric-row"><span style="width:32px">磁盘</span><div class="metric-bar ${p.diskPercent > 85 ? 'red' : p.diskPercent > 65 ? 'amber' : 'green'}"><i style="width:${pct(p.diskPercent)}%"></i></div><span class="mono small">${pct(p.diskPercent).toFixed(0)}%</span></div>
            <dl class="kv" style="margin-top:11px;padding-top:9px;border-top:1px solid var(--line-2)">
              <dt>内存</dt><dd>${bytes(p.memUsed)} / ${bytes(p.memTotal)}</dd>
              <dt>磁盘</dt><dd>${bytes(p.diskUsed)} / ${bytes(p.diskTotal)}</dd>
              <dt>IP</dt><dd class="mono small">${esc(trunc((p.ips || []).join(', '), 34))}</dd>
              <dt>能力</dt><dd>${p.hasDocker ? '<span class="pill">docker</span> ' : ''}${p.hasSystemd ? '<span class="pill">systemd</span>' : ''}${!p.hasDocker && !p.hasSystemd ? '—' : ''}</dd>
            </dl>` : `<div class="callout" style="margin-top:2px">还没有这台服务器的数据。<button class="btn sm" data-act="probe-one" data-id="${h.id}" style="margin-top:7px">立即采集</button></div>`}
        </div></div>`; }).join('')}
      </div>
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
  async function loadPlugins() {
    try { S.plugins = await api('/plugins'); } catch (e) { toast('读取插件失败', e.message, 'err'); S.plugins = { plugins: [], recipes: [], dir: '' }; }
  }
  function viewPlugins() {
    const data = S.plugins || { plugins: [], recipes: [], dir: '' };
    const recipes = data.recipes || [];
    const plugins = data.plugins || [];
    return `<div class="page-enter">
      <div class="callout" style="margin-bottom:14px">内置运维配方随 assh 提供，零配置可用；插件是本地子进程，通过 JSON-RPC 暴露工具。目录：<span class="code-inline">${esc(data.dir || '~/.assh/plugins')}</span></div>
      <div class="section-head"><h2>内置配方</h2><span class="sub">一键执行常见诊断</span><span class="spacer"></span><span class="pill accent">${recipes.length} 个</span></div>
      <div class="host-grid stagger" style="margin-bottom:22px">
        ${recipes.map((r, i) => `<div style="--i:${i}"><div class="card card-pad" style="height:100%;display:flex;flex-direction:column">
          <div class="row"><span style="font-weight:600">${esc(r.name)}</span><span class="spacer"></span>${riskBadge(r.risk)}</div>
          <p class="small muted" style="margin:6px 0 10px;flex:1">${esc(r.description)}</p>
          <div class="row wrap"><span class="pill">${(r.tags || []).map(esc).join(' · ')}</span><span class="spacer"></span><button class="btn sm" data-act="recipe-run" data-name="${esc(r.name)}" data-command="${esc(r.command)}">运行</button></div>
        </div></div>`).join('')}
      </div>
      <div class="section-head"><h2>已安装插件</h2><span class="sub">本地进程，权限与 assh 相同</span><span class="spacer"></span><button class="btn sm ghost" data-act="plugins-reload">重新扫描</button></div>
      ${plugins.length ? `<div class="table" style="border:1px solid var(--line);border-radius:14px;overflow:hidden">
        <table class="table"><thead><tr><th>插件</th><th>版本</th><th>工具</th><th>状态</th><th></th></tr></thead><tbody>
        ${plugins.map((p) => `<tr>
          <td><div style="font-weight:600">${esc(p.name)}</div><div class="small muted">${esc(p.description || '')}${p.error ? ` · <span style="color:var(--red)">${esc(p.error)}</span>` : ''}</div></td>
          <td class="mono small">${esc(p.version || '—')}</td>
          <td>${(p.tools || []).map((t) => `<button class="btn sm ghost" style="height:22px;padding:0 7px;font-size:10.5px;border:1px solid var(--line)" title="${esc(t.description || '')} · 风险 ${esc(t.risk || 'safe')}" data-act="plugin-tool" data-id="${esc(p.id)}" data-tool="${esc(t.name)}" data-plugin="${esc(p.name)}">${esc(t.name)}</button>`).join(' ') || '<span class="muted small">无工具</span>'}</td>
          <td>${p.enabled ? '<span class="pill green"><span class="dot"></span>启用</span>' : '<span class="pill">停用</span>'}</td>
          <td><button class="btn sm ghost" data-act="plugin-toggle" data-id="${esc(p.id)}" data-enabled="${p.enabled ? '0' : '1'}">${p.enabled ? '停用' : '启用'}</button></td>
        </tr>`).join('')}
        </tbody></table></div>` : `<div class="card">${emptyState('⬡', '还没有安装插件', '把插件目录放进 ~/.assh/plugins/<id>/，其中包含 plugin.json 与可执行文件。', '<a class="btn sm" style="margin-top:6px" href="https://github.com" target="_blank">查看协议</a>')}</div>`}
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
    try { S.masking = await api('/masking'); } catch (e) { toast('读取脱敏设置失败', e.message, 'err'); }
  }
  function viewMasking() {
    const data = S.masking;
    if (!data) return '<div class="page-enter"><div class="card card-pad"><div class="spinner"></div></div></div>';
    const o = data.options || {};
    const words = (o.words || []).join('\n');
    const allow = (o.allow || []).join('\n');
    const rules = (o.rules || []).map((r) => `${r.kind}=${r.regex}`).join('\n');
    return `<div class="page-enter">
      <div class="callout" style="margin-bottom:14px"><b>真实凭据永不离开这台机器。</b> 在发往 AI 之前，密码、令牌、私钥、邮箱、手机号等会被替换为 <span class="code-inline">{{KIND_XXXX}}</span> 占位符；映射使用本地密钥加密保存，模型回复里的占位符在显示前恢复。本机已保存 <b>${data.masked || 0}</b> 个映射。</div>
      <div class="settings-grid">
        <form class="card card-pad" data-form="masking">
          <div class="section-head"><h2>脱敏规则</h2><span class="spacer"></span><label class="check"><span class="switch"><input type="checkbox" name="enabled" ${o.enabled !== false ? 'checked' : ''}><i></i></span></label></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">密钥与令牌</div><div class="sr-desc">私钥、JWT、云厂商密钥、GitHub/OpenAI/Anthropic 令牌、password= / api_key: 赋值</div></div><label class="switch"><input type="checkbox" name="secrets" ${o.secrets !== false ? 'checked' : ''}><i></i></label></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">个人数据</div><div class="sr-desc">邮箱、手机号、身份证号、银行卡、UUID</div></div><label class="switch"><input type="checkbox" name="personal" ${o.personal !== false ? 'checked' : ''}><i></i></label></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">内网 IP</div><div class="sr-desc">把 IPv4 地址也视作敏感信息</div></div><label class="switch"><input type="checkbox" name="hostnames" ${o.hostnames ? 'checked' : ''}><i></i></label></div>
          <div class="grid2" style="margin-top:14px">
            <div class="field"><label>自定义敏感词（每行一个）</label><textarea class="textarea" name="words" placeholder="项目代号&#10;客户名称">${esc(words)}</textarea></div>
            <div class="field"><label>白名单（不脱敏）</label><textarea class="textarea" name="allow" placeholder="admin@example.com">${esc(allow)}</textarea></div>
          </div>
          <div class="field" style="margin-top:12px"><label>自定义规则（每行 <span class="code-inline">KIND=正则</span>）</label><textarea class="textarea" name="rules" placeholder="TENANT=acme-[0-9]{6}">${esc(rules)}</textarea><div class="hint">规则区分大小写；KIND 会成为占位符前缀。</div></div>
          <div class="row wrap" style="gap:18px;margin-top:12px">
            <label class="check"><input type="checkbox" name="wordsAnyCase" ${o.wordsAnyCase !== false ? 'checked' : ''}>敏感词忽略大小写</label>
            <label class="check"><input type="checkbox" name="wordsWhole" ${o.wordsWhole ? 'checked' : ''}>仅匹配完整单词</label>
          </div>
          <div class="row" style="margin-top:15px"><span class="spacer"></span><button type="submit" class="btn primary">保存设置</button></div>
        </form>
        <div style="display:flex;flex-direction:column;gap:12px">
          <div class="card card-pad">
            <div class="section-head"><h2>实时预览</h2><span class="spacer"></span><button class="btn sm" data-act="mask-preview">预览</button></div>
            <textarea class="textarea" id="maskPreviewIn" rows="5" style="margin-bottom:9px">服务器密码是 password=Hunter2!，邮箱 alice@example.com，令牌 sk-proj-AbCdEfGhIjKlMnOpQrStUv。</textarea>
            <div class="mask-preview" id="maskPreviewOut">点击“预览”查看脱敏结果。</div>
            <div class="small faint" id="maskPreviewHits" style="margin-top:7px"></div>
          </div>
          <div class="card card-pad">
            <div class="section-head"><h2>这些内容不会上传</h2></div>
            <ul class="small muted" style="margin:0;padding-left:18px;line-height:1.8">
              <li>服务器密码、私钥口令、AI API Key</li>
              <li>私钥全文、JWT、云厂商访问密钥</li>
              <li>邮箱、手机号、身份证、银行卡</li>
              <li>你指定的项目代号、客户名称</li>
            </ul>
            <div class="divider"></div>
            <div class="small faint">占位符是确定性的：同一个密码永远是同一个占位符，因此对话可读且可缓存，但无法反推出原值。</div>
          </div>
        </div>
      </div>
    </div>`;
  }

  // ---------------------------------------------------------------- settings
  async function loadSettings() {
    try { S.settings = await api('/settings'); } catch (_) { S.settings = null; }
  }
  function viewSettings() {
    const ai = S.state?.ai || {};
    const st = S.settings || {};
    const model = ai.model || '';
    return `<div class="page-enter settings-grid">
      <div style="display:flex;flex-direction:column;gap:14px">
        <form class="card card-pad" data-form="ai">
          <div class="section-head"><h2>AI 提供商</h2><span class="sub">OpenAI 兼容或 Anthropic Messages</span><span class="spacer"></span>${S.state?.aiConfigured ? '<span class="pill green"><span class="dot"></span>已配置</span>' : '<span class="pill amber">未配置</span>'}</div>
          <div class="grid2">
            <div class="field"><label>协议</label><select class="select" name="protocol">
              <option value="openai" ${ai.protocol !== 'anthropic' ? 'selected' : ''}>OpenAI 兼容</option>
              <option value="anthropic" ${ai.protocol === 'anthropic' ? 'selected' : ''}>Anthropic Messages</option>
            </select></div>
            <div class="field"><label>模型</label><input class="input" name="model" value="${esc(model)}" placeholder="gpt-4.1 / claude-sonnet-4"></div>
            <div class="field"><label>接口地址</label><input class="input" name="baseUrl" value="${esc(ai.baseUrl || '')}" placeholder="https://api.openai.com/v1"><div class="hint">留空使用官方地址；可填自建网关</div></div>
            <div class="field"><label>API Key ${ai.apiKeySet ? '（已保存）' : ''}</label><input class="input" type="password" name="apiKey" autocomplete="new-password" placeholder="${ai.apiKeySet ? '已保存 ' + esc(ai.apiKeyHint || '') + '，留空不变' : 'sk-…'}"></div>
            <div class="field"><label>温度</label><input class="input" name="temperature" type="number" min="0" max="2" step="0.05" value="${ai.temperature ?? 0.2}"></div>
            <div class="field"><label>最大输出 tokens</label><input class="input" name="maxTokens" type="number" min="256" max="32768" step="128" value="${ai.maxTokens ?? 4096}"></div>
          </div>
          <div class="field" style="margin-top:12px"><label>附加系统提示词</label><textarea class="textarea" name="systemPrompt" rows="3" placeholder="例如：所有生产环境变更前先检查备份。">${esc(ai.systemPrompt || '')}</textarea></div>
          <div class="row" style="margin-top:14px"><span class="small faint">密钥加密保存在本机，接口只返回掩码提示。</span><span class="spacer"></span><button type="submit" class="btn primary">保存</button></div>
        </form>

        <form class="card card-pad" data-form="security">
          <div class="section-head"><h2>安全与审批</h2></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">全局只读模式</div><div class="sr-desc">所有人（包括 AI）只能执行只读诊断命令，写操作一律拒绝。</div></div><label class="switch"><input type="checkbox" name="readOnlyAll" ${st.readOnlyAll ? 'checked' : ''}><i></i></label></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">启用脱敏</div><div class="sr-desc">AI 请求始终强制脱敏密钥与凭据，此项控制个人数据与自定义词。</div></div><label class="switch"><input type="checkbox" name="maskEnabled" ${st.maskEnabled !== false ? 'checked' : ''}><i></i></label></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">破坏性操作审批</div><div class="sr-desc">删除、重启、停止服务、清库等命令必须由人批准。</div></div><span class="pill green">始终开启</span></div>
          <div class="setting-row"><div class="sr-main"><div class="sr-title">访问令牌</div><div class="sr-desc">${st.authRequired ? 'API 与网页需要本地 256 位令牌。' : '<span style="color:var(--red)">令牌已关闭，仅建议在本机回环地址使用。</span>'}</div></div><span class="pill ${st.authRequired ? 'green' : 'amber'}">${st.authRequired ? '已启用' : '已关闭'}</span></div>
          <div class="row" style="margin-top:14px"><span class="spacer"></span><button type="submit" class="btn primary">保存</button></div>
        </form>

        <div class="card card-pad">
          <div class="section-head"><h2>给 AI Agent 的接口</h2><span class="sub">CLI 与 MCP 共用同一套策略</span></div>
          <div class="callout" style="margin-bottom:10px">MCP（stdio）：<span class="code-inline">assh mcp</span> · 工具：list_hosts / probe_host / run_command / read_file / list_dir / service_action / get_history</div>
          <pre class="mask-preview" style="min-height:0;margin:0">{
  "mcpServers": {
    "assh": { "command": "assh", "args": ["mcp"] }
  }
}</pre>
          <div class="divider"></div>
          <div class="small muted">CLI 示例</div>
          <pre class="mask-preview" style="min-height:0;margin:7px 0 0">assh host ls
assh run web1 "df -h"
assh chat "检查所有服务器的磁盘并给出清理建议"</pre>
        </div>
      </div>

      <div style="display:flex;flex-direction:column;gap:14px">
        <div class="card card-pad">
          <div class="section-head"><h2>本机数据</h2></div>
          <dl class="kv" style="gap:8px 14px">
            <dt>版本</dt><dd>${esc(st.version || S.state?.server?.version || '')}</dd>
            <dt>数据目录</dt><dd class="mono small" style="word-break:break-all">${esc(st.dataDir || '~/.assh')}</dd>
            <dt>脱敏映射</dt><dd>${st.maskedCount ?? 0} 条</dd>
            <dt>服务器</dt><dd>${S.state?.stats?.hosts ?? 0} 台</dd>
            <dt>启动于</dt><dd>${S.state?.server?.started ? new Date(S.state.server.started).toLocaleString('zh-CN') : '—'}</dd>
          </dl>
          <div class="divider"></div>
          <div class="row wrap">
            <a class="btn sm" href="/api/export" download>导出数据（不含凭据）</a>
            <button class="btn sm ghost" data-act="copy" data-copy="assh mcp">复制 MCP 命令</button>
          </div>
        </div>
        <div class="card card-pad">
          <div class="section-head"><h2>快捷键</h2></div>
          <dl class="kv">
            <dt><span class="code-inline">⌘K</span></dt><dd>命令面板</dd>
            <dt><span class="code-inline">⌘↵</span></dt><dd>在对话中发送</dd>
            <dt><span class="code-inline">Esc</span></dt><dd>关闭弹层</dd>
          </dl>
        </div>
        <div class="card card-pad">
          <div class="section-head"><h2>关于</h2></div>
          <p class="small muted" style="margin:0">assh 是本地优先的 SSH 运维台。凭据只留在本机，浏览器与 AI 都拿不到明文；所有命令都先经过风险分类与脱敏。界面与动效致敬 magpie（MIT）。</p>
        </div>
      </div>
    </div>`;
  }

  // ---------------------------------------------------------------- approvals
  function openApprovalModal(a) {
    openModal(`
      <div class="modal-head"><div><h2>需要你的批准</h2><div class="sub">${esc(a.hostName || '')} · ${esc(a.actor || 'human')}</div></div><span class="spacer"></span>${riskBadge(a.risk)}<button class="icon-btn tiny" data-close aria-label="关闭">✕</button></div>
      <div class="modal-body">
        <div class="callout ${a.risk === 'destructive' ? 'danger' : 'warn'}"><b>${esc(a.reason || '该命令可能修改服务器状态')}</b><br>AI 或浏览器发起的写操作会停在这里，直到你明确批准。</div>
        <div style="margin-top:12px" class="field"><label>将要执行的命令</label><pre class="out-block" style="max-height:200px">${esc(a.command)}</pre></div>
      </div>
      <div class="modal-foot"><button class="btn ghost" data-close>稍后处理</button><span class="spacer"></span><button class="btn" data-act="approval-deny" data-id="${a.id}">拒绝</button><button class="btn primary" data-act="approval-ok" data-id="${a.id}">批准并执行</button></div>`);
  }
  async function decideApproval(id, ok) {
    try {
      const res = await api(`/approvals/${id}/${ok ? 'approve' : 'deny'}`, { method: 'POST', body: {} });
      toast(ok ? '已批准' : '已拒绝', '', ok ? 'ok' : 'warn');
      S.approvals = S.approvals.filter((a) => a.id !== id);
      if (S.chat.pendingApproval?.id === id) S.chat.pendingApproval = null;
      closeModal();
      if (S.page === 'chat') renderChatMessages();
      if (ok && res && res.runId) {
        S.quick = { hostId: S.quick.hostId, output: '', runId: res.runId, status: '' };
      }
      await refreshState(true);
      if (S.page === 'overview' || S.page === 'hosts') render();
      if (S.drawer) loadDrawer();
    } catch (e) { toast('审批失败', e.message, 'err'); }
  }

  // ---------------------------------------------------------------- palette
  function paletteItems() {
    const items = Object.entries(PAGES).map(([k, v]) => ({ icon: '→', label: v.title, desc: '页面', run: () => navigate(k) }));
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
    } catch (e) { toast('保存失败', e.message, 'err'); }
  }

  async function saveSecurity(form) {
    const fd = new FormData(form);
    try {
      await api('/settings', { method: 'PUT', body: { readOnlyAll: fd.get('readOnlyAll') != null, maskEnabled: fd.get('maskEnabled') != null } });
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
    'nav-history': () => navigate('history'),
    refresh: async () => { await refreshState(false); render(); },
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
    'plugin-toggle': async (el) => {
      try {
        await api(`/plugins/${encodeURIComponent(el.dataset.id)}/toggle`, { method: 'POST', body: { enabled: el.dataset.enabled === '1' } });
        await loadPlugins(); render();
      } catch (e) { toast('操作失败', e.message, 'err'); }
    },
    'recipe-run': (el) => openRecipe(el.dataset.name, el.dataset.command),
    'plugin-tool': (el) => openPluginTool(el.dataset.id, el.dataset.tool, el.dataset.plugin),
    'mask-preview': previewMasking,
    'approval-ok': (el) => decideApproval(el.dataset.id, true),
    'approval-deny': (el) => decideApproval(el.dataset.id, false),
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
  async function route() {
    if (routing) return;
    routing = true;
    // A page change is a context switch. Do not leave a drawer, dialog or
    // palette floating above the new page: from the user's point of view that
    // looks like a window that cannot be closed.
    closePalette();
    closeModal();
    closeDrawer();
    const prevPage = S.page;
    const { page, arg } = parseHash();
    // xterm owns a detached DOM node; do not keep a dead terminal around when
    // the user leaves the page. Reconnect is explicit and fast.
    if (prevPage === 'terminal' && (page !== 'terminal' || (arg && arg !== S.terminalHost))) disposeTerminal();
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
      } else if (page === 'masking') {
        if (!S.masking) await loadMasking();
      } else if (page === 'settings') {
        if (!S.settings) await loadSettings();
      }
    } catch (e) {
      toast('加载失败', e.message, 'err');
    }
    routing = false;
    render();
    if (page !== prevPage) wagLogo();
    if (page === 'terminal' && arg && !term) setTimeout(() => mountTerminal(arg), 30);
  }

  function syncNav() {
    $$('#nav .nav-item').forEach((b) => b.classList.toggle('on', b.dataset.page === S.page));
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
    if (S.page === 'settings') loadSettings().then(() => { /* no-op */ });
    if (S.page === 'overview') { seedLive(); paintLive(); }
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

    document.addEventListener('submit', (e) => {
      const form = e.target.closest('form[data-form]');
      if (!form) return;
      e.preventDefault();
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
      } else if (t.id === 'chatInput') {
        autoGrow(t);
      } else if (t.id === 'paletteInput') {
        S.palette.idx = 0;
        renderPalette(t.value);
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
        if (document.body.classList.contains('menu')) document.body.classList.remove('menu');
        return;
      }
      if (t(e, 'paletteInput')) {
        if (e.key === 'ArrowDown') { e.preventDefault(); S.palette.idx = Math.min(S.palette.items.length - 1, S.palette.idx + 1); renderPalette($('#paletteInput').value); }
        else if (e.key === 'ArrowUp') { e.preventDefault(); S.palette.idx = Math.max(0, S.palette.idx - 1); renderPalette($('#paletteInput').value); }
        else if (e.key === 'Enter') { e.preventDefault(); runPaletteItem(S.palette.idx); }
        return;
      }
      if (t(e, 'chatInput')) {
        if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); sendChat(); }
        else if (e.key === 'Enter' && mod) { e.preventDefault(); sendChat(); }
        return;
      }
      if (t(e, 'quickCmd') && e.key === 'Enter') { e.preventDefault(); ACTIONS['quick-run'](); return; }
    });

    $('#themeBtn')?.addEventListener('click', () => { window.asshTheme?.toggle(); syncThemeButton(); });
    $('#brandLogo')?.addEventListener('mouseenter', wagLogo);
    $('#nav')?.addEventListener('click', (e) => {
      const b = e.target.closest('.nav-item[data-page]');
      if (!b) return;
      document.body.classList.remove('menu');
      navigate(b.dataset.page);
    });
    $('#paletteBtn')?.addEventListener('click', () => { if (S.palette.open) closePalette(); else openPalette(); });
    $('#menuBtn')?.addEventListener('click', () => document.body.classList.toggle('menu'));
    $('#activityBtn')?.addEventListener('click', () => setActivity(!S.activityOpen));
    $('#activityBtnFoot')?.addEventListener('click', () => { setActivity(true); });
    $('#activityClose')?.addEventListener('click', () => setActivity(false));
    $('#palette')?.addEventListener('mousedown', (e) => { if (e.target.id === 'palette') closePalette(); });
    window.addEventListener('hashchange', route);
    window.addEventListener('beforeunload', () => disposeTerminal());
  }

  function t(e, id) { return e.target && e.target.id === id; }

  // ---------------------------------------------------------------- boot
  async function boot() {
    bindGlobal();
    syncThemeButton();
    startLive();
    setTimeout(() => wagLogo(), 650);
    const savedActivity = localStorage.getItem('assh.activity');
    const wide = window.innerWidth > 1240;
    setActivity(savedActivity == null ? wide : savedActivity === '1');
    connectEvents();
    await refreshState(false);
    // Prefetch chat sessions quietly so the sidebar is warm.
    loadSessions();
    await route();
    if (!(S.state?.hosts || []).length && S.page === 'overview') {
      // First run: open the add-host sheet once, so the tool never feels empty.
      setTimeout(() => { if (!S.state?.hosts?.length) openHostForm(); }, 550);
    }
  }

  // persist activity rail state
  const _setActivity = setActivity;
  setActivity = function (open) {
    _setActivity(open);
    localStorage.setItem('assh.activity', open ? '1' : '0');
  };

  boot();
})();
