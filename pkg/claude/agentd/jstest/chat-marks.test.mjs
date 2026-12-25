import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const chat = {
  waiting: 1,
  unread: { posts: 7, named: 2 },
  groups: { web: { posts: 4, named: 1 }, ops: { posts: 1, named: 0 }, quiet: { posts: 0, named: 0 } },
  agents: {
    agt_a: { posts: 3, named: 1, channel: 'ch_1', post: 'po_5' },
    agt_b: { posts: 0, named: 1, channel: 'ch_1', thread: 'po_2', post: 'po_6' },
    agt_c: { posts: 2, named: 0, channel: 'ch_2', post: 'po_7' },
  },
};

async function setup(t) {
  const harness = await createPreactHarness(t);
  const marks = await harness.importDashboardModule('js/chat-marks.js');
  return { harness, marks, html: harness.html };
}

test('a mark: amber for the operator, blue for the rest, none when nothing is new', async (t) => {
  const { marks: { chatMark } } = await setup(t);
  assert.equal(chatMark(undefined), null);
  assert.equal(chatMark({ posts: 0, named: 0 }), null);
  assert.deepEqual(chatMark({ posts: 1, named: 0 }), { you: false, text: '1 new', label: '1 new post' });
  assert.deepEqual(chatMark({ posts: 4, named: 1 }), { you: true, text: '@you · 4 new', label: '1 new post names you, 4 new posts' });
  // A question in a thread of a channel that was open.
  assert.deepEqual(chatMark({ posts: 0, named: 1 }), { you: true, text: '@you', label: '1 new post names you' });
});

test("an agent's mark leads to its newest post", async (t) => {
  const { harness, html, marks: { AgentChatMark } } = await setup(t);
  const { container } = await harness.mount(html`<div>${['agt_a', 'agt_b', 'agt_c', 'agt_d'].map((id) => html`<${AgentChatMark} key=${id} member=${{ agent_id: id, title: id }} snapshot=${{ chat }} />`)}</div>`);
  assert.deepEqual([...container.querySelectorAll('a')].map((a) => [a.textContent, a.className.includes('chat-mark-you'), a.getAttribute('href')]), [
    ['💬 @you · 3 new', true, '/chat/ch_1/po_5'],
    ['💬 @you', true, '/chat/ch_1/po_2'],
    ['💬 2 new', false, '/chat/ch_2'],
  ]);
});

test("a group's mark opens its newest conversations, and marks what they were read up to", async (t) => {
  const { harness, html, marks: { GroupChatMark } } = await setup(t);
  const read = [];
  const source = {
    unread: async (group) => ({ main: 'ch_1', channels: [{ channel: 'ch_1', seq: 9 }, { channel: 'ch_2', seq: 3 }], rows: [
      { channel: 'ch_1', channel_name: group, thread: 'po_2', new: 2, named: true, waits: true, post: { id: 'po_6', author: 'agt_b', author_name: 'bob', body: '**One** or two?', created_at: new Date().toISOString() } },
      { channel: 'ch_2', channel_name: 'bugs', private: true, new: 1, named: false, waits: false, post: { id: 'po_7', author: 'agt_c', author_name: 'cleo', body: '', files: [{ filename: 'a.png' }], created_at: new Date().toISOString() } },
    ] }),
    read: async (what) => { read.push(what); },
  };
  const mark = (name, snapshot = { chat }, extra = {}) => html`<${GroupChatMark} group=${{ name, ...extra }} snapshot=${snapshot} source=${source} />`;
  const { container } = await harness.mount(html`<div>${mark('web')}</div>`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  const button = container.querySelector('button.chat-mark');
  assert.equal(button.textContent, '💬 @you · 4 new');
  await harness.act(() => button.click());
  await settle();
  assert.match(container.querySelector('.chat-news').getAttribute('style'), /^(top:-?[\d.]+px;left:-?[\d.]+px;max-height:[\d.]+px;|visibility:hidden$)/);
  const rows = [...container.querySelectorAll('.chat-news-row')];
  assert.deepEqual(rows.map((row) => row.getAttribute('href')), ['/chat/ch_1/po_2', '/chat/ch_2']);
  assert.match(rows[0].textContent, /# web · just now · 2 new\s+◆ waiting for you\s*bob One or two\?/);
  assert.match(rows[1].textContent, /🔒 bugs · just now\s*cleo a\.png/);
  assert.equal(container.querySelector('.chat-news-foot a').getAttribute('href'), '/chat/ch_1');
  await harness.act(() => container.querySelector('.chat-news-foot button').click());
  await settle();
  assert.deepEqual(read, [{ channel: 'ch_1', seq: 9, all: true }, { channel: 'ch_2', seq: 3, all: true }]);
  assert.equal(container.querySelector('.chat-news'), null);
});

test('a post for the operator opens as a thread, but not where that covers the channel', async (t) => {
  const { marks: { newsLocation } } = await setup(t);
  const news = { channel: 'ch_1', post: 'po_5', named: 1 };
  assert.equal(newsLocation(news, false).item, 'po_5');
  assert.equal(newsLocation(news, true).item, undefined);
  assert.equal(newsLocation({ ...news, thread: 'po_2' }, true).item, 'po_2');
});

test('with several nodes together, this node\'s group keeps its mark, and Escape gives the focus back', async (t) => {
  const { harness, html, marks: { GroupChatMark } } = await setup(t);
  const asked = [];
  const source = { unread: async (group) => { asked.push(group); return { main: 'ch_1', channels: [], rows: [] }; } };
  const { container } = await harness.mount(html`<div><${GroupChatMark} group=${{ name: 'web@home', fleet_node: { name: 'home', local: true } }} snapshot=${{ chat }} source=${source} /></div>`);
  const button = container.querySelector('button.chat-mark');
  await harness.act(async () => { button.click(); for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  assert.deepEqual(asked, ['web']);
  const { document } = globalThis;
  container.querySelector('.chat-news-foot a').focus();
  await harness.act(() => harness.fireEvent(harness.document, 'keydown', { key: 'Escape' }));
  assert.equal(container.querySelector('.chat-news'), null);
  assert.ok(document.activeElement === button);
});

test('no mark: nothing new, the chat off, or the group of another node', async (t) => {
  const { harness, html, marks: { ChatLine, GroupChatMark } } = await setup(t);
  const { container } = await harness.mount(html`<div>
    <${GroupChatMark} group=${{ name: 'quiet' }} snapshot=${{ chat }} />
    <${GroupChatMark} group=${{ name: 'web' }} snapshot=${{}} />
    <${GroupChatMark} group=${{ name: 'web', fleet_node: { local: false } }} snapshot=${{ chat }} />
    <${ChatLine} snapshot=${{}} /></div>`);
  assert.equal(container.textContent.trim(), '');
});

test('the line in Messages: always there with the chat, with numbers when something is new', async (t) => {
  const { harness, html, marks: { ChatLine } } = await setup(t);
  const { container } = await harness.mount(html`<div><${ChatLine} snapshot=${{ chat }} /><${ChatLine} snapshot=${{ chat: { unread: { posts: 0, named: 0 } } }} /></div>`);
  assert.deepEqual([...container.querySelectorAll('a')].map((a) => [a.getAttribute('href'), a.textContent.replace(/\s+/g, ' ').trim()]), [
    ['/chat', '💬 Chat ↗@you 27'], ['/chat', '💬 Chat ↗'],
  ]);
});
