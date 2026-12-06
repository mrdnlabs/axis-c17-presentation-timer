// Moderator core: one client, the latest authoritative snapshot and output
// state, live-control commands (Hold/Release, Next, Undo, Mute, Arm/Disarm),
// the activity log and render scheduling. The desktop and phone views read
// from here; nothing in the browser decides runtime transitions.

import { C17Client, isOnline } from '../shared/api.js';
import { esc, hhmm, ms, displayName, plural, listJoin, dateLong, dayLong, tzOffset, TYPE_WORD, levelFor, countdown, overtime, signedDuration } from '../shared/format.js';
import { ic, toast, say, ask, openDialog, removeToast } from '../shared/ui.js';

export const hooks = { snapshot: () => {}, output: () => {}, status: () => {} };

export const client = new C17Client({
  onSnapshot: (s) => hooks.snapshot(s),
  onOutput: (o) => hooks.output(o),
  onStatus: (s) => hooks.status(s),
});

export const A = {
  snap: null,
  output: null,
  config: null, // get_config result (config + secrets)
  view: null, // 'desk' | 'phone'
  log: [],
  busy: new Set(),
  mine: new Set(), // change ids and revisions committed from this page
  undoAsk: false,
  renderFn: () => {},
};

export const PAUSED_MSG = 'This device is reconnecting. Changes and live controls are paused here; the C17 keeps timing on its own.';

// --- rendering -----------------------------------------------------------------

// Coalesced render: next animation frame, or a short timer when the page is in
// a background tab (frames pause there, but state such as a discarded
// preview must still be drawn before the moderator looks again).
let raf = 0;
let rafTimer = 0;
function flush() {
  cancelAnimationFrame(raf);
  clearTimeout(rafTimer);
  raf = 0;
  rafTimer = 0;
  A.renderFn();
}
export function render() {
  if (raf || rafTimer) return;
  raf = requestAnimationFrame(flush);
  rafTimer = setTimeout(flush, 150);
}

// --- data helpers ----------------------------------------------------------------

export function tz() {
  return (A.snap && A.snap.agenda && A.snap.agenda.time_zone) || (A.config && A.config.config.event.default_time_zone) || 'UTC';
}
export function slots() {
  return A.snap && A.snap.agenda ? A.snap.agenda.slots.slice().sort((a, b) => ms(a.start) - ms(b.start) || ms(a.end) - ms(b.end)) : [];
}
export function slotById(id) { return A.snap && A.snap.agenda ? A.snap.agenda.slots.find((s) => s.id === id) || null : null; }
export function label(s) { return displayName(s) || (s && s.title) || ''; }
export function full(s) { return s ? (s.presenter ? `${s.title} · ${s.presenter}` : s.title) : ''; }
export function t(iso) { return hhmm(iso, tz()); }
export function nowISO() { return new Date(client.now()).toISOString(); }
export function paused() { return !isOnline(client); }
export function cues() { return (A.config && A.config.config.cues) || (client.session && client.session.cues) || null; }
export function role() { return (client.session && client.session.role) || 'operator'; }

export function actorText(c) {
  if (!c) return 'someone';
  return c.origin === 'voice' && c.actor !== 'voice' ? `${c.actor} (voice)` : c.origin === 'mcp' && c.actor !== 'agent' ? `${c.actor} (agent)` : c.actor;
}

export function stripVerb(msg, verb) {
  return String(msg || '').replace(new RegExp('^' + verb + '\\s+'), '');
}

// --- live state readouts -------------------------------------------------------

// What the readouts show right now. Countdowns animate locally from the
// authoritative deadline; the server decides every transition.
export function liveInfo() {
  const s = A.snap;
  const out = { kind: 'none', remaining: 0, level: 'idle' };
  if (!s || !s.agenda) return out;
  const rt = s.runtime;
  const now = client.now();
  const th = cues() ? cues().thresholds : [];
  if (!rt.armed) {
    const w = rt.would_be_active ? slotById(rt.would_be_active.slot_id) : null;
    if (w) return { kind: 'rehearse', slot: w, remaining: ms(w.end) - now, level: levelFor(ms(w.end) - now, th), next: rt.next };
    return { kind: rt.next ? 'gap' : 'end', next: rt.next, remaining: rt.next ? ms(rt.next.start) - now : 0, level: 'idle', disarmed: true };
  }
  if (rt.current) {
    const c = rt.current;
    const rem = ms(c.deadline) - now;
    return { kind: 'live', cur: c, slot: slotById(c.slot_id), remaining: rem, level: levelFor(rem, th), held: !!c.held, next: rt.next };
  }
  if (rt.state === 'end_of_day' || !rt.next) return { kind: 'end', remaining: 0, level: 'idle' };
  return { kind: rt.state === 'before_start' ? 'pre' : 'gap', next: rt.next, remaining: ms(rt.next.start) - now, level: 'idle', idleHold: rt.state === 'idle_hold' };
}

// Big countdown text, its colour class and the state line.
export function cdView(L) {
  const tzz = tz();
  if (L.kind === 'live' || L.kind === 'rehearse') {
    const end = L.kind === 'live' ? L.cur.deadline : L.slot.end;
    if (L.remaining <= 0) {
      return { big: 'TIME', cls: 'time', state: `${ic('err')}TIME · over by ${overtime(L.remaining).slice(1)}${L.held ? ' · held' : ''}` };
    }
    if (L.level === 'warning' || L.level === 'final') {
      // Name the threshold that was reached: "5 min or less".
      const th = ((cues() && cues().thresholds) || []).slice().sort((a, b) => a.seconds - b.seconds).find((x) => L.remaining <= x.seconds * 1000);
      const lim = th ? (th.seconds % 60 ? `${th.seconds} s` : `${th.seconds / 60} min`) : '';
      return { big: countdown(L.remaining), cls: 'warn', state: `${ic('warn')}${lim ? lim + ' or less' : 'Wrap up'} · ends ${hhmm(end, tzz)}` };
    }
    return { big: countdown(L.remaining), cls: '', state: `${ic('clock')}left · ends ${hhmm(end, tzz)}` };
  }
  if (L.kind === 'end') return { big: '--:--', cls: 'idle', state: 'Nothing left today' };
  if (L.next && L.remaining > 20 * 3600000) return { big: '--:--', cls: 'idle', state: `starts ${dateLong(L.next.start, tzz)}, ${hhmm(L.next.start, tzz)}` };
  if (L.next) return { big: countdown(Math.max(0, L.remaining)), cls: 'idle', state: `until ${hhmm(L.next.start, tzz)}${L.idleHold ? ' · on hold' : ''}` };
  return { big: '--:--', cls: 'idle', state: '' };
}

// Schedule offset: the live slot's end against the import, or the next start when idle.
export function offsetSeconds() {
  const s = A.snap;
  if (!s || !s.agenda) return null;
  const rt = s.runtime;
  if (rt.current && rt.schedule_offset_seconds != null) return rt.schedule_offset_seconds;
  const n = rt.next ? slotById(rt.next.slot_id) : null;
  if (n && n.baseline_start) return Math.round((ms(n.start) - ms(n.baseline_start)) / 1000);
  return null;
}
export function offsetText() {
  const o = offsetSeconds();
  if (o == null) return 'No original times to compare';
  if (Math.abs(o) < 30) return 'On the original schedule';
  return `Running ${signedDuration(o)} vs original`;
}

export function holdInfo() {
  const s = A.snap;
  if (!s || !s.agenda) return { disabled: true, main: 'Hold', sub: 'No agenda loaded' };
  const rt = s.runtime;
  if (!rt.armed) return { disabled: true, main: 'Hold', sub: 'Arm the show first' };
  if (rt.hold) return { held: true, main: 'Release', sub: rt.release_action ? stripVerb(rt.release_action.message, 'Release') : 'Back to the schedule' };
  if (rt.current) return { main: 'Hold', sub: `Keep ${displayName(rt.current)} on past ${t(rt.current.deadline)}` };
  if (rt.next && (rt.state === 'gap' || rt.state === 'before_start')) return { main: 'Hold', sub: `Stay idle: ${displayName(rt.next)} won't start at ${t(rt.next.start)}` };
  return { disabled: true, main: 'Hold', sub: 'Nothing is on now' };
}

export function nextInfo() {
  const s = A.snap;
  if (!s || !s.agenda) return { disabled: true, main: 'Next', sub: 'No agenda loaded' };
  const rt = s.runtime;
  if (!rt.armed) return { disabled: true, main: 'Next', sub: 'Arm the show first' };
  const na = rt.next_action;
  if (!na) return { disabled: true, main: 'Next', sub: 'Nothing left today' };
  return { disabled: !na.available, main: 'Next', sub: stripVerb(na.message, 'Next'), overdue: na.overdue };
}

export function undoInfo() {
  const u = A.snap && A.snap.undo;
  if (!u) return { disabled: true, main: 'Undo', sub: 'Nothing to undo', short: 'Nothing yet' };
  return { main: 'Undo', sub: `${u.summary} · ${actorText(u)} · ${t(u.at)}`, short: u.summary, u };
}

export function chimesText() {
  const c = cues();
  if (!c) return 'Cue chimes';
  const cfgAudio = A.config && A.config.config.audio;
  if (cfgAudio && !cfgAudio.enabled) return 'Audio output is off in Setup';
  const mins = c.thresholds.filter((x) => x.clip >= 0).map((x) => (x.seconds % 60 ? `${x.seconds} s` : String(x.seconds / 60)));
  const zero = c.zero_cue && c.zero_clip >= 0;
  if (!mins.length && !zero) return 'Cues are silent (no clips set)';
  const list = mins.length ? `Chimes at ${listJoin(mins)} min` : 'Chime';
  return zero ? `${list}${mins.length ? ' and' : ''} at time` : list;
}

export function muteInfo() {
  const muted = !!(A.snap && A.snap.runtime.muted);
  return { muted, main: muted ? 'Unmute cues' : 'Mute cues', sub: muted ? 'Chimes are off' : chimesText(), short: muted ? 'Cues are off' : 'Cues are on' };
}

// --- health -----------------------------------------------------------------------

const CH = { display: ['display', 'Display'], light: ['light', 'Light'], audio: ['sound', 'Audio'] };

export function healthChip(ch) {
  const s = A.snap;
  const h = A.output && A.output.health ? A.output.health[ch] : null;
  const [icon, name] = CH[ch];
  const armed = s && s.runtime.armed;
  if (ch === 'audio' && s && s.runtime.muted) return ['off', 'mute', 'Audio muted'];
  if (!h) return ['off', icon, `${name} unknown`];
  switch (h.status) {
    case 'ok': return ['ok', icon, `${name} OK`];
    case 'degraded': return ['warn', 'warn', `${name} retrying · ${h.consecutive_failures} failed`];
    case 'failed': return ['danger', 'err', `${name} not responding`];
    case 'disabled': return ['off', icon, `${name} off (settings)`];
    default:
      if (ch === 'audio') return ['ok', icon, 'Audio on'];
      return ['off', icon, armed ? `${name} waiting` : `${name} not driven`];
  }
}

export function voiceChip(V) {
  const v = client.session && client.session.voice;
  if (V.st === 'error') return ['warn', 'micoff', 'Voice offline'];
  if (V.st !== 'off') return ['ok', 'mic', 'Voice on'];
  if (v && !v.enabled) return ['off', 'micoff', 'Voice off'];
  if (v && !v.configured) return ['off', 'micoff', 'Voice: no key'];
  return ['off', 'micoff', 'Voice idle'];
}

export function chipsHtml(V, { short = false } = {}) {
  const list = [healthChip('display'), healthChip('light'), healthChip('audio'), voiceChip(V)];
  const s = A.snap;
  if (s && !s.clock.valid) list.unshift(['danger', 'clock', 'Device clock invalid']);
  if (s && s.clock.rehearsal_offset_seconds) list.unshift(['warn', 'clock', short ? 'Rehearsal clock' : `Rehearsal clock ${signedDuration(s.clock.rehearsal_offset_seconds)}`]);
  if (A.output && A.output.test_mode) list.push(['pv', 'info', `Testing: ${A.output.test_mode}`]);
  return list.map(([c, i, tx]) => `<span class="chip ${c}">${ic(i)}${esc(tx)}</span>`).join('');
}

export function connChip() {
  const s = A.snap;
  const st = client.status;
  if (st === 'live' && isOnline(client)) return `<span class="chip ok">${ic('link')}Connected · rev ${s ? s.revision : '–'}</span>`;
  if (st === 'polling' && isOnline(client)) return `<span class="chip warn">${ic('sync')}Polling · rev ${s ? s.revision : '–'}</span>`;
  if (st === 'connecting') return `<span class="chip off">${ic('sync')}Connecting…</span>`;
  const last = client.lastMessage ? hhmm(new Date(client.lastMessage + client.offset).toISOString(), tz()) : '–';
  return `<span class="chip warn">${ic('sync')}Reconnecting… last update ${last}</span>`;
}

// --- preflight (Arm) -----------------------------------------------------------

export function preflight(V) {
  const s = A.snap;
  const out = [];
  if (!s) return out;
  const h = (A.output && A.output.health) || {};
  out.push(s.clock.valid ? ['ok', 'check', 'Device clock looks valid'] : ['bad', 'err', 'Device clock looks wrong: fix time sync (NTP) first']);
  const skew = Math.round(client.offset / 1000) - (s.clock.rehearsal_offset_seconds || 0);
  if (Math.abs(skew) > 60) out.push(['warn', 'warn', `This browser and the device clock differ by ${signedDuration(skew)}`]);
  if (s.clock.rehearsal_offset_seconds) out.push(['warn', 'clock', `Rehearsal clock active: agenda time is ${signedDuration(s.clock.rehearsal_offset_seconds)} from the device clock`]);
  for (const ch of ['display', 'light']) {
    const x = h[ch];
    const name = ch === 'display' ? 'Display' : 'Signal light';
    if (!x || x.status === 'unknown' || x.status === 'idle') out.push(['off', 'info', `${name}: not tested yet (Setup › Output tests)`]);
    else if (x.status === 'ok') out.push(['ok', 'check', `${name} answered${x.last_ok ? ' at ' + t(x.last_ok) : ''}`]);
    else if (x.status === 'disabled') out.push(['off', 'info', `${name} output is off in settings`]);
    else out.push(['bad', 'err', `${name} not responding${x.last_error ? ': ' + x.last_error : ''}`]);
  }
  out.push([chimesText().startsWith('Chimes') ? 'ok' : 'off', chimesText().startsWith('Chimes') ? 'check' : 'info', chimesText()]);
  const v = client.session && client.session.voice;
  out.push(v && v.enabled && v.configured ? ['ok', 'check', 'Voice ready on this page (optional)'] : ['off', 'info', 'Voice not set up (optional)']);
  if (s.agenda) {
    const n = s.agenda.slots.length;
    out.push(['ok', 'check', `Agenda: ${plural(n, 'slot')}, ${s.agenda.date ? dayLong(s.agenda.date) : ''}, ${s.agenda.time_zone}`]);
  } else out.push(['bad', 'err', 'No agenda loaded: import a CSV first']);
  if (s.runtime.history_present) out.push(['warn', 'warn', 'Some slots are already marked finished from an earlier run']);
  return out;
}

export function checksHtml(list) {
  return `<ul class="checks">${list.map(([c, i, tx]) => `<li><span class="${c}">${ic(i)}</span>${esc(tx)}</li>`).join('')}</ul>`;
}

// --- commands ---------------------------------------------------------------------

export function errText(e) {
  if (e && e.code && e.message) return e.message;
  return 'Could not reach the timer. Nothing was changed.';
}

// warningsDialog lists warnings that need an explicit yes (Cancel is focused).
export function warningsDialog(ws, { action = 'Confirm' } = {}) {
  const act = ws.find((w) => w.code === 'active_slot_changes');
  const cur = A.snap && A.snap.runtime.current;
  const title = act ? 'This changes what is on now' : ws.some((w) => w.code === 'skips_slots') ? 'Next skips slots' : 'Please confirm';
  // The server's message names both sides ("… A stops and B starts.").
  let to = null;
  if (act) {
    const m1 = /stops and (.+) starts\.$/.exec(act.message);
    const m2 = /^This starts (.+) right now\.$/.exec(act.message);
    to = m1 ? m1[1] : m2 ? m2[1] : /^This ends .+ right now/.test(act.message) ? 'Nothing: idle until the next slot' : null;
  }
  const body = `${act && to ? `<div class="swap"><div><small>On now</small><b>${cur ? esc(full(cur)) : 'Nothing (idle)'}</b></div><span aria-hidden="true">→</span><div><small>The moment you apply</small><b>${esc(to.replace(/"/g, ''))}</b></div></div>` : ''}
    <ul class="issues">${ws.map((w) => `<li class="w">${ic('warn')}<span>${esc(w.message)}</span></li>`).join('')}</ul>
    ${act ? '<p>The C17 countdown and the projector switch immediately. Undo can reverse the schedule edit, but not the switch that already happened.</p>' : ''}`;
  return ask({ title, body, yes: act ? 'Apply and switch now' : action, danger: true });
}

// liveCmd runs one explicit live control. A key keeps double presses out.
export async function liveCmd(key, name, body = {}, acks = []) {
  if (paused()) { toast(PAUSED_MSG, { kind: 'bad' }); say(PAUSED_MSG); return null; }
  if (A.busy.has(key)) return null;
  A.busy.add(key);
  render();
  try {
    const r = await client.cmd(name, { ...body, request_id: client.requestId(), ...(acks.length ? { acknowledge: acks } : {}) });
    if (r && r.message) { toast(r.message, { kind: 'ok' }); say(r.message); }
    return r;
  } catch (e) {
    if (e.code === 'ack_required' && e.details && e.details.warnings) {
      A.busy.delete(key);
      const ok = await warningsDialog(e.details.warnings);
      if (ok) return await liveCmd(key, name, body, [...acks, ...e.details.warnings.map((w) => w.code)]);
      return null;
    }
    toast(errText(e), { kind: 'bad', ms: 9000 });
    say(errText(e));
    return null;
  } finally {
    A.busy.delete(key);
    render();
  }
}

export function doHold() { return liveCmd('hold', 'set_hold', { held: true }); }
export function doRelease() { return liveCmd('hold', 'set_hold', { held: false }); }
export function doNext() {
  const cur = A.snap && A.snap.runtime.current;
  return liveCmd('next', 'advance', { expected_current_slot_id: cur ? cur.slot_id : '' });
}
export function doMute() { return liveCmd('mute', 'set_muted', { muted: !(A.snap && A.snap.runtime.muted) }); }

// Undo applies at once from its button (the label is the confirmation).
export async function doUndo(acks = []) {
  A.undoAsk = false;
  removeToast('undoask');
  const u = A.snap && A.snap.undo;
  if (!u) { toast('Nothing to undo.'); return; }
  if (paused()) { toast(PAUSED_MSG, { kind: 'bad' }); return; }
  if (A.busy.has('undo')) return;
  A.busy.add('undo');
  render();
  try {
    const r = await client.cmd('undo_change', { expected_revision: A.snap.revision, request_id: client.requestId(), ...(acks.length ? { acknowledge: acks } : {}) });
    markMine(r);
    toast(`Undone: ${u.summary}. Now rev ${r.revision}.`, { kind: 'ok' });
    say('Undone');
  } catch (e) {
    A.busy.delete('undo');
    if (e.code === 'ack_required' && e.details && e.details.warnings) {
      if (await warningsDialog(e.details.warnings, { action: 'Undo' })) return await doUndo([...acks, ...e.details.warnings.map((w) => w.code)]);
    } else if (e.code === 'stale_preview') {
      const lc = e.details && e.details.last_change;
      toast(`The schedule just changed${lc ? ' (' + actorText(lc) + ': ' + lc.summary + ')' : ''}. Check what Undo will reverse now, then press it again.`, { kind: 'bad', ms: 10000 });
    } else if (e.code === 'invalid_range') {
      const c = e.details && e.details.conflicts && e.details.conflicts[0];
      toast(`Can't undo: ${c ? c.message : e.message}`, { kind: 'bad', ms: 10000 });
    } else toast(errText(e), { kind: 'bad', ms: 9000 });
  } finally {
    A.busy.delete('undo');
    render();
  }
}

// Ctrl/⌘+Z asks first; Enter or Ctrl/⌘+Z again confirms, Esc keeps the edit.
export function askUndo() {
  const u = undoInfo();
  if (u.disabled) { toast('Nothing to undo.'); return; }
  if (A.undoAsk) { doUndo(); return; }
  A.undoAsk = true;
  toast(`Undo: ${u.sub}? Press Enter or Ctrl/⌘+Z again to undo, Esc to keep it.`, {
    kind: 'ask', id: 'undoask', ms: 10000,
    actions: [{ label: 'Undo', run: () => doUndo() }, { label: 'Keep', run: () => { A.undoAsk = false; } }],
    onExpire: () => { A.undoAsk = false; },
  });
}
export function keepUndo() { A.undoAsk = false; removeToast('undoask'); say('Kept'); }

export function armDialog(V) {
  const s = A.snap;
  if (!s || !s.agenda) { toast('Import an agenda before arming the show.', { kind: 'bad' }); return; }
  const list = preflight(V);
  openDialog(`<h2 class="dh" id="dlgTitle">${ic('shield')}Arm the show?</h2><div class="db">
    <p>Once armed the schedule runs by itself: slots hand off at each boundary, the C17 shows the presenter countdown and the projector shows Now and Up next.</p>
    ${checksHtml(list)}
    ${s.runtime.history_present ? `<div class="warnbox">${ic('warn')}<span>Slots already marked finished stay finished. To run the whole agenda again, reset the show history first.</span></div>` : ''}</div>
    <div class="df"><button type="button" class="btn" data-dlg="no">Not yet</button>
    ${s.runtime.history_present ? '<button type="button" class="btn" data-dlg="reset">Reset history, then arm</button>' : ''}
    <button type="button" class="btn primary" data-dlg="yes">${ic('shield')}Arm show</button></div>`,
  {
    yes: () => arm(),
    reset: async () => {
      const r = await liveCmd('reset', 'reset_runtime', {});
      if (r) arm();
    },
  });
}

async function arm(acks = []) {
  if (paused()) { toast(PAUSED_MSG, { kind: 'bad' }); return; }
  try {
    const r = await client.cmd('set_armed', { armed: true, client_time: new Date().toISOString(), request_id: client.requestId(), ...(acks.length ? { acknowledge: acks } : {}) });
    toast(r.message || 'Show armed.', { kind: 'ok' });
    say('Show armed. The C17 and projector now follow the schedule.');
  } catch (e) {
    if (e.code === 'ack_required' && e.details && e.details.warnings) {
      const ok = await ask({
        title: 'Arm anyway?', icon: 'warn', danger: true, yes: 'Arm anyway', no: 'Not yet',
        body: `<ul class="issues">${e.details.warnings.map((w) => `<li class="w">${ic('warn')}<span>${esc(w.message)}</span></li>`).join('')}</ul>`,
      });
      if (ok) arm([...acks, ...e.details.warnings.map((w) => w.code)]);
      return;
    }
    toast(errText(e), { kind: 'bad', ms: 9000 });
  }
}

export async function disarmDialog() {
  const ok = await ask({
    title: 'Disarm the show?', icon: 'power', danger: true, yes: 'Disarm', no: 'Keep it live', yesIcon: 'power',
    body: '<p>The C17 stops showing the countdown and the signal light goes off. The projector shows the agenda without Now. Edits and history are kept, and you can arm again.</p>',
  });
  if (ok) liveCmd('arm', 'set_armed', { armed: false });
}

export async function resetHistoryDialog() {
  const ok = await ask({
    title: 'Reset show history?', icon: 'sync', yes: 'Reset history', danger: true,
    body: '<p>Every slot becomes pending again (finished, skipped and missed marks are cleared). Use it after a rehearsal. The schedule itself is not changed.</p>',
  });
  if (ok) liveCmd('reset', 'reset_runtime', {});
}

// --- activity log (observed changes; the moderator role has no history endpoint) ---

// Remember commits made from this page so other people's changes get a toast.
export function markMine(r) {
  if (!r) return;
  if (r.change_id) A.mine.add(r.change_id);
  if (r.revision) A.mine.add('rev' + r.revision);
}

export function logEvent(e) {
  A.log.unshift({ at: e.at || nowISO(), ...e });
  if (A.log.length > 80) A.log.length = 80;
}

const seenNotices = new Set();

// observe compares consecutive snapshots and records what changed.
export function observe(prev, s) {
  if (!s) return;
  const rt = s.runtime;
  if (!prev) {
    if (s.last_change) logEvent({ kind: 'edit', at: s.last_change.at, rev: s.last_change.revision, text: s.last_change.summary, via: s.last_change.origin, who: actorText(s.last_change) });
    for (const n of s.notices || []) seenNotices.add(n.at + n.code);
    for (const n of s.notices || []) logEvent({ kind: 'notice', at: n.at, text: n.message, sev: n.severity, via: 'system' });
    return;
  }
  const lc = s.last_change;
  if (lc && (!prev.last_change || prev.last_change.id !== lc.id)) {
    logEvent({ kind: 'edit', at: lc.at, rev: lc.revision, text: lc.summary, via: lc.origin, who: actorText(lc) });
    // Everyone sees committed changes; this page's own commits already have a toast.
    setTimeout(() => {
      if (A.mine.has(lc.id) || A.mine.has('rev' + lc.revision)) return;
      const via = lc.origin === 'voice' ? ' by voice' : lc.origin === 'mcp' ? ' by an agent' : '';
      toast(`Schedule changed${via} (${actorText(lc)}): ${lc.summary} · rev ${lc.revision}`, { actions: [{ label: 'Undo', run: () => doUndo() }] });
    }, 700);
  } else if (s.revision !== prev.revision && !lc) {
    logEvent({ kind: 'edit', rev: s.revision, text: 'Agenda replaced', via: 'system' });
    setTimeout(() => { if (!A.mine.has('rev' + s.revision)) toast(`The agenda was replaced (rev ${s.revision}).`); }, 700);
  }
  if (s.agenda && prev.agenda && s.agenda.id !== prev.agenda.id) logEvent({ kind: 'run', text: `Agenda loaded: ${s.agenda.label} (${plural(s.agenda.slots.length, 'slot')})`, via: 'system' });
  const pr = prev.runtime;
  if (rt.armed !== pr.armed) logEvent({ kind: 'run', text: rt.armed ? 'Show armed' : `Show disarmed${rt.disarm_reason && rt.disarm_reason !== 'manual' ? ' (' + rt.disarm_reason + ')' : ''}`, via: 'ui' });
  const pc = pr.current ? pr.current.slot_id : '';
  const nc = rt.current ? rt.current.slot_id : '';
  if (rt.armed && pr.armed && pc !== nc) {
    if (rt.current) logEvent({ kind: 'run', text: `${displayName(rt.current)} on${rt.current.manual ? ' (Next)' : ' (automatic handoff)'}`, via: rt.current.manual ? 'ui' : 'system' });
    else if (rt.state === 'end_of_day') logEvent({ kind: 'run', text: 'End of day · C17 cleared', via: 'system' });
    else if (rt.next) logEvent({ kind: 'run', text: `Idle · next at ${t(rt.next.start)}`, via: 'system' });
  }
  const ph = pr.hold ? pr.hold.slot_id + '|' : null;
  const nh = rt.hold ? rt.hold.slot_id + '|' : null;
  if (ph !== nh) {
    if (rt.hold) { const sl = slotById(rt.hold.slot_id); logEvent({ kind: 'run', text: `Hold on${sl ? ' · ' + displayName(sl) : ' (idle)'}${rt.hold.auto ? ' (automatic: overdue Next)' : ''}`, via: 'ui' }); }
    else logEvent({ kind: 'run', text: 'Hold released', via: 'ui' });
  }
  if (rt.muted !== pr.muted) logEvent({ kind: 'run', text: rt.muted ? 'Cue audio muted' : 'Cue audio on', via: 'ui' });
  for (const n of s.notices || []) {
    const k = n.at + n.code;
    if (seenNotices.has(k)) continue;
    seenNotices.add(k);
    logEvent({ kind: 'notice', at: n.at, text: n.message, sev: n.severity, via: 'system' });
    if (n.severity !== 'info') toast(n.message, { kind: 'bad', ms: 10000 });
  }
}

export function viaHtml(via) {
  if (via === 'voice') return `<span class="via">${ic('mic')}Voice</span>`;
  if (via === 'mcp') return `<span class="via">${ic('bot')}Agent</span>`;
  if (via === 'system') return 'automatic';
  return '';
}

export function logHtml() {
  if (!A.log.length) return '<p class="empty">Nothing yet. Edits, handoffs and notices appear here as they happen.</p>';
  return `<ul class="log">${A.log.slice(0, 50).map((e) => {
    const cls = e.sev === 'error' ? ' errl' : e.sev === 'warning' ? ' warnl' : '';
    return e.kind === 'edit'
      ? `<li><span class="r">rev ${esc(e.rev)}</span><span>${esc(e.text)}</span><span class="m">${[esc(e.who || ''), viaHtml(e.via), t(e.at)].filter(Boolean).join(' · ')}</span></li>`
      : `<li><span class="r">${t(e.at)}</span><span class="${cls.trim()}">${esc(e.text)}</span><span class="m">${viaHtml(e.via) || 'moderator'}</span></li>`;
  }).join('')}</ul>`;
}

// Agenda line for headers: "Sat 5 Dec 2026 · America/Chicago (UTC−06:00)".
export function agendaLine() {
  const s = A.snap;
  if (!s || !s.agenda) return '';
  const first = s.agenda.slots[0];
  const d = s.agenda.date ? dayLong(s.agenda.date) : first ? dateLong(first.start, tz()) : '';
  return `${d} · ${s.agenda.time_zone} (${tzOffset(s.agenda.time_zone, first ? first.start : undefined)})`;
}

export { TYPE_WORD };
