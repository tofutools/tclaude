import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

test('an agent is started in a thread from the menu of its first post', async (t) => {
  const { importDashboardModule } = await createPreactHarness(t);
  const { postEntries } = await importDashboardModule('js/chat-tab-post-menu.js');
  const spawned = [];
  const actions = { spawn: (...args) => spawned.push(args) };
  const channel = { id: 'ch_1', kind: 'topic', group: 'web' };
  const post = { id: 'po_1', author: 'agt_a', author_name: 'ann', body: 'Paint the shed\nin green' };
  const entry = (more = {}) => postEntries({ post, channel, writing: {}, actions, ...more }).flat().find((one) => one?.key === 'start-agent');
  entry().run();
  assert.deepEqual(spawned, [[channel, { id: 'po_1', title: 'Paint the shed' }]]);
  assert.ok(!entry({ post: { ...post, thread: 'po_0' } }), 'an answer is no thread');
  assert.ok(!entry({ channel: { ...channel, kind: 'direct' } }), 'nor in a direct message');
  assert.ok(!entry({ writing: null }), 'nor where one only reads');
  assert.ok(!entry({ actions: {} }), 'nor where no form can open');
});

test('the entry of a failed start is a quiet line, with a button for another try', async (t) => {
  const { html, mount, importDashboardModule } = await createPreactHarness(t);
  const { PostRow } = await importDashboardModule('js/chat-tab-posts.js');
  const again = [];
  const post = { id: 'po_9', thread: 'po_1', channel_id: 'ch_1', author: 'agt_t', author_name: 'tclaude', source: 'spawn', created_at: '2026-12-20T10:00:00Z', mentions: [],
    body: "tester couldn't be started: it did not come up in time.\nTo try again: `tclaude agent spawn --thread po_1`", retry: { name: 'tester', profile: 'fast' } };
  const writing = { people: [], actions: { spawnAgain: (one) => again.push(one.retry) } };
  const show = (props) => mount(html`<${PostRow} post=${post} writing=${writing} ...${props} />`);
  let view = await show({});
  const { container } = view;
  assert.match(container.textContent, /^\s*tester couldn't be started: it did not come up in time\./);
  assert.doesNotMatch(container.textContent, /tclaude/);
  assert.equal(container.querySelector('.chat-avatar'), null);
  container.querySelector('button').click();
  assert.deepEqual(again, [{ name: 'tester', profile: 'fast' }]);
  await view.unmount();
  view = await show({ post: { ...post, retry: undefined } });
  assert.equal(view.container.querySelector('button'), null, 'somebody else was started');
  await view.unmount();
});

test('another try opens the form in the thread with the name and profile of the first', async (t) => {
  const { importDashboardModule } = await createPreactHarness(t);
  const { createChatActions } = await importDashboardModule('js/chat-tab-actions.js');
  const opened = [];
  const signal = (value) => ({ peek: () => value });
  const state = { list: signal({ channels: [{ id: 'ch_1', group: 'web' }] }), channel: signal(null), threadFeed: signal({ view: signal({ first: { id: 'po_1', body: 'Paint' } }) }) };
  const actions = createChatActions({ api: {}, state, notify() {}, confirm() {}, openSpawn: (options) => { opened.push(options); } });
  await actions.spawnAgain({ thread: 'po_1', channel_id: 'ch_1', retry: { name: 'tester', profile: 'fast' } });
  assert.deepEqual(opened, [{ defaultGroup: 'web', name: 'tester', profileName: 'fast', from: { note: '', onSpawned: null, thread: { id: 'po_1', title: 'Paint' }, name: 'tester', profile: 'fast' } }]);
});
