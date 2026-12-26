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
  const now = (which) => ({ posts: which.map((done, index) => post(index + 1, done)), older: false, loadingOlder: false, phase: 'ready', newer: false });
  const view = harness.signals.signal(now(dones));
  const writing = { actions: { setDone() {}, remove() {} }, people: [] };
  const mounted = await harness.mount(harness.html`<div class="chat-channel-pane"><${PostList} feed=${{ view, loadOlder() {}, loadNewer() {} }} label="x" onThread=${() => {}} writing=${writing} /></div>`);
  const root = mounted.container;
  const act = async (run) => { await harness.act(run); await harness.act(async () => { for (let i = 0; i < 40; i += 1) await Promise.resolve(); }); };
  const button = (n, text) => [...root.querySelectorAll(`article[data-post="po_${n}"] button`)].find((one) => one.textContent.trim() === text);
  return { harness, mounted, root, act, button, set: (which) => act(() => { view.value = now(which); }), focused: () => harness.document.activeElement };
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
  assert.match(line.textContent, /3 done.*post 1 · post 2 · post 3/);
  await act(() => line.click());
  const row = () => root.querySelector('article[data-post="po_1"]');
  row().querySelector('.chat-folded-line').focus();
  await act(() => row().querySelector('.chat-folded-line').click());
  assert.equal(focused(), row().querySelector('.chat-fold'));
  await act(() => row().querySelector('.chat-fold').click());
  assert.equal(focused(), row().querySelector('.chat-folded-line'));
  await mounted.unmount();
});
