// js/made-by.js: who set up a schedule, trigger, standing order or run here.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const bob = { peer: 'inst_0123456789abcdef', name: 'bob', act: 'made' };

test('it says which machine set it up, and that it is paused with the trust', async (t) => {
  const harness = await createPreactHarness(t);
  const { MadeBy, madeByText } = await harness.importDashboardModule('js/made-by.js');
  assert.equal(madeByText({ enabled: true }), '');
  assert.equal(madeByText({ enabled: false, disabled_reason: 'group-retired' }), '', 'another reason is not this one');
  assert.equal(madeByText({ enabled: true, made_by: bob }), 'set up by bob');
  assert.equal(madeByText({ enabled: true, made_by: { ...bob, act: 'changed' } }), 'changed by bob');
  assert.equal(madeByText({ madeBy: { ...bob, act: 'enabled' } }), 'switched on by bob');
  const off = { enabled: false, disabled_reason: 'trust-ended', made_by: bob };
  assert.equal(madeByText(off), 'paused: bob is no longer fully trusted');
  assert.equal(madeByText({ ...off, made_by: { ...bob, full: true } }), 'paused when bob was not fully trusted', 'once it is trusted again');
  assert.equal(madeByText({ ...off, made_by: { ...bob, name: '' } }), 'paused: the machine that set it up (inst_01234567…) is no longer trusted');
  assert.equal(madeByText({ paused: { by: 'system:trust-ended' }, madeBy: bob }), 'paused: bob is no longer fully trusted');
  assert.equal(madeByText({ paused: { by: 'operator' }, madeBy: bob }), 'set up by bob');
  const { container } = await harness.mount(harness.html`<${MadeBy} item=${off} />`);
  assert.match(container.querySelector('.made-by-paused').title, /inst_0123456789abcdef\nSwitch it on/);
});

test('a run’s chip has it in sight', async (t) => {
  const harness = await createPreactHarness(t);
  const { ProcessPausedChip } = await harness.importDashboardModule('js/process-kit.js');
  const text = async (run) => (await harness.mount(harness.html`<${ProcessPausedChip} run=${run} />`)).container.textContent;
  assert.equal(await text({}), '');
  assert.equal(await text({ madeBy: bob }), 'set up by bob');
  assert.equal(await text({ paused: { by: 'operator' }, madeBy: bob }), '⏸ paused');
  assert.equal(await text({ paused: { by: 'system:trust-ended' }, madeBy: bob }), '⏸ paused: bob is no longer fully trusted');
});
