// js/chat-tab-tasks.js: the board tasks of a thread.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const task = (n, more = {}) => ({ id: `tk_0000000${n}`, title: `Task ${n}`, group: 'web', stage_name: 'Next', status: '', ...more });
const DONE = { status: 'done', stage_name: 'Done' };

async function load(t) {
  const harness = await createPreactHarness(t);
  const [tasks, refs] = await Promise.all([harness.importDashboardModule('js/chat-tab-tasks.js'), harness.importDashboardModule('js/chat-tab-refs.js')]);
  return { harness, ...tasks, ...refs };
}
const post = (tasks, more = {}) => ({ id: 'po_1', author: 'operator', state: { thread: 'po_1', replies: 0, done: false, tasks, ...more } });

test('a task is as its board has it now, else as it came; hidden and deleted ones have no title', async (t) => {
  const { harness, tasksOf, allOver, countText } = await load(t);
  const { isThread } = await harness.importDashboardModule('js/chat-tab-model.js');
  const state = { tasks: [task(1), task(2), { id: 'tk_00000003', hidden: true }, { id: 'tk_00000004', gone: 'deleted' }] };
  const now = tasksOf(state, new Map([['tk_00000001', { kind: 'task', ...task(1, DONE) }], ['tk_00000002', { id: 'tk_00000002', hidden: true }]]));
  assert.deepEqual(now.map(({ status, title }) => [status, title]), [['done', 'Task 1'], ['', 'Task 2'], [undefined, undefined], [undefined, undefined]]);
  assert.equal(countText(now), '4 tasks, 1 done, 1 deleted');
  assert.equal(countText([task(1, DONE), task(2, { status: 'dropped' }), task(3)]), '3 tasks, 1 done, 1 dropped');
  assert.equal(countText([task(1), task(2, { status: 'dropped' })]), '2 tasks, 1 dropped');
  assert.equal(countText([task(1), task(2)]), '2 tasks');
  assert.equal(allOver(now), false);
  assert.equal(allOver([task(1, DONE), task(2, { status: 'dropped' }), { id: 'tk_00000004', gone: 'deleted' }]), true);
  assert.equal(allOver([task(2, { status: 'dropped' })]), false);
  assert.equal(allOver([]), false);
  for (const [state, is] of [[undefined, false], [{ replies: 0, done: false }, false], [{ replies: 0, tasks: [task(1)] }, false], [{ replies: 1 }, true], [{ replies: 0, waits_for: { id: 'operator' } }, true], [{ replies: 0, done: true }, true]]) assert.equal(isThread(state), is, JSON.stringify(state));
});

test('in a channel more than two are one line; the thread has them all, links and takes off', async (t) => {
  const { harness, TaskLines, RefsContext, createRefs, linking } = await load(t);
  const { h } = harness.preact;
  const refs = createRefs({ load: async () => ({}), timers: { setTimeout: () => 1 } });
  const opened = [];
  const calls = [];
  const actions = { linkTask: async (...args) => { calls.push(args); return true; }, setDone: (...args) => calls.push(args) };
  const mount = (props) => harness.mount(h(RefsContext.Provider, { value: { refs, open: (thing) => opened.push(thing.id), peek() {} } }, h(TaskLines, { actions, ...props })));
  const three = [task(1, DONE), task(2, { blocked: 'waits for the bank', status: 'blocked', stage_name: 'Blocked' }), { id: 'tk_00000003', hidden: true }];

  const channel = await mount({ post: post(three) });
  assert.equal(channel.container.querySelectorAll('.chat-task').length, 0);
  const count = channel.container.querySelector('.chat-tasks-count');
  assert.match(count.textContent, /3 tasks, 1 done/);
  await harness.act(() => count.click());
  assert.equal(channel.container.querySelectorAll('.chat-task').length, 3);
  assert.equal(channel.container.querySelectorAll('.chat-task-off, .chat-task-add').length, 0);
  assert.match(channel.container.textContent, /waits for the bank/);
  assert.match(channel.container.textContent, /a task on another board/);
  await harness.act(() => channel.container.querySelector('button[data-ref]').click());
  assert.deepEqual(opened, ['tk_00000001']);
  await channel.unmount();

  const thread = await mount({ post: post([task(1, DONE)]), full: true });
  await harness.act(() => thread.container.querySelector('.chat-task-off').click());
  assert.deepEqual([calls[0][0], calls[0][1].id, calls[0][2]], ['po_1', 'tk_00000001', false]);
  await harness.act(() => thread.container.querySelector('.chat-tasks-over button').click());
  assert.deepEqual(calls[1], ['po_1', true]);
  await harness.act(() => thread.container.querySelector('.chat-task-add').click());
  assert.equal(linking.value.id, 'po_1');
  linking.value = null;
  await thread.unmount();
});

test('a new task has the first line as its title, and the post with a link back as its brief', async (t) => {
  const { taskFrom, boardsOf } = await load(t);
  const made = taskFrom({ id: 'po_1', channel_id: 'ch_01234567', body: '**The basket** forgets\n\nthe voucher' }, 'http://here');
  assert.equal(made.title, 'The basket forgets');
  assert.equal(made.body, '**The basket** forgets\n\nthe voucher\n\nFrom the chat: http://here/chat/ch_01234567/po_1');
  // What a post can hold and a task can't is left out, and the link stays.
  const size = (text) => new TextEncoder().encode(text).length;
  const long = taskFrom({ id: 'po_1', channel_id: 'ch_01234567', body: `${'Корзина '.repeat(20)}\r\n👩\u200d💻 \u001b[31mred\n${'я'.repeat(9000)}` }, 'http://here');
  assert.ok(size(long.title) <= 200 && long.title.endsWith('…'), long.title);
  assert.ok(size(long.body) <= 8192 && size(long.body) > 8000, String(size(long.body)));
  assert.match(long.body, /…\n\nFrom the chat: http:\/\/here\/chat\/ch_01234567\/po_1$/);
  assert.doesNotMatch(long.body, /[\r\u200d\u001b]/);
  assert.deepEqual(boardsOf({ groups: [{ name: 'web' }, { name: 'old', archived: true }, { name: 'far', fleet_node: { id: 'inst_1' } }] }).map(({ name }) => name), ['web']);
});

test('Enter links the first one that was looked for, and never one that is linked already', async (t) => {
  const { harness, LinkTask, createRefs } = await load(t);
  const refs = createRefs({ load: async () => ({}), timers: { setTimeout: () => 1 } });
  const calls = [];
  const asked = [];
  const all = [{ kind: 'task', ...task(1, { title: 'Fix login' }) }, { kind: 'task', ...task(2, { title: 'Fix login on phone' }) }];
  const find = async (words, kind) => { asked.push([words, kind]); return all.filter(({ title }) => title.toLowerCase().includes(words)); };
  const { container, unmount } = await harness.mount(harness.preact.h(LinkTask, { post: post([task(1)]), refs, find, actions: { linkTask: async (...args) => { calls.push(args[1].id); return true; } }, onDone() {} }));
  const field = container.querySelector('input');
  const settle = async (n) => { for (let i = 0; i < 100 && container.querySelectorAll('li').length !== n; i += 1) await harness.act(() => new Promise((done) => { setTimeout(done, 10); })); assert.equal(container.querySelectorAll('li').length, n); };
  const enter = () => harness.act(() => field.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: 'Enter' })));
  await settle(2);
  await enter();
  const type = (words) => harness.act(() => { field.value = words; field.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  await type('login');
  await settle(2);
  await enter();
  assert.deepEqual(calls, [], 'nothing was looked for, or it is linked');
  await type('phone');
  await settle(1);
  await enter();
  assert.deepEqual(calls, ['tk_00000002']);
  assert.deepEqual(asked.at(-1), ['phone', 'task']);
  await unmount();
});
