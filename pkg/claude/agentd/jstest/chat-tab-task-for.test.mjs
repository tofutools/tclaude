import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

test('a post says for which new agent it is a task, and its thread when another start failed', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const show = async (more) => {
    const post = { id: 'po_1', seq: 1, channel_id: 'ch_1', author: 'operator', author_name: 'operator', body: 'Paint the shed', created_at: '2026-06-16T10:00:00Z', ...more };
    const view = await harness.mount(harness.html`<${PostRow} post=${post} onThread=${() => {}} />`);
    const text = [view.container.querySelector('.chat-task-for')?.textContent, view.container.querySelector('.chat-start-failed')?.textContent];
    await view.unmount();
    return text;
  };
  const start = { id: 'agt_12345678abcd', name: 'worker', state: 'running' };
  assert.deepEqual(await show({}), [undefined, undefined]);
  assert.deepEqual(await show({ task_for: start }), ['Task for @worker (agt_12345678)', undefined]);
  assert.deepEqual(await show({ task_for: { ...start, state: 'starting' } }), ['Task for @worker (agt_12345678) starting…', undefined]);
  const state = { thread: 'po_1', replies: 2, start: { id: 'agt_other', name: 'second', state: 'failed', why: 'x' } };
  assert.deepEqual(await show({ task_for: start, state }), ['Task for @worker (agt_12345678)', "second couldn't be started"]);
  assert.deepEqual(await show({ task_for: start, deleted_at: '2026-06-16T11:00:00Z' }), [undefined, undefined]);
});
