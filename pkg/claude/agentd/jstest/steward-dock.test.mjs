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
  const calls = [];
  const fetchImpl = async url => {
    calls.push(url);
    return { ok: true, json: async () => ({ active: { name: 'steward-k3x', harness: 'claude', agent_id: S } }) };
  };
  const { view, harness } = await setup(t, { snapshot, openStewardHandover() {}, fetchImpl });
  const button = view.container.querySelector('.steward-dock-toggle');
  assert.match(view.container.querySelector('.steward-dock').textContent, /steward-k3x.*Claude/);
  assert.ok(!calls.includes('/api/steward/alternatives'));
  await harness.act(async () => button.click());
  assert.equal(button.getAttribute('aria-expanded'), 'true');
  assert.ok(calls.includes('/api/steward/alternatives'));
  await harness.act(() => new Promise(resolve => setImmediate(resolve)));
  assert.match(view.container.querySelector('.steward-dock-menu').textContent, /Open steward-k3x/);
  const doc = button.ownerDocument;
  const ev = new doc.defaultView.Event('keydown', { bubbles: true });
  ev.key = 'Escape';
  await harness.act(() => doc.dispatchEvent(ev));
  assert.equal(button.getAttribute('aria-expanded'), 'false');
  assert.equal(view.container.querySelector('.steward-dock-menu'), null);
  await view.unmount();
});
