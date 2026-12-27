import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const wake = (name, mute) => ({ id: `agt_${name}`, name, online: true, can_start: false, ...(mute ? { mute } : {}) });

test('under the last post that woke them it says who cannot answer in the chat, and opens their terminals', async (t) => {
  const harness = await createPreactHarness(t);
  const { MuteLine, createOffline } = await harness.importDashboardModule('js/chat-tab-offline.js');
  const opened = []; const away = new Set();
  const offline = createOffline({ wakes: async () => null, start: async () => {}, terminalOf: ({ id }) => (away.has(id) ? null : () => opened.push(id)) });
  const posts = ['po_1', 'po_2', 'po_3'];
  const { container } = await harness.mount(harness.html`<div>${posts.map((id) => harness.html`<p id=${id}><${MuteLine} post=${{ id }} offline=${offline} /></p>`)}</div>`);
  const sent = (id, ...wakes) => harness.act(() => offline.sent('ch:a', { id, wakes }));
  const shown = () => posts.filter((id) => container.querySelector(`#${id}`).textContent);
  const line = () => container.querySelector('[role="status"]')?.textContent;
  const buttons = () => [...container.querySelectorAll('button')];

  await sent('po_1', wake('ann'));
  assert.deepEqual(shown(), []);
  await sent('po_1', wake('ann'), wake('bob', 'answer'));
  assert.deepEqual(shown(), ['po_1']);
  assert.equal(line(), "bob can read this but can't answer here. Look in its terminal.");
  assert.deepEqual(buttons().map((button) => button.textContent), ['Open terminal']);
  await harness.act(() => buttons()[0].click());
  assert.deepEqual(opened.splice(0), ['agt_bob']);

  away.add('agt_bob');
  await sent('po_2', wake('bob', 'read'));
  assert.deepEqual(shown(), ['po_2'], 'once in a place');
  assert.equal(line(), "bob can't get this whole and can't answer here. Write in its terminal.");
  assert.equal(buttons().length, 0, 'no button where it cannot be opened');
  await sent('po_3', wake('ann'));
  assert.deepEqual(shown(), ['po_2'], 'and not for whom it does not hold');

  await sent('po_3', wake('ann', 'answer'), wake('bob', 'answer'), wake('cat', 'answer'));
  assert.equal(line(), "ann, bob and cat can read this but can't answer here. Look in their terminals.");
  assert.deepEqual(buttons().map((button) => button.textContent), ['ann', 'cat'], 'each name is one, where it can be opened');
  await harness.act(() => buttons()[1].click());
  assert.deepEqual(opened, ['agt_cat']);
  await sent('po_3', ...['a', 'b', 'c', 'd', 'e'].map((name) => wake(name, 'answer')));
  assert.match(line(), /^a, b, c and 2 more can read this/);
  await sent('po_3', { ...wake('x', 'answer'), id: 'agt_11111111ff', name: 'ann' }, { ...wake('x', 'answer'), id: 'agt_22222222ff', name: 'ann' });
  assert.match(line(), /^ann \(agt_11111111\) and ann \(agt_22222222\) can read/, 'two of one name');
  await sent('po_3', wake('ann', 'answer'), wake('cat', 'read'));
  assert.equal(line(), "ann can read this but can't answer here. Look in its terminal. cat can't get this whole and can't answer here. Write in its terminal.");
  assert.equal(buttons().length, 2);
});

test('the terminal is the one that the card opens', async (t) => {
  const harness = await createPreactHarness(t);
  const { agentItems, terminalOf } = await harness.importDashboardModule('js/chat-tab-members.js');
  let here = false; const did = [];
  const actions = { windowHere: () => here, terminal: (agent, group) => did.push(['terminal', agent.agent_id, group]), focusWindow: (agent, group) => did.push(['window', agent.agent_id, group]) };
  const of = (online) => ({ agent: { agent_id: 'agt_bob', online }, id: 'agt_bob', name: 'bob', group: 'web', actions });
  terminalOf(of(true))();
  here = true;
  terminalOf(of(true))();
  assert.deepEqual(did, [['terminal', 'agt_bob', 'web'], ['window', 'agt_bob', 'web']]);
  assert.equal(agentItems({ ...of(true), onOpen() {} }).find(({ main }) => main).key, 'focus');
  assert.equal(terminalOf(of(false)), null);
  assert.equal(terminalOf({ ...of(true), agent: undefined }), null, 'not on this page');
});
