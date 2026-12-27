// js/chat-tab-elsewhere.js: a thread on a linked machine, on the desktop and on the phone.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const T = 'po_12ab34cd56ef@laptop';
const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const us = 'peer:inst_us/operator';
const bob = { author: 'agt_0b0b0b0b@laptop', author_name: 'bob@laptop' };
const channel = { id: 'ch_aa11bb22cc33@laptop', address: 'ch:web/plans@laptop', kind: 'topic', group: 'web', name: 'plans', machine: 'laptop', version: 3, last_seq: 2 };
const post = (seq, extra) => ({ id: `po_00000000000${seq}@laptop`, channel_id: channel.id, seq, version: seq, thread: T, created_at: at(seq), ...bob, ...extra });
const silent = () => Object.assign(new Error("laptop doesn't answer; send it again with --key x"), { status: 424, code: 'peer_unreachable' });

async function setup(t, { phone = false, first = {}, replies = [], shown = true, can, prefs } = {}) {
  const harness = await createPreactHarness(t);
  const [{ ChatTab }, { PhoneChat }, { createChatState }, { phonePage }, { loadMarkdownParser }, { createChatActions }] = await Promise.all(
    ['chat-tab-island', 'phone-chat-island', 'chat-tab-state', 'phone-page', 'markdown-model', 'chat-tab-actions'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const there = { hold: null, away: false, found: [], around: [], version: 3, reads: 0, sent: [], reacted: [], became: [], refuse: null, error: silent,
    first: { ...post(1, { body: 'Which day?' }), id: T, thread: undefined, state: { thread: T, replies: replies.length, version: 1, waits_for: { id: us, name: 'you, says laptop' } }, ...first }, replies: [...replies] };
  const api = {
    channels: async () => [],
    waiting: async () => ({ rows: [], more: false }),
    mailboxes: async () => ({ limit: 100, mailboxes: [] }),
    history: async () => ({ channel, can: ['search'], posts: there.found, more: false }),
    thread: async (address, { changedAfter, around } = {}) => {
      assert.equal(address, T);
      if (changedAfter === undefined) there.around.push(around);
      there.reads += 1;
      if (there.away) throw there.error();
      const answer = { channel: { ...channel, version: there.version }, first: there.first, posts: there.replies.filter((one) => changedAfter === undefined || one.version > changedAfter), more: false, next_changed_after: there.version, can };
      await there.hold;
      return answer;
    },
    react: async (id, emoji, on) => {
      there.reacted.push([id, emoji, on]);
      there.version += 1;
      there.first = { ...there.first, version: there.version, reactions: on ? [{ emoji, count: 1, who: [{ id: 'peer:inst_us', name: 'you, says laptop' }] }] : undefined };
      return there.first;
    },
    becomes: async (id, { key, ...change }) => {
      there.became.push([id, change, key]);
      if (there.refuse) throw there.refuse;
      there.version += 1;
      there.first = { ...there.first, state: { ...there.first.state, version: there.version, done: !!change.done, waits_for: undefined, proposed: change.propose ? { by: { id: 'peer:inst_us', name: 'you, says laptop' }, to: { id: bob.author, name: bob.author_name } } : undefined } };
      return { ...there.first.state };
    },
    post: async (draft) => {
      there.sent.push(draft);
      if (there.away) throw there.error();
      there.version += 1;
      there.replies.push(post(there.version, { author: us, author_name: 'you, says laptop', body: draft.body }));
      return { id: there.replies.at(-1).id };
    },
  };
  let time = Date.parse(at(30));
  let ticks = [];
  const said = [];
  const state = createChatState({ api, home: phone, now: () => time, live: { isOpen: () => true, start() {}, stop() {} },
    timers: { setTimeout: (run) => ticks.push(run), clearTimeout: () => { ticks = []; } }, announce: (location, correction) => said.push([location, correction]) });
  const actions = createChatActions({ api, state, notify: () => {}, takesFiles: true });
  const snapshot = harness.signals.signal({ chat: { waiting: 0 }, groups: [], agents: [] });
  const settle = () => harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); });
  const { container: root, unmount } = await harness.mount(harness.html`<${phone ? PhoneChat : ChatTab} state=${state} snapshot=${snapshot} actions=${actions} ...${prefs ? { prefs } : {}} />`);
  await harness.act(() => state.restore({ tab: 'chat', selection: 'elsewhere', item: T }));
  if (shown) await harness.act(() => state.setShown(true));
  await settle();
  // pass lets time go by, with a tick of the page every two seconds.
  const pass = async (seconds) => { for (let i = 0; i < seconds; i += 2) { time += 2000; const due = ticks; ticks = []; await harness.act(() => { for (const run of due) run(); }); await settle(); } };
  const button = (name) => [...root.querySelectorAll('.chat-elsewhere button')].find((one) => one.textContent.trim() === name);
  const click = async (name) => { await harness.act(() => button(name).click()); await settle(); };
  const field = () => root.querySelector('.chat-elsewhere .chat-composer textarea');
  const write = async (text) => { await harness.act(() => { field().value = text; field().dispatchEvent(new harness.window.Event('input', { bubbles: true })); }); };
  const texts = () => [...root.querySelectorAll('.chat-elsewhere .chat-post .chat-text')].map((one) => one.textContent.trim());
  return { harness, root, state, there, pass, click, button, field, write, texts, settle, said, phonePage, unmount };
}

test('it opens by its address, says that it is from outside, and shows only what works', async (t) => {
  const { root, state, texts, said } = await setup(t, {
    first: { files: [{ filename: 'plan.png', content_type: 'image/png', size_bytes: 2048 }], channels: [{ text: '#plans', id: channel.id, name: 'plans', group: 'web', kind: 'topic' }], body: 'See #plans',
      state: { thread: T, replies: 1, version: 1, waits_for: { id: us, name: 'you, says laptop' }, tasks: [{ id: 'tk_0a0a0a0a@laptop', title: 'A task' }] } },
    replies: [post(2, { author: 'peer:inst_us/agent:agt_a', author_name: 'ann, says laptop', body: 'Tuesday', reactions: [{ emoji: '👍', count: 1, who: [{ id: bob.author, name: bob.author_name }] }] })],
  });
  assert.deepEqual(state.location.value, { tab: 'chat', selection: 'elsewhere', item: T });
  assert.deepEqual(said, [], 'the address stays as it was opened');
  assert.deepEqual(texts(), ['See #plans', 'Tuesday']);
  const pane = root.querySelector('.chat-elsewhere');
  assert.equal(pane.querySelector('.chat-outside').textContent.replace(/\s+/g, ' ').trim(), '⇄ On laptop, another machine. From outside: names and texts are as laptop sends them.');
  assert.match(pane.querySelector('.chat-head').textContent, /# plans in web.*waiting for you, says laptop/s);
  assert.deepEqual([...pane.querySelectorAll('.chat-author')].map((one) => one.textContent), ['bob@laptop', 'ann, says laptop']);
  assert.match(pane.querySelector('.chat-file').textContent, /plan\.png.*stays on that machine/s);
  assert.equal(pane.querySelectorAll('img, a, [data-card], .chat-task').length, 0, 'nothing that leads somewhere');
  assert.deepEqual([...pane.querySelectorAll('.chat-scroll button:not(.chat-anchor), .chat-composer button')].map((one) => one.textContent.trim()), ['▾', '@', '? Ask', 'Send'], 'words, names and a question: no files');
});

test('the operator there is not the one here', async (t) => {
  const mentions = [{ id: 'operator@laptop', name: 'operator@laptop' }];
  for (const phone of [false, true]) {
    const { root, texts, phonePage, unmount } = await setup(t, { phone, first: { body: '@operator which day?', mentions }, replies: [post(2, { body: 'I ask @operator again', mentions })] });
    assert.deepEqual(texts(), ['@operator which day?', 'I ask @operator again']);
    assert.equal(root.querySelectorAll('.chat-elsewhere .chat-mention-you, .chat-elsewhere .chat-you-said').length, 0);
    assert.doesNotMatch(root.querySelector('.chat-elsewhere .chat-anchor').textContent, /@you/);
    if (phone) assert.equal(phonePage.value.title, '@operator which day?');
    await unmount();
  }
});

test('on the phone the top bar says where it is, and the band whom it waits for', async (t) => {
  const { root, phonePage, unmount } = await setup(t, { phone: true });
  assert.equal(phonePage.value.title, 'Which day?');
  assert.equal(phonePage.value.sub, '# plans in web · laptop');
  assert.deepEqual(phonePage.value.actions.map(({ key }) => key), ['mute']);
  assert.match(root.querySelector('.chat-outside').textContent, /another machine.*waiting for you, says laptop/s);
  await unmount();
});

test('it is read every ten seconds, less often while the machine is silent, and not while nobody sees it', async (t) => {
  const { harness, state, there, pass, root, click, texts, settle } = await setup(t, { shown: false });
  assert.equal(there.reads, 0, 'not before it shows');
  await harness.act(() => state.setShown(true));
  await settle();
  const during = async (seconds) => { const before = there.reads; await pass(seconds); return there.reads - before; };
  assert.equal(there.reads, 1);
  assert.equal(await during(8), 0);
  assert.equal(await during(12), 2);

  there.replies.push(post(4, { body: 'And?' }));
  there.version = 4;
  await pass(10);
  assert.deepEqual(texts(), ['Which day?', 'And?']);

  there.away = true;
  assert.equal(await during(10), 1);
  assert.match(root.querySelector('.chat-silent').textContent, /laptop doesn’t answer\. This is from \d+:\d\d( [AP]M)?\./);
  assert.deepEqual(texts(), ['Which day?', 'And?'], 'what was read stays');
  assert.equal(await during(20), 1);
  assert.equal(await during(40), 1);
  assert.equal(await during(120), 2);
  there.away = false;
  await click('Try again');
  assert.equal(root.querySelector('.chat-silent'), null);
  assert.equal(await during(10), 1, 'and it goes on as before');

  await harness.act(() => state.setShown(false));
  assert.equal(await during(60), 0);
  await harness.act(() => state.setShown(true));
  await settle();
  assert.equal(await during(8), 0, 'coming back read it, and once');
  await harness.act(() => state.show({ page: 'list' }));
  assert.equal(await during(60), 0, 'nor when another page is open');
});

test('a post without an answer stays, and goes out again with the same key', async (t) => {
  for (const phone of [false, true]) {
    const { root, there, click, write, field, texts, unmount } = await setup(t, { phone });
    await write('Wednesday');
    there.away = true;
    await click('Send');
    assert.equal(field().value, 'Wednesday');
    assert.equal(root.querySelector('.chat-composer .ui-error').textContent, "laptop didn’t answer, so your post may have arrived or not. It's safe to send it again: it is posted only once.");
    there.away = false;
    await click('Send');
    assert.equal(field().value, '');
    assert.deepEqual(texts(), ['Which day?', 'Wednesday'], 'and it is read at once');
    assert.equal(there.sent.length, 2);
    assert.equal(there.sent[0].key, there.sent[1].key);
    assert.equal(there.sent[0].thread, T);

    // A refusal is one: nothing arrived.
    there.away = true;
    there.error = () => Object.assign(new Error('laptop refuses it: too many posts'), { status: 429, code: 'machine_limited' });
    await write('And noon');
    await click('Send');
    assert.equal(root.querySelector('.chat-composer .ui-error').textContent, 'laptop refuses it: too many posts');
    await unmount();
  }
});

test('one that is not open to the operator says so, in no words for a terminal', async (t) => {
  const { harness, there, root, state, settle } = await setup(t, { shown: false });
  there.away = true;
  there.error = () => Object.assign(new Error('no po_…; `tclaude agent chat channels` lists'), { status: 404, code: 'not_found' });
  await harness.act(() => state.setShown(true));
  await settle();
  assert.match(root.querySelector('.chat-silent').textContent, /^This thread is not open to you\. It may be gone, or the link to laptop doesn’t open its channel any more\./);
  assert.equal(root.querySelector('.chat-elsewhere .chat-composer'), null);
});

test('who picked keeps the name when a later reading brings only what changed', async (t) => {
  const picker = 'agt_0c0c0c0c@laptop';
  const { root, pass, there } = await setup(t, { first: { choices: { options: [{ label: 'Tuesday' }, { label: 'Friday' }], picked: [1], picked_by: picker, picked_at: at(2) } },
    replies: [post(2, { author: picker, author_name: 'carl@laptop', body: 'Tuesday' })] });
  const choices = () => root.querySelector('.chat-elsewhere .chat-choices').textContent;
  assert.match(choices(), /carl@laptop/);
  await pass(10);
  assert.equal(there.reads, 2);
  assert.match(choices(), /carl@laptop/);
  assert.doesNotMatch(choices(), /agt_/);
});

test('a post sent while the thread is being read shows at once', async (t) => {
  const { there, pass, click, write, texts, settle } = await setup(t);
  await write('Wednesday');
  let answer;
  there.hold = new Promise((resolve) => { answer = resolve; });
  await pass(10);
  await click('Send');
  assert.equal(there.reads, 2, 'the reading from before the post is still under way');
  there.hold = null;
  answer();
  await settle();
  assert.equal(there.reads, 3);
  assert.deepEqual(texts(), ['Which day?', 'Wednesday']);
});

test('the operator reacts to a post there and takes it back, where the machine says that it can', async (t) => {
  const { harness, root, there, settle, unmount } = await setup(t, { can: ['react'], first: { reactions: [{ emoji: '👀', count: 1, who: [{ id: bob.author, name: bob.author_name }] }] } });
  const pills = () => [...root.querySelectorAll('.chat-elsewhere .chat-reaction:not(.chat-reaction-add)')].map((one) => [one.title, one.getAttribute('aria-pressed')]);
  const press = async () => { await harness.act(() => root.querySelector('.chat-elsewhere .chat-reaction').click()); await settle(); };
  assert.deepEqual(pills(), [['bob@laptop reacted with 👀', 'false']]);
  assert.ok(root.querySelector('.chat-elsewhere .chat-post-react'), 'and there is a button for another one');
  assert.equal(root.querySelectorAll('.chat-elsewhere .chat-post-tools button').length, 1, 'nothing else of a post’s buttons');
  await press();
  assert.deepEqual(there.reacted, [[T, '👀', true]]);
  assert.deepEqual(pills(), [['You reacted with 👀', 'true']], 'the machine calls the operator by an id of its own');
  await press();
  assert.deepEqual(there.reacted[1], [T, '👀', false]);
  assert.deepEqual(pills(), []);
  await unmount();
});

test('an older machine takes no reaction, and nothing offers one', async (t) => {
  const { root } = await setup(t, { first: { reactions: [{ emoji: '👀', count: 1, who: [{ id: bob.author, name: bob.author_name }] }] } });
  assert.equal(root.querySelector('.chat-elsewhere .chat-reaction').tagName, 'SPAN');
  assert.equal(root.querySelector('.chat-elsewhere .chat-post-react'), null);
});

test('a post that is held on the phone offers its text to copy, also where nobody can react', async (t) => {
  const { root, harness, unmount } = await setup(t, { phone: true });
  const { phoneSheet } = await harness.importDashboardModule('js/phone-sheet.js');
  const event = new harness.window.Event('pointerdown', { bubbles: true, cancelable: true });
  Object.assign(event, { button: 0, pointerId: 1, clientX: 5, clientY: 5 });
  await harness.act(() => root.querySelector('.chat-elsewhere .chat-post').dispatchEvent(event));
  const until = Date.now() + 5000;
  while (!phoneSheet.peek() && Date.now() < until) await harness.act(() => new Promise((done) => { setTimeout(done, 20); }));
  assert.ok(phoneSheet.peek(), 'the menu opened');
  const { parts, reactions } = phoneSheet.peek().props;
  assert.deepEqual(parts.flatMap(({ items }) => items).map(({ label }) => label), ['Copy text']);
  assert.equal(reactions, null);
  await unmount();
});

const buttonsOf = (root) => [...root.querySelectorAll('.chat-elsewhere :is(.chat-think-done, .chat-done)')].map((one) => one.textContent.trim());
const quiet = { state: { thread: T, replies: 0, version: 1 } };

test('a thread there is proposed as done, and marked by who began it or is asked', async (t) => {
  for (const phone of [false, true]) {
    const { root, there, click, unmount, harness, settle, phonePage } = await setup(t, { phone, can: ['done'], first: quiet });
    const inBar = () => phonePage.value.actions.filter(({ key }) => key === 'done');
    assert.deepEqual(phone ? inBar().map(({ label }) => label) : buttonsOf(root), ['I think it’s done'], 'bob began it');
    if (phone) { await harness.act(() => inBar()[0].onClick()); await settle(); } else await click('I think it’s done');
    const line = root.querySelector('.chat-propose');
    line.querySelector('input').value = 'painted';
    await harness.act(() => line.querySelector('input').dispatchEvent(new harness.window.Event('input', { bubbles: true })));
    assert.equal([...line.querySelectorAll('button')].some((one) => one.textContent === 'Mark done'), false);
    there.refuse = silent();
    const submit = async () => { await harness.act(() => line.querySelector('form').dispatchEvent(new harness.window.Event('submit', { bubbles: true, cancelable: true }))); await settle(); };
    await submit();
    there.refuse = null;
    await submit();
    assert.deepEqual(there.became.map(([id, change]) => [id, change]), [[T, { propose: true, body: 'painted' }], [T, { propose: true, body: 'painted' }]]);
    assert.ok(there.became[0][2]);
    assert.equal(there.became[0][2], there.became[1][2], 'the same key');
    assert.match(root.querySelector('.chat-elsewhere').textContent, /done\? bob@laptop confirms/);
    assert.deepEqual(phone ? inBar() : buttonsOf(root), []);
    await unmount();
  }
  for (const [first, label] of [[{ ...quiet, author: 'peer:inst_us' }, 'Mark the thread done'], [quiet, 'I think it’s done']]) {
    const { there, harness, settle, phonePage, unmount } = await setup(t, { phone: true, can: ['done'], first });
    const [button] = phonePage.value.actions.filter(({ key }) => key === 'done');
    assert.equal(button.label, label);
    if (first.author) { await harness.act(() => button.onClick()); await settle(); assert.deepEqual(there.became[0].slice(0, 2), [T, { done: true }]); }
    await unmount();
  }
  for (const [first, buttons] of [[{ ...quiet, author: 'peer:inst_us' }, ['Mark done']], [{ state: { ...quiet.state, waits_for: { id: 'peer:inst_us', name: 'you, says laptop' } } }, ['I think it’s done', 'Mark done']]]) {
    const { root, there, click, unmount } = await setup(t, { can: ['done'], first });
    assert.deepEqual(buttonsOf(root), buttons);
    await click('Mark done');
    assert.deepEqual(there.became.at(-1).slice(0, 2), [T, { done: true }]);
    await unmount();
  }
  const { root, unmount } = await setup(t, { can: ['react'], first: quiet });
  assert.deepEqual(buttonsOf(root), [], 'an older tclaude there');
  await unmount();
});

test('what is proposed to the operator they confirm with what was read, or say what is missing', async (t) => {
  const proposed = { by: { id: bob.author, name: bob.author_name }, to: { id: 'peer:inst_us', name: 'you, says laptop' } };
  for (const phone of [false, true]) {
    const { root, there, click, harness, settle, unmount } = await setup(t, { phone, can: ['done'], first: { author: 'peer:inst_us', state: { thread: T, replies: 1, version: 3, proposed } }, replies: [post(2, { body: 'painted', version: 7 })] });
    assert.match(root.querySelector('.chat-proposed').textContent, /bob@laptop thinks so/);
    assert.deepEqual(buttonsOf(root), []);
    await click('Not yet');
    await harness.act(() => root.querySelector('.chat-proposed form').dispatchEvent(new harness.window.Event('submit', { bubbles: true, cancelable: true })));
    await settle();
    assert.deepEqual(there.became[0].slice(0, 2), [T, { done: false, body: 'Not done yet.' }]);
    await unmount();
  }
  const { root, there, click, unmount } = await setup(t, { can: ['done'], first: { author: 'peer:inst_us', state: { thread: T, replies: 1, version: 3, proposed } }, replies: [post(2, { body: 'painted', version: 7 })] });
  await click('✓ Confirm');
  assert.deepEqual(there.became[0].slice(0, 2), [T, { done: true, confirm: true, seen: 7 }]);
  assert.equal(root.querySelector('.chat-proposed'), null);
  await unmount();
});

for (const phone of [false, true]) test(`an answer that a filter found opens its thread there at that answer, whole (${phone ? 'phone' : 'desktop'})`, async (t) => {
  // All posts are folded in the thread.
  const kept = { 'tclaude.dash.chat.shortplaces': JSON.stringify({ [T]: [9, 5] }) };
  const prefs = { getItem: (key) => kept[key] ?? null, setItem() {}, removeItem() {}, mergeItem() {}, watch: () => () => {}, refreshAll: async () => true };
  const long = Array.from({ length: 20 }, (_, i) => `Line ${i} of it.`).join('\n\n');
  const { root, harness, state, there, settle, unmount } = await setup(t, { phone, prefs, replies: [post(2, { body: long }), post(3, { body: long })] });
  const found = (seq) => ({ post: `po_00000000000${seq}@laptop`, seq, author: bob.author, author_name: bob.author_name, created_at: at(seq), piece: [{ text: 'Line', match: true }] });
  there.found = [{ ...there.first, found: found(2) }];
  await harness.act(() => state.restore({ tab: 'chat', selection: 'elsewhere', item: channel.id }));
  await harness.act(() => state.elsewhere.tick());
  await settle();
  there.around = [];
  const cut = () => [...root.querySelectorAll('.chat-post')].filter((row) => row.querySelector('.chat-text-cut')).map((row) => row.dataset.post);
  const lit = () => [...root.querySelectorAll('.chat-post-found')].map((one) => one.dataset.post);
  const press = async () => { await harness.act(() => root.querySelector('.chat-found-answer').click()); await harness.act(() => state.elsewhere.tick()); await settle(); };
  await press();
  assert.equal(state.elsewhere.thread.address.peek(), T);
  assert.deepEqual(there.around, [2]);
  assert.deepEqual(lit(), [found(2).post]);
  assert.deepEqual(cut(), [found(3).post], 'whole, though all are folded there');
  if (!phone) {
    // Its thread is open beside it: another answer in it is gone to.
    there.found = [{ ...there.first, version: 9, found: found(3) }];
    await harness.act(() => state.elsewhere.channel.open(channel.id, true));
    await harness.act(() => state.elsewhere.tick());
    await settle();
    await press();
    assert.deepEqual(there.around, [2, 3]);
    assert.deepEqual(lit(), [found(3).post]);
  }
  // Opened in another way, it is at its newest as before.
  await harness.act(() => state.restore({ tab: 'chat', selection: 'elsewhere', item: channel.id }));
  await harness.act(() => state.restore({ tab: 'chat', selection: 'elsewhere', item: T }));
  await harness.act(() => state.elsewhere.tick());
  await settle();
  assert.equal(there.around.at(-1), undefined);
  assert.deepEqual(lit(), []);
  await unmount();
});
