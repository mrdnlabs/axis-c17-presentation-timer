// Desktop moderator: app bar, show band, live deck (On now + countdown, the C17
// mirror centre stage, Up next + schedule offset, live buttons), vertical
// timeline editor with Start/End grip handles and block bodies, drag with a
// local projection, and the side
// panel (Selection, Move by, Preview, Exact times, Room view, Activity).

import {
  A, client, render, paused, tz, slots, slotById, label, full, t, liveInfo, cdView, offsetText, holdInfo, nextInfo,
  undoInfo, muteInfo, chipsHtml, connChip, preflight, checksHtml, doHold, doRelease, doNext, doMute, doUndo, askUndo,
  keepUndo, armDialog, disarmDialog, resetHistoryDialog, logHtml, agendaLine, PAUSED_MSG, role, TYPE_WORD, markMine,
} from './app.js';
import {
  EP, epId, newCtx, groups, partWord, visibleEps, prune, followingEps, project, pvView, needsAck, canApply,
  requestPreview, cancelPreview, applyPreview, onRevision, rePreview, intentLabel,
} from './edits.js';
import { V, micClick, micInfo, voiceActive, voiceHead, voiceBodyHtml, confirmButtons, voiceConfirm, voiceCancel, voiceStop, voiceErrorText } from './voice-ui.js';
import { openDetails, openCreate, openDelete } from './slots.js';
import { openImport } from '../shared/importer.js';
import { c17Html, paintC17, viewFromOutput, rehearsalView } from '../shared/c17.js';
import { roomModel, roomHtml, tickRoom } from '../shared/projector.js';
import { esc, hhmmss, ms, plural, signed, parseHHMM, parseDelta, countdown } from '../shared/format.js';
import { $, ic, toast, say, keepFocus, setHTML, morph, applyGeom, observeScale, dialogOpen } from '../shared/ui.js';

export const D = Object.assign(newCtx('desk'), {
  anchor: null, focus: null, multi: false, drag: null, pxm: 4, deltaText: '', deltaErr: '',
  times: { s: null, e: null, err: '' }, following: null, openLog: false, setupOpen: false, built: false,
  range: null, rulerSig: '', scrolled: false,
});

D.onApplied = () => { D.deltaText = ''; D.deltaErr = ''; D.times = { s: null, e: null, err: '' }; };

const TOP = 14;
const iso = (v) => new Date(v).toISOString();
const Y = (v) => Math.round(((v - D.range.t0) / 60000) * D.pxm + TOP);

// --- skeleton ---------------------------------------------------------------------

function build() {
  const root = $('#desk');
  root.innerHTML = `<header class="appbar" id="dk-appbar"></header><div id="dk-band"></div><div id="dk-notice"></div>
    <div id="dk-deck" class="deck"></div>
    <div class="work">
      <section class="tl" aria-labelledby="tlTitle"><div id="dk-tlhead"></div>
        <div class="tlscroll" id="tlscroll"><div class="tlcanvas" id="tlcanvas"><div id="tl-static"></div><div id="tl-blocks" class="lane"></div><div id="tl-ghosts" class="lane" aria-hidden="true"></div><div id="tl-now" aria-hidden="true"></div></div></div>
      </section>
      <aside class="side" aria-label="Selection, edits and outputs">
        <div id="sd-voice"></div><div id="sd-sel"></div><div id="sd-move"></div><div id="sd-pv"></div><div id="sd-times"></div>
        <section class="panel" aria-labelledby="roomH" id="sd-room"></section><div id="sd-log"></div>
      </aside>
    </div>`;
  root.addEventListener('click', onClick);
  root.addEventListener('input', onInput);
  root.addEventListener('change', onChange);
  root.addEventListener('toggle', (e) => {
    if (e.target.id === 'logBox') D.openLog = e.target.open;
    if (e.target.id === 'setupMenu') D.setupOpen = e.target.open;
  }, true);
  const c = $('#tlcanvas');
  c.addEventListener('pointerdown', onPointerDown);
  c.addEventListener('pointermove', onPointerMove);
  c.addEventListener('pointerup', onPointerUp);
  c.addEventListener('pointercancel', () => { cancelDrag(); render(); });
  c.addEventListener('click', (e) => {
    const el = e.target.closest('[data-ep],[data-body]');
    if (!el || e.detail !== 0) return; // pointer clicks are handled on pointerup
    const T = targetOf(el);
    clickSelect(T, { shift: e.shiftKey, ctrl: e.ctrlKey || e.metaKey });
    focusTarget(T);
  });
  document.addEventListener('click', (e) => { if (!e.target.closest('#setupMenu') && D.setupOpen) { D.setupOpen = false; const m = $('#setupMenu'); if (m) m.open = false; } });
  D.built = true;
}

// --- render -----------------------------------------------------------------------

export function renderDesk() {
  if (!D.built) build();
  if (!A.snap) return;
  prune(D.sel);
  if (D.drag && D.drag.active) { renderDragFrame(); return; }
  renderTop();
  renderDeck();
  const view = pvView(D.pv);
  renderTlHead();
  renderTimeline(view);
  renderSide(view);
  paintDeskOutput();
  tickDesk();
  if (!D.scrolled && A.snap.agenda) { D.scrolled = true; scrollToNow(); }
}

function renderDragFrame() {
  const view = pvView(D.pv);
  renderTlHead();
  renderBlocks(view);
  renderGhosts(view);
  renderSide(view);
}

function setupMenu(armed) {
  const s = A.snap;
  return `<details class="menu" id="setupMenu"${D.setupOpen ? ' open' : ''}><summary data-k="setup">${ic('gear')}Setup</summary><div class="pop">
    ${armed ? `<button type="button" class="btn quiet" data-act="import" data-k="m-imp">${ic('upload')}Import CSV…</button>` : ''}
    <button type="button" class="btn quiet" data-act="create" data-k="m-add" ${s.agenda ? '' : 'disabled'}>${ic('plus')}Add a slot…</button>
    ${s.agenda ? `<a class="btn quiet" href="api/export.csv" download data-k="m-exp">${ic('download')}Export agenda (CSV)</a>` : ''}
    <a class="btn quiet" href="api/template.csv" download data-k="m-tpl">${ic('file')}CSV template</a>
    <a class="btn quiet" href="room" target="_blank" rel="noopener" data-k="m-room">${ic('projector')}Open room view ↗</a>
    <a class="btn quiet" href="../admin/" target="_blank" rel="noopener" data-k="m-admin">${ic('gear')}Settings (admin) ↗</a>
    <hr>
    ${!armed && s.runtime.history_present ? `<button type="button" class="btn quiet" data-act="reset" data-k="m-reset">${ic('sync')}Reset show history…</button>` : ''}
    ${armed ? `<button type="button" class="btn quiet" data-act="disarm" data-k="m-dis">${ic('power')}Disarm show…</button>` : `<button type="button" class="btn quiet" data-act="arm" data-k="m-arm" ${s.agenda ? '' : 'disabled'}>${ic('shield')}Arm show…</button>`}
  </div></details>`;
}

function renderTop() {
  const s = A.snap;
  const armed = s.runtime.armed;
  const user = (client.session && client.session.user) || 'moderator';
  setHTML($('#dk-appbar'), `<div class="brand"><span class="mark" aria-hidden="true"></span>C17 Presenter Timer</div>
    <div class="muted nowrap">${esc(s.agenda ? s.agenda.label : 'No agenda loaded')}</div><div class="meta nowrap">${esc(agendaLine())}</div>
    <div class="grow"></div>${connChip()}<span class="who">${esc(user)} · ${esc(role())}</span>`);
  setHTML($('#dk-band'), armed
    ? `<div class="band live"><span class="tally">LIVE</span><span class="says">Armed · the C17 and projector follow this schedule</span><div class="chips" id="dk-chips">${chipsHtml(V)}</div><div class="grow"></div>${setupMenu(true)}</div>`
    : `<div class="band rehearsal"><span class="safe">${ic('shield')}DISARMED</span><span class="says">Rehearsal · nothing is sent to the C17</span><div class="chips" id="dk-chips">${chipsHtml(V)}</div><div class="grow"></div>
       <button type="button" class="btn" data-act="import" data-k="b-imp">${ic('upload')}Import CSV…</button>
       <button type="button" class="btn primary" data-act="arm" data-k="b-arm" ${s.agenda && !paused() ? '' : 'disabled'}>${ic('shield')}Arm show…</button>${setupMenu(false)}</div>`);
  let n = '';
  if (paused()) n += `<div class="notice offline" role="status">${ic('sync')}<span>This laptop is reconnecting. Changes and live controls are paused here; the C17 keeps timing on its own.</span></div>`;
  if (D.stale) n += `<div class="notice stale" role="alert">${ic('warn')}<span>Schedule changed by ${esc(D.stale.by)} at ${esc(D.stale.at)} — your preview was discarded.${D.stale.what ? ` (${esc(D.stale.what)})` : ''}</span>${D.stale.intent ? '<button type="button" class="btn" data-act="repreview" data-k="repv">Re-preview</button>' : ''}<button type="button" class="btn" data-act="dstale" data-k="dstale">Dismiss</button></div>`;
  if (V.error && V.st === 'error') n += `<div class="notice info" role="status">${ic('micoff')}<span>${esc(voiceErrorText())}</span><button type="button" class="btn" data-act="vdismiss" data-k="vdis">Dismiss</button></div>`;
  if (s.storage_error) n += `<div class="notice err" role="alert">${ic('err')}<span>Storage problem on the device: ${esc(s.storage_error)}. Changes may not survive a restart.</span></div>`;
  if (!armed && s.runtime.disarm_reason && s.runtime.disarm_reason !== 'manual') n += `<div class="notice err" role="alert">${ic('warn')}<span>The show disarmed itself (${esc(s.runtime.disarm_reason.replace(/_/g, ' '))}). Check the device clock, then arm again.</span></div>`;
  if (!s.agenda) n += `<div class="notice info">${ic('info')}<span>No agenda is loaded. Import a CSV to start (Setup has a template).</span><button type="button" class="btn" data-act="import" data-k="n-imp">${ic('upload')}Import CSV…</button></div>`;
  setHTML($('#dk-notice'), n);
}

function renderDeck() {
  const s = A.snap;
  const rt = s.runtime;
  const L = liveInfo();
  let tag;
  let title;
  let sub;
  if (L.kind === 'live') {
    const c = L.cur;
    const sl = L.slot || c;
    const early = c.manual && ms(c.activated_at) < ms(sl.start) - 30000;
    tag = L.remaining <= 0 ? `<span class="btag now">${ic('err')}TIME</span>` : L.held ? `<span class="btag held">${ic('hold')}Held</span>` : '<span class="btag now">● On now</span>';
    title = esc(c.title);
    sub = `${c.presenter ? esc(c.presenter) + ' · ' : ''}<span class="num">${t(early ? c.activated_at : sl.start)}–${t(c.deadline)}</span>${c.type === 'break' ? ` · Break until ${t(c.deadline)}` : ''}${early ? ' · started early by Next' : ''}`;
  } else if (L.kind === 'rehearse') {
    tag = '<span class="safe">Rehearsal · scheduled now</span>';
    title = esc(L.slot.title);
    sub = `${L.slot.presenter ? esc(L.slot.presenter) + ' · ' : ''}<span class="num">${t(L.slot.start)}–${t(L.slot.end)}</span>`;
  } else if (!s.agenda) {
    tag = '<span class="btag lock">No agenda</span>'; title = 'Nothing to run yet'; sub = 'Import a CSV to start.';
  } else if (L.kind === 'end') {
    tag = '<span class="btag lock">End of day</span>'; title = 'Agenda complete'; sub = rt.armed ? 'The C17 is cleared.' : 'Nothing else is scheduled.';
  } else {
    tag = `<span class="btag lock">${L.kind === 'pre' ? 'Before the show' : L.idleHold ? `${ic('hold')}Idle · on hold` : rt.armed ? 'Gap' : 'Rehearsal · nothing on now'}</span>`;
    title = L.next ? `Next at ${t(L.next.start)}` : 'Nothing scheduled';
    sub = L.next ? esc(full(L.next)) : '';
  }
  const nowCard = `<section class="card nowcard${rt.armed ? '' : ' rehearse'}" aria-label="On now">
    <div class="k">${tag}</div><div class="ttl">${title}</div><div class="muted">${sub}</div>
    <div class="mini"><div class="cd num" data-bind="cd" data-live role="timer" aria-label="Time left"></div><div class="cdstate" data-bind="cdstate" data-live></div></div></section>`;
  // The presenter's view, centre stage: the C17 mirror at a readable size.
  const presenter = `<section class="presenter" aria-labelledby="psH">
    <div class="ps-head"><h2 id="psH">What the presenter sees</h2><span class="ps-status" data-bind="c17status" data-live></span></div>
    <div class="ps-dev">${c17Html('lg', 'deck')}</div>
    <div class="ps-foot"><span data-bind="c17note" data-live></span><span>1920 × 480 display</span></div></section>`;
  // Next card: Up next while something runs, "After that" in a gap.
  let nx = null;
  let k = 'Up next';
  if (L.kind === 'live' || L.kind === 'rehearse') nx = rt.next ? slotById(rt.next.slot_id) : null;
  else if (L.next) {
    k = 'After that';
    const after = slots().filter((x) => x.status === 'pending' && x.id !== L.next.slot_id && ms(x.start) >= ms(L.next.start));
    nx = after[0] || null;
  }
  const was = nx && nx.baseline_start && ms(nx.baseline_start) !== ms(nx.start) ? ` <span class="meta">was ${t(nx.baseline_start)}</span>` : '';
  const who = nx ? nx.presenter || TYPE_WORD[nx.type] || '' : '';
  const nextCard = `<section class="card nextcard" aria-label="${k}"><div class="k">${k}${nx ? ` · <b class="num">${t(nx.start)}</b>${was}` : ''}</div>
    <div class="ttl">${nx ? esc(nx.title) : 'Nothing scheduled'}</div><div class="muted">${nx ? `${who ? esc(who) + ' · ' : ''}<span class="num">${t(nx.start)}–${t(nx.end)}</span>` : ''}</div>
    <div class="offset">${ic('clock')}${esc(offsetText())}</div></section>`;
  const off = paused();
  const U = undoInfo();
  const mic = micInfo();
  const micBtn = (cls) => `<button type="button" class="${cls} mic" data-act="mic" data-k="dmic" data-v="${mic.st}" ${mic.disabled ? 'disabled' : ''} aria-label="Voice: ${esc(mic.main)}. ${esc(mic.sub)}"><b>${ic(mic.icon)}${esc(mic.main)}</b><span>${esc(mic.sub)}</span></button>`;
  let controls;
  if (rt.armed) {
    const H = holdInfo();
    const N = nextInfo();
    const Mu = muteInfo();
    const busy = (key) => (A.busy.has(key) ? ' busy' : '');
    controls = `<div class="controls" role="group" aria-label="Live controls">
      <button type="button" class="lbtn ${H.held ? 'release' : 'hold'}${busy('hold')}" data-act="${H.held ? 'release' : 'hold'}" data-k="dhold" ${H.disabled || off ? 'disabled' : ''}><b>${ic(H.held ? 'play' : 'hold')}${H.main}</b><span>${esc(H.sub)}</span></button>
      <button type="button" class="lbtn next${busy('next')}" data-act="next" data-k="dnext" ${N.disabled || off ? 'disabled' : ''}><b>${ic('next')}${N.main}</b><span>${esc(N.sub)}</span></button>
      <button type="button" class="lbtn${busy('undo')}" data-act="undo" data-k="dundo" ${U.disabled || off ? 'disabled' : ''}><b>${ic('undo')}Undo</b><span>${esc(U.sub)}</span></button>
      <button type="button" class="lbtn${busy('mute')}" data-act="mute" data-k="dmute" aria-pressed="${Mu.muted}" ${off ? 'disabled' : ''}><b>${ic(Mu.muted ? 'mute' : 'sound')}${Mu.main}</b><span>${esc(Mu.sub)}</span></button>
      ${micBtn('lbtn')}</div>`;
  } else {
    controls = `<section class="card rehearse armbox" aria-label="Arm show"><div class="ab-main"><div class="k"><span class="safe">${ic('shield')}Disarmed</span></div>
      <p>Hold, Next and Mute unlock when the show is armed. Until then, edit and rehearse freely.</p>
      ${checksHtml(preflight(V))}</div>
      <div class="ab-act"><div class="btnrow"><button type="button" class="btn primary" data-act="arm" data-k="arm2" ${s.agenda && !off ? '' : 'disabled'}>${ic('shield')}Arm show…</button>
      <button type="button" class="btn" data-act="undo" data-k="dundo2" ${U.disabled || off ? 'disabled' : ''} title="${esc(U.sub)}">${ic('undo')}Undo</button></div>
      ${U.disabled ? '' : `<p class="meta">Undo: ${esc(U.sub)}</p>`}
      <div class="btnrow">${micBtn('btn')}</div></div></section>`;
  }
  setHTML($('#dk-deck'), `<div class="hero">${nowCard}${presenter}${nextCard}</div>${controls}`);
  observeScale($('#dk-deck'));
}

function renderTlHead() {
  const pv = D.pv;
  let bar = '';
  if (D.following) {
    const f = slotById(epId(D.following.eps[0]));
    const l = slotById(epId(D.following.eps[D.following.eps.length - 1]));
    bar += `<div class="sfbar" role="status">${ic('shift')}<span>Shift following adds ${plural(D.following.eps.length, 'endpoint')} after ${t(iso(D.following.after))}: ${esc(f ? f.title : '')} to ${esc(l ? l.title : '')}. Dashed handles = added by Shift following; a move or nudge previews them too.</span>
      <button type="button" class="btn" data-act="sf-no" data-k="sfn">Cancel</button><button type="button" class="btn primary" data-act="sf-yes" data-k="sfy">Add to selection</button></div>`;
  }
  if (pv) {
    const bad = !!pv.err || (pv.res ? !pv.res.valid : pv.local && !pv.local.ok);
    let state;
    if (pv.err) state = pv.err;
    else if (pv.dragging) state = pv.local.ok ? 'release to apply' : 'conflict · releasing applies nothing';
    else if (pv.applying) state = 'applying…';
    else if (pv.pending || !pv.res) state = 'checking…';
    else if (pv.res.valid) state = needsAck(pv) ? 'changes what is on now' : 'valid';
    else state = `${plural((pv.res.conflicts || []).length, 'conflict')}, cannot apply`;
    bar += `<div class="pvbar${bad ? ' bad' : ''}" role="status"><span>${ic(bad ? 'err' : 'info')}</span><span>PREVIEW — not live</span><span class="pvdesc">${esc(pv.label)} · ${esc(state)}</span>
      ${pv.dragging ? '<span>Esc cancels</span>' : `<button type="button" class="btn" data-act="pv-cancel" data-k="pvc">Cancel · Esc</button><button type="button" class="btn go" data-act="pv-apply" data-k="pva" ${canApply(pv) ? '' : 'disabled'}>Apply · Enter</button>`}</div>`;
  }
  setHTML($('#dk-tlhead'), `<div class="tlbar"><h2 id="tlTitle">Timeline</h2>
    <button type="button" class="switch" role="switch" aria-checked="${D.multi}" data-act="multi" data-k="multi"><span class="knob" aria-hidden="true"></span>Multi-select</button>
    <button type="button" class="btn" data-act="sf" data-k="sfb" aria-pressed="${!!D.following}" ${D.sel.size ? '' : 'disabled'}>${ic('shift')}Shift following</button>
    <button type="button" class="btn" data-act="create" data-k="addslot" ${A.snap.agenda ? '' : 'disabled'}>${ic('plus')}Add slot</button>
    <button type="button" class="btn" data-act="now" data-k="gonow">${ic('clock')}Now</button>
    <label class="field zoom"><span>Scale</span><select class="inp auto" id="zoom" data-k="zoom">${[3, 4, 6, 8].map((z) => `<option value="${z}"${z === D.pxm ? ' selected' : ''}>${z} px/min</option>`).join('')}</select></label></div>
    <p class="tlhint">${D.multi ? 'Multi-select is on: tap a Start or End handle, or a block, to add or remove it. Drag a selected part to move the selection.' : 'Drag a Start or End handle to move that boundary; drag a block to move the whole slot. Shift-click selects a range, Ctrl/⌘-click adds or removes.'} ↑ ↓ nudge 1 min (Shift: 5). Enter applies, Esc cancels.</p>${bar}`);
}

// --- timeline -----------------------------------------------------------------------

function computeRange() {
  const ss = slots();
  if (!ss.length) return null;
  let lo = Infinity;
  let hi = -Infinity;
  for (const s of ss) {
    lo = Math.min(lo, ms(s.start), s.baseline_start ? ms(s.baseline_start) : Infinity);
    hi = Math.max(hi, ms(s.end), s.baseline_end ? ms(s.baseline_end) : -Infinity);
  }
  const q = 15 * 60000;
  return { t0: Math.floor((lo - 2 * q) / q) * q, t1: Math.ceil((hi + 2 * q) / q) * q };
}

function renderTimeline(view) {
  const r = computeRange();
  const blocks = $('#tl-blocks');
  if (!r) {
    D.range = null;
    $('#tl-static').innerHTML = '';
    blocks.innerHTML = '<p class="empty m-empty">No agenda. Import a CSV to see the timeline.</p>';
    blocks._html = '';
    D.rulerSig = '';
    $('#tl-ghosts').innerHTML = '';
    $('#tl-now').innerHTML = '';
    $('#tlcanvas').style.height = '200px';
    return;
  }
  D.range = r;
  const sig = `${r.t0}|${r.t1}|${D.pxm}|${tz()}`;
  if (sig !== D.rulerSig) { D.rulerSig = sig; renderRuler(); }
  renderBlocks(view);
  renderGhosts(view);
  renderNow();
}

function renderRuler() {
  const { t0, t1 } = D.range;
  let h = '';
  for (let m = t0; m <= t1; m += 15 * 60000) {
    const lab = t(iso(m));
    const hr = lab.endsWith(':00');
    h += `<div class="gl${hr ? ' h' : ''}" data-gt="${Y(m)}"></div><div class="tick${hr ? ' h' : ''}" data-gt="${Y(m)}">${lab}</div>`;
  }
  const st = $('#tl-static');
  st.innerHTML = h + '<div class="wascol" id="tl-was" aria-hidden="true"></div>';
  applyGeom(st);
  $('#tlcanvas').style.height = (Y(t1) + TOP) + 'px';
}

const STATUS_WORD = { completed: 'Done', advanced: 'Ended by Next', missed: 'Missed', removed: 'Removed' };

function wasText(s) {
  if (!s.baseline_start) return '<span class="was">added after import</span>';
  const ds = ms(s.start) !== ms(s.baseline_start);
  const de = ms(s.end) !== ms(s.baseline_end);
  if (ds && de) return `<span class="was">was ${t(s.baseline_start)}–${t(s.baseline_end)}</span>`;
  if (ds) return `<span class="was">start was ${t(s.baseline_start)}</span>`;
  if (de) return `<span class="was">end was ${t(s.baseline_end)}</span>`;
  return '';
}

function renderBlocks(view) {
  if (!D.range) return;
  const s0 = A.snap;
  const rt = s0.runtime;
  const ss = slots();
  const fol = view.following.size ? view.following : new Set(D.following ? D.following.eps : []);
  const changed = new Set(view.rows.map((r) => r.id));
  let h = '';
  for (let i = 0; i < ss.length - 1; i++) {
    const a = ss[i];
    const b = ss[i + 1];
    if (ms(b.start) > ms(a.end)) h += `<div class="gap" data-gt="${Y(ms(a.end))}" data-gh="${Math.round(((ms(b.start) - ms(a.end)) / 60000) * D.pxm)}">Gap ${t(a.end)}–${t(b.start)}</div>`;
  }
  for (const s of ss) {
    const a = D.sel.has(EP(s.id, 'start'));
    const b = D.sel.has(EP(s.id, 'end'));
    const pa = fol.has(EP(s.id, 'start'));
    const pb = fol.has(EP(s.id, 'end'));
    const lock = s.locked;
    const isNow = rt.armed && rt.current && rt.current.slot_id === s.id;
    const sched = !rt.armed && rt.would_be_active && rt.would_be_active.slot_id === s.id;
    const held = rt.hold && rt.hold.slot_id === s.id;
    const moved = changed.has(s.id);
    const hit = view.bad.has(s.id);
    // sel-s / sel-e light the edge a selected handle moves; pend-* dash it.
    const cls = ['blk', s.type, lock && 'done', (isNow || sched) && 'now', a && b && 'whole', pa && pb && 'pendwhole', hit && 'conflict', moved && 'dim', (a || b) && 'selany',
      a ? 'sel-s' : pa && 'pend-s', b ? 'sel-e' : pb && 'pend-e'].filter(Boolean).join(' ');
    const conf = hit && !moved ? view.conflicts.find((c) => (c.slot_ids || []).includes(s.id)) : null;
    const tags = [
      isNow && !held && '<span class="btag now">● On now</span>',
      sched && '<span class="btag lock">Scheduled now</span>',
      held && `<span class="btag held">${ic('hold')}Held</span>`,
      lock && `<span class="btag lock">${ic('lock')}${STATUS_WORD[s.status] || 'Done'}</span>`,
      (pa || pb) && '<span class="btag add">+ added by Shift following</span>',
    ].filter(Boolean).join('');
    const tab = (edge) => {
      const k = EP(s.id, edge);
      const on = edge === 'start' ? a : b;
      const pend = edge === 'start' ? pa : pb;
      const at = edge === 'start' ? s.start : s.end;
      const nm = edge === 'start' ? 'Start' : 'End';
      const aria = `${nm} of ${full(s)}, ${t(at)}${on ? ', selected' : ''}${pend ? ', added by Shift following' : ''}${lock ? ', locked' : ''}`;
      // Grip = "drag me" (three lines: the resize-an-edge convention); a lock once finished.
      return `<button type="button" class="tab ${edge === 'start' ? 's' : 'e'}${on ? ' sel' : ''}${pend ? ' pend' : ''}" data-ep="${esc(k)}" data-k="t-${esc(k)}" aria-pressed="${on}" aria-label="${esc(aria)}" ${lock ? 'disabled' : ''}>${lock ? ic('lock', 'tlk') : ic('grip', 'grip')}<span class="tn">${nm}</span><span class="num">${t(at)}</span></button>`;
    };
    const dur = Math.round((ms(s.end) - ms(s.start)) / 60000);
    const bodyAria = `${full(s)}, ${t(s.start)} to ${t(s.end)}${a && b ? ', whole slot selected' : ''}${lock ? ', finished and locked' : ''}${isNow ? ', on now' : ''}`;
    h += `<div class="${cls}" data-slot="${esc(s.id)}" data-gt="${Y(ms(s.start)) + 1}" data-gh="${Math.max(8, Math.round(dur * D.pxm) - 2)}">${tab('start')}
      <button type="button" class="bodyb" data-body="${esc(s.id)}" data-k="b-${esc(s.id)}" aria-pressed="${a && b}" aria-label="${esc(bodyAria)}"${lock ? ' aria-disabled="true"' : ''}>
        <span class="bt">${tags}<b>${esc(s.title)}</b><span class="muted">${esc(s.presenter || TYPE_WORD[s.type] || '')}</span></span>
        <span class="bm">${dur} min ${wasText(s)} ${conf ? `<span class="why">${ic('err')} conflict</span>` : ''}</span></button>${tab('end')}</div>`;
  }
  const el = $('#tl-blocks');
  if (el._html !== h) { el._html = h; keepFocus(() => morph(el, h)); }
  applyGeom(el);
  const was = $('#tl-was');
  if (was) {
    was.innerHTML = ss.filter((s) => s.edited && s.baseline_start).map((s) => `<div class="wasmark" data-gt="${Y(ms(s.baseline_start)) + 1}" data-gh="${Math.max(4, Math.round(((ms(s.baseline_end) - ms(s.baseline_start)) / 60000) * D.pxm) - 2)}" title="${esc(label(s))} was ${t(s.baseline_start)}–${t(s.baseline_end)}"></div>`).join('');
    applyGeom(was);
  }
}

function renderGhosts(view) {
  const el = $('#tl-ghosts');
  if (!D.range) { el.innerHTML = ''; return; }
  let h = '';
  for (const r of view.rows) {
    const bad = view.bad.has(r.id);
    const top = Y(Math.min(r.a0, r.a1));
    const ht = Math.max(Math.round((Math.abs(r.a1 - r.a0) / 60000) * D.pxm), 8);
    const ds = Math.round((r.a0 - r.b0) / 60000);
    const de = Math.round((r.a1 - r.b1) / 60000);
    const conf = view.conflicts.find((c) => (c.slot_ids || []).includes(r.id));
    const sh = view.shortened.find((w) => w.id === r.id);
    const why = conf ? `<span class="gwhy bad">${ic('err')} ${esc(conf.message)}</span>`
      : sh ? `<span class="gwhy bad">${ic('warn')} ${esc(sh.text)}</span>`
        : `<span class="gwhy">${esc(label(r.s))}${ds === de && ds ? ' ' + signed(ds) + ' min' : ''}</span>`;
    h += `<div class="ghost${bad ? ' bad' : ''}" data-gt="${top}" data-gh="${ht}"><div class="ghead">${ds ? `<span class="gtab">Start ${t(iso(r.b0))} → ${t(iso(r.a0))}</span>` : ''}${why}</div>${de ? `<span class="gtab e">End ${t(iso(r.b1))} → ${t(iso(r.a1))}</span>` : ''}</div>`;
  }
  el.innerHTML = h;
  applyGeom(el);
}

function renderNow() {
  const el = $('#tl-now');
  const now = client.now();
  const on = D.range && now >= D.range.t0 && now <= D.range.t1;
  const html = on ? `${A.snap.runtime.armed ? '<div class="past"></div>' : ''}<div class="nowline"><b class="num"></b></div>` : '';
  if (el._html !== html) { el._html = html; el.innerHTML = html; }
  tickNow();
}

function tickNow() {
  const nl = document.querySelector('#tl-now .nowline');
  if (!nl || !D.range) return;
  const now = client.now();
  const y = Y(now);
  nl.style.top = y + 'px';
  const lab = hhmmss(now, tz());
  if (nl.firstElementChild.textContent !== lab) nl.firstElementChild.textContent = lab;
  const p = document.querySelector('#tl-now .past');
  if (p) p.style.height = y + 'px';
}

export function scrollToNow() {
  const sc = $('#tlscroll');
  if (!sc || !D.range) return;
  const now = Math.min(Math.max(client.now(), D.range.t0), D.range.t1);
  sc.scrollTop = Math.max(0, Y(now) - sc.clientHeight / 3);
}

// --- side panel ------------------------------------------------------------------------

function renderSide(view) {
  const g = groups(D.sel);
  const n = D.sel.size;
  const folKeys = view.following.size ? [...view.following] : D.following ? D.following.eps : [];
  const pend = groups(new Set(folKeys));
  const li = ({ s, a, b }, p) => `<li><span class="who2"><b>${esc(label(s))}</b><span>${esc(s.presenter ? s.title : TYPE_WORD[s.type] || '')} · <span class="num">${a && b ? t(s.start) + '–' + t(s.end) : t(a ? s.start : s.end)}</span></span></span><span class="part${p ? ' pend' : ''}">${p ? '+ ' : ''}${partWord(a, b)}</span>${p ? '' : `<button type="button" class="xbtn" data-act="unsel" data-id="${esc(s.id)}" data-k="x-${esc(s.id)}" aria-label="Remove ${esc(label(s))} from the selection">${ic('x')}</button>`}</li>`;
  const sel = `<section class="panel" aria-labelledby="selH"><h2 id="selH">Selection <span class="meta">${n ? `${plural(n, 'endpoint')} in ${plural(g.length, 'slot')}` : 'none'}</span></h2>
    ${n ? `<ul class="sellist">${g.map((x) => li(x)).join('')}</ul>` : '<p class="empty">Nothing selected. Click a <b>Start</b> or <b>End</b> handle to pick one boundary, or a block for the whole slot.</p>'}
    ${pend.length ? `<p class="hint">Added by Shift following${D.following ? ', not yet accepted' : ''}:</p><ul class="sellist">${pend.map((x) => li(x, true)).join('')}</ul>` : ''}
    ${n ? '<div class="btnrow"><button type="button" class="btn" data-act="clear" data-k="clr">Clear selection</button></div>' : ''}</section>`;
  const pv = D.pv;
  const d = pv && pv.intent.kind === 'shift' ? pv.intent.delta : null;
  const move = `<section class="panel" aria-labelledby="mvH"><h2 id="mvH">Move selection</h2>
    <div class="row"><label class="field"><span>Move by, in minutes (+ later, − earlier)</span><input class="inp num" id="deltaIn" data-k="deltaIn" inputmode="numeric" autocomplete="off" placeholder="+5 or -2" value="${esc(D.deltaText)}" aria-invalid="${!!D.deltaErr}" aria-describedby="deltaErr" ${n ? '' : 'disabled'}></label></div>
    <div class="quick" role="group" aria-label="Nudge the preview">${[-5, -1, 1, 5].map((x) => `<button type="button" class="btn" data-act="nudge" data-d="${x}" data-k="q${x}" ${n ? '' : 'disabled'}>${signed(x)}</button>`).join('')}</div>
    <div class="btnrow"><button type="button" class="btn pv" data-act="d-preview" data-k="dpv" ${n ? '' : 'disabled'}>Preview</button><button type="button" class="btn primary" data-act="pv-apply" data-k="dap" ${canApply(pv) && d != null ? '' : 'disabled'}>Apply${d != null ? ' ' + signed(d) + ' min' : ''}</button></div>
    <p class="err" id="deltaErr">${esc(D.deltaErr || '')}</p></section>`;
  setHTML($('#sd-voice'), voicePanel());
  setHTML($('#sd-sel'), sel);
  setHTML($('#sd-move'), move);
  setHTML($('#sd-pv'), pv ? pvPanel(pv, view) : '');
  setHTML($('#sd-times'), timesPanel());
  setHTML($('#sd-room'), `<h2 id="roomH">Room view <span class="meta">${A.snap.runtime.armed ? 'live' : 'agenda only'}</span></h2>
    <div class="outs"><figure><div class="scalebox stage" id="roomThumb" aria-hidden="true"><div class="pcanvas" data-base="1920" data-live></div></div>
    <figcaption>${pv ? 'Unchanged by your preview: it updates only after Apply.' : 'What the room sees on the projector.'} <a href="room" target="_blank" rel="noopener">Open ↗</a></figcaption></figure></div>`);
  setHTML($('#sd-log'), `<details class="panel" id="logBox"${D.openLog ? ' open' : ''}><summary data-k="logsum">Activity <span class="meta">rev ${A.snap.revision}</span></summary>${logHtml()}</details>`);
  paintRoomThumb();
}

function pvPanel(pv, view) {
  const checking = pv.pending || !pv.res;
  const ok = view.valid && !pv.err;
  const rows = view.rows.map((r) => {
    const ds = Math.round((r.a0 - r.b0) / 60000);
    const de = Math.round((r.a1 - r.b1) / 60000);
    const d0 = Math.round((r.b1 - r.b0) / 60000);
    const d1 = Math.round((r.a1 - r.a0) / 60000);
    const delta = ds === de ? signed(ds) : [ds && 'start ' + signed(ds), de && 'end ' + signed(de)].filter(Boolean).join(', ');
    const fol = view.following.has(EP(r.id, 'start')) || view.following.has(EP(r.id, 'end'));
    return `<tr><td>${esc(label(r.s))}${fol ? ' <span class="btag add">+ following</span>' : ''}</td><td class="t old">${t(iso(r.b0))}–${t(iso(r.b1))}</td><td class="t new${view.bad.has(r.id) ? ' bad' : ''}">${t(iso(r.a0))}–${t(iso(r.a1))}</td><td class="t">${delta}${d1 !== d0 ? `<br><span class="${d1 < d0 ? 'bad' : ''}">${d0}→${d1} min</span>` : ''}</td></tr>`;
  }).join('');
  const issues = [
    ...view.conflicts.map((c) => `<li class="e">${ic('err')}<span>${esc(c.message)}</span></li>`),
    ...view.shortened.map((w) => `<li class="w">${ic('warn')}<span>${esc(w.text)}</span></li>`),
    ...view.warnings.map((w) => (w.code === 'current_deadline_changes'
      ? `<li class="i">${ic('clock')}<span>${esc(w.message)} Elapsed time is kept.</span></li>`
      : `<li class="${w.requires_ack ? 'a' : 'i'}">${ic(w.requires_ack ? 'warn' : 'info')}<span>${esc(w.message)}${w.requires_ack ? ' You will be asked to confirm.' : ''}</span></li>`)),
    pv.err ? `<li class="e">${ic('err')}<span>${esc(pv.err)}</span></li>` : '',
    pv.err ? '' : checking ? `<li class="i">${ic('sync')}<span>${pv.dragging ? 'Release to check and apply.' : 'Checking with the timer…'}</span></li>`
      : ok ? `<li class="i">${ic('check')}<span>Nothing else moves: ${plural(Math.max(0, slots().length - view.rows.length), 'slot')} unchanged.</span></li>`
        : `<li class="i">${ic('info')}<span>Nothing is applied while there is a conflict.</span></li>`,
  ].join('');
  return `<section class="panel pvp${ok || checking ? '' : ' bad'}" aria-labelledby="pvH"><h2 id="pvH"><span class="pvtag">${ic('info')}PREVIEW — not live</span></h2>
    <div class="sum">${checking && !pv.err ? ic('sync') + 'Checking' : ok ? ic('check') + 'Valid' : ic('err') + 'Cannot apply'}<span class="muted">${esc(pv.res && pv.res.summary ? pv.res.summary : pv.label)}</span></div>
    ${pv.res && pv.res.valid && pv.res.readback ? `<p class="hint">${esc(pv.res.readback)}</p>` : ''}
    <ul class="issues">${issues}</ul>
    ${rows ? `<div class="dscroll"><table class="dtable"><thead><tr><th>Slot</th><th>Was</th><th>Preview</th><th>Change</th></tr></thead><tbody>${rows}</tbody></table></div>` : ''}
    <p class="hint">The C17 and the projector keep showing the live schedule until you apply.</p>
    <div class="btnrow"><button type="button" class="btn" data-act="pv-cancel" data-k="pvc2">Cancel</button><button type="button" class="btn primary" data-act="pv-apply" data-k="pva2" ${canApply(pv) ? '' : 'disabled'}>${pv.applying ? 'Applying…' : 'Apply'}</button></div></section>`;
}

function timesPanel() {
  const s = D.focus ? slotById(D.focus) : null;
  if (!s) return '<section class="panel"><h2>Exact times</h2><p class="empty">Select a slot to type its start and end, or to edit its details.</p></section>';
  const lock = s.locked;
  return `<section class="panel" aria-labelledby="tmH"><h2 id="tmH">Exact times <span class="meta">${esc(label(s))}</span></h2>
    <div class="row"><label class="field"><span>Start (24 h)</span><input class="inp num" id="tS" data-k="tS" inputmode="numeric" autocomplete="off" value="${esc(D.times.s ?? t(s.start))}" aria-describedby="tErr" ${lock ? 'disabled' : ''}></label>
    <label class="field"><span>End (24 h)</span><input class="inp num" id="tE" data-k="tE" inputmode="numeric" autocomplete="off" value="${esc(D.times.e ?? t(s.end))}" aria-describedby="tErr" ${lock ? 'disabled' : ''}></label></div>
    <div class="btnrow"><button type="button" class="btn pv" data-act="t-preview" data-k="tpv" ${lock ? 'disabled' : ''}>Preview times</button></div>
    <p class="err" id="tErr">${esc(D.times.err || '')}</p>
    <div class="btnrow"><button type="button" class="btn" data-act="details" data-id="${esc(s.id)}" data-k="tdet">${ic('edit')}Details…</button><button type="button" class="btn" data-act="delete" data-id="${esc(s.id)}" data-k="tdel" ${lock ? 'disabled' : ''}>${ic('trash')}Delete…</button></div>
    ${lock ? '<p class="hint">Finished slots are locked during a live show (details can still be corrected).</p>' : ''}</section>`;
}

function voicePanel() {
  if (!voiceActive()) return '';
  const conf = V.st === 'confirm' && V.confirm;
  return `<section class="panel vpanel${conf ? ' confirm' : ''}" aria-labelledby="vH"><h2 id="vH">${voiceHead()}</h2><div aria-live="polite">${voiceBodyHtml()}</div>
    <div class="btnrow">${conf ? confirmButtons() : `<button type="button" class="btn" data-vact="stop" data-k="vstop">${ic('micoff')}Stop voice</button>`}</div></section>`;
}

// --- live painting (no full re-render) ------------------------------------------------

export function paintDeskOutput() {
  if (!A.snap || !D.built) return;
  const chips = $('#dk-chips');
  if (chips) { const h = chipsHtml(V); if (chips._h !== h) { chips._h = h; chips.innerHTML = h; } }
  paintMirror();
}

const LEVEL_WORD = { normal: 'Normal', warning: 'Wrap-up', final: 'Final', time: 'Time up', break: 'Break', gap: 'Next start' };
const LIGHT_WORD = { green: 'green light', amber: 'amber light', red: 'red light' };

// paintMirror draws "What the presenter sees": the mirror itself, a short
// status beside the heading (tone + word, never colour alone) and a caption.
function paintMirror() {
  const root = document.querySelector('#dk-deck [data-c17="deck"]');
  if (!root) return;
  const s = A.snap;
  let view;
  let st;
  let note;
  if (!s.runtime.armed) {
    const L = liveInfo();
    if (L.kind === 'rehearse' && L.remaining > 0) {
      view = rehearsalView(countdown(L.remaining), L.level, client.session && client.session.display && client.session.display.colors);
      st = ['pv', 'Rehearsal preview'];
      note = 'Not sent to the C17 while disarmed';
    } else { view = { text: '', led: '' }; st = ['off', 'Not driven']; note = 'Disarmed · the C17 is not driven'; }
  } else {
    const o = A.output;
    view = viewFromOutput(o);
    const h = o && o.health && o.health.display;
    if (!o) { st = ['off', 'Waiting for the device']; note = 'Waiting for the device output…'; }
    else if (o.test_mode) { st = ['warn', 'Output test']; note = `Output test running: ${o.test_mode}`; }
    else if (h && (h.status === 'failed' || h.status === 'degraded')) { st = ['danger', 'Display not responding']; note = 'The presenter may see old digits'; }
    else if (h && h.status === 'disabled') { st = ['off', 'Display output off']; note = 'Turned off in settings'; }
    else {
      st = ['ok', 'Live on the C17'];
      const shown = view.text ? LEVEL_WORD[o.shown.level] || 'Showing' : 'Display clear';
      note = `${shown} · ${LIGHT_WORD[view.led] || 'light off'}`;
    }
  }
  paintC17(root, view);
  const icon = { ok: '', warn: ic('warn'), danger: ic('err'), off: '', pv: '' }[st[0]];
  const sh = `<span class="pst ${st[0]}">${icon}${esc(st[1])}</span>`;
  const se = document.querySelector('#dk-deck [data-bind="c17status"]');
  if (se && se._h !== sh) { se._h = sh; se.innerHTML = sh; }
  const n = document.querySelector('#dk-deck [data-bind="c17note"]');
  if (n && n.textContent !== note) n.textContent = note;
}

function paintRoomThumb() {
  const box = $('#roomThumb');
  if (!box) return;
  const c = box.querySelector('.pcanvas');
  const md = roomModel(A.snap, client.now(), client.session && client.session.room);
  const sig = JSON.stringify(md);
  if (c._sig !== sig) { c._sig = sig; c.innerHTML = roomHtml(md, null); }
  tickRoom(c, md, client.now());
  observeScale($('#sd-room'));
}

export function tickDesk() {
  if (!A.snap || !D.built) return;
  const L = liveInfo();
  const v = cdView(L);
  const cd = document.querySelector('#dk-deck [data-bind="cd"]');
  if (cd) { if (cd.textContent !== v.big) cd.textContent = v.big; const c = `cd num ${v.cls}`; if (cd.className !== c) cd.className = c; }
  const cs = document.querySelector('#dk-deck [data-bind="cdstate"]');
  if (cs) { if (cs._h !== v.state) { cs._h = v.state; cs.innerHTML = v.state; } const c = `cdstate ${v.cls}`; if (cs.className !== c) cs.className = c; }
  tickNow();
  if (!A.snap.runtime.armed) paintMirror();
  const box = $('#roomThumb');
  if (box) paintRoomThumb();
}

// --- snapshot hook -----------------------------------------------------------------------

export function deskSnapshot(s) {
  if (D.drag && D.drag.active && D.pv && D.pv.baseRev !== s.revision) {
    cancelDrag();
  }
  onRevision(D, s);
}

// --- selection ---------------------------------------------------------------------------

function targetOf(el) {
  if (el.dataset.ep) { const k = el.dataset.ep; return { id: epId(k), eps: [k], kind: 'ep' }; }
  const id = el.dataset.body;
  return { id, eps: [EP(id, 'start'), EP(id, 'end')], kind: 'body' };
}

function focusTarget(T) {
  const el = document.querySelector(`[data-k="${CSS.escape(T.kind === 'ep' ? 't-' + T.eps[0] : 'b-' + T.id)}"]`);
  if (el) el.focus({ preventScroll: true });
}

function lockedToast(id) {
  const s = slotById(id);
  toast(`${s ? label(s) : 'That slot'} has finished. Finished slots are locked during a live show.`);
}

function clickSelect(T, mod) {
  const s = slotById(T.id);
  if (!s || s.locked) { lockedToast(T.id); return; }
  const order = visibleEps().filter((k) => { const x = slotById(epId(k)); return x && !x.locked; });
  if (mod.shift && D.anchor) {
    const idx = [...D.anchor.eps, ...T.eps].map((k) => order.indexOf(k)).filter((i) => i >= 0);
    const range = order.slice(Math.min(...idx), Math.max(...idx) + 1);
    if (mod.ctrl) range.forEach((k) => D.sel.add(k)); else D.sel = new Set(range);
  } else if (mod.ctrl || D.multi) {
    const all = T.eps.every((k) => D.sel.has(k));
    T.eps.forEach((k) => (all ? D.sel.delete(k) : D.sel.add(k)));
    D.anchor = T;
  } else {
    D.sel = new Set(T.eps);
    D.anchor = T;
  }
  afterSelChange(T.id);
}

function afterSelChange(focusId) {
  if (focusId !== undefined && focusId !== D.focus) { D.focus = focusId; D.times = { s: null, e: null, err: '' }; }
  D.following = null;
  const pv = D.pv;
  if (pv && pv.intent.kind === 'shift' && D.sel.size && !pv.applying) {
    requestPreview(D, { kind: 'shift', eps: [...D.sel], delta: pv.intent.delta, following: false }, { src: pv.src === 'drag' ? 'keys' : pv.src });
  } else if (pv && !pv.applying) cancelPreview(D, true);
  if (!D.sel.size) D.deltaText = '';
  render();
  const g = groups(D.sel);
  say(D.sel.size ? `${plural(D.sel.size, 'endpoint')} selected in ${plural(g.length, 'slot')}` : 'Selection cleared');
}

function clearSel() { D.sel.clear(); afterSelChange(); }

function removeSlotFromSel(id) { D.sel.delete(EP(id, 'start')); D.sel.delete(EP(id, 'end')); afterSelChange(); }

function shiftIntent(delta) { return { kind: 'shift', eps: [...D.sel], delta, following: !!D.following }; }

function nudge(step) {
  if (!D.sel.size) { say('Select a slot or an endpoint first'); return; }
  const cur = D.pv && D.pv.intent.kind === 'shift' ? D.pv.intent.delta : 0;
  const d = cur + step;
  if (!d) { cancelPreview(D); D.deltaText = ''; render(); say('No change'); return; }
  D.deltaText = (d > 0 ? '+' : '') + d;
  D.deltaErr = '';
  requestPreview(D, shiftIntent(d), { src: 'keys' });
}

function typedPreview() {
  const d = parseDelta(D.deltaText);
  if (d == null) { D.deltaErr = 'Type whole minutes, like +5 or -2.'; cancelPreview(D, true); render(); return; }
  D.deltaErr = '';
  requestPreview(D, shiftIntent(d), { src: 'typed', immediate: true });
}

function timesPreview() {
  const s = slotById(D.focus);
  if (!s) return;
  const a = parseHHMM(D.times.s ?? t(s.start));
  const b = parseHHMM(D.times.e ?? t(s.end));
  if (!a || !b) { D.times.err = 'Use 24-hour HH:MM, for example 13:05.'; render(); return; }
  if (a === t(s.start) && b === t(s.end)) { D.times.err = 'Those are the current times.'; render(); return; }
  D.times.err = '';
  requestPreview(D, { kind: 'times', slot: s.id, start: a, end: b }, { src: 'times', immediate: true });
}

function startFollowing() {
  if (D.following) { cancelFollowing(); return; }
  if (!D.sel.size) return;
  const eps = followingEps(D.sel);
  if (!eps.length) { toast('Nothing comes after the selection.'); return; }
  let after = -Infinity;
  for (const k of D.sel) { const s = slotById(epId(k)); if (s) after = Math.max(after, ms(k.endsWith('|start') ? s.start : s.end)); }
  D.following = { eps, after };
  if (D.pv && D.pv.intent.kind === 'shift') requestPreview(D, shiftIntent(D.pv.intent.delta), { src: D.pv.src });
  render();
  say(`Shift following would add ${plural(eps.length, 'endpoint')}. Add them to the selection or cancel.`);
}

function acceptFollowing() {
  if (!D.following) return;
  const eps = D.pv && D.pv.res && D.pv.res.operation && D.pv.res.operation.added_by_following
    ? D.pv.res.operation.added_by_following.map((e) => EP(e.slot_id, e.edge)) : D.following.eps;
  eps.forEach((k) => D.sel.add(k));
  D.following = null;
  if (D.pv && D.pv.intent.kind === 'shift') requestPreview(D, shiftIntent(D.pv.intent.delta), { src: D.pv.src });
  render();
  say(`${plural(eps.length, 'endpoint')} added. ${plural(D.sel.size, 'endpoint')} selected.`);
}

function cancelFollowing() {
  D.following = null;
  if (D.pv && D.pv.intent.kind === 'shift') requestPreview(D, shiftIntent(D.pv.intent.delta), { src: D.pv.src });
  render();
  say('Shift following cancelled');
}

function cancelPv() {
  cancelPreview(D);
  D.deltaText = '';
  render();
}

// --- drag ----------------------------------------------------------------------------------

function onPointerDown(e) {
  if (e.button !== 0) return;
  const el = e.target.closest('[data-ep],[data-body]');
  if (!el) {
    if (e.target.closest('#tl-blocks') && !D.multi && D.sel.size && !e.shiftKey && !e.ctrlKey && !e.metaKey) clearSel();
    return;
  }
  const T = targetOf(el);
  e.preventDefault();
  const s = slotById(T.id);
  if (!s || s.locked) { lockedToast(T.id); return; }
  const mod = { shift: e.shiftKey, ctrl: e.ctrlKey || e.metaKey };
  const all = T.eps.every((k) => D.sel.has(k));
  const sc = $('#tlscroll');
  D.drag = { id: e.pointerId, y0: e.clientY, st0: sc.scrollTop, T, mod, all, active: false, d: 0 };
  if (!mod.shift && !mod.ctrl && !D.multi && !all) {
    D.sel = new Set(T.eps);
    D.anchor = T;
    D.following = null;
    renderBlocks(pvView(D.pv));
  }
  try { $('#tlcanvas').setPointerCapture(e.pointerId); } catch { /* best effort */ }
}

function onPointerMove(e) {
  const g = D.drag;
  if (!g || e.pointerId !== g.id) return;
  const sc = $('#tlscroll');
  const dy = e.clientY - g.y0 + (sc.scrollTop - g.st0);
  if (!g.active) {
    if (Math.abs(dy) < 5 || g.mod.shift || g.mod.ctrl) return;
    if (paused()) { toast(PAUSED_MSG, { kind: 'bad' }); D.drag = null; return; }
    if (D.multi && !g.all) g.T.eps.forEach((k) => D.sel.add(k));
    g.active = true;
    g.baseRev = A.snap.revision;
    D.focus = g.T.id;
    D.stale = null;
    cancelPreview(D, true);
    document.body.classList.add('dragging');
  }
  const r = sc.getBoundingClientRect();
  if (e.clientY < r.top + 36) sc.scrollTop -= 14;
  else if (e.clientY > r.bottom - 36) sc.scrollTop += 14;
  const d = Math.round((e.clientY - g.y0 + (sc.scrollTop - g.st0)) / D.pxm);
  if (d !== g.d) {
    g.d = d;
    if (d) {
      const intent = shiftIntent(d);
      if (intent.following) { intent.followingEps = followingEps(new Set(intent.eps)); intent.followingCount = intent.followingEps.length; }
      D.pv = { intent, src: 'drag', seq: ++D.seq, pending: false, dragging: true, res: null, err: '', baseRev: g.baseRev,
        local: project([...intent.eps, ...(intent.followingEps || [])], d), label: intentLabel(intent) };
    } else D.pv = null;
    renderDragFrame();
  }
  const b = $('#dbadge');
  const bad = D.pv && D.pv.local && !D.pv.local.ok;
  b.hidden = false;
  b.style.left = (e.clientX + 18) + 'px';
  b.style.top = (e.clientY + 14) + 'px';
  b.className = 'dbadge num' + (bad ? ' bad' : '');
  b.textContent = d === 0 ? '±0 min' : `${signed(d)} min${bad ? ' · conflict' : ''}`;
}

function onPointerUp(e) {
  const g = D.drag;
  if (!g || e.pointerId !== g.id) return;
  D.drag = null;
  $('#dbadge').hidden = true;
  document.body.classList.remove('dragging');
  if (!g.active) {
    if (g.mod.shift || g.mod.ctrl || D.multi) clickSelect(g.T, g.mod);
    else {
      if (g.all && D.sel.size > g.T.eps.length) D.sel = new Set(g.T.eps);
      D.anchor = g.T;
      afterSelChange(g.T.id);
    }
    return;
  }
  const pv = D.pv;
  if (!pv || !g.d) { D.pv = null; render(); return; }
  // Drop commits (SRS TL-03): server preview, then apply at once when valid.
  D.deltaText = (g.d > 0 ? '+' : '') + g.d;
  requestPreview(D, { ...pv.intent }, {
    src: 'drag', immediate: true,
    onReady: async (p) => {
      if (!p.res.valid) {
        const msg = 'Nothing changed. ' + (p.res.conflicts || []).map((c) => c.message).join(' ');
        cancelPreview(D, true);
        D.deltaText = '';
        toast(msg, { kind: 'bad', ms: 10000 });
        say(msg);
        render();
        return;
      }
      await applyPreview(D);
    },
  });
}

function cancelDrag() {
  if (!D.drag) return;
  D.drag = null;
  $('#dbadge').hidden = true;
  document.body.classList.remove('dragging');
  if (D.pv && D.pv.dragging) { D.pv = null; D.deltaText = ''; }
}

// --- events ----------------------------------------------------------------------------------

function closeMenus() { D.setupOpen = false; const m = $('#setupMenu'); if (m) m.open = false; }

function defaultTz() {
  return (A.config && A.config.config.event.default_time_zone) || (A.snap.agenda && A.snap.agenda.time_zone) || 'UTC';
}

function onClick(e) {
  const vb = e.target.closest('[data-vact]');
  if (vb && !vb.disabled) {
    if (vb.dataset.vact === 'confirm') voiceConfirm();
    else if (vb.dataset.vact === 'cancel') voiceCancel();
    else if (vb.dataset.vact === 'stop') voiceStop();
    return;
  }
  const b = e.target.closest('[data-act]');
  if (!b || b.disabled) return;
  switch (b.dataset.act) {
    case 'hold': doHold(); break;
    case 'release': doRelease(); break;
    case 'next': doNext(); break;
    case 'undo': doUndo(); break;
    case 'mute': doMute(); break;
    case 'mic': micClick(); break;
    case 'arm': closeMenus(); armDialog(V); break;
    case 'disarm': closeMenus(); disarmDialog(); break;
    case 'reset': closeMenus(); resetHistoryDialog(); break;
    case 'import': closeMenus(); openImport({ client, defaultTz: defaultTz(), isAdmin: role() === 'admin', onApplied: markMine }); break;
    case 'create': {
      closeMenus();
      const f = D.focus ? slotById(D.focus) : null;
      openCreate(f ? { start: t(f.end), end: t(new Date(ms(f.end) + 15 * 60000).toISOString()) } : {});
      break;
    }
    case 'details': openDetails(b.dataset.id); break;
    case 'delete': openDelete(b.dataset.id); break;
    case 'repreview': rePreview(D); break;
    case 'dstale': D.stale = null; render(); break;
    case 'vdismiss': V.error = ''; render(); break;
    case 'multi': D.multi = !D.multi; render(); say(D.multi ? 'Multi-select on: taps add or remove' : 'Multi-select off'); break;
    case 'sf': startFollowing(); break;
    case 'sf-yes': acceptFollowing(); break;
    case 'sf-no': cancelFollowing(); break;
    case 'pv-cancel': cancelPv(); break;
    case 'pv-apply': applyPreview(D); break;
    case 'd-preview': typedPreview(); break;
    case 'nudge': nudge(+b.dataset.d); break;
    case 't-preview': timesPreview(); break;
    case 'unsel': removeSlotFromSel(b.dataset.id); break;
    case 'clear': clearSel(); break;
    case 'now': scrollToNow(); break;
    default: break;
  }
}

function onInput(e) {
  const el = e.target;
  if (el.id === 'deltaIn') {
    D.deltaText = el.value;
    const d = parseDelta(el.value);
    const raw = el.value.trim();
    D.deltaErr = raw && d == null && !/^[+\-−]?$/.test(raw) ? 'Type whole minutes, like +5 or -2.' : '';
    if (d != null) requestPreview(D, shiftIntent(d), { src: 'typed' });
    else if (D.pv && D.pv.src === 'typed') cancelPreview(D, true);
    render();
  }
  if (el.id === 'tS') D.times.s = el.value;
  if (el.id === 'tE') D.times.e = el.value;
}

function onChange(e) {
  if (e.target.id === 'zoom') {
    const sc = $('#tlscroll');
    const mid = D.range ? D.range.t0 + ((sc.scrollTop + sc.clientHeight / 2 - TOP) / D.pxm) * 60000 : 0;
    D.pxm = +e.target.value;
    D.rulerSig = '';
    renderDesk();
    if (D.range) sc.scrollTop = Math.max(0, Y(mid) - sc.clientHeight / 2);
  }
}

// Keyboard map (interaction spec §12). No single-key shortcuts for Hold or Next.
export function deskKey(e) {
  if (dialogOpen()) return;
  const el = e.target;
  const typing = /^(INPUT|SELECT|TEXTAREA)$/.test(el.tagName);
  const k = e.key;
  if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && k.toLowerCase() === 'z') {
    if (typing) return;
    e.preventDefault();
    askUndo();
    return;
  }
  if (k === 'Escape') {
    if (A.undoAsk) { keepUndo(); return; }
    if (D.drag && D.drag.active) { cancelDrag(); render(); say('Drag cancelled'); return; }
    if (D.following) { cancelFollowing(); return; }
    if (D.pv) { cancelPv(); return; }
    if (D.setupOpen) { closeMenus(); return; }
    if (D.sel.size && !typing) clearSel();
    return;
  }
  if (k === 'Enter') {
    if (A.undoAsk) { e.preventDefault(); doUndo(); return; }
    if (typing) {
      if (el.id === 'deltaIn') { e.preventDefault(); if (D.pv && canApply(D.pv) && D.pv.src === 'typed') applyPreview(D); else typedPreview(); }
      else if (el.id === 'tS' || el.id === 'tE') { e.preventDefault(); if (D.pv && canApply(D.pv) && D.pv.src === 'times') applyPreview(D); else timesPreview(); }
      return;
    }
    if (D.pv && (!el.closest('button, a, summary') || el.closest('#tlcanvas'))) { e.preventDefault(); applyPreview(D); }
    return;
  }
  if ((k === 'ArrowUp' || k === 'ArrowDown') && !typing && !e.altKey && !e.ctrlKey && !e.metaKey && D.sel.size) {
    e.preventDefault();
    nudge((e.shiftKey ? 5 : 1) * (k === 'ArrowUp' ? -1 : 1));
  }
}

