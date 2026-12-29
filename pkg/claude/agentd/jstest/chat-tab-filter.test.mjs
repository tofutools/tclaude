// js/chat-tab-filter.js: the filter at the top of a channel, and what the state does with it.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

const load = async (t, file) => (await createPreactHarness(t)).importDashboardModule(`js/${file}.js`);
const settle = async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); };

test('a filter goes into the address and comes back, and the daemon gets whole days', async (t) => {
  const { filterItem, filterParams, readFilter } = await load(t, 'chat-tab-filter');
  const filter = { q: 'a & b', by: 'agt_1', from: '2026-12-21', to: '2026-12-24', open: true, mine: true, files: true, later: true, done: 0, last: 0 };
  assert.deepEqual(readFilter(filterItem(filter)), filter);
  assert.equal(filterItem(readFilter('')), '');
  const params = filterParams(filterItem(filter), 7);
  assert.equal(params.from_time, new Date(2026, 11, 21).toISOString());
  assert.equal(params.to_time, new Date(2026, 11, 25).toISOString(), 'the last day is in it');
  assert.deepEqual([params.q, params.by, params.open, params.files, params.for_me, params.new_after], ['a & b', 'agt_1', 1, 1, 1, 7]);
  assert.deepEqual(filterParams(''), {});
});

test('days stand as numbers in the address and count from when the channel is loaded', async (t) => {
  const { filterItem, filterParams, filterParts, readFilter } = await load(t, 'chat-tab-filter');
  const now = new Date(2026, 11, 27, 15, 30).getTime();
  const item = filterItem({ done: 7, last: 14 });
  assert.equal(item, 'done=7&last=14');
  assert.deepEqual(filterParams(item, null, now), { from_time: new Date(2026, 11, 14).toISOString(), done_since: new Date(2026, 11, 20, 15, 30).toISOString() }, 'today and 13 days before it');
  assert.equal(filterParams('last=1', null, now).from_time, new Date(2026, 11, 27).toISOString());
  assert.deepEqual(filterParts(item), ['done hidden after 7 days', 'last 14 days']);
  assert.deepEqual(filterParts('done=1&last=1'), ['done hidden after 1 day', 'today']);
  for (const wrong of ['0', '-3', '1.5', 'week', '366', '1000', '']) assert.equal(filterItem(readFilter(`done=${wrong}&last=${wrong}`)), '', wrong);
  assert.equal(filterItem(readFilter('open=1&done=7')), 'open=1');
  assert.equal(filterItem(readFilter('from=2026-12-01&last=7')), 'last=7');
});

test('what is remembered of done threads: all of them as before, or after some days', async (t) => {
  const { createClosed, rowStays } = await load(t, 'chat-tab-filter');
  const kept = { ch_old: 1, ch_odd: '1000d' };
  const closed = createClosed({ getItem: () => JSON.stringify(kept), mergeItem: (key, patch) => { assert.equal(key, 'tclaude.dash.chat.noclosed'); Object.assign(kept, patch); } });
  assert.equal(closed.get('ch_old'), 'open=1');
  assert.equal(closed.get('ch_none'), '');
  closed.set('ch_a', 'q=x&done=1');
  assert.equal(kept.ch_a, '1d');
  assert.equal(closed.get('ch_a'), 'done=1', 'one day is not all');
  closed.set('ch_a', 'open=1');
  assert.equal(kept.ch_a, 1);
  closed.set('ch_a', '');
  assert.equal(kept.ch_a, null);
  assert.deepEqual(['', 'open=1', 'done=7', 'done=7&last=7', 'last=7'].map(rowStays), [false, false, false, true, true]);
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
    closedIn: { get: (id) => closed[id] || '', set: (id, item) => { closed[id] = item; } },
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
  assert.equal(closed.ch_a, 'open=1');
  state.show({ channel: 'ch_b' });
  assert.equal(state.filter.value, '');
  state.show({ channel: 'ch_a' });
  assert.equal(state.filter.value, 'open=1');
  state.show({ channel: 'ch_b' });
  state.show({ channel: 'ch_a', at: { post: 'po_2', seq: 2 } });
  assert.equal(state.filter.value, '', 'a hit that may not fit is shown');
  assert.equal(closed.ch_a, 'open=1');
});

test('done threads stay hidden after some days in that channel, and the days end when it is left', async (t) => {
  const { state, asked, closed, said } = await chat(t);
  state.show({ channel: 'ch_a' });
  state.setFilter('done=7&last=14');
  assert.equal(closed.ch_a, 'done=7');
  await settle();
  assert.deepEqual(Object.keys(asked.at(-1)[1]), ['from_time', 'done_since']);
  state.show({ channel: 'ch_b' });
  state.show({ channel: 'ch_a' });
  assert.equal(state.filter.value, 'done=7');
  state.restore({ tab: 'chat', selection: 'ch_b', params: { filter: 'done=1000' } });
  assert.equal(state.filter.value, '');
  assert.deepEqual(said.at(-1), ['', true], 'the address is put right');
});

test('a thread beside it keeps the filter, and a link brings its own', async (t) => {
  const { state } = await chat(t, { closed: { ch_a: 'open=1' } });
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
  const { state, closed } = await chat(t, { closed: { ch_a: 'open=1' } });
  state.show({ channel: 'ch_b' });
  state.show({ channel: 'ch_a', at: { post: 'po_2', seq: 2 } });
  state.setFilter('files=1');
  assert.equal(closed.ch_a, 'open=1');
  state.restore({ tab: 'chat', selection: 'ch_a', params: { filter: 'q=y' } });
  assert.equal(closed.ch_a, 'open=1');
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

// What useFilter gives the row, with the menus open.
const rowFilter = (more) => ({ item: '', open: true, searching: true, asked: { current: false }, people: [], onWords: more.onFilter, onToggle() {}, onSearch() {}, ...more });

test('a switch right after typing keeps both, and a half typed year asks for nothing', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  const { ChannelSearch } = await harness.importDashboardModule('js/chat-tab-search-row.js');
  const { h } = harness.preact;
  const said = [];
  let item = '';
  const mounted = await harness.mount(h(ChannelSearch, { filter: rowFilter({ item, onFilter: (next) => { item = next; said.push(next); } }), channel: { address: 'ch:g/a', name: 'a' } }));
  const { container } = mounted;
  const type = async (name, value, event) => {
    const field = container.querySelector(`[name="${name}"]`);
    field.value = value;
    await harness.act(() => field.dispatchEvent(new harness.window.Event(event, { bubbles: true })));
  };
  await type('chat-filter-words', 'violet', 'input');
  const pick = async (menu, label) => {
    await harness.act(() => container.querySelector(`[data-choice="${menu}"]`).click());
    await harness.act(() => [...container.querySelectorAll('[role="menuitemradio"]')].find((one) => one.textContent.endsWith(label)).click());
  };
  await pick('chat-filter-done', 'Hide done threads');
  await pass(350);
  assert.deepEqual(said, ['q=violet&open=1']);
  await pick('chat-filter-last', 'From … to …');
  await type('chat-filter-from', '0002-12-01', 'change');
  assert.equal(said.length, 1);
  await type('chat-filter-from', '2026-12-01', 'change');
  assert.match(said.at(-1), /from=2026-12-01/);
});

test('the two menus set one choice each, also a number of one’s own', async (t) => {
  const harness = await createPreactHarness(t);
  const { ChannelSearch } = await harness.importDashboardModule('js/chat-tab-search-row.js');
  const { h } = harness.preact;
  let item = '';
  const row = () => h(ChannelSearch, { filter: rowFilter({ item, onFilter: (next) => { item = next; } }), channel: { address: 'ch:g/a', name: 'a' } });
  const mounted = await harness.mount(row());
  const { container } = mounted;
  const button = (name) => container.querySelector(`[data-choice="chat-filter-${name}"]`);
  const says = (name) => button(name).textContent.replace('▾', '');
  const open = (name) => harness.act(() => button(name).click());
  const items = () => [...container.querySelectorAll('[role="menuitemradio"]')];
  const pick = async (label) => { await harness.act(() => items().find((one) => one.textContent.endsWith(label)).click()); await mounted.rerender(row()); };
  const field = () => container.querySelector('.chat-pick-own input');
  const type = async (value) => { field().value = value; await harness.act(() => field().dispatchEvent(new harness.window.Event('input', { bubbles: true }))); };
  const key = async (name, on = field()) => { await harness.act(() => on.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: name }))); await mounted.rerender(row()); };
  assert.deepEqual([says('done'), says('last')], ['Done shown', 'Any day']);

  await open('done');
  assert.deepEqual(items().map((one) => one.textContent), ['✓Show done threads', 'Hide done threads', '1 day', '3 days', '7 days', '30 days']);
  await pick('7 days');
  assert.equal(item, 'done=7');
  assert.equal(says('done'), 'Done hidden after 7 days');
  assert.ok(button('done').classList.contains('active'));
  assert.equal(container.querySelector('[role="menu"]'), null);

  await open('last');
  await type('14');
  await key('Enter');
  assert.equal(item, 'done=7&last=14', 'each does its own');
  assert.equal(says('last'), 'Last 14 days');
  await open('last');
  assert.equal(field().value, '14');
  for (const wrong of ['0', 'abc', '1000', '366']) {
    await type(wrong);
    await key('Enter');
    assert.equal(field().getAttribute('aria-invalid'), 'true', wrong);
    assert.equal(item, 'done=7&last=14');
  }
  await type('20');
  await key('Escape');
  assert.equal(container.querySelector('[role="menu"]'), null);
  assert.equal(item, 'done=7&last=14', 'Escape leaves it as it was');
  await open('last');
  await type('20');
  await harness.act(() => harness.document.body.dispatchEvent(new harness.window.Event('pointerdown', { bubbles: true })));
  await mounted.rerender(row());
  assert.equal(item, 'done=7&last=20', 'leaving it sets it');

  await open('last');
  await pick('From … to …');
  assert.equal(item, 'done=7');
  assert.ok(container.querySelector('[name="chat-filter-from"]'));
  await open('last');
  await pick('Today');
  assert.equal(item, 'done=7&last=1');
  assert.equal(container.querySelector('[name="chat-filter-from"]'), null);
  await open('done');
  await pick('Hide done threads');
  assert.equal(item, 'open=1&last=1');
  await open('done');
  await pick('Show done threads');
  assert.equal(item, 'last=1');
});
