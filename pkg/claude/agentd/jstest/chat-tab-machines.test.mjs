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
  const there = { away: false, asked: 0, answer: { channels: [web, plans, nightly], silent: [] }, reads: { channel: 0, thread: 0 }, waits: [], texts: {}, textsAsked: 0, seen: [], dropped: [], muted: {}, muting: [], sent: [], met: [], next: 4, filters: [], signals: [], can: undefined,
    posts: [post('po_000000000001@laptop', 1, 'Hello'), post(T, 2, 'Which day?', { state: { thread: T, replies: 1, version: 2 } })] };
  // Two on a page. The texts come only when the machines are asked.
  there.page = (after, read) => {
    const from = after ? there.waits.findIndex((one) => one.post === after) + 1 : 0;
    const rows = there.waits.slice(from, from + 2).map((one) => ({ ...one, ...(read ? there.texts[one.post] : {}) }));
    const more = Math.max(0, there.waits.length - from - 2);
    return { rows, more, next: more ? rows.at(-1).post : '' };
  };
  const read = (what) => { there.reads[what] += 1; if (there.away) throw Object.assign(new Error("laptop doesn't answer"), { status: 424, code: 'peer_unreachable' }); };
  const api = {
    channels: async (along, onRest) => { onRest({ groups: [], threads: there.muted.threads || [], machines: there.muted.machines || [], totals: {} }); return []; },
    mute: async (what) => { there.muting.push(what); }, unmute: async (what) => { there.muting.push({ off: what }); },
    channelsThere: async () => { there.asked += 1; if (there.answer instanceof Error) throw there.answer; return there.answer; },
    waiting: async () => ({ rows: [], more: false, there: there.page('', false) }),
    waitingThere: async (after = '') => { there.textsAsked += 1; const answer = there.page(after, true); await there.hold; return answer; },
    seenThere: async (posts) => { there.seen.push(posts); },
    dropThere: async (id) => { if (there.refuse) throw there.refuse; there.dropped.push(id); there.waits = there.waits.filter((one) => one.post !== id); },
    mailboxes: async () => ({ limit: 100, mailboxes: [] }),
    history: async (id, part, filter = {}, signal = undefined) => {
      read('channel');
      there.filters.push(filter);
      there.signals.push(signal);
      const refused = there.refuseRead?.(filter);
      if (refused) throw Object.assign(new Error('refused'), refused);
      const fit = there.posts.filter((one) => !filter.q || one.body.includes(filter.q));
      return { channel: id === plans.id ? plans : nightly, posts: id === plans.id ? fit : [], more: false, can: there.can, ...(Object.keys(filter).length ? { filter: { matched: fit.length, total: there.posts.length } } : {}) };
    },
    thread: async (id) => { read('thread'); return { channel: plans, first: there.posts.find((one) => one.id === id), posts: id === T ? [post('po_000000000003@laptop', 3, 'Tuesday', { thread: T })] : [], more: false }; },
    post: async (draft) => { there.sent.push(draft); if (there.refuse) throw there.refuse; return { id: 'po_000000000009@laptop', channel_id: plans.id, seq: there.next, unresolved: there.unresolved }; },
    membersThere: async (address) => { there.met.push(address); return [{ id: bob.author, name: bob.author_name }, { id: 'agt_0c0c@laptop', name: 'big carl@laptop' }, { id: 'operator@laptop', name: 'operator@laptop' }]; },
  };
  let time = Date.parse(at(30));
  let ticks = [];
  const said = [];
  const notes = [];
  // The page has a copy of what is stored, and null takes a field away.
  const copy = { ...stored };
  const merged = (raw, patch) => JSON.stringify(Object.fromEntries(Object.entries({ ...JSON.parse(raw || '{}'), ...patch }).filter(([, value]) => value !== null)));
  const prefs = { getItem: (key) => copy[key] ?? null, setItem: (key, value) => { stored[key] = value; copy[key] = value; },
    mergeItem: (key, patch) => { stored[key] = merged(stored[key], patch); copy[key] = merged(copy[key], patch); },
    refreshItem: async (key) => { const more = copy[key] !== stored[key]; copy[key] = stored[key]; return more; } };
  const kept = {};
  const state = createChatState({ api, home: phone, prefs, closedIn: { get: (id) => kept[id] || '', set: (id, item) => { kept[id] = item; } }, now: () => time, live: { isOpen: () => true, start() {}, stop() {} },
    timers: { setTimeout: (run) => ticks.push(run), clearTimeout: () => { ticks = []; } }, announce: (location) => said.push(location) });
  const actions = createChatActions({ api, state, notify: (text) => notes.push(text), takesFiles: true });
  const snapshot = harness.signals.signal({ chat: { waiting: 0 }, groups: [], agents: [] });
  const settle = () => harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); });
  const { PhoneSheetHost } = await harness.importDashboardModule('js/phone-sheet.js');
  const { container: root, unmount } = await harness.mount(harness.html`<div><${phone ? PhoneChat : ChatTab} state=${state} snapshot=${snapshot} actions=${actions} prefs=${prefs} />${phone && harness.html`<${PhoneSheetHost} />`}</div>`);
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
  return { harness, root, state, actions, there, pass, press, rows, row, words, texts, settle, said, notes, stored, phonePage, unmount };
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
  assert.equal(pane.querySelectorAll('img, a, [data-card], .chat-dot').length, 0, 'no card, no presence');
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

const write = async ({ harness, settle }, box, text) => {
  await harness.act(() => {
    box.value = text;
    box.setSelectionRange = (from, to) => { box.selectionStart = from; box.selectionEnd = to; };
    box.setSelectionRange(text.length, text.length);
    box.dispatchEvent(new harness.window.Event('input', { bubbles: true }));
  });
  await settle();
};

test('in a channel there one posts, names and asks those who are there', async (t) => {
  for (const phone of [false, true]) {
    const view = await setup(t, { phone });
    const { root, row, press, there, words, notes, harness, unmount } = view;
    await press(row('plans'));
    assert.deepEqual(there.met, [plans.address]);
    const pane = root.querySelector('.chat-channel-pane');
    const box = pane.querySelector('.chat-composer textarea');
    assert.equal(box.getAttribute('placeholder'), 'Post in # plans on laptop');
    const names = () => [...pane.querySelectorAll('.chat-composer [role="option"]')].map(words);
    await write(view, box, 'Hi @');
    assert.deepEqual(names().map((name) => name.replace(/ ?agt_.*/, '')), ['bob@laptop', 'big carl@laptop', 'operator@laptop'], 'who wrote comes first, and nobody can name everybody at once');
    await write(view, box, 'Hi @bi');
    await harness.act(() => box.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: 'Enter' })));
    assert.equal(box.value.trim(), 'Hi @agt_0c0c@laptop', 'a name with a space goes by its id');

    await press([...pane.querySelectorAll('.chat-composer button')].find((one) => words(one) === '? Ask'));
    const who = pane.querySelector('.chat-ask input');
    await harness.act(() => who.dispatchEvent(new harness.window.Event('focus', { bubbles: true })));
    await harness.input(who, 'bob');
    const option = [...root.querySelectorAll('.chat-ask [role="option"]')].find((one) => words(one).startsWith('bob@laptop'));
    assert.ok(option);
    assert.equal(option.querySelector('.online, .offline'), null, 'nothing is known of who is online there');
    await harness.act(() => { option.dispatchEvent(new harness.window.Event('mousedown', { bubbles: true, cancelable: true })); option.click(); });
    there.unresolved = ['@agt_0c0c'];
    await press(pane.querySelector('.chat-send'));
    assert.deepEqual(there.sent.map(({ channel: to, thread, body, ask, files }) => [to, thread, body, ask, files]), [[plans.id, '', 'Hi @agt_0c0c@laptop', bob.author, undefined]]);
    assert.match(notes[0], /nobody was reached as @agt_0c0c: no such name on laptop/);
    there.refuse = Object.assign(new Error('x'), { status: 424, code: 'peer_unreachable' });
    await write(view, box, 'Again');
    await press(pane.querySelector('.chat-send'));
    assert.match(words(pane.querySelector('.chat-composer .ui-error')), /laptop didn’t answer, so your post may have arrived or not.*only once/);
    await unmount();
  }
});

test('a channel there is bold for what was not seen, and a folded machine too', async (t) => {
  for (const phone of [false, true]) {
    const stored = {};
    const { root, row, rows, press, there, pass, harness, state, unmount } = await setup(t, { phone, stored });
    const bold = () => rows().filter((name) => row(name.replace(/ .*/, ''))?.closest(phone ? '.phone-chat-new' : '.chat-channel-new'));
    const last = (seq) => { there.answer = { channels: [web, { ...plans, last_seq: seq }, nightly], silent: [] }; };
    assert.deepEqual(bold(), [], 'all that is there at first sight counts as seen');
    last(3);
    await pass(60);
    assert.deepEqual(bold(), ['#plans']);
    await press(row('laptop'));
    assert.deepEqual(bold(), ['⇄laptop']);
    await press(row('laptop'));

    // Opening it is seeing it, and what comes while it is open is seen.
    there.posts.push(post('po_000000000003@laptop', 3, 'News'));
    await press(row('plans'));
    assert.equal(JSON.parse(stored['tclaude.dash.chat.machines.seen'])[plans.id], 3);
    if (phone) await harness.act(() => state.show({ page: 'list' }));
    assert.deepEqual(bold(), []);

    // One's own post, with nothing new before it, is seen; one after something new says nothing.
    const send = (seq) => { there.next = seq; return harness.act(() => state.elsewhere.send({ thread: T, body: 'x' })); };
    await harness.act(() => state.show({ page: 'waiting' }));
    await send(4);
    last(4);
    await pass(60);
    assert.deepEqual(bold(), []);
    await send(6);
    last(6);
    await pass(60);
    if (phone) await harness.act(() => state.show({ page: 'list' }));
    assert.deepEqual(bold(), ['#plans']);
    // Another browser saw it.
    stored['tclaude.dash.chat.machines.seen'] = JSON.stringify({ ...JSON.parse(stored['tclaude.dash.chat.machines.seen']), [plans.id]: 6 });
    await pass(60);
    assert.deepEqual(bold(), []);

    // It saw more, and this page doesn't know: what is seen here takes nothing back.
    const KEY = 'tclaude.dash.chat.machines.seen';
    const know = (seq) => { stored[KEY] = JSON.stringify({ ...JSON.parse(stored[KEY]), [plans.id]: seq }); };
    know(10);
    await harness.act(() => state.machines.seePosts(plans.id, [7]));
    assert.equal(JSON.parse(stored[KEY])[plans.id], 10);
    // A number that is none is not taken, and nothing waits for ever.
    know(2 ** 53);
    await pass(60);
    await harness.act(() => state.machines.seePosts(plans.id, [2 ** 53]));
    await harness.act(() => state.machines.see(plans.id, 2 ** 60));
    assert.equal(JSON.parse(stored[KEY])[plans.id], 2 ** 53);

    // What a machine doesn't have any more is forgotten, unless it didn't say all.
    there.answer = { channels: [web], silent: [off('rig')] };
    await pass(60);
    assert.deepEqual(Object.keys(JSON.parse(stored[KEY])).sort(), [web.id, nightly.id].sort());
    assert.ok(root);
    await unmount();
  }
});

test('the field over the list finds the channels there', async (t) => {
  for (const phone of [false, true]) {
    const { harness, root, settle, words, said, press, unmount } = await setup(t, { phone });
    await harness.input(root.querySelector('input[name="chat-jump"]'), 'plan');
    await settle();
    const [found] = root.querySelectorAll(phone ? '.phone-chat-list .phone-chat-row' : '.chat-found .chat-channel');
    assert.match(words(found), /plans.*on laptop · web/);
    if (phone) {
      // Held, it has no card: that would be of a channel here.
      await harness.act(() => found.dispatchEvent(Object.assign(new harness.window.Event('pointerdown', { bubbles: true, cancelable: true }), { button: 0, pointerId: 1, clientX: 5, clientY: 5 })));
      assert.doesNotMatch(found.className, /phone-holding/);
    }
    await press(found);
    assert.equal(said.at(-1).item, plans.id);
    await unmount();
  }
});

const waits = (id, why, extra = {}) => ({ why, machine: 'laptop', channel_id: plans.id, channel: plans.id, thread: T, post: `po_${id}@laptop`, created_at: at(20), ...extra });

test('what is for the operator there has its number in the list, till it was in view', async (t) => {
  for (const phone of [false, true]) {
    const { harness, root, state, there, row, words, press, pass, settle, unmount } = await setup(t, { phone });
    const set = (counts) => harness.act(() => state.setThere(counts));
    const number = (name) => row(name).querySelector('.ui-badge-warn')?.textContent || '';
    await set({ [plans.id]: 2 });
    assert.equal(number('plans'), '2');
    assert.equal(number('nightly'), '');
    await press(row('laptop'));
    assert.equal(number('laptop'), '2', 'folded, the machine has it');
    await press(row('laptop'));
    assert.deepEqual(there.seen, []);

    await press(row('plans'));
    await pass(4);
    assert.deepEqual(there.seen, [['po_000000000001@laptop', T]]);
    await pass(30);
    assert.equal(there.seen.length, 1, 'a question stays, and the same is not said again');
    there.posts = [...there.posts, post('po_000000000007@laptop', 4, '@operator look')];
    await pass(20);
    assert.equal(there.seen.length, 2);
    assert.ok(there.seen[1].includes('po_000000000007@laptop'));
    await set({});
    assert.ok(words(root));
    await settle();
    await unmount();
  }
});

test('Waiting for you has what other machines ask, with texts that the page asks for by itself', async (t) => {
  for (const phone of [false, true]) {
    const { harness, root, state, there, press, pass, words, said, settle, unmount } = await setup(t, { phone });
    const lines = () => [...root.querySelectorAll('.chat-waiting-there')].map(words);
    const open = async (page) => { await harness.act(() => state.show({ page })); await settle(); };
    await open('waiting');
    await pass(80);
    assert.equal(there.textsAsked, 0, 'nothing waits there, so no machine is asked');
    assert.match(words(root.querySelector('.chat-waiting')), /^Nothing waits for you/);

    there.waits = [waits('0000000000a1', 'asked'), waits('0000000000a2', 'named'), waits('0000000000a3', 'thread')];
    there.texts = { 'po_0000000000a1@laptop': { author_name: 'bob@laptop', body: '**Which day?**\nTuesday or Friday', channel: 'ch:web/plans@laptop' }, 'po_0000000000a2@laptop': { problem: 'laptop doesn’t answer', code: 'peer_unreachable' } };
    await harness.act(() => state.refresh());
    await settle();
    assert.equal(there.textsAsked, 1);
    assert.doesNotMatch(words(root.querySelector('.chat-waiting')), /Nothing waits/);
    assert.match(lines()[0], /^BLWhich day\?bob@laptop asks you · # web\/plans on laptop · /);
    assert.match(lines()[1], /A post for youon laptop · .*laptop doesn’t answer/);
    assert.equal(lines().length, 2);

    // The plain refresh asks no machine, and what was read stays.
    await harness.act(() => state.refresh());
    await settle();
    assert.equal(there.textsAsked, 1);
    assert.match(lines()[0], /Which day\?/);

    await press([...root.querySelectorAll('.chat-waiting button')].find((one) => words(one) === 'Show 1 more'));
    assert.equal(lines().length, 3);
    await harness.act(() => state.refresh());
    await settle();
    assert.equal(lines().length, 3, 'the second page stays');
    const asked = there.textsAsked;
    await pass(18);
    assert.equal(there.textsAsked, asked);
    await pass(6);
    assert.equal(there.textsAsked, asked + 2, 'one has no text yet: both pages again');

    const remove = root.querySelector('.chat-waiting-there .chat-waiting-remove');
    assert.equal(remove.title, 'Remove here. The question stays open on laptop.');
    await press(remove);
    assert.deepEqual(there.dropped, ['po_0000000000a1@laptop']);
    assert.equal(lines().length, 2);

    await press(root.querySelector('.chat-waiting-there .chat-waiting-open'));
    assert.equal(said.at(-1).item, `po_12ab34cd56ef~${plans.id}`);
    const last = there.textsAsked;
    await pass(120);
    assert.equal(there.textsAsked, last, 'nobody looks at it');
    await unmount();
  }
});

test('an answer that was under way takes nothing back', async (t) => {
  const { harness, root, state, there, press, pass, words, settle } = await setup(t);
  const posts = () => state.waitingThere.view.value.rows.map(({ post: id }) => id.slice(13, 15));
  there.waits = ['b1', 'b2', 'b3', 'b4', 'b5'].map((id) => waits(`0000000000${id}`, 'named'));
  for (const { post: id } of there.waits) there.texts[id] = { author_name: 'bob@laptop', body: `about ${id.slice(13, 15)}` };
  let answer;
  there.hold = new Promise((done) => { answer = done; });
  await harness.act(() => state.show({ page: 'waiting' }));
  await settle();
  assert.equal(there.textsAsked, 1);
  const showMore = () => press([...root.querySelectorAll('.chat-waiting button')].find((one) => words(one).startsWith('Show ')));
  const slow = answer;
  there.hold = null;
  await showMore();
  assert.deepEqual(posts(), ['b1', 'b2', 'b3', 'b4']);
  there.waits.unshift(waits('0000000000b0', 'asked'));
  await harness.act(() => state.refresh());
  await settle();
  assert.deepEqual(posts(), ['b0', 'b1', 'b2', 'b3', 'b4']);
  await harness.act(() => slow());
  await settle();
  assert.deepEqual(posts(), ['b0', 'b1', 'b2', 'b3', 'b4'], 'the first page alone, from before');
  assert.match(words(root.querySelector('.chat-waiting')), /about b1/, 'its texts are taken');
  assert.match(words(root.querySelector('.chat-waiting')), /Show 1 more/);

  // What comes on top asks for no page that the operator didn't.
  await pass(20);
  const asked = there.textsAsked;
  assert.equal(posts().length, 4);
  there.waits.unshift(waits('0000000000a9', 'asked'));
  await harness.act(() => state.refresh());
  await settle();
  await pass(20);
  assert.equal(there.textsAsked, asked + 2);
  assert.equal(posts().length, 4);
});

test('a channel there, a thread and the whole machine can be muted, and say so', async (t) => {
  for (const phone of [false, true]) {
    const { harness, root, state, actions, there, row, words, press, settle, notes, phonePage, unmount } = await setup(t, { phone });
    const button = (text) => [...harness.document.querySelectorAll('button')].filter((one) => words(one) === text || (text === 'For 3 hours' && words(one).startsWith(text))).at(-1);
    // The bell is in the bar on the phone, whose sheet is a host of its own.
    const bell = async () => {
      if (!phone) { await press(root.querySelector('.chat-elsewhere .chat-thread-mute')); return true; }
      return phonePage.value.actions.find(({ key }) => key === 'mute').label;
    };
    await press(row('plans'));
    if (phone) {
      assert.equal(await bell(), 'Mute this channel');
      await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'mute').onClick());
      await press(button('All of laptop'));
      await press(button('For 3 hours'));
      assert.deepEqual(there.muting, [{ machine: 'laptop', for: '3h' }]);
    }
    else {
      await bell();
      const dialog = harness.document.querySelector('#chat-mute');
      assert.match(words(dialog), /This channel.*All of laptop.*The other machine isn’t told/);
      await press(button('For 3 hours'));
      assert.deepEqual(there.muting, [{ channel: plans.id, for: '3h' }]);
      assert.equal(there.asked, 2, 'they are asked at once');
      await bell();
      await press(button('All of laptop'));
      await press(button('For good'));
      assert.deepEqual(there.muting.at(-1), { machine: 'laptop' });
      assert.equal(notes.at(-1), 'All of laptop is muted.');
    }

    there.muted = { machines: [{ machine: 'laptop' }], threads: [{ thread: T, channel: plans.id }] };
    const later = (channel) => ({ ...channel, last_seq: 9, mute: { from: 'machine', machine: 'laptop' } });
    there.answer = { channels: [later(web), later(plans), nightly], silent: [] };
    await harness.act(() => Promise.all([state.refresh(), state.machines.again()]));
    await harness.act(() => state.setThere({ [plans.id]: 1 }));
    await settle();
    for (const name of ['laptop', 'web', 'plans']) assert.equal(row(name).querySelector('.chat-muted-bell') !== null, true, `${name} phone ${phone}`);
    assert.equal(row('rig').querySelector('.chat-muted-bell'), null);
    assert.doesNotMatch(row('web').className, /-new/, 'nothing is new in it');
    assert.equal(row('plans').querySelector('.ui-badge-warn').textContent, '1', 'a question has its number');

    await harness.act(() => state.show({ page: 'elsewhere', item: `po_12ab34cd56ef~${plans.id}` }));
    await settle();
    if (phone) assert.equal(await bell(), 'Muted until you unmute it: change it');
    else {
      const thread = root.querySelector('.chat-thread-pane .chat-thread-mute');
      assert.equal(thread.title, 'Muted until you unmute it');
      await press(thread);
      await press(button('Unmute'));
      assert.deepEqual(there.muting.at(-1), { off: { thread: T } });
      await press(root.querySelector('.chat-channel-pane .chat-thread-mute'));
      await press(button('This channel'));
      await press(button('For good'));
      const own = root.querySelector('.chat-machine');
      await harness.act(() => own.dispatchEvent(new harness.window.Event('contextmenu', { bubbles: true, cancelable: true })));
      assert.match(words(harness.document.querySelector('#chat-mute')), /Mute laptop.*Muted until you unmute it/);
      await press(button('Unmute'));
      assert.deepEqual(there.muting.at(-1), { off: { machine: 'laptop' } });
      // One that is off, and of which the daemon has nothing: what is known here is unmuted.
      there.answer = { channels: [nightly], silent: [{ machine: 'laptop', code: 'peer_unreachable', groups: [web.group, plans.group] }] };
      there.muted = {};
      await harness.act(() => actions.setMute({ kind: 'machine', id: 'laptop', name: 'All of laptop' }, null));
      await settle();
      assert.equal(row('plans').querySelector('.chat-muted-bell'), null);
      assert.equal(notes.at(-1), 'All of laptop is no longer muted.');
    }
    await unmount();
  }
});

test('one that could not be removed stays, and it is said', async (t) => {
  const { harness, root, state, there, press, settle, notes } = await setup(t);
  there.waits = [waits('0000000000a1', 'named')];
  await harness.act(() => state.show({ page: 'waiting' }));
  await settle();
  there.refuse = new Error('No connection');
  await press(root.querySelector('.chat-waiting-remove'));
  assert.deepEqual(notes, ['No connection']);
  assert.equal(root.querySelectorAll('.chat-waiting-there').length, 1);
  assert.equal(root.querySelector('.chat-waiting-remove').disabled, false);
});

test('the number at Waiting for you counts what is for the operator there', async (t) => {
  const harness = await createPreactHarness(t);
  const { waitingCount } = await harness.importDashboardModule('js/chat-tab-model.js');
  assert.equal(waitingCount({ waiting: 1, confirm: 2, there: { [plans.id]: 3, [nightly.id]: 1 } }), 7);
  assert.equal(waitingCount({ waiting: 1 }), 1);
});

test('a channel there is searched and filtered by its machine, where that says that it can', async (t) => {
  for (const phone of [false, true]) {
    const { harness, root, state, there, press, texts, settle, pass, phonePage, unmount } = await setup(t, { phone, item: plans.id });
    harness.window.HTMLInputElement.prototype.select ||= () => {}; // linkedom has none
    const field = () => root.querySelector('.chat-elsewhere .chat-channel-search input');
    const button = (name) => [...root.querySelectorAll('.chat-elsewhere button')].find((one) => one.textContent.trim() === name);
    assert.equal(field(), null, 'an older tclaude there');
    assert.equal(root.querySelector('.chat-elsewhere .chat-search-button'), null);
    there.can = ['search'];
    // Also one that the list doesn't have, as after a link.
    there.answer = { channels: [nightly], silent: [] };
    await harness.act(() => state.show({ page: 'elsewhere', item: nightly.id }));
    await settle();
    await pass(120);
    assert.ok(!state.machines.find(plans.id));
    await harness.act(() => state.show({ page: 'elsewhere', item: plans.id }));
    await settle();
    if (phone) { await harness.act(() => phonePage.value.actions.find(({ key }) => key === 'search').onClick()); await settle(); }
    assert.ok(field(), 'and a newer one');
    const type = async (text) => {
      await harness.act(() => { field().value = text; field().dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
      await harness.act(() => field().dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: 'Enter' })));
      await settle();
    };
    await type('day');
    assert.deepEqual(there.filters.at(-1), { q: 'day' });
    assert.deepEqual(texts('.chat-elsewhere'), ['Which day?']);
    assert.equal(root.querySelector('.chat-elsewhere .chat-search-count').textContent, '1 of 2');
    assert.ok(root.querySelector('.chat-elsewhere .chat-composer'), 'the field to write in stays');
    await pass(10);
    assert.deepEqual(there.filters.at(-1), { q: 'day' }, 'what is read later has the filter too');
    await type('nothing');
    assert.match(root.querySelector('.chat-elsewhere').textContent, /Nothing found with these words\./);
    await type('');
    assert.deepEqual(texts('.chat-elsewhere'), ['Hello', 'Which day?']);
    await press(root.querySelector('.chat-elsewhere .chat-filter-button'));
    assert.ok(button('For you'), 'that machine does not know what is new here');
    await press(button('For you'));
    assert.deepEqual(there.filters.at(-1), { for_me: 1 });
    await harness.act(() => state.elsewhere.setFilter('open=1'));
    await settle();
    assert.deepEqual(there.filters.at(-1), { open: 1 });
    await harness.act(() => state.show({ page: 'elsewhere', item: nightly.id }));
    await settle();
    assert.deepEqual(there.filters.at(-1), {}, 'each channel has its own');
    await harness.act(() => state.show({ page: 'elsewhere', item: plans.id }));
    await settle();
    assert.deepEqual(there.filters.at(-1), { open: 1 }, 'and hidden done threads are remembered');
    await unmount();
  }
});

test('a remembered filter that its machine refuses does not keep a channel there shut', async (t) => {
  for (const phone of [false, true]) {
    const { root, state, there, texts, settle, harness, unmount } = await setup(t, { phone });
    there.can = ['search'];
    await harness.act(() => state.show({ page: 'elsewhere', item: plans.id }));
    await settle();
    await harness.act(() => state.elsewhere.setFilter('open=1'));
    await settle();
    await harness.act(() => state.show({ page: 'list' }));
    there.can = undefined;
    there.refuseRead = (filter) => (filter.open ? { status: 400, code: 'invalid_arg' } : null);
    await harness.act(() => state.show({ page: 'elsewhere', item: plans.id }));
    await settle();
    assert.deepEqual(there.filters.slice(-2), [{ open: 1 }, {}]);
    assert.deepEqual(texts('.chat-elsewhere'), ['Hello', 'Which day?']);
    assert.ok(root.querySelector('.chat-elsewhere .chat-composer'));
    await unmount();
  }
});

test('the filter of a channel there ends when it is left, by any way', async (t) => {
  const { state, there, settle, harness } = await setup(t);
  there.can = ['search'];
  const showing = async (item) => { await harness.act(() => state.show(item ? { page: 'elsewhere', item } : { page: 'threads' })); await settle(); };
  await showing(plans.id);
  assert.ok(state.elsewhere.searches.value);
  await harness.act(() => state.elsewhere.setFilter('q=day'));
  await settle();
  const last = there.signals.at(-1);
  await showing('');
  assert.equal(state.elsewhere.searches.value, null, 'no other page has its search');
  assert.equal(last.aborted, true, 'and nothing is searched there any more');
  await showing(plans.id);
  assert.deepEqual(there.filters.at(-1), {});
});

test('a search there that comes too often at once is tried again soon, and the one before it ends', async (t) => {
  const { state, there, settle, pass, texts, harness } = await setup(t);
  there.can = ['search'];
  await harness.act(() => state.show({ page: 'elsewhere', item: plans.id }));
  await settle();
  const before = there.signals.at(-1);
  there.refuseRead = () => ({ status: 429, code: 'machine_limited' });
  await harness.act(() => state.elsewhere.setFilter('q=day'));
  await settle();
  assert.equal(before.aborted, true);
  there.refuseRead = null;
  await pass(4);
  assert.deepEqual(texts('.chat-elsewhere'), ['Which day?']);
});

test('what a search there leaves out is not noted as seen, and a post in one channel leaves the filter of another', async (t) => {
  const { state, there, settle, pass, harness } = await setup(t);
  there.can = ['search'];
  const seen = [];
  const { see, seePosts } = state.machines;
  Object.assign(state.machines, { see: (...of) => { seen.push(['see', ...of]); see(...of); }, seePosts: (...of) => { seen.push(['seePosts', ...of]); seePosts(...of); } });
  await harness.act(() => state.show({ page: 'elsewhere', item: plans.id }));
  await settle();
  await harness.act(() => state.elsewhere.setFilter('q=day'));
  await settle();
  seen.length = 0;
  there.posts = [...there.posts, post('po_000000000007@laptop', 7, 'something else')];
  await pass(10);
  assert.ok(seen.length);
  assert.deepEqual([...new Set(seen.map(([what]) => what))], ['seePosts']);
  await harness.act(() => state.elsewhere.send({ channel: nightly.id, body: 'late' }));
  assert.equal(state.elsewhere.filter.value, 'q=day');
  await harness.act(() => state.elsewhere.send({ channel: plans.id, body: 'here' }));
  assert.equal(state.elsewhere.filter.value, '');
});

test('machines that do not answer can be left out of the list, and come back by themselves', async (t) => {
  for (const phone of [false, true]) {
    const { there, pass, rows, press, root, state, harness, settle, stored, unmount } = await setup(t, { phone });
    const button = () => root.querySelector('[aria-label="Show all machines"]');
    const line = () => [...root.querySelectorAll('.chat-away')].at(-1)?.textContent;
    const names = () => rows().filter((row) => row.startsWith('⇄')).map((row) => /^⇄(laptop|rig)/.exec(row)[1]);
    assert.equal(button().getAttribute('aria-pressed'), 'true');
    assert.equal(line(), undefined, 'all answer');
    await press(button());
    assert.deepEqual(names(), ['laptop', 'rig']);

    there.answer = { channels: [nightly], silent: [off('laptop')] };
    await pass(60);
    assert.deepEqual(names(), ['laptop', 'rig'], 'one missed reading does not take it out');
    await pass(60);
    assert.deepEqual(names(), ['rig'], `phone ${phone}`);
    assert.equal(line(), '1 more, doesn’t answer · Show');
    await harness.act(() => state.setThere({ [plans.id]: 1 }));
    assert.deepEqual(names(), ['laptop', 'rig'], 'something there is for the operator');
    await harness.act(() => state.setThere({}));
    assert.deepEqual(names(), ['rig']);
    if (!phone) {
      await harness.act(() => state.show({ page: 'elsewhere', item: T }));
      await settle();
      assert.deepEqual(names(), ['laptop', 'rig'], 'a thread there is open');
      await harness.act(() => state.show({ page: 'list' }));
      await settle();
    }

    // Too old, or something else to do there: it stays.
    there.answer = { channels: [], silent: [off('laptop'), { ...off('rig'), code: 'not_found', problem: 'opens nothing' }] };
    await pass(60);
    assert.deepEqual(names(), ['rig']);
    there.answer = { channels: [], silent: [off('laptop'), off('rig')] };
    await pass(120);
    assert.deepEqual(names(), []);
    assert.equal(line(), '2 more, don’t answer · Show');
    assert.equal(button().getAttribute('aria-pressed'), 'false', 'the way back stays');
    await press([...root.querySelectorAll('.chat-away button')].at(-1));
    assert.deepEqual(names(), ['laptop', 'rig']);
    assert.equal(line(), '2 that don’t answer · Hide');
    await press(button());
    there.answer = { channels: [web, plans], silent: [off('rig')] };
    await pass(60);
    assert.deepEqual(names(), ['laptop']);
    await unmount();
    const again = await setup(t, { phone, stored });
    assert.equal(again.root.querySelector('[aria-label="Show all machines"]').getAttribute('aria-pressed'), 'false', 'it is remembered');
    assert.equal(again.root.querySelector('.chat-all-groups[aria-label="Show all groups"]')?.getAttribute('aria-pressed') ?? 'true', 'true', 'on its own');
    await again.unmount();
  }
});

test('a machine that never answered this page is left out at once', async (t) => {
  const harness = await createPreactHarness(t);
  const { takeMachines, listedMachines } = await harness.importDashboardModule('js/chat-tab-machines.js');
  const first = takeMachines([], { channels: [web], silent: [off('rig'), off('laptop')] }, 0);
  assert.deepEqual(listedMachines(first, { answeringOnly: true }).silent, ['rig'], 'laptop answered for one of its groups');
});
