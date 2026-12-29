// js/chat-tab-copy-folds.js: posts that went on in a new thread are one line in the old one.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const folded = (fold, more = {}) => ({ fold, thread: `po_new${fold}`, name: 'Slow pictures', channel_id: 'ch_1', address: 'ch:webshop/main', by: 'agt_2', by_name: 'bob', at: '2026-12-28T10:20:00Z', ...more });
const post = (n, more = {}) => ({ id: `po_${n}`, seq: n, thread: 'po_1', author: 'agt_1', body: `post ${n}`, created_at: '2026-12-28T10:00:00Z', ...more });
const row = (n, fold = 0, follows = false) => ({ kind: 'post', key: `po_${n}`, follows, post: post(n, fold ? { folded: folded(fold) } : {}) });
const day = { kind: 'day', key: 'day' };

async function load(t) {
  const harness = await createPreactHarness(t);
  return { harness, ...await harness.importDashboardModule('js/chat-tab-copy-folds.js') };
}
const shown = (items) => items.map((item) => (item.kind === 'fold' ? `[${item.posts.map(({ seq }) => seq)}${item.fresh ? ' new' : ''}${item.open ? ' open' : ''}]` : item.key + (item.follows ? '+' : ''))).join(' ');

test('what follows each other and is folded for one thread is one line', async (t) => {
  const { foldCopied } = await load(t);
  const lines = (items, runs = [], kept = []) => shown(foldCopied(items, { runs: new Set(runs), kept: new Set(kept) }));
  assert.equal(lines([row(2), row(3, 1), row(4, 1, true), row(5, 0, true), row(6, 0, true)]), 'po_2 [3,4] po_5 po_6+', 'the first after it says who wrote it');
  assert.equal(lines([row(2, 1), row(3, 2), row(4, 2)]), '[2] [3,4]', 'a line for each thread');
  assert.equal(lines([row(2, 1), day, row(3, 1), day, row(4)]), '[2,3] day po_4', 'the day between them is behind it');
  assert.equal(lines([row(2, 1), { kind: 'new', key: 'new' }, row(3, 1)]), '[2] new [3 new]', 'the line New is not');
  assert.equal(lines([row(2, 1), day, row(3, 1, true)], ['po_3']), '[2,3 open] po_2 day po_3+');
  const open = foldCopied([row(2, 1), row(3, 1, true), row(4, 0, true), row(5, 0, true)], { runs: new Set(['po_2']), kept: new Set() });
  assert.equal(shown(open), '[2,3 open] po_2 po_3+ po_4 po_5+', 'the first after them says who wrote it');
  assert.deepEqual(open.map(({ ofFold }) => !!ofFold), [false, true, true, false, false], 'and which ones they are is marked');
  assert.equal(lines([row(2, 1), row(3, 1), row(4, 1)], [], ['po_3']), '[2] po_3 [4]', 'one that is being changed stays');
});

test('the line leads to the new thread, opens for oneself, and then unfolds for everybody', async (t) => {
  const { harness, CopyFold, foldCopied } = await load(t);
  const calls = [];
  const actions = { setFold: async (...what) => { calls.push(what); } };
  const items = [row(2, 1), row(3, 1)];
  const List = () => foldCopied(items).map((item) => (item.kind === 'fold' ? harness.html`<${CopyFold} key=${item.key} ...${item} actions=${actions} />` : harness.html`<p key=${item.key}>${item.post.body}</p>`));
  const { container } = await harness.mount(harness.html`<${List} />`);
  assert.match(container.textContent, /2 posts\s*continued in .*Slow pictures.* · folded by bob, /);
  assert.doesNotMatch(container.textContent, /post 2|for everybody/);
  const press = (at) => harness.act(async () => { container.querySelectorAll('button')[at].click(); });
  await press(0);
  assert.match(container.textContent, /post 2post 3/);
  const all = [...container.querySelectorAll('button')].find((one) => one.textContent === 'Unfold for everybody');
  await harness.act(async () => { all.click(); });
  assert.deepEqual(calls, [['po_new1', false]]);
  await press(0);
  assert.doesNotMatch(container.textContent, /post 2/);
});

test('posts that are not folded can be, but for a thread’s first', async (t) => {
  const { harness, FoldHere } = await load(t);
  const text = async (its, to, actions = { setFold() {} }) => (await harness.mount(harness.html`<div><${FoldHere} post=${its} to=${{ thread: 'po_9', ...to }} actions=${actions} /></div>`)).container.textContent.trim();
  assert.equal(await text(post(2), { posts: 1 }), '· Fold the post here');
  assert.equal(await text(post(1, { thread: '' }), { posts: 3 }), '· Fold the 3 posts here');
  assert.equal(await text(post(1, { thread: '' }), { posts: 1 }), '');
  assert.equal(await text(post(2), { posts: 2, folded: true }), '');
  assert.equal(await text(post(2), { posts: 2 }, null), '');
});
