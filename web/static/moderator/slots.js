// Slot details, new slots and removals: each previews first (update_slot /
// create_slot / delete_slot without apply), shows the read-back, conflicts and
// warnings, then commits with apply_change and the preview token.

import { A, client, render, slotById, label, t, tz, paused, errText, actorText, PAUSED_MSG, doUndo, markMine } from './app.js';
import { esc, hhmm, parseHHMM, TYPE_WORD } from '../shared/format.js';
import { ic, openDialog, closeDialog, toast, say } from '../shared/ui.js';

const TYPES = ['talk', 'break', 'qa', 'other'];

let D = null; // open dialog state

function issuesHtml(p) {
  if (!p) return '';
  const cs = p.conflicts || [];
  const ws = p.warnings || [];
  return `<ul class="issues">${cs.map((c) => `<li class="e">${ic('err')}<span>${esc(c.message)}</span></li>`).join('')}${ws.map((w) => `<li class="${w.requires_ack ? 'w' : 'i'}">${ic(w.requires_ack ? 'warn' : 'info')}<span>${esc(w.message)}</span></li>`).join('')}</ul>`;
}

function previewBlock() {
  if (!D) return '';
  if (D.busy) return `<p class="hint">${ic('sync')} Checking…</p>`;
  if (D.err) return `<p class="err">${esc(D.err)}</p>`;
  const p = D.preview;
  if (!p) return '';
  return `<div class="panel pvp${p.valid ? '' : ' bad'}"><h2><span class="pvtag">${ic('info')}PREVIEW — not live</span></h2>
    <div class="sum">${p.valid ? ic('check') + 'Valid' : ic('err') + 'Cannot apply'}<span class="muted">${esc(p.summary || '')}</span></div>
    ${p.readback ? `<p>${esc(p.readback)}</p>` : ''}${issuesHtml(p)}
    ${p.valid ? '' : '<p class="hint">Nothing is applied while there is a conflict.</p>'}</div>`;
}

function fieldsHtml(v, withTimes) {
  return `<div class="row"><label class="field"><span>Title</span><input class="inp" id="slTitle" maxlength="200" value="${esc(v.title)}" autocomplete="off"${D && !D.preview && !D.err ? ' data-autofocus' : ''}></label></div>
    <div class="row"><label class="field"><span>Presenter (optional)</span><input class="inp" id="slWho" maxlength="120" value="${esc(v.presenter)}" autocomplete="off"></label>
    <label class="field"><span>Type</span><select class="inp" id="slType">${TYPES.map((x) => `<option value="${x}"${x === v.type ? ' selected' : ''}>${TYPE_WORD[x]}</option>`).join('')}</select></label></div>
    ${withTimes ? `<div class="row"><label class="field"><span>Start (24 h, ${esc(tz())})</span><input class="inp num" id="slStart" inputmode="numeric" autocomplete="off" placeholder="13:05" value="${esc(v.start)}"></label>
    <label class="field"><span>End (24 h)</span><input class="inp num" id="slEnd" inputmode="numeric" autocomplete="off" placeholder="13:30" value="${esc(v.end)}"></label></div>` : ''}
    <div class="row"><label class="field"><span>Private notes (never shown on the projector or sent to voice)</span><textarea class="inp" id="slNotes" maxlength="2000">${esc(v.notes)}</textarea></label></div>`;
}

function readFields(withTimes) {
  const d = document.getElementById('dlg');
  const v = {
    title: d.querySelector('#slTitle').value.trim(),
    presenter: d.querySelector('#slWho').value.trim(),
    type: d.querySelector('#slType').value,
    notes: d.querySelector('#slNotes').value.trim(),
  };
  if (withTimes) { v.start = d.querySelector('#slStart').value.trim(); v.end = d.querySelector('#slEnd').value.trim(); }
  return v;
}

function draw() {
  if (!D) return;
  const { title, icon, withTimes, values, applyLabel, danger } = D;
  const p = D.preview;
  openDialog(`<h2 class="dh" id="dlgTitle">${ic(icon)}${esc(title)}</h2><div class="db">
    ${D.kind === 'delete' ? `<p>Remove <b>${esc(values.title)}</b> (${esc(values.range)}) from the agenda. Nothing else moves; Undo can bring it back.</p>` : fieldsHtml(values, withTimes)}
    <div id="slPv">${previewBlock()}</div></div>
    <div class="df"><span class="note meta">${D.kind === 'delete' ? '' : 'Preview first; nothing changes until you apply.'}</span>
    <button type="button" class="btn" data-dlg="no">Cancel</button>
    ${D.kind === 'delete' ? '' : '<button type="button" class="btn pv" data-dlg="preview" data-keep>Preview</button>'}
    <button type="button" class="btn ${danger || (p && (p.warnings || []).some((w) => w.requires_ack)) ? 'danger' : 'primary'}" data-dlg="apply" data-keep ${p && p.valid && !D.busy ? '' : 'disabled'}${p && p.valid && !danger && !(p.warnings || []).some((w) => w.requires_ack) ? ' data-autofocus' : ''}>${esc(applyLabel)}</button></div>`,
  { no: () => { D = null; }, preview: () => runPreview(), apply: () => runApply() }, '');
  const dlg = document.getElementById('dlg');
  dlg.oninput = () => { if (D && D.preview) { D.values = { ...D.values, ...readFields(D.withTimes) }; D.preview = null; D.err = ''; const b = dlg.querySelector('[data-dlg="apply"]'); if (b) b.disabled = true; dlg.querySelector('#slPv').innerHTML = ''; } };
}

async function runPreview() {
  if (!D) return;
  if (D.kind !== 'delete') D.values = { ...D.values, ...readFields(D.withTimes) };
  const body = D.build(D.values);
  if (typeof body === 'string') { D.err = body; D.preview = null; draw(); return; }
  D.busy = true; D.err = ''; draw();
  try {
    const r = await client.cmd(D.cmd, body);
    if (!D) return;
    D.preview = r.preview;
    say(r.preview.valid ? 'Preview valid. ' + (r.preview.readback || '') : 'Cannot apply: ' + ((r.preview.conflicts[0] || {}).message || ''));
  } catch (e) {
    if (!D) return;
    D.err = errText(e);
  }
  if (!D) return;
  D.busy = false;
  draw();
}

async function runApply(acks) {
  if (!D || !D.preview || !D.preview.valid) return;
  if (paused()) { toast(PAUSED_MSG, { kind: 'bad' }); return; }
  const p = D.preview;
  const ack = acks || (p.warnings || []).filter((w) => w.requires_ack).map((w) => w.code);
  D.busy = true; draw();
  try {
    const r = await client.cmd('apply_change', { preview_token: p.preview_token, expected_revision: p.expected_revision, request_id: D.rid || (D.rid = client.requestId()), ...(ack.length ? { acknowledge: ack } : {}) });
    markMine(r);
    D = null;
    closeDialog();
    toast(`Applied: ${r.summary} · rev ${r.revision}`, { kind: 'ok', actions: [{ label: 'Undo', run: () => doUndo() }] });
    say('Applied');
  } catch (e) {
    if (!D) return;
    D.busy = false;
    if (e.code === 'stale_preview') {
      const lc = e.details && e.details.last_change;
      D.preview = null;
      D.err = `Schedule changed by ${lc ? actorText(lc) + ' at ' + t(lc.at) : 'someone else'} — your preview was discarded. Preview again.`;
    } else if (e.code === 'ack_required' && e.details && e.details.warnings) {
      D.preview = { ...p, warnings: [...(p.warnings || []), ...e.details.warnings] };
      D.err = '';
      draw();
      return runApply([...ack, ...e.details.warnings.map((w) => w.code)]);
    } else if (e.code === 'expired_preview') {
      D.preview = null;
      D.err = 'That preview expired. Preview again.';
    } else if (e.code === 'invalid_range') {
      const cs = (e.details && e.details.conflicts) || [{ message: e.message }];
      D.preview = { ...p, valid: false, conflicts: cs };
    } else D.err = errText(e);
    draw();
  } finally { render(); }
}

export function openDetails(id) {
  const s = slotById(id);
  if (!s) return;
  const orig = { title: s.title, presenter: s.presenter || '', type: s.type, notes: s.notes || '' };
  D = {
    kind: 'details', title: `Details · ${label(s)}`, icon: 'edit', withTimes: false, values: { ...orig }, applyLabel: 'Apply details', cmd: 'update_slot',
    build: (v) => {
      const b = { slot: id };
      if (!v.title) return 'A title is required.';
      if (v.title !== orig.title) b.title = v.title;
      if (v.presenter !== orig.presenter) b.presenter = v.presenter;
      if (v.type !== orig.type) b.type = v.type;
      if (v.notes !== orig.notes) b.notes = v.notes;
      return Object.keys(b).length > 1 ? b : 'Nothing changed yet.';
    },
  };
  draw();
}

export function openCreate(prefill = {}) {
  D = {
    kind: 'create', title: 'Add a slot', icon: 'plus', withTimes: true, applyLabel: 'Add slot', cmd: 'create_slot',
    values: { title: '', presenter: '', type: 'talk', notes: '', start: '', end: '', ...prefill },
    build: (v) => {
      if (!v.title) return 'A title is required.';
      const st = parseHHMM(v.start), en = parseHHMM(v.end);
      if (!st || !en) return 'Use 24-hour HH:MM for start and end, for example 13:05.';
      const b = { title: v.title, start: st, end: en, type: v.type };
      if (v.presenter) b.presenter = v.presenter;
      if (v.notes) b.notes = v.notes;
      return b;
    },
  };
  draw();
}

export function openDelete(id) {
  const s = slotById(id);
  if (!s) return;
  D = {
    kind: 'delete', title: `Delete ${label(s)}?`, icon: 'trash', danger: true, applyLabel: 'Delete slot', cmd: 'delete_slot',
    values: { title: s.title, range: `${hhmm(s.start, tz())}–${hhmm(s.end, tz())}` },
    build: () => ({ slot: id }),
  };
  draw();
  runPreview();
}

// A new snapshot revision makes an open slot preview stale.
export function slotDialogRevision() {
  if (D && D.preview && A.snap && D.preview.expected_revision !== A.snap.revision && !D.busy) {
    const lc = A.snap.last_change;
    D.preview = null;
    D.err = `Schedule changed by ${lc ? actorText(lc) + ' at ' + t(lc.at) : 'someone else'} — your preview was discarded. Preview again.`;
    draw();
  }
}
