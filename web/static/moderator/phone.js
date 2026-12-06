// Phone moderator (<= 700 px): readout on top, slot list with Start / Whole /
// End / Times chips, a −5 −1 +1 +5 tray that previews in a hatched sheet with
// Cancel / Confirm, and a fixed thumb zone (Hold/Release and Next 72 px; Undo,
// Mute, Voice 56 px). No drag, keyboard or voice needed to run the meeting.

import {
  A, render, paused, slots, slotById, label, full, t, liveInfo, cdView, offsetText, holdInfo, nextInfo,
  undoInfo, muteInfo, chipsHtml, connChip, doHold, doRelease, doNext, doMute, doUndo, armDialog, TYPE_WORD,
} from './app.js';
import { EP, newCtx, groups, pvView, needsAck, canApply, requestPreview, cancelPreview, applyPreview, onRevision, rePreview } from './edits.js';
import { V, micClick, micInfo, voiceActive, voiceHead, voiceBodyHtml, confirmButtons, voiceConfirm, voiceCancel, voiceStop, voiceErrorText } from './voice-ui.js';
import { esc, plural, signed, parseHHMM, overtime } from '../shared/format.js';
import { $, ic, say, setHTML } from '../shared/ui.js';

export const M = Object.assign(newCtx('phone'), { sheet: null, times: null, built: false });
M.onApplied = () => { M.sel.clear(); M.sheet = null; };

function build() {
  const root = $('#phone');
  root.innerHTML = '<div id="m-top" class="m-top"></div><div id="m-banner"></div><div id="m-mid" class="m-mid"></div><div id="m-tray"></div><div id="m-thumb" class="m-thumb" role="group" aria-label="Live controls"></div>';
  root.addEventListener('click', onClick);
  root.addEventListener('input', (e) => {
    if (!M.times) return;
    if (e.target.id === 'mtS') M.times.s = e.target.value;
    if (e.target.id === 'mtE') M.times.e = e.target.value;
  });
  M.built = true;
}

export function renderPhone() {
  if (!M.built) build();
  const s = A.snap;
  if (!s) return;
  for (const k of [...M.sel]) { const x = slotById(k.slice(0, k.lastIndexOf('|'))); if (!x || x.locked) M.sel.delete(k); }
  if (M.sheet === 'pv' && !M.pv) M.sheet = null;
  const rt = s.runtime;
  const L = liveInfo();
  const v = cdView(L);
  const sheetOpen = voiceActive() || (M.sheet === 'pv' && M.pv) || (M.sheet === 'times' && M.times);
  let k;
  let title;
  let sub;
  if (L.kind === 'live') {
    k = L.held ? 'On now · held' : 'On now';
    title = esc(L.cur.title);
    sub = `${L.cur.presenter ? esc(L.cur.presenter) + ' · ' : ''}<span class="num">${t(L.slot ? L.slot.start : L.cur.activated_at)}–${t(L.cur.deadline)}</span>`;
  } else if (L.kind === 'rehearse') {
    k = 'Scheduled now (rehearsal)';
    title = esc(L.slot.title);
    sub = `<span class="num">${t(L.slot.start)}–${t(L.slot.end)}</span>`;
  } else if (!s.agenda) { k = 'No agenda'; title = 'Nothing loaded'; sub = 'Import a CSV on the laptop.'; }
  else if (L.kind === 'end') { k = 'End of day'; title = 'Agenda complete'; sub = ''; }
  else { k = L.kind === 'pre' ? 'Before the show' : L.idleHold ? 'Idle · on hold' : 'Gap'; title = L.next ? `Next at ${t(L.next.start)}` : 'Nothing scheduled'; sub = L.next ? esc(full(L.next)) : ''; }
  const tag = rt.armed ? '<span class="tally">LIVE</span>' : `<span class="safe">${ic('shield')}DISARMED</span>`;
  const nx = L.kind === 'live' || L.kind === 'rehearse' ? rt.next : null;
  const top = $('#m-top');
  top.className = 'm-top' + (rt.armed ? '' : ' rehearsal') + (sheetOpen ? ' compact' : '');
  setHTML(top, `<div class="m-status">${tag}${connChip()}${L.kind === 'live' && L.held ? `<span class="btag held">${ic('hold')}Held</span>` : ''}
      ${!rt.armed && s.agenda ? `<button type="button" class="btn primary" data-mact="arm" data-k="marm" ${paused() ? 'disabled' : ''}>${ic('shield')}Arm…</button>` : ''}</div>
    <div class="m-now"><div><div class="k">${esc(k)}</div><div class="ttl">${title}</div><div class="meta">${sub}</div></div>
      <div><div class="m-cd num" data-bind="mcd" data-live role="timer" aria-label="Time left"></div><div class="cdstate" data-bind="mcdstate" data-live></div></div></div>
    <div class="m-next">${nx ? `<span>Next <b class="num">${t(nx.start)}</b> ${esc(label(nx))}</span>` : ''}<span>${esc(offsetText())}</span></div>
    <div class="m-chipsrow" id="m-chips">${chipsHtml(V, { short: true })}</div>`);
  let ban = '';
  if (paused()) ban += `<div class="m-banner offline" role="status">${ic('sync')}<span>This phone is reconnecting. Controls are paused; the C17 keeps timing on its own.</span></div>`;
  if (M.stale) ban += `<div class="m-banner stale" role="alert">${ic('warn')}<span>Schedule changed by ${esc(M.stale.by)} at ${esc(M.stale.at)} — your preview was discarded.</span>${M.stale.intent ? '<button type="button" class="btn" data-mact="repv" data-k="mrepv">Re-preview</button>' : ''}<button type="button" class="btn" data-mact="dstale" data-k="mdst">OK</button></div>`;
  if (V.st === 'error' && V.error) ban += `<div class="m-banner voiceoff" role="status">${ic('micoff')}<span>${esc(voiceErrorText())}</span></div>`;
  setHTML($('#m-banner'), ban);
  let mid;
  if (voiceActive()) mid = voiceSheet();
  else if (M.sheet === 'pv' && M.pv) mid = pvSheet();
  else if (M.sheet === 'times' && M.times) mid = timesSheet();
  else mid = list();
  setHTML($('#m-mid'), mid);
  setHTML($('#m-tray'), M.sel.size && !voiceActive() && M.sheet !== 'times' ? tray() : '');
  setHTML($('#m-thumb'), thumb());
  tickPhone();
}

function mState(L, v) {
  if (L.kind === 'live' || L.kind === 'rehearse') return L.remaining <= 0 ? `${ic('err')}over by ${overtime(L.remaining).slice(1)}` : L.level === 'warning' || L.level === 'final' ? `${ic('warn')}wrap up` : 'left';
  return L.next ? `until ${t(L.next.start)}` : '';
}

function list() {
  const ss = slots();
  const s0 = A.snap;
  const act = s0.runtime.armed && s0.runtime.current ? s0.runtime.current.slot_id : null;
  const done = ss.filter((x) => x.locked);
  const rows = ss.filter((x) => !x.locked).map((x) => {
    const a = M.sel.has(EP(x.id, 'start'));
    const b = M.sel.has(EP(x.id, 'end'));
    const chip = (part, txt, on) => `<button type="button" class="m-chip" data-mact="pick" data-id="${esc(x.id)}" data-part="${part}" data-k="mc-${esc(x.id)}-${part}" aria-pressed="${on}" aria-label="${txt} of ${esc(full(x))}">${on ? ic('check') : ''}${txt}</button>`;
    const was = x.edited && x.baseline_start ? ` · <span class="was">was ${t(x.baseline_start)}–${t(x.baseline_end)}</span>` : '';
    return `<li class="m-row${x.id === act ? ' now' : ''}"><div class="t"><b>${esc(x.title)}</b><span class="tm">${t(x.start)}–${t(x.end)}</span></div>
      <div class="sub">${x.id === act ? '<span class="btag now">On now</span> ' : ''}${esc(x.presenter || TYPE_WORD[x.type] || '')}${was}</div>
      <div class="m-chips">${chip('s', 'Start', a && !b)}${chip('w', 'Whole', a && b)}${chip('e', 'End', b && !a)}<button type="button" class="m-chip" data-mact="times" data-id="${esc(x.id)}" data-k="mt-${esc(x.id)}" aria-label="Exact times of ${esc(full(x))}">Times</button></div></li>`;
  }).join('');
  if (!ss.length) return '<p class="m-empty">No agenda is loaded. Import a CSV from the laptop (Setup › Import CSV).</p>';
  return `<div class="m-h"><span>Adjust the schedule</span>${M.sel.size ? '<button type="button" class="btn" data-mact="clear" data-k="mclr">Clear</button>' : ''}</div>
    ${done.length ? `<div class="m-done">${ic('lock')}${plural(done.length, 'finished slot')} locked</div>` : ''}<ul class="m-list">${rows}</ul>`;
}

function tray() {
  const g = groups(M.sel);
  const what = g.map(({ s, a, b }) => `${label(s)} (${a && b ? 'whole' : a ? 'start' : 'end'})`).join(', ');
  return `<div class="m-tray"><div class="k"><span><b>${plural(M.sel.size, 'endpoint')}</b> · ${esc(what)}</span></div>
    <div class="m-q" role="group" aria-label="Move the selection">${[-5, -1, 1, 5].map((d) => `<button type="button" class="btn" data-mact="q" data-d="${d}" data-k="mq${d}">${signed(d)}</button>`).join('')}</div></div>`;
}

function diffHtml(view) {
  return `<ul class="m-diff">${view.rows.map((r) => {
    const d0 = Math.round((r.b1 - r.b0) / 60000);
    const d1 = Math.round((r.a1 - r.a0) / 60000);
    return `<li><span><b>${esc(label(r.s))}</b>${d1 < d0 ? ` <span class="short">−${d0 - d1} min</span>` : ''}</span><span class="tm${view.bad.has(r.id) ? ' bad' : ''}">${t(new Date(r.a0).toISOString())}–${t(new Date(r.a1).toISOString())}</span><span class="old">was ${t(new Date(r.b0).toISOString())}–${t(new Date(r.b1).toISOString())}</span></li>`;
  }).join('')}</ul>`;
}

function issuesHtml(view, pv) {
  const checking = pv.pending || !pv.res;
  return `<ul class="issues">${view.conflicts.map((c) => `<li class="e">${ic('err')}<span>${esc(c.message)}</span></li>`).join('')}
    ${view.shortened.map((w) => `<li class="w">${ic('warn')}<span>${esc(w.text)}</span></li>`).join('')}
    ${view.warnings.map((w) => `<li class="${w.requires_ack ? 'w' : 'i'}">${ic(w.requires_ack ? 'warn' : w.code === 'current_deadline_changes' ? 'clock' : 'info')}<span>${esc(w.message)}</span></li>`).join('')}
    ${pv.err ? `<li class="e">${ic('err')}<span>${esc(pv.err)}</span></li>` : ''}
    ${!checking && view.valid ? `<li class="i">${ic('check')}<span>Nothing else moves.</span></li>` : ''}
    ${!checking && !view.valid && !pv.err ? `<li class="i">${ic('info')}<span>Nothing is applied while there is a conflict.</span></li>` : ''}</ul>`;
}

function pvSheet() {
  const pv = M.pv;
  const view = pvView(pv);
  const checking = (pv.pending || !pv.res) && !pv.err;
  const ok = view.valid && !pv.err;
  const sw = pv.res && (pv.res.warnings || []).some((w) => w.code === 'active_slot_changes');
  const ack = needsAck(pv);
  const what = pv.intent.kind === 'shift' ? `${signed(pv.intent.delta)} min` : 'exact times';
  return `<div class="m-sheet" role="region" aria-labelledby="mpvH"><div class="hd pv${ok || checking ? '' : ' bad'}" id="mpvH">${ic(ok || checking ? 'info' : 'err')}PREVIEW — not live · ${esc(what)}</div>
    <div class="bd"><div class="m-card"><div class="sum">${checking ? ic('sync') + 'Checking…' : ok ? ic('check') + 'Valid' : ic('err') + 'Cannot apply'}</div>${diffHtml(view)}${issuesHtml(view, pv)}</div>
    <p class="hint m-hint">The C17 and projector keep the live schedule until you confirm.</p></div>
    <div class="ft"><button type="button" class="btn" data-mact="pvno" data-k="mpvno">Cancel</button>
    <button type="button" class="btn ${ack ? 'danger' : 'primary'}" data-mact="pvyes" data-k="mpvyes" ${canApply(pv) ? '' : 'disabled'}>${pv.applying ? 'Applying…' : sw ? 'Switch now and apply' : ack ? 'Confirm anyway' : 'Confirm'}</button></div></div>`;
}

function timesSheet() {
  const s = slotById(M.times.id);
  if (!s) { M.times = null; M.sheet = null; return list(); }
  return `<div class="m-sheet" role="region" aria-labelledby="mtH"><div class="hd voice" id="mtH">${ic('clock')}Exact times · ${esc(label(s))}</div>
    <div class="bd plain"><p class="meta">${esc(full(s))} · now ${t(s.start)}–${t(s.end)}</p><div class="row"><label class="field"><span>Start (24 h)</span><input class="inp num" id="mtS" data-k="mtS" inputmode="numeric" autocomplete="off" value="${esc(M.times.s)}"></label>
    <label class="field"><span>End (24 h)</span><input class="inp num" id="mtE" data-k="mtE" inputmode="numeric" autocomplete="off" value="${esc(M.times.e)}"></label></div><p class="err">${esc(M.times.err || '')}</p></div>
    <div class="ft"><button type="button" class="btn" data-mact="tno" data-k="mtno">Cancel</button><button type="button" class="btn pv" data-mact="tpv" data-k="mtpv">Preview</button></div></div>`;
}

function voiceSheet() {
  const conf = V.st === 'confirm' && V.confirm;
  return `<div class="m-sheet" role="region" aria-label="Voice"><div class="hd ${conf ? 'pv' : 'voice'}">${voiceHead()}</div>
    <div class="bd${conf ? '' : ' plain'}" aria-live="polite">${voiceBodyHtml()}</div>
    <div class="ft">${conf ? confirmButtons() : `<button type="button" class="btn full" data-vact="stop" data-k="vstop">${ic('micoff')}Stop voice</button>`}</div></div>`;
}

function thumb() {
  const H = holdInfo();
  const N = nextInfo();
  const U = undoInfo();
  const Mu = muteInfo();
  const mic = micInfo();
  const off = paused();
  return `<div class="m-live"><button type="button" class="lbtn ${H.held ? 'release' : 'hold'}" data-mact="${H.held ? 'release' : 'hold'}" data-k="mhold" ${H.disabled || off ? 'disabled' : ''}><b>${ic(H.held ? 'play' : 'hold')}${H.main}</b><span>${esc(H.sub)}</span></button>
    <button type="button" class="lbtn next" data-mact="next" data-k="mnext" ${N.disabled || off ? 'disabled' : ''}><b>${ic('next')}Next</b><span>${esc(N.sub)}</span></button></div>
    <div class="m-sec"><button type="button" class="btn" data-mact="undo" data-k="mundo" ${U.disabled || off ? 'disabled' : ''} aria-label="Undo: ${esc(U.sub)}">${ic('undo')}Undo<small>${esc(U.short)}</small></button>
    <button type="button" class="btn" data-mact="mute" data-k="mmute" aria-pressed="${Mu.muted}" ${off ? 'disabled' : ''}>${ic(Mu.muted ? 'mute' : 'sound')}${Mu.muted ? 'Unmute' : 'Mute'}<small>${esc(Mu.short)}</small></button>
    <button type="button" class="btn mic" data-mact="mic" data-k="mmic" data-v="${mic.st}" ${mic.disabled ? 'disabled' : ''} aria-label="Voice: ${esc(mic.main)}. ${esc(mic.sub)}">${ic(mic.icon)}${esc(mic.main)}<small>${esc(mic.sub)}</small></button></div>`;
}

// --- actions --------------------------------------------------------------------------

function previewDelta(d) {
  if (!d || !M.sel.size) { cancelPreview(M, true); M.sheet = null; render(); return; }
  M.sheet = 'pv';
  requestPreview(M, { kind: 'shift', eps: [...M.sel], delta: d }, { src: 'phone' });
}

function pick(id, part) {
  const s = slotById(id);
  if (!s || s.locked) return;
  const a = M.sel.has(EP(id, 'start'));
  const b = M.sel.has(EP(id, 'end'));
  const on = part === 'w' ? a && b : part === 's' ? a && !b : b && !a;
  M.sel.delete(EP(id, 'start'));
  M.sel.delete(EP(id, 'end'));
  if (!on) {
    if (part !== 'e') M.sel.add(EP(id, 'start'));
    if (part !== 's') M.sel.add(EP(id, 'end'));
  }
  if (M.pv && M.pv.intent.kind === 'shift') previewDelta(M.pv.intent.delta);
  const g = groups(M.sel);
  say(M.sel.size ? `${plural(M.sel.size, 'endpoint')} selected in ${plural(g.length, 'slot')}` : 'Selection cleared');
  render();
}

function confirmPv() {
  const pv = M.pv;
  if (!canApply(pv)) return;
  // The sheet itself is the confirmation: its button reads "Switch now and apply"
  // when the edit changes what is on now.
  const acks = (pv.res.warnings || []).filter((w) => w.requires_ack).map((w) => w.code);
  applyPreview(M, { acks, confirmed: true });
}

function onClick(e) {
  const vb = e.target.closest('[data-vact]');
  if (vb && !vb.disabled) {
    if (vb.dataset.vact === 'confirm') voiceConfirm();
    else if (vb.dataset.vact === 'cancel') voiceCancel();
    else if (vb.dataset.vact === 'stop') voiceStop();
    return;
  }
  const b = e.target.closest('[data-mact]');
  if (!b || b.disabled) return;
  const id = b.dataset.id;
  switch (b.dataset.mact) {
    case 'hold': doHold(); break;
    case 'release': doRelease(); break;
    case 'next': doNext(); break;
    case 'undo': doUndo(); break;
    case 'mute': doMute(); break;
    case 'mic': micClick(); break;
    case 'arm': armDialog(V); break;
    case 'pick': pick(id, b.dataset.part); break;
    case 'clear': M.sel.clear(); cancelPreview(M, true); M.sheet = null; render(); say('Selection cleared'); break;
    case 'q': previewDelta((M.pv && M.pv.intent.kind === 'shift' ? M.pv.intent.delta : 0) + +b.dataset.d); break;
    case 'pvno': cancelPreview(M); M.sheet = null; render(); break;
    case 'pvyes': confirmPv(); break;
    case 'times': {
      const s = slotById(id);
      if (!s) break;
      M.times = { id, s: t(s.start), e: t(s.end), err: '' };
      cancelPreview(M, true);
      M.sheet = 'times';
      render();
      break;
    }
    case 'tno': M.times = null; M.sheet = null; render(); break;
    case 'tpv': {
      const tm = M.times;
      const s = slotById(tm.id);
      const a = parseHHMM(tm.s);
      const z = parseHHMM(tm.e);
      if (!a || !z) { tm.err = 'Use 24-hour HH:MM, for example 13:05.'; render(); break; }
      if (a === t(s.start) && z === t(s.end)) { tm.err = 'Those are the current times.'; render(); break; }
      tm.err = '';
      M.sheet = 'pv';
      requestPreview(M, { kind: 'times', slot: s.id, start: a, end: z }, { src: 'phone', immediate: true });
      break;
    }
    case 'repv': M.sheet = 'pv'; rePreview(M); break;
    case 'dstale': M.stale = null; render(); break;
    default: break;
  }
}

export function phoneSnapshot(s) { if (onRevision(M, s)) M.sheet = null; }

export function tickPhone() {
  if (!A.snap || !M.built) return;
  const L = liveInfo();
  const v = cdView(L);
  const cd = document.querySelector('#m-top [data-bind="mcd"]');
  if (cd) { if (cd.textContent !== v.big) cd.textContent = v.big; const c = `m-cd num ${v.cls}`; if (cd.className !== c) cd.className = c; }
  const cs = document.querySelector('#m-top [data-bind="mcdstate"]');
  if (cs) { const h = mState(L, v); if (cs._h !== h) { cs._h = h; cs.innerHTML = h; } const c = `cdstate ${v.cls}`; if (cs.className !== c) cs.className = c; }
}

export function paintPhoneOutput() {
  const c = $('#m-chips');
  if (c) { const h = chipsHtml(V, { short: true }); if (c._h !== h) { c._h = h; c.innerHTML = h; } }
}

