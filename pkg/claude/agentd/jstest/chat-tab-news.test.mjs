// js/chat-tab-news.js: the threads with news in a channel, the arrows and the marks that lead to them.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const post = (seq) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`, created_at: new Date(2026, 5, 16, 10, seq).toISOString() });
const news = (...seqs) => ({ posts: 0, named: seqs.length, threads: Object.fromEntries(seqs.map((seq) => [`po_${seq}`, { named: 1, read_seq: 0, last_seq: 100 - seq, seq }])) });
const load = async (t) => {
  const harness = await createPreactHarness(t);
  return { harness, ...await harness.importDashboardModule('js/chat-tab-news.js') };
};

test('the threads with news stand by their place, loaded or not', async (t) => {
  const { threadPlaces } = await load(t);
  const view = { posts: [post(10), post(11), post(12)], older: true, newer: true };
  const places = (more, open) => threadPlaces(news(12, 3, 40, 10), open, { ...view, ...more }).map(({ id, at }) => `${id} ${at}`);
  assert.deepEqual(places(), ['po_3 older', 'po_10 here', 'po_12 here', 'po_40 newer']);
  assert.deepEqual(places({}, 'po_10'), ['po_3 older', 'po_12 here', 'po_40 newer'], 'but for the open one');
  assert.deepEqual(places({ filter: {} }), ['po_10 here', 'po_12 here'], 'with a filter those that it shows');
  assert.deepEqual(places({ older: false, newer: false }), ['po_10 here', 'po_12 here'], 'what is nowhere has no place');
  const { po_3: old } = news(3).threads;
  delete old.seq;
  assert.deepEqual(threadPlaces({ threads: { po_3: old } }, '', view), [], 'a daemon that does not say where');
});

test('an arrow leads to the next one out of view, from there to its neighbour, and round', async (t) => {
  const { nextPlace } = await load(t);
  const places = ['a', 'b', 'c', 'd'].map((id) => ({ id }));
  const side = { a: -1, b: -1, c: 0, d: 1 };
  const next = (way, at = '') => nextPlace(places, way, { at, sideOf: ({ id }) => side[id] }).id;
  assert.deepEqual([next(1), next(-1)], ['d', 'b'], 'past what is seen');
  assert.deepEqual([next(1, 'c'), next(-1, 'c')], ['d', 'b']);
  assert.deepEqual([next(1, 'a'), next(-1, 'a')], ['d', 'b'], 'somebody has scrolled away from it');
  side.d = 0;
  assert.deepEqual([next(1), next(1, 'd')], ['a', 'a'], 'after the last one the first');
  side.a = 0;
  assert.equal(next(-1, 'a'), 'd');
  assert.equal(nextPlace([{ id: 'x' }], 1, { at: 'x', sideOf: () => 0 }).id, 'x', 'a single one again');
});

test('marks that are close are one', async (t) => {
  const { marksOf } = await load(t);
  const marks = marksOf([{ id: 'o', at: 'older', y: 0 }, { id: 'p', at: 'older', y: 0 }, { id: 'a', at: 'here', y: 2 }, { id: 'b', at: 'here', y: 60 }, { id: 'c', at: 'here', y: 66 }, { id: 'n', at: 'newer', y: 200 }], 200);
  assert.deepEqual(marks.map(({ y, places }) => [y, places.map(({ id }) => id).join('')]), [[7, 'op'], [7, 'a'], [60, 'bc'], [193, 'n']]);
  const beside = (y, by) => marksOf([{ id: 'a', at: 'here', y }, { id: 'o', at: 'here', y: by, open: true }], 200).map((mark) => mark.y);
  assert.deepEqual([beside(60, 100), beside(60, 58), beside(193, 193)], [[60, 100], [60, 50], [193, 183]], 'the open thread’s is one of its own, and takes no other one’s place');
  assert.equal(marksOf([{ id: 'a', at: 'here', y: 100 }, { id: 'b', at: 'here', y: 110 }, { id: 'o', at: 'here', y: 101, open: true }], 200).at(-1).y, 90, 'nor lies between two');
});

// The list of posts is 100 high and each post 40; scrollTop is where it is.
async function pane(t, unread, { phone = false, open = 0 } = {}) {
  const harness = await createPreactHarness(t);
  const { ChannelPane } = await harness.importDashboardModule('js/chat-tab-panes.js');
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const { createJump, showInChannel } = await harness.importDashboardModule('js/chat-tab-news.js');
  const jump = createJump();
  const all = Array.from({ length: 30 }, (_, i) => post(i + 1));
  const proto = Object.getPrototypeOf(Object.getPrototypeOf(harness.window.document.createElement('div')));
  const sizes = { clientHeight: 100, scrollHeight: 400 };
  for (const [key, value] of Object.entries(sizes)) Object.defineProperty(proto, key, { configurable: true, get() { return this.className === 'chat-scroll' ? value : 0; } });
  Object.defineProperty(proto, 'scrollTop', { configurable: true, get() { return this.scrolled || 0; }, set(to) { this.scrolled = Math.max(0, to); } });
  proto.getBoundingClientRect = function rect() {
    const box = this.closest?.('.chat-scroll');
    const row = this.closest?.('[data-post]');
    const at = row && box ? [...box.querySelectorAll('article[data-post]')].indexOf(row) * 40 - (box.scrollTop || 0) : 0;
    const height = row ? 40 : 100;
    return { top: at, bottom: at + height, left: 0, right: 0, width: 0, height };
  };
  t.after(() => { delete proto.getBoundingClientRect; for (const key of [...Object.keys(sizes), 'scrollTop']) delete proto[key]; });
  const view = harness.signals.signal({ phase: 'ready', posts: all.slice(20), older: true, newer: false, loadingOlder: false, error: null });
  const asked = [];
  // As the feed does it: of what is asked for meanwhile, the last counts. hold keeps the answers back.
  const net = { hold: null, wish: 0, pending: 0 };
  const feed = { view, loadOlder() {}, loadNewer() {}, moving: () => net.pending > 0, toNewest: () => feed.openAt(0), async openAt(seq) {
    asked.push(seq);
    net.wish += 1;
    net.pending += 1;
    const mine = net.wish;
    await net.hold;
    net.pending -= 1;
    if (mine !== net.wish) return;
    view.value = { ...view.value, ...(seq && seq < 20 ? { posts: all.slice(0, 10), older: false, newer: true } : { posts: all.slice(20), older: true, newer: false }) };
  } };
  const opened = [];
  const channel = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', address: 'ch:web/main', version: 30, unread };
  const { container } = await harness.mount(harness.html`<${ChannelPane} channel=${channel} feed=${feed} snapshot=${{ agents: [], groups: [] }} openThread=${open ? `po_${open}` : ''} openPost=${open ? all[open - 1] : null} jump=${jump} here=${() => true} onThread=${(id) => opened.push(id)} writing=${{ phone, people: [], members: [], actions: {}, drafts: { of: () => harness.signals.signal({ text: '', files: [] }) }, about: null }} />`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  await settle();
  const press = async (button) => { await harness.act(() => button.click()); await settle(); };
  return { jump, showInChannel, container, harness, net, view, all, asked, opened, press, settle, arrow: (way) => press(container.querySelector(`[aria-label="Scroll ${way} to a thread with news"]`)),
    lit: () => container.querySelector('.chat-post-found')?.dataset.post, count: () => container.querySelector('.chat-news-count')?.textContent, marks: () => [...container.querySelectorAll('.chat-marks > button')] };
}

test('the arrows and marks go to a thread, also in older posts, and open nothing', async (t) => {
  const { arrow, asked, count, lit, marks, opened, press } = await pane(t, news(3, 24, 28));
  assert.deepEqual([count(), lit()], ['', undefined]);
  assert.deepEqual(marks().map(({ title }) => title), ['1 in older posts', 'post 24', 'post 28']);
  await press(marks()[1]);
  assert.deepEqual([count(), lit()], ['2 of 3', 'po_24']);
  await arrow('down');
  assert.deepEqual([count(), lit(), asked.length], ['3 of 3', 'po_28', 0]);
  await arrow('down');
  assert.deepEqual([count(), lit(), asked], ['1 of 3', 'po_3', [3]], 'round, and fetched');
  assert.deepEqual(marks().map(({ title }) => title), ['post 3', '2 in newer posts']);
  assert.deepEqual(opened, []);
});

test('while posts are fetched the last click counts', async (t) => {
  const { arrow, asked, container, count, harness, lit, marks, net, press, settle } = await pane(t, news(3, 24, 28));
  const toast = (await harness.importDashboardModule('js/shell-state.js')).shellState.toast;
  let go;
  const hold = () => { net.hold = new Promise((done) => { go = done; }); };
  const answer = async () => { await harness.act(() => { net.hold = null; go(); }); await settle(); };
  hold();
  await press(marks()[0]);
  await press(marks()[2]);
  assert.equal(lit(), undefined);
  await answer();
  assert.deepEqual([count(), lit(), asked], ['3 of 3', 'po_28', [3, 28]], 'one that is loaded, too');
  await arrow('down');
  assert.equal(lit(), 'po_3');
  hold();
  await press(marks().at(-1));
  await press(container.querySelector('.chat-newer'));
  await answer();
  assert.equal(asked.at(-1), 0);
  assert.equal(count(), '1 of 3', 'the end was asked for last');
  assert.equal(toast.value.message, '', 'nothing is missing');
});

test('the wheel over a mark lets go of the thread that was gone to', async (t) => {
  const { all, container, harness, marks, press, settle, view } = await pane(t, news(24, 28));
  await press(marks()[0]);
  const box = container.querySelector('.chat-scroll');
  const at = box.scrollTop;
  // This DOM has no onwheel, so Preact listens for 'Wheel'.
  const wheel = new harness.window.Event('onwheel' in box ? 'wheel' : 'Wheel', { bubbles: true });
  wheel.deltaY = 90;
  await harness.act(() => container.querySelector('.chat-marks > button').dispatchEvent(wheel));
  await harness.act(() => box.dispatchEvent(new harness.window.Event('scroll')));
  assert.equal(box.scrollTop, at + 90);
  await harness.act(() => { view.value = { ...view.value, posts: [...all.slice(20), post(31)] }; });
  await settle();
  assert.equal(box.scrollTop, at + 90, 'a new post does not take it back');
});

test('a mark that is dragged scrolls as the handle of the bar does, and goes nowhere', async (t) => {
  const { container, count, harness, lit, marks, press, settle } = await pane(t, news(24, 28));
  const box = container.querySelector('.chat-scroll');
  const mark = marks()[0];
  const held = [];
  container.querySelector('.chat-marks').setPointerCapture = (id) => held.push(id);
  const down = (clientY) => harness.act(() => harness.fireEvent(mark, 'onpointerdown' in box ? 'pointerdown' : 'PointerDown', { clientY, button: 0, pointerId: 7 }));
  // A quick hand has left the mark by then.
  const send = (type, clientY) => harness.act(() => harness.fireEvent(harness.window.document.body, type, { clientY, pointerId: 7 }));
  box.scrollTop = 40;
  await down(50);
  await send('pointermove', 53);
  assert.deepEqual([box.scrollTop, held], [40, []], 'a hand that shakes');
  await send('pointermove', 60);
  await send('pointermove', 70);
  assert.deepEqual([box.scrollTop, held], [120, [7]], '400 of posts in a bar of 100: four for each');
  await send('pointerup', 70);
  await press(mark);
  assert.deepEqual([count(), lit()], ['', undefined], 'the click at its end');
  await send('pointermove', 90);
  assert.equal(box.scrollTop, 120, 'it was let go');
  await down(50);
  await send('pointermove', 52);
  await send('pointerup', 52);
  await press(mark);
  await settle();
  assert.equal(lit(), 'po_24', 'a click is one');
});

test('the phone has the arrows and no marks, and without news there is neither', async (t) => {
  const phone = await pane(t, news(24), { phone: true });
  await phone.arrow('up');
  assert.deepEqual([phone.lit(), phone.count(), phone.marks().length], ['po_24', '1 of 1', 0]);
});
test('without news there are no arrows', async (t) => {
  const { container, marks } = await pane(t, undefined);
  assert.equal(container.querySelector('.chat-news-way'), null);
  assert.equal(marks().length, 0);
});

test('the open thread has a mark of its own, which leads there and is no news', async (t) => {
  const { count, lit, marks, opened, press, asked } = await pane(t, news(24, 28), { open: 26 });
  const open = () => marks().find((mark) => mark.className === 'chat-marks-open');
  assert.equal(marks().length, 3);
  assert.equal(open().title, 'The open thread');
  await press(open());
  assert.deepEqual([lit(), count(), asked, opened], ['po_26', '', [], []]);
});

test('an open thread in older posts is marked at the top, and a click fetches it, without any news', async (t) => {
  const { lit, marks, press, asked } = await pane(t, undefined, { open: 4 });
  assert.deepEqual(marks().map((mark) => [mark.className, mark.style.top]), [['chat-marks-open', '7px']]);
  await press(marks()[0]);
  assert.deepEqual([asked, lit()], [[4], 'po_4']);
});

test('the title of a thread leads to its post, at once or when the channel can be seen', async (t) => {
  const { all, asked, harness, jump, lit, settle, showInChannel, view } = await pane(t, undefined, { open: 3 });
  let left = 0;
  const show = async (post) => { await harness.act(() => showInChannel(jump, { ...post, channel_id: 'ch_1' }, () => { left += 1; })); await settle(); };
  const { show: real } = jump.list;
  jump.list.show = () => false;
  await show(all[2]);
  assert.deepEqual([left, jump.wanted.id], [1, 'po_3'], 'it lies over the channel: it is closed');
  jump.list.show = real;
  await harness.act(() => { view.value = { ...view.value }; });
  await settle();
  assert.deepEqual([asked, lit(), jump.wanted], [[3], 'po_3', null]);
  await show(all[2]);
  assert.deepEqual([asked.length, left, jump.wanted], [1, 1, null], 'it can be seen: the thread stays open');
});

test('a filter that hides the post of the open thread is taken off for it', async (t) => {
  const { harness, jump, lit, settle, showInChannel, view, all } = await pane(t, undefined, {});
  let taken = 0;
  jump.showAll = () => { taken += 1; view.value = { ...view.value, filter: null, posts: all.slice(10, 20) }; };
  await harness.act(() => { view.value = { ...view.value, filter: { hidden_new: 0 }, older: false }; });
  await harness.act(() => showInChannel(jump, { ...all[14], channel_id: 'ch_1' })); // it is neither loaded nor found
  await settle();
  assert.deepEqual([taken, lit(), jump.wanted], [1, 'po_15', null]);
});

test('what was wanted of a channel is forgotten with it, and when another thread is opened', async (t) => {
  const { harness, jump, all } = await pane(t, undefined, { open: 26 });
  jump.list.show = () => false;
  const { useWanted } = await harness.importDashboardModule('js/chat-tab-news.js');
  const other = { list: {}, wanted: { ...all[1], channel_id: 'ch_1' } };
  const Pane = ({ open }) => { useWanted(other, 'ch_1', open); return null; };
  const view = await harness.mount(harness.html`<${Pane} open="po_2" />`);
  assert.equal(other.wanted.id, 'po_2');
  await view.rerender(harness.html`<${Pane} open="po_9" />`);
  assert.equal(other.wanted, null);
  other.wanted = { ...all[1], channel_id: 'ch_1' };
  await view.unmount();
  assert.equal(other.wanted, null);
});
