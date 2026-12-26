import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (n, done) => ({ id: `po_${n}`, seq: n, version: n, author: 'operator', author_name: 'you', body: `post ${n}`, created_at: at(n), state: { thread: `po_${n}`, replies: 1, done } });

// setup is a channel of posts that are done or not.
async function setup(t, dones) {
  const harness = await createPreactHarness(t);
  const { PostList } = await harness.importDashboardModule('js/chat-tab-posts.js');
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const { FilterContext } = await harness.importDashboardModule('js/chat-tab-filter.js');
  const filter = harness.signals.signal(''); // what the filter of the channel is
  const Filtered = ({ children }) => harness.html`<${FilterContext.Provider} value=${{ item: filter.value }}>${children}<//>`;
  const now = (which) => ({ posts: which.map((done, index) => post(index + 1, done)), older: false, loadingOlder: false, phase: 'ready', newer: false });
  const view = harness.signals.signal(now(dones));
  const writing = { actions: { setDone() {}, remove() {} }, people: [] };
  const onThread = () => {};
  const news = harness.signals.signal(null);
  const List = () => harness.html`<${PostList} news=${news.value} feed=${{ view, loadOlder() {}, loadNewer() {} }} label="x" onThread=${onThread} writing=${writing} />`;
  const mounted = await harness.mount(harness.html`<${Filtered}><div class="chat-channel-pane"><${List} /></div><//>`);
  const root = mounted.container;
  const act = async (run) => { await harness.act(run); await harness.act(async () => { for (let i = 0; i < 40; i += 1) await Promise.resolve(); }); };
  const button = (n, text) => [...root.querySelectorAll(`article[data-post="po_${n}"] button`)].find((one) => one.textContent.trim() === text);
  // show is what the daemon answers: these posts, of n, with what is different in them.
  const show = (item, posts) => act(() => harness.signals.batch(() => { filter.value = item; view.value = { ...now([]), posts: posts.map(([n, done, more]) => ({ ...post(n, done), ...more })) }; }));
  return { harness, mounted, root, news, show, act, button, set: (which) => act(() => { view.value = now(which); }), focused: () => harness.document.activeElement };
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

test('the top of a channel says how many threads are open', async (t) => {
  const harness = await createPreactHarness(t);
  const { channelFacts } = await harness.importDashboardModule('js/chat-tab-panes.js');
  const facts = (count, more = {}) => channelFacts({ id: 'ch_1', kind: 'main', address: 'ch:web/main', open_threads: count, ...more }, { agents: [{ agent_id: 'agt_a', online: true }] }, ['agt_a']);
  assert.equal(facts(4), 'open · 1 member, 1 online · 4 open threads');
  assert.equal(facts(1), 'open · 1 member, 1 online · 1 open thread');
  assert.equal(facts(undefined), 'open · 1 member, 1 online');
  assert.equal(facts(2, { kind: 'direct', address: 'dm:agt_a' }).split(' · ').at(-1), '2 open threads');
});
