import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const settled = async () => { for (let i = 0; i < 30; i += 1) await Promise.resolve(); };
const at = (minute) => `2026-06-16T10:${String(minute).padStart(2, '0')}:00Z`;
const channel = { id: 'ch_ui', kind: 'topic', group: 'web', name: 'ui' };
// A thread that got its newest answer at that minute.
const row = (id, minute, more = {}) => ({ thread: id, replies: 1, at: at(minute), channel, first: { id, author: 'agt_a', author_name: 'ann', body: `thread ${id}`, created_at: at(0) },
  last: { id: `${id}_last`, author: 'agt_b', author_name: 'bob', body: `answer ${minute}`, created_at: at(minute) }, ...more });

async function setup(t) {
  const harness = await createPreactHarness(t);
  const module = await harness.importDashboardModule('js/chat-tab-threads.js');
  const calls = [];
  const api = { threads: (params) => new Promise((resolve, reject) => { calls.push({ params, reject, answer: (rows, more = false, next = '') => { resolve({ rows, more, next }); return settled(); } }); }) };
  const threads = module.createThreadList({ api });
  return { ...harness, ...module, calls, threads, ids: () => threads.view.value.rows.map((entry) => entry.thread) };
}

test('the address says which threads, and what is asked for follows it', async (t) => {
  const { calls, threads, threadsItem, readThreads } = await setup(t);
  assert.equal(threadsItem({}), '');
  assert.deepEqual(readThreads(threadsItem({ done: true, in: 'ch_ui' })), { done: true, confirm: false, later: false, noGood: false, in: 'ch_ui' });
  assert.deepEqual(readThreads(threadsItem({ confirm: true })), { done: false, confirm: true, later: false, noGood: false, in: '' });
  threads.open('');
  threads.open('done=1&in=ch_ui');
  assert.deepEqual(calls.map(({ params }) => [params.state, params.channel]), [['open', ''], ['done', 'ch_ui']]);
  await calls[1].answer([row('b', 2)]);
  await calls[0].answer([row('a', 1)]);
  assert.equal(threads.view.value.rows[0].thread, 'b', 'the answer to the one before is too late');
});

test('news changes rows in their place, and waits for a click to move them', async (t) => {
  const { calls, threads, ids } = await setup(t);
  threads.open('');
  await calls[0].answer([row('a', 9), row('b', 8), row('c', 7)]);
  void threads.check();
  void threads.check();
  assert.equal(calls.length, 2, 'one at a time');
  await calls[1].answer([row('a', 10, { replies: 2 }), row('b', 8), row('c', 7)]);
  assert.equal(threads.view.value.rows[0].replies, 2);
  assert.equal(threads.view.value.news, false, 'the first one stays the first');
  void threads.check();
  await calls[2].answer([row('d', 12), row('c', 11), row('a', 10)]);
  assert.deepEqual(ids(), ['a', 'b', 'c'], 'nothing moves');
  assert.equal(threads.view.value.rows[2].last.body, 'answer 11');
  assert.equal(threads.view.value.news, true);
  assert.deepEqual([calls[3].params.state, threads.view.value.rows[1].moved], ['done', undefined], 'not said before it is known');
  await calls[3].answer([row('b', 12)]);
  assert.equal(threads.view.value.rows[1].moved, 'other', 'b was marked done meanwhile');
  void threads.check();
  await calls[4].answer([row('d', 12), row('c', 11), row('a', 10)]);
  assert.equal(threads.view.value.news, true, 'until it is clicked');
  assert.equal(calls.length, 5, 'and is asked for once');
  void threads.refresh();
  await calls[5].answer([row('d', 12), row('c', 11), row('a', 10)]);
  assert.deepEqual(ids(), ['d', 'c', 'a']);
  assert.equal(threads.view.value.news, false);
});

test('an answer in the same second is news too, and what is only further down is not', async (t) => {
  const { takeThreads } = await setup(t);
  const [a, b, c, d] = ['a', 'b', 'c', 'd'].map((id) => row(id, 5));
  const news = (rows, page, whole = true) => takeThreads(rows, page, { whole, more: !whole }).news;
  assert.equal(news([a, b], [b, a]), true);
  assert.equal(news([a, b, c], [a, c]), false, 'b was marked done');
  assert.equal(news([a, b], [a, c, b], false), true);
  assert.equal(news([a, b], [a, d], false), false, 'a page that got room for one more');
  assert.equal(news([a, b], [c, d], false), true, 'nothing that was there');
  assert.equal(news([], []), false);
  assert.equal(news([], [a]), true);
});

test('older pages go on where the last one ended, and a row that is only further down has not gone', async (t) => {
  const { calls, threads, ids } = await setup(t);
  threads.open('');
  await calls[0].answer([row('a', 9), row('b', 8)], true, 'mark-8');
  void threads.older();
  void threads.older();
  assert.equal(calls.length, 2);
  assert.equal(calls[1].params.before, 'mark-8');
  await calls[1].answer([row('b', 8), row('c', 7)], false);
  assert.deepEqual(ids(), ['a', 'b', 'c'], 'none is there twice');
  void threads.check();
  await calls[2].answer([row('n', 12), row('a', 9)], true, 'mark-9');
  assert.deepEqual(threads.view.value.rows.map((entry) => !!entry.moved), [false, false, false]);
  threads.note('c', true);
  assert.equal(threads.view.value.rows[2].moved, 'other', 'one far down, that the operator marked');
  threads.note('c', false);
  threads.top = 140;
  threads.stop();
  threads.open('');
  assert.equal(threads.top, 140, 'Back finds the place');
  assert.deepEqual(ids(), ['a', 'b', 'c']);
  calls[3].reject(new Error('away'));
  await settled();
  assert.equal(threads.view.value.phase, 'ready');
  assert.match(threads.view.value.error.message, /away/);
});

test('what is gone for another reason is not called done, and what fails is tried again', async (t) => {
  const { calls, threads, createThreadList, ids } = await setup(t);
  threads.open('');
  await calls[0].answer([row('a', 9), row('b', 8)]);
  void threads.check();
  await calls[1].answer([row('a', 9), row('old', 3)]);
  await calls[2].answer([]);
  assert.equal(threads.view.value.rows[1].moved, 'gone');
  assert.equal(threads.view.value.news, true, 'one that was opened again has an old answer');
  let along = true; const asked = [];
  const list = createThreadList({ along: () => along, api: { threads: async (params) => { asked.push(params.along); if (asked.length === 3) throw new Error('away'); return { rows: [row('x', 1)], more: false }; } } });
  list.open('');
  await settled();
  along = false;
  list.open('');
  await settled();
  assert.deepEqual(asked, [true, false], 'without reading along it is another list');
  list.open('', true);
  await settled();
  const seen = [];
  const stop = list.view.subscribe((view) => seen.push(view.phase));
  void list.check();
  await settled();
  stop();
  assert.deepEqual([...new Set(seen)], ['error', 'ready'], 'with no flicker');
  void threads.retry();
  await calls[3].answer([row('a', 9)], true, 'm');
  void threads.older();
  void threads.refresh();
  calls[5].reject(new Error('away'));
  await settled();
  assert.equal(threads.view.value.loadingOlder, false);
  assert.deepEqual(ids(), ['a']);
});

test('a row says whom it waits for and what is new, and leads to its thread', async (t) => {
  const { calls, threads, ThreadsPane, html, mount, act } = await setup(t);
  threads.open('');
  await calls[0].answer([
    row('a', 9, { waits_for: { id: 'operator', name: 'operator' }, last: null, replies: 0 }),
    row('b', 8, { waits_for: { id: 'agt_b', name: 'bob' } }), row('c', 7, { replies: 3 })]);
  const opened = []; const shown = [];
  const channels = [{ ...channel, unread: { threads: { c: { named: 2, read_seq: 1, last_seq: 5 } } } }];
  const view = await mount(html`<${ThreadsPane} threads=${threads} channels=${channels} places=${channels} onShow=${(item) => shown.push(item)} onOpen=${(what) => opened.push(what)} onBack=${() => {}} />`);
  const rows = [...view.container.querySelectorAll('.chat-thread-row')];
  assert.match(rows[0].textContent, /no answer yet.*waiting for you/);
  assert.match(rows[1].textContent, /bob: answer 8.*1 reply.*waiting for bob/);
  assert.equal(rows[2].querySelector('.ui-badge').textContent, '2');
  assert.equal(rows[2].querySelector('.ui-tag'), null, 'that it is open, the switch says');
  await act(() => rows[2].click());
  assert.deepEqual(opened, [{ channel: 'ch_ui', thread: 'c' }]);
  const button = (text) => [...view.container.querySelectorAll('button')].find((one) => one.textContent === text);
  assert.equal(button('Open').getAttribute('aria-pressed'), 'true');
  await act(() => button('Done').click());
  assert.deepEqual(shown, ['done=1']);
  await act(() => button('To confirm').click());
  assert.equal(shown.pop(), 'confirm=1');
  await act(async () => { void threads.check(); await calls[1].answer([row('d', 11), row('a', 9), row('b', 8), row('c', 7)]); });
  await act(async () => { button('New answers').click(); await calls[2].answer([row('d', 11), row('a', 9)]); });
  assert.equal(view.container.querySelectorAll('.chat-thread-row').length, 2);
  assert.equal(button('New answers'), undefined);
  await act(async () => { threads.open('done=1'); await calls[3].answer([row('e', 5, { done: true, updated_by: 'operator' })]); });
  assert.match(view.container.querySelector('.chat-thread-row').textContent, /marked done by you/);
  await view.unmount();
});

test('a new name shows at once in a row far down, and nothing else moves', async (t) => {
  const { calls, threads } = await setup(t);
  threads.open('');
  await calls[0].answer([row('a', 9), row('b', 8)]);
  threads.named('b', 'Colour');
  assert.deepEqual(threads.view.value.rows.map(({ thread, name }) => [thread, name]), [['a', undefined], ['b', 'Colour']]);
  threads.named('b', '');
  assert.equal(threads.view.value.rows[1].name, '');
  assert.equal(calls.length, 1);
});

test('a row says for whom a thread is a task, and that its agent could not be started', async (t) => {
  const { calls, threads, ThreadsPane, html, mount } = await setup(t);
  threads.open('');
  const task = (id, state, why) => ({ id, name: 'worker', state, why });
  const first = (id, start) => ({ ...row(id, 1).first, task_for: start });
  const failed = task('agt_1234567890', 'failed', 'it did not come up in time');
  await calls[0].answer([row('a', 9, { first: first('a', failed), start: failed }), row('b', 8, { first: first('b', task('agt_2', 'running')) }), row('c', 7)]);
  const view = await mount(html`<${ThreadsPane} threads=${threads} channels=${[channel]} places=${[channel]} onShow=${() => {}} onOpen=${() => {}} onBack=${() => {}} />`);
  const lines = [...view.container.querySelectorAll('.chat-thread-row')].map((one) => one.querySelector('.chat-task-for')?.textContent);
  assert.deepEqual(lines, ["Task for @worker (agt_12345678) couldn't be started: it did not come up in time", 'Task for @worker (agt_2)', undefined]);
  await view.unmount();
});
