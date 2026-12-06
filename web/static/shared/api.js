// Shared browser client: session, authoritative snapshots over SSE with
// reconnect + resync, server-clock offset, stale detection, polling fallback,
// and commands with CSRF. Relative URLs keep it working under any proxy path.

export class ApiError extends Error {
  constructor(status, err) {
    super((err && err.message) || `HTTP ${status}`);
    this.status = status;
    this.code = (err && err.code) || 'http_' + status;
    this.details = err && err.details;
  }
}

const STALE_MS = 12000;

export class C17Client {
  constructor({ onSnapshot, onOutput, onStatus, origin } = {}) {
    this.onSnapshot = onSnapshot || (() => {});
    this.onOutput = onOutput || (() => {});
    this.onStatus = onStatus || (() => {});
    this.origin = origin || 'ui';
    this.session = null;
    this.snapshot = null;
    this.offset = 0; // serverTime - Date.now()
    this.lastMessage = 0;
    this.status = 'connecting';
    this.failures = 0;
    this.es = null;
    this.pollTimer = null;
  }

  now() { return Date.now() + this.offset; }

  async start() {
    await this.loadSession();
    await this.resync();
    this.openStream();
    setInterval(() => this.checkStale(), 1000);
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') this.resync().catch(() => {});
    });
  }

  async loadSession() {
    const r = await fetch('api/session', { credentials: 'same-origin', cache: 'no-store' });
    if (!r.ok) throw new ApiError(r.status, await safeJSON(r).then((b) => b && b.error));
    this.session = await r.json();
    return this.session;
  }

  async resync() {
    const t0 = Date.now();
    const r = await fetch('api/snapshot', { credentials: 'same-origin', cache: 'no-store' });
    const t1 = Date.now();
    if (!r.ok) throw new ApiError(r.status);
    const snap = await r.json();
    this.offset = Date.parse(snap.server_time) - (t0 + t1) / 2;
    this.accept(snap, true);
  }

  accept(snap, force) {
    this.lastMessage = Date.now();
    if (!force && this.snapshot && snap.seq <= this.snapshot.seq) return; // stale message: ignore
    this.snapshot = snap;
    this.setStatus(this.pollTimer ? 'polling' : 'live');
    this.onSnapshot(snap);
  }

  openStream() {
    if (this.es) this.es.close();
    const es = new EventSource('api/events', { withCredentials: true });
    this.es = es;
    es.addEventListener('open', () => {
      this.failures = 0;
      this.stopPolling();
      this.resync().catch(() => {});
    });
    es.addEventListener('snapshot', (ev) => this.accept(JSON.parse(ev.data), false));
    es.addEventListener('output', (ev) => { this.lastMessage = Date.now(); this.onOutput(JSON.parse(ev.data)); });
    es.addEventListener('heartbeat', (ev) => {
      const hb = JSON.parse(ev.data);
      this.lastMessage = Date.now();
      const sample = Date.parse(hb.server_time) - Date.now();
      this.offset = this.offset * 0.8 + sample * 0.2;
      if (this.snapshot && hb.seq > this.snapshot.seq) this.resync().catch(() => {});
      if (this.status !== 'live' && !this.pollTimer) this.setStatus('live');
    });
    es.addEventListener('error', () => {
      this.failures++;
      this.setStatus('reconnecting');
      if (this.failures >= 3 && !this.pollTimer) this.startPolling();
    });
  }

  startPolling() {
    this.pollTimer = setInterval(() => this.resync().catch(() => this.setStatus('reconnecting')), 2000);
    setTimeout(() => { if (this.pollTimer) this.openStream(); }, 30000);
  }

  stopPolling() {
    if (this.pollTimer) clearInterval(this.pollTimer);
    this.pollTimer = null;
  }

  checkStale() {
    if (this.lastMessage && Date.now() - this.lastMessage > STALE_MS) this.setStatus('stale');
  }

  setStatus(s) {
    if (s === this.status) return;
    this.status = s;
    this.onStatus(s, this.lastMessage);
  }

  requestId() {
    return (crypto.randomUUID && crypto.randomUUID()) || String(Date.now()) + Math.random().toString(16).slice(2);
  }

  async cmd(name, body = {}, { retry = true, origin } = {}) {
    const headers = { 'Content-Type': 'application/json', 'X-CSRF-Token': (this.session && this.session.csrf_token) || '' };
    if ((origin || this.origin) === 'voice') headers['X-Origin'] = 'voice';
    const r = await fetch('api/cmd/' + encodeURIComponent(name), {
      method: 'POST', credentials: 'same-origin', headers, body: JSON.stringify(body),
    });
    const b = await safeJSON(r);
    if (r.status === 403 && retry && b && b.error && b.error.details && b.error.details.csrf) {
      await this.loadSession();
      return this.cmd(name, body, { retry: false, origin });
    }
    if (!r.ok || !b || !b.ok) throw new ApiError(r.status, b && b.error);
    return b.result;
  }

  async post(path, body = {}) {
    const r = await fetch(path, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': (this.session && this.session.csrf_token) || '' },
      body: JSON.stringify(body),
    });
    const b = await safeJSON(r);
    if (!r.ok || !b || !b.ok) throw new ApiError(r.status, b && b.error);
    return b.result;
  }
}

async function safeJSON(r) {
  try { return await r.json(); } catch { return null; }
}

// --- helpers added for the production UI ------------------------------------

// superviseStream keeps a view from staying stale for good. EventSource gives
// up permanently (readyState CLOSED) when the stream answers with an HTTP error
// such as 502/503 from the reverse proxy while the app restarts; this reopens
// it (every 5 s, or every 30 s while the polling fallback is running) so the
// client's own reconnect, resync and polling logic can take over again.
export function superviseStream(client, { everyMs = 5000 } = {}) {
  let last = 0;
  return setInterval(() => {
    const es = client.es;
    if (!es || es.readyState !== 2) return; // 0 connecting, 1 open: EventSource retries itself
    const wait = client.pollTimer ? 30000 : everyMs;
    if (Date.now() - last < wait) return;
    last = Date.now();
    client.openStream();
    if (!client.pollTimer) client.resync().catch(() => {});
  }, 1000);
}

// followClockJumps adopts a large server-clock jump (rehearsal clock set or
// cleared, NTP correction) at once with a full resync, instead of letting the
// heartbeat smoothing drift the countdowns for a minute. Call from onSnapshot.
export function followClockJumps(client, snap, toleranceMs = 2000) {
  if (!snap || !snap.server_time || client._clockResync) return;
  const d = Date.parse(snap.server_time) - client.now();
  if (Math.abs(d) <= toleranceMs) return;
  client._clockResync = true;
  client.resync().catch(() => {}).finally(() => { client._clockResync = false; });
}

// isOnline reports whether the client's data is current enough to act on
// (live stream or the polling fallback, and a message within the stale window).
export function isOnline(client) {
  if (!client || !client.snapshot) return false;
  if (client.status !== 'live' && client.status !== 'polling') return false;
  return Date.now() - client.lastMessage <= STALE_MS;
}

// fetchJSON GETs a same-origin JSON resource relative to the page (e.g. api/audit).
export async function fetchJSON(path) {
  const r = await fetch(path, { credentials: 'same-origin', cache: 'no-store' });
  const b = await safeJSON(r);
  if (!r.ok) throw new ApiError(r.status, b && b.error);
  return b;
}
