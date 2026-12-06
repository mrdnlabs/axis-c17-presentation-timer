// VoiceController: the phone side of a Gemini 4 Live session.
//
// The phone opens a same-origin WebSocket to the device (../voice/ws); the
// device relays to Gemini with the session setup it controls. This module
// captures the microphone (16 kHz PCM), plays the assistant (24 kHz PCM), and
// runs the allowlisted tool bridge: tool calls go to the normal command API
// with X-Origin: voice. Schedule edits and Next are gated: they run only after
// the moderator confirms (a spoken yes after the read-back, or a tap).
// A disconnected session never commits anything.
//
//   const vc = new VoiceController({ client, onState, onTranscript, onConfirm, onError });
//   vc.start()  (from a click handler)   vc.stop()   vc.confirm()   vc.cancel()   vc.state
//
// onState: 'off' | 'connecting' | 'listening' | 'thinking' | 'speaking' | 'confirm' | 'error'
// onTranscript({ role: 'user' | 'assistant' | 'system', text, final })
// onConfirm(null | { kind: 'change' | 'advance', summary, readback, warnings, endpoint_changes, slot_changes, target_message })
// onError(message)

const PREVIEW_TOOLS = new Set(['preview_change', 'create_slot', 'delete_slot', 'set_slot_times', 'update_slot']);
const MUTATING = new Set(['set_hold', 'set_muted']);
// Spoken tool calls: underscore tool names or JSON-like text (plain words such
// as "advance" are normal speech and must not trigger a retry).
const TOOL_NAMES = /\b(get_runtime|list_schedule|find_slots|preview_change|apply_change|set_hold|set_muted|create_slot|delete_slot|set_slot_times|update_slot|undo_change)\b|\b\w+\s*\{\s*"?\w+"?\s*:/;
const YES = /\b(yes|yeah|yep|yup|confirm(ed)?|do it|go ahead|correct|sure|okay|ok|apply( it)?|that'?s right|please do)\b/i;
const NO = /\b(no|nope|don'?t|cancel|stop|wait|hold on|never ?mind)\b/i;

function b64FromBuffer(buf) {
  const bytes = new Uint8Array(buf);
  let s = '';
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
  return btoa(s);
}

function bufferFromB64(b64) {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out.buffer;
}

function voiceURL() {
  const u = new URL('../voice/ws', location.href);
  u.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  return u.toString();
}

export class VoiceController {
  constructor({ client, onState, onTranscript, onConfirm, onError } = {}) {
    this.client = client;
    this.onState = onState || (() => {});
    this.onTranscript = onTranscript || (() => {});
    this.onConfirm = onConfirm || (() => {});
    this.onError = onError || (() => {});
    this._state = 'off';
    this.reset();
  }

  get state() { return this._state; }

  reset() {
    this.ws = null;
    this.tools = new Set();
    this.shareNames = true;
    this.idleMs = 45000;
    this.pending = null;
    this.userText = '';
    this.assistantText = '';
    this.utterances = []; // { at, text } completed user turns
    this.lastActivity = Date.now();
    this.nudged = false;
    this.sources = new Set();
    this.playHead = 0;
  }

  setState(s) {
    if (s === this._state) return;
    this._state = s;
    this.onState(s);
  }

  async start() {
    if (this._state !== 'off' && this._state !== 'error') return;
    this.reset();
    this.setState('connecting');
    try {
      // Audio contexts must be created inside the user gesture (iOS Safari).
      this.playCtx = new AudioContext();
      await this.playCtx.resume();
      this.stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      });
      let src;
      try {
        this.capCtx = new AudioContext({ sampleRate: 16000 });
        src = this.capCtx.createMediaStreamSource(this.stream);
      } catch {
        if (this.capCtx) this.capCtx.close();
        this.capCtx = new AudioContext(); // the worklet resamples instead
        src = this.capCtx.createMediaStreamSource(this.stream);
      }
      await this.capCtx.resume();
      await this.capCtx.audioWorklet.addModule(new URL('./voice-worklet.js', import.meta.url));
      this.node = new AudioWorkletNode(this.capCtx, 'pcm16-capture');
      const sink = this.capCtx.createGain();
      sink.gain.value = 0;
      src.connect(this.node).connect(sink).connect(this.capCtx.destination);
      this.node.port.onmessage = (e) => this.sendAudio(e.data);
    } catch (e) {
      this.fail(e && e.name === 'NotAllowedError' ? 'Microphone permission was denied.' : 'Could not start the microphone: ' + (e.message || e));
      return;
    }
    const ws = new WebSocket(voiceURL());
    this.ws = ws;
    ws.onmessage = (ev) => this.onMessage(ev.data);
    ws.onerror = () => {};
    ws.onclose = (ev) => {
      if (this.ws !== ws) return;
      if (this._state !== 'off') this.fail(ev.reason ? `Voice offline (${ev.reason}).` : 'Voice offline — the connection closed.');
    };
    this.idleTimer = setInterval(() => this.checkIdle(), 1000);
  }

  stop(reason) {
    const ws = this.ws;
    this.ws = null;
    if (ws && ws.readyState <= 1) ws.close(1000, 'stopped');
    this.teardown();
    this.clearPending();
    this.setState('off');
    if (reason) this.onTranscript({ role: 'system', text: reason, final: true });
  }

  fail(message) {
    const ws = this.ws;
    this.ws = null;
    if (ws && ws.readyState <= 1) ws.close();
    this.teardown();
    if (this.pending) message += ' Nothing was applied.';
    this.clearPending();
    this.setState('error');
    this.onError(message);
  }

  teardown() {
    clearInterval(this.idleTimer);
    this.stopPlayback();
    if (this.stream) this.stream.getTracks().forEach((t) => t.stop());
    if (this.capCtx) this.capCtx.close().catch(() => {});
    if (this.playCtx) this.playCtx.close().catch(() => {});
    this.stream = this.capCtx = this.playCtx = this.node = null;
  }

  checkIdle() {
    if (this._state === 'confirm' || this._state === 'speaking' || this._state === 'thinking') return;
    if (Date.now() - this.lastActivity > this.idleMs) this.stop(`Voice closed after ${Math.round(this.idleMs / 1000)} s without speech.`);
  }

  send(obj) {
    if (this.ws && this.ws.readyState === 1) this.ws.send(JSON.stringify(obj));
  }

  sendText(text) {
    this.send({ clientContent: { turns: [{ role: 'user', parts: [{ text }] }], turnComplete: true } });
  }

  sendAudio({ pcm }) {
    if (!['listening', 'thinking', 'speaking', 'confirm'].includes(this._state)) return;
    this.send({ realtimeInput: { audio: { data: b64FromBuffer(pcm), mimeType: 'audio/pcm;rate=16000' } } });
  }

  // --- moderator actions on the confirmation card ---------------------------

  confirm() {
    if (!this.pending) return;
    this.pending.confirmed = true;
    this.lastActivity = Date.now();
    this.sendText('The moderator confirmed on screen. Go ahead now.');
  }

  cancel() {
    if (!this.pending) return;
    this.clearPending();
    this.lastActivity = Date.now();
    this.sendText('The moderator cancelled on screen. Do not apply it; nothing was changed.');
    this.setState('listening');
  }

  clearPending() {
    if (this.pending) {
      this.pending = null;
      this.onConfirm(null);
    }
  }

  setPending(p) {
    this.pending = { ...p, at: Date.now(), confirmed: false };
    this.onConfirm(this.pending);
    this.setState('confirm');
  }

  // A spoken yes after the read-back counts (transcripts can arrive slightly
  // after the tool call, so wait briefly for one).
  async confirmedSince(at) {
    const check = () => this.utterances.some((u) => u.at >= at && YES.test(u.text) && !NO.test(u.text)) ||
      (this.userText && YES.test(this.userText) && !NO.test(this.userText));
    for (let i = 0; i < 15 && !check(); i++) await new Promise((r) => setTimeout(r, 100));
    return check();
  }

  // --- provider messages --------------------------------------------------------

  async onMessage(data) {
    const text = typeof data === 'string' ? data : await data.text();
    let m;
    try { m = JSON.parse(text); } catch { return; }
    if (m.type === 'ready') {
      this.tools = new Set(m.tools || []);
      this.shareNames = m.share_presenter_names !== false;
      this.idleMs = (m.idle_seconds || 45) * 1000;
      this.lastActivity = Date.now();
      this.setState('listening');
      return;
    }
    if (m.type === 'error') { this.fail(m.message || 'Voice error.'); return; }
    if (m.voiceActivity) {
      this.lastActivity = Date.now();
      if (m.voiceActivity.type === 'ACTIVITY_END' && this._state === 'listening') this.setState('thinking');
    }
    if (m.toolCall) { this.handleToolCalls(m.toolCall.functionCalls || []); return; }
    if (m.toolCallCancellation) {
      this.onTranscript({ role: 'system', text: 'The assistant cancelled a pending action.', final: true });
      return;
    }
    if (m.goAway) {
      this.onTranscript({ role: 'system', text: 'The voice session is about to reach its time limit.', final: true });
    }
    const sc = m.serverContent;
    if (!sc) return;
    if (sc.interrupted) this.stopPlayback();
    for (const p of (sc.modelTurn && sc.modelTurn.parts) || []) {
      if (p.inlineData && p.inlineData.data && /^audio\/pcm/.test(p.inlineData.mimeType || 'audio/pcm')) {
        const rate = Number((/rate=(\d+)/.exec(p.inlineData.mimeType || '') || [])[1]) || 24000;
        this.play(p.inlineData.data, rate);
      }
    }
    if (sc.inputTranscription && sc.inputTranscription.text) {
      this.userText += sc.inputTranscription.text;
      this.lastActivity = Date.now();
      this.onTranscript({ role: 'user', text: this.userText.trim(), final: false });
    }
    if (sc.outputTranscription && sc.outputTranscription.text) {
      this.assistantText += sc.outputTranscription.text;
      this.onTranscript({ role: 'assistant', text: this.assistantText.trim(), final: false });
      if (!this.nudged && TOOL_NAMES.test(this.assistantText)) {
        // Known Gemini 4 Live issue: it sometimes speaks a tool call instead of calling it.
        this.nudged = true;
        this.stopPlayback();
        this.onTranscript({ role: 'system', text: 'Voice glitch: the assistant read a command aloud instead of running it. Retrying — or use the buttons.', final: true });
        this.sendText('System note: you spoke a tool call aloud. Do not read tool names or arguments; call the function through the tool interface instead.');
      }
    }
    if (sc.turnComplete) {
      if (this.userText.trim()) this.utterances.push({ at: Date.now(), text: this.userText.trim() });
      if (this.utterances.length > 20) this.utterances.shift();
      if (this.userText.trim()) this.onTranscript({ role: 'user', text: this.userText.trim(), final: true });
      if (this.assistantText.trim()) this.onTranscript({ role: 'assistant', text: this.assistantText.trim(), final: true });
      this.userText = '';
      this.assistantText = '';
      this.nudged = false;
      if (this._state !== 'confirm' && this.sources.size === 0) this.setState('listening');
    }
  }

  // --- audio out -----------------------------------------------------------------

  play(b64, rate) {
    if (!this.playCtx) return;
    const pcm = new Int16Array(bufferFromB64(b64));
    if (!pcm.length) return;
    const f32 = new Float32Array(pcm.length);
    for (let i = 0; i < pcm.length; i++) f32[i] = pcm[i] / 32768;
    const buf = this.playCtx.createBuffer(1, f32.length, rate);
    buf.copyToChannel(f32, 0);
    const src = this.playCtx.createBufferSource();
    src.buffer = buf;
    src.connect(this.playCtx.destination);
    const t = Math.max(this.playCtx.currentTime + 0.03, this.playHead);
    src.start(t);
    this.playHead = t + buf.duration;
    this.sources.add(src);
    if (this._state !== 'confirm') this.setState('speaking');
    src.onended = () => {
      this.sources.delete(src);
      if (this.sources.size === 0 && this._state === 'speaking') this.setState('listening');
    };
  }

  stopPlayback() {
    for (const s of this.sources) { try { s.stop(); } catch {} }
    this.sources.clear();
    this.playHead = 0;
  }

  // --- tool bridge -----------------------------------------------------------------

  async handleToolCalls(calls) {
    if (this._state !== 'confirm') this.setState('thinking');
    const responses = [];
    for (const fc of calls) {
      let response;
      try {
        response = await this.runTool(fc.name, { ...(fc.args || {}) });
      } catch (e) {
        response = { error: { code: e.code || 'error', message: e.message || String(e) } };
      }
      responses.push({ id: fc.id, name: fc.name, response });
    }
    this.send({ toolResponse: { functionResponses: responses } });
  }

  async runTool(name, args) {
    if (!this.tools.has(name)) return { error: { code: 'not_allowed', message: 'That tool is not available to voice.' } };
    delete args.request_id;   // the bridge owns idempotency keys
    delete args.acknowledge;  // acknowledgements come from the moderator's confirmation
    delete args.include_notes; // private notes never go to the voice provider
    if (PREVIEW_TOOLS.has(name)) delete args.apply; // voice edits always preview first
    if (name === 'apply_change') return this.gatedApply(args);
    if (name === 'advance') return this.gatedAdvance();
    if (MUTATING.has(name)) args.request_id = this.client.requestId();
    const result = await this.call(name, args);
    if (result.result && PREVIEW_TOOLS.has(name)) {
      const p = result.result.preview || result.result;
      if (p && p.valid && p.preview_token) {
        this.setPending({ kind: 'change', token: p.preview_token, summary: p.summary, readback: p.readback, warnings: p.warnings || [],
          endpoint_changes: p.endpoint_changes || [], slot_changes: p.slot_changes || [] });
        result.confirmation = 'Required: read the readback to the moderator (and any warning), ask "Confirm?", and call apply_change with this preview_token only after they say yes.';
      }
    }
    return result;
  }

  async call(name, args) {
    try {
      const res = await this.client.cmd(name, args, { origin: 'voice' });
      return { result: this.redact(res) };
    } catch (e) {
      return { error: { code: e.code, message: e.message, details: this.redact(e.details) } };
    }
  }

  async gatedApply(args) {
    const p = this.pending;
    if (!p || p.kind !== 'change' || p.token !== args.preview_token) {
      return { error: { code: 'confirmation_missing', message: 'This change has not been shown to the moderator. Preview it first and read it back.' } };
    }
    if (!p.confirmed && !(await this.confirmedSince(p.at))) {
      return { error: { code: 'confirmation_missing', message: 'The moderator has not confirmed yet. Ask them to confirm; do not apply.' } };
    }
    const acks = (p.warnings || []).filter((w) => w.requires_ack).map((w) => w.code);
    const res = await this.call('apply_change', { preview_token: p.token, request_id: this.client.requestId(), acknowledge: acks });
    this.clearPending();
    this.setState('listening');
    return res;
  }

  async gatedAdvance() {
    const snap = this.client.snapshot;
    const rt = snap && snap.runtime;
    const action = rt && rt.next_action;
    const p = this.pending;
    if (p && p.kind === 'advance' && (p.confirmed || (await this.confirmedSince(p.at)))) {
      const current = rt && rt.current ? rt.current.slot_id : '';
      const res = await this.call('advance', { expected_current_slot_id: current, request_id: this.client.requestId() });
      this.clearPending();
      this.setState('listening');
      return res;
    }
    const message = (action && action.message) || 'Next ends the current slot.';
    this.setPending({ kind: 'advance', summary: message, readback: message, target_message: message, warnings: [], endpoint_changes: [], slot_changes: [] });
    return { status: 'confirmation_required', message: `Tell the moderator: "${message}" and ask "Confirm?". Call advance again only after they say yes.` };
  }

  // Remove presenter names when the admin turned sharing off.
  redact(v) {
    if (this.shareNames || v == null) return v;
    return JSON.parse(JSON.stringify(v, (k, val) => (k === 'presenter' ? undefined : val)));
  }
}
