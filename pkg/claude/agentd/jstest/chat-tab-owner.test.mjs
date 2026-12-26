import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const channel = { id: 'ch_1', kind: 'topic', group: 'web', name: 'bugs' };
const at = (...owners) => ({ groups: [{ name: 'web', members: ['agt_a', 'agt_b'].map((id) => ({ agent_id: id, title: id, owner: owners.includes(id) })) }, { name: 'data', members: [{ agent_id: 'agt_b', owner: true }] }] });

test('the crown is at the owners of the channel\'s group, as they are now', async (t) => {
  const harness = await createPreactHarness(t);
  const { Signs, Owners } = await harness.importDashboardModule('js/chat-tab-owner.js');
  let drawn = 0;
  const Name = ({ id }) => { drawn += 1; return harness.html`<p><strong>${id}</strong> <${Signs} id=${id} /></p>`; };
  const names = harness.html`<${Name} id="agt_a" /><${Name} id="agt_b" />`;
  const view = (snapshot, open = channel) => harness.html`<${Owners} snapshot=${snapshot} channel=${open}>${names}<//>`;
  const { container, rerender } = await harness.mount(view(at('agt_a')));
  const crowned = () => [...container.querySelectorAll('p')].filter((row) => row.querySelector('.chat-crown')).map((row) => row.querySelector('strong').textContent);
  assert.deepEqual(crowned(), ['agt_a'], 'an owner of another group has none here');
  const crown = container.querySelector('.chat-crown');
  assert.deepEqual([crown.getAttribute('aria-label'), crown.title], ['Owner of web', 'Owner of web']);
  await rerender(view(at('agt_b')));
  assert.deepEqual(crowned(), ['agt_b'], 'follows when the owner changes');
  await rerender(view(at('agt_b'), { ...channel, kind: 'direct', address: 'dm:agt_b' }));
  assert.deepEqual(crowned(), [], 'none in a direct message');
  await rerender(view(at('agt_b'), null));
  assert.deepEqual(crowned(), []);
  const shield = () => [...container.querySelectorAll('.chat-admin')].map((sign) => [sign.closest('p').querySelector('strong').textContent, sign.previousElementSibling.className, sign.title, sign.getAttribute('aria-label')]);
  await rerender(view(at('agt_b'), { ...channel, admins: ['agt_b'] }));
  assert.deepEqual(shield(), [['agt_b', 'chat-crown', 'Admin of bugs', 'Admin of bugs']], 'an owner who is an admin has both, the crown first');
  await rerender(view(at('agt_b'), { ...channel, admins: ['agt_a'] }));
  assert.deepEqual([crowned(), shield().map(([id]) => id)], [['agt_b'], ['agt_a']]);
  await rerender(view(at('agt_b'), channel));
  assert.deepEqual(shield(), []);
  assert.equal(drawn, 2, 'the rows themselves are not drawn again');
});

test('a channel in no group has admins too', async (t) => {
  const harness = await createPreactHarness(t);
  const { Signs, Owners } = await harness.importDashboardModule('js/chat-tab-owner.js');
  const mounted = await harness.mount(harness.html`<${Owners} snapshot=${{ groups: [] }} channel=${{ id: 'ch_1', kind: 'topic', name: 'plans', no_group: true, admins: ['agt_a'] }}><${Signs} id="agt_a" /><//>`);
  assert.equal(mounted.container.querySelector('.chat-admin').title, 'Admin of plans');
  await mounted.unmount();
});
