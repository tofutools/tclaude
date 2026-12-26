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
  const page = (c, posts, { before, after, around, changedAfter }, size = 3) => {
    if (changedAfter !== undefined) {
      const changed = posts.filter((p) => p.version > changedAfter).sort((a, b) => a.version - b.version);
      const some = changed.slice(0, size);
      const more = changed.length > size;
      return { channel: view(c), posts: some.map((p) => ({ ...p })), more, next_changed_after: more ? some.at(-1).version : c.version };
    }
    if (after !== undefined || around !== undefined) {
      const from = after !== undefined ? posts.findIndex((p) => p.seq > after) : Math.max(0, posts.findIndex((p) => p.seq >= around) - 1);
      const some = from < 0 ? [] : posts.slice(from, from + size);
      return { channel: view(c), posts: some.map((p) => ({ ...p })), older: from > 0, newer: from >= 0 && from + size < posts.length };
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

// page is a window with the focus, in which the mouse moves.
function page() {
  const heard = {};
  const win = { addEventListener: (type, run) => { heard[type] = run; }, removeEventListener() {} };
  const doc = { visibilityState: 'visible', hasFocus: () => true, addEventListener() {}, removeEventListener() {} };
  let x = 0;
  const move = () => { for (let i = 0; i < 2; i += 1) heard.pointermove({ type: 'pointermove', screenX: x += 1, screenY: 1 }); };
  return { win, doc, move };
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
  return { harness, chat, timers, live, said, state, bodies: (feed = state.channelFeed) => feed.value.view.value.posts.map((p) => p.body) };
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
  assert.deepEqual(heard, [{ versions: { ch_1: 4 }, gone: [], tasks: [], allTasks: false }]);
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

// marks is a chat whose daemon keeps what was read, for channels a and b.
async function marks(t) {
  const all = await setup(t);
  const { chat } = all;
  const read = { a: 0, b: 0 };
  const told = [];
  const control = { down: false };
  const row = (c) => ({ ...c, last_seq: c.version, read_seq: read[c.id], ...(c.version > read[c.id] ? { unread: { posts: c.version - read[c.id], named: 0 } } : {}) });
  const { channels, history, thread } = chat.api;
  const its = (get) => async (id, at) => { const answer = await get(id, at); return { ...answer, channel: row(answer.channel) }; };
  Object.assign(chat.api, {
    channels: async () => (await channels()).map(row),
    history: its(history), thread: its(thread),
    read: async (what) => {
      told.push(what.post || `${what.channel} ${what.seq}`);
      if (control.down) throw new Error('down');
      if (what.seq) read[what.channel] = what.seq;
      return row((await channels()).find((c) => c.id === (what.channel || 'a')));
    },
  });
  const news = async (id, thread) => { const post = chat.post(id, 'x', thread); all.state.changed({ versions: { [id]: chat.version(id) }, gone: [] }); await settled(); return post; };
  return { ...all, told, control, news };
}

test('a channel that a thread covers is not read, until it shows again', async (t) => {
  const { state, told, news } = await marks(t);
  const root = await news('a');
  await news('a', root.id);
  state.narrow.value = true;
  state.show({ channel: 'a', thread: root.id });
  state.setShown(true);
  await settled();
  await news('a');
  assert.deepEqual(told, ['po_a2'], 'the thread only');
  state.show({ channel: 'a' });
  await settled();
  assert.deepEqual(told, ['po_a2', 'a 3']);
});

test('a failed mark is sent again, also after a quick change of channel', async (t) => {
  const { state, told, control, news, timers } = await marks(t);
  await news('a');
  await news('b');
  state.setShown(true);
  await settled();
  await news('a');
  told.length = 0;
  control.down = true;
  state.show({ channel: 'b' });
  await settled();
  control.down = false;
  timers.fire();
  await settled();
  assert.deepEqual(told, ['b 1', 'b 1']);
});

test('more changes than a page holds are read only when all are there', async (t) => {
  const { state, chat, told, news } = await marks(t);
  await news('a');
  state.setShown(true);
  await settled();
  for (let i = 0; i < 8; i += 1) chat.post('a', 'x');
  const history = chat.api.history;
  let pages = 0;
  chat.api.history = async (...args) => { pages += 1; if (pages > 1) throw new Error('down'); return history(...args); };
  state.changed({ versions: { a: 9 }, gone: [] });
  await settled();
  assert.deepEqual(told, ['a 1']);
});

test('what was new when the channel was opened stays marked until it is left, and what comes in view is not', async (t) => {
  const { state, chat, told, news } = await marks(t);
  const root = await news('a');
  await news('a');
  state.setShown(true);
  await settled();
  assert.deepEqual([state.fresh.value, told.at(-1)], [{ after: 0, upTo: 2 }, 'a 2']);
  await news('a');
  assert.deepEqual([state.fresh.value, told.at(-1)], [{ after: 0, upTo: 2 }, 'a 3'], 'read as it comes in, and the line stays');
  // On a phone a thread covers the channel; back from it, the place is kept.
  state.narrow.value = true;
  state.show({ channel: 'a', thread: root.id });
  await settled();
  state.show({ channel: 'a' });
  await settled();
  assert.deepEqual(state.fresh.value, { after: 0, upTo: 2 });
  state.show({ channel: 'a', thread: root.id });
  await news('a');
  state.show({ channel: 'a' });
  await settled();
  assert.deepEqual(state.fresh.value, { after: 3, upTo: 4 }, 'more came meanwhile');
  state.setShown(false);
  chat.post('a', 'x');
  state.setShown(true);
  await settled();
  assert.deepEqual([state.fresh.value, told.at(-1)], [{ after: 4, upTo: 5 }, 'a 5'], 'what came while the tab was out of view');
});

test('a page that nobody is at marks nothing as read, for the other pages too, until somebody comes back', async (t) => {
  const { harness, chat, state, told, news } = await marks(t);
  const { read } = chat.api;
  const { createPresence, AWAY_MS } = await harness.importDashboardModule('js/chat-tab-presence.js');
  let time = 0;
  const { doc, win, move } = page();
  const presence = createPresence({ doc, win, now: () => time, onBack: () => state.seen() });
  t.after(presence.stop);
  state.setHere(presence.here);
  const { createChatState } = await harness.importDashboardModule('js/chat-tab-state.js');
  const other = createChatState({ api: chat.api, live: { isOpen: () => true, start() {}, stop() {} }, timers: clock(), home: true });
  other.show({ page: 'list' });
  other.setShown(true);
  const isNew = async () => { await other.refresh(); await settled(); return other.list.value.channels.find((c) => c.id === 'a').unread?.posts || 0; };

  const root = await news('a');
  state.setShown(true);
  await settled();
  await news('a');
  assert.deepEqual([told.at(-1), await isNew()], ['a 2', 0], 'read while somebody is there');
  time += AWAY_MS;
  await news('a');
  await news('a');
  assert.deepEqual(state.channelFeed.value.view.value.posts.at(-1).seq, 4, 'it is shown all the same');
  assert.deepEqual([told.at(-1), await isNew()], ['a 2', 2]);
  assert.equal(state.fresh.value.after, 2, 'the line stands above what came meanwhile');
  const line = state.fresh.value;
  move();
  await settled();
  assert.deepEqual([told.at(-1), await isNew()], ['a 4', 0]);
  assert.equal(state.fresh.value, line, 'nothing moves when they come back');
  // A post that was marked unread keeps its line, whatever comes.
  chat.api.read = async () => {};
  await state.unread(state.channelFeed.value.view.value.posts.at(-1));
  time += AWAY_MS;
  await news('a');
  assert.equal(state.fresh.value.after, 3);
  chat.api.read = read;
  // The same for the thread that is open.
  state.show({ channel: 'a', thread: root.id });
  await settled();
  time += AWAY_MS;
  const answer = await news('a', root.id);
  assert.ok(!told.includes(answer.id));
  move();
  await settled();
  assert.ok(told.includes(answer.id));
  // Its first post is marked unread: reading the thread, which has it at the top, waits too.
  chat.api.read = async () => {};
  await state.unread(root);
  chat.api.read = read;
  const later = await news('a', root.id);
  move();
  await settled();
  assert.ok(!told.includes(later.id));
});

test('new answers in a thread have a line of their own, and a channel is read with all its threads', async (t) => {
  const { chat, state } = await setup(t);
  const threads = { po_a1: { named: 1, read_seq: 2 }, po_a9: { named: 1, read_seq: 0 } };
  const row = { id: 'a', kind: 'main', group: 'a', name: 'a', version: 1, last_seq: 4, read_seq: 4, unread: { posts: 0, named: 2, threads } };
  const first = { id: 'po_a1', seq: 1, version: 1, body: 'x', created_at: '2026-06-16T10:00:00Z' };
  const told = [];
  Object.assign(chat.api, {
    channels: async () => [{ ...row }],
    history: async () => ({ channel: { ...row }, posts: [first], more: false }),
    thread: async (id) => ({ channel: { ...row }, first: { ...first, id }, posts: [{ ...first, id: 'po_a4', seq: 4, thread: id }], more: false }),
    read: async (what) => {
      told.push(what);
      if (what.all) delete row.unread;
      else if (what.post) row.unread = { posts: 0, named: 1, threads: { po_a9: threads.po_a9 } };
      return { ...row };
    },
  });
  state.setShown(true);
  state.show({ channel: 'a', thread: 'po_a1' });
  await settled();
  await state.refresh();
  await settled();
  assert.deepEqual(told, [{ post: 'po_a4' }]);
  assert.deepEqual(state.threadFresh.value, { after: 2, upTo: 4 }, 'the line stays when that is told as read');
  state.show({ channel: 'a' });
  assert.equal(state.threadFresh.value, null);
  await state.readAll(state.channel.value);
  assert.deepEqual(told.at(-1), { channel: 'a', seq: 4, all: true });
  assert.equal(state.channel.value.unread, undefined);
  state.show({ channel: 'a', thread: 'po_a1' });
  await settled();
  assert.deepEqual(state.threadFresh.value, { after: 0, upTo: 0 }, 'nothing new there now');
  // Nobody is at the page: the line comes above the answer that does.
  state.setHere(() => false);
  Object.assign(row, { version: 2, last_seq: 5, unread: { posts: 0, named: 1, threads: { po_a1: { named: 1, read_seq: 4 } } } });
  chat.api.thread = async (id) => ({ channel: { ...row }, first: { ...first, id }, posts: [{ ...first, id: 'po_a5', seq: 5, version: 2, thread: id }], more: false });
  state.changed({ versions: { a: 2 }, gone: [] });
  await settled();
  await state.refresh();
  await settled();
  assert.deepEqual(state.threadFresh.value, { after: 4, upTo: 5 });
});

test('a hit opens its channel at an old post, which marks nothing as read, and Back finds the hits', async (t) => {
  const { chat, state, said, bodies } = await setup(t);
  const read = [];
  chat.api.read = async (what) => { read.push(what); return { id: what.channel, last_seq: what.seq, read_seq: what.seq }; };
  const found = [];
  chat.api.search = async (params) => { found.push(params); return { agents: [], channels: [], direct: [], hits: [], messages: true, more: false }; };
  for (let i = 1; i <= 90; i += 1) chat.post('a', `p${i}`);
  const channels = chat.api.channels;
  chat.api.channels = async () => (await channels()).map((c) => ({ ...c, last_seq: 90, read_seq: 0 }));
  const history = chat.api.history;
  chat.api.history = async (id, at) => { const answer = await history(id, at); return { ...answer, channel: { ...answer.channel, last_seq: 90 } }; };
  state.show({ page: 'search', item: 'q=old&messages=1' });
  state.setShown(true);
  await settled();
  assert.deepEqual(said.at(-1), ['search', 'q=old&messages=1', false]);
  state.show({ channel: 'a', at: { post: 'po_a10', seq: 10 } });
  await settled();
  assert.ok(bodies().includes('p10'));
  assert.ok(!bodies().includes('p90'));
  assert.equal(state.focus.value.post, 'po_a10');
  assert.deepEqual(read, []);
  state.restore({ tab: 'chat', selection: 'search', item: 'q=old&messages=1' });
  await settled();
  assert.equal(state.page.value, 'search');
  assert.equal(found.length, 1);
  state.show({ channel: 'a', at: { post: 'po_a10', seq: 10 } });
  await settled();
  await state.channelFeed.value.toNewest();
  await settled();
  assert.deepEqual(read, [{ channel: 'a', seq: 90 }], 'at the newest it is read');
  assert.deepEqual(state.location.value, { tab: 'chat', selection: 'a' });
  state.show({ page: 'list' });
  state.show({ channel: 'a' });
  assert.equal(state.via.value, null, 'opened from the list there is no way back to a search');
});

test('a thread with many new answers opens at the first of them, with one request', async (t) => {
  const { chat, state } = await setup(t);
  const root = chat.post('a', 'first').id;
  for (let i = 1; i <= 40; i += 1) chat.post('a', `answer ${i}`, root);
  const channels = chat.api.channels;
  chat.api.channels = async () => (await channels()).map((c) => ({ ...c, last_seq: 41, read_seq: 41, unread: { posts: 0, named: 30, threads: { [root]: { named: 30, read_seq: 11, last_seq: 41 } } } }));
  const asked = [];
  const thread = chat.api.thread;
  chat.api.thread = async (id, at) => { asked.push(at); return thread(id, at); };
  chat.api.read = async (what) => ({ id: 'a', last_seq: 41, read_seq: 41, ...what });
  state.setShown(true);
  await settled();
  state.show({ channel: 'a', thread: root });
  await settled();
  assert.deepEqual(asked, [{ around: 12 }]);
  const view = state.threadFeed.value.view.value;
  assert.deepEqual(view.posts.map((p) => p.seq), [11, 12, 13]);
  assert.deepEqual([view.older, view.newer], [true, true]);
  assert.equal(state.threadFresh.value.after, 11);
});
