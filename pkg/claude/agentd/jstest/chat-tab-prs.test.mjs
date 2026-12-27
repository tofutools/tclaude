// js/chat-tab-prs.js: the pull requests of a thread.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const pr = (number, state, more = {}) => ({ number, state, url: `https://github.com/acme/shop/pull/${number}`, by: { id: 'agt_1', name: 'checkout-ui' }, ...more });
const post = (prs, more = {}) => ({ id: 'po_1', author: 'operator', state: { thread: 'po_1', replies: 0, done: false, version: 3, prs, ...more } });

async function load(t) {
  const harness = await createPreactHarness(t);
  const [prs, tasks, refs] = await Promise.all(['js/chat-tab-prs.js', 'js/chat-tab-tasks.js', 'js/chat-tab-refs.js'].map((file) => harness.importDashboardModule(file)));
  return { harness, ...tasks, ...refs, ...prs };
}

// clock runs what is due by hand.
function clock() {
  const due = new Map();
  let n = 0;
  return {
    timers: { setTimeout: (run, ms) => { n += 1; due.set(n, { run, ms }); return n; }, clearTimeout: (id) => due.delete(id) },
    waits: () => [...due.values()].map(({ ms }) => ms),
    run: async () => { const all = [...due.values()]; due.clear(); for (const { run } of all) await run(); },
  };
}

test('a line has a few, those still open first, and how many more there are', async (t) => {
  const { firstOf, prsOf } = await load(t);
  const all = [pr(1, 'merged'), pr(2, 'open'), pr(3, 'closed'), pr(4, 'draft')];
  const { shown, more } = firstOf({ prs: all, more: 2 }, 3);
  assert.deepEqual([shown.map(({ number }) => number), more], [[2, 4, 1], 3]);
  const state = post([pr(1, 'open')], { prs_more: 4 }).state;
  assert.deepEqual(prsOf(state), { prs: state.prs, more: 4 });
  assert.equal(prsOf(state, { version: 2, prs: all }).prs.length, 1, 'what was asked for an older state of the thread is not taken');
  assert.deepEqual(prsOf(state, { version: 3, prs: all }), { prs: all, more: 0 });
});

test('only threads that are shown are asked for, soon again when the forge was asked, and not while nobody looks', async (t) => {
  const { createThreadPRs } = await load(t);
  const time = clock();
  const calls = [];
  let looks = true;
  let asked = true;
  const prs = createThreadPRs({ timers: time.timers, here: () => looks, load: async (ids) => { calls.push(ids.join(' ')); return { asked, threads: { po_1: [pr(1, 'open')] } }; } });
  const leave = prs.watch('po_1', 3);
  const leaveToo = prs.watch('po_2', 1);
  assert.equal(time.waits().length, 1, 'one request for both');
  await time.run();
  assert.deepEqual(calls, ['po_1 po_2']);
  assert.deepEqual([prs.now.value.get('po_1').version, prs.now.value.get('po_1').prs[0].state, prs.now.value.get('po_2').prs], [3, 'open', []]);
  assert.deepEqual(time.waits(), [4000]);
  await time.run();
  assert.deepEqual(time.waits(), [60000], 'soon only once');
  leaveToo();
  asked = false;
  await time.run();
  assert.equal(calls.at(-1), 'po_1');
  looks = false;
  await time.run();
  assert.equal(calls.length, 3);
  assert.deepEqual(time.waits(), [60000]);
  leave();
  looks = true;
  await time.run();
  assert.equal(calls.length, 3);
  assert.deepEqual(time.waits(), [], 'nothing is shown, nothing is asked');
});

test('one request at a time; who comes back is not kept waiting', async (t) => {
  const { createThreadPRs } = await load(t);
  const time = clock();
  const answers = [];
  let looks = true;
  const prs = createThreadPRs({ timers: time.timers, here: () => looks, load: () => new Promise((done) => answers.push(done)) });
  prs.watch('po_1', 1);
  const first = time.run();
  prs.watch('po_1', 2);
  await time.run();
  assert.equal(answers.length, 1, 'the second waits for the first');
  answers[0]({ threads: { po_1: [pr(1, 'open')] } });
  await first;
  assert.deepEqual(time.waits(), [30]);
  const second = time.run();
  answers[1]({ threads: { po_1: [pr(1, 'merged')] } });
  await second;
  assert.deepEqual([prs.now.value.get('po_1').version, prs.now.value.get('po_1').prs[0].state], [2, 'merged']);
  looks = false;
  await time.run();
  assert.deepEqual([answers.length, ...time.waits()], [2, 60000]);
  looks = true;
  prs.again();
  assert.deepEqual(time.waits(), [30]);
});

test('the thread has all with title and who linked them; one of a task is not taken off here', async (t) => {
  const { harness, TaskLines, PRMarks, RefsContext, linkingPR } = await load(t);
  const { h } = harness.preact;
  const calls = [];
  const actions = { linkTask: async () => true, linkPR: async (...args) => { calls.push(args); return true; } };
  const mount = (body) => harness.mount(h(RefsContext.Provider, { value: { few: 3, open() {}, peek() {} } }, body));
  const all = [pr(1, 'open', { title: 'Address step' }), pr(2, 'merged', { summary: 'its own words' }), pr(3, 'open', { by: undefined, task: 'tk_00000001' }), pr(4, 'open')];

  const thread = await mount(h(TaskLines, { post: post(all), actions, full: true }));
  const rows = [...thread.container.querySelectorAll('.chat-pr')];
  assert.equal(rows.length, 4);
  assert.match(rows[0].textContent, /#1.*Address step.*checkout-ui/s);
  assert.match(rows[1].textContent, /by its task/);
  assert.match(rows[3].textContent, /#2.*its own words/s, 'merged ones are last');
  assert.deepEqual(rows.map((row) => !!row.querySelector('.chat-task-off')), [true, false, true, true]);
  await harness.act(() => rows[0].querySelector('.chat-task-off').click());
  assert.deepEqual([calls[0][0], calls[0][1].number, calls[0][2]], ['po_1', 1, false]);
  await harness.act(() => [...thread.container.querySelectorAll('.chat-task-add')].find((button) => /Link a PR/.test(button.textContent)).click());
  assert.equal(linkingPR.value.id, 'po_1');
  linkingPR.value = null;
  await thread.unmount();

  let opened = 0;
  const line = await mount(h(PRMarks, { post: post(all.slice(0, 3), { prs_more: 1 }), onMore: () => { opened += 1; } }));
  assert.equal(line.container.querySelectorAll('.pr-chain').length, 3);
  const more = line.container.querySelector('.chat-prs-more');
  assert.equal(more.textContent, '+1');
  await harness.act(() => more.click());
  assert.equal(opened, 1);
  await line.unmount();

  // Its task got one after the thread was read.
  const now = { value: new Map([['po_1', { version: 3, prs: [pr(9, 'open', { by: undefined, task: 'tk_00000001' })] }]]) };
  const watched = [];
  const late = await harness.mount(h(RefsContext.Provider, { value: { few: 3, prs: { now, watch: (...args) => { watched.push(args); } } } }, h(PRMarks, { post: post([], { prs: undefined, tasks: [{ id: 'tk_00000001', hidden: true }] }) })));
  assert.deepEqual(watched, [['po_1', 3]]);
  assert.match(late.container.textContent, /#9/);
  await late.unmount();
});

test('an address links one; of a forge that is not known it needs words', async (t) => {
  const { harness, LinkPR } = await load(t);
  const { h } = harness.preact;
  const calls = [];
  let done = 0;
  const { container } = await harness.mount(h(LinkPR, { post: post([]), actions: { linkPR: async (...args) => { calls.push(args); return true; } }, onDone: () => { done += 1; } }));
  const type = (name, value) => harness.act(() => { const box = container.querySelector(`[name="${name}"]`); box.value = value; box.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  const button = () => container.querySelector('.chat-link-pr-add');
  assert.equal(button().disabled, true);
  await type('chat-link-pr', 'https://git.example.com/pr/7');
  assert.equal(button().disabled, true);
  await type('chat-link-pr-words', 'the fix');
  assert.equal(button().disabled, false);
  await type('chat-link-pr', ' https://github.com/acme/shop/pull/7 ');
  assert.equal(container.querySelector('[name="chat-link-pr-words"]'), null);
  await harness.act(async () => { container.querySelector('form').dispatchEvent(new harness.window.Event('submit', { bubbles: true, cancelable: true })); });
  assert.deepEqual(calls, [['po_1', { url: 'https://github.com/acme/shop/pull/7', summary: '' }, true]]);
  assert.equal(done, 1);
});
