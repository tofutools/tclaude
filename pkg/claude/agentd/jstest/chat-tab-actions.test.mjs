import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

async function setup(t, api, extra = {}) {
  const harness = await createPreactHarness(t);
  const { createChatActions } = await harness.importDashboardModule('js/chat-tab-actions.js');
  const told = [];
  const actions = createChatActions({ api, state: { refresh: async () => {} }, notify: (text) => told.push(text), confirm: async () => true, ...extra });
  return { actions, told };
}

async function drafting(t) {
  const harness = await createPreactHarness(t);
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  let n = 0;
  return createDrafts({ uuid: () => `key-${++n}` });
}

test('a post sent again after a failure keeps its key; written anew it gets another', async (t) => {
  const drafts = await drafting(t);
  const sent = [];
  let failing = true;
  const send = () => drafts.send('c', { channel: 'c', thread: '' }, async ({ key, body }) => { sent.push([key, body]); if (failing) throw new Error('down'); });
  drafts.change('c', { text: '\n    code\n' });
  await send();
  assert.equal(drafts.of('c').value.error, 'down');
  await send();
  drafts.change('c', { text: '' });
  drafts.change('c', { text: '    code' });
  failing = false;
  await send();
  assert.deepEqual(sent, [['key-1', '    code'], ['key-1', '    code'], ['key-2', '    code']]);
  assert.equal(drafts.of('c').value.text, '');
});

test('a post on its way is not sent twice, and a question needs somebody', async (t) => {
  const drafts = await drafting(t);
  let release;
  let count = 0;
  const post = () => { count += 1; return new Promise((resolve) => { release = resolve; }); };
  drafts.change('c', { text: 'x', asking: true });
  await drafts.send('c', {}, post);
  assert.match(drafts.of('c').value.error, /who should answer/);
  drafts.change('c', { ask: 'agt_a' });
  const first = drafts.send('c', {}, post);
  await drafts.send('c', {}, post);
  assert.equal(drafts.of('c').value.busy, true);
  release();
  await first;
  assert.equal(count, 1);
  assert.equal(drafts.of('c').value.busy, false);
});

test('files go ahead, under the names in the list, and the post takes their token', async (t) => {
  const up = [];
  const sent = [];
  const { actions } = await setup(t, { post: async (post) => { sent.push(post); return {}; } }, { upload: async (files) => { up.push(files.map((f) => f.name)); return 'tok'; } });
  await actions.send({ channel: 'c', body: '', files: [{ id: 1, name: 'pasted-1.png', file: new File(['x'], '', { type: 'image/png' }) }] });
  assert.deepEqual(up, [['pasted-1.png']]);
  assert.equal(sent[0].token, 'tok');
});

test('a name that reached nobody is told, and a failed change without a form too', async (t) => {
  const { actions, told } = await setup(t, { post: async () => ({ unresolved: ['@nobody'] }), setDone: async () => { throw new Error('archived'); } });
  await actions.send({ channel: 'c', body: '@nobody' });
  await actions.setDone('po_1', true);
  assert.match(told[0], /@nobody/);
  assert.equal(told[1], 'archived');
});
