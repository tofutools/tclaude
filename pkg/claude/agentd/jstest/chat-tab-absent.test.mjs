import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const answer = (...names) => ({ id: 'post_1', absent: names.map((name) => ({ id: `agt_${name}`, name, may: ['add', 'invite', 'dm'] })) });

test('whoever wrote the post says what to do about somebody who is not there, once', async (t) => {
  const harness = await createPreactHarness(t);
  const { AbsentOffer, createAbsent } = await harness.importDashboardModule('js/chat-tab-absent.js');
  const did = []; const timers = []; let refuse = 'it is retired';
  const run = Object.fromEntries(['add', 'invite', 'dm'].map((key) => [key, async (agent, post) => { if (refuse) throw new Error(refuse); did.push([key, agent.id, post.id]); }]));
  const absent = createAbsent({ run, later: (what) => timers.push(what) });
  const post = { id: 'post_1', body: 'hi' };
  const { container } = await harness.mount(harness.html`<div class="chat-scroll" tabindex="-1"><${AbsentOffer} post=${post} absent=${absent} /><${AbsentOffer} post=${{ id: 'post_2' }} absent=${absent} /></div>`);
  const press = (label) => harness.act(async () => { container.querySelector(`[aria-label="${label}"]`).click(); for (let i = 0; i < 10; i += 1) await Promise.resolve(); });
  const lines = () => [...container.querySelectorAll('.chat-absent')].map((line) => line.querySelector('[role="status"]').textContent);
  await harness.act(() => absent.sent('post_1', answer('gus', 'zoe')));
  assert.deepEqual(lines(), ['gus is not in this channel and was not told.', 'zoe is not in this channel and was not told.'], 'a line for each');
  assert.match(container.textContent, /Only you see this/);

  await press('Add: gus');
  assert.match(container.querySelector('[role="alert"]').textContent, /Not added: it is retired/);
  assert.equal(lines().length, 2, 'a failure stays');
  refuse = '';
  await press('Add: gus');
  assert.deepEqual(did, [['add', 'agt_gus', 'post_1']]);
  assert.deepEqual(lines(), ['gus was added and told.', 'zoe is not in this channel and was not told.']);
  assert.equal(container.querySelector('[role="alert"]'), null);
  await harness.act(() => timers.shift()());
  assert.deepEqual(lines(), ['zoe is not in this channel and was not told.'], 'and goes');
  await press('Hide this');
  assert.deepEqual(lines(), []);
  assert.doesNotMatch(container.textContent, /Only you/);

  await harness.act(() => absent.sent('post_1', answer('gus', 'zoe', 'max')));
  assert.deepEqual(lines(), ['max is not in this channel and was not told.'], 'a change of the post offers new names only');
  await harness.act(() => absent.sent('post_2', { absent: [{ id: 'agt_gus', name: 'gus', may: ['dm'] }, { id: 'agt_x', name: 'x', may: [] }] }));
  const last = [...container.querySelectorAll('.chat-absent')].at(-1);
  assert.deepEqual([...last.querySelectorAll('button')].map((button) => button.textContent), ['✕'], 'nothing can be done, and it is said all the same');
  assert.deepEqual([...last.previousElementSibling.querySelectorAll('button')].map((button) => button.textContent), ['Send a direct message', '✕'], 'only what one may');
  await harness.act(() => absent.sent('post_3', {}));
  assert.equal(container.querySelectorAll('.chat-absent').length, 3);
});
