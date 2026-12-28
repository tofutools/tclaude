// js/chat-tab-question.js: a question that is settled, and how one ends without an answer.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const question = (more = {}, asked = {}) => ({ id: 'q', seq: 1, version: 1, channel_id: 'c', author: 'agt_a', author_name: 'ann', created_at: '2026-01-01T10:00:00Z', body: 'Which colour?\n\nThere is much to say about colours.',
  question: { to: { id: 'operator', name: 'operator' }, can_end: true, can_dismiss: true, ...asked }, choices: { options: [{ label: 'Blue' }, { label: 'Green' }], asked: 'operator', can_pick: true, ...more } });

async function setup(t) {
  const harness = await createPreactHarness(t);
  const question = await harness.importDashboardModule('js/chat-tab-question.js');
  const { createPicks } = await harness.importDashboardModule('js/chat-tab-choices.js');
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const ended = [];
  let fire = null;
  const picks = createPicks({ pick: async () => ({ seq: 5 }), end: async (what) => { ended.push(what); return { seq: 5 }; }, wait: () => 3000, timers: { setTimeout: (run) => { fire = run; return 1; }, clearTimeout: () => { fire = null; } }, uuid: () => 'key' });
  const writing = { picks, actions: {} };
  const Row = ({ post, inThread = false }) => harness.html`<${PostRow} post=${post} onThread=${inThread ? null : () => {}} writing=${writing} />`;
  return { harness, ...question, picks, ended, elapse: () => harness.act(async () => { fire?.(); }), Row };
}

test('what became of a question, in one line', async (t) => {
  const { settledText } = await setup(t);
  assert.equal(settledText(question()), '');
  assert.equal(settledText(question({ picked: [1, 2], picked_by: 'operator' })), '✓ Blue, Green · you');
  assert.equal(settledText(question({ picked: [2], picked_by: 'agt_b' }), null, () => 'bob'), '✓ Green · bob');
  assert.equal(settledText(question({ picked: [2], picked_by: 'operator' }), { state: 'waits' }), '', 'not before the time to undo is over');
  const withdrawn = question({}, { ended: { by: { id: 'agt_a', name: 'ann' } } });
  assert.equal(settledText(withdrawn, { state: 'failed', version: 1 }), '', 'the error is shown');
  assert.equal(settledText({ ...withdrawn, version: 2 }, { state: 'failed', version: 1 }), 'Withdrawn (ann)', 'the post is newer than the error');
  assert.equal(settledText(question({}, { words: true })), 'Answered in words');
  assert.equal(settledText({ ...question({}, { words: true }), choices: undefined }), '', 'a thread as any other');
  assert.equal(settledText(question({}, { ended: { by: { id: 'operator' } } })), 'Dismissed (you)');
  assert.equal(settledText(question({}, { ended: { by: { id: 'operator' }, how: 'will_explain' } })), 'Dismissed, to be explained in the thread (you)');
  assert.equal(settledText(question({}, { ended: { by: { id: 'agt_a', name: 'ann' }, why: 'settled' } })), 'Withdrawn (ann): settled');
});

test('a settled question is short in the channel, and whole in its thread', async (t) => {
  const { harness, Row } = await setup(t);
  const post = question({ picked: [2], picked_by: 'operator' }, { can_end: false });
  const channel = await harness.mount(harness.html`<${Row} post=${post} />`);
  assert.equal(channel.container.querySelector('.chat-settled').textContent, 'Which colour?');
  assert.equal(channel.container.querySelector('.chat-settled-how').textContent, '✓ Green · you');
  assert.equal(channel.container.querySelector('.chat-choice'), null);
  await channel.unmount();
  const thread = await harness.mount(harness.html`<${Row} post=${post} inThread />`);
  assert.equal(thread.container.querySelectorAll('button.chat-choice').length, 2);
  assert.equal(thread.container.querySelector('.chat-settled'), null);
  await thread.unmount();
});

test('Dismiss can be undone for a moment, and is sent then', async (t) => {
  const { harness, Row, ended, elapse, picks } = await setup(t);
  const mounted = await harness.mount(harness.html`<${Row} post=${question()} />`);
  const press = (query) => harness.act(() => { mounted.container.querySelector(query).click(); });
  await press('.chat-end-question');
  assert.match(mounted.container.textContent, /Dismissed in a moment/);
  assert.equal(mounted.container.querySelector('button.chat-choice'), null, 'nothing is picked meanwhile');
  await press('.chat-ended-undo');
  assert.equal(mounted.container.querySelectorAll('button.chat-choice').length, 2);
  await elapse();
  assert.deepEqual(ended, []);
  await press('.chat-end-question');
  await elapse();
  assert.deepEqual(ended, [{ question: 'q', end: true, key: 'key', keepalive: false }]);
  await picks.reopen(question());
  assert.deepEqual(ended[1], { question: 'q', end: false });
  await mounted.unmount();
});

test('Something else… ends the question too, and what is written after it comes after it', async (t) => {
  const { harness, Row, ended, picks } = await setup(t);
  const mounted = await harness.mount(harness.html`<${Row} post=${question()} />`);
  const press = (words) => harness.act(() => { [...mounted.container.querySelectorAll('button')].find((one) => one.textContent === words).click(); });
  await press('Something else…');
  assert.equal(picks.words.value, 'q', 'the field of the thread is asked for');
  assert.equal(picks.picks.value.q.text, 'The operator dismissed the question and will explain what to do instead. No option was chosen.');
  await press('Undo');
  assert.equal(mounted.container.querySelectorAll('button.chat-choice').length, 2);
  await press('Something else…');
  await harness.act(() => picks.settle('another'));
  assert.deepEqual(ended, []);
  await harness.act(() => picks.settle('q'));
  assert.deepEqual(ended, [{ question: 'q', end: true, explain: true, key: 'key', keepalive: false }], 'not only when the time is over');
  await mounted.unmount();
});

test('an answer in words leaves Dismiss in the thread', async (t) => {
  const { harness, Row } = await setup(t);
  const mounted = await harness.mount(harness.html`<${Row} post=${question({}, { words: true })} inThread />`);
  assert.equal(mounted.container.querySelector('.chat-end-question').textContent, 'Dismiss');
  assert.match(mounted.container.textContent, /Answered in words/);
  await mounted.unmount();
});

test('a question without options says that it is withdrawn, and its menu ends it', async (t) => {
  const { harness, Row, picks } = await setup(t);
  const { postEntries } = await harness.importDashboardModule('js/chat-tab-post-menu.js');
  const own = { ...question(), choices: undefined, author: 'operator', question: { to: { id: 'agt_a', name: 'ann' }, can_end: true } };
  const entry = postEntries({ post: own, writing: { picks }, actions: {} }).flat().find(({ key }) => key === 'end');
  assert.equal(entry.label, 'Withdraw the question');
  await harness.act(() => entry.run());
  assert.equal(picks.picks.value.q.quiet, true, 'without a post');
  await harness.act(() => picks.undo('q'));
  const mounted = await harness.mount(harness.html`<${Row} post=${{ ...own, question: { ...own.question, can_end: false, ended: { by: { id: 'operator' } } } }} />`);
  assert.equal(mounted.container.querySelector('.chat-settled-how').textContent, 'Withdrawn (you)');
  await mounted.unmount();
});

test('after a failure the key stays the same, unless the question has changed since', async (t) => {
  const harness = await createPreactHarness(t);
  const { createPicks } = await harness.importDashboardModule('js/chat-tab-choices.js');
  const { ENDS } = await harness.importDashboardModule('js/chat-tab-question.js');
  const keys = [];
  let made = 0;
  const picks = createPicks({ pick: async () => ({}), end: async ({ key }) => { keys.push(key); throw new Error('no answer'); }, wait: () => 0, uuid: () => `key${++made}` });
  const send = (post) => harness.act(async () => { picks.choose(post, ENDS); });
  await send(question());
  await send(question());
  await send({ ...question(), version: 2 });
  assert.deepEqual(keys, ['key1', 'key1', 'key2']);
});
