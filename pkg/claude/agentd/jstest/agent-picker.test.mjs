// tcl-fmd0ne: one agent picker for the message, access and job dialogs, on
// FilterCombobox, so hundreds of agents never render as one flat list.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

function fleet(count) {
  const groups = ['crew', 'infra', 'web', 'ops'];
  return Array.from({ length: count }, (_, i) => ({
    agent_id: `agt_${String(i).padStart(3, '0')}`, conv_id: `conv-${i}`, title: `worker ${String(i).padStart(3, '0')}`,
    online: i % 3 !== 0, groups: [groups[i % groups.length]],
  }));
}

async function mountPicker(harness, snapshot, descriptor = { title: 'Pick target', identity: 'agent' }) {
  const { AgentPickerDialog } = await harness.importDashboardModule('js/agent-picker.js');
  const picked = [];
  let closed = 0;
  const mounted = await harness.mount(harness.html`<${AgentPickerDialog} descriptor=${descriptor} snapshot=${snapshot}
    sudo=${new Map([['agt_001', [{}]]])} onChoose=${(key) => picked.push(key)} onClose=${() => { closed++; }}
    confirmDiscard=${async () => true} />`);
  const root = mounted.container;
  return { root, picked, closed: () => closed, search: root.querySelector('#cron-pick-target-search') };
}

test('a fleet of hundreds opens to its groups, and typing finds an agent to pick', async (t) => {
  const harness = await createPreactHarness(t);
  const { root, picked, search } = await mountPicker(harness, { agents: fleet(300) });
  assert.equal(root.querySelectorAll('[role="option"]').length, 0, 'nothing typed: the groups, not 200 rows');
  assert.ok(root.querySelector('.filter-combobox-group-sum[data-group="crew"]'));
  await harness.input(search, 'worker 013');
  const rows = [...root.querySelectorAll('[role="option"]')];
  assert.ok(rows.length > 0 && rows.length <= 30, `at most the cap: ${rows.length}`);
  assert.equal(rows[0].dataset.key, 'agt_013');
  assert.ok(rows[0].querySelector('.online'), 'the online dot leads the row');
  assert.match(rows[0].querySelector('.groups-tag').textContent, /infra/);
  await harness.act(() => harness.fireEvent(search, 'keydown', { key: 'Enter' }));
  assert.deepEqual(picked, ['agt_013']);
});

test('offline agents join on request, conv identity picks the conversation, and sudo shows when asked', async (t) => {
  const harness = await createPreactHarness(t);
  const { root, picked, search } = await mountPicker(harness, { agents: fleet(6) }, { title: 'Pick sender', identity: 'conv', showSudo: true });
  const keys = () => [...root.querySelectorAll('[role="option"]')].map((row) => row.dataset.key);
  assert.deepEqual(keys().sort(), ['conv-1', 'conv-2', 'conv-4', 'conv-5'], 'online only, keyed by conversation');
  assert.ok(root.querySelector('[data-key="conv-1"] .sudo-badge'));
  const all = root.querySelector('#cron-pick-target-all');
  all.checked = true;
  await harness.act(() => harness.fireEvent(all, 'change'));
  assert.equal(keys().length, 6);
  await harness.input(search, 'conv-3');
  await harness.act(() => harness.fireEvent(root.querySelector('[data-key="conv-3"]'), 'mousedown'));
  assert.deepEqual(picked, ['conv-3']);
});

test('for a finger the list is short, and only namesakes have an id', async (t) => {
  const harness = await createPreactHarness(t);
  const agent = (id, title) => ({ agent_id: `agt_${id}`, conv_id: `conv-${id}`, title, online: true, groups: ['crew'] });
  const agents = [agent('1a', 'lead'), agent('2b', 'worker'), agent('3c', 'worker')];
  const rowsOf = (root) => [...root.querySelectorAll('[role="option"]')].map((row) => row.textContent.replace(/\s+/g, ' ').trim());
  const { root, search } = await mountPicker(harness, { agents }, { title: 'New direct message', touch: true });
  assert.deepEqual(rowsOf(root).map((text) => /agt_/.test(text)), [false, true, true]);
  assert.match(rowsOf(root)[1], /crew/);
  assert.equal(search.placeholder, 'Find an agent');
  assert.equal(root.querySelector('kbd'), null);
  assert.notEqual(harness.window.document.activeElement, search, 'no keyboard over the list');
  const { AgentCombobox } = await harness.importDashboardModule('js/agent-picker.js');
  for (const [short, ids] of [[true, 2], [false, 3]]) {
    const box = await harness.mount(harness.html`<${AgentCombobox} short=${short} id="ask" value="" agents=${agents} onChange=${() => {}} />`);
    await harness.input(box.container.querySelector('input'), 'crew');
    assert.equal(rowsOf(box.container).length, 3);
    assert.equal(rowsOf(box.container).filter((text) => /agt_/.test(text)).length, ids);
    await box.unmount();
  }
  const many = await harness.mount(harness.html`<${AgentCombobox} short id="many" value="" agents=${Array.from({ length: 40 }, (_, at) => agent(`x${at}`, `w${at}`))} onChange=${() => {}} />`);
  await harness.act(() => harness.fireEvent(many.container.querySelector('input'), 'focus'));
  await harness.input(many.container.querySelector('input'), 'group:crew');
  assert.ok(rowsOf(many.container).length >= 30, 'a long one still has its groups');
  await many.unmount();
});

test('a scoped target picks among its group\'s members by typing, and shows the choice', async (t) => {
  const harness = await createPreactHarness(t);
  const { TargetPicker } = await harness.importDashboardModule('js/agent-picker.js');
  const snapshot = { groups: [{ name: 'crew', members: [
    { agent_id: 'agt_a', conv_id: 'c-a', title: 'alpha', online: true },
    { agent_id: 'agt_b', conv_id: 'c-b', title: 'beta', online: false },
  ] }] };
  function Holder() {
    const [value, setValue] = harness.hooks.useState({ mode: 'solo', target: 'agt_gone', groupName: '', scopeGroup: 'crew' });
    return harness.html`<${TargetPicker} prefix="t" value=${value} onChange=${setValue} snapshot=${snapshot} onPick=${() => {}} />`;
  }
  const { container } = await harness.mount(harness.html`<${Holder} />`);
  const box = container.querySelector('#t-scoped-member');
  assert.equal(box.querySelector('input').value, 'agt_gone (missing)', 'a target no member has stays, marked');
  const input = container.querySelector('#t-scoped-member-input');
  await harness.act(() => harness.fireEvent(input, 'focus'));
  await harness.input(input, 'bet');
  await harness.act(() => harness.fireEvent(input, 'keydown', { key: 'Enter' }));
  assert.equal(container.querySelector('#t-scoped-member').dataset.value, 'agt_b');
  harness.fireEvent(input, 'blur');
  await harness.act(() => Promise.resolve());
  assert.equal(input.value, 'beta');
  await harness.act(() => harness.fireEvent(container.querySelector('.choice-combobox-clear'), 'click'));
  assert.equal(container.querySelector('#t-scoped-member').dataset.value, '');
});

test('in a form, the agent box keeps a label\'s click off its ×, and Enter off the form', async (t) => {
  const harness = await createPreactHarness(t);
  const { AgentCombobox } = await harness.importDashboardModule('js/agent-picker.js');
  const agents = [{ agent_id: 'agt_a', title: 'alpha', online: true }, { agent_id: 'agt_b', title: 'beta', online: true }];
  let submitted = 0;
  function Holder() {
    const [value, setValue] = harness.hooks.useState('agt_a');
    return harness.html`<form onSubmit=${(event) => { event.preventDefault(); submitted++; }}>
      <label class="row">Agent <${AgentCombobox} id="pick" value=${value} agents=${agents} onChange=${setValue} /></label></form>`;
  }
  const { container } = await harness.mount(harness.html`<${Holder} />`);
  const box = container.querySelector('#pick');
  const label = container.querySelector('label.row');
  const first = [...label.querySelectorAll('button, input, select, textarea')][0];
  assert.equal(first.id, 'pick-input', 'the label\'s first control is the box, not the × that clears it');
  const input = container.querySelector('#pick-input');
  await harness.input(input, 'zzz');
  const enter = new harness.window.Event('keydown', { bubbles: true, cancelable: true });
  Object.defineProperty(enter, 'key', { value: 'Enter' });
  await harness.act(() => input.dispatchEvent(enter));
  assert.equal(enter.defaultPrevented, true, 'Enter with nothing to pick does not submit the form');
  assert.equal(box.dataset.value, 'agt_a');
  assert.equal(submitted, 0);
});

test('agent references put the preferred group first and show the actual saved key', async (t) => {
  const harness = await createPreactHarness(t);
  const { AgentReference } = await harness.importDashboardModule('js/agent-reference.js');
  const agent = {
    title: 'lead', agent_id: 'agt_1234567890abcdefeeee', conv_id: 'conv-0123456789abcdef',
    memberships: [{ group: 'shop' }], groups: ['infra', 'shop'],
  };
  const mounted = await harness.mount(harness.html`<${AgentReference} agent=${agent} id=${agent.conv_id} group="infra" compact />`);
  const ref = mounted.container.querySelector('.agent-reference');
  assert.equal(ref.querySelector('.groups-tag').textContent, 'infra, shop/');
  assert.equal(ref.querySelector('.rowname').textContent, 'lead');
  assert.equal(ref.querySelector('.id').textContent, 'conv…cdef');
  assert.equal(ref.querySelector('.id').title, agent.conv_id);
  const { root, search } = await mountPicker(harness, { agents: [{ ...agent, online: true }], groups: [{ name: 'shop', members: [agent] }] });
  await harness.input(search, agent.conv_id);
  const row = root.querySelector('[role="option"]');
  assert.equal(row.dataset.key, agent.agent_id);
  assert.equal(row.querySelector('.id').title, agent.agent_id);
  assert.equal(row.querySelector('.groups-tag').textContent, 'shop, infra/');
});
