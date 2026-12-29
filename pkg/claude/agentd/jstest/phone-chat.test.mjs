// js/phone-chat-*.js: the chat on a phone, driven through what the operator taps.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (seq, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`, created_at: at(seq), ...extra });
const web = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', address: 'ch:web/main', version: 3, last_seq: 3, read_seq: 1, unread: { posts: 2, named: 1 } };
const bugs = { id: 'ch_2', kind: 'topic', group: 'web', name: 'bugs', address: 'ch:web/bugs', version: 1, last_seq: 0, read_seq: 0 };
const news = { ...bugs, id: 'ch_3', name: 'news', unread: { posts: 1, named: 0 } };
const direct = { id: 'dm_1', kind: 'direct', group: '', name: 'ann', address: 'dm:agt_a', private: true, version: 1, last_seq: 1, read_seq: 1 };
const memory = () => { const kept = new Map(); return { getItem: (key) => kept.get(key) ?? null, setItem: (key, value) => kept.set(key, value), removeItem: (key) => kept.delete(key) }; };

async function setup(t, { store = memory(), prefs = memory(), question = false, away = false, members = [], lost = false } = {}) {
  const harness = await createPreactHarness(t);
  const [{ PhoneChat }, { createChatState }, { createChatActions }, { phonePage }, { PhoneSheetHost }, { loadMarkdownParser }] = await Promise.all([
    'phone-chat-island', 'chat-tab-state', 'chat-tab-actions', 'phone-page', 'phone-sheet', 'markdown-model',
  ].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const calls = [];
  const rows = [bugs, news, web, direct].map((row) => ({ ...row }));
  const posts = [post(1, question ? { body: '@operator which one?', mentions: [{ id: 'operator', name: 'operator' }], state: { thread: 'po_1', replies: 0, version: 1, waits_for: { id: 'operator', name: 'operator' } } } : {}), post(2, { state: { thread: 'po_2', replies: 1, version: 2 } }), post(3, { author: 'operator', author_name: 'operator' })];
  const api = {
    channels: async () => { if (lost) throw new Error('no answer'); return rows; },
    history: async (id) => { if (lost) throw new Error('no answer'); return { channel: rows.find((row) => row.id === id) || { id, address: id, kind: 'direct', version: 0, last_seq: 0 }, posts: id === 'ch_1' ? posts : [], more: false }; },
    thread: async (id) => ({ channel: rows[2], first: posts.find((entry) => entry.id === id), posts: [post(4, { thread: id, body: 'a reply' })], more: false }),
    waiting: async () => ({ rows: [], more: false }),
    members: async () => ({ members }),
    read: async (what) => {
      calls.push(['read', what]);
      const row = rows[2];
      if (what.unread) row.read_seq = Number(what.post.slice(3)) - 1;
      else if (what.channel === 'ch_1') row.read_seq = what.seq;
      row.unread = { posts: row.last_seq - row.read_seq, named: 0, ...(row.unread?.threads ? { threads: row.unread.threads } : {}) };
      return what.channel === 'ch_1' || what.post ? { ...row } : rows.find((entry) => entry.id === what.channel);
    },
    edit: async (id, body) => { calls.push(['edit', id, body]); return {}; },
    post: async (draft) => { calls.push(['post', draft.body]); return { ...post(9, { author: 'operator' }), wakes: await api.wakes({ channel: draft.channel }).then((answer) => answer.wakes) }; },
    wakes: async ({ channel }) => ({ wakes: channel === 'dm_1' && away ? [{ id: 'agt_a', name: 'ann', online: false, can_start: true }] : [] }),
    search: async (params) => { calls.push(['search', params]); return { agents: [], channels: [], direct: [], messages: !!params.messages, hits: params.messages ? [{ post: post(4, { thread: 'po_2' }), channel: web, piece: [{ text: 'a ' }, { text: 'reply', match: true }] }] : [], more: false }; },
    mailboxes: async () => ({ limit: 100, mailboxes: away ? [{ id: 'agt_a', waiting: 4, undelivered: 4, unprocessed: 4, received: 9, read: 5 }] : [] }),
  };
  const ticks = [];
  const said = [];
  const state = createChatState({ api, live: { isOpen: () => false, start() {}, stop() {} }, timers: { setTimeout: (run) => ticks.push(run), clearTimeout() {} }, home: true, announce: (location, correction) => said.push([location, correction]) });
  const actions = createChatActions({ api, state, notify: () => {}, confirm: async () => true });
  state.narrow.value = true;
  const snapshot = harness.signals.signal({ chat: { waiting: 1 }, groups: [{ name: 'web', members: [{ agent_id: 'agt_a', title: 'ann', online: true }] }],
    agents: [{ agent_id: 'agt_a', title: 'ann', online: !away }, { agent_id: 'agt_w', title: 'webmaster' }] });
  const settle = () => harness.act(async () => { for (let i = 0; i < 60; i += 1) await Promise.resolve(); });
  const mounted = await harness.mount(harness.html`<div><${PhoneChat} state=${state} snapshot=${snapshot} actions=${actions} store=${store} prefs=${prefs} /><${PhoneSheetHost} /></div>`);
  await harness.act(() => state.setShown(true));
  await settle();
  const root = mounted.container;
  const tap = async (element) => { await harness.act(() => element.click()); await settle(); };
  const row = (name) => [...root.querySelectorAll('.phone-chat-row')].find((entry) => entry.querySelector('.phone-chat-name')?.textContent.trim() === name);
  const postRow = (id) => root.querySelector(`.chat-post[data-post="${id}"]`);
  const tick = async () => { await harness.act(() => ticks.pop()()); await settle(); };
  return { harness, root, state, api, calls, phonePage, tap, row, postRow, settle, tick, mounted, store, prefs, rows, posts, said, snapshot, actions };
}

test('Home shows what waits, what is new, and folds a group as the Groups tab does', async (t) => {
  const { harness, root, row, tap, state, prefs, mounted } = await setup(t);
  assert.equal(state.open.value.channel, '', 'the first channel is not opened by itself');
  assert.equal(row('web').getAttribute('aria-label'), 'web, new posts, 1 new for you');
  assert.equal(row('bugs'), undefined, 'folded, as in the Groups tab');
  const fold = getByRole(root, 'button', { name: 'What is in web' });
  await tap(fold);
  assert.ok(row('bugs') && row('news'));
  assert.equal(prefs.getItem('tclaude.dash.group.web'), '1');
  await tap(fold);
  assert.equal(row('news'), undefined);
  assert.equal(prefs.getItem('tclaude.dash.group.web'), '0');
  const field = root.querySelector('.phone-chat-jump');
  field.value = 'web';
  await harness.act(() => field.dispatchEvent(new harness.window.Event('input', { bubbles: true })));
  assert.deepEqual([...root.querySelectorAll('.phone-chat-name')].map((name) => name.textContent.trim().replace(/\s+/g, ' ')), ['web', 'webmaster', 'bugs web', 'news web', 'Search for “web”']);
  await tap(row('webmaster'));
  assert.equal(state.open.value.channel, 'dm:agt_w', 'an agent nobody has written with yet');
  await mounted.unmount();
});

test('a tap on a post opens its thread over the channel, and ‹ goes back', async (t) => {
  const { root, row, tap, postRow, phonePage, harness, settle, mounted } = await setup(t);
  await tap(row('web'));
  assert.equal(phonePage.value.title, '# web');
  assert.match(phonePage.value.sub, /1 member, 1 online/);
  await tap(postRow('po_1'));
  assert.equal(phonePage.value.title, postRow('po_1').querySelector('.chat-body, .markdown-document, p')?.textContent.trim().split('\n')[0], 'the thread is named by its first line');
  assert.equal(phonePage.value.sub, '# web');
  assert.match(root.querySelector('.chat-thread-pane').textContent, /a reply/);
  assert.equal(root.querySelector('.phone-chat-posts').hidden, true, 'the channel stays under it');
  await harness.act(() => phonePage.value.onBack());
  await settle();
  assert.equal(root.querySelector('.chat-thread-pane'), null);
  assert.equal(phonePage.value.title, '# web');
  await harness.act(() => phonePage.value.onBack());
  await settle();
  assert.ok(!root.querySelector('.phone-chat-home').className.includes('under'));
  assert.equal(phonePage.value, null);
  await mounted.unmount();
});

async function hold(h, row) {
  const event = new h.harness.window.Event('pointerdown', { bubbles: true, cancelable: true });
  Object.assign(event, { button: 0, pointerId: 1, clientX: 5, clientY: 5 });
  await h.harness.act(() => row.dispatchEvent(event));
  const until = Date.now() + 5000;
  while (!h.root.querySelector('.phone-chat-menu') && Date.now() < until) await h.harness.act(() => new Promise((done) => { setTimeout(done, 20); }));
  assert.ok(h.root.querySelector('.phone-chat-menu'), 'the menu opened');
  return [...h.root.querySelectorAll('.phone-menu-item')];
}
const labels = (items) => items.map((item) => item.querySelector('.phone-menu-label').textContent);

test('a tap on the title of a thread goes to its channel, to be shown the post', async (t) => {
  const { root, row, tap, postRow, phonePage, harness, settle, state, mounted } = await setup(t);
  await tap(row('web'));
  assert.equal(phonePage.value.onTitle, undefined, 'a channel’s title does nothing');
  await tap(postRow('po_1'));
  assert.equal(phonePage.value.titleDoes, 'show in the channel');
  await harness.act(() => phonePage.value.onTitle());
  await settle();
  assert.equal(root.querySelector('.chat-thread-pane'), null);
  assert.equal(state.open.value.thread, '');
  assert.equal(root.querySelector('.phone-chat-posts').hidden, false);
  await mounted.unmount();
});

test('a post that is held offers its menu; marked unread it stays so while the channel is open', async (t) => {
  const h = await setup(t);
  await h.tap(h.row('web'));
  assert.deepEqual(h.calls, [['read', { channel: 'ch_1', seq: 3 }]]);
  const items = await hold(h, h.postRow('po_2'));
  assert.deepEqual(labels(items), ['Reply', 'Open the thread', 'Copy text', 'Copy link', 'New thread from this post…', 'Mark unread', 'Mark done', 'I think it’s done', 'Rename…', 'Mute…', 'Link a task', 'Link a pull request', 'New task', 'Delete this post…']);
  assert.deepEqual([...h.root.querySelectorAll('.phone-chat-menu-title')].map((one) => one.textContent), ['This post', 'Its thread']);
  const sign = (at) => items[at].querySelector('.phone-menu-icon svg').dataset.sign;
  assert.deepEqual([6, 7, 10, 13].map(sign), ['done', 'propose', 'task', 'delete']);
  await h.tap(items[5]);
  assert.deepEqual(h.calls.at(-1), ['read', { post: 'po_2', unread: true }]);
  h.posts.push(post(5));
  Object.assign(h.rows[2], { version: 5, last_seq: 5 });
  await h.tick();
  assert.ok(h.postRow('po_5'), 'more came');
  assert.equal(h.calls.length, 2, 'not told as read again');
  assert.ok(h.root.querySelector('.chat-new-line'));
  await h.harness.act(() => h.phonePage.value.onBack());
  await h.settle();
  await h.tap(h.row('web'));
  assert.deepEqual(h.calls.at(-1), ['read', { channel: 'ch_1', seq: 5 }], 'opened again it is read');
  await h.mounted.unmount();
});

test('a file’s name opens the file and not the thread, and held it offers the post’s menu', async (t) => {
  const h = await setup(t);
  h.posts.find(({ id }) => id === 'po_2').files = [{ id: 1, filename: 'plan.md', size_bytes: 9, markdown: true, url: '/files/1' }];
  await h.tap(h.row('web'));
  const name = getByRole(h.postRow('po_2'), 'button', { name: 'View plan.md' });
  await h.tap(name);
  assert.ok(h.harness.document.querySelector('.markdown-preview-stage'));
  assert.equal(h.root.querySelector('.chat-thread-pane'), null);
  const items = await hold(h, name);
  assert.equal(labels(items)[1], 'Open the thread');
  await h.mounted.unmount();
});

test('a post of the operator is changed in a sheet', async (t) => {
  const h = await setup(t);
  await h.tap(h.row('web'));
  const items = await hold(h, h.postRow('po_3'));
  assert.deepEqual(labels(items), ['Reply', 'Answer in thread', 'Copy text', 'Copy link', 'New thread from this post…', 'Mark unread', 'Edit', 'Mark done', 'Rename…', 'Mute…', 'Link a task', 'Link a pull request', 'New task', 'Delete this post…']);
  await h.tap(items[6]);
  const field = h.root.querySelector('.phone-chat-edit textarea');
  field.value = 'better';
  await h.harness.act(() => field.dispatchEvent(new h.harness.window.Event('input', { bubbles: true })));
  await h.tap(getByRole(h.root, 'button', { name: 'Save' }));
  assert.deepEqual(h.calls.find(([what]) => what === 'edit'), ['edit', 'po_3', 'better']);
  assert.equal(h.root.querySelector('.phone-chat-edit'), null);
  await h.mounted.unmount();
});

test('the arrow up in the empty field opens the sheet for the last post', async (t) => {
  const h = await setup(t);
  await h.tap(h.row('web'));
  const field = h.root.querySelector('.chat-channel-pane .chat-composer textarea');
  field.focus();
  await h.harness.act(() => h.harness.fireEvent(field, 'keydown', { key: 'ArrowUp' }));
  await h.settle();
  assert.equal(h.root.querySelector('.phone-chat-edit textarea').value, 'post 3');
  await h.harness.act(() => h.harness.fireEvent(h.harness.document, 'keydown', { key: 'Escape' }));
  await h.settle();
  assert.equal(h.root.querySelector('.phone-chat-edit'), null);
  assert.equal(h.harness.document.activeElement, field);
  await h.mounted.unmount();
});

test('Enter starts a line, and a text outlives the page', async (t) => {
  const store = memory();
  const h = await setup(t, { store });
  await h.tap(h.row('web'));
  const field = h.root.querySelector('.chat-composer textarea');
  field.value = 'half a thought';
  await h.harness.act(() => field.dispatchEvent(new h.harness.window.Event('input', { bubbles: true })));
  const enter = new h.harness.window.Event('keydown', { bubbles: true, cancelable: true });
  Object.assign(enter, { key: 'Enter' });
  await h.harness.act(() => field.dispatchEvent(enter));
  assert.equal(enter.defaultPrevented, false);
  assert.ok(!h.calls.some(([what]) => what === 'post'));
  const { keptDrafts } = await h.harness.importDashboardModule('js/phone-chat-model.js');
  const again = keptDrafts(store);
  assert.equal(again.of('ch_1').value.text, 'half a thought');
  again.change('ch_1', { text: '' });
  assert.equal(store.getItem('tclaude.phone.chat.drafts'), '[]');
  await h.mounted.unmount();
});

test('a post that was not confirmed has the same key after the page was reloaded', async (t) => {
  const harness = await createPreactHarness(t);
  const { keptDrafts } = await harness.importDashboardModule('js/phone-chat-model.js');
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  const texts = new Map();
  const store = { getItem: (key) => texts.get(key) ?? null, setItem: (key, value) => texts.set(key, value) };
  let n = 0;
  const open = () => keptDrafts(store, createDrafts({ uuid: () => `key-${++n}` }), { load: async () => [], save: async () => {} });
  const keys = [];
  const send = (drafts, fails) => drafts.send('ch_1', {}, async ({ key }) => { keys.push(key); if (fails) throw Object.assign(new Error('lost'), { unsure: true }); return {}; });
  let drafts = open();
  drafts.of('ch_1');
  drafts.change('ch_1', { text: 'once' });
  await send(drafts, true);
  drafts = open();
  drafts.of('ch_1');
  await send(drafts, false);
  assert.deepEqual(keys, ['key-1', 'key-1']);
  drafts = open();
  drafts.of('ch_1');
  drafts.change('ch_1', { text: 'once' });
  await send(drafts, false);
  assert.equal(keys[2], 'key-2', 'the same words later are a new post');
});

test('the files of a draft come back too, and one that does not is named', async (t) => {
  const harness = await createPreactHarness(t);
  const { keptDrafts } = await harness.importDashboardModule('js/phone-chat-model.js');
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  const texts = new Map();
  const store = { getItem: (key) => texts.get(key) ?? null, setItem: (key, value) => texts.set(key, value) };
  const lying = new Map();
  const files = { load: async (at) => lying.get(at) || [], save: async (at, list) => { if (list.length) lying.set(at, list); else lying.delete(at); } };
  const settle = () => new Promise((resolve) => { setTimeout(resolve, 0); });
  const open = () => keptDrafts(store, createDrafts(), files);
  const entry = (id, name) => ({ id, file: new File(['x'], name), name, size: 1, url: '' });
  const namesOf = (drafts) => drafts.of('ch_1').value.files.map(({ name }) => name);

  let drafts = open();
  drafts.of('ch_1');
  drafts.addFiles('ch_1', () => [entry(1, 'a.pdf'), entry(2, 'b.pdf')]);
  drafts = open();
  drafts.of('ch_1');
  // One that is attached before the others are back stays.
  drafts.addFiles('ch_1', (now) => [...now, entry(1, 'c.pdf')]);
  await settle();
  assert.deepEqual(namesOf(drafts), ['a.pdf', 'b.pdf', 'c.pdf']);
  assert.equal(new Set(drafts.of('ch_1').value.files.map(({ id }) => id)).size, 3);
  assert.equal(drafts.of('ch_1').value.error, '');
  assert.equal(lying.get('ch_1').length, 3);

  lying.set('ch_1', lying.get('ch_1').slice(0, 1));
  drafts = open();
  drafts.of('ch_1');
  await settle();
  assert.deepEqual(namesOf(drafts), ['a.pdf']);
  assert.match(drafts.of('ch_1').value.error, /^Not attached any more: b\.pdf, c\.pdf\./);

  assert.equal(await drafts.send('ch_1', { channel: 'ch_1' }, async () => ({})), true);
  assert.equal(lying.size, 0, 'nothing stays of what was sent');
  drafts = open();
  drafts.of('ch_1');
  await settle();
  assert.equal(drafts.of('ch_1').value.error, '');
});

test('a post with files that was on its way when the page went keeps its key, and says so', async (t) => {
  const harness = await createPreactHarness(t);
  const { keptDrafts } = await harness.importDashboardModule('js/phone-chat-model.js');
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  const texts = new Map();
  const store = { getItem: (key) => texts.get(key) ?? null, setItem: (key, value) => texts.set(key, value) };
  const lying = new Map();
  // The browser gives another File for the same content.
  const files = { load: async (at) => (lying.get(at) || []).map((one) => ({ ...one, file: new File(['x'], one.name) })), save: async (at, list) => { if (list.length) lying.set(at, list); else lying.delete(at); } };
  const settle = () => new Promise((resolve) => { setTimeout(resolve, 0); });
  let n = 0;
  const open = async () => { const drafts = keptDrafts(store, createDrafts({ uuid: () => `key-${++n}` }), files); drafts.of('ch_1'); await settle(); return drafts; };
  for (const [text, ask] of [['see this', ''], ['', ''], ['what of this?', 'agt_b@laptop']]) {
    const keys = [];
    let drafts = await open();
    drafts.change('ch_1', { text, asking: !!ask, ask });
    drafts.addFiles('ch_1', () => [{ id: 1, file: new File(['x'], 'a.pdf'), name: 'a.pdf', size: 1, url: '' }]);
    void drafts.send('ch_1', {}, ({ key }) => { keys.push(key); return new Promise(() => {}); });
    await settle();
    drafts = await open();
    assert.match(drafts.of('ch_1').value.error, /not known whether this post has arrived.*safe to send it again/);
    await drafts.send('ch_1', {}, async ({ key, ask: whom }) => { keys.push(key, whom); return {}; });
    assert.deepEqual(keys, [keys[0], keys[0], ask], text);
    drafts = await open();
    assert.deepEqual([drafts.of('ch_1').value.error, drafts.of('ch_1').value.files.length], ['', 0]);
  }
});

test('a post waits for the kept files, and does not go when one is missing', async (t) => {
  const harness = await createPreactHarness(t);
  const { keptDrafts } = await harness.importDashboardModule('js/phone-chat-model.js');
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  const lies = (name, id = name) => ({ id, name, file: new File(['x'], name) });
  // names are those that were kept, kept what the browser still has.
  const open = (names, kept, options) => {
    const texts = new Map([['tclaude.phone.chat.files', JSON.stringify([['ch_1', names.map((name, at) => ({ id: at && names[at - 1] === name ? `${name} 2` : name, name }))]])], ['tclaude.phone.chat.drafts', JSON.stringify([['ch_1', 'see files']])]]);
    const store = { getItem: (key) => texts.get(key) ?? null, setItem: (key, value) => texts.set(key, value) };
    let arrive;
    const loaded = new Promise((resolve) => { arrive = () => resolve(kept); });
    const saved = [];
    const drafts = keptDrafts(store, createDrafts(), { load: () => loaded, save: async (at, files) => { saved.push(files.map(({ name }) => name)); } }, options);
    drafts.of('ch_1');
    const posts = [];
    const send = () => drafts.send('ch_1', { channel: 'ch_1' }, async (post) => { posts.push(post.files.map(({ name }) => name)); return {}; });
    return { drafts, arrive, saved, posts, send, texts };
  };

  const whole = open(['a.pdf', 'b.pdf'], [lies('a.pdf'), lies('b.pdf')]);
  const sending = whole.send();
  assert.deepEqual(whole.posts, []);
  whole.arrive();
  assert.equal(await sending, true);
  assert.deepEqual(whole.posts, [['a.pdf', 'b.pdf']]);
  assert.equal(whole.texts.get('tclaude.phone.chat.files'), '[]', 'they do not come back after that');
  assert.deepEqual(whole.saved.at(-1), []);

  // Two of one name, and one that was taken out before the browser had written that.
  const part = open(['image.jpg', 'image.jpg'], [lies('image.jpg'), lies('taken-out.pdf')]);
  const refused = part.send();
  part.arrive();
  assert.equal(await refused, false);
  assert.deepEqual(part.posts, []);
  assert.match(part.drafts.of('ch_1').value.error, /^Not attached any more: image\.jpg\. /);
  assert.deepEqual(part.drafts.of('ch_1').value.files.map(({ name }) => name), ['image.jpg']);
  assert.equal(await part.send(), true, 'the next time it goes as it stands there');
  assert.deepEqual(part.posts, [['image.jpg']]);

  // One of the same name that is not the one that was attached stays away.
  const other = open(['image.jpg'], [lies('image.jpg', 'an older one')]);
  other.arrive();
  assert.equal(await other.send(), false);
  assert.deepEqual(other.drafts.of('ch_1').value.files, []);

  const typed = open(['a.pdf'], [lies('a.pdf')]);
  const early = typed.send();
  assert.match(typed.drafts.of('ch_1').value.error, /^Reading/);
  typed.drafts.change('ch_1', { text: 'see files and' });
  typed.arrive();
  assert.equal(await early, false);
  assert.match(typed.drafts.of('ch_1').value.error, /text was changed/);
  assert.equal(await typed.send(), true);
  assert.deepEqual(typed.posts, [['a.pdf']]);

  // A slow browser loses nothing, unless one goes on without the files.
  const slow = open(['a.pdf'], [lies('a.pdf')], { wait: 0 });
  assert.equal(await slow.send(), false);
  assert.match(slow.drafts.of('ch_1').value.error, /^Not sent: still reading a\.pdf\. The next Send goes without it; it stays in the field\.$/);
  assert.deepEqual(slow.saved, []);
  slow.arrive();
  for (let i = 0; i < 9; i += 1) await Promise.resolve();
  assert.deepEqual(slow.drafts.of('ch_1').value.files.map(({ name }) => name), ['a.pdf']);
  assert.equal(slow.drafts.of('ch_1').value.error, '');
  const without = open(['a.pdf'], [lies('a.pdf')], { wait: 0 });
  await without.send();
  // They come while the post is on its way, and stay for the next.
  const going = without.send();
  without.arrive();
  assert.equal(await going, true);
  for (let i = 0; i < 9; i += 1) await Promise.resolve();
  assert.deepEqual([without.posts, without.drafts.of('ch_1').value.files.map(({ name }) => name), without.saved.at(-1)], [[[]], ['a.pdf'], ['a.pdf']]);
});

test('the kept files are gone after a week, and a database that the browser closed is opened again', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFileStore } = await harness.importDashboardModule('js/phone-chat-files.js');
  const rows = new Map();
  let opens = 0;
  let closed = false;
  const answer = (result) => { const request = { result }; queueMicrotask(() => request.onsuccess?.()); return request; };
  const files = {
    getAllKeys: () => answer([...rows.keys()]), getAll: () => answer([...rows.values()]), get: (key) => answer(rows.get(key)),
    put: (value, key) => answer(rows.set(key, value)), delete: (key) => answer(rows.delete(key)),
  };
  const idb = { open: () => {
    opens += 1;
    closed = false;
    return answer({ transaction: () => { if (closed) throw new Error('closing'); return { objectStore: () => files }; } });
  } };
  let time = 0;
  const store = createFileStore({ idb, now: () => time });
  await store.save('ch_1', [{ id: 'a', name: 'a.pdf', file: {} }]);
  closed = true;
  assert.equal((await store.load('ch_1'))[0].name, 'a.pdf');
  assert.equal(opens, 2);
  closed = true;
  await store.save('ch_1', []);
  assert.equal(rows.size, 0, 'what was sent does not stay');
  await store.save('ch_2', [{ id: 'b', name: 'b.pdf', file: {} }]);
  time = 8 * 24 * 3600 * 1000;
  await createFileStore({ idb, now: () => time }).prune();
  assert.equal(rows.size, 0);
  await assert.rejects(createFileStore({ idb: null }).prune());
});

test('Now has the questions of the chat, and a tap opens the thread', async (t) => {
  const harness = await createPreactHarness(t);
  const { ChatQuestions } = await harness.importDashboardModule('js/phone-chat-now.js');
  const went = [];
  const asked = (thread, id) => ({ thread, waits_for: { id, name: id }, updated_at: at(1), channel: web, first: post(1, { body: `ask ${thread}` }) });
  const source = { waiting: async () => ({ rows: [asked('po_1', 'operator'), asked('po_2', 'agt_b')], more: false }) };
  const show = (chat) => harness.html`<div><${ChatQuestions} chat=${chat} navigate=${(path) => went.push(path)} source=${source} /></div>`;
  const mounted = await harness.mount(show({ waiting: 2 }));
  await harness.act(async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  const buttons = [...mounted.container.querySelectorAll('button')];
  assert.deepEqual(buttons.map((button) => button.textContent.replace(/\s+/g, ' ').trim().replace(/· .*ann/, '· ann')), ['# web · ann ask po_1', '1 more question in the chat ›']);
  for (const button of buttons) await harness.act(() => button.click());
  assert.deepEqual(went, ['/chat/ch_1/po_1', '/chat/waiting']);
  const off = await harness.mount(show(undefined));
  assert.equal(off.container.textContent, '', 'nothing while the chat is off');
  await off.unmount();
  await mounted.unmount();
});

test('a question nobody answered says Answer, and opens with its field ready', async (t) => {
  const h = await setup(t, { question: true });
  await h.tap(h.row('web'));
  const chip = h.postRow('po_1').querySelector('.chat-thread-chip');
  assert.match(chip.textContent, /Answer\s*◆ waiting for you/);
  await h.tap(chip);
  assert.equal(h.harness.document.activeElement, h.root.querySelector('.chat-thread-pane textarea'));
  assert.equal(h.phonePage.value.title, '@you which one?');
  await h.mounted.unmount();
});

test('the bare address is Home, also on the way back from a channel', async (t) => {
  const h = await setup(t);
  await h.tap(h.row('web'));
  await h.harness.act(() => h.state.restore({ tab: 'chat' }));
  await h.settle();
  assert.equal(h.state.open.value.channel, '');
  assert.deepEqual(h.said.at(-1), [{ tab: 'chat', selection: 'list' }, true]);
  await h.mounted.unmount();
});

test('an agent that is offline: what waits for it, and Start', async (t) => {
  const { root, row, tap, settle, mounted } = await setup(t, { away: true });
  assert.equal(row('ann').getAttribute('aria-label'), 'ann, 4 queued');
  assert.equal(row('ann').querySelector('.chat-mailbox').textContent, '4 queued');
  await tap(row('ann'));
  const line = root.querySelector('.phone-chat-agent');
  for (let i = 0; i < 20 && line.childElementCount < 2; i += 1) await settle();
  assert.ok(getByRole(line, 'button', { name: 'Start ann' }));
  await tap([...line.querySelectorAll('button')].find((button) => button.textContent === '4 queued'));
  assert.match(line.textContent, /9 received · 5 read · 4 queued/);
  assert.match(root.querySelector('.chat-composer').parentElement.textContent, /ann is offline and gets this when it starts/);
  await mounted.unmount();
});

test('with nothing to say about the agent there is no line', async (t) => {
  const { root, row, tap, mounted } = await setup(t);
  await tap(row('ann'));
  assert.equal(root.querySelector('.phone-chat-agent').childElementCount, 0);
  await tap(row('web'));
  assert.equal(root.querySelector('.phone-chat-agent').childElementCount, 0, 'nor in a channel');
  await mounted.unmount();
});

test('the field searches the messages when asked, and ‹ leads from a hit to the hits and Home', async (t) => {
  const { harness, root, tap, phonePage, state, calls, said, settle, mounted } = await setup(t);
  const field = root.querySelector('.phone-chat-jump');
  field.value = 'reply';
  await harness.act(() => field.dispatchEvent(new harness.window.Event('input', { bubbles: true })));
  const box = root.querySelector('.phone-chat-messages input');
  assert.equal(!!box.checked, false);
  await harness.act(() => { box.checked = true; box.dispatchEvent(new harness.window.Event('change', { bubbles: true })); });
  await tap(root.querySelector('.phone-chat-search'));
  assert.equal(phonePage.value.title, 'Search');
  assert.deepEqual(said.at(-1), [{ tab: 'chat', selection: 'search', item: 'q=reply&messages=1' }, false]);
  await tap(root.querySelector('.chat-hit'));
  assert.deepEqual(state.open.value, { channel: 'ch_1', thread: 'po_2' });
  assert.ok(root.querySelector('.chat-thread-pane .chat-post-found[data-post="po_4"]'));
  await harness.act(() => phonePage.value.onBack());
  await settle();
  assert.equal(phonePage.value.title, '# web');
  await harness.act(() => phonePage.value.onBack());
  await settle();
  assert.equal(phonePage.value.title, 'Search');
  assert.ok(root.querySelector('.chat-hit'), 'the hits are still there');
  assert.equal(calls.filter(([what]) => what === 'search').length, 1);
  await harness.act(() => phonePage.value.onBack());
  await settle();
  assert.equal(state.page.value, 'list');
  await mounted.unmount();
});

test('new answers in a channel\'s threads are one tap away', async (t) => {
  const { root, row, tap, rows, tick, state, mounted } = await setup(t);
  rows[2].unread = { posts: 2, named: 1, threads: { po_2: { posts: 1, named: 1, read_seq: 0, last_seq: 4 } } };
  await tick();
  await tap(row('web'));
  await tap([...root.querySelectorAll('.phone-chat-agent button')].find((button) => /1 new for you/.test(button.textContent)));
  assert.equal(state.open.value.thread, 'po_2');
  await mounted.unmount();
});

test('ⓘ shows who is in a channel and what they do, and leads to them', async (t) => {
  const { harness, root, row, tap, state, settle, mounted, phonePage, snapshot } = await setup(t, { members: [{ id: 'agt_g', name: 'guest', guest: true }] });
  await tap(row('web'));
  assert.ok(root.querySelector('.chat-post .chat-dot'), 'what the author does, at the name');
  const about = phonePage.value.actions.find(({ key }) => key === 'about');
  await harness.act(() => about.onClick());
  await settle();
  const names = () => [...root.querySelectorAll('.phone-chat-about .chat-member-name strong')].map((name) => name.textContent);
  assert.deepEqual(names(), ['ann'], 'a guest that is gone is only found by its name');
  assert.match(root.querySelector('.chat-member').textContent, /online/);
  // The sheet stays, and follows.
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: snapshot.value.agents.map((agent) => (agent.agent_id === 'agt_a' ? { ...agent, state: { status: 'working' } } : agent)) }; });
  assert.match(root.querySelector('.chat-member').textContent, /working/);
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [...snapshot.value.agents, { agent_id: 'agt_g', title: 'guest', online: true, state: { status: 'idle' } }] }; });
  const guest = [...root.querySelectorAll('.chat-member')].find((row) => row.querySelector('strong').textContent === 'guest');
  assert.equal(guest.querySelector('.chat-member-does').textContent, 'guest · idle', 'the head counts the group, so a guest is marked');
  await tap([...root.querySelectorAll('.chat-member-row')].find((row) => row.querySelector('strong').textContent === 'ann'));
  await tap([...root.querySelectorAll('.phone-chat-card .phone-btn')].find((button) => button.textContent === 'Message'));
  assert.equal(state.open.value.channel, 'dm_1');
  await mounted.unmount();
});

test('Permissions… in the members closes the sheet, which would cover the dialog', async (t) => {
  const asked = [];
  const { harness, root, row, tap, settle, mounted, phonePage, snapshot, actions } = await setup(t);
  const { phoneSheet } = await harness.importDashboardModule('js/phone-sheet.js');
  actions.permissions = (agent) => asked.push([agent.conv_id, !!phoneSheet.peek()]);
  await tap(row('web'));
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: snapshot.value.agents.map((agent) => ({ ...agent, conv_id: 'conv-a' })) }; });
  await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'about').onClick());
  await settle();
  await tap(root.querySelector('.chat-member-row'));
  await tap([...root.querySelectorAll('.phone-chat-card .phone-btn')].find((button) => button.textContent === 'Permissions…'));
  assert.deepEqual(asked, [['conv-a', false]]);
  await mounted.unmount();
});

test('More… in the members leaves the sheet for the menu to replace, so that Back keeps working', async (t) => {
  const { harness, root, row, tap, settle, mounted, phonePage, snapshot } = await setup(t);
  const [{ setAgentMenuOpener }, { phoneSheet }] = await Promise.all(['phone-hold', 'phone-sheet'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  const opened = [];
  setAgentMenuOpener((agent) => opened.push([agent, !!phoneSheet.peek()]));
  await tap(row('web'));
  await harness.act(() => { snapshot.value = { ...snapshot.value }; });
  await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'about').onClick());
  await settle();
  await tap(root.querySelector('.chat-member-row'));
  await tap([...root.querySelectorAll('.phone-chat-card .phone-btn')].find((button) => button.textContent === 'More…'));
  assert.deepEqual(opened, [[{ agentId: 'agt_a', name: 'ann', group: 'web' }, true]]);
  assert.ok(phoneSheet.peek(), 'still there until the menu takes its place');
  setAgentMenuOpener(null);
  await mounted.unmount();
});

test('ⓘ works in a thread whose channel has not loaded', async (t) => {
  const { harness, root, state, settle, mounted, phonePage } = await setup(t, { lost: true });
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  assert.equal(state.channel.value, null);
  await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'about').onClick());
  await settle();
  assert.deepEqual([...root.querySelectorAll('.phone-chat-about h3')].map((title) => title.textContent), ['In this thread 1', 'In the channel 1']);
  await mounted.unmount();
});

test('behind ⓘ a main channel gets another description, and guests, but no archiving', async (t) => {
  const { harness, root, row, tap, settle, mounted, phonePage, api, calls } = await setup(t);
  api.editChannel = async (...what) => { calls.push(['channel', ...what]); };
  const about = async () => { await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'about').onClick()); await settle(); };
  const button = (text) => [...root.querySelectorAll('.phone-sheet button')].find((one) => one.textContent === text);
  await tap(row('web'));
  await about();
  assert.equal(button('Archive'), undefined);
  await tap(button('✎ Edit'));
  assert.equal(root.querySelector('[name="chat-channel-name"]'), null);
  const what = root.querySelector('[name="chat-channel-description"]');
  await harness.act(() => { what.value = 'All of it'; what.dispatchEvent(new what.ownerDocument.defaultView.Event('input', { bubbles: true })); });
  await tap(button('Save'));
  await settle();
  assert.equal(root.querySelector('.phone-chat-form'), null, 'the sheet closes');
  await about();
  await tap(button('＋ Add'));
  assert.match(root.querySelector('.phone-chat-form').textContent, /All of web are in this channel already/);
  assert.deepEqual(calls.filter(([kind]) => kind === 'channel'), [['channel', 'ch_1', { description: 'All of it' }]]);
  await mounted.unmount();
});

test('a tap on a name opens the agent\'s card and not the thread', async (t) => {
  const { root, row, tap, state, mounted } = await setup(t);
  await tap(row('web'));
  await tap(root.querySelector('.chat-post .chat-author'));
  const sheet = root.querySelector('.phone-chat-card');
  assert.match(sheet.textContent, /ann.*web.*Runs on/s);
  assert.equal(state.open.value.thread, '');
  await tap([...sheet.querySelectorAll('.phone-btn')].find((button) => button.textContent === 'Message'));
  assert.equal(state.open.value.channel, 'dm_1');
  await mounted.unmount();
});

test('admins behind ⓘ: the sheet follows the channel, and an agent\'s closes before the question about the last one', async (t) => {
  const { harness, root, row, rows, tap, state, settle, mounted, phonePage, actions } = await setup(t);
  const { phoneSheet } = await harness.importDashboardModule('js/phone-sheet.js');
  const asked = [];
  actions.setAdmin = (channel, { id }, on) => { asked.push([channel.id, id, on, !!phoneSheet.peek()]); };
  const at = rows.findIndex(({ id }) => id === 'ch_2');
  const admins = async (ids) => { rows[at] = { ...rows[at], admins: ids, version: rows[at].version + 1 }; await harness.act(() => state.refresh()); await settle(); };
  const about = async () => { await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'about').onClick()); await settle(); };
  const press = async (label) => { await about(); await tap(root.querySelector('.chat-member-row')); await tap([...root.querySelectorAll('.phone-chat-card .phone-btn')].find((button) => button.textContent.startsWith(label))); };
  await tap(getByRole(root, 'button', { name: 'What is in web' }));
  await tap(row('bugs'));
  await press('Make admin');
  await about();
  assert.equal(root.querySelector('.phone-chat-about .chat-admin'), null);
  await admins(['agt_a', 'agt_z']);
  assert.ok(root.querySelector('.phone-chat-about .chat-admin'), 'the open sheet has the sign');
  await press('Remove as admin');
  await admins(['agt_a']);
  await press('Remove as admin');
  assert.deepEqual(asked, [['ch_2', 'agt_a', true, false], ['ch_2', 'agt_a', false, false], ['ch_2', 'agt_a', false, false]]);
  await mounted.unmount();
});

test('a stuck agent has a bar over the field, and a page from the list', async (t) => {
  holdClock(t);
  const { harness, root, row, tap, settle, state, snapshot, actions, mounted } = await setup(t);
  const did = [];
  actions.terminal = (agent, group) => did.push([agent.agent_id, group]);
  const now = async (status) => {
    const ann = { agent_id: 'agt_a', title: 'ann', online: true, state: { status, status_detail: 'Bash' }, groups: ['web'] };
    await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [ann], groups: [{ name: 'web', members: [ann] }] }; });
    await harness.act(() => pass(1100));
    await settle();
  };
  assert.equal(row('Stuck in a terminal'), undefined);
  await now('awaiting_permission');
  assert.match(row('ann').getAttribute('aria-label'), /stuck in its terminal: asks for a permission: Bash/);
  assert.match(row('web').getAttribute('aria-label'), /1 agent is stuck in a terminal/);
  await tap(row('web'));
  const bar = root.querySelector('.chat-stuck-bar');
  assert.match(bar.textContent, /ann asks for a permission: Bash/);
  assert.equal(root.querySelector('.chat-below .chat-stuck-open'), null, 'said once');
  await tap(getByRole(bar, 'button', { name: 'Open terminal' }));
  await tap(root.querySelector('.chat-scroll .chat-stuck'));
  assert.deepEqual(did, [['agt_a', 'web'], ['agt_a', 'web']]);
  assert.equal(state.open.value.thread, '', 'the tap opens no thread');
  await harness.act(() => state.show({ page: 'list' }));
  await settle();
  await tap(row('Stuck in a terminal'));
  assert.equal(state.page.value, 'stuck');
  await tap(getByRole(root, 'button', { name: 'Open the terminal of ann' }));
  assert.equal(did.length, 3);
  await now('working');
  assert.match(root.textContent, /No agent is stuck in its terminal/);
  await mounted.unmount();
});
