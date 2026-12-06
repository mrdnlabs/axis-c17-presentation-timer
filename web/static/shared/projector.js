// Room view (projector) model and markup, shared by the fullscreen room page and
// the moderator's thumbnail. Read-only: Now, Up next, later items with revised
// times ("10:20 · was 10:15"). Never controls, notes or the presenter countdown
// (a countdown appears only when the admin enables room.show_countdown).

import { esc, hhmm, ms, sameInstant, dayLong, dateLong, dateISO, countdown } from './format.js';
import { ic } from './ui.js';

const DEFAULT_ROOM = { show_countdown: false, show_presenters: true, upcoming_count: 6 };

export function roomModel(snap, nowMs, room) {
  const r = { ...DEFAULT_ROOM, ...(room || {}) };
  const count = Math.max(1, Math.min(20, r.upcoming_count || 6));
  if (!snap || !snap.agenda) return { state: 'empty', label: '', clock: '', list: [] };
  const ag = snap.agenda;
  const tz = ag.time_zone;
  const rt = snap.runtime || {};
  const slots = ag.slots.slice().sort((a, b) => ms(a.start) - ms(b.start));
  const byId = (id) => slots.find((s) => s.id === id) || null;
  const who = (s) => (r.show_presenters && s.presenter ? s.presenter : '');
  const was = (s) => (s.baseline_start && !sameInstant(s.baseline_start, s.start) ? hhmm(s.baseline_start, tz) : '');
  const item = (s) => (s ? { id: s.id, t: hhmm(s.start, tz), was: was(s), title: s.title, who: who(s), type: s.type } : null);
  const base = {
    tz, label: ag.label, clock: hhmm(new Date(nowMs).toISOString(), tz),
    date: ag.date ? dayLong(ag.date) : (slots[0] ? dateLong(slots[0].start, tz) : ''),
    rehearsal: !!(snap.clock && snap.clock.rehearsal_offset_seconds),
  };
  if (!rt.armed) {
    return { ...base, state: 'agenda', list: slots.filter((s) => ms(s.end) > nowMs).slice(0, count).map(item) };
  }
  const pending = slots.filter((s) => s.status === 'pending');
  const cur = rt.current ? byId(rt.current.slot_id) : null;
  if (cur) {
    const nx = rt.next ? byId(rt.next.slot_id) : null;
    const startShown = rt.current.manual && ms(rt.current.activated_at) < ms(cur.start) ? rt.current.activated_at : cur.start;
    const edited = cur.edited && cur.baseline_start && cur.baseline_end;
    const now = {
      title: cur.title, who: who(cur), type: cur.type,
      range: `${hhmm(startShown, tz)} – ${hhmm(cur.end, tz)}`,
      was: edited ? `was ${hhmm(cur.baseline_start, tz)} – ${hhmm(cur.baseline_end, tz)}` : '',
      end: hhmm(cur.end, tz), deadline: rt.current.deadline,
      countdown: !!(r.show_countdown && rt.current.countdown),
    };
    const rest = pending.filter((s) => !nx || s.id !== nx.id).slice(0, count);
    return { ...base, state: cur.type === 'break' ? 'break' : 'live', now, next: item(nx), list: rest.map(item) };
  }
  const nx = rt.next ? byId(rt.next.slot_id) : null;
  if (!nx || rt.state === 'end_of_day') return { ...base, state: 'end', list: [] };
  const after = pending.find((s) => s.id !== nx.id) || null;
  const rest = pending.filter((s) => s.id !== nx.id && (!after || s.id !== after.id)).slice(0, count);
  const next = item(nx);
  // An agenda that starts on another day says which day.
  if (dateISO(nx.start, tz) !== dateISO(new Date(nowMs).toISOString(), tz)) next.day = dateLong(nx.start, tz);
  return { ...base, state: rt.state === 'before_start' ? 'pre' : 'gap', next, after: item(after), list: rest.map(item) };
}

// roomHtml renders a model. staleAt ("HH:MM") marks a disconnected view.
export function roomHtml(md, staleAt) {
  const lab = (t) => (staleAt ? `${t} · as of ${staleAt}` : t);
  const wasSpan = (x) => (x.was ? ` <span class="was">· was ${esc(x.was)}</span>` : '');
  const row = (x) => `<div class="p-item"><span class="tm">${esc(x.t)}${x.was ? ` <span>· was ${esc(x.was)}</span>` : ''}</span><span class="what">${esc(x.title)}${x.who ? ` <span>· ${esc(x.who)}</span>` : ''}</span></div>`;
  const side = (l, x) => (x ? `<div class="p-next"><div class="p-label">${esc(lab(l))}</div><div class="p-mid">${esc(x.title)}</div>${x.who ? `<div class="p-who">${esc(x.who)}</div>` : ''}<div class="p-range">${esc(x.t)}${wasSpan(x)}</div></div>` : '<div></div>');
  let main;
  switch (md.state) {
    case 'live':
      main = `<div class="p-now"><div class="p-label">${esc(lab('Now'))}</div><div class="p-big">${esc(md.now.title)}</div>${md.now.who ? `<div class="p-who">${esc(md.now.who)}</div>` : ''}<div class="p-range">${esc(md.now.range)}${md.now.was ? ` <span class="was">· ${esc(md.now.was)}</span>` : ''}${md.now.countdown && !staleAt ? ' <span class="p-cd" data-bind="room-cd"></span>' : ''}</div></div>${side('Up next', md.next)}`;
      break;
    case 'break':
      main = `<div class="p-now"><div class="p-label">${esc(lab('Now'))}</div><div class="p-big">Break · back at ${esc(md.now.end)}</div><div class="p-who">${esc(md.now.title)}</div><div class="p-range">${esc(md.now.range)}${md.now.was ? ` <span class="was">· ${esc(md.now.was)}</span>` : ''}</div></div>${side('Up next', md.next)}`;
      break;
    case 'gap':
    case 'pre':
      main = `<div class="p-now"><div class="p-label">${esc(lab(md.state === 'pre' ? 'Welcome' : 'Coming up'))}</div><div class="p-big">${md.state === 'pre' ? 'Starting at' : 'Next at'} ${esc(md.next.t)}</div>${md.next.day ? `<div class="p-range">${esc(md.next.day)}</div>` : ''}<div class="p-who">${esc(md.next.title)}${md.next.who ? ' · ' + esc(md.next.who) : ''}</div>${md.next.was ? `<div class="p-range"><span class="was">was ${esc(md.next.was)}</span></div>` : ''}</div>${side('After that', md.after)}`;
      break;
    case 'end':
      main = `<div class="p-now"><div class="p-big">That is the end of today's agenda</div><div class="p-who">Thank you for joining</div></div><div></div>`;
      break;
    case 'empty':
      main = `<div class="p-now"><div class="p-label">Room view</div><div class="p-big">No agenda yet</div><div class="p-who">The agenda appears here as soon as the moderator imports it.</div></div><div></div>`;
      break;
    default:
      main = `<div class="p-now"><div class="p-label">Today</div><div class="p-big sm">${esc(md.label)}</div><div class="p-who">${esc(md.date)}</div></div><div></div>`;
  }
  const list = md.list && md.list.length ? `<div class="p-list"><div class="p-label">${md.state === 'agenda' ? 'Agenda' : 'Later today'}</div>${md.list.map(row).join('')}</div>` : '';
  const stale = staleAt ? `<div class="p-stalebar" role="status">${ic('sync')}Reconnecting… last updated ${esc(staleAt)}. Times shown may be out of date.</div>` : '';
  const reh = md.rehearsal ? '<span class="p-reh">Rehearsal clock</span>' : '';
  return `${stale}<div class="p-head"><span class="p-title">${esc(md.label || '')}</span><span class="clock">${reh}<span data-bind="room-clock">${esc(md.clock || '')}</span></span></div><div class="p-body"><div class="p-main">${main}</div>${list}</div>`;
}

// Live text inside a rendered room canvas (wall clock, optional countdown).
export function tickRoom(canvas, md, nowMs) {
  if (!canvas || !md || !md.tz) return;
  const c = canvas.querySelector('[data-bind="room-clock"]');
  const t = hhmm(new Date(nowMs).toISOString(), md.tz);
  if (c && c.textContent !== t) c.textContent = t;
  const cd = canvas.querySelector('[data-bind="room-cd"]');
  if (cd && md.now && md.now.deadline) {
    const left = ms(md.now.deadline) - nowMs;
    const txt = left > 0 ? `· ${countdown(left)} left` : '';
    if (cd.textContent !== txt) cd.textContent = txt;
  }
}

// Drops "later" rows that would run off the bottom of the canvas.
export function trimOverflow(canvas) {
  const box = canvas.getBoundingClientRect();
  const rows = Array.from(canvas.querySelectorAll('.p-item'));
  for (let i = rows.length - 1; i >= 0; i--) {
    if (rows[i].getBoundingClientRect().bottom > box.bottom - 2 && i > 0) rows[i].remove();
    else break;
  }
}
