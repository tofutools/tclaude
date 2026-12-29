// js/chat-tab-reply.js: the answer to one post of a thread.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness, getByRole } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (seq, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`, created_at: at(seq), ...extra });
const web = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', version: 9 };
const people = [{ agent_id: 'agt_a', title: 'ann', online: true }, { agent_id: 'agt_b', title: 'bob', online: true }];

async function setup(t, replies = []) {
  const harness = await createPreactHarness(t);
  const [{ ChatTab }, { createChatState }, { createChatActions }, { loadMarkdownParser }] = await Promise.all(['chat-tab-island', 'chat-tab-state', 'chat-tab-actions', 'markdown-model'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const first = post(1, { body: 'The plan', state: { thread: 'po_1', replies: replies.length, version: 1 } });
  const sent = [];
  const api = {
    channels: async () => [web],
    history: async () => ({ channel: web, posts: [first], more: false }),
    thread: async () => ({ channel: web, first, posts: replies, more: false }),
    waiting: async () => ({ rows: [], more: false }),
    members: async () => ({ members: [] }),
    read: async () => web,
    mailboxes: async () => ({ limit: 100, mailboxes: [] }),
    wakes: async () => ({ wakes: [] }),
    post: async (draft) => { sent.push(draft); return post(50, { author: 'operator', thread: 'po_1', body: draft.body }); },
  };
  const state = createChatState({ api, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} }, announce() {} });
  const actions = createChatActions({ api, state, notify() {}, confirm: async () => true });
  const snapshot = harness.signals.signal({ chat: { waiting: 0 }, groups: [{ name: 'web', members: people }], agents: people });
  const { container: root } = await harness.mount(harness.html`<${ChatTab} state=${state} snapshot=${snapshot} actions=${actions} />`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); });
  await harness.act(() => state.setShown(true));
  await settle();
  const click = async (element) => { await harness.act(() => element.click()); await settle(); };
  const pane = (name) => root.querySelector(`.chat-${name}-pane`);
  return {
    harness, root, sent, state, settle, click, pane,
    field: (name) => pane(name)?.querySelector('.chat-composer:not(.chat-edit) textarea'),
    bar: () => root.querySelector('.chat-reply-bar'),
    reply: (name, id) => click(getByRole(pane(name).querySelector(`article[data-post="${id}"]`), 'button', { name: 'Reply' })),
    write: async (box, text) => { await harness.act(() => { box.value = text; harness.fireEvent(box, 'input'); }); await settle(); },
  };
}

test('Reply on a post of the channel opens its thread and fills in the field there', async (t) => {
  const h = await setup(t);
  assert.equal(h.pane('thread'), null);
  await h.reply('channel', 'po_1');
  assert.equal(h.field('thread').value, '@only @ann\n');
  assert.equal(h.field('channel').value, '');
  assert.equal(h.harness.document.activeElement, h.field('thread'));
  assert.match(h.bar().textContent, /ann: The plan/);
  assert.deepEqual(h.sent, [], 'nothing is there before it is sent');
  await h.write(h.field('thread'), '@only @ann\nyes');
  await h.click(getByRole(h.pane('thread'), 'button', { name: 'Send' }));
  assert.equal(h.sent[0].replyTo, 'po_1');
  assert.equal(h.sent[0].thread, 'po_1');
  assert.equal(h.bar(), null, 'gone with the draft');
  await h.reply('thread', 'po_1');
  await h.click(getByRole(h.bar(), 'button', { name: 'Not in reply to this post' }));
  assert.equal(h.field('thread').value, '', '✕ takes the name off too: it is for the thread again');
});

test('what is written already stays, another post takes the place of the first, and × drops it', async (t) => {
  const h = await setup(t, [post(2, { thread: 'po_1', author: 'agt_b', author_name: 'bob' }), post(3, { thread: 'po_1', author: 'operator', author_name: 'operator' })]);
  await h.click(getByRole(h.pane('channel').querySelector('[data-post="po_1"]'), 'button', { name: /repl/ }));
  await h.write(h.field('thread'), 'half a thought');
  await h.reply('thread', 'po_1');
  assert.equal(h.field('thread').value, '@only @ann\nhalf a thought');
  await h.reply('thread', 'po_2');
  assert.equal(h.field('thread').value, '@only @bob\nhalf a thought');
  assert.match(h.bar().textContent, /bob: post 2/);
  await h.reply('thread', 'po_3');
  assert.equal(h.field('thread').value, 'half a thought', 'one’s own post: there is nobody to tell alone');
  await h.click(getByRole(h.bar(), 'button', { name: 'Not in reply to this post' }));
  assert.equal(h.bar(), null);
  assert.equal(h.field('thread').value, 'half a thought');
  await h.click(getByRole(h.pane('thread'), 'button', { name: 'Send' }));
  assert.equal(h.sent[0].replyTo, undefined);
});

const to = (id, line, more = {}) => ({ in_reply_to: { id, seq: Number(id.slice(3)), author: 'agt_a', author_name: 'ann', line, ...more } });
const toFirst = post(2, { thread: 'po_1', ...to('po_1', 'The plan') });
const linesIn = async (t, replies) => {
  const h = await setup(t, replies);
  await h.click(getByRole(h.pane('channel').querySelector('[data-post="po_1"]'), 'button', { name: /repl/ }));
  assert.ok(h.pane('thread').querySelector('article[data-post="po_2"]'));
  return [...h.root.querySelectorAll('.chat-reply-line')].map((one) => one.textContent.trim());
};

test('an answer says which post it is for', async (t) => {
  assert.deepEqual(await linesIn(t, [toFirst, post(3, { thread: 'po_1', ...to('po_2', 'post 2') }), post(4, { thread: 'po_1', ...to('po_3', '', { deleted: true }) })]),
    ['In reply to ann: The plan', 'In reply to ann: post 2', 'In reply to ann deleted post']);
});

test('the only answer to the first post does not say so', async (t) => assert.deepEqual(await linesIn(t, [toFirst]), []));

test('marked words go in as a quote that names nobody', async (t) => {
  const h = await setup(t);
  const { addressed, startReply } = await h.harness.importDashboardModule('js/chat-tab-reply.js');
  const { createDrafts } = await h.harness.importDashboardModule('js/chat-tab-drafts.js');
  const drafts = createDrafts();
  const node = { closest: (what) => (what === '.chat-post-main' ? { closest: () => ({ dataset: { post: 'po_1' } }) } : null) };
  const before = globalThis.getSelection;
  globalThis.getSelection = () => ({ rangeCount: 1, isCollapsed: false, getRangeAt: () => ({ commonAncestorContainer: node }), toString: () => 'ask @bob\nor me@home' });
  t.after(() => { globalThis.getSelection = before; });
  const known = [{ id: 'agt_a', name: 'ann' }];
  startReply({ post: post(1), drafts, people: known });
  assert.equal(drafts.of('po_1').peek().text, '@only @ann\n> ask bob\n> or me@home\n\n');
  startReply({ post: post(2, { thread: 'po_1' }), drafts, people: [] });
  assert.equal(drafts.of('po_1').peek().replyTo.id, 'po_2');

  for (const [body, line] of [['@only @ann\nTake plan B', 'Take plan B'], ['@only @ann\n> which?\n\nplan B', 'plan B'], ['@ann', '@ann'], ['@ann yes', '@ann yes'], ['@only @front end dev\nTake plan B', 'Take plan B']]) {
    startReply({ post: post(2, { thread: 'po_1', body, mentions: [{ id: 'agt_f', name: 'front end dev' }] }), drafts, people: [] });
    assert.equal(drafts.of('po_1').peek().replyTo.line, line);
  }
  assert.equal(addressed(post(1), known), '@only @ann\n');
  assert.equal(addressed(post(1), known, true), '', 'a direct message');
  assert.equal(addressed(post(1, { source: 'cron' }), known), '');
  assert.equal(addressed(post(1), []), '', 'somebody who has left');
  assert.match(addressed(post(1), [...known, { id: 'agt_c', name: 'Ann' }]), /^@only @agt_a\n$/, 'a name that two have');
});
