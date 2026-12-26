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
  const api = {
    channels: async () => [row('ch_a'), row('ch_b')],
    history: async (channel, at, filter = {}) => {
      asked.push([channel, filter]);
      if (at.changedAfter !== undefined) return { channel: { ...row(channel), version: 6 }, next_changed_after: 6, ...changes };
      const fit = [1, 2, 3, 4, 5, 6].filter((seq) => (!filter.open || seq !== 2) && (!filter.q || seq < 5));
      return { channel: row(channel), posts: fit.map(post), more: false, ...(Object.keys(filter).length ? { filter: { matched: fit.length, total: 6, ...(filter.q ? { hidden_new: 2, hidden_new_from: 5 } : {}) } } : {}) };
    },
    thread: async () => ({ first: { ...post(9), author: 'operator' }, posts: [], channel: row('ch_a') }),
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
  return { state, asked, reads, said, closed, ids, change: (next) => { changes = next; } };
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
  const { state, ids, change } = await chat(t);
  state.show({ channel: 'ch_a', filter: 'open=1' });
  await settle();
  await state.showOwn('po_9');
  assert.deepEqual(ids(), [1, 3, 4, 5, 6, 9]);
  change({ posts: [], gone: ['po_3', 'po_9'], filter: { matched: 4, total: 7 } });
  state.changed({ versions: { ch_a: 6 }, gone: [] });
  await settle();
  assert.deepEqual(ids(), [1, 4, 5, 6, 9]);
  assert.equal(state.channelFeed.value.view.value.filter.matched, 4);
});
