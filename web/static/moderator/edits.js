// Edit engine shared by the desktop timeline and the phone: selection keys,
// local projection (instant feedback while dragging or nudging), server
// previews (preview_change), apply with acknowledgements, and stale handling.
// Nothing is ever applied without a valid server preview token.

import { A, client, render, paused, slots, slotById, label, actorText, t, errText, warningsDialog, PAUSED_MSG, logEvent, nowISO, doUndo, markMine } from './app.js';
import { ms, hhmm, plural, signed } from '../shared/format.js';
import { toast, say } from '../shared/ui.js';

// --- endpoint keys --------------------------------------------------------------

export const EP = (id, edge) => id + '|' + edge;
export const epId = (k) => k.slice(0, k.lastIndexOf('|'));
export const epEdge = (k) => k.slice(k.lastIndexOf('|') + 1);

export function newCtx(name) {
  return { name, sel: new Set(), pv: null, stale: null, seq: 0, timer: 0 };
}

// Selection grouped per slot in time order: [{ s, a: start?, b: end? }].
export function groups(set) {
  const out = [];
  for (const s of slots()) {
    const a = set.has(EP(s.id, 'start'));
    const b = set.has(EP(s.id, 'end'));
    if (a || b) out.push({ s, a, b });
  }
  return out;
}

export const partWord = (a, b) => (a && b ? 'whole slot' : a ? 'start only' : 'end only');

// Endpoints in visible (time) order; an end at T sorts before a start at T.
export function visibleEps() {
  const list = [];
  for (const s of slots()) { list.push({ k: EP(s.id, 'start'), at: ms(s.start), e: 1 }, { k: EP(s.id, 'end'), at: ms(s.end), e: 0 }); }
  list.sort((x, y) => x.at - y.at || x.e - y.e);
  return list.map((x) => x.k);
}

// Removes endpoints of slots that no longer exist or have finished.
export function prune(set) {
  for (const k of [...set]) {
    const s = slotById(epId(k));
    if (!s || s.locked) set.delete(k);
  }
}

// What "Shift following" adds (mirrors agenda.ExpandFollowing): every endpoint
// later than the latest selected one, plus starts at exactly that instant.
export function followingEps(sel) {
  let latest = -Infinity;
  for (const k of sel) {
    const s = slotById(epId(k));
    if (s) latest = Math.max(latest, ms(epEdge(k) === 'start' ? s.start : s.end));
  }
  if (latest === -Infinity) return [];
  const out = [];
  for (const s of slots()) {
    for (const edge of ['start', 'end']) {
      const k = EP(s.id, edge);
      if (sel.has(k)) continue;
      const at = ms(edge === 'start' ? s.start : s.end);
      if (at > latest || (at === latest && edge === 'start')) out.push({ k, at, e: edge === 'end' ? 0 : 1 });
    }
  }
  out.sort((x, y) => x.at - y.at || x.e - y.e);
  return out.map((x) => x.k);
}

// --- requests -------------------------------------------------------------------

export function shiftRequest(eps, deltaMin, following) {
  const set = new Set(eps);
  const whole = [];
  const endpoints = [];
  for (const g of groups(set)) {
    if (g.a && g.b) whole.push(g.s.id);
    else endpoints.push({ slot: g.s.id, edge: g.a ? 'start' : 'end' });
  }
  const req = { kind: 'shift', delta_seconds: Math.round(deltaMin * 60) };
  if (whole.length) req.slots = whole;
  if (endpoints.length) req.endpoints = endpoints;
  if (following) req.include_following = true;
  return req;
}

export function requestFor(it) {
  if (it.kind === 'shift') return shiftRequest(it.eps, it.delta, it.following);
  if (it.kind === 'times') return { kind: 'set_times', slot: it.slot, start: it.start, end: it.end };
  throw new Error('unknown intent ' + it.kind);
}

export function intentLabel(it) {
  if (it.kind === 'shift') return `Shift ${signed(it.delta)} min (${plural(it.eps.length + (it.followingCount || 0), 'endpoint')})`;
  if (it.kind === 'times') { const s = slotById(it.slot); return `Set ${s ? label(s) : 'slot'} to ${it.start}–${it.end}`; }
  return '';
}

// --- local projection (instant feedback; the server preview is authoritative) ---

export function project(eps, deltaMin) {
  const keys = new Set(eps);
  const d = Math.round(deltaMin) * 60000;
  const list = slots().map((s) => ({ s, st: ms(s.start), en: ms(s.end) }));
  for (const x of list) {
    if (keys.has(EP(x.s.id, 'start'))) x.st += d;
    if (keys.has(EP(x.s.id, 'end'))) x.en += d;
  }
  const changed = new Map();
  for (const x of list) if (x.st !== ms(x.s.start) || x.en !== ms(x.s.end)) changed.set(x.s.id, { st: x.st, en: x.en });
  const conflicts = [];
  const bad = new Set();
  const span = (a, b) => `${hhmm(new Date(a).toISOString(), tzOf())}–${hhmm(new Date(b).toISOString(), tzOf())}`;
  for (const x of list) {
    if (!changed.has(x.s.id)) continue;
    if (x.s.locked) { conflicts.push({ slot_ids: [x.s.id], message: `${label(x.s)} has already finished; completed slots are protected during a live show.` }); bad.add(x.s.id); }
    if (x.en <= x.st) { conflicts.push({ slot_ids: [x.s.id], message: `${label(x.s)} would run ${span(x.st, x.en)}; its end must be after its start.` }); bad.add(x.s.id); }
  }
  const ok = list.filter((x) => x.en > x.st).sort((a, b) => a.st - b.st);
  for (let i = 0; i < ok.length; i++) {
    for (let j = i + 1; j < ok.length && ok[j].st < ok[i].en; j++) {
      const a = ok[i], b = ok[j];
      if (!changed.has(a.s.id) && !changed.has(b.s.id)) continue;
      conflicts.push({ slot_ids: [a.s.id, b.s.id], message: `${label(a.s)} (${span(a.st, a.en)}) would overlap ${label(b.s)} (${span(b.st, b.en)}).` });
      bad.add(a.s.id); bad.add(b.s.id);
    }
  }
  return { changed, conflicts, bad, ok: conflicts.length === 0 };
}

function tzOf() { return (A.snap && A.snap.agenda && A.snap.agenda.time_zone) || 'UTC'; }

// View of a preview for rendering: changed slots with before/after instants,
// conflicting ids, conflict texts, shortened warnings, server warnings.
export function pvView(pv) {
  const out = { rows: [], bad: new Set(), conflicts: [], warnings: [], shortened: [], following: new Set(), valid: false, pending: !!(pv && pv.pending), checking: false };
  if (!pv) return out;
  const res = pv.res;
  if (res) {
    out.valid = !!res.valid;
    for (const sc of res.slot_changes || []) {
      if (!sc.after_start || !sc.before_start) continue;
      out.rows.push({ id: sc.slot_id, s: slotById(sc.slot_id), b0: ms(sc.before_start), b1: ms(sc.before_end), a0: ms(sc.after_start), a1: ms(sc.after_end), dd: sc.duration_delta_seconds });
    }
    for (const c of res.conflicts || []) { out.conflicts.push(c); for (const id of c.slot_ids || []) out.bad.add(id); }
    out.warnings = res.warnings || [];
    for (const ep of (res.operation && res.operation.added_by_following) || []) out.following.add(EP(ep.slot_id, ep.edge));
  } else if (pv.local) {
    out.checking = true;
    for (const [id, v] of pv.local.changed) {
      const s = slotById(id);
      out.rows.push({ id, s, b0: ms(s.start), b1: ms(s.end), a0: v.st, a1: v.en, dd: Math.round(((v.en - v.st) - (ms(s.end) - ms(s.start))) / 1000) });
    }
    out.conflicts = pv.local.conflicts;
    out.bad = pv.local.bad;
    if (pv.intent.following && pv.intent.followingEps) for (const k of pv.intent.followingEps) out.following.add(k);
  }
  for (const r of out.rows) {
    if (r.dd < 0 && r.a1 > r.a0) {
      const d0 = Math.round((r.b1 - r.b0) / 60000), d1 = Math.round((r.a1 - r.a0) / 60000);
      out.shortened.push({ id: r.id, text: `${label(r.s)} shortened by ${d0 - d1} min (${d0} → ${d1} min).` });
    }
  }
  out.rows.sort((x, y) => x.a0 - y.a0);
  return out;
}

export const needsAck = (pv) => !!(pv && pv.res && (pv.res.warnings || []).some((w) => w.requires_ack));
export const canApply = (pv) => !!(pv && pv.res && pv.res.valid && !pv.pending && !pv.applying && !paused());

// --- server preview -------------------------------------------------------------

// requestPreview replaces ctx.pv with a new preview of intent. Shifts show a
// local projection at once; the server answer replaces it (debounced).
export function requestPreview(ctx, intent, { src = 'typed', immediate = false, onReady } = {}) {
  const seq = ++ctx.seq;
  ctx.stale = null;
  if (intent.kind === 'shift' && intent.following) {
    intent.followingEps = followingEps(new Set(intent.eps));
    intent.followingCount = intent.followingEps.length;
  }
  const local = intent.kind === 'shift' ? project([...intent.eps, ...(intent.followingEps || [])], intent.delta) : null;
  ctx.pv = { intent, src, seq, pending: true, res: null, err: '', local, label: intentLabel(intent), baseRev: A.snap ? A.snap.revision : 0 };
  render();
  clearTimeout(ctx.timer);
  const run = async () => {
    let res;
    try {
      res = await client.cmd('preview_change', requestFor(intent));
    } catch (e) {
      if (!ctx.pv || ctx.pv.seq !== seq) return;
      ctx.pv.pending = false;
      ctx.pv.err = errText(e);
      if (e.code === 'not_found' || e.code === 'ambiguous_target') ctx.pv.err = `${e.message} The schedule may have changed; select again.`;
      say('Preview failed: ' + ctx.pv.err);
      render();
      return;
    }
    if (!ctx.pv || ctx.pv.seq !== seq) return;
    ctx.pv.res = res;
    ctx.pv.pending = false;
    if (A.snap && res.expected_revision < A.snap.revision) { discardStale(ctx, A.snap.last_change); return; }
    say(res.valid ? `Preview ${ctx.pv.label}: valid${needsAck(ctx.pv) ? ', changes what is on now' : ''}` : `Preview ${ctx.pv.label}: ${plural((res.conflicts || []).length, 'conflict')}, cannot apply`);
    render();
    if (onReady) onReady(ctx.pv);
  };
  if (immediate) run();
  else ctx.timer = setTimeout(run, 140);
}

export function cancelPreview(ctx, quiet) {
  clearTimeout(ctx.timer);
  ctx.seq++;
  const had = !!ctx.pv;
  ctx.pv = null;
  if (had && !quiet) say('Preview cancelled');
  render();
}

// --- apply -----------------------------------------------------------------------

// applyPreview commits ctx.pv by token. Warnings that need a yes open a dialog
// first (unless acks were already given by the caller, e.g. the phone sheet).
export async function applyPreview(ctx, { acks = [], confirmed = false } = {}) {
  const pv = ctx.pv;
  if (!pv || pv.pending || pv.applying) return false;
  if (!pv.res || !pv.res.valid) {
    const c = pv.res && pv.res.conflicts && pv.res.conflicts[0];
    toast('Nothing applied. ' + (c ? c.message : pv.err || 'The preview is not valid.'), { kind: 'bad', ms: 9000 });
    return false;
  }
  if (paused()) { toast(PAUSED_MSG, { kind: 'bad' }); say(PAUSED_MSG); return false; }
  const need = (pv.res.warnings || []).filter((w) => w.requires_ack && !acks.includes(w.code));
  if (need.length) {
    if (!confirmed) {
      const ok = await warningsDialog(need);
      if (!ok) { say('Not applied'); return false; }
      if (ctx.pv !== pv) return false;
    }
    acks = [...acks, ...need.map((w) => w.code)];
  }
  pv.applying = true;
  pv.requestId = pv.requestId || client.requestId();
  render();
  try {
    const r = await client.cmd('apply_change', {
      preview_token: pv.res.preview_token, expected_revision: pv.res.expected_revision,
      request_id: pv.requestId, ...(acks.length ? { acknowledge: acks } : {}),
    });
    markMine(r);
    if (ctx.pv === pv) ctx.pv = null;
    toast(`Applied: ${r.summary} · rev ${r.revision}`, { kind: 'ok', actions: [{ label: 'Undo', run: () => doUndo() }] });
    say('Applied to the live schedule');
    if (ctx.onApplied) ctx.onApplied(r);
    return true;
  } catch (e) {
    pv.applying = false;
    if (e.code === 'stale_preview') {
      discardStale(ctx, e.details && e.details.last_change);
    } else if (e.code === 'ack_required' && e.details && e.details.warnings) {
      const ok = await warningsDialog(e.details.warnings);
      if (ok && ctx.pv === pv) return applyPreview(ctx, { acks: [...acks, ...e.details.warnings.map((w) => w.code)], confirmed: true });
    } else if (e.code === 'invalid_range') {
      const cs = (e.details && e.details.conflicts) || [{ message: e.message }];
      pv.res = { ...pv.res, valid: false, preview_token: '', conflicts: cs };
      toast('Nothing applied. ' + cs[0].message, { kind: 'bad', ms: 10000 });
      say('Nothing applied. ' + cs[0].message);
    } else if (e.code === 'expired_preview') {
      toast('That preview expired (previews last 2 minutes). It was refreshed: check it and apply again.', { kind: 'bad', ms: 9000 });
      requestPreview(ctx, pv.intent, { src: pv.src, immediate: true });
    } else {
      toast(errText(e), { kind: 'bad', ms: 9000 });
      say(errText(e));
    }
    return false;
  } finally {
    render();
  }
}

// --- stale previews ------------------------------------------------------------------

export function discardStale(ctx, lastChange) {
  const intent = ctx.pv ? ctx.pv.intent : null;
  clearTimeout(ctx.timer);
  ctx.seq++;
  ctx.pv = null;
  const by = lastChange ? actorText(lastChange) : 'another moderator';
  ctx.stale = { by, at: lastChange ? t(lastChange.at) : t(nowISO()), what: lastChange ? lastChange.summary : '', intent };
  say(`Schedule changed by ${by}. Your preview was discarded.`);
  logEvent({ kind: 'run', text: `Your preview was discarded: the schedule changed (${by})`, via: 'ui' });
  render();
}

// A new revision discards any preview built on an older one (never re-applied silently).
export function onRevision(ctx, snap) {
  const pv = ctx.pv;
  if (!pv || pv.applying) return false;
  const built = pv.res ? pv.res.expected_revision : pv.baseRev;
  if (built !== snap.revision) { discardStale(ctx, snap.last_change); return true; }
  return false;
}

// Re-preview rebuilds the same intent against the current schedule; the
// moderator must apply again.
export function rePreview(ctx) {
  const st = ctx.stale;
  ctx.stale = null;
  if (!st || !st.intent) { render(); return; }
  const it = { ...st.intent };
  if (it.kind === 'shift') {
    const keep = it.eps.filter((k) => { const s = slotById(epId(k)); return s && !s.locked; });
    if (!keep.length) { toast('Those slots are gone or have finished; there is nothing to preview.'); render(); return; }
    ctx.sel = new Set(keep);
    it.eps = keep;
  } else if (it.kind === 'times' && !slotById(it.slot)) {
    toast('That slot no longer exists.'); render(); return;
  }
  requestPreview(ctx, it, { src: 'repreview', immediate: true });
  say('New preview against the updated schedule. Check it, then apply.');
}
