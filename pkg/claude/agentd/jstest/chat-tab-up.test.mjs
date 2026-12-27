// The arrow up in the chat's empty field changes one's last post, and what closes gives the
// focus back to the field.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness, getByRole } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (seq, author, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author, author_name: author === 'operator' ? 'operator' : 'ann', body: `post ${seq}`, created_at: at(seq), ...extra });
const mine = (seq, extra) => post(seq, 'operator', extra);
const theirs = (seq, extra) => post(seq, 'agt_a', extra);
const done = (seq) => ({ state: { thread: `po_${seq}`, replies: 1, version: seq, done: true } });
const web = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', version: 9 };

async function setup(t, { posts, replies = [], more = false, channel = web }) {
  const harness = await createPreactHarness(t);
  const [{ ChatTab }, { createChatState }, { createChatActions }, { loadMarkdownParser }] = await Promise.all(['chat-tab-island', 'chat-tab-state', 'chat-tab-actions', 'markdown-model'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const edits = [];
  const slow = {};
  const api = {
    channels: async () => [channel],
    history: async () => ({ channel, posts, more: false }),
    thread: async (id) => ({ channel, first: posts.find((one) => one.id === id), posts: replies, more }),
    waiting: async () => ({ rows: [], more: false }),
    members: async () => ({ members: [] }),
    read: async () => channel,
    mailboxes: async () => ({ limit: 100, mailboxes: [] }),
    wakes: async () => ({ wakes: [] }),
    edit: async (id, body) => { edits.push([id, body]); await slow.edit; return {}; },
    post: async ({ body }) => { const sent = mine(50, { body }); (slow.feed || posts).push(sent); return sent; },
  };
  const state = createChatState({ api, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} }, announce() {} });
  const actions = createChatActions({ api, state, notify() {}, confirm: async () => true });
  const snapshot = harness.signals.signal({ chat: { waiting: 0 }, groups: [{ name: 'web', members: [{ agent_id: 'agt_a', title: 'ann', online: true }] }], agents: [{ agent_id: 'agt_a', title: 'ann', online: true }] });
  const mounted = await harness.mount(harness.html`<${ChatTab} state=${state} snapshot=${snapshot} actions=${actions} />`);
  const root = mounted.container;
  const settle = () => harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); });
  await harness.act(() => state.setShown(true));
  await settle();
  const field = (pane = 'channel') => root.querySelector(`.chat-${pane}-pane .chat-composer:not(.chat-edit) textarea`);
  return {
    harness, root, state, settle, edits, slow, field,
    form: () => root.querySelector('.chat-edit textarea'),
    formOf: () => root.querySelector('.chat-edit')?.closest('[data-post]').dataset.post,
    focused: () => harness.document.activeElement,
    show: async (where) => { await harness.act(() => state.show(where)); await settle(); },
    click: async (element) => { await harness.act(() => element.click()); await settle(); },
    write: async (box, text) => { await harness.act(() => { box.value = text; harness.fireEvent(box, 'input'); }); await settle(); },
    // press answers whether the key was taken.
    press: async (element, key, more = {}) => {
      const event = Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key, ...more });
      await harness.act(() => element.dispatchEvent(event));
      await settle();
      return event.defaultPrevented;
    },
  };
}

test('the arrow up changes the newest post of the operator that can be changed', async (t) => {
  const h = await setup(t, { posts: [mine(1), mine(2), theirs(3), mine(4, { deleted_at: at(5), body: '' }), mine(5, { source: 'cron' }), theirs(6)] });
  h.field().focus();
  assert.equal(await h.press(h.field(), 'ArrowUp'), true);
  assert.equal(h.formOf(), 'po_2');
  assert.equal(h.focused(), h.form());
  await h.write(h.form(), 'better');
  await h.press(h.form(), 'Enter');
  assert.deepEqual(h.edits, [['po_2', 'better']]);
  assert.equal(h.form(), null);
  assert.equal(h.focused(), h.field(), 'one goes on writing');
});

test('in a field with something in it, or with another key held, it moves the cursor as ever', async (t) => {
  const h = await setup(t, { posts: [mine(1)] });
  for (const held of ['shiftKey', 'ctrlKey', 'altKey', 'metaKey']) assert.equal(await h.press(h.field(), 'ArrowUp', { [held]: true }), false);
  await h.write(h.field(), ' ');
  assert.equal(await h.press(h.field(), 'ArrowUp'), false);
  assert.equal(h.form(), null);
});

test('without a post of one’s own nothing happens', async (t) => {
  const h = await setup(t, { posts: [theirs(1)] });
  assert.equal(await h.press(h.field(), 'ArrowUp'), false);
  assert.equal(h.form(), null);
});

test('in a thread it is the last answer', async (t) => {
  const h = await setup(t, { posts: [mine(1), mine(2)], replies: [mine(3, { thread: 'po_1' }), theirs(4, { thread: 'po_1' })] });
  await h.show({ channel: 'ch_1', thread: 'po_1' });
  await h.press(h.field('thread'), 'ArrowUp');
  assert.equal(h.formOf(), 'po_3');
  await h.press(h.form(), 'Escape');
  assert.equal(h.form(), null);
  assert.equal(h.focused(), h.field('thread'), 'the thread stays, and its field has the focus');
});

test('in a thread without an answer of theirs it is the first post', async (t) => {
  const only = await setup(t, { posts: [mine(1)], replies: [theirs(2, { thread: 'po_1' })] });
  await only.show({ channel: 'ch_1', thread: 'po_1' });
  await only.press(only.field('thread'), 'ArrowUp');
  assert.equal(only.formOf(), 'po_1');
  assert.ok(only.form().closest('.chat-thread-pane'));
});

test('the first post is not taken for the last while older answers are not loaded', async (t) => {
  const older = await setup(t, { posts: [mine(1)], replies: [theirs(9, { thread: 'po_1' })], more: true });
  await older.show({ channel: 'ch_1', thread: 'po_1' });
  await older.press(older.field('thread'), 'ArrowUp');
  assert.equal(older.form(), null, 'an answer of theirs can be among those that are not loaded');
});

test('a done post is unfolded for it, also out of a run, and is a line again after it', async (t) => {
  const h = await setup(t, { posts: [theirs(1, done(1)), mine(2, done(2)), theirs(3, done(3))] });
  assert.ok(h.root.querySelector('.chat-done-run'));
  await h.press(h.field(), 'ArrowUp');
  assert.equal(h.formOf(), 'po_2');
  await h.press(h.form(), 'Escape');
  assert.ok(h.root.querySelector('.chat-done-run'));
  assert.equal(h.focused(), h.field());
});

test('so it is after a second arrow, and when the channel is left with the form open', async (t) => {
  const h = await setup(t, { posts: [theirs(1), mine(2, done(2)), theirs(3)] });
  await h.press(h.field(), 'ArrowUp');
  h.field().focus();
  await h.press(h.field(), 'ArrowUp');
  assert.equal(h.focused(), h.form());
  await h.press(h.form(), 'Escape');
  assert.ok(h.root.querySelector('.chat-post-folded[data-post="po_2"]'));
  await h.press(h.field(), 'ArrowUp');
  assert.equal(h.formOf(), 'po_2');
  await h.show({ page: 'threads' });
  await h.show({ channel: 'ch_1' });
  assert.ok(h.root.querySelector('.chat-post-folded[data-post="po_2"]'));
});

test('right after sending, the post before is not taken for the last', async (t) => {
  const h = await setup(t, { posts: [mine(1)] });
  h.slow.feed = []; // the page has not read it yet
  await h.write(h.field(), 'just sent');
  await h.press(h.field(), 'Enter');
  assert.equal(h.field().value, '');
  assert.equal(await h.press(h.field(), 'ArrowUp'), false);
  assert.equal(h.form(), null);
});

test('a save that is answered late leaves the focus where one writes by then', async (t) => {
  const h = await setup(t, { posts: [mine(1), theirs(2)], replies: [theirs(3, { thread: 'po_2' })] });
  await h.show({ channel: 'ch_1', thread: 'po_2' });
  await h.press(h.field(), 'ArrowUp');
  await h.write(h.form(), 'better');
  let answer;
  h.slow.edit = new Promise((resolve) => { answer = resolve; });
  await h.press(h.form(), 'Enter');
  h.field('thread').focus();
  answer();
  await h.settle();
  assert.equal(h.form(), null);
  assert.equal(h.focused(), h.field('thread'));
});

test('an answer that waits to be sent is taken back instead', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostList } = await harness.importDashboardModule('js/chat-tab-posts.js');
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const view = harness.signals.signal({ posts: [mine(2, { thread: 'po_1' })], older: false, newer: false, loadingOlder: false, phase: 'ready' });
  const up = { current: null };
  let undone = 0;
  const waits = { ...mine(3, { thread: 'po_1' }), id: 'sending-po_1', sending: { state: 'waits', undo: () => { undone += 1; } } };
  const mounted = await harness.mount(harness.html`<${PostList} feed=${{ view, loadOlder() {}, loadNewer() {} }} label="x" anchor=${theirs(1)} writing=${{ actions: {}, people: [] }} upRef=${up} sending=${[waits]} />`);
  await harness.act(() => assert.equal(up.current(), true));
  assert.equal(undone, 1);
  assert.equal(mounted.container.querySelector('.chat-edit'), null);
  await mounted.unmount();
});

test('an edit that was begun with the button leads to the field too', async (t) => {
  const h = await setup(t, { posts: [mine(1), theirs(2)] });
  await h.write(h.field(), 'half a thought');
  const edit = () => h.click(getByRole(h.root.querySelector('[data-post="po_1"]'), 'button', { name: 'Edit' }));
  await edit();
  await h.press(h.form(), 'Escape');
  assert.equal(h.focused(), h.field());
  assert.equal(h.field().value, 'half a thought');
  await edit();
  await h.click(getByRole(h.root.querySelector('.chat-edit'), 'button', { name: 'Cancel' }));
  assert.equal(h.focused(), h.field());
});

test('on a touch screen a button brings up no keyboard, and a key on a real one leads to the field', async (t) => {
  const h = await setup(t, { posts: [mine(1)] });
  const was = Object.getOwnPropertyDescriptor(globalThis, 'matchMedia');
  Object.defineProperty(globalThis, 'matchMedia', { configurable: true, writable: true, value: (query) => ({ matches: query === '(pointer: coarse)', addEventListener() {}, removeEventListener() {} }) });
  t.after(() => { if (was) Object.defineProperty(globalThis, 'matchMedia', was); else delete globalThis.matchMedia; });
  const edit = () => h.click(getByRole(h.root.querySelector('[data-post="po_1"]'), 'button', { name: 'Edit' }));
  await edit();
  await h.click(getByRole(h.root.querySelector('.chat-edit'), 'button', { name: 'Cancel' }));
  assert.ok(h.focused().matches('.chat-scroll'));
  await edit();
  await h.press(h.form(), 'Escape');
  assert.equal(h.focused(), h.field());
  await edit();
  await h.write(h.form(), 'better');
  await h.press(h.form(), 'Enter');
  assert.equal(h.focused(), h.field());
});

test('Escape after Escape: the edit, the members, the thread, and then nothing', async (t) => {
  const h = await setup(t, { posts: [mine(1), theirs(2)], replies: [mine(3, { thread: 'po_1' })] });
  await h.write(h.field(), 'half a thought');
  await h.show({ channel: 'ch_1', thread: 'po_1' });
  const thread = h.root.querySelector('.chat-thread-pane');
  await h.click(thread.querySelector('.chat-members-button'));
  const panel = () => h.root.querySelector('.chat-members');
  assert.ok(panel().contains(h.focused()));
  await h.press(h.focused(), 'Escape');
  assert.equal(panel(), null);
  assert.equal(h.focused(), h.field('thread'), 'where the panel was opened from');
  await h.press(h.focused(), 'ArrowUp');
  await h.press(h.form(), 'Escape');
  assert.equal(h.focused(), h.field('thread'));
  await h.press(h.focused(), 'Escape');
  assert.equal(h.root.querySelector('.chat-thread-pane'), null);
  assert.equal(h.focused(), h.field());
  assert.equal(h.field().value, 'half a thought');
  assert.equal(await h.press(h.focused(), 'Escape'), false);
  assert.equal(h.focused(), h.field());
});

test('where one can only read, the focus goes where it went', async (t) => {
  const h = await setup(t, { posts: [theirs(1, { state: { thread: 'po_1', replies: 1, version: 1 } })], replies: [theirs(2, { thread: 'po_1' })], channel: { ...web, read_only: true } });
  await h.show({ channel: 'ch_1', thread: 'po_1' });
  await h.press(h.root.querySelector('.chat-thread-pane'), 'Escape');
  assert.equal(h.root.querySelector('.chat-thread-pane'), null);
  assert.equal(h.focused(), h.root.querySelector('[data-post="po_1"] .chat-thread-chip'));
});
