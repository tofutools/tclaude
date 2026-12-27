// js/chat-tab-machines.js and js/chat-tab-elsewhere.js: the channels of linked machines in the
// list, and one of them open, on the desktop and on the phone.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const channel = (machine, id, group, name, extra = {}) => ({ id: `ch_${id}@${machine}`, address: `ch:${group}/${name}@${machine}`, kind: name === group ? 'main' : 'topic', group, name, machine, version: 3, last_seq: 2, ...extra });
const web = channel('laptop', 'aa11', 'web', 'web');
const plans = channel('laptop', 'bb22', 'web', 'plans', { description: 'What comes next' });
const nightly = channel('rig', 'cc33', 'benchmarks', 'nightly');
const T = 'po_12ab34cd56ef@laptop';
const bob = { author: 'agt_0b0b0b0b@laptop', author_name: 'bob@laptop' };
const post = (id, seq, body, extra = {}) => ({ id, channel_id: plans.id, seq, version: seq, created_at: at(seq), body, ...bob, ...extra });
const off = (machine, extra) => ({ machine, problem: `${machine} doesn't answer`, code: 'peer_unreachable', groups: machine === 'rig' ? ['benchmarks'] : ['web'], ...extra });

async function setup(t, { phone = false, item = '', stored = {} } = {}) {
  const harness = await createPreactHarness(t);
  const [{ ChatTab }, { PhoneChat }, { createChatState }, { phonePage }, { loadMarkdownParser }, { createChatActions }] = await Promise.all(
    ['chat-tab-island', 'phone-chat-island', 'chat-tab-state', 'phone-page', 'markdown-model', 'chat-tab-actions'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const there = { away: false, asked: 0, answer: { channels: [web, plans, nightly], silent: [] }, reads: { channel: 0, thread: 0 }, sent: [],
    posts: [post('po_000000000001@laptop', 1, 'Hello'), post(T, 2, 'Which day?', { state: { thread: T, replies: 1, version: 2 } })] };
  const read = (what) => { there.reads[what] += 1; if (there.away) throw Object.assign(new Error("laptop doesn't answer"), { status: 424, code: 'peer_unreachable' }); };
  const api = {
    channels: async () => [],
    channelsThere: async () => { there.asked += 1; if (there.answer instanceof Error) throw there.answer; return there.answer; },
    waiting: async () => ({ rows: [], more: false }),
    mailboxes: async () => ({ limit: 100, mailboxes: [] }),
    history: async (id) => { read('channel'); return { channel: id === plans.id ? plans : nightly, posts: id === plans.id ? there.posts : [], more: false }; },
    thread: async (id) => { read('thread'); return { channel: plans, first: there.posts.find((one) => one.id === id), posts: id === T ? [post('po_000000000003@laptop', 3, 'Tuesday', { thread: T })] : [], more: false }; },
    post: async (draft) => { there.sent.push(draft); return { id: 'po_000000000009@laptop' }; },
  };
  let time = Date.parse(at(30));
  let ticks = [];
  const said = [];
  const state = createChatState({ api, home: phone, now: () => time, live: { isOpen: () => true, start() {}, stop() {} },
    timers: { setTimeout: (run) => ticks.push(run), clearTimeout: () => { ticks = []; } }, announce: (location) => said.push(location) });
  const actions = createChatActions({ api, state, notify: () => {}, takesFiles: true });
  const snapshot = harness.signals.signal({ chat: { waiting: 0 }, groups: [], agents: [] });
  const prefs = { getItem: (key) => stored[key] ?? null, setItem: (key, value) => { stored[key] = value; }, mergeItem: (key, patch) => { stored[key] = JSON.stringify({ ...JSON.parse(stored[key] || '{}'), ...patch }); } };
  const settle = () => harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); });
  const { container: root, unmount } = await harness.mount(harness.html`<${phone ? PhoneChat : ChatTab} state=${state} snapshot=${snapshot} actions=${actions} prefs=${prefs} />`);
  await harness.act(() => state.restore({ tab: 'chat', selection: item ? 'elsewhere' : 'list', item }));
  await harness.act(() => state.setShown(true));
  await settle();
  const pass = async (seconds) => { for (let i = 0; i < seconds; i += 2) { time += 2000; const due = ticks; ticks = []; await harness.act(() => { for (const run of due) run(); }); await settle(); } };
  const press = async (element) => { await harness.act(() => element.dispatchEvent(new harness.window.Event('click', { bubbles: true, cancelable: true }))); await settle(); };
  const words = (element) => element.textContent.replace(/\s+/g, ' ').trim();
  const list = () => {
    const from = [...root.querySelectorAll('.ui-eyebrow')].find((one) => one.textContent === 'On other machines')?.parentElement;
    if (!from) return [];
    const box = phone ? from.parentElement : from.nextElementSibling;
    return [...box.querySelectorAll(phone ? '.phone-chat-row' : '.chat-channel')].filter((one) => from.compareDocumentPosition(one) & 4);
  };
  const row = (name) => list().find((one) => words(one).includes(name));
  const rows = () => list().map(words);
  const texts = (pane) => [...root.querySelectorAll(`${pane} .chat-post .chat-text`)].map((one) => one.textContent.trim());
  return { harness, root, state, there, pass, press, rows, row, words, texts, settle, said, stored, phonePage, unmount };
}

test('each machine stands with its groups after those here, by name, and folds as a whole', async (t) => {
  for (const phone of [false, true]) {
    const { root, rows, row, press, stored, unmount } = await setup(t, { phone });
    assert.deepEqual(rows(), ['⇄laptop', '#web', '#plans', '⇄rig', 'benchmarks', '#nightly'], `phone ${phone}`);
    assert.equal(root.querySelectorAll('[data-card^="ch_"]').length, 0, 'no card for a channel there');
    await press(row('laptop'));
    assert.deepEqual(rows(), ['⇄laptop', '⇄rig', 'benchmarks', '#nightly']);
    await press(row('benchmarks'));
    assert.deepEqual(rows(), ['⇄laptop', '⇄rig', 'benchmarks']);
    assert.deepEqual(JSON.parse(stored['tclaude.dash.chat.machines.folds']), { laptop: false, 'rig/benchmarks': false });
    await unmount();
    const again = await setup(t, { phone, stored });
    assert.deepEqual(again.rows(), ['⇄laptop', '⇄rig', 'benchmarks'], 'what is folded is kept');
    await again.unmount();
  }
});

test('no machine, no heading', async (t) => {
  const { there, pass, rows, root } = await setup(t);
  there.answer = { channels: [], silent: [] };
  await pass(60);
  assert.deepEqual(rows(), []);
  assert.doesNotMatch(root.querySelector('.chat-list').textContent, /other machines/);
});

test('they are asked once a minute, and one that is off keeps its channels and its place', async (t) => {
  const { there, pass, rows, state, harness, row, press, root } = await setup(t);
  assert.equal(there.asked, 1);
  await pass(58);
  assert.equal(there.asked, 1);
  there.answer = { channels: [nightly], silent: [off('laptop')] };
  await pass(2);
  assert.equal(there.asked, 2);
  assert.match(rows()[0], /^⇄laptop doesn’t answer · as of .*\d+:\d\d( [AP]M)?$/);
  assert.deepEqual(rows().slice(1), ['#web', '#plans', '⇄rig', 'benchmarks', '#nightly']);
  const since = rows()[0];
  await pass(120);
  assert.equal(rows()[0], since, 'the time is that of the last answer');
  await press(row('plans'));
  assert.ok(root.querySelector('.chat-elsewhere'), 'it can be opened all the same');

  // tclaude here can know more than the page.
  there.answer = { channels: [], silent: [off('laptop', { channels: [plans], as_of: at(5) }), off('rig')] };
  await pass(60);
  assert.deepEqual(rows().slice(1, 3), ['web', '#plans']);

  there.answer = { channels: [], silent: [{ machine: 'laptop', problem: 'nothing is open to you there', code: 'not_found' }] };
  await pass(60);
  assert.deepEqual(rows(), ['⇄laptop opens nothing'], 'what is closed is not shown from before');
  assert.equal(row('laptop').title, 'nothing is open to you there');

  await harness.act(() => state.setShown(false));
  const before = there.asked;
  await pass(120);
  assert.equal(there.asked, before, 'nobody sees it');
});

test('a machine of which one group answered keeps the other as it was', async (t) => {
  const harness = await createPreactHarness(t);
  const { takeMachines } = await harness.importDashboardModule('js/chat-tab-machines.js');
  const ops = channel('laptop', 'dd44', 'ops', 'ops');
  const first = takeMachines([], { channels: [plans, ops], silent: [] }, 1000);
  const [laptop] = takeMachines(first, { channels: [{ ...plans, name: 'plan' }], silent: [off('laptop', { groups: ['ops'] })] }, 2000);
  assert.deepEqual([laptop.channels.map(({ name }) => name), laptop.why, laptop.readAt], [['plan', 'ops'], 'doesn’t answer', 1000]);
  const [closed] = takeMachines(first, { channels: [plans], silent: [{ machine: 'laptop', problem: 'x', code: 'not_found', groups: ['ops'] }] }, 2000);
  assert.deepEqual([closed.channels.map(({ name }) => name), closed.why], [['plans'], '']);
  // What is closed, or linked no more, doesn't come back because the other group is silent.
  for (const more of [[], [{ machine: 'laptop', problem: 'x', code: 'not_found', groups: ['ops'] }]]) {
    const [one] = takeMachines(first, { channels: [], silent: [off('laptop'), ...more] }, 2000);
    assert.deepEqual([one.channels.map(({ name }) => name), one.why], [['plans'], 'doesn’t answer']);
  }
});

test('a machine that was asked too often keeps its channels, and says something else', async (t) => {
  const { there, pass, rows, row } = await setup(t);
  there.answer = { channels: [nightly], silent: [off('laptop', { problem: 'laptop refuses it: too many requests', code: 'machine_limited' })] };
  await pass(60);
  assert.match(rows()[0], /^⇄laptop can’t be listed now · as of /);
  assert.deepEqual(rows().slice(1, 3), ['#web', '#plans']);
  assert.equal(row('laptop').title, 'laptop refuses it: too many requests');
});

test('a channel there opens, with a thread beside it that can be answered', async (t) => {
  const { root, row, press, texts, said, state, words, there, pass, harness, settle } = await setup(t);
  await press(row('plans'));
  assert.deepEqual(said.at(-1), { tab: 'chat', selection: 'elsewhere', item: plans.id });
  assert.equal(row('plans').getAttribute('aria-current'), 'page');
  const pane = root.querySelector('.chat-channel-pane');
  assert.equal(harness.document.activeElement, pane, 'the focus goes along');
  assert.match(words(pane), /# plans ?in web.*On laptop, another machine\..*What comes next/);
  assert.deepEqual(texts('.chat-channel-pane'), ['Hello', 'Which day?']);
  assert.equal(pane.querySelectorAll('img, a, [data-card], .chat-dot, .chat-composer').length, 0, 'no card, no presence, no field');
  assert.deepEqual([...pane.querySelectorAll('.chat-post-tools button')].map((one) => one.getAttribute('aria-label')), ['Thread'], 'and nothing else that a post could do');

  await press(pane.querySelector('.chat-thread-chip'));
  const both = `po_12ab34cd56ef~${plans.id}`;
  assert.equal(said.at(-1).item, both);
  assert.equal(root.querySelector('.chat-tab').dataset.view, 'thread');
  assert.deepEqual(texts('.chat-thread-pane'), ['Which day?', 'Tuesday']);
  assert.equal(root.querySelectorAll('.chat-outside').length, 1, 'said once');
  assert.ok(root.querySelector('.chat-thread-pane .chat-composer'));
  const reads = { ...there.reads };
  await pass(20);
  assert.deepEqual(there.reads, { channel: reads.channel + 2, thread: reads.thread + 2 });

  // In a narrow window the thread covers the channel: it says where it is, and only it is read.
  await harness.act(() => { state.narrow.value = true; });
  assert.ok(root.querySelector('.chat-thread-pane .chat-outside'));
  const { channel: before } = there.reads;
  await pass(20);
  assert.equal(there.reads.channel, before);
  await harness.act(() => { state.narrow.value = false; });

  await harness.act(() => root.querySelector('.chat-thread-pane').dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: 'Escape' })));
  await settle();
  assert.equal(root.querySelector('.chat-thread-pane'), null);
  assert.equal(said.at(-1).item, plans.id);
  assert.deepEqual(texts('.chat-channel-pane'), ['Hello', 'Which day?']);
});

test('an address with both opens both', async (t) => {
  const { texts, said } = await setup(t, { item: `po_12ab34cd56ef~${plans.id}` });
  assert.deepEqual(texts('.chat-channel-pane'), ['Hello', 'Which day?']);
  assert.deepEqual(texts('.chat-thread-pane'), ['Which day?', 'Tuesday']);
  assert.deepEqual(said, []);
});

test('a channel of a machine that is off says so, and what was read stays', async (t) => {
  const { root, row, press, there, texts, pass, words } = await setup(t);
  there.away = true;
  await press(row('nightly'));
  assert.equal(words(root.querySelector('.chat-channel-pane .chat-title')), '# nightly', 'its name is known from the list');
  assert.match(words(root.querySelector('.chat-silent')), /^rig doesn’t answer\. ?Try again$/);
  there.away = false;
  await press(row('plans'));
  there.away = true;
  await pass(10);
  assert.match(root.querySelector('.chat-silent').textContent, /laptop doesn’t answer\. This is from/);
  assert.deepEqual(texts('.chat-channel-pane'), ['Hello', 'Which day?']);
});

test('on the phone a channel is a screen, a tap opens its thread, and back leads to it', async (t) => {
  const { root, row, press, phonePage, said, texts, harness, settle } = await setup(t, { phone: true });
  await press(row('plans'));
  assert.deepEqual([phonePage.value.title, phonePage.value.sub], ['# plans', 'web · laptop']);
  await press(root.querySelectorAll('.chat-post')[1].querySelector('.chat-text'));
  assert.equal(said.at(-1).item, `po_12ab34cd56ef~${plans.id}`);
  assert.equal(phonePage.value.title, 'Which day?');
  await harness.act(() => phonePage.value.onBack());
  await settle();
  assert.equal(phonePage.value.title, '# plans');
  assert.deepEqual(texts('.chat-channel-pane'), ['Hello', 'Which day?']);
});
