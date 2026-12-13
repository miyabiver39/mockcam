'use strict';

// Dashboard logic. No framework and no external assets, so the console works on
// an isolated test network. All server data is inserted with textContent.

const $ = (id) => document.getElementById(id);

const state = {
  status: {},
  profiles: [],
  urls: [],
  media: { directory: '', files: [] },
  selected: null,
  dirty: false,
  tab: 'monitor',
  mode: 'live',
  ptz: { pan: 0, tilt: 0, zoom: 0 },
  presets: [],
  logs: [],
  paused: false,
};

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props)) {
    if (key === 'class') node.className = value;
    else if (key.startsWith('on')) node.addEventListener(key.slice(2), value);
    else if (key in node) node[key] = value;
    else node.setAttribute(key, value);
  }
  node.append(...children);
  return node;
}

let toastTimer;
function toast(message, isError = false) {
  const box = $('toast');
  box.textContent = message;
  box.className = isError ? 'toast error' : 'toast';
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { box.hidden = true; }, isError ? 6000 : 2500);
}

// api calls the REST API with the session cookie and returns parsed JSON.
async function api(path, method = 'GET', body) {
  const options = { method, headers: { 'X-MockCam-UI': '1' } };
  if (body !== undefined) {
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(body);
  }
  const res = await fetch(path, options);
  if (res.status === 401) {
    location.href = '/login';
    throw new Error('signed out');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

// guard wraps an action so that failures are shown instead of lost.
function guard(fn) {
  return async (...args) => {
    try {
      await fn(...args);
    } catch (err) {
      if (err.message !== 'signed out') toast(err.message, true);
    }
  };
}

const current = () => state.profiles.find((p) => p.token === state.selected);
const worker = (token) => (state.status.workers || []).find((w) => w.token === token);

// --- header and channel list ------------------------------------------------

function formatUptime(seconds = 0) {
  const d = Math.floor(seconds / 86400);
  const rest = new Date((seconds % 86400) * 1000).toISOString().slice(11, 19);
  return d ? `${d}d ${rest}` : rest;
}

function renderStatus() {
  const s = state.status;
  $('version').textContent = `${s.model || ''} v${s.version || ''}`;
  $('r-clients').textContent = state.clientCount ?? '–';
  const kbps = s.bitrate_kbps || 0;
  $('r-rate').textContent = kbps >= 10000 ? `${(kbps / 1000).toFixed(1)} Mbps` : `${Math.round(kbps)} kbps`;
  $('r-uptime').textContent = formatUptime(s.uptime_seconds);
  $('default-password').hidden = !s.default_password;
  renderChannels();
  renderFault();
}

function renderChannels() {
  const list = $('channels');
  const focused = document.activeElement?.dataset?.token;
  list.replaceChildren(...state.profiles.map((p) => {
    const w = worker(p.token);
    const lamp = w?.failing ? 'lamp bad' : w?.running ? 'lamp on' : 'lamp';
    const v = p.video;
    const button = el('button', { type: 'button', onclick: () => select(p.token) },
      el('span', { class: lamp, title: w?.failing ? t('encoder_failing') : '' }),
      el('span', { class: 'name' }, p.name || p.token),
      el('span', { class: 'meta' }, `${p.token} · ${v.resolution.width}×${v.resolution.height} ${v.framerate}p ${v.codec}`));
    button.dataset.token = p.token;
    if (p.token === state.selected) button.setAttribute('aria-current', 'true');
    return el('li', {}, button);
  }));
  if (focused) list.querySelector(`[data-token="${CSS.escape(focused)}"]`)?.focus();
}

function renderFault() {
  const w = worker(state.selected);
  $('fault').hidden = !w?.failing;
  $('fault-log').textContent = w?.last_error || '';
}

// --- monitor ----------------------------------------------------------------

function refreshScreen() {
  const img = $('screen');
  if (state.tab !== 'monitor' || !state.selected) {
    img.removeAttribute('src'); // closes the MJPEG connection
    return;
  }
  const kind = state.mode === 'live' ? 'mjpeg' : 'snapshot';
  img.src = `/api/${kind}/${encodeURIComponent(state.selected)}?t=${Date.now()}`;
}

function setMode(mode) {
  state.mode = mode;
  $('mode-live').setAttribute('aria-pressed', mode === 'live');
  $('mode-still').setAttribute('aria-pressed', mode === 'still');
  refreshScreen();
}

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    // navigator.clipboard is unavailable on plain-HTTP LAN addresses.
    const area = el('textarea', { value: text });
    document.body.append(area);
    area.select();
    const ok = document.execCommand('copy');
    area.remove();
    if (!ok) throw new Error(t('copy_failed'));
  }
  toast(t('copied'));
}

function renderURLs() {
  const u = state.urls.find((x) => x.token === state.selected);
  const rows = u ? [['RTSP', u.rtsp], ['JPEG', u.snapshot], ['MJPEG', u.mjpeg], ['ONVIF', u.onvif_device_service]] : [];
  $('urls').replaceChildren(...rows.flatMap(([label, url]) => {
    const shown = url.replace(/^(\w+:\/\/[^:/@]+):[^@]*@/, '$1:••••@');
    return [
      el('dt', {}, label),
      el('dd', { class: 'url', title: shown }, shown),
      el('dd', {}, el('button', { type: 'button', class: 'small', onclick: guard(() => copy(url)) }, t('copy'))),
    ];
  }));
}

// --- profile editor ---------------------------------------------------------

const editor = $('editor');
const fields = editor.elements;

function setDirty(dirty) {
  state.dirty = dirty;
  $('dirty').hidden = !dirty;
}

function fillEditor() {
  const p = current();
  if (!p) return;
  const v = p.video;
  const a = p.audio;
  const files = [...state.media.files];
  if (p.source_path && !files.includes(p.source_path)) files.push(p.source_path);
  fields.source_path.replaceChildren(...files.map((f) => el('option', { value: f }, f)));

  fields.name.value = p.name;
  fields.source_mode.value = p.source_mode || 'generate';
  fields.source_path.value = p.source_path || files[0] || '';
  fields.pattern.value = v.pattern || 'testsrc2';
  fields.width.value = v.resolution.width;
  fields.height.value = v.resolution.height;
  syncPreset();
  fields.framerate.value = v.framerate;
  fields.gop_size.value = v.gop_size;
  fields.vcodec.value = v.codec.toUpperCase() === 'HEVC' ? 'H265' : v.codec.toUpperCase();
  fields.bitrate_mode.value = v.bitrate_mode.toUpperCase();
  fields.video_kbps.value = v.bitrate_limit_kbps;
  fields.osd_text.value = v.osd_text || '';
  fields.show_clock.checked = !!v.show_clock;
  fields.enable_noise.checked = !!v.enable_noise;
  fields.enable_motion_box.checked = !!v.enable_motion_box;
  fields.audio_enabled.checked = !!a.enabled && a.mode !== '';
  fields.audio_mode.value = a.mode || 'silent';
  fields.acodec.value = a.codec || 'AAC';
  fields.audio_kbps.value = a.bitrate_kbps || 128;
  $('delete-profile').disabled = state.profiles.length < 2;
  $('screen-title').textContent = `${p.token}  ${p.name}`;
  syncEditor();
  setDirty(false);
}

function syncPreset() {
  const value = `${fields.width.value}x${fields.height.value}`;
  fields.preset.value = [...fields.preset.options].some((o) => o.value === value) ? value : '';
}

// syncEditor shows only the controls that apply to the current choices.
function syncEditor() {
  const file = fields.source_mode.value === 'file';
  $('file-field').hidden = !file;
  $('pattern-field').hidden = file;
  $('media-hint').hidden = !file;
  $('media-hint').textContent = `${t('media_dir')}: ${state.media.directory}`;
  const sourceOption = fields.audio_mode.querySelector('option[value="source"]');
  sourceOption.disabled = !file;
  if (!file && fields.audio_mode.value === 'source') fields.audio_mode.value = 'silent';
  const audio = fields.audio_enabled.checked;
  fields.audio_mode.disabled = fields.acodec.disabled = !audio;
  fields.audio_kbps.disabled = !audio || fields.acodec.value !== 'AAC';
  $('codec-hint').hidden = fields.vcodec.value !== 'AV1';
}

function readEditor() {
  const p = structuredClone(current());
  p.name = fields.name.value.trim();
  p.source_mode = fields.source_mode.value;
  p.source_path = p.source_mode === 'file' ? fields.source_path.value : '';
  Object.assign(p.video, {
    pattern: fields.pattern.value,
    resolution: { width: Number(fields.width.value), height: Number(fields.height.value) },
    framerate: Number(fields.framerate.value),
    gop_size: Number(fields.gop_size.value),
    codec: fields.vcodec.value,
    bitrate_mode: fields.bitrate_mode.value,
    bitrate_limit_kbps: Number(fields.video_kbps.value),
    osd_text: fields.osd_text.value,
    show_clock: fields.show_clock.checked,
    enable_noise: fields.enable_noise.checked,
    enable_motion_box: fields.enable_motion_box.checked,
  });
  Object.assign(p.audio, {
    enabled: fields.audio_enabled.checked,
    mode: fields.audio_mode.value,
    codec: fields.acodec.value,
    bitrate_kbps: Number(fields.audio_kbps.value) || 128,
    sample_rate: p.audio.sample_rate || 44100,
  });
  return p;
}

function select(token) {
  if (token === state.selected) return;
  if (state.dirty && !confirm(t('discard'))) return;
  state.selected = token;
  fillEditor();
  renderChannels();
  renderFault();
  renderURLs();
  refreshScreen();
}

editor.addEventListener('input', (event) => {
  if (event.target === fields.preset) {
    const [w, h] = fields.preset.value.split('x');
    if (h) {
      fields.width.value = w;
      fields.height.value = h;
    }
  } else if (event.target === fields.width || event.target === fields.height) {
    syncPreset();
  }
  syncEditor();
  setDirty(true);
});

editor.addEventListener('submit', guard(async (event) => {
  event.preventDefault();
  $('apply').disabled = true;
  try {
    const profile = readEditor();
    await api(`/api/profiles/${encodeURIComponent(profile.token)}`, 'PUT', profile);
    setDirty(false);
    toast(t('applied'));
    await loadProfiles();
    // The encoder needs a moment before the new picture arrives.
    setTimeout(refreshScreen, 1500);
  } finally {
    $('apply').disabled = false;
  }
}));

$('revert').addEventListener('click', fillEditor);

$('add-profile').addEventListener('click', guard(async () => {
  if (state.dirty && !confirm(t('discard'))) return;
  let n = state.profiles.length + 1;
  while (state.profiles.some((p) => p.token === `Profile_${n}`)) n += 1;
  const token = `Profile_${n}`;
  await api('/api/profiles', 'POST', {
    token,
    name: token,
    source_mode: 'generate',
    source_path: '',
    video: {
      codec: 'H264', resolution: { width: 1280, height: 720 }, framerate: 25, gop_size: 25,
      bitrate_mode: 'CBR', bitrate_limit_kbps: 2000, quality: 4, pattern: 'testsrc2', show_clock: true,
    },
    audio: { enabled: true, mode: 'time_signal', codec: 'AAC', bitrate_kbps: 128, sample_rate: 44100 },
  });
  setDirty(false);
  state.selected = token;
  await loadProfiles();
  refreshScreen();
}));

$('delete-profile').addEventListener('click', guard(async () => {
  if (!confirm(`${t('confirm_delete')} (${state.selected})`)) return;
  await api(`/api/profiles/${encodeURIComponent(state.selected)}`, 'DELETE');
  setDirty(false);
  state.selected = null;
  await loadProfiles();
  refreshScreen();
}));

// --- PTZ --------------------------------------------------------------------

const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v));

function renderPTZ() {
  const { pan, tilt, zoom } = state.ptz;
  $('reticle').style.left = `${(pan + 1) * 50}%`;
  $('reticle').style.top = `${(1 - tilt) * 50}%`;
  $('ptz-values').textContent = `PAN ${pan.toFixed(2)}  TILT ${tilt.toFixed(2)}  ZOOM ${(1 + 3 * zoom).toFixed(1)}×`;
  if (document.activeElement !== $('zoom')) $('zoom').value = zoom;
}

// sendPTZ posts the newest position, one request at a time.
let ptzSending = false;
let ptzPending = false;
const sendPTZ = guard(async () => {
  ptzPending = true;
  if (ptzSending) return;
  ptzSending = true;
  try {
    while (ptzPending) {
      ptzPending = false;
      await api('/api/ptz', 'POST', { action: 'absolute', ...state.ptz });
    }
  } finally {
    ptzSending = false;
  }
});

function movePTZ(change) {
  const next = { ...state.ptz, ...change };
  state.ptz = { pan: clamp(next.pan, -1, 1), tilt: clamp(next.tilt, -1, 1), zoom: clamp(next.zoom, 0, 1) };
  renderPTZ();
  sendPTZ();
}

function padMove(event) {
  const box = $('pad').getBoundingClientRect();
  movePTZ({
    pan: ((event.clientX - box.left) / box.width) * 2 - 1,
    tilt: 1 - ((event.clientY - box.top) / box.height) * 2,
  });
}

$('pad').addEventListener('pointerdown', (event) => {
  $('pad').setPointerCapture(event.pointerId);
  $('pad').focus();
  padMove(event);
});
$('pad').addEventListener('pointermove', (event) => {
  if ($('pad').hasPointerCapture(event.pointerId)) padMove(event);
});
$('zoom').addEventListener('input', () => movePTZ({ zoom: Number($('zoom').value) }));
$('ptz-home').addEventListener('click', () => movePTZ({ pan: 0, tilt: 0, zoom: 0 }));

window.addEventListener('keydown', (event) => {
  if (state.tab !== 'monitor' || event.ctrlKey || event.metaKey || event.altKey) return;
  if (['INPUT', 'TEXTAREA', 'SELECT', 'BUTTON', 'A'].includes(event.target.tagName)) return;
  const { pan, tilt, zoom } = state.ptz;
  const moves = {
    arrowup: { tilt: tilt + 0.1 }, w: { tilt: tilt + 0.1 },
    arrowdown: { tilt: tilt - 0.1 }, s: { tilt: tilt - 0.1 },
    arrowleft: { pan: pan - 0.1 }, a: { pan: pan - 0.1 },
    arrowright: { pan: pan + 0.1 }, d: { pan: pan + 0.1 },
    '+': { zoom: zoom + 0.05 }, '=': { zoom: zoom + 0.05 },
    '-': { zoom: zoom - 0.05 },
    ' ': { pan: 0, tilt: 0, zoom: 0 },
  };
  const change = moves[event.key.toLowerCase()];
  if (change) {
    event.preventDefault();
    movePTZ(change);
  }
});

function renderPresets() {
  $('presets').replaceChildren(...state.presets.map((p) => el('span', { class: 'preset' },
    el('button', { type: 'button', class: 'small', onclick: guard(() => api('/api/ptz/presets', 'POST', { action: 'goto', name: p.name })) }, p.name),
    el('button', {
      type: 'button', class: 'small', title: t('delete'), 'aria-label': `${t('delete')} ${p.name}`,
      onclick: guard(async () => {
        await api('/api/ptz/presets', 'POST', { action: 'delete', name: p.name });
        await loadPresets();
      }),
    }, '×'))));
}

async function loadPresets() {
  state.presets = (await api('/api/ptz/presets')) || [];
  renderPresets();
}

$('preset-save').addEventListener('click', guard(async () => {
  const name = prompt(t('preset_name'), `Preset_${state.presets.length + 1}`);
  if (!name) return;
  await api('/api/ptz/presets', 'POST', { action: 'save_current', name });
  await loadPresets();
}));

// --- log and clients --------------------------------------------------------

const LEVELS = ['DEBUG', 'INFO', 'WARN', 'ERROR'];

function logRow(e) {
  return el('tr', { class: e.level },
    el('td', {}, e.timestamp), el('td', {}, e.level), el('td', {}, e.source), el('td', {}, e.message));
}

const visibleLog = (e) => LEVELS.indexOf(e.level) >= LEVELS.indexOf($('log-level').value);

function renderLog() {
  $('log-rows').replaceChildren(...state.logs.filter(visibleLog).map(logRow));
  $('log-box').scrollTop = $('log-box').scrollHeight;
  $('log-pause').textContent = state.paused ? t('resume') : t('pause');
}

function appendLog(entry) {
  state.logs.push(entry);
  if (state.logs.length > 500) state.logs.shift();
  if (state.paused || state.tab !== 'log' || !visibleLog(entry)) return;
  const box = $('log-box');
  const follow = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
  $('log-rows').append(logRow(entry));
  while ($('log-rows').childElementCount > 500) $('log-rows').firstElementChild.remove();
  if (follow) box.scrollTop = box.scrollHeight;
}

$('log-level').addEventListener('change', guard(async () => {
  await api('/api/logs', 'PUT', { level: $('log-level').value });
  renderLog();
}));
$('log-pause').addEventListener('click', () => {
  state.paused = !state.paused;
  renderLog();
});
$('log-clear').addEventListener('click', () => {
  state.logs = [];
  renderLog();
});

const loadClients = guard(async () => {
  const clients = (await api('/api/clients')) || [];
  state.clientCount = clients.length;
  $('client-count').textContent = clients.length;
  $('client-empty').hidden = clients.length > 0;
  $('client-rows').replaceChildren(...clients.map((c) => el('tr', {},
    el('td', {}, c.id), el('td', {}, c.remote_ip || ''), el('td', {}, `/live/${c.path}`),
    el('td', {}, c.transport), el('td', {}, formatUptime(c.duration_seconds)))));
});

// --- system -----------------------------------------------------------------

let server = {};
const access = $('access-form').elements;

async function loadServer() {
  server = (await api('/api/config')).server;
  access.auth_type.value = server.auth_type || 'none';
  access.auth_user.value = server.auth_user;
}

$('access-form').addEventListener('submit', guard(async (event) => {
  event.preventDefault();
  if (access.password.value !== access.confirm.value) throw new Error(t('password_mismatch'));
  if (access.auth_type.value === 'none' && !confirm(t('confirm_no_auth'))) return;
  await api('/api/config', 'PUT', {
    server: { ...server, auth_type: access.auth_type.value, auth_user: access.auth_user.value, auth_pass: access.password.value },
  });
  access.password.value = access.confirm.value = '';
  toast(t('applied'));
  await Promise.all([loadServer(), loadStatus(), loadURLs()]);
}));

$('export-config').addEventListener('click', guard(async () => {
  const config = await api('/api/config');
  const url = URL.createObjectURL(new Blob([JSON.stringify(config, null, 2)], { type: 'application/json' }));
  el('a', { href: url, download: 'settings.json' }).click();
  URL.revokeObjectURL(url);
}));

$('factory-reset').addEventListener('click', guard(async () => {
  if (!confirm(t('confirm_reset'))) return;
  await api('/api/config/reset', 'POST');
  setDirty(false);
  state.selected = null;
  await loadAll();
  toast(t('applied'));
}));

let licenses;
async function renderLicenses() {
  licenses ||= await api('/api/licenses');
  $('licenses').replaceChildren(...licenses.components.map((c) => el('li', {},
    el('div', {}, el('a', { href: c.url, target: '_blank', rel: 'noopener' }, `${c.name}${c.version ? ` ${c.version}` : ''}`),
      el('small', {}, c.notes || c.copyright || '')),
    el('span', {}, c.license))));
}

// --- loading, tabs and live updates -----------------------------------------

async function loadStatus() {
  state.status = await api('/api/status');
  renderStatus();
}

async function loadURLs() {
  state.urls = await api('/api/urls');
  renderURLs();
}

async function loadProfiles() {
  [state.profiles, state.media] = await Promise.all([api('/api/profiles'), api('/api/media')]);
  if (!current()) state.selected = state.profiles[0]?.token ?? null;
  if (!state.dirty) fillEditor();
  await Promise.all([loadURLs(), loadStatus()]);
}

async function loadAll() {
  await loadProfiles();
  await Promise.all([loadPresets(), loadServer(), loadClients()]);
  renderStatus();
  refreshScreen();
}

function showTab(tab) {
  state.tab = tab;
  for (const button of document.querySelectorAll('.tabs button')) {
    button.setAttribute('aria-selected', button.dataset.tab === tab);
  }
  for (const name of ['monitor', 'log', 'clients', 'system']) $(`view-${name}`).hidden = name !== tab;
  refreshScreen();
  if (tab === 'log') renderLog();
  if (tab === 'system') guard(renderLicenses)();
}

for (const button of document.querySelectorAll('.tabs button')) {
  button.addEventListener('click', () => showTab(button.dataset.tab));
}
$('goto-access').addEventListener('click', () => {
  showTab('system');
  access.password.focus();
});
$('mode-live').addEventListener('click', () => setMode('live'));
$('mode-still').addEventListener('click', () => setMode('still'));
$('logout').addEventListener('click', guard(async () => {
  await api('/api/logout', 'POST');
  location.href = '/login';
}));

function setLink(up) {
  $('link-lamp').className = up ? 'lamp on' : 'lamp bad';
  $('link-lamp').title = t(up ? 'connected' : 'disconnected');
}

function connect() {
  const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`);
  ws.onopen = () => setLink(true);
  ws.onmessage = (event) => {
    const msg = JSON.parse(event.data);
    if (msg.type === 'ptz') {
      if (ptzSending || $('pad').matches(':active')) return;
      state.ptz = { pan: msg.pan, tilt: msg.tilt, zoom: msg.zoom };
      renderPTZ();
    } else if (msg.type === 'log') {
      appendLog(msg.entry);
    }
  };
  ws.onclose = () => {
    setLink(false);
    setTimeout(connect, 2000);
  };
}

function applyLanguage() {
  translatePage();
  renderStatus();
  renderURLs();
  renderPresets();
  renderLog();
  if (!state.dirty) fillEditor();
  else syncEditor();
}

setupLanguageSelect($('lang'), applyLanguage);
translatePage();
renderPTZ();
connect();
guard(async () => {
  await loadAll();
  state.logs = (await api('/api/logs')) || [];
  const level = (await api('/api/status')).log_level;
  if (LEVELS.includes(level)) $('log-level').value = level;
  renderLog();
})();

setInterval(guard(loadStatus), 3000);
setInterval(loadClients, 5000);
setInterval(() => { if (state.mode === 'still') refreshScreen(); }, 3000);
