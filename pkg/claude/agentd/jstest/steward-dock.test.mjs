import test from 'node:test';
import assert from 'node:assert/strict';
import { setup, snapshotWith, S } from './companion-helpers.mjs';
import { createPreactHarness } from './preact-harness.mjs';

test('Steward limit badge requires a current subscription window for this harness', async t => {
  const harness = await createPreactHarness(t);
  const { stewardLimit } = await harness.importDashboardModule('js/steward-limit.js');
  const now = Date.parse('2026-02-01T00:00:00Z');
  const bucket = { pct: 100, resets_at: '2026-02-01T03:00:00Z' };
  const usage = { available: true, five_hour: bucket, codex: { available: true, seven_day: { ...bucket, pct: 30 } } };
  const agent = { harness: 'claude' };
  assert.match(stewardLimit(agent, usage, now).hint, /Claude subscription/);
  assert.equal(stewardLimit({ harness: 'codex' }, usage, now), null);
  assert.equal(stewardLimit(agent, usage, Date.parse(bucket.resets_at)), null);
  assert.equal(stewardLimit(agent, { ...usage, available: false }, now), null);
  assert.equal(stewardLimit({}, usage, now), null);
});

test('dock opens the roster independently of the conversation and dismisses on Escape', async t => {
  const snapshot = snapshotWith({ steward: true });
  snapshot.steward_name = 'Guide';
  snapshot.steward_active = S;
  snapshot.groups.at(-1).members[0].title = 'Guide';
  snapshot.steward_roster[0].name = 'astra-f1234567';
  snapshot.steward_roster[0].harness = 'codex';
  const calls = [];
  const fetchImpl = async url => {
    calls.push(url);
    return { ok: true, json: async () => ({ active: { name: 'astra-f1234567', harness: 'codex', agent_id: S } }) };
  };
  const { view, harness } = await setup(t, { snapshot, openStewardHandover() {}, fetchImpl });
  const button = view.container.querySelector('.steward-dock-toggle');
  const dock = view.container.querySelector('.steward-dock');
  assert.equal(dock.querySelector('.companion-chip-name').textContent, 'astra-f1234567');
  assert.doesNotMatch(dock.textContent, /Claude|Codex|Guide/i);
  assert.equal(dock.querySelector('.companion-dot'), null);
  assert.ok(!calls.includes('/api/steward/alternatives'));
  await harness.act(async () => button.click());
  assert.equal(button.getAttribute('aria-expanded'), 'true');
  assert.ok(calls.includes('/api/steward/alternatives'));
  await harness.act(() => new Promise(resolve => setImmediate(resolve)));
  assert.match(view.container.querySelector('.steward-dock-menu').textContent, /Open astra-f1234567/);
  assert.match(view.container.querySelector('.steward-dock-menu').textContent, /codex/);
  const doc = button.ownerDocument;
  const ev = new doc.defaultView.Event('keydown', { bubbles: true });
  ev.key = 'Escape';
  await harness.act(() => doc.dispatchEvent(ev));
  assert.equal(button.getAttribute('aria-expanded'), 'false');
  assert.equal(view.container.querySelector('.steward-dock-menu'), null);
  await harness.act(async () => dock.querySelector('.companion-chip').click());
  assert.match(view.container.querySelector('.chat-window').getAttribute('aria-label'), /astra-f1234567/);
  await view.unmount();
});
