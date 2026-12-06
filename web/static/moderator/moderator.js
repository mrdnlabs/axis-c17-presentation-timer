// Moderator entry point: one page for the laptop console and the phone. The
// layout switches at 700 px; both share the client, the snapshot and the edit
// engine. Every write goes through client.cmd(); the server decides runtime
// transitions and the browser only animates countdowns from deadlines.

import { superviseStream, isOnline, followClockJumps } from '../shared/api.js';
import { $, bindToasts, bindDialog, dialogOpen } from '../shared/ui.js';
import { A, client, hooks, render, observe, keepUndo } from './app.js';
import { renderDesk, tickDesk, paintDeskOutput, deskSnapshot, deskKey } from './desk.js';
import { renderPhone, tickPhone, paintPhoneOutput, phoneSnapshot } from './phone.js';
import { loadVoice } from './voice-ui.js';
import { slotDialogRevision } from './slots.js';

const mq = window.matchMedia('(max-width: 700px)');

function setView() {
  const phone = mq.matches;
  A.view = phone ? 'phone' : 'desk';
  $('#desk').hidden = phone;
  $('#phone').hidden = !phone;
  document.body.classList.toggle('is-phone', phone);
  render();
}

A.renderFn = () => {
  if (!A.snap) return;
  if (A.view === 'phone') renderPhone(); else renderDesk();
};

hooks.snapshot = (s) => {
  const prev = A.snap;
  A.snap = s;
  followClockJumps(client, s);
  observe(prev, s);
  if (prev && prev.revision !== s.revision) {
    deskSnapshot(s);
    phoneSnapshot(s);
    slotDialogRevision();
  }
  const boot = $('#boot');
  if (boot && !boot.hidden) boot.hidden = true;
  render();
};

hooks.output = (o) => {
  A.output = o;
  if (A.view === 'phone') paintPhoneOutput(); else paintDeskOutput();
};

hooks.status = () => render();

let online = null;
let over = null;
function tick() {
  if (!A.snap) return;
  if (A.view === 'phone') tickPhone(); else tickDesk();
  const on = isOnline(client);
  if (on !== online) { online = on; render(); }
  // Tags such as "Held" → "TIME" follow the deadline without a new snapshot.
  const c = A.snap.runtime.current;
  const o = !!(c && Date.parse(c.deadline) <= client.now());
  if (o !== over) { over = o; render(); }
}

document.addEventListener('keydown', (e) => {
  if (A.view === 'desk') { deskKey(e); return; }
  if (e.key === 'Escape' && A.undoAsk && !dialogOpen()) keepUndo();
});

async function boot() {
  bindToasts();
  bindDialog();
  mq.addEventListener('change', setView);
  setView();
  try {
    await client.start();
  } catch (e) {
    const b = $('#boot');
    b.hidden = false;
    b.textContent = e && e.status === 403 ? 'This page needs the operator role.' : 'Cannot reach the timer yet. Retrying…';
    setTimeout(boot, 4000);
    return;
  }
  superviseStream(client);
  try { A.config = await client.cmd('get_config', {}); } catch { /* cue labels fall back to the session */ }
  loadVoice();
  setInterval(tick, 250);
  // Button labels such as "Next → … (+9 min)" are computed by the server at
  // snapshot time; refresh them now and then even when nothing changed.
  setInterval(() => {
    if (isOnline(client) && document.visibilityState === 'visible' && !dialogOpen()) client.resync().catch(() => {});
  }, 30000);
  // Settings (voice, cues, room) can change in Setup; refresh what the session reports.
  setInterval(() => {
    client.loadSession().then(() => render()).catch(() => {});
    client.cmd('get_config', {}).then((c) => { A.config = c; render(); }).catch(() => {});
  }, 60000);
  render();
}

boot();
