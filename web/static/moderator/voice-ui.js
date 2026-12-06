// Voice wiring for both layouts. The VoiceController (voice.js) owns the
// microphone, the provider session and the gated tool bridge; this module only
// renders its state, transcript and confirmation card, and forwards taps.
// voice.js is loaded lazily so a voice failure never takes the manual controls down.

import { A, client, render, slotById, label } from './app.js';
import { esc, hhmm, ms } from '../shared/format.js';
import { ic, toast, say } from '../shared/ui.js';

export const V = { st: 'off', turns: [], confirm: null, confirmRev: null, confirmed: false, error: '', loadErr: '' };
let vc = null;

export async function loadVoice() {
  try {
    const m = await import('./voice.js');
    vc = new m.VoiceController({ client, onState, onTranscript, onConfirm, onError });
    V.st = vc.state || 'off';
  } catch (e) {
    V.loadErr = 'Voice could not load on this page.';
  }
  render();
}

function onState(s) {
  const prev = V.st;
  V.st = s;
  if (s === 'off' || s === 'error') { V.confirm = null; V.confirmed = false; }
  if (s === 'listening' && prev === 'connecting') say('Voice is listening.');
  if (s === 'confirm') say('Voice needs your confirmation. Read the change, then confirm or cancel.');
  render();
}

function onTranscript({ role, text, final }) {
  if (!text) return;
  let turn = null;
  for (let i = V.turns.length - 1; i >= 0; i--) {
    if (V.turns[i].role === role && !V.turns[i].final) { turn = V.turns[i]; break; }
    if (V.turns.length - i > 3) break;
  }
  if (turn && role !== 'system') { turn.text = text; turn.final = final; }
  else V.turns.push({ role, text, final: final || role === 'system' });
  if (V.turns.length > 40) V.turns.splice(0, V.turns.length - 40);
  render();
}

function onConfirm(p) {
  V.confirm = p;
  V.confirmRev = p && A.snap ? A.snap.revision : null;
  V.confirmed = false;
  render();
}

function onError(message) {
  V.error = message || 'Voice offline.';
  V.confirm = null;
  V.confirmed = false;
  toast('Voice offline. Use the controls below.', { kind: 'bad' });
  say('Voice offline. ' + V.error + ' Use the controls below.');
  render();
}

export function voiceReady() { return !!vc; }

// Must run inside the click handler: the controller creates its audio
// context synchronously within the user gesture.
export function micClick() {
  if (!vc) { toast(V.loadErr || 'Voice is still loading. Try again in a moment.'); return; }
  const cfg = client.session && client.session.voice;
  const s = vc.state;
  if (s === 'off' || s === 'error') {
    if (cfg && !cfg.enabled) { toast('Voice is switched off in Setup.'); return; }
    if (cfg && !cfg.configured) { toast('Voice needs a provider API key in Setup.'); return; }
    V.error = '';
    V.turns = [];
    const p = vc.start();
    if (p && p.catch) p.catch((e) => onError(String((e && e.message) || e)));
  } else {
    vc.stop();
  }
  render();
}

export function voiceConfirm() {
  if (!vc || !V.confirm) return;
  V.confirmed = true;
  V.turns.push({ role: 'user', text: 'Confirm (tapped).', final: true });
  vc.confirm();
  render();
}

export function voiceCancel() {
  if (!vc || !V.confirm) return;
  vc.cancel();
  render();
}

export function voiceStop() { if (vc) vc.stop(); }

// Mic button per interaction spec §10 (icon + word for every state).
export function micInfo() {
  const cfg = client.session && client.session.voice;
  if (V.loadErr) return { st: 'error', icon: 'micoff', main: 'Voice unavailable', sub: 'Use the controls', disabled: true };
  if ((V.st === 'off') && cfg && !cfg.enabled) return { st: 'off', icon: 'micoff', main: 'Voice', sub: 'Off in Setup', disabled: true };
  if ((V.st === 'off') && cfg && !cfg.configured) return { st: 'off', icon: 'micoff', main: 'Voice', sub: 'No key in Setup', disabled: true };
  const m = {
    off: ['mic', 'Voice', 'Tap to talk'],
    connecting: ['mic', 'Connecting…', 'One moment'],
    listening: ['mic', 'Listening', 'Tap to stop'],
    thinking: ['mic', 'Thinking…', 'Tap to stop'],
    speaking: ['mic', 'Speaking…', 'Tap to stop'],
    confirm: ['mic', 'Confirm?', 'See the change'],
    error: ['micoff', 'Voice offline', 'Tap to retry'],
  }[V.st] || ['mic', 'Voice', 'Tap to talk'];
  return { st: V.st, icon: m[0], main: m[1], sub: m[2], disabled: false };
}

export const voiceActive = () => V.st !== 'off' && V.st !== 'error';

const HEAD = {
  connecting: ['sync', 'Connecting…'], listening: ['mic', 'Listening'], thinking: ['dots', 'Thinking'],
  speaking: ['sound', 'Speaking'], confirm: ['warn', 'Needs your confirmation'],
};

export function voiceHead() {
  const h = HEAD[V.st] || ['mic', 'Voice'];
  return `<span class="vstate">${ic(h[0])}${h[1]}${V.st === 'thinking' ? '<span class="dots" aria-hidden="true"></span>' : ''}</span>`;
}

function bubbles(list) {
  return list.map((x) => {
    if (x.role === 'system') return `<div class="bubble sys">${esc(x.text)}</div>`;
    const me = x.role === 'user';
    return `<div class="bubble ${me ? 'me' : 'ai'}${x.final ? '' : ' partial'}">${me ? '' : '<span class="meta">Assistant</span><br>'}${esc(x.text)}</div>`;
  }).join('');
}

// The hatched diff of a voice change: per slot new times and "was".
function diffHtml(p) {
  const tzz = (A.snap && A.snap.agenda && A.snap.agenda.time_zone) || 'UTC';
  const rows = (p.slot_changes || []).map((sc) => {
    const s = slotById(sc.slot_id);
    const name = s ? label(s) : sc.presenter || sc.title;
    if (sc.kind === 'added') return `<li><span><b>${esc(sc.title)}</b> <span class="add">new</span></span><span class="tm">${hhmm(sc.after_start, tzz)}–${hhmm(sc.after_end, tzz)}</span></li>`;
    if (sc.kind === 'removed') return `<li><span><b>${esc(name)}</b> <span class="short">removed</span></span><span class="tm bad">${hhmm(sc.before_start, tzz)}–${hhmm(sc.before_end, tzz)}</span></li>`;
    if (sc.kind === 'details') return `<li><span><b>${esc(name)}</b></span><span class="tm">${esc((sc.fields || []).join(', '))}</span></li>`;
    const d0 = Math.round((ms(sc.before_end) - ms(sc.before_start)) / 60000), d1 = Math.round((ms(sc.after_end) - ms(sc.after_start)) / 60000);
    return `<li><span><b>${esc(name)}</b>${d1 < d0 ? ` <span class="short">−${d0 - d1} min</span>` : ''}</span><span class="tm">${hhmm(sc.after_start, tzz)}–${hhmm(sc.after_end, tzz)}</span><span class="old">was ${hhmm(sc.before_start, tzz)}–${hhmm(sc.before_end, tzz)}</span></li>`;
  }).join('');
  return rows ? `<ul class="m-diff">${rows}</ul>` : '';
}

export function confirmCardHtml() {
  const p = V.confirm;
  if (!p) return '';
  const ws = p.warnings || [];
  const stale = V.confirmRev != null && A.snap && A.snap.revision !== V.confirmRev;
  return `<div class="vcard"><span class="pvtag">${ic('info')}PREVIEW — not live</span>
    <p class="rb">${esc(p.readback || p.summary || p.target_message || '')}</p>
    ${p.kind === 'change' ? diffHtml(p) : ''}
    ${ws.length ? `<ul class="issues">${ws.map((w) => `<li class="${w.requires_ack ? 'w' : 'i'}">${ic(w.requires_ack ? 'warn' : 'info')}<span>${esc(w.message)}</span></li>`).join('')}</ul>` : ''}
    ${stale ? `<div class="warnbox">${ic('warn')}<span>The schedule changed after this read-back (now rev ${A.snap.revision}). Confirming will not apply it; ask again.</span></div>` : ''}
    ${V.confirmed ? `<p class="hint">${ic('sync')} Confirmed. Waiting for the timer to commit…</p>` : '<p class="hint">Nothing changes until you confirm. Saying "confirm" also works.</p>'}</div>`;
}

export function confirmButtons(cls = 'btn') {
  const p = V.confirm;
  const ack = p && (p.warnings || []).some((w) => w.requires_ack);
  const sw = p && (p.warnings || []).some((w) => w.code === 'active_slot_changes');
  return `<button type="button" class="${cls}" data-vact="cancel" data-k="vno" ${V.confirmed ? 'disabled' : ''}>Cancel</button>
    <button type="button" class="${cls} ${ack ? 'danger' : 'primary'}" data-vact="confirm" data-k="vyes" ${V.confirmed ? 'disabled' : ''}>${sw ? 'Switch now and apply' : p && p.kind === 'advance' ? 'Confirm Next' : 'Confirm'}</button>`;
}

// Transcript body: in confirm state only the read-back card; otherwise the last turns.
export function voiceBodyHtml() {
  if (V.st === 'confirm' && V.confirm) return confirmCardHtml();
  const list = V.turns.slice(-5);
  const empty = V.st === 'connecting' ? '<p class="hint">Connecting to the voice assistant…</p>' : V.st === 'listening' && !list.length ? '<p class="hint">Listening. Say what should change, for example "move Mark five minutes later".</p>' : '';
  return `<div class="bubbles">${bubbles(list)}</div>${empty}`;
}

export function voiceErrorText() {
  if (!V.error) return '';
  const detail = /^voice offline/i.test(V.error) ? V.error.replace(/^voice offline\s*[—–-]\s*/i, '').replace(/^voice offline\s*/i, 'Reason: ') : V.error;
  return `Voice offline — use the controls below. ${detail.charAt(0).toUpperCase()}${detail.slice(1)}`;
}
