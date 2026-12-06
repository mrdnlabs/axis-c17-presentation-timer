// Time formatting in the agenda's own time zone (never the browser's).

const fmtCache = new Map();

function formatter(tz, opts) {
  const key = tz + JSON.stringify(opts);
  if (!fmtCache.has(key)) fmtCache.set(key, new Intl.DateTimeFormat('en-GB', { timeZone: tz, hourCycle: 'h23', ...opts }));
  return fmtCache.get(key);
}

export function hhmm(iso, tz) {
  if (!iso) return '';
  return formatter(tz, { hour: '2-digit', minute: '2-digit' }).format(new Date(iso));
}

export function hhmmss(ms, tz) {
  return formatter(tz, { hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(new Date(ms));
}

export function span(a, b, tz) { return `${hhmm(a, tz)}–${hhmm(b, tz)}`; }

// Countdown text: seconds rounded up (00:01 during the final second), H:MM:SS
// at an hour or more. Mirrors internal/presenter.countdownText.
export function countdown(ms) {
  if (ms <= 0) return '00:00';
  const secs = Math.ceil(ms / 1000);
  const h = Math.floor(secs / 3600);
  const m = Math.floor((secs % 3600) / 60);
  const s = secs % 60;
  const p = (n) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${p(m)}:${p(s)}` : `${p(m)}:${p(s)}`;
}

export function overtime(ms) {
  const secs = Math.floor(-ms / 1000);
  return `+${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, '0')}`;
}

export function minutesDelta(seconds) {
  const sign = seconds < 0 ? '−' : '+';
  const m = Math.round(Math.abs(seconds) / 60);
  return `${sign}${m} min`;
}

export function durationMin(a, b) { return Math.round((Date.parse(b) - Date.parse(a)) / 60000); }

export function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

// --- helpers added for the production UI (agenda time zone throughout) ------

// Milliseconds since the epoch for an ISO string (NaN when missing).
export function ms(iso) { return iso ? Date.parse(iso) : NaN; }

// Same instant? (ISO strings may differ in offset notation.)
export function sameInstant(a, b) { return !!a && !!b && ms(a) === ms(b); }

// "Sat 5 Dec 2026" in the agenda zone.
export function dateLong(iso, tz) {
  if (!iso) return '';
  return formatter(tz, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' }).format(new Date(iso)).replace(',', '');
}

// "2026-12-05" in the agenda zone.
export function dateISO(iso, tz) {
  if (!iso) return '';
  const p = Object.fromEntries(formatter(tz, { year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(new Date(iso)).map((x) => [x.type, x.value]));
  return `${p.year}-${p.month}-${p.day}`;
}

// "Sat 5 Dec 2026" for a plain YYYY-MM-DD date (no zone conversion).
export function dayLong(ymd) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd || '');
  if (!m) return ymd || '';
  return new Intl.DateTimeFormat('en-GB', { timeZone: 'UTC', weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' })
    .format(new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]))).replace(',', '');
}

// UTC offset of a zone at an instant: "UTC−06:00".
export function tzOffset(tz, at) {
  try {
    const p = new Intl.DateTimeFormat('en-US', { timeZone: tz, timeZoneName: 'longOffset' }).formatToParts(at ? new Date(at) : new Date())
      .find((x) => x.type === 'timeZoneName');
    if (!p) return '';
    const v = p.value.replace('GMT', 'UTC').replace('-', '−');
    return v === 'UTC' ? 'UTC±00:00' : v;
  } catch { return ''; }
}

// "HH:MM" in UTC (for "08:30 local = 14:30 UTC").
export function hhmmUTC(iso) { return hhmm(iso, 'UTC'); }

// Signed whole number with a real minus sign: +5, −3, ±0.
export function signed(n) { return (n > 0 ? '+' : n < 0 ? '−' : '±') + Math.abs(n); }

// Signed minutes from seconds: "+5 min", "−1 min 30 s".
export function signedDuration(seconds) {
  const sign = seconds < 0 ? '−' : '+';
  const a = Math.abs(Math.round(seconds));
  const m = Math.floor(a / 60), s = a % 60;
  return s ? `${sign}${m} min ${s} s` : `${sign}${m} min`;
}

export function plural(n, word, many) { return `${n} ${n === 1 ? word : (many || word + 's')}`; }

export function listJoin(a) {
  return a.length < 2 ? a.join('') : a.slice(0, -1).join(', ') + ' and ' + a[a.length - 1];
}

// The visual level for a remaining time, mirroring config.CueConfig.LevelFor:
// thresholds sorted descending; the lowest threshold reached wins; <= 0 is "time".
export function levelFor(remainingMs, thresholds) {
  if (remainingMs <= 0) return 'time';
  let level = 'normal';
  const list = (thresholds || []).slice().sort((a, b) => b.seconds - a.seconds);
  for (const t of list) if (remainingMs <= t.seconds * 1000) level = t.level;
  return level;
}

// Name used on buttons and read-backs: the presenter for talks, else the title
// (mirrors engine.displayName).
export function displayName(s) {
  if (!s) return '';
  return s.presenter && s.type !== 'break' ? s.presenter : s.title;
}

export const TYPE_WORD = { talk: 'Talk', break: 'Break', qa: 'Q&A', other: 'Other' };

// Whole minutes between two ISO instants (b - a).
export function minutesBetween(a, b) { return Math.round((ms(b) - ms(a)) / 60000); }

// "12 min", "1 h 05 min".
export function durationText(minutes) {
  const m = Math.round(minutes);
  if (Math.abs(m) < 60) return `${m} min`;
  return `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, '0')} min`;
}

// Parses "HH:MM", "H:MM", "HHMM" or "HH.MM" (24-hour). Returns "HH:MM" or null.
export function parseHHMM(text) {
  const m = String(text || '').trim().match(/^([01]?\d|2[0-3])[:.]?([0-5]\d)$/);
  return m ? `${m[1].padStart(2, '0')}:${m[2]}` : null;
}

// Parses a signed whole-minute delta: "+5", "-2", "−3 min". Returns a number or null (0 is null).
export function parseDelta(text) {
  const t = String(text || '').trim().replace(/[−–]/g, '-').replace(/\s*(minutes|minute|mins|min|m)$/i, '').replace(/\s+/g, '');
  if (!/^[+-]?\d{1,3}$/.test(t)) return null;
  const n = parseInt(t, 10);
  return n === 0 ? null : n;
}
