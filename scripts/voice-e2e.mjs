// End-to-end voice test with the real phone bridge (web/static/moderator/voice.js)
// and the real model, using typed turns instead of a microphone:
//   node scripts/voice-e2e.mjs [base]
// 1. asks for a multi-slot edit, 2. checks the bridge holds it for confirmation,
// 3. confirms like a tap on the phone, 4. verifies the committed schedule.
import { VoiceController } from '../web/static/moderator/voice.js';

const base = (process.argv[2] || 'http://127.0.0.1:8017/local/c17timer').replace(/\/$/, '');
const auth = process.env.C17_AUTH ? { Authorization: 'Basic ' + Buffer.from(process.env.C17_AUTH).toString('base64') } : {};
if (process.env.C17_INSECURE) process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';
const t0 = Date.now();
const log = (...a) => console.log(`[${((Date.now() - t0) / 1000).toFixed(1)}s]`, ...a);

const session = await (await fetch(`${base}/op/api/session`, { headers: auth })).json();
const client = {
  snapshot: null,
  requestId: () => crypto.randomUUID(),
  async refresh() { this.snapshot = await (await fetch(`${base}/op/api/snapshot`, { headers: auth })).json(); },
  async cmd(name, args, opts = {}) {
    const r = await fetch(`${base}/op/api/cmd/${name}`, {
      method: 'POST', body: JSON.stringify(args || {}),
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrf_token, ...(opts.origin === 'voice' ? { 'X-Origin': 'voice' } : {}), ...auth },
    });
    const b = await r.json();
    if (!b.ok) { const e = new Error(b.error.message); e.code = b.error.code; e.details = b.error.details; throw e; }
    await this.refresh();
    return b.result;
  },
};
await client.refresh();
const tanaka = client.snapshot.agenda.slots.find((s) => s.presenter === 'Mark Tanaka');
const lunch = client.snapshot.agenda.slots.find((s) => s.title === 'Lunch');
log('before:', 'Tanaka', tanaka.start.slice(11, 16), '| Lunch', lunch.start.slice(11, 16), '-', lunch.end.slice(11, 16), '| revision', client.snapshot.revision);

let pending = null;
let confirmed = false;
const vc = new VoiceController({
  client,
  onState: (s) => log('state:', s),
  onTranscript: (t) => { if (t.final) log(`${t.role}:`, t.text); },
  onConfirm: (p) => { pending = p; if (p) log('CONFIRM CARD:', p.kind, '|', p.readback); },
  onError: (m) => log('ERROR:', m),
});
const ws = new WebSocket(base.replace(/^http/, 'ws') + '/voice/ws', { headers: auth });
vc.ws = ws;
vc._state = 'connecting';
ws.addEventListener('message', (ev) => vc.onMessage(ev.data));
ws.addEventListener('close', (e) => log('closed', e.code));

const waitFor = async (what, cond, ms = 45000) => {
  const end = Date.now() + ms;
  while (Date.now() < end) { if (cond()) return; await new Promise((r) => setTimeout(r, 100)); }
  throw new Error('timeout waiting for ' + what);
};
try {
  await waitFor('ready', () => vc.state === 'listening');
  vc.sendText('Move Mark Tanaka and the rest of the morning five minutes later, and shorten lunch by five so it still ends on time.');
  await waitFor('confirmation card', () => pending && pending.kind === 'change');
  await client.refresh();
  if (client.snapshot.revision !== 0 && client.snapshot.agenda.slots.find((s) => s.id === tanaka.id).start !== tanaka.start) throw new Error('changed before confirmation!');
  log('nothing applied yet (good); waiting for the read-back to finish, then tapping Confirm');
  await waitFor('assistant asks to confirm', () => vc.state === 'confirm' && vc.sources.size === 0 && !vc.assistantText, 30000).catch(() => {});
  await new Promise((r) => setTimeout(r, 1500));
  vc.confirm();
  confirmed = true;
  await waitFor('commit', () => !pending, 45000);
  await new Promise((r) => setTimeout(r, 3000));
  await client.refresh();
  const t2 = client.snapshot.agenda.slots.find((s) => s.id === tanaka.id);
  const l2 = client.snapshot.agenda.slots.find((s) => s.id === lunch.id);
  log('after:', 'Tanaka', t2.start.slice(11, 16), '| Lunch', l2.start.slice(11, 16), '-', l2.end.slice(11, 16), '| last change:', JSON.stringify(client.snapshot.last_change && { actor: client.snapshot.last_change.actor, origin: client.snapshot.last_change.origin, summary: client.snapshot.last_change.summary }));
  const ok = t2.start !== tanaka.start && l2.end === lunch.end && l2.start !== lunch.start && client.snapshot.last_change.origin === 'voice';
  log(ok ? 'PASS: committed once, after confirmation, marked voice; lunch end unchanged' : 'CHECK RESULT MANUALLY');
  ws.close();
  process.exit(ok ? 0 : 1);
} catch (e) {
  log('FAIL:', e.message, '| confirmed:', confirmed);
  ws.close();
  process.exit(1);
}
