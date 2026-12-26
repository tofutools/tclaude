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
