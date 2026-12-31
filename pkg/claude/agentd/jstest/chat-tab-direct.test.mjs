// js/chat-tab-direct.js: the direct messages in the list, the most recent ones, and closing one.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const load = async (t, file = 'direct') => (await createPreactHarness(t)).importDashboardModule(`js/chat-tab-${file}.js`);
const hour = (n) => new Date(Date.UTC(2026, 11, 26, n)).toISOString();
// a is the oldest.
const direct = (name, at, more = {}) => ({ id: `ch_${name}`, kind: 'direct', address: `dm:agt_${name}`, name, version: 1, last_seq: 4, recent_at: hour(at), ...more });
const names = (rows) => rows.map(({ name }) => name).join('');
const settled = async () => { for (let i = 0; i < 60; i += 1) await Promise.resolve(); };

test('the most recent ones show, by name; what is new, waits or is open does always', async (t) => {
  const { directRows } = await load(t);
  const of = (more = {}) => ['c', 'a', 'e', 'b', 'd'].map((name) => direct(name, 'abcde'.indexOf(name), more[name]));
  const both = (rows, how) => { const { all, shown } = directRows(rows, how); return [names(all), names(shown)]; };
  assert.deepEqual(both(of(), { limit: 2 }), ['abcde', 'de']);
  assert.deepEqual(both(of(), { limit: 0 }), ['abcde', 'abcde']);
  assert.deepEqual(both(of(), {}), ['abcde', 'abcde'], 'ten, when nothing says how many');
  assert.deepEqual(both(of({ a: { waits: true }, b: { unread: { posts: 1 } } }), { limit: 2 }), ['abcde', 'abde']);
  assert.deepEqual(both(of(), { limit: 2, current: 'ch_a' }), ['abcde', 'ade']);
  assert.deepEqual(both(of({ e: { closed: true } }), { limit: 2 }), ['abcd', 'cd'], 'a closed one does not count');
  assert.deepEqual(both(of({ e: { closed: true } }), { limit: 2, current: 'ch_e' }), ['abcde', 'cde'], 'nor does it when it is open');
});

test('the list folds the rest under "n more", and the ✕ closes a row', async (t) => {
  const harness = await createPreactHarness(t);
  const { ChannelList } = await harness.importDashboardModule('js/chat-tab-list.js');
  const closed = [];
  const { createFolds } = await harness.importDashboardModule('js/chat-tab-tree.js');
  const prefs = { getItem: () => null, setItem() {}, removeItem() {} };
  const folds = createFolds({ prefs, Channel: null, redraw: () => {} });
  const channels = ['a', 'b', 'c'].map((name, at) => direct(name, at, { unread: name === 'c' ? { posts: 1, named: 1 } : undefined }));
  const { container: root } = await harness.mount(harness.html`<${ChannelList} list=${{ phase: 'ready', channels }} current="" waiting=${0} online=${new Set()}
    snapshot=${{ agents: [], groups: [], chat: { direct_shown: 1 } }} hrefOf=${(id) => `/chat/${id}`} onOpen=${() => {}} onClose=${(one) => closed.push(one.id)} folds=${folds} prefs=${prefs} />`);
  const rows = () => [...root.querySelectorAll('.chat-direct .chat-channel-name')].map((one) => one.textContent).join('');
  const more = () => root.querySelector('.chat-direct-more');
  assert.equal(rows(), 'c');
  assert.equal(more().textContent, '2 more');
  await harness.act(() => more().click());
  assert.equal(rows(), 'abc');
  assert.equal(more().textContent, 'Show fewer');
  const cross = root.querySelector('.chat-direct-close[aria-label="Close b"]');
  assert.equal(cross.closest('a'), null, 'no button in a link');
  await harness.act(() => cross.click());
  assert.deepEqual(closed, ['ch_b']);
});

test('the menus have Close for a direct message of one\'s own that is in the list', async (t) => {
  const { closeItems } = await load(t);
  const actions = { closeDirect() {} };
  const labels = (channel) => closeItems({ channel, actions, what: 'your messages' }).map(({ label }) => label);
  assert.deepEqual(labels(direct('a', 1)), ['Close your messages']);
  for (const more of [{ closed: true }, { version: 0 }, { along: 'direct', address: 'ch_a' }, { kind: 'topic', address: 'ch:web/a' }]) assert.deepEqual(labels(direct('a', 1, more)), []);
  assert.deepEqual(labels(undefined), []);
});

async function chat(t, { rows, home = false, last = '', more = {} }) {
  const harness = await createPreactHarness(t);
  const { createChatState } = await harness.importDashboardModule('js/chat-tab-state.js');
  const { createChatActions } = await harness.importDashboardModule('js/chat-tab-actions.js');
  const calls = [];
  const said = [];
  const of = (id) => rows.find((row) => row.id === id);
  const api = {
    channels: async () => rows.map((row) => ({ ...row })),
    history: async (id) => ({ channel: { ...of(id) }, posts: [], more: false }),
    openDirect: async (id) => { calls.push(`open ${id}`); of(id).closed = false; },
    closeDirect: async (id, seq) => { calls.push(`close ${id} ${seq}`); of(id).closed = true; },
    ...more,
  };
  const live = { isOpen: () => true, start() {}, stop() {} };
  const state = createChatState({ api, live, home, timers: { setTimeout: () => 0, clearTimeout() {} }, remember: { get: () => last, set() {} } });
  const actions = createChatActions({ api, state, notify: (...what) => said.push(what) });
  state.setShown(true);
  await settled();
  return { state, actions, calls, said, row: (id) => state.list.value.channels.find((one) => one.id === id) };
}

test('closing the open one shows what was open before; Undo and opening have it back', async (t) => {
  const { state, actions, calls, said, row } = await chat(t, { rows: [{ id: 'ch_web', kind: 'main', group: 'web', name: 'web', version: 1, last_seq: 1 }, direct('a', 1), direct('b', 2)], last: 'ch_web' });
  state.show({ channel: 'ch_a' });
  state.show({ channel: 'ch_b' });
  await settled();
  await actions.closeDirect(row('ch_a'));
  assert.equal(state.open.value.channel, 'ch_b', 'another one is closed: what is open stays');
  await actions.closeDirect(row('ch_b'));
  assert.equal(state.open.value.channel, 'ch_web', 'not the closed one that was open before it');
  assert.deepEqual(calls, ['open ch_a', 'open ch_b', 'close ch_a 4', 'close ch_b 4']);
  assert.equal(row('ch_b').closed, true);
  const [text, , { action }] = said.at(-1);
  assert.deepEqual([text, action.label], ['Closed b.', 'Undo']);
  await action.run();
  assert.equal(row('ch_b').closed, false);
  state.show({ channel: 'dm:agt_a' });
  await settled();
  assert.equal(state.open.value.channel, 'ch_a');
  assert.equal(row('ch_a').closed, false, 'by + and the agent, which gives its address');
});

test('two closed in quick succession stay closed', async (t) => {
  let answer;
  const held = new Promise((done) => { answer = done; });
  const { state, actions, calls, row } = await chat(t, { rows: [direct('a', 1), direct('b', 2)], more: { closeDirect: () => held } });
  state.show({ channel: 'ch_b' });
  state.show({ channel: 'ch_a' });
  const first = actions.closeDirect(row('ch_a'));
  assert.equal(state.open.value.channel, 'ch_b');
  const second = actions.closeDirect(row('ch_b'));
  assert.equal(state.open.value.channel, '', 'not the first one again');
  answer();
  await Promise.all([first, second]);
  assert.deepEqual(calls.filter((one) => one === 'open ch_a').length, 1);
});

test('one that was closed before it was read opens with the line above what is new', async (t) => {
  const rows = [direct('a', 1, { closed: true, read_seq: 2, version: 4 })];
  const posts = [1, 2, 3, 4].map((seq) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', body: `p${seq}`, created_at: hour(1) }));
  const { state } = await chat(t, { rows, more: {
    history: async () => ({ channel: { ...rows[0] }, posts, more: false }),
    openDirect: () => new Promise(() => {}), // slower than the posts
    read: async () => ({ ...rows[0], read_seq: 4 }),
  } });
  state.show({ channel: 'ch_a' });
  await settled();
  assert.deepEqual(state.fresh.value, { after: 2, upTo: 4 });
});

test('one that another window closes stays closed here, though it is open', async (t) => {
  const rows = [direct('a', 1)];
  const { state, calls, row } = await chat(t, { rows, last: 'ch_a' });
  assert.deepEqual(calls, ['open ch_a']);
  rows[0].closed = true;
  await state.refresh();
  await settled();
  assert.deepEqual(calls, ['open ch_a']);
  assert.equal(row('ch_a').closed, true);
});

test('the bare tab does not open a closed one, and the phone goes back to its list', async (t) => {
  const bare = await chat(t, { rows: [direct('a', 1, { closed: true })], last: 'ch_a' });
  assert.equal(bare.state.open.value.channel, '');
  assert.deepEqual(bare.calls, []);
  const phone = await chat(t, { rows: [direct('a', 1), direct('b', 1)], home: true });
  phone.state.show({ channel: 'ch_a' });
  phone.state.show({ channel: 'ch_b' });
  await phone.actions.closeDirect(phone.row('ch_b'));
  assert.equal(phone.state.open.value.channel, '');
});

const lead = (n, more = {}) => direct('lead', n, { id: `ch_${n}`, address: `dm:agt_${n}${n}${n}${n}${n}${n}${n}${n}${n}`, ...more });
const agent = (n, ...groups) => ({ agent_id: `agt_${n}${n}${n}${n}${n}${n}${n}${n}${n}`, title: 'lead', groups });
const shownAs = (rows) => rows.map(({ prefix, name }) => (prefix ? `${prefix}/${name}` : name));

test('agents of one name have the start of their group, those of one group their id', async (t) => {
  const { directRows, fullName } = await load(t);
  const agents = [agent(1, 'webshop'), agent(2, 'tclaude', 'tools'), agent(3, 'webshop')];
  const of = (...rows) => directRows([...rows, direct('ann', 9)], { snapshot: { agents } }).all;
  assert.deepEqual(shownAs(of(lead(1))), ['ann', 'lead']);
  assert.deepEqual(shownAs(of(lead(1), lead(2))), ['ann', 't/lead', 'w/lead']);
  assert.deepEqual(of(lead(1), lead(2)).map(fullName), ['ann', 'tclaude/lead (also in tools)', 'webshop/lead']);
  assert.deepEqual(shownAs(of(lead(1), lead(2, { closed: true }))), ['ann', 'lead'], 'a closed one does not count');
  assert.deepEqual(shownAs(of(lead(1), lead(3))), ['ann', 'lead · agt_11111111', 'lead · agt_33333333']);
  assert.deepEqual(shownAs(of(lead(1), lead(2), lead(3))), ['ann', 't/lead', 'w/lead · agt_11111111', 'w/lead · agt_33333333']);
  assert.deepEqual(shownAs(of(lead(1), lead(4))), ['ann', 'lead', 'w/lead'], 'one that is in no group any more');
});

test('what is found by a name has the groups beside it, and no prefix', async (t) => {
  const { jumpIn, jumpIndex } = await load(t, 'model');
  const agents = [agent(1, 'webshop'), agent(2, 'tclaude')];
  const found = jumpIn(jumpIndex({ channels: [lead(1), lead(2)], agents }), 'lead');
  assert.deepEqual(found.map(({ name, hint, channel }) => [name, hint, channel.prefix]), [['lead', 'tclaude', undefined], ['lead', 'webshop', undefined]]);
});

test('the top of a direct message says the groups, and one opens its channel', async (t) => {
  const harness = await createPreactHarness(t);
  const { DirectGroups } = await harness.importDashboardModule('js/chat-tab-direct.js');
  const opened = [];
  const mainOf = (group) => (group === 'tclaude' ? { id: 'ch_main' } : undefined);
  const draw = async (...groups) => (await harness.mount(harness.html`<${DirectGroups} channel=${lead(2)} snapshot=${{ agents: [agent(2, ...groups)] }} mainOf=${mainOf} onOpen=${(id) => opened.push(id)} />`)).container;
  const one = await draw('tclaude');
  assert.equal(one.textContent, 'tclaude');
  await harness.act(() => one.querySelector('button').click());
  assert.deepEqual(opened, ['ch_main']);
  const two = await draw('tclaude', 'tools');
  assert.equal(two.querySelector('.chat-direct-groups').title, 'In tclaude, tools');
  assert.equal(two.querySelectorAll('button').length, 1, 'a group without a channel is only said');
  assert.equal(two.querySelector('.chat-direct-more-groups').textContent, '+1');
  assert.equal((await draw()).textContent, '', 'in no group');
});

test('the phone says the groups first', async (t) => {
  const { channelFacts } = await load(t, 'panes');
  const said = (...groups) => channelFacts(lead(2), { agents: [agent(2, ...groups)] }, []).split(' · ')[0];
  assert.deepEqual([said('tclaude'), said('a', 'b'), said('a', 'b', 'c'), said()], ['tclaude', 'a, b', 'a +2', 'direct message']);
});

test('a Steward goes without its suffix, and the one that has the seat is marked', async (t) => {
  const { asInList, directRows, fullName } = await load(t);
  const dm = (name, n) => direct(name, 1, { id: `ch_${n}`, address: `dm:agt_${n}` });
  const now = dm('Stewie-c9a6bc94', 1);
  const snapshot = { agents: [], steward_active: 'agt_1', steward_roster: [{ agent_id: 'agt_1' }, { agent_id: 'agt_2' }] };
  const of = (...rows) => directRows(rows, { snapshot }).all.map((row) => [row.name, !!row.steward, fullName(row)]);
  assert.deepEqual(of(now, dm('fix-deadbeef', 3)), [['fix-deadbeef', false, 'fix-deadbeef'], ['Stewie', true, 'Stewie-c9a6bc94']]);
  assert.deepEqual(of(now, dm('Stewie-0011aabb', 2)).map(([name, seat]) => [name, seat]), [['Stewie · agt_1', true], ['Stewie · agt_2', false]], 'two that would be called the same');
  assert.deepEqual(of(now, dm('stewie', 4)).map(([name]) => name), ['Stewie · agt_1', 'stewie · agt_4']);
  assert.equal(asInList(now, [now], snapshot).name, 'Stewie');
  for (const name of ['Alfred', 'Mary-Ann the Second', 'steward', 'x-1234567']) assert.equal(of(dm(`${name}-c9a6bc94`, 1))[0][0], name, 'whatever it is called');
  assert.equal(of(dm('Mary-Ann', 1))[0][0], 'Mary-Ann', 'one without a suffix');
  assert.equal(of(dm('Stewie-c9a6bc94', 3))[0][0], 'Stewie-c9a6bc94', 'one that is no Steward');
  assert.equal(asInList(now, [now, dm('Stewie-0011aabb', 2)], snapshot).name, 'Stewie · agt_1', 'the top says the same as the list');
  const { jumpIn, jumpIndex } = await load(t, 'model');
  const index = jumpIndex({ channels: [now], agents: [{ agent_id: 'agt_2', title: 'Other-0011aabb' }], stewards: snapshot });
  assert.deepEqual(jumpIn(index, 'c9a6').map(({ name }) => name), ['Stewie'], 'its whole name finds it');
  assert.deepEqual(jumpIn(index, 'other').map(({ name }) => name), ['Other']);
  const both = jumpIndex({ channels: [now], agents: [{ agent_id: 'agt_1', title: now.name }, { agent_id: 'agt_2', title: 'Stewie-0011aabb' }], stewards: snapshot });
  assert.deepEqual(jumpIn(both, 'stew').map(({ name }) => name).sort(), ['Stewie · agt_1', 'Stewie · agt_2'], 'also when only one of them has a direct message');
  const [seat] = jumpIn(jumpIndex({ agents: [{ agent_id: 'agt_1', title: now.name }], stewards: snapshot }), 'stewie');
  assert.deepEqual([seat.name, seat.channel.steward], ['Stewie', true], 'the mark is there before the first message');
});
