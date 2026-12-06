// Voice relay smoke test: acts like the phone (text instead of microphone).
//   node scripts/voice-smoke.mjs [base] ["request text"]
// base defaults to the dev server, e.g. http://127.0.0.1:8017/local/c17timer.
// For a device, pass https://<ip>/local/c17timer and set C17_AUTH=user:pass
// (Basic over HTTPS). Read-only tools and hold/mute run; schedule edits and
// Next are answered with "confirmation required", like the phone bridge does
// until the moderator confirms.
const base = (process.argv[2] || 'http://127.0.0.1:8017/local/c17timer').replace(/\/$/, '');
const prompt = process.argv[3] || "What's live right now, and what's next?";
const auth = process.env.C17_AUTH ? { Authorization: 'Basic ' + Buffer.from(process.env.C17_AUTH).toString('base64') } : {};
if (process.env.C17_INSECURE) process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';

const session = await (await fetch(`${base}/op/api/session`, { headers: auth })).json();
const csrf = session.csrf_token;
const allowed = new Set(['get_runtime', 'list_schedule', 'find_slots', 'preview_change', 'set_hold', 'set_muted']);

async function runTool(name, args) {
  if (!allowed.has(name)) return { status: 'confirmation_required', message: 'The moderator has not confirmed this yet. Read the change back and ask them to confirm.' };
  const r = await fetch(`${base}/op/api/cmd/${name}`, {
    method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'X-Origin': 'voice', ...auth }, body: JSON.stringify(args || {}),
  });
  const b = await r.json();
  return b.ok ? { result: b.result } : { error: b.error };
}

const wsURL = base.replace(/^http/, 'ws') + '/voice/ws';
const ws = new WebSocket(wsURL, { headers: auth });
let audioBytes = 0, said = '', heard = '', turns = 0;
const t0 = Date.now();
const log = (...a) => console.log(`[${((Date.now() - t0) / 1000).toFixed(1)}s]`, ...a);
const done = (code) => { try { ws.close(); } catch {} setTimeout(() => process.exit(code), 200); };
setTimeout(() => { log('timeout'); done(2); }, 60000);

ws.addEventListener('open', () => log('connected to', wsURL));
ws.addEventListener('close', (e) => { log('closed', e.code, e.reason); });
ws.addEventListener('message', async (ev) => {
  const text = typeof ev.data === 'string' ? ev.data : await ev.data.text();
  const m = JSON.parse(text);
  if (m.type === 'ready') {
    log(`ready: model ${m.model}, voice ${m.voice}, ${m.tools.length} tools (gated: ${m.gated_tools.join(', ')})`);
    log('user (typed):', prompt);
    ws.send(JSON.stringify({ clientContent: { turns: [{ role: 'user', parts: [{ text: prompt }] }], turnComplete: true } }));
    return;
  }
  if (m.type === 'error') { log('relay error:', m.message); return done(1); }
  if (m.toolCall) {
    const responses = [];
    for (const fc of m.toolCall.functionCalls || []) {
      log(`tool call: ${fc.name}(${JSON.stringify(fc.args || {})})`);
      const response = await runTool(fc.name, fc.args);
      log(`  -> ${JSON.stringify(response).slice(0, 220)}`);
      responses.push({ id: fc.id, name: fc.name, response });
    }
    ws.send(JSON.stringify({ toolResponse: { functionResponses: responses } }));
    return;
  }
  const sc = m.serverContent;
  if (sc) {
    for (const p of (sc.modelTurn && sc.modelTurn.parts) || []) {
      if (p.inlineData && p.inlineData.data) audioBytes += Buffer.from(p.inlineData.data, 'base64').length;
      if (p.text) log('model text part:', p.text);
    }
    if (sc.outputTranscription && sc.outputTranscription.text) said += sc.outputTranscription.text;
    if (sc.inputTranscription && sc.inputTranscription.text) heard += sc.inputTranscription.text;
    if (sc.turnComplete) {
      turns++;
      log(`turn complete: assistant said "${said.trim()}" (${(audioBytes / 48000).toFixed(1)} s of 24 kHz audio)`);
      if (/\b(get_runtime|list_schedule|find_slots|preview_change|apply_change|set_hold|set_muted|create_slot|delete_slot|set_slot_times)\b|\b\w+\s*\{\s*"?\w+"?\s*:/.test(said)) log('WARNING: the model spoke a tool call instead of calling it');
      done(audioBytes > 0 ? 0 : 1);
    }
  }
  if (m.goAway) log('goAway', JSON.stringify(m.goAway));
});
