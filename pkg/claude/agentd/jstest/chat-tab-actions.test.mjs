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

test('the same post after a failure keeps its key, however the field came to say it', async (t) => {
  const drafts = await drafting(t);
  const sent = [];
  const send = () => drafts.send('c', { channel: 'c', thread: '' }, async ({ key, body }) => { sent.push([key, body]); throw new Error('down'); });
  drafts.change('c', { text: '\n    code\n' });
  assert.equal(await send(), false);
  assert.equal(drafts.of('c').value.error, 'down');
  await send();
  drafts.change('c', { asking: true, ask: 'agt_a' });
  drafts.change('c', { asking: false, ask: '' });
  drafts.change('c', { text: '    code\n\n' });
  await send();
  drafts.change('c', { text: 'other' });
  await send();
  drafts.change('c', { text: '    code' });
  await send();
  assert.deepEqual(sent, [['key-1', '    code'], ['key-1', '    code'], ['key-1', '    code'], ['key-2', 'other'], ['key-1', '    code']]);
});

test('a list that was only begun is not posted', async (t) => {
  const drafts = await drafting(t);
  const sent = [];
  const send = (text) => { drafts.change('c', { text }); return drafts.send('c', { channel: 'c', thread: '' }, async ({ body }) => { sent.push(body); return {}; }); };
  await send('Three things:\n- ');
  await send('- ');
  assert.deepEqual(sent, ['Three things:']);
});

test('a field that was emptied, or whose post is in, starts a new post', async (t) => {
  const drafts = await drafting(t);
  const keys = [];
  let failing = true;
  const send = () => drafts.send('c', {}, async ({ key }) => { keys.push(key); if (failing) throw new Error('down'); });
  drafts.change('c', { text: 'ok' });
  await send();
  drafts.change('c', { text: '' });
  drafts.change('c', { text: 'ok' });
  failing = false;
  assert.equal(await send(), true);
  assert.equal(drafts.of('c').value.text, '');
  drafts.change('c', { text: 'ok' });
  await send();
  assert.deepEqual(keys, ['key-1', 'key-2', 'key-3']);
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
  drafts.change('c', { text: 'changed' });
  drafts.addFiles('c', () => [{ id: 1 }]);
  assert.deepEqual([drafts.of('c').value.text, drafts.of('c').value.files], ['x', []], 'a post on its way takes no change');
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

test('without an answer the post may be in; without a token its files are not', async (t) => {
  const { actions } = await setup(t, { post: async () => { throw new TypeError('Failed to fetch'); } }, { upload: async () => '' });
  await assert.rejects(actions.send({ channel: 'c', body: 'x' }), (error) => error.unsure === true);
  await assert.rejects(actions.send({ channel: 'c', body: 'x', files: [{ id: 1, name: 'a', file: new File(['x'], 'a') }] }), /could not be uploaded/);
  const refused = await setup(t, { post: async () => { throw Object.assign(new Error('no'), { status: 409 }); } });
  await assert.rejects(refused.actions.send({ channel: 'c', body: 'x' }), (error) => error.unsure === false);
});

test('a post that was stored and deleted before it is sent again is sent anew', async (t) => {
  const drafts = await drafting(t);
  const keys = [];
  drafts.change('c', { text: 'x' });
  await drafts.send('c', {}, async ({ key }) => { keys.push(key); throw new Error('down'); });
  assert.equal(await drafts.send('c', {}, async ({ key }) => { keys.push(key); return key === 'key-1' ? { deleted_at: 'then' } : {}; }), true);
  assert.deepEqual(keys, ['key-1', 'key-1', 'key-2']);
  const said = async (error) => { drafts.change('d', { text: 'x' }); await drafts.send('d', {}, async () => { throw Object.assign(error, { unsure: true }); }); return drafts.of('d').value.error; };
  assert.equal(await said(new TypeError('Failed to fetch')), "No connection. It's safe to send it again: it is posted only once.");
  drafts.addFiles('d', () => [{ id: 1, size: 1, file: new File(['a'], 'a') }]);
  assert.equal(drafts.of('d').value.error, '', 'with a file it is another post');
  drafts.addFiles('d', () => []);
  assert.match(await said(Object.assign(new Error('HTTP 502'), { status: 502 })), /^No proper answer came \(HTTP 502\)\. It's safe/);
  assert.equal(drafts.of('c').value.text, '');
});

test('another file is another post, whatever its id in the list', async (t) => {
  const drafts = await drafting(t);
  const keys = [];
  const send = () => drafts.send('c', {}, async ({ key }) => { keys.push(key); throw new Error('down'); });
  const a = { id: 1, size: 1, file: new File(['a'], 'a') };
  drafts.change('c', { text: 'see' });
  drafts.addFiles('c', () => [a]);
  await send();
  drafts.addFiles('c', () => [{ id: 1, size: 1, file: new File(['b'], 'b') }]);
  await send();
  drafts.addFiles('c', () => [a]);
  await send();
  assert.deepEqual(keys, ['key-1', 'key-2', 'key-1']);
});

test('what waits for the operator is not crowded out by what waits for others', async () => {
  const { createChatAPI } = await import('../dashboard/js/chat-tab-api.js');
  const mine = { thread: 'po_9', waits_for: { id: 'operator' } };
  const theirs = { thread: 'po_1', waits_for: { id: 'agt_a' } };
  const api = createChatAPI({ fetchImpl: async (path) => new Response(JSON.stringify(String(path).includes('on=me') ? { waiting: [mine], more: false } : { waiting: [theirs, { ...mine, thread: 'po_2' }], more: true, moreConfirm: false, confirm: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } }) });
  assert.deepEqual(await api.waiting(), { rows: [mine, theirs], more: true, moreConfirm: false, confirm: [], there: { rows: [], more: 0, next: '' }, back: { rows: [], more: 0, last: 0 } });
});

test('a direct message nobody has written in is empty, and another missing channel an error', async () => {
  const { createChatAPI } = await import('../dashboard/js/chat-tab-api.js');
  const api = createChatAPI({ fetchImpl: async () => new Response(JSON.stringify({ error: 'no such channel' }), { status: 404, headers: { 'Content-Type': 'application/json' } }) });
  const { channel, posts } = await api.history('dm:agt_a', {});
  assert.deepEqual([channel.id, channel.kind, posts], ['dm:agt_a', 'direct', []]);
  await assert.rejects(api.history('ch_1', {}));
});

const undoing = () => {
  const told = [];
  return { told, notify: (text, error, options) => told.push({ text, error: !!error, undo: options?.action?.run }) };
};

test('archiving, and taking an agent out, can be undone from the notice', async (t) => {
  const asked = [];
  const { told, notify } = undoing();
  const api = { editChannel: async (...what) => asked.push(['edit', ...what]), takeOut: async (...what) => asked.push(['out', ...what]), add: async (...what) => asked.push(['in', ...what]), setAdmin: async (...what) => asked.push(['admin', ...what]) };
  const { actions } = await setup(t, api, { notify });
  await actions.archive({ id: 'ch_2', name: 'bugs' });
  assert.match(told[0].text, /bugs is archived/);
  await told[0].undo();
  await actions.takeOut({ id: 'ch_2', name: 'bugs' }, { id: 'agt_a', name: 'ann' });
  assert.match(told[1].text, /ann is no longer in bugs/);
  await told[1].undo();
  assert.deepEqual(asked, [['edit', 'ch_2', { archived: true }], ['edit', 'ch_2', { archived: false }], ['out', 'ch_2', 'agt_a'], ['in', 'ch_2', 'agt_a']]);
  assert.equal(actions.membersAt.value, 2, 'the members are asked for again');
  asked.length = 0;
  await actions.takeOut({ id: 'ch_2', name: 'bugs', admins: ['agt_a'] }, { id: 'agt_a', name: 'ann' });
  await told[2].undo();
  assert.deepEqual(asked, [['out', 'ch_2', 'agt_a'], ['in', 'ch_2', 'agt_a'], ['admin', 'ch_2', 'agt_a', true]], 'an admin comes back as one');
});

test('who could not be invited is said: in the form when it was nobody, else in a notice', async (t) => {
  const { told, notify } = undoing();
  const api = { add: async (_, agent) => { if (agent === 'agt_b') throw new Error('retired'); } };
  const { actions } = await setup(t, api, { notify });
  await assert.rejects(actions.addAll({ id: 'ch_2' }, [{ id: 'agt_b', title: 'bob' }]), /Not added: bob \(retired\)/);
  assert.equal(told.length, 0);
  await actions.addAll({ id: 'ch_2' }, [{ id: 'agt_a', title: 'ann' }, { id: 'agt_b', title: 'bob' }]);
  assert.match(told[0].text, /not added: bob \(retired\)/);
});

test('who is not there is told where the post is, and the last admin goes only after a question', async (t) => {
  const harness = await createPreactHarness(t);
  const { createChatActions } = await harness.importDashboardModule('js/chat-tab-actions.js');
  const did = []; const asked = []; let yes = false;
  const api = Object.fromEntries(['add', 'invite', 'post', 'setAdmin', 'takeBack'].map((name) => [name, async (...what) => { did.push([name, ...what]); }]));
  const actions = createChatActions({ api, state: { refresh: async () => {} }, notify: (text) => did.push(['notify', text]), confirm: async (question) => { asked.push(question.body); return yes; } });
  const channel = { id: 'ch_2', kind: 'topic', name: 'bugs', group: 'web', admins: ['agt_a'] };
  const run = actions.absent(() => channel);
  const before = actions.membersAt.value;
  await run.add({ id: 'agt_g', name: 'gus' }, { id: 'post_1' });
  await run.invite({ id: 'agt_g', name: 'gus' }, { id: 'post_1' });
  assert.equal(actions.membersAt.value, before + 2, 'the members are asked for again');
  await run.dm({ id: 'agt_g', name: 'gus' }, { id: 'post_1', body: '@gus one\ntwo' });
  assert.deepEqual(did, [['add', 'ch_2', 'agt_g', 'post_1'], ['invite', 'ch_2', 'agt_g', 'post_1'],
    ['post', { channel: 'dm:agt_g', key: 'absent-post_1-agt_g', body: 'I named you in #bugs (web), where you are not a member:\n\n> @gus one\n> two' }]]);

  await actions.absent(() => ({ ...channel, kind: 'main', name: 'web' })).dm({ id: 'agt_g', name: 'gus' }, { id: 'post_1', body: 'x' });
  assert.match(did[3][1].body, /in #main \(web\),/, 'as the CLI writes it');

  did.length = 0;
  const ann = { id: 'agt_a', name: 'ann' };
  await actions.setAdmin(channel, ann, false);
  assert.deepEqual(did, []);
  yes = true;
  await actions.setAdmin({ ...channel, private: true }, ann, false);
  assert.match(asked[0], /no other admin\. Only you and the owners of web can manage it/);
  assert.match(asked[1], /Only you, and owners of web who are in it, can manage it/);
  await actions.setAdmin({ ...channel, admins: ['agt_a', 'agt_b'] }, ann, false);
  await actions.setAdmin(channel, { id: 'agt_b', name: 'bob' }, true);
  assert.equal(asked.length, 2, 'asks only for the last one');
  await actions.takeBack(channel, { id: 'agt_g' });
  assert.deepEqual(did, [['setAdmin', 'ch_2', 'agt_a', false], ['setAdmin', 'ch_2', 'agt_a', false], ['setAdmin', 'ch_2', 'agt_b', true], ['takeBack', 'ch_2', 'agt_g']]);
});
