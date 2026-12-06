// Unit tests for the phone voice bridge's safety rules (no browser needed):
//   node --test scripts/test-voice-bridge.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { VoiceController } from '../web/static/moderator/voice.js';

function harness({ shareNames = true } = {}) {
  const calls = [];
  const client = {
    snapshot: { runtime: { current: { slot_id: 's_live' }, next_action: { message: 'Next → Mark Reyes · ends 09:45 (+4 min)' } } },
    requestId: () => 'rid-' + (calls.length + 1),
    async cmd(name, args, opts) {
      calls.push({ name, args, opts });
      if (name === 'preview_change') {
        return { valid: true, preview_token: 'pv_1', summary: 'Shift +5 min', readback: 'Mark Tanaka moves 5 minutes later. Nothing else changes.',
          warnings: [{ code: 'active_slot_changes', message: 'changes what is live', requires_ack: true }], endpoint_changes: [], slot_changes: [] };
      }
      if (name === 'list_schedule') return { slots: [{ id: 's1', title: 'Talk', presenter: 'Mark Reyes' }] };
      return { status: 'ok' };
    },
  };
  const events = { confirm: [], states: [], errors: [], sent: [] };
  const vc = new VoiceController({
    client,
    onConfirm: (p) => events.confirm.push(p),
    onState: (s) => events.states.push(s),
    onError: (m) => events.errors.push(m),
    onTranscript: () => {},
  });
  vc.send = (obj) => events.sent.push(obj);
  vc.ws = { readyState: 1, close() {} };
  vc._state = 'listening';
  vc.onMessage(JSON.stringify({ type: 'ready', tools: ['preview_change', 'apply_change', 'advance', 'set_hold', 'list_schedule', 'create_slot'], share_presenter_names: shareNames, idle_seconds: 45 }));
  return { vc, calls, events };
}

const lastResponse = (events) => events.sent.filter((m) => m.toolResponse).at(-1).toolResponse.functionResponses[0].response;
const tool = (vc, name, args = {}) => vc.handleToolCalls([{ id: 'c' + Math.random(), name, args }]);

test('edits wait for the moderator; a spoken yes releases them with the warning acknowledged', async () => {
  const { vc, calls, events } = harness();
  await tool(vc, 'preview_change', { kind: 'shift', slots: ['Tanaka'], delta_minutes: 5, request_id: 'model-made-up' });
  assert.equal(vc.state, 'confirm');
  assert.equal(events.confirm.at(-1).token, 'pv_1');
  assert.equal(calls[0].args.request_id, undefined, 'model request ids are dropped');
  assert.equal(calls[0].opts.origin, 'voice');

  await tool(vc, 'apply_change', { preview_token: 'pv_1' });
  assert.equal(lastResponse(events).error.code, 'confirmation_missing');
  assert.ok(!calls.some((c) => c.name === 'apply_change'), 'nothing applied before confirmation');

  vc.onMessage(JSON.stringify({ serverContent: { inputTranscription: { text: 'Yes, do it.' }, turnComplete: true } }));
  await tool(vc, 'apply_change', { preview_token: 'pv_1', acknowledge: ['made_up'] });
  const apply = calls.find((c) => c.name === 'apply_change');
  assert.ok(apply, 'applied after a spoken yes');
  assert.deepEqual(apply.args.acknowledge, ['active_slot_changes'], 'acks come from the read-back warnings, not the model');
  assert.match(apply.args.request_id, /^rid-/);
  assert.equal(events.confirm.at(-1), null, 'confirmation card cleared');
});

test('a "no" never confirms, and a token that was not shown is refused', async () => {
  const { vc, calls, events } = harness();
  await tool(vc, 'preview_change', { kind: 'shift', slots: ['Tanaka'], delta_minutes: 5 });
  vc.onMessage(JSON.stringify({ serverContent: { inputTranscription: { text: 'No, wait, cancel that.' }, turnComplete: true } }));
  await tool(vc, 'apply_change', { preview_token: 'pv_1' });
  assert.equal(lastResponse(events).error.code, 'confirmation_missing');
  await tool(vc, 'apply_change', { preview_token: 'pv_other' });
  assert.equal(lastResponse(events).error.code, 'confirmation_missing');
  assert.ok(!calls.some((c) => c.name === 'apply_change'));
});

test('Next asks first, then runs with the live slot from the snapshot after a tap', async () => {
  const { vc, calls, events } = harness();
  await tool(vc, 'advance', { expected_current_slot_id: 'model-guess' });
  assert.equal(lastResponse(events).status, 'confirmation_required');
  assert.equal(events.confirm.at(-1).kind, 'advance');
  vc.confirm();
  assert.equal(events.sent.at(-1).clientContent.turns[0].parts[0].text.includes('confirmed'), true);
  await tool(vc, 'advance', {});
  const adv = calls.find((c) => c.name === 'advance');
  assert.equal(adv.args.expected_current_slot_id, 's_live');
});

test('previews are forced, notes are never requested, hold applies at once', async () => {
  const { vc, calls } = harness();
  await tool(vc, 'create_slot', { title: 'X', start: '16:00', end: '16:10', apply: true, expected_revision: 3 });
  assert.equal(calls[0].args.apply, undefined);
  await tool(vc, 'list_schedule', { include_notes: true });
  assert.equal(calls[1].args.include_notes, undefined);
  await tool(vc, 'set_hold', { held: true, request_id: 'hold-timer-request' });
  assert.equal(calls[2].name, 'set_hold');
  assert.notEqual(calls[2].args.request_id, 'hold-timer-request');
});

test('a disconnect discards the pending change and reports that nothing was applied', async () => {
  const { vc, calls, events } = harness();
  await tool(vc, 'preview_change', { kind: 'shift', slots: ['Tanaka'], delta_minutes: 5 });
  vc.fail('Voice offline — the connection closed.');
  assert.equal(vc.state, 'error');
  assert.match(events.errors.at(-1), /Nothing was applied/);
  assert.equal(events.confirm.at(-1), null);
  assert.ok(!calls.some((c) => c.name === 'apply_change'));
});

test('presenter names are withheld when sharing is off; unknown tools are refused', async () => {
  const { vc, events } = harness({ shareNames: false });
  await tool(vc, 'list_schedule', {});
  assert.equal(JSON.stringify(lastResponse(events)).includes('Mark Reyes'), false);
  await tool(vc, 'set_config', { voice: { enabled: false } });
  assert.equal(lastResponse(events).error.code, 'not_allowed');
});
