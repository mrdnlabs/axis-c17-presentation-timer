// CSV import: file → validate_import (event time zone chosen explicitly,
// defaulting to the configured event zone, never the browser's) → row-by-row
// preview with interpreted local times and row-numbered problems →
// apply_import. Replacing a running show's agenda is admin-only (replace_live).

import { esc, hhmm, dateISO, dayLong, tzOffset, hhmmUTC, plural, minutesBetween, TYPE_WORD, ms } from './format.js';
import { ic, openDialog, closeDialog, toast, say } from './ui.js';

const MAX_BYTES = 256 * 1024;
let S = null;

function zones(def) {
  let list = [];
  try { list = Intl.supportedValuesOf('timeZone'); } catch { list = []; }
  const set = new Set(list);
  for (const z of [def, 'UTC', 'America/Chicago', 'America/New_York', 'America/Denver', 'America/Los_Angeles', 'Europe/London', 'Europe/Berlin', 'Europe/Stockholm']) if (z) set.add(z);
  return [...set].sort();
}

const valid = (iso) => iso && ms(iso) > 0;

function resultHtml() {
  const r = S.res;
  if (!r) return '<p class="empty">Choose a file to see exactly how each row will be read before anything changes.</p>';
  const z = S.tz;
  const firstStart = r.first_start;
  const off = tzOffset(z, firstStart || undefined);
  const interp = `<div class="interp"><div><span class="meta">File</span><div class="big">${esc(S.name)}</div></div>
    <div><span class="meta">Date</span><div class="big">${r.date ? esc(dayLong(r.date)) : '–'}</div></div>
    <div><span class="meta">Interpreted as</span><div class="big">${esc(z)} (${esc(off || 'offset unknown')})${valid(firstStart) ? ` · ${hhmm(firstStart, z)} local = ${hhmmUTC(firstStart)} UTC` : ''}</div></div>
    ${r.delimiter && r.delimiter !== ',' ? `<div><span class="meta">Separator</span><div class="big">${r.delimiter === '\t' ? 'Tab' : esc(r.delimiter)}</div></div>` : ''}</div>`;
  const errs = r.errors || [];
  const warns = r.warnings || [];
  const where = (x) => (x.row ? `Row ${x.row}${x.column ? ` (${esc(x.column)})` : ''}: ` : '');
  const problems = errs.length
    ? `<div class="panel danger"><h2 class="badc">${ic('err')}${plural(errs.length, 'problem')}. Fix the file and choose it again.</h2><ul class="issues">${errs.map((e) => `<li class="e">${ic('err')}<span><b>${where(e)}</b>${esc(e.message)}</span></li>`).join('')}</ul></div>`
    : `<p class="sum okc">${ic('check')}${plural(r.slot_count, 'slot')} ready${valid(r.first_start) && valid(r.last_end) ? `, ${hhmm(r.first_start, z)}–${hhmm(r.last_end, z)}` : ''}, nothing overlaps. Gaps are kept as idle time.</p>`;
  const warnList = warns.length ? `<ul class="issues">${warns.map((w) => `<li class="a">${ic('warn')}<span><b>${where(w)}</b>${esc(w.message)}</span></li>`).join('')}</ul>` : '';
  const rows = (r.rows || []).map((o) => {
    const okT = valid(o.start) && valid(o.end);
    return `<tr class="${o.valid ? '' : 'bad'}"><td>${o.row}</td><td>${valid(o.start) ? esc(dateISO(o.start, z)) : '–'}</td><td>${valid(o.start) ? hhmm(o.start, z) : '–'}</td><td>${valid(o.end) ? hhmm(o.end, z) : '–'}</td>
      <td>${okT ? minutesBetween(o.start, o.end) + ' min' : '–'}</td><td class="wrap">${o.title ? esc(o.title) : '<i>(empty)</i>'}</td><td>${esc(o.presenter || '')}</td><td>${esc(TYPE_WORD[o.type] || o.type || '')}</td>
      <td class="st">${o.valid ? `<span class="okc">${ic('check')} OK</span>` : `<span class="badc">${ic('err')} Fix</span>`}</td></tr>`;
  }).join('');
  const table = rows ? `<div class="scroll"><table><thead><tr><th>Row</th><th>Date</th><th>Start</th><th>End</th><th>Length</th><th>Title</th><th>Presenter</th><th>Type</th><th>Check</th></tr></thead><tbody>${rows}</tbody></table></div>` : '';
  return interp + problems + warnList + table;
}

function footerNote() {
  const r = S.res;
  if (r && r.replaces_live && !S.isAdmin) return 'The show is armed: disarm it first (Setup › Disarm show…), then import. Replacing a running show’s agenda is an admin action.';
  if (!r || !r.valid) return 'Applying replaces the agenda. Nothing changes until you apply.';
  if (r.replaces_live) return 'The show is live: replacing its agenda resets the show history.';
  return 'Applying replaces the agenda and its edit history. The show stays disarmed.';
}

function draw() {
  if (!S) return;
  // Keep the caret where the moderator is typing across re-renders.
  const act = document.activeElement;
  const dlgEl = document.getElementById('dlg');
  const keep = act && act.id && dlgEl && dlgEl.open && dlgEl.contains(act) ? { id: act.id, sel: typeof act.selectionStart === 'number' ? [act.selectionStart, act.selectionEnd] : null } : null;
  drawInner();
  if (keep) {
    const el = document.getElementById(keep.id);
    if (el) { el.focus(); if (keep.sel && el.setSelectionRange) { try { el.setSelectionRange(keep.sel[0], keep.sel[1]); } catch { /* not text */ } } }
  }
}

function drawInner() {
  const r = S.res;
  const live = !!(r && r.replaces_live && S.isAdmin);
  const canApply = r && r.valid && r.import_token && !S.busy && (!r.replaces_live || (S.isAdmin && S.replaceLive));
  openDialog(`<h2 class="dh" id="dlgTitle">${ic('upload')}Import agenda from CSV</h2><div class="db">
    <div class="filepick"><input type="file" id="csvFile" accept=".csv,text/csv,text/plain" class="sr"><label class="btn" for="csvFile">${ic('file')}${S.name ? 'Choose another file…' : 'Choose CSV file…'}</label>
      <a class="btn quiet" href="api/template.csv" download>${ic('download')}Template</a></div>
    <p class="meta">Required columns: start, end, title. Optional: presenter, type (talk, break, qa, other), date (YYYY-MM-DD), notes (private). Times are 24-hour HH:MM (h:mm AM/PM also works). Row numbers match the spreadsheet: the header is row 1.</p>
    <div class="row">
      <label class="field"><span>Event time zone (IANA; never taken from this device)</span><select class="inp" id="impTz">${zones(S.tz).map((z) => `<option${z === S.tz ? ' selected' : ''}>${esc(z)}</option>`).join('')}</select></label>
      <label class="field"><span>Date for rows without one (optional)</span><input class="inp num" id="impDate" placeholder="YYYY-MM-DD" value="${esc(S.date)}" autocomplete="off"></label>
      <label class="field"><span>Agenda label (optional)</span><input class="inp" id="impLabel" maxlength="120" value="${esc(S.label)}" autocomplete="off"></label>
    </div>
    ${S.err ? `<div class="dangerbox">${ic('err')}<span>${esc(S.err)}</span></div>` : ''}
    ${S.busy ? `<p class="hint">${ic('sync')} Checking the file…</p>` : resultHtml()}
    ${live && r.valid ? `<label class="check"><input type="checkbox" id="impLive"${S.replaceLive ? ' checked' : ''}> Replace the running show's agenda (admin; resets show history)</label>` : ''}</div>
    <div class="df"><span class="note meta">${esc(footerNote())}</span>
    <button type="button" class="btn" data-dlg="no">Cancel</button>
    <button type="button" class="btn ${live ? 'danger' : 'primary'}" data-dlg="apply" data-keep ${canApply ? '' : 'disabled'}>${live ? 'Replace live agenda' : 'Apply import'}</button></div>`,
  { no: () => { S = null; }, apply: () => apply() }, 'wide imp');
  const d = document.getElementById('dlg');
  const f = d.querySelector('#csvFile');
  f.addEventListener('change', () => { const file = f.files && f.files[0]; if (file) readFile(file); });
  d.querySelector('#impTz').addEventListener('change', (e) => { S.tz = e.target.value; validate(); });
  const later = () => { clearTimeout(S.t); S.t = setTimeout(validate, 500); };
  d.querySelector('#impDate').addEventListener('input', (e) => { S.date = e.target.value.trim(); later(); });
  d.querySelector('#impLabel').addEventListener('input', (e) => { S.label = e.target.value; later(); });
  const lv = d.querySelector('#impLive');
  if (lv) lv.addEventListener('change', () => { S.replaceLive = lv.checked; const b = d.querySelector('[data-dlg="apply"]'); if (b) b.disabled = !(S.res && S.res.valid && S.replaceLive); });
}

async function readFile(file) {
  S.name = file.name;
  S.err = '';
  S.res = null;
  if (file.size > MAX_BYTES) { S.err = `The file is larger than ${MAX_BYTES / 1024} KB.`; draw(); return; }
  try {
    const buf = await file.arrayBuffer();
    S.text = new TextDecoder('utf-8', { fatal: true }).decode(buf);
  } catch {
    S.text = '';
    S.err = 'The file is not UTF-8 text. In Excel use File › Save As › "CSV UTF-8 (Comma delimited)".';
    draw();
    return;
  }
  validate();
}

async function validate() {
  if (!S || !S.text) { draw(); return; }
  const mine = ++S.seq;
  S.busy = true;
  S.err = '';
  draw();
  const body = { csv: S.text, time_zone: S.tz, filename: S.name };
  if (S.date) body.date = S.date;
  if (S.label.trim()) body.label = S.label.trim();
  try {
    const r = await S.client.cmd('validate_import', body);
    if (!S || S.seq !== mine) return;
    S.res = r;
    say(r.valid ? `${plural(r.slot_count, 'slot')} ready to import.` : `${plural((r.errors || []).length, 'problem')} in the file.`);
  } catch (e) {
    if (!S || S.seq !== mine) return;
    S.res = null;
    S.err = e.message || 'Could not reach the timer.';
  }
  S.busy = false;
  draw();
}

async function apply() {
  const r = S && S.res;
  if (!r || !r.valid || !r.import_token) return;
  S.busy = true;
  draw();
  try {
    const body = { import_token: r.import_token, request_id: S.client.requestId() };
    if (r.replaces_live) body.replace_live = true;
    const res = await S.client.cmd('apply_import', body);
    const done = S.onApplied;
    S = null;
    closeDialog();
    toast(res.summary || 'Imported.', { kind: 'ok', ms: 8000 });
    say('Agenda imported.');
    if (done) done(res);
  } catch (e) {
    if (!S) return;
    S.busy = false;
    if (e.code === 'expired_preview') { S.err = 'The validated file expired (10 minutes). It was checked again: apply once more.'; S.busy = false; validate(); return; }
    S.err = e.message || 'Import failed.';
    draw();
  }
}

// openImport({ client, defaultTz, isAdmin, onApplied })
export function openImport({ client, defaultTz, isAdmin = false, onApplied }) {
  S = { client, tz: defaultTz || 'UTC', date: '', label: '', name: '', text: '', res: null, busy: false, err: '', seq: 0, replaceLive: false, isAdmin, onApplied };
  draw();
}
