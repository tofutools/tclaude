// Files of a post to another machine: what its field takes, and how they go.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const MB = 1024 * 1024;
const CH = 'ch_000000000001@laptop';
const channel = { id: CH, address: CH, name: 'plans', group: 'web', kind: 'topic', version: 1 };
const file = (name, size = 1000) => ({ id: name, name, size, file: new File(['x'], name) });

// setup is a channel there. answers are what the daemon says when it is asked how far the post is.
async function setup(t, { files = { open: true, max_files: 20, max_bytes: 256 * MB, max_all_bytes: 256 * MB }, answers = [], post, uploadFails = null } = {}) {
  const harness = await createPreactHarness(t);
  const { createElsewhere, ElsewhereChannel } = await harness.importDashboardModule('js/chat-tab-elsewhere.js');
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  const log = [];
  const api = {
    history: async () => { await hold; return { channel, posts: [], more: false, files, can: ['search'] }; },
    post: async (body) => { log.push(['post', body]); return post ? post(body, log) : { sending: true, key: body.key, size_bytes: 10 * MB }; },
    sending: async (key) => {
      log.push(['sending', key]);
      const next = answers.shift();
      if (next instanceof Error) throw next;
      return next;
    },
  };
  let release;
  let hold;
  const elsewhere = createElsewhere({ api, wait: () => new Promise((done) => { release = done; }) });
  const drafts = createDrafts({ uuid: () => 'key-1' });
  let uploads = 0;
  const actions = { notify() {}, uploadFiles: async (list) => { if (uploadFails) throw uploadFails; uploads += 1; log.push(['upload', list.map(({ name }) => name)]); return `token-${uploads}`; } };
  elsewhere.open(CH);
  const { container } = await harness.mount(harness.html`<${ElsewhereChannel} elsewhere=${elsewhere} writing=${{ actions, drafts }} onThread=${() => {}} onBack=${() => {}} />`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 4; i += 1) await new Promise((done) => { setTimeout(done, 0); }); });
  await harness.act(() => elsewhere.channel.check());
  await settle();
  const attach = async (...list) => { await harness.act(() => drafts.addFiles(CH, () => list)); };
  const send = async () => { await harness.act(() => { container.querySelector('.chat-send').click(); }); await settle(); };
  const ask = async () => { await harness.act(() => release()); await settle(); };
  return { harness, container, log, elsewhere, settle, holdReading: () => { hold = new Promise(() => {}); }, drafts, attach, send, ask, draft: () => drafts.of(CH).value, picker: () => container.querySelector('[name="chat-files"]') };
}

test('a machine that takes files has the button, an older one has none', async (t) => {
  assert.ok((await setup(t)).picker());
  await t.test('older', async (inner) => assert.equal((await setup(inner, { files: { open: true } })).picker(), null));
  await t.test('without a word of files', async (inner) => assert.equal((await setup(inner, { files: null })).picker(), null));
});

test('its limits hold, and those of here', async (t) => {
  const { attach, send, draft, log, container, harness, picker } = await setup(t, { files: { max_files: 2, max_bytes: 10 * MB, max_all_bytes: 12 * MB } });
  await attach(file('a.png', 8 * MB), file('b.png', 8 * MB));
  await send();
  assert.match(draft().error, /16 MiB together; 12 MiB is the most/);
  Object.defineProperty(picker(), 'files', { configurable: true, value: [new File(['x'], 'c.png')] });
  await harness.act(() => harness.fireEvent(picker(), 'change'));
  assert.match(container.querySelector('.ui-error').textContent, /at most 2 files/);
  assert.deepEqual(log, []);
});

test('files go by themselves: the field shows how far, and is empty once the post is there', async (t) => {
  const { attach, send, ask, draft, log, container } = await setup(t, { answers: [
    { state: 'sending', sent_bytes: 4 * MB, size_bytes: 10 * MB }, { state: 'sent', post: { id: 'po_1@laptop' } }] });
  await attach(file('plan.pdf'));
  await send();
  assert.deepEqual(log, [['upload', ['plan.pdf']], ['post', { channel: CH, thread: '', body: '', ask: '', key: 'key-1', token: 'token-1', later: true }]]);
  assert.equal(draft().busy, true);
  await ask();
  assert.equal(container.querySelector('.chat-sent-so-far').textContent, '4.0 MiB of 10 MiB sent');
  assert.equal(draft().files.length, 1, 'they stay until it is there');
  await ask();
  assert.equal(draft().files.length, 0);
  assert.equal(draft().busy, false);
  assert.equal(container.querySelector('.chat-sent-so-far'), null);
});

test('one that failed stays in the field, and goes on with the same key and upload', async (t) => {
  const { attach, send, ask, draft, log } = await setup(t, { answers: [{ state: 'failed', code: 'peer_unreachable', error: 'laptop does not answer' }, { state: 'sent', post: { id: 'po_1@laptop' } }] });
  await attach(file('plan.pdf'));
  await send();
  await ask();
  assert.match(draft().error, /laptop didn’t answer.*safe to send it again/);
  assert.deepEqual([draft().busy, draft().files.length, draft().sent], [false, 1, null]);
  await send();
  await ask();
  assert.equal(draft().files.length, 0);
  assert.equal(log.filter(([what]) => what === 'upload').length, 1);
  assert.deepEqual(log.filter(([what]) => what === 'post').map(([, body]) => [body.key, body.token]), [['key-1', 'token-1'], ['key-1', 'token-1']]);
});

test('a refusal is said as it is', async (t) => {
  const { attach, send, ask, draft } = await setup(t, { answers: [{ state: 'failed', code: 'machine_limited', error: 'laptop takes no more files from here today' }] });
  await attach(file('plan.pdf'));
  await send();
  await ask();
  assert.equal(draft().error, 'laptop takes no more files from here today');
});

test('an upload that did not get here is no silence of the other machine', async (t) => {
  const { attach, send, draft, log } = await setup(t, { uploadFails: Object.assign(new Error('attachment upload failed: no space left'), { status: 500 }) });
  await attach(file('plan.pdf'));
  await send();
  assert.equal(draft().error, 'attachment upload failed: no space left');
  assert.deepEqual(log, []);
});

test('what the machine takes is still known while a filter has the channel read again', async (t) => {
  const { harness, elsewhere, settle, holdReading } = await setup(t);
  holdReading();
  await harness.act(() => elsewhere.setFilter('q=plan'));
  await settle();
  assert.equal(elsewhere.channel.feed.value.view.value.channel, null);
  assert.equal(elsewhere.searches.value.takes.maxFiles, 8);
});

test('a daemon that began anew is given the post again, and an upload that is gone too', async (t) => {
  const gone = Object.assign(new Error('no such post is on its way'), { status: 404, code: 'not_found' });
  let tries = 0;
  const { attach, send, ask, draft, log } = await setup(t, { answers: [new Error('no connection'), gone, { state: 'sent', post: { id: 'po_1@laptop' } }], post: async (body) => {
    tries += 1;
    if (tries === 2) throw Object.assign(new Error('attachment batch is missing or expired'), { status: 400, code: 'attachments' });
    return { sending: true, key: body.key, size_bytes: 1 };
  } });
  await attach(file('plan.pdf'));
  await send();
  await ask();
  assert.equal(draft().busy, true, 'one question without an answer is no end');
  await ask();
  await ask();
  assert.equal(draft().files.length, 0);
  assert.deepEqual(log.filter(([what]) => what === 'post').map(([, body]) => [body.key, body.token]), [['key-1', 'token-1'], ['key-1', 'token-1'], ['key-1', 'token-2']]);
});
