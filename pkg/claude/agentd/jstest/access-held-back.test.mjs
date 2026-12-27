import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent } from './assertions.mjs';
import { createPreactHarness } from './preact-harness.mjs';

const ROWS = [
  { conv: 'conv-ui', agent_id: 'agt_ui', title: 'checkout-ui', slug: 'message.direct', scope: { group: ['webshop'] }, holds_back: ['group webshop'] },
  { group: 'webshop', slug: 'groups.members.spawn', scope: { group: ['webshop'] }, holds_back: ['the defaults'] },
];

test('Access leads to the grants that hold back, lets one add, and is put away for good', async (t) => {
  const harness = await createPreactHarness(t);
  const { HeldBackNotice, heldBackLine } = await harness.importDashboardModule('js/access-held-back.js');
  assert.equal(heldBackLine(ROWS), '1 agent and 1 group have a permission that holds them back');
  assert.equal(heldBackLine(ROWS.slice(0, 1)), '1 agent has a permission that holds it back');
  const stored = {}; const sent = []; let reads = 0;
  const prefs = { getItem: (key) => stored[key] ?? null, setItem: (key, value) => { stored[key] = value; } };
  const reply = (body) => ({ ok: true, status: 200, text: async () => JSON.stringify(body) });
  const fetchImpl = async (url, options) => {
    if (url === '/api/permissions/held-back') { reads += 1; return reply({ rows: ROWS }); }
    sent.push([options.method, url, JSON.parse(options.body)]); return reply({});
  };
  const snapshot = { permissions: { rules: {} }, groups: [{ name: 'webshop', permissions: ['agent.dir', 'groups.members.spawn'], permission_scopes: { 'groups.members.spawn': { group: ['webshop'] } } }] };
  const view = () => harness.html`<${HeldBackNotice} snapshot=${snapshot} prefs=${prefs} fetchImpl=${fetchImpl} notify=${() => {}} openAgent=${() => {}} />`;
  const mounted = await harness.mount(view());
  const until = async (met) => { for (let i = 0; i < 100 && !met(); i += 1) await harness.act(() => new Promise((done) => { setTimeout(done, 5); })); assert.ok(met()); };
  const at = mounted.container;
  const button = (text) => [...at.querySelectorAll('button')].find((item) => item.textContent.trim() === text);
  await until(() => at.querySelector('.grants-held-line'));
  await harness.act(() => button('Show').click());
  assert.match(at.textContent, /message\.direct.*group webshop.*in place of group webshop/s);
  await harness.act(() => button('Let it add').click());
  await until(() => at.querySelectorAll('li').length === 1);
  await harness.act(() => button('Let it add').click());
  await until(() => sent.length === 2);
  assert.deepEqual(sent, [
    ['POST', '/api/permissions', { conv: 'conv-ui', overrides: { 'message.direct': 'grant' }, rules: { 'message.direct': 'adds' } }],
    ['PATCH', '/api/groups/webshop', { permissions: ['agent.dir', { slug: 'groups.members.spawn', scope: { group: ['webshop'] }, rule: 'adds' }] }],
  ]);
  const { letAdd } = await harness.importDashboardModule('js/access-held-back.js');
  const narrowed = { groups: [{ ...snapshot.groups[0], permission_scopes: { 'groups.members.spawn': { group: ['data'] } } }] };
  await assert.rejects(letAdd(ROWS[1], narrowed, fetchImpl), /changed meanwhile/);
  assert.equal(sent.length, 2, 'an older scope is not written over a newer one');
  await mounted.unmount();

  const again = await harness.mount(view());
  await until(() => again.container.querySelector('.grants-held-line'));
  await harness.act(() => [...again.container.querySelectorAll('button')].find((item) => /Don’t show again/.test(item.textContent)).click());
  assertAbsent(again.container.querySelector('.grants-held'));
  await again.unmount();
  const before = reads;
  const later = await harness.mount(view());
  assertAbsent(later.container.querySelector('.grants-held'));
  assert.equal(reads, before, 'and is not asked for any more');
  await later.unmount();
});
