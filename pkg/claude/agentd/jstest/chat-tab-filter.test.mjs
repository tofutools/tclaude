// js/chat-tab-filter.js: the filter at the top of a channel, and what the state does with it.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const load = async (t, file) => (await createPreactHarness(t)).importDashboardModule(`js/${file}.js`);
const settle = async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); };

test('a filter goes into the address and comes back, and the daemon gets whole days', async (t) => {
  const { filterItem, filterParams, readFilter } = await load(t, 'chat-tab-filter');
  const filter = { q: 'a & b', by: 'agt_1', from: '2026-12-21', to: '2026-12-24', open: true, mine: true, files: true };
  assert.deepEqual(readFilter(filterItem(filter)), filter);
  assert.equal(filterItem(readFilter('')), '');
  const params = filterParams(filterItem(filter), 7);
  assert.equal(params.from_time, new Date(2026, 11, 21).toISOString());
  assert.equal(params.to_time, new Date(2026, 11, 25).toISOString(), 'the last day is in it');
  assert.deepEqual([params.q, params.by, params.open, params.files, params.for_me, params.new_after], ['a & b', 'agt_1', 1, 1, 1, 7]);
  assert.deepEqual(filterParams(''), {});
});

test('the address of a channel carries its filter, and other tabs do not take it', async (t) => {
  const { toPath, toQuery, fromPath } = await load(t, 'nav-history-core');
  const { chatLocation } = await load(t, 'chat-tab-model');
  const at = chatLocation('ch_1', 'po_1', 'q=x&open=1');
  assert.deepEqual(fromPath(toPath(at), `?${toQuery(at)}`), at);
  assert.equal(fromPath('/groups', '?filter=q%3Dx').params, undefined);
});

// A daemon with one channel: posts 1 to 6, of which 2 is a closed thread.
async function chat(t, { closed = {}, first = null } = {}) {
  const { createChatState } = await load(t, 'chat-tab-state');
  const row = (id) => ({ id, name: id, kind: 'topic', address: `ch:g/${id}`, version: 5, last_seq: 6, read_seq: 3, unread: { posts: 3, named: 0 } });
  const asked = [];
  const reads = [];
  const said = [];
  const post = (seq) => ({ id: `po_${seq}`, seq, author: 'agt_1', body: `post ${seq}`, version: 1, created_at: '2026-12-26T08:00:00Z' });
  let changes = null;
  let own = { done: false };
  let rows = [row('ch_a'), row('ch_b')];
  const api = {
    channels: async () => rows,
    history: async (channel, at, filter = {}) => {
      asked.push([channel, filter]);
      if (at.changedAfter !== undefined) return { channel: { ...row(channel), version: at.changedAfter + 1 }, next_changed_after: at.changedAfter + 1, ...changes };
      const fit = [1, 2, 3, 4, 5, 6].filter((seq) => (!filter.open || seq !== 2) && (!filter.q || seq < 5));
      return { channel: row(channel), posts: fit.map(post), more: false, ...(Object.keys(filter).length ? { filter: { matched: fit.length, total: 6, ...(filter.q ? { hidden_new: 2, hidden_new_from: 5 } : {}) } } : {}) };
    },
    thread: async (id, at = {}) => { asked.push([id, at]); return { first: { ...post(9), author: 'operator', version: 7, state: own }, posts: [], channel: row('ch_a') }; },
    read: async (what) => { reads.push(what); return { ...row(what.channel), read_seq: what.seq }; },
  };
  const state = createChatState({
    api, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} },
    announce: (location, correction) => said.push([location.params?.filter || '', !!correction]),
    closedIn: { has: (id) => !!closed[id], set: (id, on) => { closed[id] = on; } },
  });
  if (first) state.restore(first);
  state.setShown(true);
  await settle();
  const ids = () => state.channelFeed.value.view.value.posts.map(({ seq }) => seq);
  return { state, asked, reads, said, closed, ids, change: (next) => { changes = next; }, answer: (next) => { own = next; }, list: (next) => { rows = next.map((one) => ({ ...row(one.id), ...one })); } };
}

test('what a filter hides is not told as read', async (t) => {
  const { state, reads, ids } = await chat(t, { first: { tab: 'chat', selection: 'ch_a', params: { filter: 'q=x' } } });
  state.seen();
  await settle();
  assert.deepEqual(ids(), [1, 2, 3, 4]);
  assert.equal(state.readTo(), 4, 'also when something is written');
  assert.deepEqual(reads.filter(({ channel }) => channel === 'ch_a').at(-1), { channel: 'ch_a', seq: 4 });
});

test('closed threads stay hidden in that channel; the rest ends when it is left', async (t) => {
  const { state, closed, said, ids } = await chat(t);
  state.show({ channel: 'ch_a' });
  await settle();
  state.setFilter('q=x&open=1');
  await settle();
  assert.deepEqual(said.at(-1), ['q=x&open=1', true], 'no step for Back');
  assert.deepEqual(ids(), [1, 3, 4]);
  assert.equal(closed.ch_a, true);
  state.show({ channel: 'ch_b' });
  assert.equal(state.filter.value, '');
  state.show({ channel: 'ch_a' });
  assert.equal(state.filter.value, 'open=1');
  state.show({ channel: 'ch_b' });
  state.show({ channel: 'ch_a', at: { post: 'po_2', seq: 2 } });
  assert.equal(state.filter.value, '', 'a hit that may not fit is shown');
  assert.equal(closed.ch_a, true);
});

test('a thread beside it keeps the filter, and a link brings its own', async (t) => {
  const { state } = await chat(t, { closed: { ch_a: true } });
  state.restore({ tab: 'chat', selection: 'ch_a', params: { filter: 'files=1' } });
  assert.equal(state.filter.value, 'files=1');
  state.show({ channel: 'ch_a', thread: 'po_1' });
  assert.equal(state.filter.value, 'files=1');
  assert.equal(state.location.value.params.filter, 'files=1');
});

test('what does not fit any more goes, and the operator’s own new post stays', async (t) => {
  const { state, ids, change, answer } = await chat(t);
  state.show({ channel: 'ch_a', filter: 'open=1' });
  await settle();
  await state.showOwn('po_9');
  assert.deepEqual(ids(), [1, 3, 4, 5, 6, 9]);
  change({ posts: [], gone: ['po_3', 'po_9'], filter: { matched: 4, total: 7 } });
  state.changed({ versions: { ch_a: 6 }, gone: [] });
  await settle();
  assert.deepEqual(ids(), [1, 4, 5, 6, 9]);
  assert.equal(state.channelFeed.value.view.value.filter.matched, 4);
  // It shows its answers, and goes when it is done and those are hidden.
  answer({ replies: 1 });
  state.changed({ versions: { ch_a: 7 }, gone: [] });
  await settle();
  assert.equal(state.channelFeed.value.view.value.posts.at(-1).state.replies, 1);
  answer({ replies: 1, done: true });
  state.changed({ versions: { ch_a: 8 }, gone: [] });
  await settle();
  assert.deepEqual(ids(), [1, 4, 5, 6]);
});

test('what is new is asked for from where the channel was read, also from a link', async (t) => {
  const { asked } = await chat(t, { first: { tab: 'chat', selection: 'ch_a', params: { filter: 'mine=1' } } });
  const [, filter] = asked.find(([id]) => id === 'ch_a');
  assert.deepEqual(filter, { for_me: 1, new_after: 3 });
});

test('what is sent from a channel that was left is not measured by another one', async (t) => {
  const { state, ids } = await chat(t, { first: { tab: 'chat', selection: 'ch_a', params: { filter: 'q=x' } } });
  assert.equal(state.readTo('ch_a'), 4);
  assert.equal(state.readTo('ch_b'), undefined);
  await state.showOwn('po_9', 'ch_b');
  assert.deepEqual(ids(), [1, 2, 3, 4]);
});

test('a link and a hit leave alone what is remembered of done threads', async (t) => {
  const { state, closed } = await chat(t, { closed: { ch_a: true } });
  state.show({ channel: 'ch_b' });
  state.show({ channel: 'ch_a', at: { post: 'po_2', seq: 2 } });
  state.setFilter('files=1');
  assert.equal(closed.ch_a, true);
  state.restore({ tab: 'chat', selection: 'ch_a', params: { filter: 'q=y' } });
  assert.equal(closed.ch_a, true);
});

test('hidden answers that were read elsewhere are counted anew', async (t) => {
  const { state, asked, change, list } = await chat(t, { first: { tab: 'chat', selection: 'ch_a', params: { filter: 'q=x' } } });
  change({ posts: [], filter: { matched: 4, total: 6 } });
  const before = asked.length;
  list([{ id: 'ch_a', read_seq: 6, unread: null }, { id: 'ch_b' }]);
  await state.refresh();
  await settle();
  assert.ok(asked.length > before);
  assert.equal(state.channelFeed.value.view.value.filter.hidden_new, undefined);
});

test('a found answer is gone to in a thread that is open already', async (t) => {
  const { state, asked } = await chat(t);
  state.show({ channel: 'ch_a', thread: 'po_1' });
  await settle();
  state.show({ channel: 'ch_a', thread: 'po_1', at: { post: 'po_4', seq: 4 } });
  await settle();
  assert.equal(state.focus.value.post, 'po_4');
  assert.deepEqual(asked.at(-1), ['po_1', { around: 4 }]);
});

test('the answer that was found stays with a reaction, and follows a change of the answer', async (t) => {
  const { createFeed } = await load(t, 'chat-tab-feed');
  const post = (found) => ({ id: 'po_1', seq: 1, version: 5, ...(found ? { found: { post: found } } : {}) });
  let version = 5;
  const feed = createFeed(async (at) => ({ channel: { version }, posts: [post(at.changedAfter === undefined ? 'a' : 'b')], filter: {}, next_changed_after: version }));
  await feed.sync();
  feed.take({ ...post(''), version: 6 });
  const found = () => feed.view.value.posts[0].found.post;
  assert.equal(found(), 'a');
  const other = createFeed(async (at) => ({ channel: { version }, posts: [post(at.changedAfter === undefined ? 'a' : 'b')], filter: {}, next_changed_after: version }));
  version = 5;
  await other.sync();
  version = 6;
  await other.sync(6);
  assert.equal(other.view.value.posts[0].found.post, 'b');
});

test('a switch right after typing keeps both, and a half typed year asks for nothing', async (t) => {
  const harness = await createPreactHarness(t);
  const { FilterRow } = await harness.importDashboardModule('js/chat-tab-filter.js');
  const { h } = harness.preact;
  const said = [];
  let item = '';
  const mounted = await harness.mount(h(FilterRow, { item, channel: { address: 'ch:g/a' }, onFilter: (next) => { item = next; said.push(next); } }));
  const { container } = mounted;
  const type = async (name, value, event) => {
    const field = container.querySelector(`[name="${name}"]`);
    field.value = value;
    await harness.act(() => field.dispatchEvent(new harness.window.Event(event, { bubbles: true })));
  };
  await type('chat-filter-words', 'violet', 'input');
  await harness.act(() => [...container.querySelectorAll('button')].find((one) => one.textContent === 'Hide done').click());
  await new Promise((done) => { setTimeout(done, 350); });
  assert.deepEqual(said, ['q=violet&open=1']);
  await harness.act(() => [...container.querySelectorAll('button')].find((one) => one.textContent === 'Any day').click());
  await type('chat-filter-from', '0002-12-01', 'change');
  assert.equal(said.length, 1);
  await type('chat-filter-from', '2026-12-01', 'change');
  assert.match(said.at(-1), /from=2026-12-01/);
});
