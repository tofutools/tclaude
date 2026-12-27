// A long post is folded to three lines: by hand, with all others there, or by itself once it
// was read. This DOM has no layout: a text has as many lines as it is written in.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const text = (n, lines = 6) => Array.from({ length: lines }, (_, line) => `line ${line + 1} of ${n}`).join('\n');
const post = (seq, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author: seq % 2 ? 'agt_a' : 'agt_b', author_name: seq % 2 ? 'ann' : 'bob', body: text(seq), created_at: at(seq), ...extra });

function keptPrefs(kept = new Map()) {
  const parse = (key) => JSON.parse(kept.get(key) || '{}');
  return {
    kept, parse,
    getItem: (key) => kept.get(key) ?? null,
    setItem: (key, value) => kept.set(key, String(value)),
    removeItem: (key) => kept.delete(key),
    mergeItem: (key, patch) => kept.set(key, JSON.stringify(Object.fromEntries(Object.entries({ ...parse(key), ...patch }).filter(([, value]) => value !== null)))),
    watch: () => () => {},
    refreshAll: async () => true,
  };
}

async function setup(t, { posts, prefs = keptPrefs(), readTo = 99, chat = {}, replies = [], phone = false }) {
  const harness = await createPreactHarness(t);
  const [island, { createChatState }, { createChatActions }, { loadMarkdownParser }] = await Promise.all([phone ? 'phone-chat-island' : 'chat-tab-island', 'chat-tab-state', 'chat-tab-actions', 'markdown-model'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const channel = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', version: 9, last_seq: posts.at(-1).seq, read_seq: readTo, ...(readTo < posts.at(-1).seq ? { unread: { posts: 1 } } : {}) };
  const feed = { posts, more: false };
  const api = {
    channels: async () => [channel],
    history: async () => ({ channel: { ...channel, last_seq: feed.posts.at(-1).seq }, ...feed }),
    thread: async (id) => ({ channel, first: feed.posts.find((one) => one.id === id), posts: replies, more: false }),
    waiting: async () => ({ rows: [], more: false }), members: async () => ({ members: [] }), read: async () => ({ ...channel, unread: undefined }),
    mailboxes: async () => ({ limit: 100, mailboxes: [] }), wakes: async () => ({ wakes: [] }),
  };
  const state = createChatState({ api, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} }, announce() {} });
  const actions = { ...createChatActions({ api, state, notify() {}, confirm: async () => true }), copyLink() {} };
  const snapshot = harness.signals.signal({ chat: { waiting: 0, ...chat }, groups: [{ name: 'web', members: [] }], agents: [] });
  const mounted = await harness.mount(harness.html`<${phone ? island.PhoneChat : island.ChatTab} state=${state} snapshot=${snapshot} actions=${actions} prefs=${prefs} />`);
  const root = mounted.container;
  const settle = () => harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); });
  await harness.act(() => state.setShown(true));
  await settle();
  const row = (seq, pane = 'channel') => root.querySelector(`.chat-${pane}-pane article[data-post="po_${seq}"]`);
  const act = async (run) => { await harness.act(run); await settle(); };
  return {
    harness, root, state, prefs, feed, row, act, mounted,
    arrow: (seq, pane) => row(seq, pane)?.querySelector('.chat-short'),
    cut: (seq, pane) => !!row(seq, pane).querySelector('.chat-text-cut'),
    click: (element, more = {}) => act(() => element.dispatchEvent(Object.assign(new harness.window.Event('click', { bubbles: true, cancelable: true }), more))),
    show: (where) => act(() => state.show(where)),
    menu: async (pane) => { await act(() => root.querySelector(`.chat-${pane}-pane .chat-more`).click()); return [...root.querySelectorAll(`.chat-${pane}-pane [role="menuitem"]`)]; },
  };
}
const named = (items, label) => items.find((one) => one.textContent === label);

test('a folded post keeps all but its text, and its files go by name', async (t) => {
  const file = { id: 'f1', filename: 'desk.png', url: '/f/1', previewable: true, size_bytes: 9 };
  const h = await setup(t, { posts: [
    post(1, { files: [file], reactions: [{ emoji: '👍', who: [{ id: 'agt_b', name: 'bob' }] }], state: { thread: 'po_1', name: 'The title', replies: 4, version: 1 } }), post(2, { body: 'short' }), post(4, { body: 'short', files: [file] })] });
  assert.equal(h.arrow(2), null, 'nothing to fold');
  assert.ok(h.arrow(4), 'a picture can be');
  assert.equal(h.arrow(1).getAttribute('aria-expanded'), 'true');
  assert.ok(h.row(1).querySelector('.chat-picture'));
  await h.click(h.arrow(1));
  assert.equal(h.arrow(1).getAttribute('aria-expanded'), 'false');
  assert.ok(h.cut(1));
  assert.equal(h.row(1).querySelector('.chat-picture'), null);
  assert.match(h.row(1).querySelector('button.chat-short-file').textContent, /desk\.png/);
  for (const has of ['The title', '4 replies', '👍']) assert.match(h.row(1).textContent, new RegExp(has));
  assert.equal(h.state.open.peek().thread, '', 'the arrow opens no thread');
  await h.click(h.arrow(4));
  assert.equal(h.cut(4), false, 'its text is short already');
  assert.equal(h.row(4).querySelector('.chat-picture'), null);
});

test('what is folded is so after a reload, and in its thread the first post is by itself', async (t) => {
  const prefs = keptPrefs();
  prefs.mergeItem('tclaude.dash.chat.shortposts', { po_1: 5 });
  const h = await setup(t, { prefs, posts: [post(1, { state: { thread: 'po_1', replies: 1, version: 1 } }), post(2)], replies: [post(3, { thread: 'po_1' })] });
  assert.deepEqual([h.cut(1), h.cut(2)], [true, false]);
  await h.show({ channel: 'ch_1', thread: 'po_1' });
  assert.deepEqual([h.cut(1), h.cut(1, 'thread')], [true, false]);
  await h.click(h.arrow(1, 'thread'));
  await h.click(h.arrow(1));
  assert.deepEqual([h.cut(1), h.cut(1, 'thread')], [false, true]);
});

test('the last post keeps its place as it is folded, also where the posts do not fill the view then', async (t) => {
  const observers = new Set();
  const had = globalThis.ResizeObserver;
  t.after(() => { globalThis.ResizeObserver = had; });
  globalThis.ResizeObserver = class {
    constructor(run) { this.run = run; this.on = new Set(); observers.add(this); }
    observe(element) { this.on.add(element); }
    unobserve(element) { this.on.delete(element); }
    disconnect() { observers.delete(this); }
  };
  const h = await setup(t, { posts: [post(1, { body: 'One' }), post(2, { body: 'Two' }), post(3, { body: text(3, 20) })] });
  // Rows of 60, a long one of 300 and 90 when it is folded, in a view of 400.
  const view = 400;
  const box = h.root.querySelector('.chat-channel-pane .chat-scroll');
  const content = box.querySelector('.chat-scroll-content');
  const rows = () => [...box.querySelectorAll('[data-post]')];
  const high = (row) => (row.dataset.post !== 'po_3' ? 60 : row.querySelector('.chat-text-cut') ? 90 : 300);
  const sum = (some) => some.reduce((all, row) => all + high(row), 0);
  const room = () => parseFloat(content.style.paddingBottom) || 14;
  const tall = () => sum(rows()) + room();
  let scrolled = 0;
  const most = () => Math.max(0, tall() - view);
  Object.defineProperty(box, 'clientHeight', { get: () => view });
  Object.defineProperty(box, 'scrollHeight', { get: () => Math.max(view, tall()) });
  Object.defineProperty(box, 'scrollTop', { get: () => { scrolled = Math.min(scrolled, most()); return scrolled; }, set: (to) => { scrolled = Math.max(0, Math.min(to, most())); } });
  const proto = h.harness.window.Element.prototype;
  const was = proto.getBoundingClientRect;
  t.after(() => { proto.getBoundingClientRect = was; });
  proto.getBoundingClientRect = function rect() {
    const row = this.closest('[data-post]');
    const top = row ? sum(rows().slice(0, rows().indexOf(row))) - box.scrollTop : this === content ? -box.scrollTop : 0;
    const height = row ? high(row) : this === content ? tall() : view;
    return { top, height, bottom: top + height, left: 0, right: 0, width: 0 };
  };
  const scroll = (top) => h.act(() => { h.harness.fireEvent(box, 'wheel', { deltaY: top - box.scrollTop }); box.scrollTop = top; h.harness.fireEvent(box, 'scroll'); });
  await scroll(34);
  const head = () => h.row(3).getBoundingClientRect().top;
  const resized = () => h.act(() => { for (const observer of [...observers]) if (observer.on.has(content)) observer.run([]); });
  assert.equal(head(), 86);
  await h.click(h.arrow(3));
  assert.equal(h.cut(3), true);
  await resized();
  assert.equal(head(), 86);
  await h.act(() => h.harness.fireEvent(box, 'scroll'));
  h.feed.posts = [h.feed.posts[0], post(2, { body: 'Two', version: 9 }), h.feed.posts[2]];
  await h.act(() => { h.state.changed({ versions: { ch_1: 9 }, gone: [] }); });
  assert.equal(head(), 86, 'and at the next change');
  await scroll(0);
  assert.equal(room(), 14, 'scrolled up, the room goes');
  await h.click(h.arrow(3));
  await resized();
  assert.equal(head(), 120);
});

test('Fold all counts up to the newest post, and one post by hand goes before it', async (t) => {
  const h = await setup(t, { posts: [post(2), post(3)] });
  const items = await h.menu('channel');
  assert.deepEqual(items.map((one) => one.textContent).slice(0, 4), ['Mute…', 'Copy link', 'Fold all posts', 'Unfold all posts']);
  await h.click(named(items, 'Fold all posts'));
  assert.deepEqual([h.cut(2), h.cut(3)], [true, true]);
  await h.click(h.arrow(3));
  assert.deepEqual([h.cut(2), h.cut(3)], [true, false]);
  // One that is older comes folded, and one that is newer open.
  h.feed.posts = [post(1), post(2), post(3), post(4)];
  await h.show({ channel: '' });
  await h.show({ channel: 'ch_1' });
  assert.deepEqual([1, 2, 3, 4].map((seq) => h.cut(seq)), [true, true, false, false]);
  await h.click(h.arrow(4), { altKey: true });
  assert.deepEqual([1, 2, 3, 4].map((seq) => h.cut(seq)), [true, true, true, true]);
  await h.click(named(await h.menu('channel'), 'Unfold all posts'));
  assert.deepEqual([1, 2, 3, 4].map((seq) => h.cut(seq)), [false, false, false, false]);
});

test('Fold all in a thread is for that thread', async (t) => {
  const h = await setup(t, { posts: [post(1, { state: { thread: 'po_1', replies: 2, version: 1 } })], replies: [post(2, { thread: 'po_1' }), post(3, { thread: 'po_1' })] });
  await h.show({ channel: 'ch_1', thread: 'po_1' });
  await h.click(named(await h.menu('thread'), 'Fold all posts'));
  assert.deepEqual([1, 2, 3].map((seq) => h.cut(seq, 'thread')), [true, true, true]);
  assert.equal(h.cut(1), false);
});

test('long posts stay open without the setting', async (t) => {
  const posts = [post(1, { body: text(1, 20) }), post(2, { body: text(2, 12) }), post(3, { body: text(3, 20) })];
  const off = await setup(t, { posts });
  assert.equal(off.cut(1), false);
});

test('with the setting on, what was new when the channel was opened stays open', async (t) => {
  const posts = [post(1, { body: text(1, 20) }), post(2, { body: text(2, 12) }), post(3, { body: text(3, 20) })];
  const h = await setup(t, { posts, readTo: 2, chat: { fold_long: true } });
  assert.deepEqual([1, 2, 3].map((seq) => h.cut(seq)), [true, false, false]);
  await h.click(h.arrow(1));
  assert.equal(h.cut(1), false);
  await h.act(() => { h.state.fresh.value = { after: 3, upTo: 3 }; });
  assert.equal(h.cut(3), false, 'nothing folds while somebody reads');
  // Nor what gets longer, or what a filter brings again.
  h.feed.posts = [posts[0], post(2, { version: 9, body: text(2, 20) }), posts[2], post(4, { body: text(4, 20) })];
  await h.act(() => { h.state.setFilter('files=1'); });
  await h.act(() => { h.state.fresh.value ??= { after: 4, upTo: 4 }; });
  assert.deepEqual([1, 2, 3, 4].map((seq) => h.cut(seq)), [false, false, false, false]);
  await h.show({ channel: '' });
  await h.show({ channel: 'ch_1' });
  await h.act(() => { h.state.fresh.value ??= { after: 3, upTo: 3 }; });
  assert.equal(h.cut(1), false, 'one that was unfolded stays so');
});

test('what a search finds by words is whole, and folded again after it', async (t) => {
  const prefs = keptPrefs();
  prefs.mergeItem('tclaude.dash.chat.shortplaces', { ch_1: [9, 5] });
  const h = await setup(t, { prefs, posts: [post(1), post(2)] });
  const both = () => [1, 2].map((seq) => h.cut(seq));
  assert.deepEqual(both(), [true, true]);
  await h.act(() => { h.state.setFilter('q=line'); });
  assert.deepEqual(both(), [false, false]);
  await h.click(h.arrow(1));
  assert.deepEqual(both(), [true, false], 'the arrow folds it all the same');
  await h.act(() => { h.state.setFilter(''); });
  assert.deepEqual(both(), [true, true]);
});

test('a list that begins at a hit folds nothing by itself', async (t) => {
  const harness = await createPreactHarness(t);
  const { noteReadTo } = await harness.importDashboardModule('js/chat-tab-short.js');
  const to = (...views) => { const reading = { readTo: null }; for (const view of views) noteReadTo(reading, { posts: [post(7)], windowed: false, fresh: null, ...view }); return reading.readTo; };
  assert.equal(to({}), null);
  assert.equal(to({}, { fresh: { after: 4, upTo: 7 } }, { fresh: { after: 7, upTo: 9 } }), 4, 'as it was opened');
  assert.equal(to({ fresh: { after: 0, upTo: 0 } }), 7, 'nothing is new');
  assert.equal(to({ windowed: true }, { fresh: { after: 7, upTo: 7 } }), 0);
});

test('a link shows a thread’s first post whole, and a click on its replies leaves it folded', async (t) => {
  const prefs = keptPrefs();
  prefs.mergeItem('tclaude.dash.chat.shortposts', { 'thread:po_a00000000001': 5 });
  const first = post(1, { id: 'po_a00000000001', state: { thread: 'po_a00000000001', replies: 1, version: 1 } });
  const h = await setup(t, { prefs, posts: [first, post(2, { body: 'See [[po_a00000000001]]' })] });
  await h.act(() => { h.state.refs.things.value = new Map([[first.id, { kind: 'post', id: first.id, title: 'It', author: 'agt_a', channel: { id: 'ch_1', name: 'web' }, seq: 1 }]]); });
  const cut = () => !!h.root.querySelector('.chat-thread-pane .chat-first .chat-text-cut');
  await h.click(h.root.querySelector('.chat-thread-chip'));
  assert.equal(cut(), true);
  await h.show({ channel: 'ch_1' });
  await h.click(h.row(2).querySelector('[data-ref]'));
  assert.equal(h.state.open.peek().thread, first.id);
  assert.equal(cut(), false);
});

test('the first new post is whole until it is folded', async (t) => {
  const prefs = keptPrefs();
  prefs.mergeItem('tclaude.dash.chat.shortplaces', { ch_1: [9, 5] });
  const h = await setup(t, { prefs, readTo: 2, posts: [post(1), post(2), post(3), post(4)] });
  assert.deepEqual([1, 2, 3, 4].map((seq) => h.cut(seq)), [true, true, false, true]);
  await h.click(h.arrow(3));
  assert.equal(h.cut(3), true, 'the arrow folds it');
  assert.equal(prefs.parse('tclaude.dash.chat.shortposts').po_3 > 0, true);
});

test('the arrow is on the phone too', async (t) => {
  const h = await setup(t, { posts: [post(1), post(2)], phone: true });
  assert.ok(h.arrow(1));
  await h.click(h.arrow(1));
  assert.deepEqual([h.cut(1), h.cut(2)], [true, false]);
});

test('only so many are kept, and the oldest go', async (t) => {
  const harness = await createPreactHarness(t);
  const { createShort, POSTS_MAX, PLACES_MAX } = await harness.importDashboardModule('js/chat-tab-short.js');
  const prefs = keptPrefs();
  const short = createShort(prefs);
  for (let n = 0; n < POSTS_MAX + 2; n += 1) short.set(`po_${n}`, true);
  for (let n = 0; n < PLACES_MAX + 2; n += 1) short.setAll(`ch_${n}`, 5, true);
  const posts = prefs.parse('tclaude.dash.chat.shortposts');
  assert.equal(Object.keys(posts).length, POSTS_MAX);
  assert.deepEqual([posts.po_0, posts.po_1], [undefined, undefined]);
  assert.equal(Object.keys(prefs.parse('tclaude.dash.chat.shortplaces')).length, PLACES_MAX);
  assert.deepEqual([short.stateOf('po_0', '', 1), short.stateOf('po_9', '', 1), short.stateOf('x', 'ch_9', 5), short.stateOf('x', 'ch_9', 6)], [null, true, true, null]);
});

test('the text flows, whatever it is made of', async (t) => {
  const harness = await createPreactHarness(t);
  const { flowOf } = await harness.importDashboardModule('js/chat-tab-short.js');
  const { loadMarkdownParser, markdownToTree } = await harness.importDashboardModule('js/markdown-model.js');
  const parser = await loadMarkdownParser();
  const says = (node) => (typeof node === 'string' ? node : node.children.map(says).join(''));
  const flow = (source) => says(flowOf(markdownToTree(parser, source))[0]);
  assert.equal(flow('# Head\n\nOne **bold**.\n\n- a\n  - b\n- c\n\n3. x\n4. y'), 'Head · One bold. · a · b · c · 3. x · 4. y');
  assert.equal(flow('| h | i |\n|---|---|\n| 1 | 2 |\n\n---\n\n```\nlet x\ny\n```\n\n- [x] did'), 'h | i · 1 | 2 · let x\ny\n · ☑  did');
  assert.ok(flow('word '.repeat(5000)).length <= 3000);
});
