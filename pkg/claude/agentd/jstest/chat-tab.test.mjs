import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const post = (seq, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`, created_at: at(seq * 10), ...extra });
const main = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', version: 3 };
const topic = { id: 'ch_2', kind: 'topic', group: 'web', name: 'bugs', version: 1, created_by: 'agt_a', description: 'What is broken' };
const waits = { thread: 'po_2', replies: 1, version: 3, waits_for: { id: 'operator', name: 'operator' } };

const noActions = { takesFiles: false };

async function setup(t, { actions = noActions, channel = {}, search = null, first = {}, replies = [post(4, { body: 'a reply', thread: 'po_2' })] } = {}) {
  const harness = await createPreactHarness(t);
  const [{ ChatTab, ChatBadge }, { createChatState }, { markdownToTree, loadMarkdownParser }] = await Promise.all([
    harness.importDashboardModule('js/chat-tab-island.js'),
    harness.importDashboardModule('js/chat-tab-state.js'),
    harness.importDashboardModule('js/markdown-model.js'),
  ]);
  assert.ok(markdownToTree);
  // The group is unfolded, here as in the Groups tab.
  (await harness.importDashboardModule('js/prefs.js')).dashPrefs.setItem('tclaude.dash.group.web', '1');
  await loadMarkdownParser();
  const said = [];
  const posts = [post(1), post(2, { state: waits, mentions: [{ id: 'agt_b', name: 'bob' }], body: 'ask @bob, not `@bob`', ...first }), post(3, { deleted_at: at(40), body: '' })];
  const listed = { rows: [topic, { ...main, ...channel }] };
  const unwritten = (id) => ({ id, address: id, kind: 'direct', private: true, name: '', version: 0, last_seq: 0 });
  const state = createChatState({
    api: {
      channels: async () => listed.rows,
      history: async (id) => ({ channel: id.startsWith('dm:') ? listed.rows.find((row) => row.address === id) || unwritten(id) : { ...(id === 'ch_1' ? main : topic), ...channel }, posts: id === 'ch_1' ? posts : [], more: false }),
      waiting: async () => ({ more: false, rows: [
        { ...waits, updated_at: at(20), channel: main, first: posts[1] },
        { ...waits, thread: 'po_9', waits_for: { id: 'agt_b', name: 'bob' }, updated_at: at(30), channel: { id: 'dm_1', kind: 'direct', address: 'dm:agt_b', name: 'bob' }, first: post(9), question: post(12, { body: 'And now?' }) },
        { ...waits, thread: 'po_8', waits_for: { id: 'agt_b', name: 'bob' }, updated_at: at(30), channel: { id: 'dm_2', kind: 'direct', address: 'dm_2', along: 'direct', name: 'ann, bob' }, first: post(8) },
      ] }),
      ...(search ? { search } : {}),
      thread: async () => ({ channel: main, first: posts[1], posts: replies, more: false }),
    },
    live: { isOpen: () => true, start() {}, stop() {} },
    timers: { setTimeout: () => 1, clearTimeout() {} },
    announce: (location, correction) => said.push([location, correction]),
  });
  const snapshot = harness.signals.signal({ chat: { waiting: 1 }, groups: [{ name: 'web', members: [{ agent_id: 'agt_a', title: 'ann', online: true }, { agent_id: 'agt_b', title: 'bob' }] }], agents: [{ agent_id: 'agt_a', title: 'ann', online: true }, { agent_id: 'agt_b', title: 'bob' }] });
  const mounted = await harness.mount(harness.html`<${ChatTab} state=${state} snapshot=${snapshot} actions=${typeof actions === 'function' ? await actions(harness, state) : actions} />`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 60; i += 1) await Promise.resolve(); });
  await harness.act(() => state.setShown(true));
  await settle();
  return { harness, listed, state, said, snapshot, ChatBadge, settle, root: mounted.container, mounted };
}

test('each channel post starts a topic, but nearby replies from one author share a header', async (t) => {
  const replies = [4, 5].map((id) => post(id, { thread: 'po_2', created_at: at(23) }));
  const { harness, root, settle, state } = await setup(t, { first: { state: null, created_at: at(11) }, replies });
  const second = root.querySelector('.chat-channel-pane [data-post="po_2"]');
  assert.ok(second.querySelector('.chat-avatar'));
  assert.equal(second.querySelector('.chat-post-head .chat-author').textContent, 'ann');

  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  assert.ok(root.querySelector('.chat-thread-pane [data-post="po_4"] .chat-post-head'));
  assert.ok(root.querySelector('.chat-thread-pane .chat-post-follows[data-post="po_5"]'));
});

test('direct messages still group nearby posts by one author', async (t) => {
  const { root, state, harness, settle } = await setup(t, { channel: { kind: 'direct', address: 'dm:agt_a' }, first: { state: null, created_at: at(11) } });
  await harness.act(() => state.show({ channel: 'ch_1' }));
  await settle();
  assert.ok(root.querySelector('.chat-channel-pane .chat-post-follows[data-post="po_2"]'));
});

test('the list, the channel and a thread beside it', async (t) => {
  const { harness, said, settle, root, mounted } = await setup(t);
  const links = [...root.querySelectorAll('.chat-group .chat-channel')];
  assert.deepEqual(links.map((a) => [a.textContent.replace(/\s/g, ''), a.getAttribute('href'), a.getAttribute('aria-current')]),
    [['#web', '/chat/ch_1', 'page'], ['#bugs', '/chat/ch_2', null]]);
  assert.match(root.querySelector('.chat-facts').textContent, /^open · 2 members, 1 online$/);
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
  assert.ok(getByRole(thread, 'button', { name: 'Thread: show in the channel' }));
  await harness.act(() => getByRole(thread, 'button', { name: 'Close this pane' }).click());
  assert.equal(root.querySelector('.chat-thread-pane'), null);

  await harness.act(() => links[1].click());
  await settle();
  assert.match(root.querySelector('.chat-channel-pane').textContent, /under web · open · 2 members, 1 online · made by ann.*What is broken.*Nothing here yet\. Write to all here, or name an agent with @ to wake it\./s);
  await mounted.unmount();
});

test('the number of open threads leads to those of this channel', async (t) => {
  const { harness, said, settle, root, mounted } = await setup(t, { channel: { open_threads: 2 } });
  const count = root.querySelector('.chat-open-threads');
  assert.equal(count.textContent, '2 open threads');
  await harness.act(() => count.click());
  await settle();
  const [{ selection, item }] = said.at(-1);
  const { readThreads } = await harness.importDashboardModule('js/chat-tab-threads.js');
  assert.equal(selection, 'threads');
  assert.deepEqual(readThreads(item), { done: false, confirm: false, later: false, noGood: false, in: 'ch_1' });
  const list = root.querySelector('.chat-threads');
  assert.equal(getByRole(list, 'button', { name: 'Open' }).getAttribute('aria-pressed'), 'true');
  await mounted.unmount();
});

test('a click that the browser should open elsewhere is left to it', async (t) => {
  const { harness, state, root, mounted } = await setup(t);
  const event = new harness.window.Event('click', { bubbles: true, cancelable: true });
  event.ctrlKey = true;
  await harness.act(() => root.querySelectorAll('.chat-group .chat-channel')[1].dispatchEvent(event));
  assert.equal(event.defaultPrevented, false);
  assert.equal(state.open.value.channel, 'ch_1');
  await mounted.unmount();
});

test('the badge counts what is for the operator, as the phone does', async (t) => {
  const { harness, snapshot, ChatBadge, mounted } = await setup(t);
  const badge = await harness.mount(harness.html`<${ChatBadge} snapshot=${snapshot} />`);
  assert.equal(badge.container.textContent, '1');
  assert.equal(badge.container.querySelector('.tab-badge').getAttribute('aria-label'), '1 for you: new posts for you, and threads that wait for you');
  await harness.act(() => { snapshot.value = { chat: { waiting: 1, unread: { posts: 3, named: 1 }, for_you: 2 } }; });
  assert.equal(badge.container.textContent, '2', 'a question that was seen, and a new direct message');
  await harness.act(() => { snapshot.value = { chat: { waiting: 0 } }; });
  assert.equal(badge.container.textContent, '');
  await badge.unmount();
  await mounted.unmount();
});

const type = async (harness, box, text) => {
  await harness.act(() => {
    box.value = text;
    // The test DOM has no selection.
    box.setSelectionRange = (from, to) => { box.selectionStart = from; box.selectionEnd = to; };
    box.setSelectionRange(text.length, text.length);
    box.dispatchEvent(new harness.window.Event('input', { bubbles: true }));
  });
};
const press = (harness, box, key, extra = {}) => harness.act(() => {
  const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true });
  Object.assign(event, { key, ...extra });
  box.dispatchEvent(event);
});

test('Enter sends, Shift+Enter does not, and @ offers names', async (t) => {
  const sent = [];
  const { harness, root, settle, mounted } = await setup(t, { actions: { takesFiles: false, send: async (draft) => { sent.push(draft); } } });
  const box = root.querySelector('.chat-channel-pane .chat-composer textarea');
  const hint = () => root.querySelector('.chat-channel-pane .chat-refused').textContent;
  await harness.act(() => getByRole(root.querySelector('.chat-channel-pane'), 'button', { name: 'Send' }).click());
  assert.equal(hint(), 'Write something first');
  await type(harness, box, '@bob, ');
  assert.equal(hint(), '', 'gone when one writes');
  await press(harness, box, 'Enter');
  assert.equal(hint(), 'Add a message to @bob');
  assert.equal(box.value, '@bob, ', 'what is written stays');
  assert.equal(root.ownerDocument.activeElement, box);
  assert.deepEqual(sent, []);
  await type(harness, box, 'hello @bo');
  assert.deepEqual([...root.querySelectorAll('.chat-names li')].map((li) => li.textContent.trim()), ['boboffline']);
  await press(harness, box, 'Enter');
  assert.equal(box.value, 'hello @bob ', 'Enter takes the name and sends nothing');
  assert.equal(sent.length, 0);
  await press(harness, box, 'Enter', { shiftKey: true });
  assert.equal(sent.length, 0);
  await press(harness, box, 'Enter');
  await settle();
  assert.deepEqual(sent.map(({ channel, thread, body }) => [channel, thread, body]), [['ch_1', '', 'hello @bob']]);
  assert.equal(box.value, '');
  await mounted.unmount();
});

test('a post that was refused stays in the field, and a draft waits in its channel', async (t) => {
  const { harness, root, settle, mounted } = await setup(t, { actions: { takesFiles: false, send: async () => { throw new Error('no such name'); } } });
  const box = () => root.querySelector('.chat-channel-pane .chat-composer textarea');
  await type(harness, box(), 'keep me');
  await press(harness, box(), 'Enter');
  await settle();
  assert.equal(box().value, 'keep me');
  assert.match(root.querySelector('.chat-composer [role="alert"]').textContent, /no such name/);
  await harness.act(() => root.querySelectorAll('.chat-group .chat-channel')[1].click());
  await settle();
  assert.equal(box().value, '');
  await harness.act(() => root.querySelectorAll('.chat-group .chat-channel')[0].click());
  await settle();
  assert.equal(box().value, 'keep me');
  await mounted.unmount();
});

test('files are pasted into the field and sent with or without text', async (t) => {
  const sent = [];
  const { harness, root, settle, mounted } = await setup(t, { actions: { takesFiles: true, send: async (draft) => { sent.push(draft); } } });
  const composer = root.querySelector('.chat-channel-pane .chat-composer');
  const paste = new harness.window.Event('onpaste' in composer ? 'paste' : 'Paste', { bubbles: true, cancelable: true });
  paste.clipboardData = { files: [new File(['x'], 'log.txt', { type: 'text/plain' })], items: [] };
  await harness.act(() => composer.querySelector('textarea').dispatchEvent(paste));
  assert.equal(composer.querySelector('.att-name').textContent, 'log.txt');
  await harness.act(() => getByRole(composer, 'button', { name: 'Send' }).click());
  await settle();
  assert.deepEqual([sent[0].body, sent[0].files.map((file) => file.name)], ['', ['log.txt']]);
  assert.equal(composer.querySelector('.att-name'), null);
  await mounted.unmount();
});

test('an archived channel has no field', async (t) => {
  const { root, mounted } = await setup(t, { channel: { read_only: true } });
  assert.equal(root.querySelector('.chat-composer'), null);
  assert.match(root.querySelector('.chat-read-only').textContent, /archived/);
  await mounted.unmount();
});

test('the field is still busy when its channel is opened again, and empties when the post is in', async (t) => {
  let release;
  const { harness, root, settle, mounted } = await setup(t, { actions: { takesFiles: false, send: () => new Promise((resolve) => { release = resolve; }) } });
  const box = () => root.querySelector('.chat-channel-pane .chat-composer textarea');
  await type(harness, box(), 'on its way');
  await press(harness, box(), 'Enter');
  for (const row of [1, 0]) {
    await harness.act(() => root.querySelectorAll('.chat-group .chat-channel')[row].click());
    await settle();
  }
  assert.equal(getByRole(root.querySelector('.chat-channel-pane'), 'button', { name: 'Sending…' }).disabled, true);
  await harness.act(() => release());
  await settle();
  assert.equal(box().value, '');
  await mounted.unmount();
});

test('no name is taken while a post is on its way, and a failure is told after leaving', async (t) => {
  let fail;
  const told = [];
  const { harness, root, settle, mounted } = await setup(t, { actions: { takesFiles: false, notify: (text) => told.push(text), send: () => new Promise((_, reject) => { fail = reject; }) } });
  const box = root.querySelector('.chat-channel-pane .chat-composer textarea');
  await type(harness, box, 'ask @bo');
  assert.equal(root.querySelectorAll('.chat-names li').length, 1);
  await harness.act(() => getByRole(root.querySelector('.chat-channel-pane'), 'button', { name: 'Send' }).click());
  assert.equal(root.querySelectorAll('.chat-names li').length, 0);
  await harness.act(() => box.dispatchEvent(new harness.window.Event('click', { bubbles: true })));
  assert.equal(root.querySelectorAll('.chat-names li').length, 0);
  await harness.act(() => root.querySelectorAll('.chat-group .chat-channel')[1].click());
  await harness.act(() => fail(new Error('down')));
  await settle();
  assert.match(told[0], /# web\) was not confirmed/);
  await mounted.unmount();
});

test('what waits for the operator is listed first, and opens its thread', async (t) => {
  const { harness, said, settle, root, mounted } = await setup(t);
  const entry = root.querySelector('.chat-channel-waiting');
  assert.match(entry.textContent, /Waiting for you\s*1/);
  assert.ok(entry.classList.contains('chat-channel-new'));
  await harness.act(() => entry.click());
  await settle();
  assert.deepEqual(said.at(-1), [{ tab: 'chat', selection: 'waiting' }, false]);
  assert.equal(entry.getAttribute('aria-current'), 'page');
  const rows = [...root.querySelectorAll('.chat-waiting-row')];
  assert.equal(rows.length, 2, 'what agents ask each other directly is left out');
  const [yours, others] = rows;
  assert.match(yours.textContent, /ask @bob.*# web · ann/s);
  assert.match(others.textContent, /And now\?.*Direct message · ann.*bob/s);
  await harness.act(() => yours.querySelector('button').click());
  await settle();
  assert.deepEqual(said.at(-1), [{ tab: 'chat', selection: 'ch_1', item: 'po_2' }, false]);
  assert.match(root.querySelector('.chat-thread-pane').textContent, /a reply/);
  await mounted.unmount();
});

test('Waiting for you looks like every other row while nothing waits, also when it is open', async (t) => {
  const { harness, snapshot, settle, root, mounted } = await setup(t);
  const entry = root.querySelector('.chat-channel-waiting');
  await harness.act(() => { snapshot.value = { ...snapshot.value, chat: { waiting: 0 } }; });
  assert.ok(!entry.classList.contains('chat-channel-new'));
  assert.equal(entry.querySelector('.ui-badge'), null);
  await harness.act(() => entry.click());
  await settle();
  assert.equal(entry.getAttribute('aria-current'), 'page');
  assert.ok(!entry.classList.contains('chat-channel-new'));
  await mounted.unmount();
});

test('a click on a post opens its thread while the switch is on, and only a plain one', async (t) => {
  const { harness, state, snapshot, settle, root, mounted } = await setup(t, { actions: { ...noActions, edit: async () => {} }, first: { author: 'operator' } });
  let marked = '';
  globalThis.getSelection = () => ({ toString: () => marked, rangeCount: 0 });
  t.after(() => { delete globalThis.getSelection; });
  const pane = () => root.querySelector('.chat-channel-pane');
  const row = (id) => pane().querySelector(`.chat-post[data-post="${id}"]`);
  const at = { clientX: 5, clientY: 5, button: 0, detail: 1 };
  const down = (extra = {}) => harness.act(() => harness.window.dispatchEvent(Object.assign(new harness.window.Event('pointerdown'), at, extra)));
  const up = (element, extra = {}) => harness.act(() => element.dispatchEvent(Object.assign(new harness.window.Event('click', { bubbles: true, cancelable: true }), at, extra)));
  const wait = () => settle();
  const opened = async () => { const { thread } = state.open.peek(); if (thread) { await harness.act(() => state.show({ channel: 'ch_1' })); await settle(); } return thread; };
  const click = async (element, extra) => { await down(); await up(element, extra); await wait(); return opened(); };
  const text = (id) => row(id).querySelector('.chat-text');

  assert.equal(await click(text('po_1')), '', 'off by default');
  await harness.act(() => { snapshot.value = { ...snapshot.value, chat: { waiting: 1, click_opens_thread: true } }; });
  assert.equal(root.querySelector('.chat-tab').dataset.clickOpens, 'on');
  assert.equal(await click(text('po_1')), 'po_1', 'one without a thread');
  assert.equal(await click(row('po_2')), 'po_2', 'and one with answers');
  assert.deepEqual([...pane().querySelectorAll('.chat-post-opens')].map((one) => one.dataset.post), ['po_1', 'po_2']);
  assert.equal(await click(row('po_3')), '', 'a deleted post without a thread');

  for (const extra of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }, { clientX: 40 }]) assert.equal(await click(text('po_1'), extra), '', JSON.stringify(extra));
  assert.equal(await click(row('po_2').querySelector('.chat-mention')), '', 'a name has its card');
  await harness.act(() => root.querySelector('.chat-card')?.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true }), { key: 'Escape' })));
  assert.equal(await click(row('po_1').querySelector('.chat-post-tools')), '', 'beside the buttons');
  for (const [tag, name] of [['a', ''], ['span', 'chat-file'], ['span', 'file-link'], ['div', 'chat-choices'], ['details', ''], ['video', '']]) {
    const own = harness.document.createElement(tag);
    own.className = name;
    text('po_1').append(own);
    assert.equal(await click(own), '', `${tag} ${name}`);
    own.remove();
  }
  // It opens at once. The second click of a double-click does nothing, whatever is under it now.
  await down(); await up(text('po_1'));
  assert.equal(state.open.peek().thread, 'po_1', 'without a wait');
  // To the window itself: this DOM has no capturing.
  const send = async (type, detail) => {
    const event = Object.assign(new harness.window.Event(type, { cancelable: true }), at, { detail });
    await harness.act(() => harness.window.dispatchEvent(event));
    return event.defaultPrevented;
  };
  for (const type of ['mousedown', 'mouseup', 'click', 'dblclick']) assert.equal(await send(type, 2), true, type);
  // In the post whose thread is open it marks a word.
  assert.equal(await send('mousedown', 1), false);
  await up(text('po_1'));
  assert.equal(await send('mousedown', 2), false);
  assert.equal(await opened(), 'po_1');
  // A drag that marked something.
  await down(); marked = 'post'; await up(text('po_1')); await wait();
  assert.equal(await opened(), '');
  // The press that takes the mark away opens nothing, and neither does one while a post is changed.
  await down(); marked = ''; await up(text('po_1')); await wait();
  assert.equal(await opened(), '');
  await harness.act(() => [...row('po_2').querySelectorAll('button')].find((one) => one.getAttribute('aria-label') === 'Edit').click());
  assert.equal(await click(text('po_1')), '');
  await harness.act(() => [...row('po_2').querySelectorAll('button')].find((one) => one.textContent === 'Cancel').click());
  // Nor one while words are written in a line of their own, or one that closes a popover of the page.
  for (const [markup, opens] of [['<form class="chat-words-line"><input value="It is in"></form>', ''], ['<form class="chat-words-line"><input value=""></form>', 'po_1'], ['<div class="ui-popover" role="group"></div>', ''], ['<div class="ui-popover ci-panel" role="dialog"></div>', 'po_1']]) {
    const other = harness.document.createElement('div');
    other.innerHTML = markup;
    harness.document.body.append(other);
    assert.equal(await click(text('po_1')), opens, markup);
    other.remove();
  }
  // The thread that is open stays open, and in it a click does nothing.
  await click(text('po_1'));
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  for (const element of [row('po_2'), root.querySelector('.chat-thread-pane .chat-post')]) {
    await down(); await up(element); await wait();
    assert.equal(state.open.peek().thread, 'po_2');
  }
  await mounted.unmount();
});

test('the list marks what is new, and counts only what names the operator', async (t) => {
  const { harness, state, root, mounted } = await setup(t);
  const [first, second] = [...root.querySelectorAll('.chat-group .chat-channel')];
  const set = (one, two) => harness.act(() => { state.list.value = { ...state.list.value, channels: [{ ...main, unread: one }, { ...topic, unread: two }] }; });
  await set({ posts: 2, named: 0 }, { posts: 3, named: 0 });
  assert.ok(first.classList.contains('chat-channel-new'), 'also in the one that is open');
  assert.ok(second.classList.contains('chat-channel-new'));
  assert.equal(second.getAttribute('aria-label'), 'bugs, new posts');
  assert.equal(second.querySelector('.ui-badge'), null);
  await set(undefined, { posts: 0, named: 1 });
  assert.ok(!first.classList.contains('chat-channel-new'), 'open, and nothing is new');
  assert.equal(first.getAttribute('aria-current'), 'page');
  assert.ok(second.classList.contains('chat-channel-new'), 'a number from a thread alone');
  assert.equal(second.getAttribute('aria-label'), 'bugs, 1 new for you');
  assert.equal(second.querySelector('.ui-badge').textContent, '1');
  await mounted.unmount();
});

test('the replies stand beside the time, and an open thread says no more than that', async (t) => {
  const task = { id: 'tk_00000001', title: 'Address step', group: 'web', stage_name: 'Doing', status: '' };
  const pr = { url: 'https://github.com/example/shop/pull/41', number: 41, state: 'open', title: 'It', by: { id: 'agt_b', name: 'bob' } };
  for (const tasks of [undefined, [task], [task, { ...task, id: 'tk_00000002' }, { ...task, id: 'tk_00000003' }]]) {
    const { harness, root, mounted } = await setup(t, { first: { state: { thread: 'po_2', replies: 3, version: 3, prs: [pr], tasks } } });
    const row = root.querySelector('.chat-post[data-post="po_2"]');
    const bubble = row.querySelector('.chat-post-head .chat-thread-chip');
    assert.equal(bubble.textContent.trim(), '3 replies');
    assert.equal(bubble.querySelector('.chat-unseen').textContent.trim(), 'replies', 'the word is for a screen reader');
    assert.equal(bubble.querySelector('.ui-tag'), null, 'no "open"');
    assert.equal(row.querySelectorAll('.chat-thread-chip').length, 1);
    assert.deepEqual([...row.querySelectorAll('.chat-prs')].map((prs) => prs.parentNode.className), [tasks ? 'chat-tasks' : 'chat-post-main'], 'beside the task, else on a line of their own');
    if (tasks?.length > 2) {
      await harness.act(() => row.querySelector('.chat-tasks-count').click());
      assert.deepEqual([...row.querySelector('.chat-tasks-list').children].map((part) => part.localName), ['button', 'ul'], 'the list opens below its count, not beside it');
    }
    await mounted.unmount();
  }
});

test('a thread with new answers for the operator has a number, until all is marked read', async (t) => {
  const asked = [];
  const { harness, state, root, mounted } = await setup(t, { actions: { ...noActions, readAll: (channel) => asked.push(channel.id) } });
  const set = (unread) => harness.act(() => { state.list.value = { ...state.list.value, channels: [{ ...main, unread }, topic] }; });
  const all = () => [...root.querySelectorAll('.chat-head button')].find((button) => button.textContent === 'Mark all read');
  await set({ posts: 0, named: 1 });
  assert.equal(all(), undefined, 'what is in the channel itself is read by opening it');
  await set({ posts: 0, named: 2, threads: { po_2: { named: 2, read_seq: 0 } } });
  const badges = root.querySelectorAll('.chat-thread-chip .ui-badge');
  assert.equal(badges.length, 1);
  assert.equal(badges[0].closest('[data-post]').dataset.post, 'po_2');
  assert.equal(badges[0].getAttribute('aria-label'), '2 new for you');
  const way = () => root.querySelector('.chat-thread-news');
  assert.equal(way().textContent, '2 new for you in a thread');
  await set({ posts: 0, named: 3, threads: { po_1: { named: 1, read_seq: 0, last_seq: 9 }, po_2: { named: 2, read_seq: 0, last_seq: 4 } } });
  assert.equal(way().textContent, '3 new for you in 2 threads');
  await harness.act(() => way().click());
  assert.equal(state.open.value.thread, 'po_2', 'the one that has waited longest');
  assert.equal(way().textContent, '1 new for you in a thread', 'the open one is no longer said');
  await harness.act(() => all().click());
  assert.deepEqual(asked, ['ch_1']);
  await set(undefined);
  assert.equal(root.querySelector('.chat-thread-chip .ui-badge'), null);
  assert.equal(all(), undefined);
  await mounted.unmount();
});

test('direct messages are a list of their own, and the first post gives one its address', async (t) => {
  const { harness, state, said, settle, root, mounted } = await setup(t);
  const direct = { id: 'ch_9', kind: 'direct', address: 'dm:agt_a', private: true, name: 'ann', version: 1, unread: { posts: 1, named: 1 } };
  const between = { id: 'ch_8', kind: 'direct', address: 'ch_8', private: true, name: 'ann, bob', version: 1 };
  await harness.act(() => { state.list.value = { ...state.list.value, channels: [main, direct, between] }; });
  const rows = [...root.querySelectorAll('.chat-direct .chat-channel')];
  assert.deepEqual(rows.map((row) => row.getAttribute('aria-label')), ['ann, online, new posts, 1 new for you'], 'not what two agents write each other');
  assert.equal(rows[0].querySelector('.chat-dot').title, 'online');
  await harness.act(() => state.show({ channel: 'dm:agt_a' }));
  await settle();
  assert.equal(state.open.value.channel, 'ch_9', 'one that exists opens under its own id');
  await harness.act(() => state.show({ channel: 'dm:agt_b' }));
  await settle();
  assert.deepEqual(said.at(-1)[0], { tab: 'chat', selection: 'dm:agt_b' });
  await mounted.unmount();
});

test('a new channel is asked for by group and name, and stays when it is refused', async (t) => {
  const asked = [];
  const { harness, root, settle, mounted } = await setup(t, { actions: { ...noActions, createChannel: async (what) => { asked.push(what); if (asked.length === 1) throw new Error('that name is taken'); } } });
  await harness.act(() => getByRole(root, 'button', { name: 'New channel' }).click());
  const dialog = harness.document.querySelector('#chat-new-channel');
  assert.match(dialog.textContent, /New channel in web/);
  assert.equal(root.querySelector('.chat-free-none').textContent, 'For a topic of more than one group.');
  const name = dialog.querySelector('[name="chat-channel-name"]');
  await harness.act(() => { name.value = ' plans '; name.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  const tick = (box) => harness.act(() => { box.checked = true; box.dispatchEvent(new harness.window.Event('change', { bubbles: true })); });
  await tick(dialog.querySelector('[name="chat-channel-private"]'));
  await harness.act(() => getByRole(dialog, 'button', { name: 'Create' }).click());
  await settle();
  assert.match(dialog.textContent, /that name is taken/);
  await harness.act(() => getByRole(dialog, 'button', { name: 'Create' }).click());
  await settle();
  assert.deepEqual(asked[1], { group: 'web', name: 'plans', description: '', private: true, members: [], groups: [] });
  assert.equal(harness.document.querySelector('#chat-new-channel'), null);
  await mounted.unmount();
});

test('a direct message keeps its field, text and focus when it gets its id', async (t) => {
  const { harness, listed, state, said, settle, root, mounted } = await setup(t);
  await harness.act(() => state.show({ channel: 'dm:agt_b' }));
  await settle();
  const field = () => root.querySelector('.chat-channel-pane textarea');
  const before = field();
  assert.equal(harness.document.activeElement, before, 'ready to be written in');
  await harness.act(() => { before.value = 'half a thou'; before.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  // The other one wrote first.
  const direct = { id: 'ch_9', kind: 'direct', address: 'dm:agt_b', private: true, name: 'bob', version: 1 };
  listed.rows = [main, direct];
  await harness.act(() => state.refresh());
  await settle();
  assert.deepEqual(said.at(-1), [{ tab: 'chat', selection: 'ch_9' }, true]);
  assert.equal(field(), before);
  assert.equal(field().value, 'half a thou');
  await mounted.unmount();
});

test('a new channel that was begun can be put away', async (t) => {
  const { harness, root, settle, mounted } = await setup(t);
  await harness.act(() => getByRole(root, 'button', { name: 'New channel' }).click());
  const dialog = () => harness.document.querySelector('#chat-new-channel');
  const name = dialog().querySelector('[name="chat-channel-name"]');
  await harness.act(() => { name.value = 'x'; name.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  await harness.act(() => getByRole(dialog(), 'button', { name: 'Cancel' }).click());
  await settle();
  const { shellState } = await harness.importDashboardModule('js/shell-state.js');
  assert.equal(shellState.confirmation.value?.okLabel, 'Discard');
  await harness.act(() => shellState.resolveConfirmation(true));
  await settle();
  assert.equal(dialog(), null);
  await mounted.unmount();
});

test('reading along shows what the operator is not in by itself, to read only', async (t) => {
  const joined = [];
  const { harness, listed, state, settle, root, mounted } = await setup(t, { actions: { ...noActions, join: (channel) => joined.push(channel.id) } });
  const pairs = Array.from({ length: 10 }, (_, i) => ({ id: `ch_d${i}`, address: `ch_d${i}`, kind: 'direct', private: true, along: 'direct', name: `a${i}, b`, version: 1, unread: { posts: 3, named: 1 } }));
  const keys = { id: 'ch_k', address: 'ch:web/keys', kind: 'topic', group: 'web', private: true, along: 'private', name: 'keys', version: 1 };
  const old = { ...topic, id: 'ch_o', name: 'old', along: 'left' };
  listed.rows = [main, topic, ...pairs, keys, { ...keys, id: 'ch_k2', group: 'app' }, old];
  await harness.act(() => state.refresh());
  await settle();
  assert.equal(root.querySelector('.chat-along'), null);
  assert.doesNotMatch(root.querySelector('.chat-list').textContent, /keys|a0/);
  await harness.act(() => state.setAlong(true));
  await settle();
  const block = () => root.querySelector('.chat-along');
  assert.equal(block().querySelectorAll('.chat-channel').length, 13, 'ten pairs, and three channels');
  assert.deepEqual([...root.querySelectorAll('.chat-group .chat-channel-name')].map((name) => name.textContent), ['web', 'bugs']);
  await harness.act(() => getByRole(block(), 'button', { name: 'Join web/keys' }).click());
  assert.deepEqual(joined, ['ch_k']);
  await harness.act(() => state.show({ channel: 'ch_d0' }));
  await settle();
  assert.match(root.querySelector('.chat-reads-along').textContent, /Only a0 and b can write here/);
  assert.equal(root.querySelector('textarea'), null);
  await harness.act(() => state.setAlong(false));
  await settle();
  assert.equal(block(), null);
  assert.equal(state.open.value.channel, '', 'and what was open is closed');
  await mounted.unmount();
});

test('a message between agents shows its subject and who else got it', async () => {
  const { postNotes } = await import('../dashboard/js/chat-tab-model.js');
  assert.equal(postNotes({ also_to: [{ id: 'a', name: 'ann' }, { id: 'b', name: 'bob' }], cut: true }), 'also to ann, bob · cut here: the mailbox has the whole message');
  assert.equal(postNotes({}), '');
});

test('a channel that was left in another window is no longer written in', async (t) => {
  const channel = {};
  const { harness, listed, state, settle, root, mounted } = await setup(t, { channel });
  assert.ok(root.querySelector('.chat-channel-pane textarea'));
  channel.along = 'left';
  listed.rows = [topic];
  await harness.act(() => state.refresh());
  await settle();
  assert.equal(root.querySelector('.chat-channel-pane textarea'), null);
  assert.match(root.querySelector('.chat-reads-along').textContent, /You left this channel/);
  assert.equal(root.querySelector('.chat-group-name').textContent, 'web', 'its other channels still say of which group they are');
  await mounted.unmount();
});

test('two agents of the same name are told apart in the list', async () => {
  const { directChannels } = await import('../dashboard/js/chat-tab-model.js');
  const with_ = (id, name) => ({ id: `ch_${id}`, kind: 'direct', address: `dm:agt_${id}`, name });
  assert.deepEqual(directChannels([with_('22222222ff', 'ann'), with_('3', 'bob'), with_('11111111ff', 'Ann')]).map(({ name }) => name), ['Ann · agt_11111111', 'ann · agt_22222222', 'bob']);
});

test('who is offline is said at the field, and starting them is offered under the post', async (t) => {
  holdClock(t);
  const asked = [];
  const started = [];
  let refuse = '';
  const bob = { id: 'agt_b', name: 'bob', online: false, can_start: true, why: 'named' };
  const actions = { ...noActions, notify() {},
    wakes: async (what) => { asked.push(what); return { wakes: what.body.includes('@bob') ? [bob] : [{ id: 'agt_a', name: 'ann', online: true }] }; },
    send: async () => ({ id: 'po_1', wakes: [bob, { id: 'agt_c', name: 'gone', online: false, can_start: false }] }),
    start: async (agent) => { started.push(agent.id); if (refuse) throw new Error(refuse); return true; } };
  const { harness, root, settle, snapshot, mounted } = await setup(t, { actions });
  const line = () => root.querySelector('.chat-channel-pane .chat-offline')?.textContent || '';
  assert.equal(line(), '', 'the owner is online');
  const type = async (text) => {
    const field = root.querySelector('.chat-channel-pane textarea');
    await harness.act(() => { field.value = text; field.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
    await harness.act(() => pass(450));
    await settle();
  };
  await type('look here @bob');
  assert.match(line(), /bob is offline and gets this when it starts/);
  await type('nothing with a name');
  assert.equal(line(), '');
  const before = asked.length;
  await type('nothing with a name in it');
  assert.equal(asked.length, before, 'a text without a name is not asked about again');
  await type('look here please @bob');
  await harness.act(() => getByRole(root, 'button', { name: 'Send' }).click());
  await settle();
  const offer = () => root.querySelector('[data-post="po_1"] .chat-offer');
  assert.match(offer().textContent, /bob is offline. Do you want to start it\?/);
  refuse = 'no directory';
  await harness.act(() => getByRole(offer(), 'button', { name: 'Start bob' }).click());
  await settle();
  assert.match(offer().textContent, /Not started. bob: no directory/);
  refuse = '';
  await harness.act(() => getByRole(offer(), 'button', { name: 'Start bob' }).click());
  await settle();
  assert.match(offer().textContent, /Starting bob…/);
  assert.deepEqual(started, ['agt_b', 'agt_b']);
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [...snapshot.value.agents, { agent_id: 'agt_b', title: 'bob', online: true }] }; });
  await settle();
  assert.equal(offer(), null, 'it is online');
  await mounted.unmount();
});

test('the line under a post for one that cannot answer opens its terminal from the page', async (t) => {
  const opened = [];
  const actions = { ...noActions, notify() {}, wakes: async () => ({ wakes: [] }), terminal: (agent, group) => opened.push([agent.agent_id, group]),
    send: async () => ({ id: 'po_1', wakes: [{ id: 'agt_b', name: 'bob', online: true, mute: 'answer' }] }) };
  const { harness, root, settle, snapshot, mounted } = await setup(t, { actions });
  const field = root.querySelector('.chat-channel-pane textarea');
  await harness.act(() => { field.value = 'look here'; field.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  await harness.act(() => { root.querySelector('.chat-channel-pane .chat-composer .ui-btn-primary, .chat-channel-pane .chat-composer button[type="submit"]').click(); });
  await settle();
  assert.match(root.querySelector('.chat-cannot').textContent, /^bob can read this but can't answer here/);
  assert.equal(root.querySelector('.chat-cannot button'), null, 'it is not running');
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [...snapshot.value.agents, { agent_id: 'agt_b', title: 'bob', online: true }] }; });
  await settle();
  await harness.act(() => { root.querySelector('.chat-cannot button').click(); });
  assert.equal(opened[0][0], 'agt_b');
  await mounted.unmount();
});

test('an agent is offered once in a channel, until it was online', async (t) => {
  const harness = await createPreactHarness(t);
  const { createOffline, offlineText } = await harness.importDashboardModule('js/chat-tab-offline.js');
  let time = 0;
  const offline = createOffline({ wakes: async () => ({}), start: async () => true, now: () => time });
  const wakes = ['a', 'b'].map((id) => ({ id, name: id, online: false, can_start: true }));
  const posts = () => offline.offers.value.map((offer) => `${offer.post}:${offer.agents.map(({ id }) => id)}`);
  offline.sent('ch_1', { id: 'p1', wakes });
  offline.sent('ch_1', { id: 'p2', wakes });
  offline.sent('ch_2', { id: 'p3', wakes });
  assert.deepEqual(posts(), ['p1:a,b', 'p3:a,b']);
  offline.dismiss('p1');
  offline.sent('ch_1', { id: 'p4', wakes });
  assert.deepEqual(posts(), ['p3:a,b'], 'put away is not asked again');
  offline.seen(new Set(['a']));
  offline.sent('ch_1', { id: 'p5', wakes });
  assert.deepEqual(posts(), ['p3:b', 'p5:a']);
  await offline.start(wakes[1]);
  time = 61000;
  offline.seen(new Set());
  assert.equal(offline.starting.value.b.error, 'it is not online yet');
  offline.seen(new Set(['b']));
  offline.seen(new Set(['b']));
  assert.deepEqual(offline.starting.value, {}, 'online: nothing is left of it');
  const answers = [];
  const two = createOffline({ wakes: () => new Promise((resolve) => { answers.push(resolve); }), start: async () => true });
  void two.ask('channel', {});
  void two.ask('thread', {});
  void two.ask('thread', {});
  answers[2]({ wakes: [] });
  answers[1]({ wakes });
  answers[0]({ wakes });
  await new Promise((resolve) => { setTimeout(resolve); });
  assert.deepEqual([two.known.value.channel.length, two.known.value.thread.length], [2, 0], 'each field has its own newest answer');
  assert.equal(offlineText(wakes, true), 'Nobody who would be notified is online.');
  assert.equal(offlineText([], false), '');
  assert.match(offlineText([], true), /Nobody is notified/);
  assert.equal(offlineText([], true, [{ name: 'gus' }]), 'gus is not in this channel and is not told.');
  const awake = ['ann', 'bob'].map((name) => ({ name, online: true }));
  assert.match(offlineText([], true, [], 'silent'), /^Wakes nobody/);
  assert.equal(offlineText(awake, true, [], 'only'), 'Wakes only ann and bob.');
  assert.equal(offlineText([], true, [], 'only', '@only names nobody'), '@only names nobody.');
});

test('how much waits for an agent is beside it, and in full with a click', async (t) => {
  const box = { id: 'agt_b', waiting: 6, undelivered: 2, unprocessed: 5, full: false, oldest_at: new Date(Date.now() - 5 * 60000).toISOString() };
  let boxes = [box];
  const actions = { ...noActions, notify() {},
    mailboxes: async (agent) => ({ limit: 10, mailboxes: agent ? [{ ...boxes[0], received: 20, read: 14, last: { post: 'po_1', state: 'delivered' } }] : boxes }) };
  const { harness, listed, state, root, settle, mounted } = await setup(t, { actions });
  listed.rows = [...listed.rows, { id: 'dm_1', address: 'dm:agt_b', kind: 'direct', private: true, name: 'bob', version: 1 }];
  await harness.act(() => state.refresh());
  await settle();
  const row = () => root.querySelector('.chat-direct .chat-channel');
  assert.match(row().textContent, /bob\s*6 queued/);
  await harness.act(() => row().click());
  await settle();
  const head = root.querySelector('.chat-channel-pane .chat-head');
  await harness.act(() => getByRole(head, 'button', { name: '6 queued' }).click());
  assert.match(head.textContent, /20 received · 14 read · 6 queued: 2 not delivered yet, 4 delivered · the oldest for 5 min/);
  boxes = [{ ...box, away: true }];
  await harness.act(() => state.show({ channel: 'ch_1' }));
  await harness.act(() => state.show({ channel: 'dm_1' }));
  await settle();
  assert.doesNotMatch(root.querySelector('.chat-channel-pane .chat-head').textContent, /waiting|received/, 'on another machine');
  boxes = [{ ...box, unprocessed: 10, full: true }];
  await harness.act(() => state.show({ channel: 'ch_1' }));
  await settle();
  assert.match(row().textContent, /bob\s*full$/);
  assert.match(row().getAttribute('aria-label'), /full, takes no more just now/);
  await mounted.unmount();
});

test('the card of an agent says its queue in full, and warns of the limit', async (t) => {
  const harness = await createPreactHarness(t);
  const { AgentDetails } = await harness.importDashboardModule('js/chat-tab-card.js');
  const mail = async (box) => {
    const root = harness.document.createElement('div');
    harness.document.body.append(root);
    const mounted = await harness.mount(harness.html`<${AgentDetails} agent=${{ id: 'agt_b', name: 'bob' }} snapshot=${{ agents: [{ agent_id: 'agt_b', title: 'bob', online: true }] }} boxes=${{ limit: 10, by: box ? { agt_b: box } : {} }} onGroup=${() => {}} />`, root);
    const key = [...root.querySelectorAll('.chat-card-rows dt')].find((dt) => dt.textContent === 'Mail');
    const text = key.nextElementSibling.textContent;
    await mounted.unmount();
    return text;
  };
  assert.equal(await mail(null), 'nothing queued');
  assert.equal(await mail({ waiting: 1, undelivered: 1, unprocessed: 1 }), '1 queued: 1 not delivered yet');
  assert.equal(await mail({ waiting: 8, undelivered: 0, unprocessed: 8 }), 'nearly full, 8 of 10 · 8 queued: 8 delivered');
  assert.equal(await mail({ waiting: 10, undelivered: 0, unprocessed: 10, full: true }), 'full, takes no more just now · 10 queued: 10 delivered');
});

test('a mailbox in words, and only the newest answer counts', async (t) => {
  const harness = await createPreactHarness(t);
  const { createMailboxes, mailboxFacts, mailboxText, ageText } = await harness.importDashboardModule('js/chat-tab-mailboxes.js');
  assert.equal(mailboxText(undefined, 10), '');
  assert.equal(mailboxText({ waiting: 0, unprocessed: 0 }, 10), '');
  assert.equal(mailboxText({ waiting: 30, unprocessed: 7 }, 10), '30 queued', 'notices of posts have no limit');
  assert.equal(mailboxText({ waiting: 2, unprocessed: 2 }, 10), '', 'one in work and one behind it');
  assert.equal(mailboxText({ waiting: 3, unprocessed: 3 }, 10), '3 queued');
  assert.equal(mailboxText({ waiting: 3, unprocessed: 3 }, 3), 'nearly full, 3 of 3', 'the limit goes first');
  assert.equal(mailboxText({ waiting: 1, unprocessed: 1, full: true }, 1), 'full, takes no more just now');
  assert.equal(mailboxFacts({ waiting: 1, undelivered: 0 }), '1 queued: 1 delivered', 'in full from the first on');
  assert.equal(mailboxFacts({ waiting: 0 }), 'nothing queued');
  assert.equal(mailboxText({ waiting: 8, unprocessed: 8 }, 10), 'nearly full, 8 of 10');
  const start = new Date(0).toISOString();
  assert.deepEqual([30000, 59 * 60000, 5 * 3600000, 72 * 3600000].map((ms) => ageText(start, ms)), ['less than a minute', '59 min', '5 h', '3 days']);
  const answers = [];
  const store = createMailboxes({ mailboxes: () => new Promise((resolve) => { answers.push(resolve); }) });
  void store.ask('');
  void store.ask('');
  answers[1]({ limit: 10, mailboxes: [{ id: 'a', waiting: 2 }] });
  answers[0]({ limit: 10, mailboxes: [{ id: 'a', waiting: 1 }] });
  await new Promise((resolve) => { setTimeout(resolve); });
  assert.equal(store.all.value.by.a.waiting, 2);
  // The list's answer is there; the one of the agent is slow, and a newer list comes.
  answers.length = 0;
  void store.ask('a');
  answers[0]({ limit: 10, mailboxes: [{ id: 'a', waiting: 6 }] });
  await new Promise((resolve) => { setTimeout(resolve); });
  assert.equal(store.all.value.by.a.waiting, 6, 'the list does not wait for the detail');
  void store.ask('a');
  answers[2]({ limit: 10, mailboxes: [] });
  answers[3]({ limit: 10, mailboxes: [{ id: 'a', waiting: 0 }] });
  answers[1]({ limit: 10, mailboxes: [{ id: 'a', waiting: 6 }] });
  await new Promise((resolve) => { setTimeout(resolve); });
  assert.deepEqual([store.all.value.by, store.one.value.waiting], [{}, 0], 'an old answer does not come over a newer one');
});

const agent = (id, title, status, detail = '', extra = {}) => ({ agent_id: id, title, online: !!status, state: { status: status || 'offline', status_detail: detail }, groups: ['web'], ...extra });
const guest = agent('agt_g', 'gus', 'idle', '', { groups: ['data'] });
const crew = [agent('agt_a', 'ann', 'working', 'Bash'), agent('agt_b', 'bob', ''), agent('agt_c', 'cleo', 'awaiting_permission'), agent('agt_d', 'dan', 'idle')];
const withCrew = (snapshot) => ({ ...snapshot, agents: [...crew, guest], groups: [{ name: 'web', members: crew.map((one) => ({ ...one, role: one.title === 'ann' ? 'reviewer' : '' })) }] });

test('what agents do is at their names and under the field, and the members are at the right', async (t) => {
  holdClock(t);
  const did = [];
  const actions = { ...noActions, members: async () => ({ members: [{ id: 'operator', name: 'operator' }, { id: 'agt_a', name: 'ann' }, { id: 'agt_g', name: 'gus', guest: true }] }), terminal: (one, group) => did.push(['terminal', one.agent_id, group]), startNow: (one) => did.push(['start', one.id]), copyId: (id) => did.push(['copy', id]) };
  const { harness, snapshot, state, settle, root, mounted } = await setup(t, { actions });
  await harness.act(() => { snapshot.value = withCrew(snapshot.value); });
  await harness.act(() => pass(1100));
  await settle();
  const dot = root.querySelector('.chat-post-head .chat-dot');
  assert.deepEqual([dot.getAttribute('aria-label'), dot.className], ['working: Bash', 'chat-dot chat-dot-working state-working']);
  assert.deepEqual([...root.querySelectorAll('.chat-activity')].map((one) => one.textContent), ['! cleo asks for a permission', '· ann is working: Bash']);
  assert.equal(root.querySelector('.chat-members'), null);
  const button = root.querySelector('.chat-channel-pane .chat-members-button');
  assert.equal(button.getAttribute('aria-label'), 'Members, 5');
  assert.match(root.querySelector('.chat-facts').textContent, /5 members, 4 online/, 'the line counts the guest as the button does');
  await harness.act(() => button.click());
  const rows = () => [...root.querySelectorAll('.chat-member')];
  const names = () => rows().map((row) => row.querySelector('strong').textContent);
  assert.deepEqual(names(), ['cleo', 'ann', 'dan', 'gus', 'bob'], 'who needs the operator, who works, idle, offline');
  assert.equal(rows()[1].querySelector('.chat-member-does').textContent, 'reviewer · working: Bash');
  const card = () => root.querySelector('.chat-card');
  const click = (text) => harness.act(() => [...card().querySelectorAll('button')].find((one) => one.textContent.endsWith(text)).click());
  const choices = async (row) => { await harness.act(() => row.querySelector('.chat-member-row').click()); return [card().querySelector('.chat-card-main').textContent, ...[...card().querySelectorAll('.chat-card-menu .ui-menu-item')].map((one) => one.textContent)]; };
  assert.deepEqual(await choices(rows()[1]), ['Terminal', 'Message', 'Show in Groups', 'Edit profile…', 'Copy id']);
  await click('Terminal');
  assert.deepEqual(await choices(rows()[4]), ['Start', 'Message', 'Show in Groups', 'Edit profile…', 'Copy id']);
  await click('Start');
  await choices(rows()[1]);
  await harness.act(() => rows()[1].querySelector('.chat-member-row').click());
  assert.equal(card(), null, 'a second click closes it');
  const before = globalThis.getSelection;
  globalThis.getSelection = () => ({ rangeCount: 0, toString: () => 'marked' });
  await choices(rows()[1]);
  globalThis.getSelection = before;
  await harness.act(() => state.show({ channel: 'ch_2' }));
  await settle();
  assert.equal(card(), null, 'it was for the other channel');
  await harness.act(() => state.show({ channel: 'ch_1' }));
  await settle();
  assert.deepEqual(did, [['terminal', 'agt_a', 'web'], ['start', 'agt_b']]);
  const find = root.querySelector('.chat-members-find');
  await harness.act(() => { find.value = 'agt_d'; find.dispatchEvent(new find.ownerDocument.defaultView.Event('input', { bubbles: true })); });
  assert.deepEqual(names(), ['dan']);
  await harness.act(() => { find.value = ''; find.dispatchEvent(new find.ownerDocument.defaultView.Event('input', { bubbles: true })); });
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  assert.notEqual(root.ownerDocument.activeElement, root.querySelector('.chat-members-find'), 'the focus is taken once, not with each thread');
  const parts = [...root.querySelectorAll('.chat-members-part')].map((part) => [part.querySelector('h3').textContent, [...part.querySelectorAll('strong')].map((one) => one.textContent)]);
  assert.deepEqual(parts, [['In this thread 2', ['ann', 'bob']], ['In the channel 5', ['cleo', 'ann', 'dan', 'gus', 'bob']]]);
  await harness.act(() => root.querySelector('.chat-members .chat-close').click());
  assert.equal(root.querySelector('.chat-members'), null);
  await mounted.unmount();
});

test('a thread puts the member list away where they do not both fit, and gives it back', async (t) => {
  const listeners = new Set();
  const media = { matches: false, addEventListener: (_, run) => listeners.add(run), removeEventListener: (_, run) => listeners.delete(run) };
  const before = globalThis.matchMedia;
  globalThis.matchMedia = (query) => (/1600/.test(query) ? media : before?.(query));
  t.after(() => { globalThis.matchMedia = before; });
  const { harness, state, settle, root, mounted } = await setup(t);
  const { dashPrefs } = await harness.importDashboardModule('js/prefs.js');
  const list = () => !!root.querySelector('.chat-members');
  const button = (pane) => harness.act(() => root.querySelector(`.chat-${pane}-pane .chat-members-button`).click());
  const thread = async (id) => { await harness.act(() => state.show({ channel: 'ch_1', thread: id })); await settle(); };
  const resize = (matches) => harness.act(() => { media.matches = matches; for (const run of listeners) run(); });
  await button('channel');
  assert.ok(list());
  await thread('po_2');
  assert.equal(list(), false, 'the thread was opened last');
  assert.equal(dashPrefs.getItem('tclaude.dash.chat.members'), 'on', 'it is still wanted');
  await button('thread');
  assert.ok(list(), 'asked for, over the thread');
  await harness.act(() => root.querySelector('.chat-thread-pane .chat-post .chat-text').click());
  assert.equal(list(), false, 'a click on a post');
  await resize(true);
  assert.ok(list(), 'room for all three');
  await resize(false);
  assert.equal(list(), false);
  await thread('');
  assert.ok(list(), 'it is back with the channel');
  await button('channel');
  await thread('po_2');
  await thread('');
  assert.equal(list(), false, 'closed by hand it stays closed');
  await mounted.unmount();
});

test('an agent that is stuck in its terminal is marked in the list, in the feed and in the members, and has a page', async (t) => {
  holdClock(t);
  const did = [];
  const { harness, snapshot, state, settle, root, mounted } = await setup(t, { actions: { ...noActions, terminal: (one, group) => did.push([one.agent_id, group]) } });
  const now = async (status, detail = '') => {
    const ann = agent('agt_a', 'ann', status, detail);
    await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [ann, crew[1]], groups: [{ name: 'web', members: [ann, crew[1]] }] }; });
  };
  const row = () => root.querySelector('.chat-channel-stuck');
  await now('awaiting_permission', 'Bash');
  assert.equal(root.querySelector('.chat-stuck'), null, 'not at once: it may be answered by itself');
  await now('working', 'Bash');
  await harness.act(() => pass(1100));
  assert.equal(row(), null);
  await now('awaiting_permission', 'Bash');
  await harness.act(() => pass(1100));
  await settle();
  assert.match(row().textContent, /Stuck in a terminal\s*1/);
  const group = root.querySelector('.chat-group .chat-channel');
  assert.equal(group.querySelector('.chat-stuck-count').textContent, '! 1');
  assert.match(group.getAttribute('aria-label'), /1 agent is stuck in a terminal/);
  await harness.act(() => root.querySelector('.chat-scroll .chat-stuck').click());
  await harness.act(() => root.querySelector('.chat-below .chat-stuck-open').click());
  assert.deepEqual(did, [['agt_a', 'web'], ['agt_a', 'web']]);
  assert.deepEqual([root.querySelector('.chat-card'), root.querySelector('.chat-thread-pane')], [null, null], 'the click is for the terminal alone');
  await harness.act(() => root.querySelector('.chat-channel-pane .chat-members-button').click());
  assert.match(root.querySelector('.chat-member-stuck').textContent, /permission: Bash/);
  assert.ok(root.querySelector('.chat-member-stuck > .chat-stuck'));

  await harness.act(() => row().click());
  await settle();
  assert.equal(state.page.value, 'stuck');
  const page = root.querySelector('[aria-label="Stuck in a terminal"]');
  await harness.act(() => getByRole(page, 'button', { name: 'Open the terminal of ann' }).click());
  assert.equal(did.length, 3);
  // It stays while it is open, and says that nobody is.
  await now('working');
  await harness.act(() => pass(1100));
  assert.match(page.textContent, /No agent is stuck in its terminal/);
  assert.ok(row());
  await harness.act(() => root.querySelector('.chat-channel-threads').click());
  await settle();
  assert.equal(row(), null);
  await mounted.unmount();
});

test('the line under a field names a few and counts many', async (t) => {
  const harness = await createPreactHarness(t);
  const { activityOf, agentStatus } = await harness.importDashboardModule('js/chat-tab-agents.js');
  const of = (...statuses) => { const { waits, works } = activityOf(statuses.map((status, i) => ({ name: 'abcdefgh'[i], status: agentStatus(agent(`agt_${i}`, 'x', status)) }))); return [waits, works]; };
  assert.deepEqual(of('idle', ''), ['', '']);
  assert.deepEqual(of('working', 'main_agent_idle'), ['', 'a and b are working']);
  assert.deepEqual(of('working', 'working', 'working'), ['', 'a, b and c are working']);
  assert.deepEqual(of('working', 'working', 'working', 'working', 'awaiting_input'), ['e waits for input', '4 agents are working']);
  assert.deepEqual(of('awaiting_input', 'awaiting_permission'), ['a and b wait for you in their terminals', '']);
});

test('Start in the panel starts the agent, with the real actions, and says what fails', async (t) => {
  const asked = [];
  const told = [];
  let status = 404;
  const actions = async (harness, state) => (await harness.importDashboardModule('js/chat-tab-actions.js')).createChatActions({
    api: { members: async () => ({ members: [] }), everything: async () => [], retired: async () => [], wakes: async () => ({ wakes: [] }), mailboxes: async () => ({ limit: 0, mailboxes: [] }) }, state, notify: (text) => told.push(text),
    fetchImpl: async (url, init) => { asked.push([String(url), init?.method]); return new Response(JSON.stringify(status === 200 ? {} : { error: 'no such agent' }), { status }); },
  });
  const { harness, snapshot, settle, root, mounted } = await setup(t, { actions });
  await harness.act(() => { snapshot.value = withCrew(snapshot.value); });
  await harness.act(() => root.querySelector('.chat-channel-pane .chat-members-button').click());
  const start = async () => {
    const bob = [...root.querySelectorAll('.chat-member')].find((row) => row.querySelector('strong').textContent === 'bob');
    await harness.act(() => bob.querySelector('.chat-member-row').click());
    const before = asked.length;
    await harness.act(() => root.querySelector('.chat-card .chat-card-main').click());
    for (let i = 0; i < 100 && asked.length === before; i += 1) await harness.act(() => new Promise((done) => setTimeout(done, 20)));
    await settle();
  };
  await start();
  assert.equal(asked.length, 1);
  assert.match(asked[0][0], /agt_b/);
  assert.equal(asked[0][1], 'POST');
  assert.match(told.join(), /no such agent/);
  status = 200;
  await start();
  assert.deepEqual([asked.length, told.length], [2, 1]);
  await mounted.unmount();
});

test('the field opens the first hit, and searches when asked to', async (t) => {
  const searched = [];
  const { harness, state, settle, root, mounted } = await setup(t, { search: async ({ q, messages }) => {
    searched.push([q, !!messages]);
    return { agents: [], channels: [], direct: [], messages: !!messages, hits: messages ? [{ post: post(2), channel: main, piece: [{ text: 'ask' }] }] : [], more: false };
  } });
  const field = root.querySelector('.chat-jump');
  const type = (text) => harness.act(() => { field.value = text; field.dispatchEvent(new field.ownerDocument.defaultView.Event('input', { bubbles: true })); });
  const box = () => root.querySelector('.chat-jump-messages input');
  assert.equal(box(), null);
  await type('bug');
  assert.deepEqual([...root.querySelectorAll('.chat-found .chat-channel-name')].map((row) => row.textContent), ['bugs web', 'Search for “bug”']);
  await press(harness, field, 'Enter');
  await settle();
  assert.deepEqual([state.open.value.channel, field.value, searched], ['ch_2', '', []]);
  await type('bug');
  await harness.act(() => { box().checked = true; box().dispatchEvent(new field.ownerDocument.defaultView.Event('change', { bubbles: true })); });
  await press(harness, field, 'Enter');
  await type('zzz');
  assert.ok(!box().checked, 'off again with each search');
  await press(harness, field, 'Enter');
  await type('bug');
  await harness.act(() => root.querySelector('.chat-search-row').click());
  await settle();
  assert.deepEqual(searched, [['bug', true], ['zzz', false], ['bug', false]]);
  // With the messages, on the page: a hit is opened and marked, and there is a way back.
  await harness.act(() => [...root.querySelectorAll('.chat-search-note button')].at(-1).click());
  await settle();
  await harness.act(() => root.querySelector('.chat-hit').click());
  await settle();
  assert.equal(root.querySelector('.chat-post-found').dataset.post, 'po_2');
  await harness.act(() => root.querySelector('.chat-results').click());
  await settle();
  assert.ok(root.querySelector('.chat-hit'));
  assert.equal(searched.length, 4, 'not asked again');
  await mounted.unmount();
});

test('the way to the first new post is asked for once, also when it is not there after it', async (t) => {
  const { harness, mounted: other } = await setup(t);
  await other.unmount();
  const { PostList } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { signal } = harness.signals;
  const post = (seq) => ({ id: `po_${seq}`, seq, author: 'agt_a', body: `p${seq}`, created_at: '2026-06-16T10:00:00Z' });
  const view = signal({ phase: 'ready', error: null, posts: [post(90)], older: true, newer: false });
  const asked = [];
  let answer = () => [post(91)];
  const feed = { view, loadOlder: async () => {}, loadNewer: async () => {}, openAt: async (seq) => { asked.push(seq); view.value = { ...view.value, posts: answer() }; } };
  const mounted = await harness.mount(harness.html`<${PostList} feed=${feed} label="Posts" fresh=${{ after: 10, upTo: 95 }} />`);
  const go = async () => { await harness.act(() => mounted.container.querySelector('.chat-to-new').click()); await harness.act(async () => { await new Promise((done) => setTimeout(done, 20)); }); };
  await go();
  assert.deepEqual(asked, [11]);
  answer = () => [post(9), post(11)];
  await go();
  assert.deepEqual(asked, [11, 11]);
  assert.ok(mounted.container.querySelector('.chat-new-line'));
  // What lies over the posts comes and goes, and the list stays the same element.
  const list = mounted.container.querySelector('.chat-scroll');
  await harness.act(() => { view.value = { ...view.value, posts: [post(9)], older: false }; });
  assert.equal(mounted.container.querySelector('.chat-over'), null);
  assert.equal(mounted.container.querySelector('.chat-scroll'), list);
  await harness.act(() => { view.value = { ...view.value, posts: [post(90)], older: true }; });
  assert.ok(mounted.container.querySelector('.chat-over'));
  assert.equal(mounted.container.querySelector('.chat-scroll'), list);
  await mounted.unmount();
});

test('the way to the first new post, pressed again while its posts are fetched, still leads there', async (t) => {
  const { harness, mounted: other } = await setup(t);
  await other.unmount();
  const { PostList } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const post = (seq) => ({ id: `po_${seq}`, seq, author: 'agt_a', body: `p${seq}`, created_at: '2026-06-16T10:00:00Z' });
  const view = harness.signals.signal({ phase: 'ready', error: null, posts: [post(90)], older: true, newer: false });
  let answered;
  const answer = new Promise((done) => { answered = done; });
  const feed = { view, loadOlder: async () => {}, loadNewer: async () => {}, openAt: async () => { await answer; view.value = { ...view.value, posts: [post(9), post(11)] }; } };
  const { container, unmount } = await harness.mount(harness.html`<${PostList} feed=${feed} label="Posts" fresh=${{ after: 10, upTo: 95 }} />`);
  // The line is 1000 down.
  const box = container.querySelector('.chat-scroll');
  Object.assign(box, { scrollTop: 0, scrollHeight: 2000, clientHeight: 400 });
  const proto = harness.window.Element.prototype;
  const was = proto.getBoundingClientRect;
  t.after(() => { proto.getBoundingClientRect = was; });
  proto.getBoundingClientRect = function rect() { const top = this.matches('.chat-new-line') ? 1000 - box.scrollTop : 0; return { top, bottom: top, height: 0, left: 0, right: 0, width: 0 }; };
  // A press reaches the list too, as a finger or key that takes over from the jump.
  const press = () => harness.act(() => { const button = container.querySelector('.chat-to-new'); harness.fireEvent(button, 'onpointerdown' in box ? 'pointerdown' : 'PointerDown'); button.click(); });
  await press();
  await press();
  await harness.act(async () => { answered(); await new Promise((done) => setTimeout(done, 0)); });
  const { top } = container.querySelector('.chat-new-line').getBoundingClientRect();
  assert.ok(top > 0 && top < 200, `the line is at ${top}`);
  await unmount();
});

async function choosing(t, { choices, fail = '', wait = 3000 }) {
  const harness = await createPreactHarness(t);
  const { Choices, createPicks } = await harness.importDashboardModule('js/chat-tab-choices.js');
  const sent = [];
  const due = [];
  const trouble = { text: fail };
  const told = [];
  const picks = createPicks({
    pick: async (what) => { sent.push(what); if (trouble.text) throw new Error(trouble.text); return { id: 'po_b', seq: 9 }; }, wait: () => wait, uuid: () => `key-${sent.length}`, notify: (text) => told.push(text),
    timers: { setTimeout: (run) => { due.push(run); return due.length; }, clearTimeout: (id) => { due[id - 1] = null; } },
  });
  const post = harness.signals.signal({ id: 'po_q', version: 5, choices: { options: [{ label: 'Blue', description: 'as now' }, { label: 'Green' }], recommend: 2, can_pick: true, ...choices } });
  const words = [];
  const View = () => harness.html`<${Choices} post=${post.value} picks=${picks} onWords=${() => words.push(picks.words.value)} />`;
  const mounted = await harness.mount(harness.html`<${View} />`);
  const root = mounted.container;
  const button = (text) => [...root.querySelectorAll('button')].find((one) => one.textContent.includes(text));
  const click = (text) => harness.act(() => button(text).click());
  const later = () => harness.act(async () => { for (const run of due.splice(0)) run?.(); await new Promise((done) => setTimeout(done, 0)); });
  return { harness, root, picks, post, sent, told, words, trouble, button, click, later, by: () => root.querySelector('.chat-choice-by')?.textContent || '', mounted };
}

test('a click picks after a moment in which it can be undone, and can be changed', async (t) => {
  const { harness, root, picks, post, sent, words, button, click, later, by, mounted } = await choosing(t, {});
  assert.match(button('Green').textContent, /recommended/);
  await click('Blue');
  assert.deepEqual([sent.length, by()], [0, 'Sent in a moment']);
  await click('Undo');
  await later();
  assert.deepEqual([sent.length, by(), button('Undo')], [0, '', undefined]);
  await click('Blue');
  await click('Green');
  await later();
  assert.deepEqual(sent.map(({ thread, question, pick }) => ({ thread, question, pick })), [{ thread: 'po_q', question: 'po_q', pick: [2] }], 'the last one, once');
  assert.deepEqual([by(), button('Undo'), button('Green').getAttribute('aria-pressed')], ['You picked Green', undefined, 'true']);
  await harness.act(() => { post.value = { ...post.value, version: 9, choices: { ...post.value.choices, picked: [1], picked_by: 'operator' } }; });
  assert.equal(by(), 'You picked Blue', 'what the daemon says later counts');
  await click('Green');
  await harness.act(() => picks.flush());
  assert.deepEqual([sent.length, sent[1].pick, sent[1].keepalive], [2, [2], true], 'leaving the page sends it');
  await later();
  assert.equal(sent.length, 2);
  await harness.act(() => { post.value = { ...post.value, version: 12, choices: { ...post.value.choices, picked: [2] } }; });
  await click('Blue');
  await click('Green');
  await later();
  assert.equal(sent.length, 2, 'back to what counts already is no new pick');
  await click('Blue');
  await click('Something else');
  await later();
  assert.deepEqual([words, sent.length], [['po_q'], 2], 'words take the place of a pick that still waits');
  assert.equal(root.querySelectorAll('.chat-choice').length, 2);
  await mounted.unmount();
});

test('a pick stands in its thread at once, until the real answer is there', async (t) => {
  const { harness, picks, post, sent, trouble, click, later, mounted } = await choosing(t, { choices: { picked: [2] } });
  const { sendingIn } = await harness.importDashboardModule('js/chat-tab-choices.js');
  const shown = (posts = []) => sendingIn(picks, post.value, posts).map(({ body, seq, sending }) => [body, seq, sending.state, sending.error].filter(Boolean));
  await click('Blue');
  assert.deepEqual(shown([{ id: 'po_a', seq: 7 }]), [['Blue (was: Green)', 8, 'waits']], 'as the daemon will write it, and last');
  assert.deepEqual(sendingIn(picks, { id: 'po_other' }, []), []);
  await harness.act(() => sendingIn(picks, post.value, [])[0].sending.undo());
  await later();
  assert.deepEqual([shown(), sent.length], [[], 0]);
  await click('Blue');
  await later();
  assert.deepEqual(shown([{ id: 'po_a', seq: 7 }]), [['Blue (was: Green)', 8, 'sent']], 'sent, and not read yet');
  assert.deepEqual(shown([{ id: 'po_b', seq: 9 }]), []);
  trouble.text = 'the thread is done';
  await harness.act(() => { post.value = { ...post.value, version: 8, choices: { ...post.value.choices, picked: [1] } }; });
  await click('Green');
  await later();
  assert.deepEqual(shown([{ id: 'po_b', seq: 9 }]), [['Green (was: Blue)', 10, 'failed', 'the thread is done']]);
  await harness.act(() => { post.value = { ...post.value, version: 9 }; });
  assert.deepEqual(shown([{ id: 'po_b', seq: 9 }]), [], 'the daemon’s word counts');
  await mounted.unmount();
});

test('the operator is @you in a post, and @operator in what is copied from it', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostText } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { container, unmount } = await harness.mount(harness.html`<${PostText} post=${{ id: 'po_1', body: '@operator and @bob', mentions: [{ id: 'operator', name: 'operator' }, { id: 'agt_b', name: 'bob' }] }} />`);
  // The parser is loaded first.
  const until = Date.now() + 5000;
  while (!container.querySelector('.chat-mention') && Date.now() < until) await harness.act(() => new Promise((done) => { setTimeout(done, 5); }));
  assert.ok(container.querySelector('.chat-mention'), 'the text was drawn');
  const [you, bob] = container.querySelectorAll('.chat-mention');
  assert.deepEqual([you.querySelector('[data-you]').dataset.you, you.textContent, you.title, you.getAttribute('aria-label')], ['@you', '@operator', '@operator', '@you']);
  assert.deepEqual([bob.textContent, bob.querySelector('[data-you]')], ['@bob', null]);
  await unmount();
});

test('from the click on a thread does not wait for the operator, until it failed', async (t) => {
  const { harness, picks, post, trouble, click, later, mounted } = await choosing(t, {});
  const { withPicks } = await harness.importDashboardModule('js/chat-tab-choices.js');
  const thread = { last_seq: 5, waits_for: { id: 'operator', name: 'operator' } };
  const waits = (state = thread, id = post.value.id) => !!withPicks(state, id, picks).waits_for;
  assert.equal(waits(), true);
  await click('Blue');
  assert.deepEqual([waits(), waits(thread, 'po_other')], [false, true]);
  await click('Undo');
  assert.equal(waits(), true);
  await click('Blue');
  await later();
  assert.equal(waits(), false, 'sent, and the thread not read again yet');
  assert.equal(waits({ ...thread, last_seq: 10 }), true, 'asked again since');
  await harness.act(() => picks.choose({ id: 'po_old', thread: 'po_q', version: 1, author: 'operator', question: { can_end: true } }, []));
  assert.equal(waits({ ...thread, last_seq: 10 }), true, 'an older question withdrawn: the newer one still waits');
  await harness.act(() => picks.undo('po_old'));
  trouble.text = 'no';
  await click('Green');
  await later();
  assert.equal(waits(), true);
  await mounted.unmount();
});

test('with no time to undo a pick is sent at once', async (t) => {
  const { harness, sent, button, click, mounted } = await choosing(t, { wait: 0 });
  await click('Blue');
  await harness.act(async () => {});
  assert.deepEqual([sent.length, button('Undo')], [1, undefined]);
  await mounted.unmount();
});

test('a pick that fails says so, and the same one is sent again as the same', async (t) => {
  const { harness, post, told, sent, trouble, click, later, root, by, mounted } = await choosing(t, { fail: 'the thread is done' });
  await click('Blue');
  await later();
  assert.match(root.querySelector('[role=alert]').textContent, /the thread is done/);
  assert.equal(by(), '');
  assert.match(told.join(), /“Blue” was not confirmed: the thread is done/, 'also when the question is out of sight');
  // It had arrived all the same, or something else changed: the daemon's word counts.
  await harness.act(() => { post.value = { ...post.value, version: 6 }; });
  assert.equal(root.querySelector('[role=alert]'), null);
  await harness.act(() => { post.value = { ...post.value, version: 5 }; });
  trouble.text = '';
  await click('Blue');
  await later();
  assert.deepEqual([sent.length, sent[0].key === sent[1].key, by()], [2, true, 'You picked Blue']);
  await mounted.unmount();
});

test('several options are ticked and sent together, and who is not asked only sees them', async (t) => {
  const many = await choosing(t, { choices: { multi: true } });
  const boxes = () => [...many.root.querySelectorAll('input[type=checkbox]')];
  const tick = (at) => many.harness.act(() => { boxes()[at].checked = !boxes()[at].checked; boxes()[at].dispatchEvent(new many.harness.window.Event('change', { bubbles: true })); });
  assert.ok(many.button('Send').disabled);
  await tick(1);
  await tick(0);
  await many.click('Send');
  await many.click('Undo');
  assert.ok(!many.button('Send').disabled, 'the ticks stay');
  await many.click('Send');
  await many.later();
  assert.deepEqual(many.sent[0].pick, [1, 2]);
  await many.mounted.unmount();
  const other = await choosing(t, { choices: { can_pick: false, picked: [1], picked_by: 'agt_x' } });
  assert.equal(other.root.querySelectorAll('button').length, 0);
  assert.equal(other.by(), 'agt_x picked Blue');
  await other.mounted.unmount();
});

test('what waits for the operator is picked from the list, where they can write', async (t) => {
  const harness = await createPreactHarness(t);
  const { WaitingPane } = await harness.importDashboardModule('js/chat-tab-waiting.js');
  const row = (id, channel) => ({ thread: id, updated_at: '2026-06-16T10:00:00Z', waits_for: { id: 'operator', name: 'operator' }, channel: { id: 'ch_1', kind: 'topic', name: 'web', ...channel },
    first: { id, author: 'agt_a', author_name: 'a', body: id, version: 1, state: { waits_for: { id: 'operator' } }, choices: { options: [{ label: 'Blue' }, { label: 'Green' }], can_pick: true } } });
  const rows = [row('open', {}), row('left', { along: 'left' }), row('private', { private: true, along: 'private' }), row('two agents', { kind: 'direct', along: 'direct' }), row('archived', { read_only: true })];
  const picks = { picks: harness.signals.signal({}), words: harness.signals.signal('') };
  const mounted = await harness.mount(harness.html`<${WaitingPane} waiting=${{ phase: 'ready', rows }} picks=${picks} onOpen=${() => {}} />`);
  const can = [...mounted.container.querySelectorAll('.chat-waiting-yours')].filter((one) => one.querySelector('button.chat-choice')).map((one) => one.querySelector('.chat-waiting-title').textContent);
  assert.deepEqual(can, ['open', 'left', 'private']);
  await mounted.unmount();
});

test('a post’s buttons are signs, and say what they do', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const buttons = async (more) => {
    const post = { id: 'po_1', author: 'operator', body: 'hello', created_at: '2026-09-16T08:00:00Z', ...more };
    const { container, unmount } = await harness.mount(harness.html`<${PostRow} post=${post} onThread=${() => {}} writing=${{ people: [], actions: {}, reactions: { of: () => [], open() {} } }} />`);
    const all = [...container.querySelectorAll('.chat-post-tools button')];
    for (const one of all) { assert.equal(one.textContent, ''); assert.ok(one.title); assert.ok(one.querySelector('path').getAttribute('d')); }
    const said = all.map((one) => [one.getAttribute('aria-label'), one.querySelector('svg').dataset.sign || 'react']);
    await unmount();
    return said;
  };
  assert.deepEqual(await buttons(), [['Thread', 'thread'], ['Add a reaction', 'react'], ['Mark done', 'done'], ['Link a task', 'task'], ['Edit', 'edit'], ['Delete', 'delete']]);
  assert.ok((await buttons({ state: { done: true, replies: 1 }, found: true })).some(([words, sign]) => words === 'Reopen' && sign === 'reopen'));
});

test('of an answer that was picked only the words are changed', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const saved = [];
  const post = { id: 'po_a', thread: 'po_q', seq: 2, author: 'operator', body: 'Green (was: Blue)\n\nbut dark', created_at: '2026-06-16T10:00:00Z', pick: { question: 'po_q', options: [2], labels: ['Green'], was: ['Blue'], words: 'but dark' } };
  const mounted = await harness.mount(harness.html`<${PostRow} post=${post} writing=${{ people: [], actions: { edit: async (its, body) => { saved.push(body); } } }} />`);
  const button = (text) => [...mounted.container.querySelectorAll('button')].find((one) => one.getAttribute('aria-label') === text || one.textContent === text);
  await harness.act(() => button('Edit').click());
  const field = mounted.container.querySelector('textarea');
  assert.equal(field.value, 'but dark');
  await harness.act(() => { field.value = ''; field.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  await harness.act(() => button('Save').click());
  assert.deepEqual(saved, ['']);
  await mounted.unmount();
});

test('a dialog keeps its channel when Back opens another one, and undoes no change of others', async (t) => {
  const sent = [];
  const actions = { ...noActions, members: async () => ({ members: [] }), editChannel: async ({ id }, change) => { sent.push(['edit', id, change]); }, addAll: async ({ id }, agents) => { sent.push(['invite', id, agents.map((agent) => agent.id)]); } };
  const { harness, listed, snapshot, state, settle, root, mounted } = await setup(t, { actions });
  const doc = root.ownerDocument;
  const press = async (text) => { const button = [...doc.querySelectorAll('button')].find((one) => one.textContent.trim() === text); assert.ok(button, `${text} is there`); await harness.act(() => button.click()); await settle(); };
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [...snapshot.value.agents, { agent_id: 'agt_g', title: 'gus', online: true }] }; });
  const openBugs = async () => { await harness.act(() => state.show({ channel: 'ch_2' })); await settle(); };
  await openBugs();
  await press('⋯');
  await press('Edit name and description…');
  // Meanwhile somebody renames it, and the operator goes back.
  listed.rows = [{ ...topic, name: 'errors', version: 2 }, main];
  await harness.act(() => state.refresh());
  await harness.act(() => state.restore({ tab: 'chat', selection: 'ch_1' }));
  await settle();
  assert.equal(state.open.value.channel, 'ch_1');
  const what = doc.querySelector('[name="chat-channel-description"]');
  await harness.act(() => { what.value = 'new'; what.dispatchEvent(new doc.defaultView.Event('input', { bubbles: true })); });
  await press('Save');
  await openBugs();
  await press('⋯');
  await press('Add agents…');
  await harness.act(() => state.restore({ tab: 'chat', selection: 'ch_1' }));
  await settle();
  const box = doc.querySelector('[name="chat-channel-invite"]');
  await harness.act(() => { box.checked = true; box.dispatchEvent(new doc.defaultView.Event('change', { bubbles: true })); });
  await press('Add 1');
  assert.deepEqual(sent, [['edit', 'ch_2', { description: 'new' }], ['invite', 'ch_2', ['agt_g']]]);
  await mounted.unmount();
});

const carded = async (t, extra = {}) => {
  const did = [];
  const actions = { ...noActions, members: async () => ({ members: [] }), copyId: (id) => did.push(['copy', id]), terminal: (agent) => did.push(['terminal', agent.agent_id]), focusWindow: (agent) => did.push(['focus', agent.agent_id]), showGroup: (group) => did.push(['group', group]), showInGroups: (agent, group) => did.push(['in groups', agent.agent_id, group]), ...extra };
  const page = await setup(t, { actions });
  const { harness, root, settle } = page;
  const View = root.ownerDocument.defaultView;
  const right = async (element, more = {}) => { const event = Object.assign(new View.Event('contextmenu', { bubbles: true, cancelable: true }), { clientX: 5, clientY: 5, ...more }); await harness.act(() => element.dispatchEvent(event)); await settle(); return event.defaultPrevented; };
  const card = () => root.querySelector('.chat-card');
  const labels = () => [...card().querySelectorAll('[role="menuitem"]')].map((one) => one.textContent);
  const press = (text) => harness.act(() => [...card().querySelectorAll('button')].find((one) => one.textContent.includes(text)).click());
  return { ...page, did, right, card, labels, press };
};

test('a right-click on a post opens its menu; links, files and Shift keep the browser\'s own', async (t) => {
  const { harness, root, right, mounted } = await carded(t);
  const doc = root.ownerDocument;
  const row = root.querySelector('.chat-post');
  const text = row.querySelector('.chat-text');
  const menu = () => root.querySelector('.chat-post-menu');
  const items = () => [...menu().querySelectorAll('[role="menuitem"]')];
  for (const [tag, name] of [['a', ''], ['img', ''], ['span', 'chat-file']]) {
    const own = doc.createElement(tag);
    if (tag === 'a') own.setAttribute('href', '#');
    own.className = name;
    text.append(own);
    assert.equal(await right(own), false, tag + name);
    own.remove();
  }
  assert.equal(await right(text, { shiftKey: true }), false);
  assert.equal(menu(), null);
  assert.equal(await right(text), true);
  const labels = items().map((one) => one.textContent);
  const order = ['React…', 'Reply', 'Open the thread', 'Answer in thread', 'Copy text', 'Copy link', 'Mark unread', 'Edit', 'Mark done', 'Reopen', 'I think it’s done', 'Rename…', 'Mute…', 'Link a task', 'Link a pull request', 'New task', 'Delete this post…'];
  assert.deepEqual(labels, order.filter((one) => labels.includes(one)), 'in their order');
  assert.deepEqual([...menu().querySelectorAll('.ui-menu-heading')].map((one) => one.textContent), ['This post', 'Its thread']);
  assert.equal(items().at(-1).parentElement.querySelectorAll('[role="menuitem"]').length, 1, 'Delete is by itself');
  for (const one of ['Mark done', 'Mark unread', 'New task', 'Copy text', 'Copy link', 'Delete this post…']) assert.ok(labels.includes(one), one);
  const key = (name) => harness.act(() => doc.activeElement.dispatchEvent(Object.assign(new doc.defaultView.Event('keydown', { bubbles: true, cancelable: true }), { key: name })));
  assert.equal(doc.activeElement, items()[0]);
  await key('ArrowUp');
  assert.equal(doc.activeElement, items().at(-1), 'round');
  await key('ArrowDown');
  assert.equal(doc.activeElement, items()[0]);
  await key('Escape');
  assert.equal(menu(), null);
  await mounted.unmount();
});

test('React precedes Reply in post and thread action rows and menus', async (t) => {
  const harness = await createPreactHarness(t);
  const { postEntries, menuParts } = await harness.importDashboardModule('js/chat-tab-post-menu.js');
  const noop = () => {};
  for (const onThread of [noop, null]) {
    const entries = postEntries({ post: { id: 'po_1', body: 'hello' }, actions: {}, onThread, react: noop, reply: noop });
    const pair = (items) => items.map(item => item.key).filter(key => key === 'reply' || key === 'react');
    assert.deepEqual(pair(entries.flat().filter(item => item.bar)), ['react', 'reply']);
    assert.deepEqual(pair(menuParts(entries)[0].items), ['react', 'reply']);
  }
});

test('a long post in a list is copied and made a task with all of its text', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ postEntries }, { creating }] = await Promise.all([harness.importDashboardModule('js/chat-tab-post-menu.js'), harness.importDashboardModule('js/chat-tab-tasks.js')]);
  const asked = [];
  const actions = { notify: () => {}, wholePost: async (id) => { asked.push(id); return { id, body: 'all of it' }; } };
  const run = (post) => postEntries({ post, channel: { id: 'ch_1' }, writing: {}, actions }).flat().find(({ key }) => key === 'new-task').run();
  await run({ id: 'po_1', body: 'all', left_out: 6, board: 'web', state: { replies: 1 } });
  assert.deepEqual(creating.value, { id: 'po_1', body: 'all of it', left_out: 6, board: 'web', state: { replies: 1 } });
  await run({ id: 'po_2', body: 'short' });
  assert.equal(creating.value.body, 'short');
  assert.deepEqual(asked, ['po_1']);
  creating.value = null;
});

test('a thread has its first post in short, unseen while the post is there', async (t) => {
  const harness = await createPreactHarness(t);
  const { postShort } = await harness.importDashboardModule('js/chat-tab-model.js');
  assert.deepEqual(postShort({ body: '## Plan\n\n- the **form**\n```go\nx := 1\n```\nlast\nmore', files: [{ previewable: true }, { previewable: true }, {}] }),
    { name: '', text: 'Plan\nthe form\nx := 1\nlast', more: '🖼 2 pictures · 📎 1 file' });
  assert.deepEqual(postShort({ body: 'x'.repeat(900) }), { name: '', text: `${'x'.repeat(599)}…`, more: '' });
  assert.deepEqual(postShort({ deleted_at: 'now', files: [{}] }), { name: '', text: 'This post was deleted.', more: '' });
  const { root, settle, mounted } = await setup(t);
  await harness.act(() => root.querySelector('.chat-thread-chip').click());
  await settle();
  const anchor = root.querySelector('.chat-thread-pane .chat-anchor');
  assert.equal(anchor.dataset.post, root.querySelector('.chat-first .chat-post').dataset.post);
  assert.equal(anchor.hasAttribute('data-shown'), false);
  assert.equal(root.querySelector('.chat-channel-pane .chat-anchor'), null);
  await mounted.unmount();
});

test('a thread gets a name of its own from its menu', async (t) => {
  const named = [];
  const { harness, root, settle, mounted } = await setup(t, { actions: { ...noActions, renameThread: async (...what) => { named.push(what); } } });
  const [{ renaming }, { postLine, postShort }] = await Promise.all([harness.importDashboardModule('js/chat-tab-rename.js'), harness.importDashboardModule('js/chat-tab-model.js')]);
  await harness.act(() => { renaming.value = { id: 'po_1', body: 'Which **colour**?', state: { name: 'Colour' } }; });
  const input = root.ownerDocument.querySelector('input[name="chat-thread-name"]');
  assert.deepEqual([input.value, input.placeholder], ['Colour', 'Which colour?']);
  const type = (value) => harness.act(() => { input.value = value; input.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  const save = () => getByRole(root.ownerDocument.body, 'button', { name: 'Save' });
  await type('x'.repeat(121));
  assert.equal(save().disabled, true);
  await type(' Colour of the button ');
  await harness.act(() => save().click());
  await settle();
  assert.deepEqual(named, [['po_1', 'Colour of the button']]);
  assert.equal(renaming.value, null);
  assert.equal(postLine({ body: 'one', state: { name: 'Colour' } }), 'Colour');
  assert.deepEqual(postShort({ body: 'one', state: { name: 'Colour' } }), { name: 'Colour', text: 'one', more: '' });
  await mounted.unmount();
});

test('a right-click on a name or a picture opens the agent\'s card, and it follows the agent', async (t) => {
  const { harness, root, snapshot, did, right, card, labels, press, mounted } = await carded(t);
  const name = root.querySelector('.chat-post .chat-author');
  assert.equal(await right(name, { shiftKey: true }), false, 'the browser\'s own menu');
  assert.equal(await right(name), true);
  assert.match(card().querySelector('h2').textContent, /^ann/);
  assert.equal(card().querySelector('.chat-card-main').textContent, 'Terminal');
  assert.deepEqual(labels(), ['Message', 'Show in Groups', 'Edit profile…', 'Copy id']);
  const rows = () => [...card().querySelectorAll('dt')].map((row) => row.textContent);
  const were = rows();
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [{ ...snapshot.value.agents[0], branch_pr_number: 7, branch_pr_url: 'https://example.com/7', branch_pr_title: 'Seven', state: { status: 'working', status_detail: 'Bash' } }] }; });
  assert.match(card().textContent, /working: Bash.*#7 Seven/s);
  assert.deepEqual(rows(), were, 'no line comes or goes');
  await press('web');
  assert.deepEqual(did, [['in groups', 'agt_a', 'web']]);
  assert.equal(card(), null);
  await right(root.querySelector('.chat-post .chat-avatar'));
  await press('Terminal');
  assert.deepEqual(did.at(-1), ['terminal', 'agt_a']);
  await mounted.unmount();
});

test('the operator has a card too, with the ways to what is theirs, and none for what there is not', async (t) => {
  const { harness, root, listed, state, snapshot, settle, card, labels, press, mounted } = await carded(t);
  listed.rows[0] = { ...topic, version: 9, unread: { posts: 1, named: 2, threads: { po_7: { named: 2, read_seq: 1, last_seq: 8 } } } };
  await harness.act(() => state.refresh());
  await settle();
  const me = harness.document.createElement('span');
  Object.assign(me.dataset, { card: 'operator', cardClick: '' });
  root.querySelector('.chat-tab').append(me);
  const open = () => harness.act(() => me.click());
  await open();
  assert.match(card().querySelector('h2').textContent, /operator \(you\)/);
  assert.deepEqual(labels(), ['Edit your profile…', 'Waiting for you 1', 'New for you 2', 'Threads', 'Your posts', 'Notifications…']);
  await press('New for you');
  await settle();
  assert.deepEqual([state.open.value.channel, state.open.value.thread], ['ch_2', 'po_7'], 'the first of them is in a thread');
  assert.equal(card(), null);
  await open();
  assert.ok(!labels().some((label) => label.startsWith('New for you')), 'it is where one is already');
  await press('Threads');
  await settle();
  listed.rows[0] = { ...topic, version: 10 };
  await harness.act(() => { snapshot.value = { ...snapshot.value, chat: { waiting: 0 } }; return state.refresh(); });
  await settle();
  await open();
  assert.deepEqual(labels(), ['Edit your profile…', 'Threads', 'Your posts', 'Notifications…']);
  await press('Your posts');
  assert.equal(state.page.value, 'search');
  await mounted.unmount();
});

test('a right-click that marks the word itself still opens the card, and text marked before does not', async (t) => {
  const { harness, root, card, right, mounted } = await carded(t);
  const View = root.ownerDocument.defaultView;
  const name = root.querySelector('.chat-post .chat-author');
  const was = Object.getOwnPropertyDescriptor(globalThis, 'getSelection');
  let words = '';
  let over = null;
  Object.defineProperty(globalThis, 'getSelection', { configurable: true, value: () => ({ toString: () => words, rangeCount: 1, getRangeAt: () => ({ intersectsNode: (node) => node === over }) }) });
  t.after(() => { if (was) Object.defineProperty(globalThis, 'getSelection', was); else delete globalThis.getSelection; });
  const down = () => harness.act(() => name.dispatchEvent(new View.Event('pointerdown', { bubbles: true })));
  words = 'ann'; over = name;
  await down();
  assert.equal(await right(name), false);
  words = 'elsewhere'; over = null;
  await down();
  words = 'ann'; over = name; // as on a Mac
  assert.equal(await right(name), true);
  assert.ok(card());
  await mounted.unmount();
});

test('a channel\'s card spawns an agent into that channel', async (t) => {
  const spawned = [];
  const { root, card, right, press, mounted } = await carded(t, { spawn: (channel) => spawned.push(channel.id) });
  await right([...root.querySelectorAll('.chat-list .chat-channel')].find((row) => /bugs/.test(row.textContent)));
  await press('Start an agent…');
  assert.deepEqual(spawned, ['ch_2']);
  assert.equal(card(), null);
  await mounted.unmount();
});

test('an archived channel has its card too', async (t) => {
  const { harness, root, settle, card, right, mounted } = await carded(t, { archived: async () => ({ total: 1, rows: [{ id: 'ch_9', name: 'old-one', address: 'web/old-one', group: 'web', kind: 'topic', archived_at: '2026-07-01T10:00:00Z' }] }) });
  const block = [...root.querySelectorAll('.chat-list *')].find((one) => one.children.length === 0 && /Archived channels/.test(one.textContent)).closest('button, summary');
  await harness.act(() => block.click());
  await settle();
  assert.equal(await right(root.querySelector('[data-card="ch_9"]')), true);
  assert.match(card().textContent, /old-one/);
  await mounted.unmount();
});

test('where a window on the host is of use it is the main button, and the terminal stays beside it', async (t) => {
  const { root, did, right, card, labels, press, mounted } = await carded(t, { windowHere: () => true });
  await right(root.querySelector('.chat-post .chat-author'));
  assert.match(card().querySelector('.chat-card-main').textContent, /Focus window/);
  assert.deepEqual(labels(), ['Message', 'Terminal', 'Show in Groups', 'Edit profile…', 'Copy id']);
  await press('Focus window');
  assert.deepEqual(did, [['focus', 'agt_a']]);
  await mounted.unmount();
});

test('a channel\'s card has its id, its group and what the ⋯ menu has, for that channel', async (t) => {
  const { harness, root, state, settle, did, right, card, labels, press, mounted } = await carded(t);
  const bugs = [...root.querySelectorAll('.chat-list .chat-channel')].find((row) => /bugs/.test(row.textContent));
  assert.equal(await right(bugs), true);
  assert.equal(state.open.value.channel, 'ch_1', 'nothing is opened by it');
  assert.match(card().textContent, /bugs.*ch_2.*in web.*What is broken/s);
  assert.deepEqual(labels(), ['Open', 'Show in Groups', 'Threads', 'Copy link', 'Edit name and description…', 'Add agents…', 'Archive the channel', 'Leave']);
  await press('Show in Groups');
  assert.deepEqual(did, [['group', 'web']]);
  await right(bugs);
  await press('Edit name');
  await settle();
  assert.equal(root.ownerDocument.querySelector('[name="chat-channel-name"]').value, 'bugs');
  await harness.act(() => [...root.ownerDocument.querySelectorAll('button')].find((one) => one.textContent === 'Cancel').click());
  await harness.act(() => root.querySelector('.chat-title-card').click());
  assert.match(card().textContent, /its main channel/);
  await mounted.unmount();
});

test('the agent\'s card has the whole ⚙ menu of Groups, with the groups it can own by name', async (t) => {
  const { harness, root, snapshot, did, right, card, press, mounted } = await carded(t, { permissions: (agent) => did.push(['permissions', agent.conv_id]) });
  const ann = { agent_id: 'agt_a', conv_id: 'conv-a', title: 'ann', online: true, state: { harness: 'claude' } };
  const show = (groups) => harness.act(() => { snapshot.value = { ...snapshot.value, agents: [ann], groups }; });
  await show([{ name: 'web', members: [ann] }, { name: 'ops', members: [{ ...ann, owner: true }] }]);
  const name = root.querySelector('.chat-post .chat-author');
  const gear = () => harness.act(() => card().querySelector('.cog-btn').click());
  const owners = () => [...card().querySelectorAll('[data-act$="-owner"]')].map((item) => [item.textContent.replace(/make party.*|revoke party.*/, ''), item.dataset.act, item.dataset.group, item.dataset.agent]);
  await right(name);
  await gear();
  assert.deepEqual(owners(), [['make owner of web', 'grant-owner', 'web', 'agt_a']], 'the group of the channel');
  // The click reaches the document, where Groups' own handler is, with the item in place.
  const heard = [];
  const hear = (event) => heard.push([event.target.closest('[data-act]')?.dataset.act, event.target.isConnected]);
  root.ownerDocument.addEventListener('click', hear);
  await harness.act(() => card().querySelector('[data-act="grant-owner"]').click());
  root.ownerDocument.removeEventListener('click', hear);
  assert.deepEqual(heard, [['grant-owner', true]]);
  await harness.act(() => new Promise((resolve) => { setTimeout(resolve); }));
  assert.equal(card(), null);

  await show([{ name: 'ops', members: [{ ...ann, owner: true }] }, { name: 'lab', members: [ann] }]);
  await right(name);
  await gear();
  assert.deepEqual(owners().map(([text]) => text), ['revoke owner of ops', 'make owner of lab'], 'not in the channel\'s group: each of its own');
  await harness.act(() => card().querySelector('.cog-btn').click());
  await press('Permissions…');
  assert.deepEqual(did, [['permissions', 'conv-a']]);
  await mounted.unmount();
});

test('# offers channels, and Enter takes a whole name before it sends', async (t) => {
  const sent = [];
  const plans = { id: 'ch_9', address: 'ch:ops/plans', kind: 'topic', group: 'ops', name: 'plans', private: true };
  const { harness, root, settle, mounted } = await setup(t, { actions: { takesFiles: false, everything: async () => [plans], retired: async () => [], send: async (draft) => { sent.push(draft.body); } } });
  const box = root.querySelector('.chat-channel-pane .chat-composer textarea');
  const rows = () => [...root.querySelectorAll('.chat-names li')].map((li) => li.textContent.replace(/\s+/g, ' ').trim());
  await type(harness, box, 'see #');
  await settle();
  assert.equal(root.querySelector('.chat-names').getAttribute('aria-label'), 'Channels');
  assert.equal(rows().length, 3);
  await type(harness, box, 'see #pl');
  assert.match(rows().join(), /^🔒 ?plans ?ops$/);
  await press(harness, box, 'Enter');
  assert.equal(box.value, 'see #ops/plans ');
  assert.equal(rows().length, 0);
  for (const [text, posted] of [['ask @bob', 'ask @bob'], ['see #ops/plans', 'see #ops/plans']]) {
    sent.length = 0;
    await type(harness, box, text);
    assert.equal(rows().length, 1);
    await press(harness, box, 'Enter');
    await settle();
    assert.deepEqual([sent.length, rows().length, box.value], [0, 0, `${text} `]);
    await press(harness, box, 'Enter');
    await settle();
    assert.deepEqual(sent, [posted]);
  }
  await mounted.unmount();
});

test('Enter takes the name that is typed whole, once, and the next one sends', async (t) => {
  const { harness, mounted } = await setup(t);
  const { ChatTextarea } = await harness.importDashboardModule('js/chat-tab-textarea.js');
  const people = [{ id: 'agt_1', name: 'bobby' }, { id: 'agt_2', name: 'bob', away: 'Not in this channel' }];
  const { signal } = harness.signals;
  const text = signal('');
  let sent = 0;
  const Field = ({ phone }) => harness.html`<${ChatTextarea} id=${`f-${phone}`} value=${text.value} onInput=${(next) => { text.value = next; }} people=${people} onSubmit=${() => { sent += 1; }} enterSends=${!phone} label="Text" />`;
  const own = await harness.mount(harness.html`<${Field} phone=${false} />`);
  const box = own.container.querySelector('textarea');
  const rows = () => own.container.querySelectorAll('[role="option"]').length;
  await type(harness, box, '@bob');
  assert.equal(rows(), 2);
  assert.match(own.container.querySelector('[aria-selected="true"]').textContent, /bob(?!by)/, 'also when bobby comes first');
  await press(harness, box, 'Enter');
  assert.deepEqual([text.value, sent, rows()], ['@bob ', 0, 0]);
  await press(harness, box, 'Enter');
  assert.equal(sent, 1);
  // In front of a space the pick changes nothing, and the list stays closed all the same.
  await type(harness, box, '@bob look');
  await harness.act(() => { box.setSelectionRange(4, 4); box.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  assert.equal(rows(), 2);
  await press(harness, box, 'Enter');
  assert.deepEqual([text.value, sent, rows()], ['@bob look', 1, 0]);
  await press(harness, box, 'Enter');
  assert.equal(sent, 2);
  // A row that one went to is what Enter takes.
  await type(harness, box, '@bob');
  await press(harness, box, 'ArrowUp');
  await press(harness, box, 'Enter');
  assert.equal(text.value, '@bobby ');
  // Two of that name are written by their ids.
  people.push({ id: 'agt_3', name: 'bob', away: 'Not in this channel' });
  await type(harness, box, '@bob');
  await press(harness, box, 'Enter');
  assert.equal(text.value, '@agt_2 ');
  people.pop();
  await own.unmount();
  const phone = await harness.mount(harness.html`<${Field} phone />`);
  const field = phone.container.querySelector('textarea');
  await type(harness, field, '@bob');
  await press(harness, field, 'Enter');
  assert.deepEqual([text.value, sent], ['@bob', 2], 'on a phone Enter is left to start a line');
  await phone.unmount();
  await mounted.unmount();
});

test('a channel in a post is a link with its name of now, and opens in the chat', async (t) => {
  const { harness, listed, state, said, settle, root, mounted } = await setup(t);
  const link = { text: 'old-bugs', id: 'ch_2', name: 'bugs', group: 'web', kind: 'topic' };
  const { ChannelNames } = await harness.importDashboardModule('js/chat-tab-names.js');
  const own = await harness.mount(harness.html`<p><${ChannelNames} text="see #old-bugs, not #fff" channels=${[link]} /></p><p><${ChannelNames} text="#old-bugs" channels=${[link]} row /></p>`);
  const [post, row] = own.container.querySelectorAll('p');
  assert.equal(post.textContent, 'see #bugs, not #fff');
  assert.equal(post.querySelector('a').getAttribute('href'), '/chat/ch_2');
  assert.equal(row.querySelector('a'), null, 'a row is a link itself');
  await own.unmount();
  assert.ok(listed && state);
  const at = root.querySelector('.chat-post');
  const a = harness.document.createElement('a');
  a.dataset.chatChannel = 'ch_2';
  at.append(a);
  await harness.act(() => a.dispatchEvent(new harness.window.Event('click', { bubbles: true, cancelable: true })));
  await settle();
  assert.equal(said.at(-1)[0].selection, 'ch_2');
  await mounted.unmount();
});

test('the @ list has who is not in the channel under a heading of its own, once the members are known', async (t) => {
  let tell; const known = new Promise((done) => { tell = done; });
  const { harness, snapshot, root, settle, mounted } = await setup(t, { actions: { ...noActions, members: () => known } });
  await harness.act(() => { snapshot.value = withCrew({ ...snapshot.value, agents: [] }); });
  await harness.act(() => { snapshot.value = { ...snapshot.value, agents: [...snapshot.value.agents, agent('agt_z', 'zoe', 'idle', '', { groups: ['data'] })] }; });
  const box = root.querySelector('.chat-channel-pane .chat-composer textarea');
  await type(harness, box, '@');
  assert.equal(root.querySelector('.chat-names-away'), null, 'gus could be a guest');
  tell({ members: [{ id: 'agt_g', name: 'gus', guest: true }] });
  await settle();
  const rows = [...root.querySelectorAll('.chat-names li')];
  const at = rows.findIndex((row) => row.className.includes('chat-names-away'));
  assert.equal(rows[at].textContent, 'Not in this channel');
  assert.equal(rows[at].getAttribute('role'), 'presentation');
  assert.deepEqual(rows.slice(at + 1).map((row) => [row.querySelector('.chat-names-name').textContent, row.querySelector('.chat-names-note').textContent, row.getAttribute('aria-description')]), [['zoe', 'idle · data', 'Not in this channel']]);
  await type(harness, box, '@zo');
  await press(harness, box, 'Enter');
  assert.equal(box.value, '@zoe ');
  await mounted.unmount();
});

test('who is named and not there is said under a new post, and under a first post that was changed in its thread', async (t) => {
  const absent = (id, name) => ({ kind: 'topic', absent: [{ id, name, may: ['add'] }] });
  const added = [];
  const actions = { takesFiles: false, absent: () => ({ add: async ({ id }, { id: post }) => { added.push([id, post]); } }),
    send: async () => ({ id: 'po_1', ...absent('agt_g', 'gus') }), edit: async (post) => ({ id: post.id, ...absent('agt_z', 'zoe') }) };
  const { harness, state, root, settle, mounted } = await setup(t, { actions, first: { author: 'operator' } });
  const lines = (pane) => [...root.querySelectorAll(`.chat-${pane}-pane .chat-absent`)].map((line) => line.querySelector('[role="status"]').textContent);
  const box = root.querySelector('.chat-channel-pane .chat-composer textarea');
  await type(harness, box, '@gus look');
  await press(harness, box, 'Enter');
  await settle();
  assert.deepEqual(lines('channel'), ['gus is not in this channel and was not told.']);

  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  const button = (text) => [...root.querySelectorAll('.chat-thread-pane .chat-first button')].find((one) => one.getAttribute('aria-label') === text || one.textContent === text);
  await harness.act(() => button('Edit').click());
  await type(harness, root.querySelector('.chat-first textarea'), '@zoe look');
  await harness.act(() => button('Save').click());
  await settle();
  assert.deepEqual(lines('thread'), ['zoe is not in this channel and was not told.']);
  await harness.act(() => button('Add').click());
  assert.deepEqual(added, [['agt_z', 'po_2']]);
  await mounted.unmount();
});

test('files that a post names and that stay where they are: each once under it, with its path', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const link = (n, path, more = {}) => ({ start: 0, end: 4, label: '', path, filename: 'run.mp4', size_bytes: 2048, url: `/api/chat-posts/po_a/file-links/${n}`, ...more });
  const row = (file_links, version, edited_at) => harness.html`<${PostRow} post=${post(1, { version, edited_at, body: 'The [film](/out/run.mp4)', file_links })} />`;
  const mounted = await harness.mount(row([link(0, '/out/run.mp4', { label: 'film', video: true }), link(1, '/out/run.log', { filename: 'run.log' }), link(2, '/out/run.mp4'), { ...link(3, '/etc/x'), url: 'https://example.com/x' }], 1));
  const lines = () => [...mounted.container.querySelectorAll('.chat-links > div')].map((one) => one.textContent.replace(/\s+/g, ' ').trim());
  assert.equal(lines().length, 2);
  assert.match(lines()[0], /^⤓ run\.mp4 \/out\/run\.mp4 2.*▶ Play$/, 'its own name, whatever the text calls it');
  assert.match(lines()[1], /^⤓ run\.log \/out\/run\.log 2/);
  const problem = () => mounted.container.querySelector('.file-link-problem');
  globalThis.fetch = async () => ({ ok: false, status: 409 });
  await harness.act(async () => { mounted.container.querySelector('.chat-links a').click(); for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  assert.match(problem().textContent, /changed/);
  await mounted.rerender(row([link(0, '/out/run.mp4')], 3, at(9)));
  assert.equal(problem(), null, 'not said of the file as it is after an edit');
  await mounted.rerender(row(undefined, 4));
  assert.deepEqual(lines(), [], 'after a change, until they are checked again');
  await mounted.unmount();
});

test('a thread that opens has the cursor in its field, unless one has gone elsewhere', async (t) => {
  const { harness, settle, state, root, mounted } = await setup(t);
  const active = () => harness.document.activeElement;
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  assert.ok(active() === root.querySelector('.chat-thread-pane .chat-composer textarea'));
  await harness.act(() => state.show({ channel: 'ch_1' }));
  await settle();
  const other = root.querySelector('.chat-channel-pane .chat-composer textarea');
  const opening = harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await opening;
  await harness.act(() => other.focus());
  await settle();
  assert.ok(active() === other, 'what somebody types in keeps it');
  await mounted.unmount();
});

test('a post whose thread is done is one line, until it is unfolded or gone to', async (t) => {
  const done = { thread: 'po_2', replies: 2, version: 3, done: true };
  const told = [];
  const actions = { takesFiles: false, setDone: (...what) => told.push(what) };
  const { harness, settle, said, root, mounted } = await setup(t, { actions, first: { state: done, body: 'the first line\n\nand the rest' } });
  const row = () => root.querySelector('.chat-channel-pane [data-post="po_2"]');
  const click = async (element) => { await harness.act(() => element.click()); await settle(); };
  assert.ok(row().classList.contains('chat-post-folded'));
  assert.match(row().textContent, /✓ DONE\s*ann\s*the first line\s*2 replies/);
  assert.doesNotMatch(row().textContent, /and the rest/);
  await click(row().querySelector('.chat-folded-line'));
  assert.match(row().textContent, /✓ done.*and the rest.*Fold/s);
  await click(getByRole(row(), 'button', { name: 'Reopen' }));
  assert.deepEqual(told, [['po_2', false]]);
  row().querySelector('.chat-fold').focus();
  await click(row().querySelector('.chat-fold'));
  assert.ok(harness.document.activeElement === row().querySelector('.chat-folded-line'), 'the focus stays with the post');
  assert.ok(row().classList.contains('chat-post-folded'));
  await click(row().querySelector('.chat-folded-replies'));
  assert.deepEqual(said.at(-1)[0], { tab: 'chat', selection: 'ch_1', item: 'po_2' });
  assert.ok(row().classList.contains('chat-post-folded'), 'opening its thread leaves it folded');
  assert.match(root.querySelector('.chat-thread-pane').textContent, /and the rest/, 'the thread has it whole');
  await mounted.unmount();
});

test('what leads to a done post unfolds it, and marking it done folds it again', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const row = (done, found) => harness.html`<${PostRow} post=${post(7, { state: { thread: 'po_7', replies: 0, done } })} onThread=${() => {}} found=${found} />`;
  const mounted = await harness.mount(row(true, false));
  const folded = () => !!mounted.container.querySelector('.chat-post-folded');
  assert.equal(folded(), true);
  await mounted.rerender(row(true, true));
  assert.equal(folded(), false, 'gone to');
  await mounted.rerender(row(true, false));
  assert.equal(folded(), false, 'and it stays so');
  await mounted.rerender(row(false, false));
  await mounted.rerender(row(true, false));
  assert.equal(folded(), true, 'done again it folds');
  await mounted.unmount();
});

test('a thread that somebody thinks is done: the operator confirms, or says what is missing', async (t) => {
  const did = [];
  const actions = { ...noActions, setDone: async (...what) => { did.push(what); return true; }, confirm: async (id) => { did.push(['confirm', id]); return true; } };
  const state = { thread: 'po_2', replies: 1, version: 3, proposed: { by: { id: 'agt_a', name: 'ann' }, to: { id: 'operator', name: 'operator' }, at: at(30) } };
  const { harness, settle, root, mounted } = await setup(t, { actions, first: { state, author: 'operator' } });
  const box = () => root.querySelector('.chat-channel-pane [data-post="po_2"] .chat-proposed');
  const press = async (name) => { await harness.act(() => getByRole(box(), 'button', { name }).click()); await settle(); };
  assert.match(box().textContent, /Done\?\s*ann thinks so/);
  await press('✓ Confirm');
  assert.deepEqual(did.pop(), ['confirm', 'po_2']);
  await press('Not yet');
  const line = box().querySelector('input');
  await harness.act(() => { line.value = ' the tests '; line.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  await harness.act(() => box().querySelector('form').dispatchEvent(new harness.window.Event('submit', { bubbles: true, cancelable: true })));
  await settle();
  assert.deepEqual(did.pop(), ['po_2', false, 'the tests']);
  assert.equal(box().querySelector('form'), null);
  await mounted.unmount();
});

test('the open thread says under its head that somebody thinks it is done, and its menu has what fits', async (t) => {
  const did = [];
  const actions = { ...noActions, setDone: async (...what) => { did.push(what); return true; }, confirm: async (id) => { did.push(['confirm', id]); return true; } };
  const proposed = { by: { id: 'agt_a', name: 'ann' }, to: { id: 'operator', name: 'operator' }, at: at(30) };
  const { doneItems, settling } = await (await createPreactHarness(t)).importDashboardModule('js/chat-tab-propose.js');
  const fits = (first, channel) => { const one = post(2, { ...first, state: first.state === null ? undefined : { thread: 'po_2', ...first.state } }); return doneItems(one, settling(one, channel), actions); };
  const ours = { read_only: false }, author = 'operator';
  for (const [first, channel, want] of [
    [{ author, state: { proposed } }, ours, ['confirm']], [{ author }, ours, ['done']], [{ author, state: { done: true } }, ours, ['done']],
    [{}, ours, ['propose', 'done']], [{}, { along: 'left' }, ['done']], [{}, { along: 'private' }, ['done']],
    [{ deleted_at: at(1), state: { replies: 2 } }, ours, ['done']], [{ deleted_at: at(1), state: null }, ours, []],
    [{}, { along: 'direct' }, []], [{}, { read_only: true }, []], [{ author, state: { proposed } }, { read_only: true }, []],
  ]) assert.deepEqual(fits(first, channel).map(({ key }) => key), want, JSON.stringify([first, channel]));
  for (const state of [{ proposed }, {}, { done: true }]) fits({ author, state }, ours).at(-1).run();
  assert.deepEqual(did.splice(0), [['confirm', 'po_2'], ['po_2', true], ['po_2', false]]);

  const { harness, settle, state, root, mounted } = await setup(t, { actions, first: { state: { thread: 'po_2', replies: 1, version: 3, proposed }, author: 'operator' } });
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  const pane = root.querySelector('.chat-thread-pane');
  assert.equal(pane.querySelectorAll('.chat-proposed').length, 1);
  assert.equal(pane.querySelector('.chat-scroll .chat-proposed'), null, 'it does not scroll away');
  assert.doesNotMatch(pane.querySelector('.chat-head').textContent, /done\?/, 'said once');
  await harness.act(() => getByRole(pane.querySelector('.chat-to-confirm'), 'button', { name: '✓ Confirm' }).click());
  await settle();
  assert.deepEqual(did, [['confirm', 'po_2']]);
  await mounted.unmount();
});

test('in a thread that somebody else began one can say that it is done; marking it done at once is there too', async (t) => {
  const did = [];
  let answer = false;
  const actions = { ...noActions, propose: async (...what) => { did.push(what); return answer; } };
  const { harness, settle, state, root, mounted } = await setup(t, { actions, first: { state: { thread: 'po_2', replies: 1, version: 3 } } });
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  const pane = root.querySelector('.chat-thread-pane');
  assert.equal(pane.querySelector('.chat-done').textContent, 'Mark done');
  await harness.act(() => pane.querySelector('.chat-think-done').click());
  await settle();
  const send = async () => { await harness.act(() => pane.querySelector('.chat-propose form').dispatchEvent(new harness.window.Event('submit', { bubbles: true, cancelable: true }))); await settle(); };
  await send();
  assert.deepEqual(did, [['po_2', '']]);
  assert.ok(pane.querySelector('.chat-propose'), 'what failed stays to be tried again');
  answer = true;
  await send();
  assert.equal(pane.querySelector('.chat-propose'), null);
  // Left open, it is not there again when one comes back.
  await harness.act(() => pane.querySelector('.chat-think-done').click());
  await settle();
  assert.ok(pane.querySelector('.chat-propose'));
  await harness.act(() => state.show({ channel: 'ch_1' }));
  await settle();
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  assert.ok(root.querySelector('.chat-think-done'));
  assert.equal(root.querySelector('.chat-propose'), null);
  await mounted.unmount();
});

test('three done posts in a row are one line, but for one that is unfolded or gone to', async (t) => {
  const { harness } = await setup(t);
  const { foldRuns } = await harness.importDashboardModule('js/chat-tab-folds.js');
  const row = (id, done = true) => ({ kind: 'post', key: id, post: { id, state: { done } } });
  const kinds = (items, more) => foldRuns(items, { runs: new Set(), shown: new Set(), ...more }).map((item) => (item.kind === 'done' ? `${item.posts.length}${item.open ? ' open' : ''}` : item.key)).join(' ');
  const four = ['a', 'b', 'c', 'd'].map((id) => row(id));
  assert.equal(kinds(four), '4');
  assert.equal(kinds(four.slice(0, 2)), 'a b');
  assert.equal(kinds([...four.slice(0, 3), row('x', false), ...four.slice(3)]), '3 x d');
  assert.equal(kinds([...four, { kind: 'day', key: 'day' }, row('e')]), '4 day e');
  assert.equal(kinds(four, { runs: new Set(['b']) }), '4 open a b c d');
  assert.equal(kinds(four, { shown: new Set(['d']) }), '3 d');
  assert.equal(kinds(four, { found: 'b' }), 'a b c d');
});

test('a channel that is opened has the cursor in its field, unless one is at something else', async (t) => {
  const { harness, state, settle, root, mounted } = await setup(t);
  const { document } = harness;
  const field = () => root.querySelector('.chat-channel-pane .chat-composer textarea');
  const focused = () => document.activeElement === field();
  assert.ok(focused(), 'the tab itself');
  const rows = [...root.querySelectorAll('.chat-group .chat-channel')];
  const go = async (what, how) => { await harness.act(() => state.show(what, how)); await settle(); };
  rows[1].focus();
  await go({ channel: 'ch_2' });
  assert.ok(focused(), 'from the list');
  rows[1].focus();
  await go({ channel: 'ch_2' });
  assert.ok(focused(), 'the one that is open, clicked again');
  // News, and the tab that comes back, take it from nothing in the chat.
  rows[0].focus();
  await harness.act(() => { state.list.value = { ...state.list.value, channels: [...state.list.value.channels] }; });
  await harness.act(() => state.setShown(false)); await harness.act(() => state.setShown(true)); await settle();
  assert.equal(document.activeElement, rows[0]);
  // A field that one types in, and a dialog, keep it; the empty field of the list does not.
  const jump = root.querySelector('.chat-list input');
  const type = (text) => harness.act(() => { jump.value = text; harness.fireEvent(jump, 'input'); });
  jump.focus(); await type('bu');
  await go({ channel: 'ch_1' });
  assert.equal(document.activeElement, jump);
  await type('');
  await go({ channel: 'ch_2' });
  assert.ok(focused(), 'Jump to');
  const dialog = document.body.appendChild(document.createElement('div'));
  dialog.setAttribute('role', 'dialog');
  const button = dialog.appendChild(document.createElement('button'));
  button.focus();
  await go({ channel: 'ch_1' });
  assert.equal(document.activeElement, button);
  dialog.remove();
  // So it has when a thread closes.
  await go({ channel: 'ch_1', thread: 'po_2' });
  await go({ channel: 'ch_1', closing: true });
  assert.ok(focused());
  await mounted.unmount();
});

test('filtering a thread shows folded replies and opens the selected post in context', async (t) => {
  const folded = { fold: 1, thread: 'po_8', name: 'Pictures', channel_id: 'ch_1', address: 'ch:web/main', by: 'agt_b', by_name: 'bob', at: at(50) };
  const replies = [4, 5, 6].map((n) => post(n, { body: `answer ${n}`, thread: 'po_2', ...(n < 6 ? { folded } : {}) }));
  const { harness, state, settle, root } = await setup(t, { replies });
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  const thread = root.querySelector('.chat-thread-pane');
  await harness.act(() => thread.querySelector('.chat-search-button').click());
  const field = thread.querySelector('input[type="search"]');
  await harness.act(() => {
    field.value = 'ANSWER 5';
    field.dispatchEvent(new harness.window.Event('input', { bubbles: true }));
  });
  assert.match(thread.textContent, /answer 5/);
  assert.doesNotMatch(thread.textContent, /answer 6/);
  await harness.act(() => thread.querySelector('[data-post="po_5"]').click());
  await settle();
  assert.equal(thread.querySelector('input[type="search"]'), null);
  assert.match(thread.textContent, /answer 5/);
  assert.match(thread.textContent, /answer 6/);
});

test('a link to a post that is folded in its thread opens the line', async (t) => {
  const folded = { fold: 1, thread: 'po_8', name: 'Pictures', channel_id: 'ch_1', address: 'ch:web/main', by: 'agt_b', by_name: 'bob', at: at(50) };
  const replies = [4, 5, 6].map((n) => post(n, { body: `answer ${n}`, thread: 'po_2', ...(n < 6 ? { folded } : {}) }));
  const { harness, state, settle, root } = await setup(t, { replies });
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2' }));
  await settle();
  const thread = root.querySelector('.chat-thread-pane');
  assert.match(thread.textContent, /2 posts\s*continued in/);
  assert.doesNotMatch(thread.textContent, /answer 5/);
  await harness.act(() => state.show({ channel: 'ch_1', thread: 'po_2', at: { post: 'po_5', seq: 5 } }));
  await settle();
  assert.match(root.querySelector('.chat-thread-pane').textContent, /answer 5/);
});
