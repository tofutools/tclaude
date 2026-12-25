import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness, getByRole } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (seq, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`, created_at: at(seq * 10), ...extra });
const main = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', version: 3 };
const topic = { id: 'ch_2', kind: 'topic', group: 'web', name: 'bugs', version: 1, created_by: 'agt_a', description: 'What is broken' };
const waits = { thread: 'po_2', replies: 1, version: 3, waits_for: { id: 'operator', name: 'operator' } };

async function setup(t) {
  const harness = await createPreactHarness(t);
  const [{ ChatTab, ChatBadge }, { createChatState }, { markdownToTree, loadMarkdownParser }] = await Promise.all([
    harness.importDashboardModule('js/chat-tab-island.js'),
    harness.importDashboardModule('js/chat-tab-state.js'),
    harness.importDashboardModule('js/markdown-model.js'),
  ]);
  assert.ok(markdownToTree);
  await loadMarkdownParser();
  const said = [];
  const posts = [post(1), post(2, { state: waits, mentions: [{ id: 'agt_b', name: 'bob' }], body: 'ask @bob, not `@bob`' }), post(3, { deleted_at: at(40), body: '' })];
  const state = createChatState({
    api: {
      channels: async () => [topic, main],
      history: async (id) => ({ channel: id === 'ch_1' ? main : topic, posts: id === 'ch_1' ? posts : [], more: false }),
      thread: async () => ({ channel: main, first: posts[1], posts: [post(4, { body: 'a reply', thread: 'po_2' })], more: false }),
    },
    live: { isOpen: () => true, start() {}, stop() {} },
    timers: { setTimeout: () => 1, clearTimeout() {} },
    announce: (location, correction) => said.push([location, correction]),
  });
  const snapshot = harness.signals.signal({ chat: { waiting: 1 }, groups: [{ name: 'web', members: [{}, {}] }], agents: [{ agent_id: 'agt_a', title: 'ann' }] });
  const mounted = await harness.mount(harness.html`<${ChatTab} state=${state} snapshot=${snapshot} />`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 60; i += 1) await Promise.resolve(); });
  await harness.act(() => state.setShown(true));
  await settle();
  return { harness, state, said, snapshot, ChatBadge, settle, root: mounted.container, mounted };
}

test('the list, the channel and a thread beside it', async (t) => {
  const { harness, said, settle, root, mounted } = await setup(t);
  const links = [...root.querySelectorAll('.chat-channel')];
  assert.deepEqual(links.map((a) => [a.textContent.replace(/\s/g, ''), a.getAttribute('href'), a.getAttribute('aria-current')]),
    [['#web', '/chat/ch_1', 'page'], ['#bugs', '/chat/ch_2', null]]);
  assert.match(root.querySelector('.chat-facts').textContent, /^open · 2 members$/);
  const rows = [...root.querySelectorAll('.chat-post')];
  assert.equal(rows.length, 3);
  assert.deepEqual([...rows[1].querySelectorAll('.chat-mention')].map((m) => m.textContent), ['@bob'], 'a name in code is not marked');
  assert.match(rows[2].textContent, /This post was deleted/);

  const chip = rows[1].querySelector('.chat-thread-chip');
  assert.match(chip.textContent, /1 reply\s*◆ waiting for you/);
  await harness.act(() => chip.click());
  await settle();
  assert.deepEqual(said.at(-1), [{ tab: 'chat', selection: 'ch_1', item: 'po_2' }, false]);
  const thread = root.querySelector('.chat-thread-pane');
  assert.match(thread.textContent, /1 reply.*a reply/s);
  assert.equal(thread.querySelector('.chat-thread-chip'), null, 'a thread has no threads in it');
  await harness.act(() => getByRole(thread, 'button', { name: 'Close the thread' }).click());
  assert.equal(root.querySelector('.chat-thread-pane'), null);

  await harness.act(() => links[1].click());
  await settle();
  assert.match(root.querySelector('.chat-channel-pane').textContent, /under web · open · 2 members · made by ann.*What is broken.*Nothing here yet/s);
  await mounted.unmount();
});

test('a click that the browser should open elsewhere is left to it', async (t) => {
  const { harness, state, root, mounted } = await setup(t);
  const event = new harness.window.Event('click', { bubbles: true, cancelable: true });
  event.ctrlKey = true;
  await harness.act(() => root.querySelectorAll('.chat-channel')[1].dispatchEvent(event));
  assert.equal(event.defaultPrevented, false);
  assert.equal(state.open.value.channel, 'ch_1');
  await mounted.unmount();
});

test('the badge counts what waits for the operator', async (t) => {
  const { harness, snapshot, ChatBadge, mounted } = await setup(t);
  const badge = await harness.mount(harness.html`<${ChatBadge} snapshot=${snapshot} />`);
  assert.equal(badge.container.textContent, '1');
  assert.equal(badge.container.querySelector('.tab-badge').getAttribute('aria-label'), '1 thread waits for you');
  await harness.act(() => { snapshot.value = { chat: { waiting: 0 } }; });
  assert.equal(badge.container.textContent, '');
  await badge.unmount();
  await mounted.unmount();
});
