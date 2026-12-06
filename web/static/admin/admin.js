// Setup (admin): settings from get_config saved per section (set_config with
// only the changed section, set_cue_config for cues), the write-only provider
// key, device capabilities and output tests, room view switches, rehearsal
// tools and the audit log. Every write goes through client.cmd().

import { C17Client, superviseStream, isOnline, fetchJSON, followClockJumps } from '../shared/api.js';
import { esc, hhmm, dateISO, dayLong, plural, signedDuration, parseHHMM, TYPE_WORD } from '../shared/format.js';
import { $, $$, ic, toast, say, ask, bindToasts, bindDialog, keepFocus, morph } from '../shared/ui.js';
import { openImport } from '../shared/importer.js';

const S = { cfg: null, secrets: {}, draft: {}, caps: null, output: null, audit: null, snap: null, saving: {}, problems: {}, saved: {}, invalid: {}, busy: new Set() };
const SECTIONS = ['event', 'cues', 'display', 'light', 'audio', 'voice', 'room'];
const LEVELS = ['normal', 'warning', 'final', 'time'];
const LEVEL_WORD = { normal: 'Normal', warning: 'Wrap-up', final: 'Final', time: 'Time up', break: 'Break' };
const clone = (v) => JSON.parse(JSON.stringify(v));

const client = new C17Client({
  onSnapshot: (s) => { followClockJumps(client, s); const prev = S.snap; S.snap = s; if (!prev || prev.revision !== s.revision || prev.runtime.armed !== s.runtime.armed || prev.runtime.state !== s.runtime.state || JSON.stringify(prev.clock) !== JSON.stringify(s.clock) || prev.runtime.history_present !== s.runtime.history_present) { renderShow(); renderDevice(); } renderConn(); },
  onOutput: (o) => { S.output = o; renderHealth(); },
  onStatus: () => renderConn(),
});

// --- helpers -------------------------------------------------------------------------

function getPath(obj, path) { return path.split('.').reduce((o, k) => (o == null ? o : o[k]), obj); }
function setPath(obj, path, v) {
  const ks = path.split('.');
  let o = obj;
  for (let i = 0; i < ks.length - 1; i++) { if (o[ks[i]] == null) o[ks[i]] = {}; o = o[ks[i]]; }
  o[ks[ks.length - 1]] = v;
}
const dirty = (sec) => S.cfg && JSON.stringify(S.draft[sec]) !== JSON.stringify(S.cfg[sec]);
const tz = () => (S.snap && S.snap.agenda && S.snap.agenda.time_zone) || (S.cfg && S.cfg.event.default_time_zone) || 'UTC';
const armed = () => !!(S.snap && S.snap.runtime.armed);
const online = () => isOnline(client);
const sel = (opts, cur) => opts.map(([v, l]) => `<option value="${esc(v)}"${String(v) === String(cur) ? ' selected' : ''}>${esc(l)}</option>`).join('');
const fieldAttrs = (sec, path, type, extra = '') => `data-sec="${sec}" data-path="${path}" data-type="${type}" data-k="${sec}-${path}" ${extra}`;

function zones(cur) {
  let list = [];
  try { list = Intl.supportedValuesOf('timeZone'); } catch { list = []; }
  const set = new Set(list);
  set.add('UTC');
  if (cur) set.add(cur);
  return [...set].sort();
}

function check(sec, path, label, type = 'bool', note = '') {
  return `<label class="check"><input type="checkbox" ${fieldAttrs(sec, path, type)} ${getPath(S.draft[sec], path) ? 'checked' : ''}>${esc(label)}${note ? ` <span class="meta">${esc(note)}</span>` : ''}</label>`;
}

function savebar(sec) {
  return `<div data-savebar="${sec}">${savebarInner(sec)}</div>`;
}
function savebarInner(sec) {
  const d = dirty(sec);
  const bad = S.invalid[sec] && S.invalid[sec].size;
  const st = S.saved[sec];
  return `<div class="savebar"><button type="button" class="btn primary" data-act="save" data-sec="${sec}" data-k="save-${sec}" ${d && !bad && !S.saving[sec] && online() ? '' : 'disabled'}>${S.saving[sec] ? 'Saving…' : 'Save'}</button>
    <button type="button" class="btn" data-act="revert" data-sec="${sec}" data-k="revert-${sec}" ${d ? '' : 'disabled'}>Revert</button>
    <span class="status${bad ? ' dirty' : d ? ' dirty' : st ? ' ok' : ''}" role="status">${bad ? 'Fix the marked fields' : d ? 'Unsaved changes' : st ? `${ic('check')} Saved at ${st}` : ''}</span></div>
    <ul class="problems">${(S.problems[sec] || []).map((p) => `<li>${esc(p)}</li>`).join('')}</ul>`;
}
function updateSavebar(sec) {
  const el = document.querySelector(`[data-savebar="${sec}"]`);
  if (!el) return;
  keepFocus(() => morph(el, savebarInner(sec)));
}

function show(id, html) {
  const el = document.getElementById(id);
  if (!el) return;
  // No markup cache here: form fields change the DOM between renders.
  keepFocus(() => morph(el, html));
  el.hidden = false;
}

function errText(e) { return e && e.message ? e.message : 'Could not reach the timer.'; }

async function run(key, name, body, okMsg) {
  if (S.busy.has(key)) return null;
  if (!online()) { toast('Not connected to the timer; nothing was sent.', { kind: 'bad' }); return null; }
  S.busy.add(key);
  try {
    const r = await client.cmd(name, body);
    const m = okMsg || (r && r.message);
    if (m) { toast(m, { kind: 'ok' }); say(m); }
    return r;
  } catch (e) {
    if (e.code === 'ack_required' && e.details && e.details.warnings) {
      S.busy.delete(key);
      const ok = await ask({ title: 'Please confirm', danger: true, yes: 'Continue anyway', body: `<ul class="issues">${e.details.warnings.map((w) => `<li class="w">${ic('warn')}<span>${esc(w.message)}</span></li>`).join('')}</ul>` });
      if (ok) return run(key, name, { ...body, acknowledge: e.details.warnings.map((w) => w.code) }, okMsg);
      return null;
    }
    toast(errText(e), { kind: 'bad', ms: 10000 });
    say(errText(e));
    return null;
  } finally {
    S.busy.delete(key);
  }
}

// --- connection chip -----------------------------------------------------------------------

function renderConn() {
  const el = $('#conn');
  const s = S.snap;
  let h;
  if (online()) h = `<span class="chip ok">${ic('link')}Connected${s ? ' · rev ' + s.revision : ''}</span>`;
  else if (client.status === 'connecting') h = `<span class="chip off">${ic('sync')}Connecting…</span>`;
  else h = `<span class="chip warn">${ic('sync')}Reconnecting…</span>`;
  if (el._h !== h) { el._h = h; el.innerHTML = h; }
}

// --- sections ---------------------------------------------------------------------------------

function renderShow() {
  const s = S.snap;
  if (!s || !S.cfg) return;
  const rt = s.runtime;
  const ag = s.agenda;
  const off = s.clock.rehearsal_offset_seconds;
  const state = !ag ? 'No agenda' : rt.armed ? 'Armed (live)' : 'Disarmed (rehearsal-safe)';
  show('s-show', `<h2 id="h-show">Show and agenda ${rt.armed ? '<span class="tally">LIVE</span>' : `<span class="safe">${ic('shield')}DISARMED</span>`}</h2>
    <dl class="kv"><dt>State</dt><dd>${esc(state)}${rt.state ? ` · ${esc(rt.state.replace(/_/g, ' '))}` : ''}${rt.disarm_reason && rt.disarm_reason !== 'manual' ? ` · disarmed itself: ${esc(rt.disarm_reason.replace(/_/g, ' '))}` : ''}</dd>
      <dt>Agenda</dt><dd>${ag ? `${esc(ag.label)} · ${plural(ag.slots.length, 'slot')} · ${ag.date ? esc(dayLong(ag.date)) : ''} · ${esc(ag.time_zone)}` : 'None loaded'}</dd>
      <dt>Revision</dt><dd>${s.revision}</dd>
      <dt>Device clock</dt><dd>${s.clock.valid ? `${ic('check')} valid` : `${ic('err')} looks invalid: fix NTP before arming`}${off ? ` · rehearsal clock ${esc(signedDuration(off))} (agenda time now ${hhmm(new Date(client.now()).toISOString(), tz())})` : ''}</dd>
      <dt>Show history</dt><dd>${rt.history_present ? 'Some slots are marked finished' : 'Clean (every slot pending)'}</dd></dl>
    <div class="tests">
      ${rt.armed ? `<button type="button" class="btn danger" data-act="disarm" data-k="sh-dis">${ic('power')}Disarm show…</button>` : `<button type="button" class="btn primary" data-act="arm" data-k="sh-arm" ${ag ? '' : 'disabled'}>${ic('shield')}Arm show…</button>`}
      <button type="button" class="btn" data-act="import" data-k="sh-imp">${ic('upload')}Import CSV…</button>
      <button type="button" class="btn" data-act="reset" data-k="sh-reset" ${rt.armed ? 'disabled' : ''}>${ic('sync')}Reset show history…</button>
    </div>
    <h3 class="subh">Rehearsal</h3>
    <p class="lead">Only while disarmed. The rehearsal clock makes agenda time start at a chosen time on the agenda date (every view shows that it is active); changing it clears the show history. The demo agenda replaces the current agenda.</p>
    <div class="row"><label class="field"><span>Rehearse from (agenda time, HH:MM)</span><input class="inp num" id="rehTime" data-k="rehTime" inputmode="numeric" autocomplete="off" placeholder="08:25" ${rt.armed || !ag ? 'disabled' : ''}></label>
      <button type="button" class="btn" data-act="reh-set" data-k="reh-set" ${rt.armed || !ag ? 'disabled' : ''}>${ic('clock')}Set rehearsal clock</button>
      <button type="button" class="btn" data-act="reh-clear" data-k="reh-clear" ${rt.armed || !off ? 'disabled' : ''}>Clear</button></div>
    <div class="row"><label class="field"><span>Demo agenda starts in (minutes; negative starts mid-agenda)</span><input class="inp num" id="demoMin" data-k="demoMin" type="number" min="-600" max="1440" step="1" value="2" ${rt.armed ? 'disabled' : ''}></label>
      <button type="button" class="btn" data-act="demo" data-k="demo" ${rt.armed ? 'disabled' : ''}>${ic('file')}Load demo agenda…</button></div>
    ${rt.armed ? `<p class="hint">${ic('info')} Disarm the show to use the rehearsal tools.</p>` : ''}`);
}

function renderEvent() {
  const d = S.draft.event;
  show('s-event', `<h2 id="h-event">Event</h2>
    <p class="lead">The time zone preselected for CSV imports and the demo agenda. The import dialog always shows it and lets the moderator change it; it is never taken from a browser or phone.</p>
    <div class="grid2"><label class="field"><span>Default event time zone (IANA)</span><select class="inp" ${fieldAttrs('event', 'default_time_zone', 'str')}>${zones(d.default_time_zone).map((z) => `<option${z === d.default_time_zone ? ' selected' : ''}>${esc(z)}</option>`).join('')}</select></label></div>
    ${savebar('event')}`);
}

function clipOptions(cur) {
  const clips = (S.caps && S.caps.audio && S.caps.audio.clips) || [];
  const opts = [[-1, 'Silent (no chime)'], ...clips.map((c) => [c.id, `${c.id}: ${c.name || 'clip'}`])];
  if (cur >= 0 && !clips.some((c) => c.id === cur)) opts.push([cur, `${cur}: (not reported by the device)`]);
  return sel(opts, cur);
}

function renderCues() {
  const d = S.draft.cues;
  const rows = d.thresholds.map((th, i) => `<tr>
      <td><input class="inp num" type="number" min="0.25" max="180" step="any" value="${+(th.seconds / 60).toFixed(2)}" ${fieldAttrs('cues', `thresholds.${i}.seconds`, 'min')} aria-label="Threshold ${i + 1}: minutes before the end"> <span class="meta">min</span></td>
      <td><select class="inp" ${fieldAttrs('cues', `thresholds.${i}.level`, 'str')} aria-label="Threshold ${i + 1}: visual level">${sel([['normal', 'Normal'], ['warning', 'Wrap-up (amber)'], ['final', 'Final (amber)']], th.level)}</select></td>
      <td><select class="inp" ${fieldAttrs('cues', `thresholds.${i}.clip`, 'int', 'data-rerender="1"')} aria-label="Threshold ${i + 1}: chime clip">${clipOptions(th.clip)}</select></td>
      <td class="t"><button type="button" class="btn small" data-act="test-clip" data-clip="${th.clip}" data-k="tc-${i}" ${th.clip < 0 ? 'disabled' : ''}>${ic('sound')}Test</button>
        <button type="button" class="xbtn" data-act="th-del" data-i="${i}" data-k="thd-${i}" aria-label="Remove threshold ${i + 1}">${ic('x')}</button></td></tr>`).join('');
  show('s-cues', `<h2 id="h-cues">Cues</h2>
    <p class="lead">Thresholds counted back from each slot's end. Each sounds at most once per activation (never when a slot starts below it, never replayed after a reconnect). Levels drive the display colours and the signal light; a clip of −1 is silent. Mute on the moderator page silences chimes only.</p>
    <div class="tblwrap"><table class="tbl"><thead><tr><th>Before the end</th><th>Level</th><th>Chime clip</th><th></th></tr></thead><tbody>${rows || '<tr><td colspan="4" class="muted-cell">No thresholds: the display only shows TIME at the end.</td></tr>'}</tbody></table></div>
    <div class="tests"><button type="button" class="btn small" data-act="th-add" data-k="th-add" ${d.thresholds.length >= 6 ? 'disabled' : ''}>${ic('plus')}Add threshold</button><span class="meta">At most 6; between 10 s and 3 h.</span></div>
    <div class="grid2">${check('cues', 'zero_cue', 'Zero cue: chime when time is up', 'bool', '(held slots or before a gap)')}
      <label class="field"><span>Zero cue clip</span><select class="inp" ${fieldAttrs('cues', 'zero_clip', 'int', 'data-rerender="1"')}>${clipOptions(d.zero_clip)}</select></label>
      <label class="field"><span>Keep TIME on the display after a slot runs out into a gap (seconds)</span><input class="inp num" type="number" min="0" max="600" step="1" value="${d.time_linger_seconds}" ${fieldAttrs('cues', 'time_linger_seconds', 'int')}></label></div>
    <h3 class="subh">Slot types with a presenter countdown and cues</h3>
    <div class="pillrow">${['talk', 'qa', 'break', 'other'].map((x) => `<label class="check"><input type="checkbox" value="${x}" ${fieldAttrs('cues', 'types', 'set')} data-k="cues-types-${x}" ${d.types.includes(x) ? 'checked' : ''}>${esc(TYPE_WORD[x])}</label>`).join('')}</div>
    ${savebar('cues')}`);
}

function renderDisplay() {
  const d = S.draft.display;
  const keys = ['normal', 'warning', 'final', 'time', 'break'].filter((k) => d.colors[k]);
  const rows = keys.map((k) => `<tr><td class="lvl">${esc(LEVEL_WORD[k] || k)}</td>
      <td><input class="inp" type="color" value="${esc(d.colors[k].text.toLowerCase())}" ${fieldAttrs('display', `colors.${k}.text`, 'color')} aria-label="${esc(LEVEL_WORD[k] || k)} text colour"></td>
      <td><input class="inp" type="color" value="${esc(d.colors[k].background.toLowerCase())}" ${fieldAttrs('display', `colors.${k}.background`, 'color')} aria-label="${esc(LEVEL_WORD[k] || k)} background colour"></td>
      <td><span class="swatch num" data-swatch="${k}">${k === 'time' ? esc(d.time_text || 'TIME') : k === 'break' ? 'BREAK' : k === 'normal' ? '12:34' : '04:59'}</span></td></tr>`).join('');
  const b = d.brightness || { mode: 'device', level: 4 };
  const devB = S.caps && S.caps.display && S.caps.display.brightness;
  const devText = !devB ? 'not reported' : devB.adaptiveBrightness ? `adaptive, ${devB.minAdaptiveLevel}–${devB.maxAdaptiveLevel} of 7` : `fixed at ${devB.manualLevel} of 7`;
  const fixed = b.mode === 'fixed';
  show('s-display', `<h2 id="h-display">Presenter display (C17)</h2>
    <p class="lead">What the presenter sees on the 1920 × 480 display. Seconds mode shows MM:SS (H:MM:SS from one hour); use minutes or cues mode if per-second updates flicker on this firmware. Colours reinforce the digits; the text-only fallback shows white on black always.</p>
    <div class="grid2">${check('display', 'enabled', 'Drive the display')}
      <label class="field"><span>Mode</span><select class="inp" ${fieldAttrs('display', 'mode', 'str')}>${sel([['seconds', 'Seconds (MM:SS)'], ['minutes', 'Minutes ("12 MIN")'], ['cues', 'Cues only ("5 MIN LEFT", TIME)']], d.mode)}</select></label>
      <label class="field"><span>Text size</span><select class="inp" ${fieldAttrs('display', 'text_size', 'str')}>${sel([['large', 'Large'], ['medium', 'Medium'], ['small', 'Small']], d.text_size)}</select></label>
      <label class="field"><span>Notification expiry (ms; 0 = until replaced)</span><input class="inp num" type="number" min="0" max="600000" step="100" value="${d.expiry_ms}" ${fieldAttrs('display', 'expiry_ms', 'int')}></label>
      <label class="field"><span>Text at the deadline</span><input class="inp" maxlength="16" value="${esc(d.time_text)}" ${fieldAttrs('display', 'time_text', 'str')}></label>
      ${check('display', 'colors_enabled', 'Use colours (off = white on black)')}
      ${check('display', 'show_breaks', 'Show "BREAK UNTIL HH:MM" during breaks')}
      ${check('display', 'show_next_in_gap', 'Show "NEXT HH:MM" between slots (when the next slot is today)')}</div>
    <h3 class="subh">Display brightness</h3>
    <div class="grid2">
      <label class="field"><span>Brightness</span><select class="inp" ${fieldAttrs('display', 'brightness.mode', 'str', 'data-rerender="1"')}>${sel([['device', 'As set on the device'], ['adaptive', 'Adaptive (follows the room light)'], ['fixed', 'Fixed level']], b.mode)}</select></label>
      <label class="field"><span>Level <output class="num" data-out="display-brightness.level">${b.level}</output> of 7${fixed ? '' : ' · for a fixed level'}</span>
        <span class="slide"><span class="end">Dim</span><input class="range" type="range" min="1" max="7" step="1" value="${b.level}" ${fieldAttrs('display', 'brightness.level', 'int')} ${fixed ? '' : 'disabled'} aria-label="Display brightness, 1 (dim) to 7 (bright)"><span class="end">Bright</span></span></label></div>
    <p class="hint">On the device now: ${esc(devText)}. The C17 pauses adaptive brightness while the timer is on screen, so a fixed level is steadier during a show. Saved changes apply at once, even while the show is armed.</p>
    <p class="hint bad" id="brightErr" role="status">${esc((S.output && S.output.brightness_error) || '')}</p>
    <h3 class="subh">Colours</h3>
    <div class="tblwrap"><table class="tbl"><thead><tr><th>Level</th><th>Text</th><th>Background</th><th>Sample</th></tr></thead><tbody>${rows}</tbody></table></div>
    <div class="tests"><button type="button" class="btn" data-act="test-display" data-k="td" ${armed() ? 'disabled' : ''}>${ic('display')}Test display (shows TEST for 5 s)</button>${armed() ? '<span class="meta">Disarm the show to test the display.</span>' : ''}</div>
    ${savebar('display')}`);
  paintSwatches();
}

function paintSwatches() {
  const d = S.draft.display;
  if (!d) return;
  for (const el of $$('[data-swatch]')) {
    const c = d.colors[el.dataset.swatch];
    if (!c) continue;
    const plain = !d.colors_enabled;
    el.style.color = plain ? '#ffffff' : c.text;
    el.style.backgroundColor = plain ? '#000000' : c.background;
  }
}

function lightFunction() {
  const fs = (S.caps && S.caps.light && S.caps.light.functions) || [];
  const name = S.draft.light.function || (S.caps && S.caps.light && S.caps.light.function) || '';
  return fs.find((f) => f.function === name) || fs[0] || null;
}

function renderLight() {
  const d = S.draft.light;
  const fs = (S.caps && S.caps.light && S.caps.light.functions) || [];
  const fn = lightFunction();
  const patterns = fn ? fn.patterns || [] : [];
  // Brightness steps the device reports; on limited (PoE) power only intensityLimited is valid.
  const limited = !!fn && /^limited$/i.test(fn.powerMode || '');
  const steps = (pat) => {
    const lim = limited && pat && (pat.intensityLimited || []).some((n) => n > 0);
    const list = ((lim ? pat.intensityLimited : pat && pat.intensity) || []).filter((n) => n > 0);
    return list.length ? list : [1, 2, 3, 4, 5];
  };
  const row = (lv) => {
    const L = d.levels[lv] || { off: true, pattern: '', color: '', intensity: 0, speed: 0 };
    const pat = patterns.find((p) => p.pattern === L.pattern) || null;
    const pOpts = patterns.map((p) => [p.pattern, p.pattern]);
    if (L.pattern && !pOpts.some((o) => o[0] === L.pattern)) pOpts.push([L.pattern, `${L.pattern} (not reported)`]);
    const cOpts = (pat ? pat.colors : []).map((c) => [c, c]);
    if (L.color && !cOpts.some((o) => o[0] === L.color)) cOpts.push([L.color, `${L.color} (not reported)`]);
    const range = (list) => (list && list.length ? list : [0, 1, 2, 3, 4, 5]).map((n) => [n, String(n)]);
    const st = steps(pat);
    const lo = Math.min(...st);
    const hi = Math.max(...st);
    const val = Math.min(hi, Math.max(lo, L.intensity || lo));
    return `<tr><td class="lvl">${esc(LEVEL_WORD[lv])}</td>
      <td><label class="check"><input type="checkbox" ${fieldAttrs('light', `levels.${lv}.off`, 'bool', 'data-rerender="1"')} ${L.off ? 'checked' : ''}>Off</label></td>
      <td>${pOpts.length ? `<select class="inp" ${fieldAttrs('light', `levels.${lv}.pattern`, 'str', 'data-rerender="1"')} ${L.off ? 'disabled' : ''} aria-label="${LEVEL_WORD[lv]} pattern">${sel(pOpts, L.pattern)}</select>` : `<input class="inp" value="${esc(L.pattern)}" ${fieldAttrs('light', `levels.${lv}.pattern`, 'str')} ${L.off ? 'disabled' : ''} aria-label="${LEVEL_WORD[lv]} pattern">`}</td>
      <td>${cOpts.length ? `<select class="inp" ${fieldAttrs('light', `levels.${lv}.color`, 'str')} ${L.off ? 'disabled' : ''} aria-label="${LEVEL_WORD[lv]} colour">${sel(cOpts, L.color)}</select>` : `<input class="inp" value="${esc(L.color)}" ${fieldAttrs('light', `levels.${lv}.color`, 'str')} ${L.off ? 'disabled' : ''} aria-label="${LEVEL_WORD[lv]} colour">`}</td>
      <td><span class="slide"><input class="range" type="range" min="${lo}" max="${hi}" step="1" value="${val}" ${fieldAttrs('light', `levels.${lv}.intensity`, 'int')} ${L.off ? 'disabled' : ''} aria-label="${LEVEL_WORD[lv]} brightness, ${lo} to ${hi}"><output class="num" data-out="light-levels.${lv}.intensity">${val}</output></span></td>
      <td><select class="inp" ${fieldAttrs('light', `levels.${lv}.speed`, 'int')} ${L.off ? 'disabled' : ''} aria-label="${LEVEL_WORD[lv]} speed">${sel(range(pat && pat.speed), L.speed)}</select></td>
      <td><button type="button" class="btn small" data-act="test-light" data-level="${lv}" data-k="tl-${lv}" ${armed() ? 'disabled' : ''}>${ic('light')}Test</button></td></tr>`;
  };
  const fOpts = [['', `Automatic${S.caps && S.caps.light && S.caps.light.function ? ' (' + S.caps.light.function + ')' : ''}`], ...fs.map((f) => [f.function, `${f.function}${f.functionClass ? ' · ' + f.functionClass : ''}`])];
  if (d.function && !fOpts.some((o) => o[0] === d.function)) fOpts.push([d.function, `${d.function} (not reported)`]);
  show('s-light', `<h2 id="h-light">Signal light</h2>
    <p class="lead">Patterns and colours come from the device (discovered, never assumed). Prefer steady patterns: no fast flashing and never the strobe. Light cues can be switched off; the display still carries the time.</p>
    <div class="grid2">${check('light', 'enabled', 'Drive the signal light')}
      <label class="field"><span>Light function</span><select class="inp" ${fieldAttrs('light', 'function', 'str', 'data-rerender="1"')}>${sel(fOpts, d.function)}</select></label>
      <label class="field"><span>Priority (1–13)</span><input class="inp num" type="number" min="1" max="13" step="1" value="${d.priority}" ${fieldAttrs('light', 'priority', 'int')}></label></div>
    ${S.caps && S.caps.light && !S.caps.light.supported ? `<div class="warnbox">${ic('warn')}<span>The device did not report a usable signal light${S.caps.light.detail ? ': ' + esc(S.caps.light.detail) : ''}. Text-only fallback.</span></div>` : ''}
    <div class="tblwrap"><table class="tbl"><thead><tr><th>Level</th><th></th><th>Pattern</th><th>Colour</th><th>Brightness</th><th>Speed</th><th>Test</th></tr></thead><tbody>${LEVELS.map(row).join('')}</tbody></table></div>
    <p class="hint">Saved brightness shows on the C17 at once, also during a show.${limited ? ' This light runs on limited (PoE) power, which caps its brightness.' : ''}</p>
    ${armed() ? '<p class="hint">Light tests need the show disarmed.</p>' : '<p class="hint">Tests run for 6 seconds and are labelled on the moderator page.</p>'}
    ${savebar('light')}`);
}

function renderAudio() {
  const d = S.draft.audio;
  const opts = (S.caps && S.caps.audio && S.caps.audio.play_options) || [];
  show('s-audio', `<h2 id="h-audio">Audio</h2>
    <p class="lead">Short local chimes at the cue thresholds (pick the clips under Cues). Keep them quiet and distinct from alarms; test the volume in the actual room. Voice replies play on the moderator's phone, never on the C17.</p>
    <div class="grid2">${check('audio', 'enabled', 'Play cue chimes on the C17')}
      <label class="field"><span>Volume (1–1000; 0 = device default)</span><input class="inp num" type="number" min="0" max="1000" step="1" value="${d.volume}" ${fieldAttrs('audio', 'volume', 'int')}></label></div>
    ${S.caps && !opts.includes('volume') ? `<p class="hint">${ic('info')} This device does not report a volume option; the volume setting is ignored.</p>` : ''}
    ${savebar('audio')}`);
}

function renderVoice() {
  const d = S.draft.voice;
  const key = S.secrets.gemini_api_key || 'missing';
  const keyText = { stored: 'stored on the device', environment: 'from the environment (development)', missing: 'missing' }[key] || key;
  show('s-voice', `<h2 id="h-voice">Voice</h2>
    <p class="lead">Live voice on the moderator's phone through the device (Gemini Live). The provider key stays on the device and is never shown again. Edits by voice are read back and need a confirmation; Hold and Mute apply at once. Manual controls always keep working.</p>
    <div class="grid2">${check('voice', 'enabled', 'Offer voice on the moderator page')}
      <label class="field"><span>Model</span><input class="inp" value="${esc(d.model)}" ${fieldAttrs('voice', 'model', 'str')} autocomplete="off"></label>
      <label class="field"><span>Voice</span><input class="inp" value="${esc(d.voice)}" ${fieldAttrs('voice', 'voice', 'str')} autocomplete="off"></label>
      <label class="field"><span>Language (BCP-47)</span><input class="inp" value="${esc(d.language)}" ${fieldAttrs('voice', 'language', 'str')} autocomplete="off"></label>
      <label class="field"><span>Close after silence (seconds, 15–300)</span><input class="inp num" type="number" min="15" max="300" step="1" value="${d.idle_seconds}" ${fieldAttrs('voice', 'idle_seconds', 'int')}></label>
      <label class="field"><span>Session token lifetime (minutes, 2–30)</span><input class="inp num" type="number" min="2" max="30" step="1" value="${d.token_minutes}" ${fieldAttrs('voice', 'token_minutes', 'int')}></label>
      ${check('voice', 'share_presenter_names', 'Share presenter names with the provider')}</div>
    ${savebar('voice')}
    <h3 class="subh">Provider API key</h3>
    <p class="lead">Configured: <b>${esc(keyText)}</b>. Write-only: a stored key is never sent back to a browser.</p>
    <div class="keyrow"><label class="field"><span>New Gemini API key</span><input class="inp" id="apiKey" data-k="apiKey" type="password" autocomplete="off" spellcheck="false" placeholder="Paste to replace the stored key"></label>
      <button type="button" class="btn primary" data-act="key-save" data-k="key-save">Store key</button>
      <button type="button" class="btn" data-act="key-clear" data-k="key-clear" ${key === 'stored' ? '' : 'disabled'}>Remove stored key</button></div>`);
}

function renderRoom() {
  const d = S.draft.room;
  show('s-room', `<h2 id="h-room">Room view (projector)</h2>
    <p class="lead">The read-only projector page shows Now, Up next and revised times. It never shows controls, private notes or credentials.</p>
    <div class="grid2">${check('room', 'show_presenters', 'Show presenter names')}
      ${check('room', 'show_countdown', 'Show the time left of the current slot', 'bool', '(off by default)')}
      <label class="field"><span>Items in the "Later today" list (1–20)</span><input class="inp num" type="number" min="1" max="20" step="1" value="${d.upcoming_count}" ${fieldAttrs('room', 'upcoming_count', 'int')}></label></div>
    <h3 class="subh">Anonymous room view</h3>
    ${check('room', 'public_enabled', 'Allow the room view without signing in (…/public/)', 'bool')}
    <div class="${d.public_enabled ? 'dangerbox' : 'warnbox'}">${ic('warn')}<span>When this is on, anyone who can reach the speaker on the network can open the room view at <b>/local/c17timer/public/</b> without a password: it shows the agenda titles, presenters and times (never notes or controls) and cannot change anything. Leave it off unless the projector cannot sign in.</span></div>
    ${savebar('room')}`);
}

function healthRows() {
  const h = (S.output && S.output.health) || {};
  return ['display', 'light', 'audio'].map((ch) => {
    const x = h[ch] || { status: 'unknown' };
    const cls = { ok: 'ok', degraded: 'warn', failed: 'danger', disabled: 'off' }[x.status] || 'off';
    return `<tr><td class="lvl">${ch.charAt(0).toUpperCase() + ch.slice(1)}</td><td><span class="chip ${cls}">${esc(x.status)}</span></td><td class="t">${x.last_ok ? hhmm(x.last_ok, tz()) : '–'}</td><td>${esc(x.last_error || x.detail || '')}</td><td class="t">${x.consecutive_failures || 0}</td><td class="t">${x.last_latency_ms != null ? x.last_latency_ms + ' ms' : '–'}</td><td class="t">${x.sent || 0}</td></tr>`;
  }).join('');
}

function refreshCapsSoon() {
  setTimeout(async () => {
    try { S.caps = await fetchJSON('api/capabilities'); } catch { return; }
    if (!dirty('display')) renderDisplay();
    renderDevice();
  }, 1500);
}

let healthAt = 0;
function renderHealth() {
  const be = $('#brightErr');
  const bmsg = (S.output && S.output.brightness_error) || '';
  if (be && be.textContent !== bmsg) be.textContent = bmsg;
  const el = $('#healthBody');
  if (!el) return;
  // Status changes show at once; counters and latency refresh every 5 s.
  const hh = (S.output && S.output.health) || {};
  const key = ['display', 'light', 'audio'].map((c) => hh[c] ? `${hh[c].status}|${hh[c].last_error || ''}|${hh[c].consecutive_failures}` : '').join(';');
  if (el._key === key && Date.now() - healthAt < 5000) return;
  el._key = key;
  healthAt = Date.now();
  const h = healthRows();
  if (el._h !== h) { el._h = h; el.innerHTML = h; }
  const tm = $('#testMode');
  if (tm) tm.textContent = S.output && S.output.test_mode ? `Test running: ${S.output.test_mode}` : '';
}

function renderDevice() {
  if (!S.cfg) return;
  const c = S.caps;
  const info = c && c.info;
  const fns = (c && c.light && c.light.functions) || [];
  const clips = (c && c.audio && c.audio.clips) || [];
  show('s-device', `<h2 id="h-device">Device and output tests</h2>
    <p class="lead">Capabilities are discovered from the device on every probe. Tests are explicit, labelled and short; display and light tests need the show disarmed.</p>
    ${c ? `<dl class="kv"><dt>Adapter</dt><dd>${esc(c.kind || '')}</dd><dt>Model</dt><dd>${esc(info ? `${info.full_name || info.model}${info.firmware ? ' · AXIS OS ' + info.firmware : ''}` : 'unknown')}</dd>
      <dt>Display</dt><dd>${c.display && c.display.supported ? ic('check') + ' supported' : ic('err') + ' not available'}${c.display && c.display.detail ? ' · ' + esc(c.display.detail) : ''}</dd>
      <dt>Signal light</dt><dd>${c.light && c.light.supported ? `${ic('check')} ${esc(fns.map((f) => `${f.function} (${(f.patterns || []).map((p) => `${p.pattern}: ${(p.colors || []).join(', ')}`).join('; ')})`).join(' · '))}` : ic('err') + ' not available'}</dd>
      <dt>Audio clips</dt><dd>${clips.length ? esc(clips.map((x) => `${x.id}: ${x.name}`).join(' · ')) : 'none reported'}${c.audio && c.audio.play_options && c.audio.play_options.length ? ` · options: ${esc(c.audio.play_options.join(', '))}` : ''}</dd>
      <dt>Probed</dt><dd>${c.probed_at ? esc(dateISO(c.probed_at, tz()) + ' ' + hhmm(c.probed_at, tz())) : '–'}</dd></dl>` : '<p class="empty">Not probed yet.</p>'}
    <div class="tests"><button type="button" class="btn" data-act="probe" data-k="probe">${ic('sync')}Probe the device again</button></div>
    <h3 class="subh">Output health</h3>
    <div class="tblwrap"><table class="tbl"><thead><tr><th>Channel</th><th>Status</th><th>Last OK</th><th>Last error / detail</th><th>Failures</th><th>Latency</th><th>Sent</th></tr></thead><tbody id="healthBody"></tbody></table></div>
    <p class="hint" id="testMode" role="status"></p>
    <h3 class="subh">Tests</h3>
    <div class="tests">
      <button type="button" class="btn" data-act="test-display" data-k="td2" ${armed() ? 'disabled' : ''}>${ic('display')}Display</button>
      ${LEVELS.map((lv) => `<button type="button" class="btn" data-act="test-light" data-level="${lv}" data-k="tl2-${lv}" ${armed() ? 'disabled' : ''}>${ic('light')}Light: ${LEVEL_WORD[lv]}</button>`).join('')}
    </div>
    <div class="row"><label class="field"><span>Audio clip</span><select class="inp" id="testClip" data-k="testClip">${clips.map((x) => `<option value="${x.id}">${esc(`${x.id}: ${x.name}`)}</option>`).join('') || '<option value="-1">No clips reported</option>'}</select></label>
      <button type="button" class="btn" data-act="test-clip" data-k="tc-dev" ${clips.length ? '' : 'disabled'}>${ic('sound')}Play clip</button></div>
    ${armed() ? '<p class="hint">The show is armed: only the audio test is available.</p>' : ''}`);
  const h = $('#healthBody');
  if (h) { h._h = ''; h._key = null; }
  renderHealth();
}

function renderAudit() {
  const recs = S.audit;
  const rows = recs ? recs.slice().reverse().map((r) => `<tr><td class="t">${r.at ? esc(dateISO(r.at, tz()) + ' ' + hhmm(r.at, tz())) : ''}</td><td>${esc(r.actor || '')}</td><td>${esc(r.role || '')}</td><td>${esc(r.origin || '')}</td><td>${esc(r.op || '')}</td><td>${esc(r.summary || '')}</td><td class="t">${r.revision || ''}</td><td class="t muted-cell">${esc((r.request_id || '').slice(0, 8))}</td></tr>`).join('') : '';
  show('s-audit', `<h2 id="h-audit">Audit log</h2>
    <p class="lead">Committed changes and explicit actions on this device: when, who (from the device account), role, origin (ui, mcp, voice), what. No credentials are recorded. Newest first.</p>
    <div class="tests"><button type="button" class="btn" data-act="audit" data-k="audit">${ic('sync')}${recs ? 'Refresh' : 'Load the audit log'}</button>${recs ? `<span class="meta">${plural(recs.length, 'record')}</span>` : ''}</div>
    ${recs ? `<div class="tblwrap tall"><table class="tbl"><thead><tr><th>Time (${esc(tz())})</th><th>Actor</th><th>Role</th><th>Origin</th><th>Operation</th><th>Summary</th><th>Rev</th><th>Request</th></tr></thead><tbody>${rows || '<tr><td colspan="8" class="muted-cell">No records yet.</td></tr>'}</tbody></table></div>` : ''}`);
}

const RENDER = { event: renderEvent, cues: renderCues, display: renderDisplay, light: renderLight, audio: renderAudio, voice: renderVoice, room: renderRoom };
function renderSection(sec) { RENDER[sec](); }

function renderAll() {
  renderConn();
  renderShow();
  for (const sec of SECTIONS) renderSection(sec);
  renderDevice();
  renderAudit();
}

// --- field binding ------------------------------------------------------------------------

function onField(e) {
  const el = e.target;
  const sec = el.dataset && el.dataset.sec;
  if (!sec || !el.dataset.path || !S.draft[sec]) return;
  const isSel = el.tagName === 'SELECT' || el.type === 'checkbox' || el.type === 'color';
  if (e.type === 'input' && isSel && el.type !== 'color') return;
  if (e.type === 'change' && !isSel) return;
  let v;
  let bad = false;
  switch (el.dataset.type) {
    case 'bool': v = el.checked; break;
    case 'int': v = parseInt(el.value, 10); bad = Number.isNaN(v) || (el.validity && !el.validity.valid); break;
    case 'min': { const f = parseFloat(el.value); v = Math.round(f * 60); bad = Number.isNaN(f) || (el.validity && !el.validity.valid); break; }
    case 'color': v = el.value.toUpperCase(); break;
    case 'set': {
      const arr = (getPath(S.draft[sec], el.dataset.path) || []).filter((x) => x !== el.value);
      if (el.checked) arr.push(el.value);
      v = arr;
      break;
    }
    default: v = el.value;
  }
  const inv = S.invalid[sec] || (S.invalid[sec] = new Set());
  if (bad) { inv.add(el.dataset.path); el.setAttribute('aria-invalid', 'true'); } else { inv.delete(el.dataset.path); el.removeAttribute('aria-invalid'); setPath(S.draft[sec], el.dataset.path, v); }
  S.problems[sec] = [];
  if (sec === 'display') paintSwatches();
  if (el.type === 'range') { const o = document.querySelector(`[data-out="${el.dataset.k}"]`); if (o) o.textContent = el.value; }
  if (el.dataset.rerender) {
    if (sec === 'light' && el.dataset.path.endsWith('.pattern')) {
      // A new pattern may not offer the old colour: pick its first colour.
      const fn = lightFunction();
      const lv = el.dataset.path.split('.')[1];
      const pat = fn && (fn.patterns || []).find((p) => p.pattern === v);
      if (pat && pat.colors && pat.colors.length && !pat.colors.includes(S.draft.light.levels[lv].color)) S.draft.light.levels[lv].color = pat.colors[0];
    }
    renderSection(sec);
  } else updateSavebar(sec);
}

async function save(sec) {
  if (!dirty(sec) || S.saving[sec]) return;
  S.saving[sec] = true;
  S.problems[sec] = [];
  updateSavebar(sec);
  try {
    // Partial documents: only the changed section is sent.
    const res = sec === 'cues'
      ? await client.cmd('set_cue_config', { ...S.draft.cues, request_id: client.requestId() })
      : await client.cmd('set_config', { [sec]: S.draft[sec] });
    S.cfg = res.config;
    S.secrets = res.secrets || S.secrets;
    S.draft[sec] = clone(S.cfg[sec]);
    S.saved[sec] = hhmm(new Date(client.now()).toISOString(), tz());
    toast(`Saved: ${sec} settings.`, { kind: 'ok' });
    say(`${sec} settings saved`);
    S.saving[sec] = false;
    renderSection(sec);
    if (sec === 'cues' || sec === 'display') renderDevice();
    if (sec === 'display') refreshCapsSoon(); // "On the device now" follows the applied brightness
  } catch (e) {
    S.saving[sec] = false;
    S.problems[sec] = (e.details && e.details.problems) || [errText(e)];
    toast(`Not saved: ${S.problems[sec][0]}`, { kind: 'bad', ms: 10000 });
    updateSavebar(sec);
  }
}

// --- actions ------------------------------------------------------------------------------

async function onClick(e) {
  const b = e.target.closest('[data-act]');
  if (!b || b.disabled) return;
  const act = b.dataset.act;
  const sec = b.dataset.sec;
  switch (act) {
    case 'save': save(sec); break;
    case 'revert': S.draft[sec] = clone(S.cfg[sec]); S.problems[sec] = []; if (S.invalid[sec]) S.invalid[sec].clear(); renderSection(sec); say('Reverted'); break;
    case 'th-add': {
      const th = S.draft.cues.thresholds;
      const used = new Set(th.map((x) => x.seconds));
      let sec2 = 120;
      while (used.has(sec2)) sec2 += 60;
      th.push({ seconds: sec2, level: 'warning', clip: -1 });
      th.sort((a, c) => c.seconds - a.seconds);
      renderCues();
      break;
    }
    case 'th-del': S.draft.cues.thresholds.splice(+b.dataset.i, 1); renderCues(); break;
    case 'test-clip': {
      const clip = b.dataset.clip != null ? +b.dataset.clip : +($('#testClip') || {}).value;
      if (!(clip >= 0)) return;
      await run('test-audio', 'test_output', { channel: 'audio', clip }, `Playing clip ${clip} on the C17 (test).`);
      break;
    }
    case 'test-display': await run('test-display', 'test_output', { channel: 'display' }, 'Display test sent: the C17 shows TEST for 5 seconds.'); break;
    case 'test-light': await run('test-light', 'test_output', { channel: 'light', level: b.dataset.level }, `Light test: ${LEVEL_WORD[b.dataset.level]} for 6 seconds.`); break;
    case 'probe': {
      b.disabled = true;
      const r = await run('probe', 'probe_device', {}, 'Device probed.');
      if (r) { S.caps = r; renderCues(); renderLight(); renderAudio(); renderDevice(); }
      b.disabled = false;
      break;
    }
    case 'audit': await loadAudit(); break;
    case 'key-save': {
      const inp = $('#apiKey');
      const v = inp.value.trim();
      if (!v) { toast('Paste a key first.'); inp.focus(); return; }
      const r = await run('key', 'set_secret', { name: 'gemini_api_key', value: v }, 'API key stored on the device.');
      inp.value = '';
      if (r) { S.secrets = r.secrets || S.secrets; renderVoice(); }
      break;
    }
    case 'key-clear': {
      const ok = await ask({ title: 'Remove the stored API key?', danger: true, yes: 'Remove key', body: '<p>Voice stops working until a new key is stored (an environment key, if any, is used in development).</p>' });
      if (!ok) return;
      const r = await run('key', 'clear_secret', { name: 'gemini_api_key' }, 'Stored API key removed.');
      if (r) { S.secrets = r.secrets || S.secrets; renderVoice(); }
      break;
    }
    case 'arm': {
      const ok = await ask({ title: 'Arm the show?', icon: 'shield', yes: 'Arm show', body: '<p>Once armed the schedule drives the C17, the signal light and the projector. The moderator page has the full preflight checklist.</p>' });
      if (ok) await run('arm', 'set_armed', { armed: true, client_time: new Date().toISOString(), request_id: client.requestId() });
      break;
    }
    case 'disarm': {
      const ok = await ask({ title: 'Disarm the show?', icon: 'power', danger: true, yes: 'Disarm', no: 'Keep it live', body: '<p>The C17 stops showing the countdown and the signal light goes off. Edits and history are kept.</p>' });
      if (ok) await run('arm', 'set_armed', { armed: false, request_id: client.requestId() });
      break;
    }
    case 'import': openImport({ client, defaultTz: S.cfg.event.default_time_zone, isAdmin: true }); break;
    case 'reset': {
      const ok = await ask({ title: 'Reset show history?', icon: 'sync', danger: true, yes: 'Reset history', body: '<p>Every slot becomes pending again. The schedule itself is not changed.</p>' });
      if (ok) await run('reset', 'reset_runtime', { request_id: client.requestId() });
      break;
    }
    case 'reh-set': {
      const v = parseHHMM($('#rehTime').value);
      if (!v) { toast('Type the agenda time as HH:MM, for example 08:25.', { kind: 'bad' }); return; }
      await run('reh', 'set_rehearsal_clock', { agenda_time: v, request_id: client.requestId() });
      break;
    }
    case 'reh-clear': await run('reh', 'set_rehearsal_clock', { agenda_time: '', request_id: client.requestId() }); break;
    case 'demo': {
      const n = parseInt($('#demoMin').value, 10);
      if (Number.isNaN(n)) { toast('Type a whole number of minutes.', { kind: 'bad' }); return; }
      const ok = await ask({ title: 'Load the demo agenda?', icon: 'file', danger: true, yes: 'Replace with demo', body: `<p>The current agenda and its edit history are replaced by the synthetic demo agenda (14 slots) starting ${n >= 0 ? `in ${n} min` : `${-n} min ago`}, in ${esc(S.cfg.event.default_time_zone)}.</p>` });
      if (ok) await run('demo', 'load_demo_agenda', { start_in_minutes: n, request_id: client.requestId() });
      break;
    }
    default: break;
  }
}

async function loadAudit() {
  try {
    const r = await fetchJSON('api/audit');
    S.audit = r.records || [];
  } catch (e) {
    toast(`Audit log: ${errText(e)}`, { kind: 'bad' });
  }
  renderAudit();
}

// --- boot ---------------------------------------------------------------------------------

async function boot() {
  bindToasts();
  bindDialog();
  try {
    await client.start();
  } catch (e) {
    $('#boot').textContent = e && e.status === 403 ? 'This page needs the admin role.' : 'Cannot reach the timer yet. Retrying…';
    setTimeout(boot, 4000);
    return;
  }
  superviseStream(client);
  try {
    const r = await client.cmd('get_config', {});
    S.cfg = r.config;
    S.secrets = r.secrets || {};
  } catch (e) {
    $('#boot').textContent = `Settings could not be loaded: ${errText(e)}`;
    return;
  }
  for (const sec of SECTIONS) S.draft[sec] = clone(S.cfg[sec]);
  try { S.caps = await fetchJSON('api/capabilities'); } catch { S.caps = null; }
  $('#boot').hidden = true;
  $('#toc').hidden = false;
  document.addEventListener('input', onField);
  document.addEventListener('change', onField);
  $('#adm').addEventListener('click', onClick);
  renderAll();
  // Save buttons pause while disconnected: refresh them only when that flips.
  let wasOnline = online();
  setInterval(() => {
    renderConn();
    const on = online();
    if (on !== wasOnline) { wasOnline = on; for (const sec of SECTIONS) updateSavebar(sec); }
  }, 1000);
  window.addEventListener('beforeunload', (ev) => { if (SECTIONS.some(dirty)) { ev.preventDefault(); ev.returnValue = ''; } });
}

boot();
