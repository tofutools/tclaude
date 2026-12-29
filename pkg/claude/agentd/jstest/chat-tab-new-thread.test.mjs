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

const button = (page, text) => [...page.container.querySelectorAll('button')].find((one) => one.textContent.includes(text));
const settle = async () => { for (let n = 0; n < 60; n += 1) await Promise.resolve(); };
// feedOf has the posts of a thread from a number on, and loads so many more at a time.
function feedOf({ signals }, last, { from, to = last, page = 50, ...more }) {
  const run = (a, b) => Array.from({ length: Math.max(0, b - a + 1) }, (_, at) => post(a + at));
  const view = signals.signal({ first: post(1), posts: run(from, to), older: from > 2, newer: to < last, ...more });
  const load = (a, b) => { view.value = { ...view.peek(), posts: run(a, b), older: a > 2, newer: b < last }; };
  return { view, load,
    loadOlder: async () => { const { posts } = view.peek(); if (!view.peek().loadingOlder) load(Math.max(2, posts[0].seq - page), posts.at(-1).seq); },
    loadNewer: async () => { const { posts } = view.peek(); if (!view.peek().loadingNewer) load(posts[0].seq, Math.min(last, posts.at(-1).seq + page)); } };
}
async function open(t, last, shown, from = 1) {
  const all = await load(t);
  const { harness, startCopying, NewThreadPanel, CopyBox, copying } = all;
  const feed = feedOf(harness, last, shown);
  const calls = [];
  const actions = { copyTargets: () => channels, newThread: async (what) => { calls.push(what); if (calls.length === 1) throw new Error('no answer'); } };
  startCopying(post(from));
  const it = (on = true) => harness.html`<section class="chat-thread-pane"><div class="chat-scroll" tabindex="0">${[1, 2, 40, 90, 150, 260, 390].map((n) => harness.html`<article class="chat-post" data-post=${`po_${n}`}><${CopyBox} post=${post(n)} name="ann" /></article>`)}</div>${on && harness.html`<${NewThreadPanel} feed=${feed} actions=${actions} />`}</section>`;
  const page = await harness.mount(it());
  const click = (text) => harness.act(async () => { button(page, text).click(); await settle(); });
  const tickBox = (n, shiftKey = false) => harness.act(async () => {
    const box = page.container.querySelector(`[data-post="po_${n}"] input`);
    box.checked = !box.checked;
    const event = new harness.window.Event('click', { bubbles: true });
    Object.defineProperty(event, 'shiftKey', { value: shiftKey });
    box.dispatchEvent(event);
    await settle();
  });
  return { ...all, feed, calls, page, it, click, tickBox, ids: () => all.inOrder(copying.value) };
}

test('what is deleted, sent or a notice has no box, and nothing before the first one', async (t) => {
  const { startCopying, copying, offered, canCopy } = await load(t);
  const view = { first: post(1), posts: [post(2), post(3), post(4, { deleted_at: 'x' }), post(5, { source: 'cron' }), post(6), post(7)] };
  startCopying(view.posts[0]);
  assert.deepEqual(offered(copying.value, view).map(({ id }) => id), ['po_2', 'po_3', 'po_6', 'po_7']);
  assert.equal(canCopy(post(8, { sending: {} })), false);
  startCopying(post(3));
  assert.deepEqual([copying.value.from, copying.value.ticked.size], [2, 2], 'asked for again in the same thread it takes that one along');
});

test('all after this has the whole of a long thread, also what is not loaded in the middle', async (t) => {
  const it = await open(t, 180, { from: 150, to: 160 });
  await it.click('All after this');
  assert.deepEqual(it.ids(), Array.from({ length: 180 }, (_, n) => `po_${n + 1}`));
});

test('all after this waits for a page that is being loaded already', async (t) => {
  const it = await open(t, 90, { from: 2, to: 40, loadingNewer: true });
  await it.click('All after this');
  assert.equal(it.ids().length, 1);
  await it.harness.act(async () => { it.feed.view.value = { ...it.feed.view.peek(), loadingNewer: false }; await settle(); });
  assert.equal(it.ids().length, 90);
});

test('with too many to follow it says so, and leaves the ticks as they are', async (t) => {
  const it = await open(t, 400, { from: 350 });
  await it.click('All after this');
  assert.match(it.page.container.textContent, /More than 200 posts follow/);
  assert.deepEqual(it.ids(), ['po_1']);
});

test('shift ticks all between two posts, and never skips what is not loaded', async (t) => {
  const it = await open(t, 400, { from: 80 });
  await it.tickBox(90, true);
  assert.equal(it.ids().length, 90, 'the ones in between were fetched');
  await it.tickBox(390, true);
  assert.match(it.page.container.textContent, /More than 200 posts are between/);
  assert.equal(it.ids().length, 91, 'only the one that was clicked');
});

test('a tick stays when the thread is shown at another place, and one that is deleted goes', async (t) => {
  const it = await open(t, 400, { from: 2, to: 60 });
  await it.tickBox(40);
  await it.harness.act(() => it.feed.load(240, 270));
  await it.tickBox(260);
  await it.click('Make the thread');
  assert.deepEqual(it.calls[0].posts, ['po_1', 'po_40', 'po_260']);
  await it.harness.act(() => { const { posts } = it.feed.view.value; it.feed.view.value = { ...it.feed.view.value, posts: posts.map((one) => (one.id === 'po_260' ? { ...one, deleted_at: 'x' } : one)) }; });
  assert.deepEqual(it.ids(), ['po_1', 'po_40']);
  assert.match(it.page.container.textContent, /was deleted/);
});

test('what is loaded late does not tick in a selection that began later', async (t) => {
  const it = await open(t, 180, { from: 150, loadingOlder: true });
  await it.click('All after this');
  await it.harness.act(() => { it.stopCopying(); it.startCopying(post(150)); });
  await it.harness.act(async () => { it.feed.view.value = { ...it.feed.view.peek(), loadingOlder: false }; await settle(); });
  assert.deepEqual(it.ids(), ['po_150']);
});

test('one that was deleted unseen loses its tick when the daemon says so', async (t) => {
  const it = await open(t, 5, { from: 2 });
  await it.tickBox(2);
  const { harness, NewThreadPanel } = it;
  const actions = { copyTargets: () => channels, newThread: async () => { throw new Error('po_2 cannot be copied: it is deleted, or an automatic notice'); } };
  await it.page.rerender(harness.html`<section class="chat-thread-pane"><${NewThreadPanel} feed=${it.feed} actions=${actions} /></section>`);
  await it.click('Make the thread');
  assert.deepEqual(it.ids(), ['po_1']);
  assert.match(it.page.container.textContent, /try again/);
});

test('a retry has the same key, also after the thread was left; another request has its own', async (t) => {
  const it = await open(t, 5, { from: 2 });
  await it.click('Make the thread');
  assert.match(it.page.container.textContent, /no answer/);
  await it.page.rerender(it.it(false));
  await it.harness.act(() => { it.stopCopying(); it.startCopying(post(1)); });
  await it.page.rerender(it.it());
  await it.click('Make the thread');
  assert.equal(it.calls[0].key, it.calls[1].key);
  assert.equal(it.calls[1].channel, 'ch_1', 'the same channel');
  assert.equal(it.copying.value, null, 'the boxes go');
  await it.harness.act(() => it.startCopying(post(1)));
  await it.page.rerender(it.it(false));
  await it.page.rerender(it.it());
  await it.click('Make the thread');
  assert.notEqual(it.calls[2].key, it.calls[1].key, 'a thread that is wanted once more');
});

test('a copy never looks like a post of whoever made it', async (t) => {
  const { authorName, canEdit, writerOf, copiedText, timeline } = await load(t);
  const copy = (n, author) => post(n, { author: 'operator', author_name: '', copied: { author, author_name: author, written_at: `2026-12-27T08:0${n}:00Z`, copy: 1, n, of: 3 } });
  const [one, two, three] = [copy(1, 'ann'), copy(2, 'bob'), copy(3, 'bob')];
  assert.equal(authorName(one), 'ann, copied here by you');
  assert.equal(authorName(writerOf(one)), 'ann');
  assert.match(copiedText(one), /^Copied here by you, /);
  assert.equal(canEdit(one), false);
  const agents = post(1, { author: 'agt_2', author_name: 'ann, copied here by bob', copied: { ...one.copied, by: 'bob' } });
  assert.equal(authorName(agents), 'ann, copied here by bob');
  assert.match(copiedText(agents), /^Copied here by bob, /);
  const own = post(4, { author: 'operator' });
  assert.deepEqual(timeline([one, two, three, own]).filter(({ kind }) => kind === 'post').map(({ follows }) => follows), [false, false, true, false]);
});

test('where a post is only told of, a copy has its author too', async (t) => {
  const { shortAuthor } = await load(t);
  assert.equal(shortAuthor({ author: 'operator', author_name: 'ann, copied here by operator', is_copy: true }, 'you'), 'ann, copied here by operator');
  assert.equal(shortAuthor({ author: 'operator' }, 'you'), 'you');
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

test('the posts are folded in the old thread unless one says no, where one can', async (t) => {
  const it = await open(t, 3, { from: 2 });
  const { harness, NewThreadPanel } = it;
  const calls = [];
  const actions = { copyTargets: () => channels, newThread: async (what) => { calls.push(what); throw new Error('no'); } };
  const panel = (canFold) => it.page.rerender(harness.html`<section class="chat-thread-pane"><${NewThreadPanel} feed=${it.feed} actions=${actions} canFold=${canFold} /></section>`);
  await panel(false);
  assert.equal(it.page.container.querySelector('[name="chat-copy-fold"]'), null);
  await it.click('Make the thread');
  await panel(true);
  await it.click('Make the thread');
  await harness.act(async () => { const box = it.page.container.querySelector('[name="chat-copy-fold"]'); box.checked = false; box.dispatchEvent(new harness.window.Event('change', { bubbles: true })); });
  await it.click('Make the thread');
  assert.deepEqual(calls.map(({ fold }) => fold), [undefined, true, undefined]);
});
