import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const settled = async () => { for (let i = 0; i < 30; i += 1) await Promise.resolve(); };
const channel = (id, more = {}) => ({ id, address: `ch:web/${id}`, kind: 'topic', group: 'web', name: id, ...more });
const hit = (n, more = {}) => ({ post: { id: `po_${n}`, seq: n, author: 'agt_a', author_name: 'ann', created_at: '2026-06-16T10:00:00Z' }, channel: channel('ui'), piece: [{ text: 'the ' }, { text: 'release', match: true }, { text: ` ${n}` }], ...more });
const nothing = { agents: [], channels: [], direct: [], hits: [], more: false, messages: false };

async function setup(t) {
  const harness = await createPreactHarness(t);
  const module = await harness.importDashboardModule('js/chat-tab-search.js');
  const calls = [];
  const api = { search: (params, signal) => new Promise((resolve, reject) => {
    calls.push({ params, signal, resolve, reject });
    signal.addEventListener('abort', () => reject(new Error('aborted')));
  }) };
  return { ...harness, ...module, calls, search: module.createChatSearch({ api }) };
}

test('the address holds a search, and only what counts', async (t) => {
  const { searchItem, readSearch } = await setup(t);
  assert.equal(searchItem({ q: ' ann ', messages: false, from: 'agt_x' }), 'q=ann', 'filters are for messages');
  const asked = { q: '"a b" ö&=', messages: true, from: 'agt_x', in: 'ch_1', after: '2026-01-02', before: '' };
  assert.deepEqual(readSearch(searchItem(asked)), asked);
  assert.equal(readSearch('').q, '');
});

test('a new search ends the one before it, and Back finds the old one still there', async (t) => {
  const { calls, search } = await setup(t);
  search.open('q=one');
  search.open('q=two');
  assert.equal(calls[0].signal.aborted, true);
  calls[1].resolve({ ...nothing, agents: [{ agent_id: 'agt_a', name: 'two' }] });
  await settled();
  assert.equal(search.view.value.agents[0].name, 'two');
  search.top = 120;
  search.open('q=two');
  assert.equal(calls.length, 2);
  assert.equal(search.top, 120);
  search.open('q=two', true);
  assert.equal(calls.length, 3, 'somebody who searches again gets what is new');
  search.open('q=three');
  assert.equal(search.top, 0);
  search.stop();
  assert.equal(calls[3].signal.aborted, true);
  search.open('q=three');
  assert.equal(calls.length, 5, 'one that was ended is asked again');
});

test('messages are asked for only with the checkbox, with their filters and pages', async (t) => {
  const { calls, search } = await setup(t);
  search.open('q=release');
  assert.deepEqual(calls[0].params, { q: 'release' });
  search.open('q=release&messages=1&from=operator&after=2026-01-02&before=2026-01-05');
  const { params } = calls[1];
  assert.equal(params.messages, 1);
  assert.equal(new Date(params.since).getTime(), new Date(2026, 0, 3).getTime(), 'after the whole day');
  assert.equal(new Date(params.until).getTime(), new Date(2026, 0, 5).getTime());
  calls[1].resolve({ ...nothing, messages: true, hits: [hit(9), hit(8)], more: true });
  await settled();
  void search.older();
  void search.older();
  assert.equal(calls.length, 3, 'one at a time');
  assert.equal(calls[2].params.before, 'po_8');
  calls[2].resolve({ ...nothing, messages: true, hits: [hit(7)], more: false });
  await settled();
  assert.deepEqual(search.view.value.hits.map(({ post }) => post.seq), [9, 8, 7]);
});

test('the page shows names first, says what was not searched, and opens a hit at its post', async (t) => {
  const { calls, search, SearchPane, html, preact, document, act } = await setup(t);
  const opened = [];
  const asked = [];
  const host = document.createElement('div');
  document.body.append(host);
  const draw = () => preact.render(html`<${SearchPane} search=${search} snapshot=${{ agents: [{ agent_id: 'agt_a', title: 'ann' }] }} channels=${[channel('ui')]}
    onSearch=${(item) => { asked.push(item); search.open(item); }} onOpen=${(what) => opened.push(what)} onBack=${() => {}} />`, host);
  await act(async () => { search.open('q=ann'); draw(); });
  await act(async () => {
    calls[0].resolve({ ...nothing, agents: [{ agent_id: 'agt_aaaaaaaaaaaa', name: 'ann', retired: true }], channels: [channel('ann-plans', { private: true, along: 'private' })] });
    await settled();
  });
  assert.match(host.textContent, /retired/);
  assert.match(host.textContent, /private, you are not in it/);
  assert.match(host.textContent, /Messages were not searched/);
  assert.equal(host.querySelector('[name="chat-search-from"]'), null);
  await act(async () => { host.querySelector('.chat-search-note button').click(); await settled(); });
  assert.equal(asked.at(-1), 'q=ann&messages=1');
  assert.ok(host.querySelector('[name="chat-search-from"]'), 'the filters come with it');
  await act(async () => { calls[1].resolve({ ...nothing, messages: true, hits: [hit(9, { post: { ...hit(9).post, thread: 'po_1' } })] }); await settled(); });
  assert.equal(host.querySelector('mark').textContent, 'release');
  assert.doesNotMatch(host.textContent, /not searched/);
  await act(async () => { host.querySelector('.chat-hit').click(); });
  assert.deepEqual(opened, [{ channel: 'ui', thread: 'po_1', at: { post: 'po_9', seq: 9 } }]);
  await act(async () => { search.open('q=rel&messages=1'); calls[2].resolve({ ...nothing, messages: true, whole: true }); await settled(); });
  assert.match(host.textContent, /Nothing found/);
  assert.match(host.textContent, /up to 3 letters are searched whole/);
});
