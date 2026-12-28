// js/chat-tab-new-thread.js and chat-tab-copies.js: a new thread from posts of another one.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const post = (n, more = {}) => ({ id: `po_${n}`, seq: n, author: 'agt_1', author_name: 'ann', channel_id: 'ch_1', body: `post ${n}`, created_at: '2026-12-28T10:00:00Z', ...(n > 1 ? { thread: 'po_1' } : {}), ...more });
const channels = [{ id: 'ch_1', name: 'webshop', kind: 'main', group: 'webshop' }, { id: 'ch_2', name: 'plans', kind: 'topic', group: 'webshop', private: true }];

async function load(t) {
  const harness = await createPreactHarness(t);
  const [mod, copies, model] = await Promise.all(['chat-tab-new-thread', 'chat-tab-copies', 'chat-tab-model'].map((file) => harness.importDashboardModule(`js/${file}.js`)));
  return { harness, ...copies, ...model, ...mod };
}

test('a tick is one post, and with shift all between two; what is deleted or a notice has no box', async (t) => {
  const { startCopying, copying, tick, offered, canCopy } = await load(t);
  const view = { first: post(1), posts: [post(2), post(3), post(4, { deleted_at: 'x' }), post(5, { source: 'cron' }), post(6), post(7)] };
  startCopying(view.posts[0]);
  const all = offered(copying.value, view);
  assert.deepEqual(all.map(({ id }) => id), ['po_2', 'po_3', 'po_6', 'po_7'], 'from the post on, and not before it');
  let now = tick(copying.value, all, 'po_7', { on: true, range: true });
  assert.deepEqual([...now.ticked].sort(), ['po_2', 'po_3', 'po_6', 'po_7']);
  now = tick(now, all, 'po_3', { on: false });
  assert.deepEqual([...now.ticked].sort(), ['po_2', 'po_6', 'po_7']);
  assert.equal(canCopy(post(8, { sending: {} })), false);
});

test('the panel makes the thread of what is ticked, in the order of the thread', async (t) => {
  const { harness, startCopying, copying, tick, offered, NewThreadPanel } = await load(t);
  const posts = [post(2), post(3)];
  let loaded = 0;
  const value = { first: post(1), posts, newer: true };
  const view = { value, peek: () => view.value };
  const feed = { view, loadNewer: async () => { loaded += 1; view.value = { ...view.value, posts: [...posts, post(4)], newer: false }; } };
  const calls = [];
  const actions = { copyTargets: () => channels, newThread: async (what) => { calls.push(what); if (calls.length === 1) throw new Error('no answer'); } };
  startCopying(posts[0]);
  const { container } = await harness.mount(harness.html`<${NewThreadPanel} feed=${feed} actions=${actions} />`);
  const { act } = harness;
  // A click is done when what it asked for has been answered.
  const click = (text) => act(async () => { button(text).click(); for (let n = 0; n < 20; n += 1) await Promise.resolve(); });
  const button = (text) => [...container.querySelectorAll('button')].find((one) => one.textContent.includes(text));
  await click('All after this');
  assert.equal(loaded, 1, 'what is not loaded yet is fetched');
  assert.match(container.textContent, /3 posts/);
  await act(() => { copying.value = tick(copying.value, offered(copying.value, view.value), 'po_3', { on: false }); });
  await click('Make the thread');
  assert.match(container.textContent, /no answer/);
  await click('Make the thread');
  assert.deepEqual(calls[1].posts, ['po_2', 'po_4']);
  assert.equal(calls[1].channel, 'ch_1', 'the same channel');
  assert.equal(calls[0].key, calls[1].key, 'a retry does not make a second one');
  assert.equal(copying.value, null, 'the boxes go');
});

test('all after this waits for a page that is being loaded already', async (t) => {
  const { harness, startCopying, copying, NewThreadPanel } = await load(t);
  const view = harness.signals.signal({ first: post(1), posts: [post(2)], newer: true, loadingNewer: true });
  // As the feed does: it does nothing while a page is on its way.
  const feed = { view, loadNewer: async () => { if (!view.peek().loadingNewer) view.value = { ...view.peek(), posts: [post(2), post(3), post(4)], newer: false }; } };
  startCopying(post(1));
  const { container } = await harness.mount(harness.html`<${NewThreadPanel} feed=${feed} actions=${{ copyTargets: () => channels }} />`);
  const settle = async () => { for (let n = 0; n < 20; n += 1) await Promise.resolve(); };
  await harness.act(async () => { [...container.querySelectorAll('button')].find((one) => one.textContent.includes('All after')).click(); await settle(); });
  await harness.act(async () => { view.value = { ...view.peek(), posts: [post(2), post(3)], loadingNewer: false }; await settle(); });
  assert.equal(copying.value.ticked.size, 4);
});

test('posts between the first one and the end of a long thread are not left out', async (t) => {
  const { harness, startCopying, copying, NewThreadPanel } = await load(t);
  const view = harness.signals.signal({ first: post(1), posts: [post(5), post(6)], older: true, newer: false });
  const feed = { view, loadOlder: async () => { const { posts } = view.peek(); const next = posts[0].seq - 1; view.value = { ...view.peek(), posts: [post(next), ...posts], older: next > 2 }; } };
  startCopying(post(1));
  const { container } = await harness.mount(harness.html`<${NewThreadPanel} feed=${feed} actions=${{ copyTargets: () => channels }} />`);
  await harness.act(async () => { [...container.querySelectorAll('button')].find((one) => one.textContent.includes('All after')).click(); for (let n = 0; n < 40; n += 1) await Promise.resolve(); });
  assert.equal(copying.value.ticked.size, 6);
});

test('a copy never looks like a post of whoever made it', async (t) => {
  const { authorName, canEdit, writerOf, copiedText, timeline } = await load(t);
  const copy = (n, author) => post(n, { author: 'operator', author_name: '', copied: { author, author_name: author, written_at: `2026-12-27T08:0${n}:00Z`, copy: 1, n, of: 3 } });
  const [one, two, three] = [copy(1, 'ann'), copy(2, 'bob'), copy(3, 'bob')];
  assert.equal(authorName(one), 'ann, copied here by you');
  assert.equal(authorName(writerOf(one)), 'ann');
  assert.match(copiedText(one), /^Copied here by you, /);
  assert.equal(canEdit(one), false);
  const own = post(4, { author: 'operator' });
  assert.deepEqual(timeline([one, two, three, own]).filter(({ kind }) => kind === 'post').map(({ follows }) => follows), [false, false, true, false]);
});

test('Esc in the thread asks before it drops what is written, and leaving the thread keeps it', async (t) => {
  const { harness, startCopying, copying, NewThreadPanel } = await load(t);
  const view = { value: { first: post(1), posts: [post(2)], newer: false } };
  view.peek = () => view.value;
  const it = (n) => harness.html`<section class="chat-thread-pane"><div class="chat-scroll" tabindex="0"></div>${n && harness.html`<${NewThreadPanel} feed=${{ view }} actions=${{ copyTargets: () => channels }} />`}</section>`;
  startCopying(post(2));
  const page = await harness.mount(it(true));
  await harness.input(page.container.querySelector('[name="chat-copy-name"]'), 'Slow pictures');
  const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true });
  Object.defineProperty(event, 'key', { value: 'Escape' });
  await harness.act(() => page.container.querySelector('.chat-scroll').dispatchEvent(event));
  assert.equal(event.defaultPrevented, true, 'the thread stays open');
  assert.ok(copying.value, 'it asks first');
  await page.rerender(it(false));
  await page.rerender(it(true));
  assert.equal(page.container.querySelector('[name="chat-copy-name"]').value, 'Slow pictures');
});
