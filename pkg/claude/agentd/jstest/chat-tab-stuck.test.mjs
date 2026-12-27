// js/chat-tab-stuck.js and js/chat-tab-stuck-page.js: who is stuck in a terminal, and where it shows.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const agent = (id, title, status, detail = '', groups = ['web']) => ({ agent_id: id, title, online: true, state: { status, status_detail: detail }, groups });

test('on what an agent waits is said by its kind and its tool', async (t) => {
  const harness = await createPreactHarness(t);
  const { stuckOf } = await harness.importDashboardModule('js/chat-tab-agents.js');
  const says = (status, detail) => stuckOf(agent('a', 'ann', status, detail))?.says;
  assert.equal(says('awaiting_permission', 'Bash'), 'asks for a permission: Bash');
  assert.equal(says('awaiting_permission', 'mcp__shop__buy'), 'asks for a permission: mcp__shop__buy');
  assert.equal(says('awaiting_permission', 'permission'), 'asks for a permission', 'no tool is known');
  assert.equal(says('awaiting_permission', 'Claude needs your permission to use Bash'), 'asks for a permission: Bash');
  assert.equal(says('awaiting_permission', 'Claude needs your permission to use AskUserQuestion'), 'asks you a question');
  assert.equal(says('awaiting_permission', 'Claude needs your permission to use ExitPlanMode'), 'asks you to approve its plan');
  assert.equal(says('awaiting_permission', 'Claude needs your permission'), 'asks for a permission', 'a sentence without a tool');
  assert.equal(says('awaiting_permission', 'AskUserQuestion'), 'asks you a question');
  assert.equal(says('awaiting_permission', 'ExitPlanMode'), 'asks you to approve its plan');
  assert.equal(says('awaiting_input', 'Which one?'), 'asks you a question');
  assert.equal(says('working', 'Bash'), undefined);
  assert.equal(stuckOf({ ...agent('a', 'ann', 'awaiting_permission', 'Bash'), online: false }), null);
  assert.equal(stuckOf(undefined), null);
});

test('a folded group counts those under it, and each agent once', async (t) => {
  const harness = await createPreactHarness(t);
  const { stuckIn } = await harness.importDashboardModule('js/chat-tab-stuck.js');
  const node = (members, children = []) => ({ of: { members: members.map((agent_id) => ({ agent_id })) }, children });
  const web = node(['a', 'b'], [node(['a', 'c'], [node(['d'])])]);
  const by = new Map([['a', {}], ['c', {}], ['d', {}]]);
  assert.deepEqual([stuckIn(web, true, by), stuckIn(web, false, by), stuckIn(web, false, new Map()), stuckIn(null, false, by), stuckIn({ children: [] }, false, by)], [1, 3, 0, 0, 0]);
});

test('the mark is at the newest post with a picture, and moves with it', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ PostList }, { StuckContext }, { signal }] = [await harness.importDashboardModule('js/chat-tab-posts.js'), await harness.importDashboardModule('js/chat-tab-agents.js'), harness.signals];
  const post = (seq, author, minute, extra = {}) => ({ id: `po_${seq}`, seq, author, author_name: author, body: `p${seq}`, created_at: new Date(2026, 5, 16, 10, minute).toISOString(), ...extra });
  // b writes twice in a row: the second has no picture of its own.
  const view = signal({ phase: 'ready', error: null, posts: [post(1, 'a', 0), post(2, 'b', 1), post(3, 'b', 2), post(4, 'c', 3)], older: false, newer: false });
  const feed = { view, loadOlder: async () => {}, loadNewer: async () => {} };
  const opened = [];
  const stuck = signal({ all: [], by: new Map([['a', { id: 'a', name: 'ann', says: 'asks you a question' }], ['b', { id: 'b', name: 'bob', says: 'asks for a permission: Bash' }]]), open: (id) => opened.push(id) });
  const Shown = () => harness.html`<${StuckContext.Provider} value=${stuck.value}><${PostList} feed=${feed} label="Posts" /><//>`;
  const mounted = await harness.mount(harness.html`<${Shown} />`);
  const marks = () => [...mounted.container.querySelectorAll('.chat-stuck')].map((mark) => mark.closest('.chat-post').dataset.post);
  assert.deepEqual(marks(), ['po_1', 'po_2']);
  const mark = mounted.container.querySelector('[data-post="po_2"] .chat-stuck');
  assert.equal(mark.getAttribute('aria-label'), 'bob is stuck in its terminal and asks for a permission: Bash. Open the terminal');
  await harness.act(() => mark.click());
  assert.deepEqual(opened, ['b']);
  await harness.act(() => { view.value = { ...view.value, posts: [...view.value.posts, post(5, 'b', 40)] }; });
  assert.deepEqual(marks(), ['po_1', 'po_5']);
  await harness.act(() => { stuck.value = { ...stuck.value, by: new Map([['a', stuck.value.by.get('a')]]) }; });
  assert.deepEqual(marks(), ['po_1']);
  await mounted.unmount();
});

test('a post that is folded as done has no picture: the mark is at the one before it', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostList } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { StuckContext } = await harness.importDashboardModule('js/chat-tab-agents.js');
  const { unfold } = await harness.importDashboardModule('js/chat-tab-folds.js');
  const post = (seq, done) => ({ id: `po_${seq}`, seq, author: 'a', author_name: 'ann', body: `p${seq}`, created_at: new Date(2026, 5, 16, 10, seq * 20).toISOString(), ...(done ? { state: { thread: `po_${seq}`, done: true, replies: 1, version: 1 } } : {}) });
  const view = harness.signals.signal({ phase: 'ready', error: null, posts: [post(1), post(2, true)], older: false, newer: false });
  const feed = { view, loadOlder: async () => {}, loadNewer: async () => {} };
  const stuck = { all: [], by: new Map([['a', { id: 'a', name: 'ann', says: 'asks you a question' }]]), open() {} };
  const mounted = await harness.mount(harness.html`<${StuckContext.Provider} value=${stuck}><${PostList} feed=${feed} label="Posts" onThread=${() => {}} /><//>`);
  const marks = () => [...mounted.container.querySelectorAll('.chat-stuck')].map((mark) => mark.closest('.chat-post').dataset.post);
  assert.deepEqual(marks(), ['po_1']);
  await harness.act(() => unfold('po_2'));
  assert.deepEqual(marks(), ['po_2']);
  await harness.act(() => unfold('po_2', false));
  await harness.act(() => { view.value = { ...view.value, posts: [post(1), post(2, true), post(3, true), post(4, true)] }; });
  assert.deepEqual(marks(), ['po_1'], 'also when they are a run');
  await mounted.unmount();
});

test('who has been stuck the longest is first, and who has no known start is last', async (t) => {
  const harness = await createPreactHarness(t);
  const { stuckAgents } = await harness.importDashboardModule('js/chat-tab-agents.js');
  const since = (one, at) => ({ ...one, state: { ...one.state, ...(at ? { awaiting_since: at } : {}) } });
  const agents = [since(agent('u', 'amy', 'awaiting_input')), since(agent('n', 'ben', 'awaiting_input'), '2026-06-16T10:05:00Z'), since(agent('o', 'zoe', 'awaiting_input'), '2026-06-16T09:00:00Z'), agent('w', 'wim', 'working')];
  assert.deepEqual(stuckAgents({ agents }).map(({ id, since: at }) => [id, at]), [['o', Date.parse('2026-06-16T09:00:00Z')], ['n', Date.parse('2026-06-16T10:05:00Z')], ['u', 0]]);
});

test('for how long counts on by itself, and only itself is drawn anew', async (t) => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: Date.parse('2026-06-16T10:00:30Z') });
  const harness = await createPreactHarness(t);
  const [{ StuckBar, StuckFor, forHowLong }, { StuckContext }] = [await harness.importDashboardModule('js/chat-tab-stuck.js'), await harness.importDashboardModule('js/chat-tab-agents.js')];
  const min = 60_000;
  assert.deepEqual([-5 * min, 59_999, min, 59 * min, 60 * min, 135 * min, 24 * 60 * min, 49 * 60 * min].map(forHowLong), ['just now', 'just now', 'for 1 min', 'for 59 min', 'for 1 h', 'for 2 h 15 min', 'for a day', 'for 2 days']);

  let drawn = 0;
  const its = { id: 'a', name: 'ann', says: 'asks for a permission: Bash', since: Date.parse('2026-06-16T09:55:00Z') };
  const Shown = () => { drawn += 1; return harness.html`<${StuckContext.Provider} value=${{ all: [its], by: new Map([['a', its]]) }}><${StuckBar} about=${['a']} /><//>`; };
  const mounted = await harness.mount(harness.html`<${Shown} />`);
  const says = () => mounted.container.querySelector('.chat-stuck-for').textContent;
  assert.equal(says(), 'for 5 min');
  await harness.act(() => t.mock.timers.tick(29_000));
  assert.equal(says(), 'for 5 min');
  await harness.act(() => t.mock.timers.tick(1_000));
  assert.equal(says(), 'for 6 min');
  await harness.act(() => t.mock.timers.tick(min));
  assert.equal(says(), 'for 7 min');
  assert.equal(drawn, 1);
  assert.equal(mounted.container.querySelector('[role="status"]').textContent, 'ann asks for a permission: Bash', 'the time is not read aloud each minute');
  await mounted.unmount();

  const unknown = await harness.mount(harness.html`<${StuckFor} since=${0} before=" · " />`);
  assert.equal(unknown.container.textContent, '');
  await unknown.unmount();
});

test('the page says for how long at each agent', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.parse('2026-06-16T10:00:00Z') });
  const harness = await createPreactHarness(t);
  const [{ StuckPane }, { StuckContext, stuckAgents }] = [await harness.importDashboardModule('js/chat-tab-stuck-page.js'), await harness.importDashboardModule('js/chat-tab-agents.js')];
  const waits = agent('b', 'ben', 'awaiting_permission', 'Bash');
  waits.state.awaiting_since = '2026-06-16T09:54:00Z';
  const all = stuckAgents({ agents: [agent('a', 'amy', 'awaiting_input'), waits] });
  const mounted = await harness.mount(harness.html`<${StuckContext.Provider} value=${{ all, by: new Map(), open() {}, message() {} }}><${StuckPane} onBack=${() => {}} /><//>`);
  assert.deepEqual([...mounted.container.querySelectorAll('.chat-stuck-about')].map((row) => row.textContent), ['benpermission: Bashfor 6 min · # web', 'amyasks you a question# web']);
  await mounted.unmount();
});
