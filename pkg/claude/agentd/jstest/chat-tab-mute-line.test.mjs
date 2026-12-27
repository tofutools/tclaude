import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const wake = (name, mute) => ({ id: `agt_${name}`, name, online: true, can_start: false, ...(mute ? { mute } : {}) });

test('under the last post that woke them it says who cannot answer in the chat', async (t) => {
  const harness = await createPreactHarness(t);
  const { MuteLine, createOffline, muteText } = await harness.importDashboardModule('js/chat-tab-offline.js');
  assert.equal(muteText([wake('ann')]), '');
  assert.equal(muteText([wake('ann'), wake('bob', 'answer')]), "bob can read this but can't answer here. Look in its terminal.");
  assert.equal(muteText([wake('ann', 'answer'), wake('bob', 'answer')]), "ann and bob can read this but can't answer here. Look in their terminals.");
  assert.equal(muteText([wake('bob', 'read')]), "bob can't get this whole and can't answer here. Write in its terminal.");
  assert.match(muteText(['a', 'b', 'c', 'd', 'e'].map((name) => wake(name, 'answer'))), /^a, b, c and 2 more can read/);

  const offline = createOffline({ wakes: async () => null, start: async () => {} });
  const posts = ['po_1', 'po_2', 'po_3'];
  const { container } = await harness.mount(harness.html`<div>${posts.map((id) => harness.html`<p id=${id}><${MuteLine} post=${{ id }} offline=${offline} /></p>`)}</div>`);
  const shown = () => posts.filter((id) => container.querySelector(`#${id}`).textContent);
  await harness.act(() => offline.sent('ch:a', { id: 'po_1', wakes: [wake('bob', 'answer')] }));
  assert.deepEqual(shown(), ['po_1']);
  await harness.act(() => offline.sent('ch:a', { id: 'po_2', wakes: [wake('bob', 'answer')] }));
  assert.deepEqual(shown(), ['po_2'], 'once in a place');
  await harness.act(() => offline.sent('ch:a', { id: 'po_3', wakes: [wake('ann')] }));
  assert.deepEqual(shown(), ['po_2'], 'and not for whom it does not hold');
});
