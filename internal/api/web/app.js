const AUTH_TOKEN = (document.querySelector('meta[name="auth-token"]') || {}).content || '';
{
  const _fetch = window.fetch.bind(window);
  window.fetch = (input, init) => {
    const url = typeof input === 'string' ? input : (input && input.url) || '';
    if (!url || !url.startsWith('/api/')) return _fetch(input, init);
    const headers = new Headers((init && init.headers) || {});
    if (AUTH_TOKEN) headers.set('X-Auth-Token', AUTH_TOKEN);
    return _fetch(url, Object.assign({}, init || {}, { headers }))
      .then((resp) => {
        if (resp.status === 401) { location.reload(); throw new Error('未授权，刷新中'); }
        return resp;
      });
  };
}
const $ = (s) => document.querySelector(s);
const $$ = (s) => document.querySelectorAll(s);
const logEl = $('#log'), statusText = $('#status-text'), logStatus = $('#log-status');
const cmdInput = $('#cmd-input'), btnSend = $('#btn-send');
const pageTitle = $('#page-title'), titleTag = $('#title-tag');

/* ========== 视图路由（对应 MainViewModel 的 IsHome/IsDownload/... + Esc 回主页） ========== */
const viewTitles = { launch: '启动', download: '下载', settings: '设置', about: '关于', select: '版本选择', vsettings: '版本设置' };
let currentView = 'launch';

function showView(name) {
  currentView = name;
  $$('.view').forEach((v) => v.classList.toggle('current', v.id === 'view-' + name));
  $$('.pcl.nav').forEach((t) => t.classList.toggle('current', t.dataset.view === name));
  pageTitle.textContent = viewTitles[name] || '启动';
  titleTag.style.display = name === 'launch' ? '' : 'none';
  if (name === 'select') loadInstances();
  if (name === 'vsettings') { loadConfigForm(); loadProperties(); }
  if (name === 'download' && !downloadLoaded) loadVersions();
}
$$('.pcl.nav').forEach((t) => t.addEventListener('click', () => showView(t.dataset.view)));
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') showView('launch'); });
$('#btn-versions').addEventListener('click', () => showView('select'));
$('#btn-vsettings').addEventListener('click', () => showView('vsettings'));
$('#sel-goto-vsettings').addEventListener('click', () => showView('vsettings'));
$('#sel-goto-download').addEventListener('click', () => showView('download'));

/* ========== 状态轮询 ========== */
let lastConfig = null;
async function refreshStatus() {
  try {
    const r = await fetch('/api/status');
    if (!r.ok) throw new Error(r.status);
    const d = await r.json();
    lastConfig = d.config;
    const running = d.status === 'running';
    const stopped = d.status === 'stopped';

    $('#server-name').textContent = d.config.name || d.config.jar || 'server.jar';
    $('#server-sub').textContent = `${d.config.jar || 'server.jar'} · ${d.config.maxRamMb} MiB`;
    $('#sel-current').textContent = d.config.name || d.config.jar || '—';
    $('#st-installdir').textContent = d.config.serverDir || '（当前目录）';

    $('#btn-start').style.display = running ? 'none' : '';
    $('#btn-start').disabled = !stopped;
    $('#btn-stop-big').style.display = running ? '' : 'none';
    $('#btn-stop').style.display = running ? '' : 'none';

    cmdInput.disabled = !running;
    btnSend.disabled = !running;

    const stMap = { stopped: '已停止', starting: '启动中', running: '运行中' };
    logStatus.textContent = stMap[d.status] || d.status;
    if (d.downloadBusy) {
      statusText.textContent = d.downloadText || '正在下载…';
    } else {
      statusText.textContent = running ? `运行中 · PID ${d.pid}` : '就绪';
    }
  } catch (e) {
    statusText.textContent = '守护进程未连接';
    logStatus.textContent = 'offline';
  }
}
refreshStatus();
let statusTimer = setInterval(refreshStatus, 2000);
// 页面不可见时暂停轮询，回来看见再恢复，省电省请求
document.addEventListener('visibilitychange', () => {
  if (document.hidden) {
    clearInterval(statusTimer);
    statusTimer = null;
  } else if (!statusTimer) {
    refreshStatus();
    statusTimer = setInterval(refreshStatus, 2000);
  }
});

$('#btn-start').addEventListener('click', async () => {
  const btn = $('#btn-start');
  btn.disabled = true;
  btn.classList.add('loading');
  statusText.textContent = '正在启动…';
  const r = await fetch('/api/start', { method: 'POST' });
  btn.classList.remove('loading');
  if (!r.ok) {
    const d = await r.json().catch(() => ({}));
    statusText.textContent = '启动失败：' + (d.error || r.status);
  }
  refreshStatus();
});
const doStop = async () => {
  statusText.textContent = '正在停止…';
  await fetch('/api/stop', { method: 'POST' });
  refreshStatus();
};
$('#btn-stop').addEventListener('click', doStop);
$('#btn-stop-big').addEventListener('click', doStop);

/* ========== 控制台命令 ========== */
function sendCommand() {
  const cmd = cmdInput.value.trim();
  if (!cmd) return;
  cmdInput.value = '';
  fetch('/api/command', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ command: cmd }),
  });
}
btnSend.addEventListener('click', sendCommand);
cmdInput.addEventListener('keydown', (e) => { if (e.key === 'Enter') sendCommand(); });

/* ========== 日志滚动 + SSE（rAF 批量写入 + 行数截断，防止日志多时卡顿） ========== */
const resumeBtn = $('#btn-resume');
let follow = true;
logEl.addEventListener('scroll', () => {
  const atBottom = logEl.scrollTop + logEl.clientHeight >= logEl.scrollHeight - 24;
  follow = atBottom;
  resumeBtn.style.display = atBottom ? 'none' : '';
});
resumeBtn.addEventListener('click', () => {
  follow = true;
  resumeBtn.style.display = 'none';
  logEl.scrollTop = logEl.scrollHeight;
});
const logBuf = [];
const MAX_LOG_LINES = 2000;
let logFlushPending = false;
function flushLog() {
  logFlushPending = false;
  if (!logBuf.length) return;
  const text = logBuf.join('');
  logBuf.length = 0;
  logEl.textContent += text;
  // 超过上限截断，避免 DOM 无限增长
  let lines = null;
  if (logEl.textContent.length > 400000) {
    lines = logEl.textContent.split('\n');
    if (lines.length > MAX_LOG_LINES) {
      logEl.textContent = lines.slice(-MAX_LOG_LINES).join('\n');
    }
  }
  if (follow) logEl.scrollTop = logEl.scrollHeight;
}
function appendLog(text) {
  logBuf.push(text);
  if (!logFlushPending) {
    logFlushPending = true;
    requestAnimationFrame(flushLog);
  }
}
let es = null;
function connectLogs() {
  es = new EventSource('/api/logs?token=' + encodeURIComponent(AUTH_TOKEN));
  es.addEventListener('history', (e) => {
    logBuf.length = 0;
    logEl.textContent = JSON.parse(e.data);
    if (follow) logEl.scrollTop = logEl.scrollHeight;
  });
  es.onmessage = (e) => appendLog(JSON.parse(e.data) + '\n');
  es.onerror = () => { es.close(); setTimeout(connectLogs, 2000); };
}
connectLogs();

/* ========== 下载页（CreateServerWizard） ========== */
let downloadLoaded = false;
$$('#dl-cats .lb-item').forEach((it) => it.addEventListener('click', () => {
  $$('#dl-cats .lb-item').forEach((x) => x.classList.toggle('selected', x === it));
  const cat = it.dataset.cat;
  $('#dl-list').style.display = cat === 'vanilla' ? '' : 'none';
  $('#dl-community').style.display = (cat === 'modpack' || cat === 'datapack') ? '' : 'none';
  $('#dl-mods').style.display = cat === 'mod' ? '' : 'none';
  if (cat === 'mod') loadMods();
  if (cat === 'modpack' || cat === 'datapack') {
    $('#dl-community-title').textContent = cat === 'modpack' ? '整合包' : '数据包';
  }
}));

async function loadVersions() {
  downloadLoaded = true;
  $('#dl-ver-status').textContent = '正在获取版本列表，请稍候…';
  $('#dl-notice').style.display = 'none';
  try {
    const r = await fetch('/api/versions');
    const d = await r.json().catch(() => ({}));
    if (!r.ok) {
      $('#dl-ver-status').textContent = '';
      $('#dl-notice').style.display = '';
      $('#dl-notice .dl-notice-text').textContent = '获取版本列表失败：' + (d.error || r.status);
      return;
    }
    if (d.groups && d.groups.length) {
      renderVersionGroups(d.groups);
      $('#dl-ver-status').textContent = '';
    } else {
      $('#dl-ver-status').textContent = '';
      $('#dl-notice').style.display = '';
      $('#dl-notice .dl-notice-text').textContent = d.notice || '暂无可用版本。';
    }
  } catch (e) {
    $('#dl-ver-status').textContent = '获取失败，请检查守护进程。';
  }
}

/* ---- 安装详情（选版本 → 填信息 → 下载并创建） ---- */
let dlVersion = null;
function showDlDetail(version) {
  dlVersion = version;
  $('#dl-list').style.display = 'none';
  $('#dl-detail').style.display = '';
  $('#dl-ver-name').textContent = version;
  $('#dl-name').value = version;
  $('#dl-hint').textContent = '';
  const base = (lastConfig && lastConfig.serverDir) || 'servers';
  $('#dl-dir').value = base.replace(/[\\/]+$/, '') + '/' + version;
}
$('#dl-back').addEventListener('click', () => {
  $('#dl-detail').style.display = 'none';
  $('#dl-list').style.display = '';
});
$('#dl-name').addEventListener('input', () => {
  const base = (lastConfig && lastConfig.serverDir) || 'servers';
  const n = $('#dl-name').value.trim() || dlVersion;
  $('#dl-dir').value = base.replace(/[\\/]+$/, '') + '/' + n.replace(/[\\/:*?"<>|]/g, '_');
});
$('#dl-go').addEventListener('click', async () => {
  if (!dlVersion) return;
  const go = $('#dl-go');
  if (!confirm('安装前需同意 Minecraft EULA 才能启动服务端，是否同意并继续？')) return;
  go.disabled = true;
  go.classList.add('loading');
  const r = await fetch('/api/download', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      version: dlVersion,
      name: $('#dl-name').value.trim(),
      autoStart: $('#dl-autostart').checked,
      acceptEula: true,
    }),
  });
  const d = await r.json().catch(() => ({}));
  go.disabled = false;
  go.classList.remove('loading');
  if (r.ok) {
    $('#dl-hint').textContent = '下载已开始，进度见启动页日志与状态栏。';
    showView('launch');
  } else {
    $('#dl-hint').textContent = '启动下载失败：' + (d.error || r.status);
  }
});
$('#dl-refresh').addEventListener('click', loadVersions);

function renderVersionGroups(groups) {
  const box = $('#dl-groups');
  box.innerHTML = '';
  const frag = document.createDocumentFragment();
  groups.forEach((g) => {
    const card = document.createElement('div');
    card.className = 'card dl-group';
    card.innerHTML = `<button class="dl-group-head"><span></span>
      <svg viewBox="0 0 16 16"><path d="M5,3 L11,8 L5,13 Z"/></svg></button>
      <div class="dl-items"></div>`;
    card.querySelector('.dl-group-head span').textContent = g.title;
    const items = card.querySelector('.dl-items');
    const itFrag = document.createDocumentFragment();
    (g.items || []).forEach((v) => {
      const b = document.createElement('button');
      b.className = 'pcl version';
      b.innerHTML = `<span></span>${v.badge ? '<span class="badge"></span>' : ''}<span class="install-hint">安装  ›</span>`;
      b.querySelector('span').textContent = v.version;
      if (v.badge) b.querySelector('.badge').textContent = v.badge;
      b.addEventListener('click', () => showDlDetail(v.version));
      itFrag.appendChild(b);
    });
    items.appendChild(itFrag);
    card.querySelector('.dl-group-head').addEventListener('click', () => card.classList.toggle('open'));
    frag.appendChild(card);
  });
  box.appendChild(frag);
}

/* ========== 模组页（Modrinth 模组管理） ========== */
let modsLoaded = false;

async function loadMods() {
  modsLoaded = true;
  const box = $('#mods-installed');
  try {
    const r = await fetch('/api/mods/list');
    if (!r.ok) throw new Error(r.status);
    const d = await r.json();
    const mods = d.mods || [];
    if (!mods.length) {
      box.innerHTML = '<div class="dim" style="padding:10px">还没有安装模组。右侧搜索后点「安装」。</div>';
      return;
    }
    box.innerHTML = '';
    const frag = document.createDocumentFragment();
    mods.forEach((m) => {
      const it = document.createElement('div');
      it.className = 'mod-installed-item' + (m.enabled ? '' : ' off');
      it.innerHTML = `
        <span class="mod-file" title="${m.file}">${m.file}</span>
        <span class="badge">${m.enabled ? '启用' : '禁用'}</span>
        <span class="mod-size">${fmtSize(m.size)}</span>
        <span class="mod-actions">
          <button class="pcl" data-act="toggle">${m.enabled ? '禁用' : '启用'}</button>
          <button class="pcl danger" data-act="remove">删除</button>
        </span>`;
      it.querySelector('[data-act=toggle]').addEventListener('click', async () => {
        await apiMods('toggle', { file: m.file });
        loadMods();
      });
      it.querySelector('[data-act=remove]').addEventListener('click', async () => {
        if (!confirm('删除模组 ' + m.file + '？')) return;
        await apiMods('remove', { file: m.file });
        loadMods();
      });
      frag.appendChild(it);
    });
    box.appendChild(frag);
  } catch (e) {
    box.innerHTML = '<div class="dim" style="padding:10px">加载失败：' + e + '</div>';
  }
}

async function apiMods(action, body) {
  const r = await fetch('/api/mods/' + action, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body || {}),
  });
  const d = await r.json().catch(() => ({}));
  if (!r.ok) alert('失败：' + (d.error || r.status));
  return d;
}

async function searchMods() {
  const q = $('#mods-q').value.trim();
  if (!q) { $('#mods-q').focus(); return; }
  const mc = $('#mods-mc').value.trim();
  const btn = $('#mods-search-btn');
  const box = $('#mods-results');
  btn.disabled = true;
  btn.classList.add('loading');
  box.innerHTML = '<div class="dim" style="padding:12px">搜索中…</div>';
  try {
    let url = '/api/mods/search?q=' + encodeURIComponent(q);
    if (mc) url += '&mc=' + encodeURIComponent(mc);
    const r = await fetch(url);
    if (!r.ok) throw new Error(r.status);
    const d = await r.json();
    renderModResults(box, d.hits || []);
  } catch (e) {
    box.innerHTML = '<div class="dim" style="padding:12px">搜索失败：' + e + '</div>';
  } finally {
    btn.disabled = false;
    btn.classList.remove('loading');
  }
}

async function modVersions(projectId) {
  const r = await fetch('/api/mods/versions?project_id=' + encodeURIComponent(projectId));
  if (!r.ok) return [];
  const d = await r.json().catch(() => ({}));
  return (d.versions || []).filter((v) => v.server_side !== 'unsupported');
}

function renderModResults(box, hits) {
  if (!hits.length) {
    box.innerHTML = '<div class="dim" style="padding:12px">没有找到匹配的模组。</div>';
    return;
  }
  box.innerHTML = '';
  const frag = document.createDocumentFragment();
  hits.forEach((h) => {
    const it = document.createElement('div');
    it.className = 'mod-item';
    const icon = h.icon_url ? `<img class="mod-icon" src="${h.icon_url}" alt="" loading="lazy">` : '<div class="mod-icon noimg"></div>';
    it.innerHTML = `
      ${icon}
      <div class="mod-info">
        <div class="mod-title"><span class="mod-name">${h.title}</span><span class="badge">${fmtSizeNum(h.downloads)} 下载</span></div>
        <div class="mod-desc">${h.description || ''}</div>
        <div class="mod-vers"><button class="pcl highlight" data-install="${h.id}">安装</button><span class="dim mod-ver-hint">点安装后选版本</span></div>
      </div>`;
    const btn = it.querySelector('[data-install]');
    btn.addEventListener('click', async () => {
      btn.disabled = true;
      btn.classList.add('loading');
      try {
        let vers = (h.versions || []).filter((v) => v.id && v.server_side !== 'unsupported');
        if (!vers.length) vers = await modVersions(h.id);
        if (!vers.length) { alert('该模组没有服务端可用的版本。'); return; }
        let versionId;
        if (vers.length === 1) {
          versionId = vers[0].id;
        } else {
          const mcF = $('#mods-mc').value.trim();
          const sameMc = vers.filter((v) => (v.game_versions || []).includes(mcF));
          const pool = sameMc.length ? sameMc : vers;
          const pick = prompt('选择版本（' + h.title + '）：\n' + pool.slice(0, 8).map((v, i) => (i + 1) + '. ' + v.version_number + (v.game_versions && v.game_versions.length ? ' [MC ' + v.game_versions.slice(-3).join('/') + ']' : '')).join('\n'), '1');
          const idx = parseInt(pick, 10) - 1;
          if (isNaN(idx) || idx < 0 || idx >= pool.length) return;
          versionId = pool[idx].id;
        }
        const d = await apiMods('install', { project_id: h.id, version_id: versionId });
        if (d && d.ok === false) return;
        loadMods();
      } finally {
        btn.disabled = false;
        btn.classList.remove('loading');
      }
    });
    frag.appendChild(it);
  });
  box.appendChild(frag);
}

function fmtSize(n) {
  if (n == null) return '';
  if (n < 1024) return n + ' B';
  if (n < 1048576) return (n / 1024).toFixed(1) + ' KB';
  return (n / 1048576).toFixed(1) + ' MB';
}
function fmtSizeNum(n) {
  if (n == null) return '';
  if (n < 1000) return String(n);
  if (n < 1000000) return (n / 1000).toFixed(1) + 'k';
  return (n / 1000000).toFixed(1) + 'M';
}

$('#mods-search-btn').addEventListener('click', searchMods);
$('#mods-q').addEventListener('keydown', (e) => { if (e.key === 'Enter') searchMods(); });

/* ========== 设置页（PagePanelSettings，偏好存 localStorage） ========== */
const prefs = JSON.parse(localStorage.getItem('pcl-prefs') || '{}');
const THEMES = ['blue', 'green', 'purple', 'pink', 'orange'];
function applyTheme(theme) {
  const t = THEMES.includes(theme) ? theme : 'blue';
  if (t === 'blue') delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = t;
  $$('#theme-swatches .theme-swatch').forEach((b) => b.classList.toggle('selected', b.dataset.theme === t));
}
function applyPrefs() {
  const wrap = prefs.wrapLog !== false;
  logEl.classList.toggle('nowrap', !wrap);
  const fs = prefs.consoleFontSize || 13;
  logEl.style.fontSize = fs + 'px';
  $('#st-wrap').checked = wrap;
  $('#st-fontsize').value = fs;
  $('#st-fontsize-val').textContent = fs;
  $('#st-preview').style.fontSize = fs + 'px';
  $('#st-remember').checked = !!prefs.rememberServer;
  applyTheme(prefs.theme || 'blue');
}
applyPrefs();
$$('#theme-swatches .theme-swatch').forEach((b) => b.addEventListener('click', () => {
  prefs.theme = b.dataset.theme;
  localStorage.setItem('pcl-prefs', JSON.stringify(prefs));
  applyTheme(prefs.theme);
  $('#st-notice').textContent = '主题色已切换。';
}));
$$('#st-cats .lb-item').forEach((it) => it.addEventListener('click', () => {
  $$('#st-cats .lb-item').forEach((x) => x.classList.toggle('selected', x === it));
  $('#st-general').style.display = it.dataset.sec === 'general' ? '' : 'none';
  $('#st-appearance').style.display = it.dataset.sec === 'appearance' ? '' : 'none';
  $('#st-console').style.display = it.dataset.sec === 'console' ? '' : 'none';
}));
$('#st-fontsize').addEventListener('input', () => {
  $('#st-fontsize-val').textContent = $('#st-fontsize').value;
  $('#st-preview').style.fontSize = $('#st-fontsize').value + 'px';
});
$('#st-save').addEventListener('click', () => {
  prefs.wrapLog = $('#st-wrap').checked;
  prefs.consoleFontSize = parseInt($('#st-fontsize').value, 10);
  prefs.rememberServer = $('#st-remember').checked;
  localStorage.setItem('pcl-prefs', JSON.stringify(prefs));
  applyPrefs();
  $('#st-notice').textContent = '设置已保存。';
});
$('#st-reset').addEventListener('click', () => {
  localStorage.removeItem('pcl-prefs');
  Object.keys(prefs).forEach((k) => delete prefs[k]);
  applyPrefs();
  $('#st-notice').textContent = '已恢复默认。';
});

/* ========== 版本选择页（PageSelect） ========== */
let allInstances = [];
async function loadInstances() {
  try {
    const r = await fetch('/api/instances');
    const d = await r.json();
    allInstances = d.instances || [];
  } catch (e) { allInstances = []; }
  renderInstances();
}
$('#sel-refresh').addEventListener('click', loadInstances);
$('#sel-search').addEventListener('input', renderInstances);
function renderInstances() {
  const q = ($('#sel-search').value || '').toLowerCase();
  const list = allInstances.filter((i) =>
    !q || (i.name || '').toLowerCase().includes(q) || (i.jar || '').toLowerCase().includes(q) ||
    (i.type || '').toLowerCase().includes(q) || (i.version || '').toLowerCase().includes(q));
  if (!list.length) {
    $('#sel-list-card').style.display = 'none';
    $('#sel-empty').style.display = '';
    $('#sel-empty-text').textContent = allInstances.length ? '没有匹配的服务器，请更换搜索条件。' : '尚未添加服务器，请先下载服务端。';
    $('#sel-goto-download').style.display = allInstances.length ? 'none' : '';
    return;
  }
  $('#sel-empty').style.display = 'none';
  $('#sel-list-card').style.display = '';
  $('#sel-count').textContent = `服务器列表 (${list.length})`;
  const box = $('#sel-list');
  box.innerHTML = '';
  const stMap = { stopped: '已停止', starting: '启动中', running: '运行中' };
  list.forEach((i) => {
    const b = document.createElement('button');
    b.className = 'sel-item';
    b.setAttribute('aria-label', i.name);
    b.innerHTML = `<span class="sel-name"></span>
      <span class="sel-status">${stMap[i.status] || i.status}</span>
      <span class="sel-meta"><span></span><span></span></span>`;
    b.querySelector('.sel-name').textContent = i.name;
    const metas = b.querySelectorAll('.sel-meta span');
    metas[0].textContent = i.type || i.jar;
    metas[1].textContent = i.version || '';
    b.addEventListener('click', () => showView('launch'));
    box.appendChild(b);
  });
}

/* ========== 版本设置页（MainWindow IsSettings） ========== */
function loadConfigForm() {
  const c = lastConfig || {};
  $('#vs-name').value = c.name || '';
  $('#vs-maxmem').value = c.maxRamMb || 2048;
  $('#vs-minmem').value = c.minRamMb || 512;
  $('#vs-jvmargs').value = c.jvmArgs || '';
  $('#vs-javapath').value = c.javaPath || '';
  $('#vs-dir').textContent = c.serverDir || '（当前目录）';
  $('#vs-notice').textContent = '';
}
$('#vs-save').addEventListener('click', async () => {
  const c = lastConfig || {};
  const body = {
    name: $('#vs-name').value.trim(),
    javaPath: $('#vs-javapath').value.trim(),
    serverDir: c.serverDir || '',
    jar: c.jar || 'server.jar',
    jvmArgs: $('#vs-jvmargs').value.trim(),
    maxRamMb: parseInt($('#vs-maxmem').value, 10) || 2048,
    minRamMb: parseInt($('#vs-minmem').value, 10) || 512,
  };
  const r = await fetch('/api/config', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  });
  const d = await r.json().catch(() => ({}));
  $('#vs-notice').textContent = r.ok ? '配置已保存。' : ('保存失败：' + (d.error || r.status));
  refreshStatus();
});

/* ---- server.properties 编辑器 ---- */
async function loadProperties() {
  const box = $('#props-box');
  box.innerHTML = '<div class="dim" id="props-empty">加载中…</div>';
  try {
    const r = await fetch('/api/properties');
    const d = await r.json();
    if (!r.ok) { box.innerHTML = `<div class="dim">${d.error || '读取失败'}</div>`; return; }
    if (!d.properties || !d.properties.length) { box.innerHTML = '<div class="dim">（空）</div>'; return; }
    box.innerHTML = '';
    d.properties.forEach((p) => {
      const row = document.createElement('div');
      row.className = 'prop-row';
      row.innerHTML = `<span class="prop-key" title=""></span><input class="textbox" type="text">`;
      const key = row.querySelector('.prop-key');
      key.textContent = p.key; key.title = p.key;
      row.querySelector('input').value = p.value;
      row.querySelector('input').dataset.key = p.key;
      box.appendChild(row);
    });
  } catch (e) { box.innerHTML = '<div class="dim">守护进程未连接。</div>'; }
}
$('#props-reload').addEventListener('click', loadProperties);
$('#props-save').addEventListener('click', async () => {
  const properties = [...$$('#props-box .prop-row input')].map((i) => ({ key: i.dataset.key, value: i.value }));
  const r = await fetch('/api/properties', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ properties }),
  });
  const d = await r.json().catch(() => ({}));
  statusText.textContent = r.ok ? 'server.properties 已保存' : ('保存失败：' + (d.error || r.status));
});
