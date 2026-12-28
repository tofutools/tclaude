import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (n, done) => ({ id: `po_${n}`, seq: n, version: n, author: 'operator', author_name: 'you', body: `post ${n}`, created_at: at(n), state: { thread: `po_${n}`, replies: 1, done } });

// setup is a channel of posts that are done or not.
async function setup(t, dones) {
  const harness = await createPreactHarness(t);
  const { PostList, useOpening } = await harness.importDashboardModule('js/chat-tab-posts.js');
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const { FilterContext } = await harness.importDashboardModule('js/chat-tab-filter.js');
  const filter = harness.signals.signal(''); // what the filter of the channel is
  const Filtered = ({ children }) => harness.html`<${FilterContext.Provider} value=${{ item: filter.value }}>${children}<//>`;
  const now = (which) => ({ posts: which.map((done, index) => post(index + 1, done)), older: false, loadingOlder: false, phase: 'ready', newer: false });
  const view = harness.signals.signal(now(dones));
  const writing = { actions: { setDone() {}, remove() {} }, people: [] };
  const open = harness.signals.signal(null); // the first post of the thread beside it
  const onThread = () => {};
  const news = harness.signals.signal(null);
  const List = () => { const opening = useOpening(open.value?.id || ''); return there.value && harness.html`<${PostList} opening=${opening} openThread=${open.value?.id || ''} openPost=${open.value} news=${news.value} feed=${{ view, loadOlder() {}, loadNewer() {} }} label="x" onThread=${onThread} writing=${writing} />`; };
  const there = harness.signals.signal(true); // the list, which goes while another filter loads
  const mounted = await harness.mount(harness.html`<${Filtered}><div class="chat-channel-pane"><${List} /></div><//>`);
  const root = mounted.container;
  const act = async (run) => { await harness.act(run); await harness.act(async () => { for (let i = 0; i < 40; i += 1) await Promise.resolve(); }); };
  const button = (n, text) => [...root.querySelectorAll(`article[data-post="po_${n}"] button`)].find((one) => one.getAttribute('aria-label') === text || one.textContent.trim() === text);
  // show is what the daemon answers: these posts, of n, with what is different in them.
  const show = (item, posts, more = {}) => act(() => harness.signals.batch(() => { filter.value = item; view.value = { ...now([]), ...more, posts: posts.map(([n, done, more]) => ({ ...post(n, done), ...more })) }; }));
  const thread = (n, done) => act(() => { open.value = n ? post(n, done) : null; });
  return { thread, setView: (on) => { there.value = on; }, harness, mounted, root, news, show, act, button, set: (which) => act(() => { view.value = now(which); }), focused: () => harness.document.activeElement };
}

test('a post that is being changed keeps its field when it is done between two done ones', async (t) => {
  const { root, act, button, set, mounted } = await setup(t, [true, false, true]);
  await act(() => button(2, 'Edit').click());
  await set([true, true, true]);
  assert.ok(root.querySelector('.chat-edit'));
  assert.equal(root.querySelector('.chat-done-run'), null);
  await act(() => [...root.querySelectorAll('.chat-edit button')].find((one) => one.textContent === 'Cancel').click());
  assert.ok(root.querySelector('.chat-done-run'));
  await mounted.unmount();
});

test('the focus goes along into a run, and stays with a post in an opened one', async (t) => {
  const { root, act, button, set, focused, mounted } = await setup(t, [true, false, true]);
  button(2, 'Mark done').focus();
  await set([true, true, true]);
  const line = root.querySelector('.chat-done-run button');
  assert.equal(focused(), line);
  assert.match(line.textContent, /3 DONE.*post 1 · post 2 · post 3/);
  await act(() => line.click());
  const row = () => root.querySelector('article[data-post="po_1"]');
  row().querySelector('.chat-folded-line').focus();
  await act(() => row().querySelector('.chat-folded-line').click());
  assert.equal(focused(), row().querySelector('.chat-fold'));
  await act(() => row().querySelector('.chat-fold').click());
  assert.equal(focused(), row().querySelector('.chat-folded-line'));
  await mounted.unmount();
});

test('under a filter each done post has its own line, and one with a found answer is not folded', async (t) => {
  const { root, show, mounted } = await setup(t, [true, true, true]);
  assert.ok(root.querySelector('.chat-done-run'));
  // 2 to 4 are not done, and the filter hides them.
  await show('q=x', [[1, true], [5, true, { found: { post: 'po_9', seq: 9, author: 'operator', created_at: at(9), piece: [{ text: 'the ' }, { text: 'x', match: true }] } }], [6, true], [7, true], [8, true]]);
  assert.equal(root.querySelector('.chat-done-run'), null);
  assert.equal(root.querySelectorAll('.chat-post-folded').length, 4);
  assert.match(root.querySelector('article[data-post="po_5"] .chat-found-answer').textContent, /the x$/);
  assert.match(root.querySelector('article[data-post="po_5"]').textContent, /post 5/);
  await show('', [[1, true], [2, false], [3, false], [4, false], [5, true], [6, true], [7, true], [8, true]]);
  assert.deepEqual(root.querySelector('.chat-done-run').dataset.posts, 'po_5 po_6 po_7 po_8');
  await mounted.unmount();
});

test('with done ones hidden, a proposed thread stays until it is done; then the list has the focus', async (t) => {
  const { root, show, button, focused, mounted } = await setup(t, []);
  await show('open=1', [[1, false], [2, false], [3, false]]);
  const proposed = { state: { thread: 'po_2', replies: 1, done: false, proposed: { by: { id: 'agt_a', name: 'ann' }, to: { id: 'operator', name: 'operator' }, at: at(9) } } };
  await show('open=1', [[1, false], [2, false, proposed], [3, false]]);
  assert.match(root.querySelector('article[data-post="po_2"] .chat-proposed').textContent, /ann thinks so/);
  button(2, '✓ Confirm').focus();
  await show('open=1', [[1, false], [3, false]]);
  assert.equal(focused(), root.querySelector('.chat-scroll'));
  await mounted.unmount();
});

test('the post of the open thread shows at its place, whatever a filter hides, until the thread closes', async (t) => {
  const { root, show, thread, mounted } = await setup(t, [false]);
  const ids = () => [...root.querySelectorAll('[data-post]')].map((row) => row.dataset.post);
  await show('open=1', [[1, false], [4, false]]);
  await thread(2, true);
  assert.deepEqual(ids(), ['po_1', 'po_2', 'po_4']);
  assert.ok(root.querySelector('[data-post="po_2"]').matches('.chat-post-open'));
  assert.ok(root.querySelector('[data-post="po_2"] .chat-folded-line'), 'folded, as it is done');
  await thread(3, true);
  assert.deepEqual(ids(), ['po_1', 'po_3', 'po_4']);
  await thread(0);
  assert.deepEqual(ids(), ['po_1', 'po_4']);
  // Marked done while it is open: it is where it was.
  await thread(4, false);
  await show('open=1', [[1, false]]);
  assert.deepEqual(ids(), ['po_1', 'po_4']);
  await show('open=1', []);
  assert.deepEqual(ids(), ['po_4']);
  assert.doesNotMatch(root.textContent, /No post fits/);
  await mounted.unmount();
});

test('a run opens for the thread that is open in it, and one that was opened stays so', async (t) => {
  const { root, act, thread, mounted } = await setup(t, [true, true, true, false]);
  const run = () => root.querySelector('.chat-done-run button').getAttribute('aria-expanded');
  assert.equal(run(), 'false');
  await thread(2, true);
  assert.equal(run(), 'true');
  assert.ok(root.querySelector('[data-post="po_2"]').matches('.chat-post-open'));
  await thread(0);
  assert.equal(run(), 'false');
  await act(() => root.querySelector('.chat-done-run button').click());
  await thread(2, true);
  await thread(0);
  assert.equal(run(), 'true');
  await mounted.unmount();
});

test('an open thread is not put next to posts that are not loaded yet', async (t) => {
  const harness = await createPreactHarness(t);
  const { withOpen } = await harness.importDashboardModule('js/chat-tab-model.js');
  const seqs = (...args) => withOpen(...args).map(({ seq }) => seq);
  const some = [post(5), post(8)];
  assert.deepEqual(seqs(some, post(2), { older: true }), [5, 8]);
  assert.deepEqual(seqs(some, post(2)), [2, 5, 8]);
  assert.deepEqual(seqs(some, post(9), { newer: true }), [5, 8]);
  assert.deepEqual(seqs(some, post(9), { older: true }), [5, 8, 9]);
  assert.deepEqual(seqs(some, post(6), { older: true, newer: true }), [5, 6, 8]);
  assert.deepEqual(seqs([], post(6), { older: true }), []);
  assert.equal(withOpen(some, post(5)), some);
  assert.equal(withOpen(some, null), some);
});

test('what came in a done thread has a small grey sign and no number', async (t) => {
  const { harness, root, act, news, set, mounted } = await setup(t, [true, false, true]);
  const { newsByThread } = await harness.importDashboardModule('js/chat-tab-model.js');
  const say = (unread) => act(() => { news.value = newsByThread(unread); });
  await say({ posts: 0, named: 2, threads: { po_2: { named: 2 } }, quiet: { po_1: { named: 1 }, po_3: { named: 2 } } });
  const sign = (n) => root.querySelector(`article[data-post="po_${n}"] .chat-quiet`);
  assert.equal(sign(1).getAttribute('title'), '1 new since you last looked, in what is done');
  assert.equal(root.querySelector('article[data-post="po_1"] .ui-badge-warn'), null);
  assert.equal(root.querySelector('article[data-post="po_2"] .ui-badge-warn').textContent, '2');
  assert.equal(sign(2), null);
  // Unfolded, it is on the thread's button.
  await act(() => root.querySelector('article[data-post="po_1"] .chat-folded-line').click());
  assert.ok(root.querySelector('article[data-post="po_1"] .chat-thread-chip .chat-quiet'));
  await act(() => root.querySelector('article[data-post="po_1"] .chat-fold').click());
  // A run has one for all, and none when they were seen.
  await say({ quiet: { po_1: { named: 1 }, po_3: { named: 2 } } });
  await set([true, true, true]);
  assert.match(root.querySelector('.chat-done-run .chat-quiet').getAttribute('title'), /^3 new/);
  assert.equal(root.querySelector('.ui-badge-warn'), null);
  await say(undefined);
  assert.equal(root.querySelector('.chat-quiet'), null);
  await mounted.unmount();
});

test('the note at the top of the channel leaves out what is in done threads', async (t) => {
  const harness = await createPreactHarness(t);
  const { newsInThreads, unreadOf } = await harness.importDashboardModule('js/chat-tab-model.js');
  const quiet = { po_1: { named: 3, read_seq: 1, last_seq: 9 } };
  assert.equal(newsInThreads({ posts: 0, named: 0, quiet }), null);
  assert.deepEqual(unreadOf({ posts: 0, named: 0, quiet }), { isNew: false, named: 0, text: '' });
  assert.deepEqual(newsInThreads({ posts: 1, named: 1, threads: { po_2: { named: 1, last_seq: 4 } }, quiet }), { next: 'po_2', text: '1 new for you', where: 'in a thread' });
});

test('the channel goes to the post as its thread opens, and not when a page with it is loaded later', async (t) => {
  const { harness, root, act, show, thread, mounted } = await setup(t, [false]);
  const upTo = (first) => Array.from({ length: 15 - first }, (_, index) => [first + index, false]);
  await show('', upTo(5), { older: true });
  // Rows of 60 in a view of 200.
  const box = root.querySelector('.chat-scroll');
  const rows = () => [...root.querySelectorAll('[data-post]')];
  const proto = harness.window.Element.prototype;
  const was = proto.getBoundingClientRect;
  t.after(() => { proto.getBoundingClientRect = was; });
  proto.getBoundingClientRect = function rect() {
    const top = this.matches('[data-post]') ? rows().indexOf(this) * 60 - box.scrollTop : 0;
    const height = this.matches('[data-post]') ? 60 : 200;
    return { top, height, bottom: top + height, left: 0, right: 0, width: 0 };
  };
  let tall = 200;
  Object.defineProperty(box, 'clientHeight', { get: () => tall });
  Object.defineProperty(box, 'scrollHeight', { get: () => rows().length * 60 });
  let scrolled = 0;
  Object.defineProperty(box, 'scrollTop', { get: () => scrolled, set: (to) => { scrolled = Math.max(0, Math.min(to, box.scrollHeight - tall)); } });
  const topOf = (n) => root.querySelector(`[data-post="po_${n}"]`).getBoundingClientRect().top;
  const scrollTo = (top) => act(() => { harness.fireEvent(box, 'keydown'); box.scrollTop = top; harness.fireEvent(box, 'scroll'); });
  await scrollTo(130);
  const at = topOf(8);
  await thread(2, false);
  assert.equal(topOf(8), at, 'it is not loaded: the channel stays');
  await show('', upTo(1));
  assert.equal(topOf(8), at, 'loaded now, while one reads here');
  await thread(1, false);
  assert.ok(topOf(1) >= 0 && topOf(1) < 200, 'opened: it is in view');
  await scrollTo(400);
  const last = topOf(9);
  await show('', upTo(1));
  assert.equal(topOf(9), last, 'scrolled away since');
  // At the end, a post in view is opened: the channel stays there. One out of view is gone to.
  await scrollTo(640);
  await thread(13, false);
  assert.equal(box.scrollTop, 640);
  await scrollTo(640);
  await thread(3, false);
  assert.ok(topOf(3) >= 0 && topOf(3) < 200);
  // The field below grows and shrinks: a scroll that comes with it is nobody's, and the end stays
  // the end. Scrolled up, the place stays.
  const field = (height) => act(() => { tall = height; harness.fireEvent(box, 'scroll'); });
  await scrollTo(640);
  await field(140);
  assert.equal(box.scrollTop, 700);
  await field(200);
  await field(140);
  assert.equal(box.scrollTop, 700);
  await scrollTo(300);
  await field(200);
  assert.equal(box.scrollTop, 300);
  await mounted.unmount();
});

test('the top of a channel says how many threads are open', async (t) => {
  const harness = await createPreactHarness(t);
  const { channelFacts } = await harness.importDashboardModule('js/chat-tab-panes.js');
  const facts = (count, more = {}) => channelFacts({ id: 'ch_1', kind: 'main', address: 'ch:web/main', open_threads: count, ...more }, { agents: [{ agent_id: 'agt_a', online: true }] }, ['agt_a']);
  assert.equal(facts(4), 'open · 1 member, 1 online · 4 open threads');
  assert.equal(facts(1), 'open · 1 member, 1 online · 1 open thread');
  assert.equal(facts(undefined), 'open · 1 member, 1 online');
  assert.equal(facts(0, { links_in: ['app', 'ops'] }), 'open · also app and ops by a link · 1 member, 1 online');
  assert.equal(facts(0, { links_in: ['app', 'ops', 'web'] }), 'open · also 3 groups by a link · 1 member, 1 online');
  assert.equal(facts(2, { kind: 'direct', address: 'dm:agt_a' }).split(' · ').at(-1), '2 open threads');
});

test('the channel goes to a thread in a run once that is open, and not again when the list begins anew', async (t) => {
  const { harness, root, act, setView, thread, mounted } = await setup(t, Array(12).fill(true));
  const layout = () => {
    const box = root.querySelector('.chat-scroll');
    Object.defineProperty(box, 'clientHeight', { configurable: true, get: () => 200 });
    Object.defineProperty(box, 'scrollHeight', { configurable: true, get: () => root.querySelectorAll('[data-post]').length * 60 });
    return box;
  };
  const proto = harness.window.Element.prototype;
  const was = proto.getBoundingClientRect;
  t.after(() => { proto.getBoundingClientRect = was; });
  proto.getBoundingClientRect = function rect() {
    const row = this.matches('[data-post]');
    const top = row ? [...root.querySelectorAll('[data-post]')].indexOf(this) * 60 - root.querySelector('.chat-scroll').scrollTop : 0;
    return { top, height: row ? 60 : 200, bottom: top + (row ? 60 : 200), left: 0, right: 0, width: 0 };
  };
  const box = layout();
  await thread(9, true);
  const top = root.querySelector('article[data-post="po_9"]').getBoundingClientRect().top;
  assert.ok(top >= 0 && top < 200, `the run is open, and the post in view: ${top}`);
  // Another filter: a new list, at its end.
  await act(() => setView(false));
  await act(() => setView(true));
  const next = layout();
  assert.notEqual(next, box);
  await act(() => {});
  assert.ok(!(next.scrollTop > 0 && next.scrollTop < 500), `not gone to again: ${next.scrollTop}`);
  await mounted.unmount();
});

test('the day is shown while one is further up, and not over the first post of a thread', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostList } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const view = harness.signals.signal({ posts: Array.from({ length: 12 }, (_, n) => post(n + 2)), older: false, loadingOlder: false, phase: 'ready', newer: false });
  const before = harness.html`<div class="chat-first"><article class="chat-post" data-post="po_1">the first</article></div>`;
  const mounted = await harness.mount(harness.html`<${PostList} feed=${{ view, loadOlder() {}, loadNewer() {} }} label="x" since=${at(1)} before=${before} />`);
  const root = mounted.container;
  const box = root.querySelector('.chat-scroll');
  const rows = () => [...root.querySelectorAll('.chat-scroll-content > *')];
  const proto = harness.window.Element.prototype;
  const was = proto.getBoundingClientRect;
  t.after(() => { proto.getBoundingClientRect = was; });
  // Whatever is in a row is as high as the row: 60, in a view of 200.
  proto.getBoundingClientRect = function rect() {
    const row = rows().findIndex((one) => one.contains(this));
    const top = row < 0 ? 0 : row * 60 - box.scrollTop;
    const height = row < 0 ? 200 : 60;
    return { top, height, bottom: top + height, left: 0, right: 0, width: 0 };
  };
  Object.defineProperty(box, 'clientHeight', { get: () => 200 });
  Object.defineProperty(box, 'scrollHeight', { get: () => rows().length * 60 });
  const scrollTo = (top) => harness.act(() => { harness.fireEvent(box, 'keydown'); box.scrollTop = top; harness.fireEvent(box, 'scroll'); });
  const last = root.querySelector('article[data-post="po_5"]');
  await scrollTo(rows().findIndex((one) => one.contains(last)) * 60);
  assert.ok(root.querySelector('.chat-over'), 'at an answer');
  await scrollTo(0);
  assert.equal(root.querySelector('.chat-over'), null, 'at the first post');
  await mounted.unmount();
});
