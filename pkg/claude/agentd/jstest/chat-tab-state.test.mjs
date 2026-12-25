import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

// A small chat on the other side: channels with a version, and posts.
function server() {
  const channels = new Map();
  const calls = [];
  const channel = (id) => {
    if (!channels.has(id)) channels.set(id, { id, kind: 'main', group: id, name: id, version: 0, posts: [] });
    return channels.get(id);
  };
  const view = ({ posts, ...rest }) => ({ ...rest });
  const page = (c, posts, { before, changedAfter }, size = 3) => {
    if (changedAfter !== undefined) {
      const changed = posts.filter((p) => p.version > changedAfter).sort((a, b) => a.version - b.version);
      const some = changed.slice(0, size);
      const more = changed.length > size;
      return { channel: view(c), posts: some.map((p) => ({ ...p })), more, next_changed_after: more ? some.at(-1).version : c.version };
    }
    const upTo = posts.filter((p) => before === undefined || p.seq < before);
    return { channel: view(c), posts: upTo.slice(-size).map((p) => ({ ...p })), more: upTo.length > size };
  };
  const fake = {
    calls,
    failing: false,
    post(id, body, thread = '') {
      const c = channel(id);
      c.version += 1;
      const p = { id: `po_${id}${c.posts.length + 1}`, seq: c.posts.length + 1, version: c.version, body, thread, author: 'agt_a', created_at: '2026-06-16T10:00:00Z' };
      c.posts.push(p);
      if (thread) Object.assign(c.posts.find((q) => q.id === thread), { version: c.version });
      return p;
    },
    edit(id, seq, body) { const c = channel(id); c.version += 1; Object.assign(c.posts[seq - 1], { body, version: c.version }); },
    version: (id) => channel(id).version,
    api: {
      channels: async () => { calls.push('channels'); if (fake.failing) throw new Error('down'); return [...channels.values()].map(view); },
      history: async (id, at) => { calls.push(`history ${JSON.stringify(at)}`); if (fake.failing) throw new Error('down'); const c = channel(id); return page(c, c.posts.filter((p) => !p.thread), at); },
      thread: async (root, at) => {
        const c = [...channels.values()].find((x) => x.posts.some((p) => p.id === root));
        return { ...page(c, c.posts.filter((p) => p.thread === root), at), first: { ...c.posts.find((p) => p.id === root) } };
      },
    },
  };
  return fake;
}

function clock() {
  let queue = [];
  return {
    setTimeout: (fn) => { const id = { fn }; queue.push(id); return id; },
    clearTimeout: (id) => { queue = queue.filter((x) => x !== id); },
    waiting: () => queue.length,
    fire: () => { const due = queue; queue = []; for (const { fn } of due) fn(); },
  };
}

// settled lets every request that is under way, and what it starts, finish.
const settled = async () => { for (let i = 0; i < 60; i += 1) await Promise.resolve(); };

async function setup(t, { liveOpen = true, last = '' } = {}) {
  const harness = await createPreactHarness(t);
  const { createChatState } = await harness.importDashboardModule('js/chat-tab-state.js');
  const chat = server();
  const timers = clock();
  const live = { open: liveOpen, running: false, isOpen: () => live.open && live.running, start: () => { live.running = true; }, stop: () => { live.running = false; } };
  const said = [];
  const state = createChatState({
    api: chat.api, live, timers, remember: { get: () => last, set: () => {} },
    announce: (location, correction) => said.push([location.selection, location.item || '', correction]),
  });
  return { chat, timers, live, said, state, bodies: (feed = state.channelFeed) => feed.value.view.value.posts.map((p) => p.body) };
}

test('the bare tab opens the channel from last time and corrects the address', async (t) => {
  const { chat, state, said, bodies } = await setup(t, { last: 'b' });
  chat.post('a', 'in a');
  chat.post('b', 'in b');
  state.setShown(true);
  await settled();
  assert.deepEqual(bodies(), ['in b']);
  assert.deepEqual(said, [['b', '', true]]);
});

test('a signal brings a new post, an edit and a reply count, without reading everything again', async (t) => {
  const { chat, state, bodies } = await setup(t);
  for (let i = 1; i <= 3; i += 1) chat.post('a', `p${i}`);
  state.setShown(true);
  await settled();
  chat.calls.length = 0;
  chat.edit('a', 2, 'p2 edited');
  chat.post('a', 'p4');
  state.changed({ versions: { a: chat.version('a') }, gone: [] });
  await settled();
  assert.deepEqual(bodies(), ['p1', 'p2 edited', 'p3', 'p4']);
  assert.deepEqual(chat.calls.filter((c) => c.startsWith('history')), ['history {"changedAfter":3}']);
});

test('more changes than fit a page are all read', async (t) => {
  const { chat, state, bodies } = await setup(t);
  chat.post('a', 'p1');
  state.setShown(true);
  await settled();
  for (let i = 2; i <= 9; i += 1) chat.post('a', `p${i}`);
  state.changed({ versions: { a: 9 }, gone: [] });
  await settled();
  assert.equal(bodies().length, 9);
});

test('without a live connection the channel list brings the same news', async (t) => {
  const { chat, state, timers, bodies } = await setup(t, { liveOpen: false });
  chat.post('a', 'p1');
  state.setShown(true);
  await settled();
  chat.post('a', 'p2');
  timers.fire();
  await settled();
  assert.deepEqual(bodies(), ['p1', 'p2']);
  chat.calls.length = 0;
  timers.fire();
  await settled();
  assert.deepEqual(chat.calls, ['channels'], 'nothing new reads no posts');
});

test('with a live connection nothing is asked for on the clock', async (t) => {
  const { chat, state, timers } = await setup(t);
  chat.post('a', 'p1');
  state.setShown(true);
  await settled();
  chat.calls.length = 0;
  timers.fire();
  await settled();
  assert.deepEqual(chat.calls, []);
});

test('older posts load on top, and a change in an older post still to load is left out', async (t) => {
  const { chat, state, bodies } = await setup(t);
  for (let i = 1; i <= 7; i += 1) chat.post('a', `p${i}`);
  state.setShown(true);
  await settled();
  assert.deepEqual(bodies(), ['p5', 'p6', 'p7']);
  chat.edit('a', 1, 'p1 edited');
  state.changed({ versions: { a: chat.version('a') }, gone: [] });
  await settled();
  assert.deepEqual(bodies(), ['p5', 'p6', 'p7']);
  await state.channelFeed.value.loadOlder();
  await state.channelFeed.value.loadOlder();
  assert.deepEqual(bodies(), ['p1 edited', 'p2', 'p3', 'p4', 'p5', 'p6', 'p7']);
  assert.equal(state.channelFeed.value.view.value.older, false);
});

test('a failed older page is no lasting error', async (t) => {
  const { chat, state, timers, bodies } = await setup(t);
  for (let i = 1; i <= 5; i += 1) chat.post('a', `p${i}`);
  state.setShown(true);
  await settled();
  chat.failing = true;
  await state.channelFeed.value.loadOlder();
  assert.equal(state.channelFeed.value.view.value.error.message, 'down');
  chat.failing = false;
  timers.fire();
  await settled();
  assert.equal(state.channelFeed.value.view.value.error, null);
  await state.channelFeed.value.loadOlder();
  assert.equal(bodies().length, 5);
});

test('a change that overtakes an older page is not lost under it', async (t) => {
  const { chat, state, bodies } = await setup(t);
  for (let i = 1; i <= 5; i += 1) chat.post('a', `p${i}`);
  const history = chat.api.history;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  chat.api.history = async (id, at) => { const answer = await history(id, at); if (at.before) await held; return answer; };
  state.setShown(true);
  await settled();
  const older = state.channelFeed.value.loadOlder();
  await settled();
  chat.edit('a', 1, 'p1 edited');
  state.changed({ versions: { a: chat.version('a') }, gone: [] });
  await settled();
  release();
  await older;
  assert.deepEqual(bodies(), ['p1 edited', 'p2', 'p3', 'p4', 'p5']);
});

test('the list alone has an address, so Back returns to it', async (t) => {
  const { chat, state, said } = await setup(t);
  chat.post('a', 'in a');
  state.setShown(true);
  await settled();
  state.leave();
  assert.deepEqual(said.at(-1), ['list', '', false]);
  assert.deepEqual(state.location.value, { tab: 'chat', selection: 'list' });
  state.show({ channel: 'a' });
  const steps = said.length;
  state.restore({ tab: 'chat', selection: 'list' });
  await settled();
  assert.equal(state.open.value.channel, '');
  assert.equal(said.length, steps, 'and corrects nothing');
  state.restore({ tab: 'chat' });
  assert.equal(state.open.value.channel, '', 'nor does the bare tab leave the list by itself');
});

test('a thread opens beside its channel and follows it', async (t) => {
  const { chat, state, said, bodies } = await setup(t);
  const root = chat.post('a', 'question');
  state.setShown(true);
  await settled();
  state.show({ channel: 'a', thread: root.id });
  await settled();
  const channel = state.channelFeed.value;
  assert.deepEqual(said.at(-1), ['a', root.id, false]);
  chat.post('a', 'answer', root.id);
  state.changed({ versions: { a: chat.version('a') }, gone: [] });
  await settled();
  assert.deepEqual(bodies(state.threadFeed), ['answer']);
  assert.deepEqual(bodies(), ['question'], 'a reply does not show in the channel itself');
  assert.equal(state.channelFeed.value, channel, 'the channel beside it stays as it was');
});

test('an answer for a channel that was left does not show in the next', async (t) => {
  const { chat, state, bodies } = await setup(t);
  chat.post('a', 'in a');
  chat.post('b', 'in b');
  state.setShown(true);
  state.show({ channel: 'a' });
  state.show({ channel: 'b' });
  await settled();
  assert.deepEqual(bodies(), ['in b']);
});

test('what failed is tried again on the clock, and what was loaded stays', async (t) => {
  const { chat, state, timers, bodies } = await setup(t);
  chat.post('a', 'p1');
  state.setShown(true);
  await settled();
  chat.failing = true;
  chat.post('a', 'p2');
  state.changed({ versions: { a: 2 }, gone: [] });
  await settled();
  assert.deepEqual(bodies(), ['p1']);
  assert.equal(state.channelFeed.value.view.value.error.message, 'down');
  chat.failing = false;
  timers.fire();
  await settled();
  assert.deepEqual(bodies(), ['p1', 'p2']);
  assert.equal(state.channelFeed.value.view.value.error, null);
  assert.equal(state.list.value.error, null);
});

test('a hidden tab asks for nothing', async (t) => {
  const { chat, state, timers, live } = await setup(t, { liveOpen: false });
  chat.post('a', 'p1');
  state.setShown(true);
  await settled();
  state.setShown(false);
  assert.equal(timers.waiting(), 0);
  assert.equal(live.running, false);
});

test('a link opens its channel and thread without a new step in the history', async (t) => {
  const { chat, state, said } = await setup(t);
  const root = chat.post('a', 'question');
  state.restore({ tab: 'chat', selection: 'a', item: root.id });
  state.setShown(true);
  await settled();
  assert.deepEqual(state.open.value, { channel: 'a', thread: root.id });
  assert.deepEqual(said, []);
  assert.equal(state.threadFeed.value.view.value.first.body, 'question');
});

test('the live connection comes back by itself, and stays away once stopped', async (t) => {
  const harness = await createPreactHarness(t);
  const { createChatLive } = await harness.importDashboardModule('js/chat-tab-live.js');
  const sockets = [];
  class Socket { constructor(url) { this.url = url; sockets.push(this); } close() { this.closed = true; } }
  const timers = clock();
  const heard = [];
  const live = createChatLive({ win: { location: { protocol: 'https:', host: 'box:1' } }, WebSocketCtor: Socket, timers, onChange: (c) => heard.push(c) });
  live.start();
  assert.equal(sockets[0].url, 'wss://box:1/api/chat/live');
  assert.equal(live.isOpen(), false);
  sockets[0].onopen();
  sockets[0].onmessage({ data: '{"type":"changed","channels":{"ch_1":4}}' });
  sockets[0].onmessage({ data: 'not json' });
  assert.deepEqual(heard, [{ versions: { ch_1: 4 }, gone: [] }]);
  sockets[0].onclose();
  assert.equal(live.isOpen(), false);
  timers.fire();
  assert.equal(sockets.length, 2);
  live.stop();
  assert.equal(sockets[1].closed, true);
  sockets[1].onclose();
  assert.equal(timers.waiting(), 0);
});

test('the page of what waits is read again with no version raised, and tells its own failure', async (t) => {
  const { chat, state } = await setup(t);
  let rows = [];
  let down = true;
  chat.api.waiting = async () => { if (down) throw new Error('down'); return { rows, more: false }; };
  chat.failing = true;
  state.show({ page: 'waiting' });
  state.setShown(true);
  await settled();
  assert.equal(state.waiting.value.phase, 'error', 'also when the channels cannot be read');
  chat.failing = down = false;
  await state.refresh();
  assert.deepEqual([state.waiting.value.phase, state.waiting.value.rows], ['ready', []]);
  // A group was unarchived: its question is back, and no channel has news.
  rows = [{ thread: 'po_a1' }];
  await state.refresh();
  assert.deepEqual(state.waiting.value.rows, rows);
  assert.equal(state.open.value.channel, '', 'no channel opens in its place');
});

test('what is open and in view is told as read, once, and a hidden tab reads nothing', async (t) => {
  const { chat, state } = await setup(t);
  const row = { id: 'a', kind: 'main', group: 'a', name: 'a', version: 1, last_seq: 4, read_seq: 1, unread: { posts: 3, named: 1 } };
  const first = { id: 'po_a1', seq: 1, version: 1, body: 'x', created_at: '2026-06-16T10:00:00Z' };
  const told = [];
  let down = true;
  Object.assign(chat.api, {
    channels: async () => [{ ...row }],
    history: async () => ({ channel: { ...row }, posts: [first], more: false }),
    thread: async () => ({ channel: { ...row }, first, posts: [{ ...first, id: 'po_a4', seq: 4, thread: 'po_a1' }], more: false }),
    read: async (what) => {
      if (down) throw new Error('down');
      told.push(what);
      if (what.seq) Object.assign(row, { read_seq: what.seq, unread: { posts: 0, named: 1 } });
      else delete row.unread;
      return { ...row };
    },
  });
  await state.refresh();
  state.show({ channel: 'a' });
  await settled();
  assert.deepEqual(told, [], 'the tab is not in view');
  state.setShown(true);
  await settled();
  down = false;
  await state.refresh();
  await settled();
  assert.deepEqual(told, [{ channel: 'a', seq: 4 }], 'told again after a failure');
  assert.deepEqual(state.list.value.channels[0].unread, { posts: 0, named: 1 });
  state.show({ channel: 'a', thread: 'po_a1' });
  await settled();
  await state.refresh();
  await settled();
  assert.deepEqual(told.slice(1), [{ post: 'po_a4' }]);
  assert.equal(state.list.value.channels[0].unread, undefined);
});
