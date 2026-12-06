// Room view (projector): fullscreen, read-only. Shows Now, Up next and later
// items with revised times. Auto-updates over SSE, resyncs after reconnects and,
// when the connection is lost, dims the last known agenda behind an amber
// "Reconnecting… last updated HH:MM" bar instead of presenting it as current.

import { C17Client, superviseStream, followClockJumps } from '../shared/api.js';
import { hhmm } from '../shared/format.js';
import { $, say } from '../shared/ui.js';
import { roomModel, roomHtml, tickRoom, trimOverflow } from '../shared/projector.js';

const STALE_MS = 12000;
const canvas = $('#canvas');
let room = null;
let model = null;
let lastSig = '';
let lastNow = '';

const client = new C17Client({ onSnapshot: (s) => { followClockJumps(client, s); render(); }, onStatus: () => render() });

function fit() {
  const s = Math.min(window.innerWidth / 1920, window.innerHeight / 1080);
  const x = (window.innerWidth - 1920 * s) / 2;
  const y = (window.innerHeight - 1080 * s) / 2;
  canvas.style.transform = `translate(${x}px, ${y}px) scale(${s})`;
}

// "HH:MM" of the last message in agenda time when the view is disconnected.
function staleAt() {
  const snap = client.snapshot;
  if (!snap || !client.lastMessage) return null;
  const quiet = Date.now() - client.lastMessage > STALE_MS;
  if (!quiet && client.status !== 'stale') return null;
  const tz = snap.agenda ? snap.agenda.time_zone : 'UTC';
  return hhmm(new Date(client.lastMessage + client.offset).toISOString(), tz);
}

function render() {
  const snap = client.snapshot;
  if (!snap) return;
  const st = staleAt();
  // While disconnected the model freezes at the last update ("as of HH:MM").
  const at = st ? client.lastMessage + client.offset : client.now();
  model = roomModel(snap, at, room);
  const sig = JSON.stringify(model) + '|' + (st || '');
  if (sig !== lastSig) {
    lastSig = sig;
    canvas.className = 'pcanvas' + (st ? ' stale' : '');
    canvas.innerHTML = roomHtml(model, st);
    trimOverflow(canvas);
    document.title = (snap.agenda ? snap.agenda.label + ' · ' : '') + 'Room view';
    const nowText = model.now ? `Now: ${model.now.title}` : model.state === 'end' ? 'The agenda has ended.' : model.next ? `Next: ${model.next.title} at ${model.next.t}` : '';
    if (nowText && nowText !== lastNow && !st) { lastNow = nowText; say(nowText); }
    if (st) say(`Reconnecting. Last updated ${st}.`);
  }
  if (!st) tickRoom(canvas, model, client.now());
}

function showError(text) {
  canvas.className = 'pcanvas';
  canvas.innerHTML = `<div class="p-body"><div class="p-main"><div class="p-now"><div class="p-label">Room view</div><div class="p-big">Not connected</div><div class="p-who"></div></div></div></div>`;
  canvas.querySelector('.p-who').textContent = text;
}

// --- fullscreen and pointer chrome (the only control: hidden until the mouse moves) ---

const fsBtn = $('#fs');
let idleTimer = 0;
function wake() {
  document.body.classList.add('show-ui');
  document.body.classList.remove('idle');
  clearTimeout(idleTimer);
  idleTimer = setTimeout(() => { document.body.classList.remove('show-ui'); document.body.classList.add('idle'); }, 3000);
}
async function toggleFullscreen() {
  try {
    if (document.fullscreenElement) await document.exitFullscreen();
    else await document.documentElement.requestFullscreen({ navigationUI: 'hide' });
  } catch { say('Fullscreen is not available here. Use the browser\'s own fullscreen (F11).'); }
}
fsBtn.addEventListener('click', toggleFullscreen);
document.addEventListener('fullscreenchange', () => {
  $('#fsLabel').textContent = document.fullscreenElement ? 'Exit fullscreen' : 'Fullscreen';
});
document.addEventListener('keydown', (e) => {
  if ((e.key === 'f' || e.key === 'F') && !e.ctrlKey && !e.metaKey && !e.altKey) { e.preventDefault(); toggleFullscreen(); }
});
for (const ev of ['mousemove', 'pointerdown', 'keydown']) document.addEventListener(ev, wake, { passive: true });
window.addEventListener('resize', () => { fit(); lastSig = ''; render(); });

// --- start ---

async function boot() {
  fit();
  try {
    await client.start();
  } catch (e) {
    showError(e && e.status === 404 ? 'This room view is switched off.' : 'Waiting for the timer… retrying.');
    setTimeout(boot, 5000);
    return;
  }
  room = client.session && client.session.room;
  superviseStream(client);
  setInterval(render, 500);
  // Room settings (countdown, presenters, list length) can change in Setup.
  setInterval(() => { client.loadSession().then((s) => { room = s.room; lastSig = ''; render(); }).catch(() => {}); }, 60000);
  render();
  wake();
}
boot();
