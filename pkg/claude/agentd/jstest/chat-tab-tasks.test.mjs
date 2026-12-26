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
  const { tasksOf, allOver, countText, onlyTasks } = await load(t);
  const state = { tasks: [task(1), task(2), { id: 'tk_00000003', hidden: true }, { id: 'tk_00000004', gone: 'deleted' }] };
  const now = tasksOf(state, new Map([['tk_00000001', { kind: 'task', ...task(1, DONE) }], ['tk_00000002', { id: 'tk_00000002', hidden: true }]]));
  assert.deepEqual(now.map(({ status, title }) => [status, title]), [['done', 'Task 1'], ['', 'Task 2'], [undefined, undefined], [undefined, undefined]]);
  assert.equal(countText(now), '4 tasks, 1 done');
  assert.equal(allOver(now), false);
  assert.equal(allOver([task(1, DONE), task(2, { status: 'dropped' }), { id: 'tk_00000004', gone: 'deleted' }]), true);
  assert.equal(allOver([task(2, { status: 'dropped' })]), false);
  assert.equal(allOver([]), false);
  assert.equal(onlyTasks({ tasks: [task(1)], replies: 0 }), true);
  assert.equal(onlyTasks({ tasks: [task(1)], replies: 1 }), false);
  assert.equal(onlyTasks({ replies: 0 }), false);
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
