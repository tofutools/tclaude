// Threads that the operator muted: how they look in their channel, what hides them, and the
// message as they come back.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const at = (minute) => new Date(2026, 5, 16, 10, minute).toISOString();
const later = () => { const day = new Date(); day.setDate(day.getDate() + 1); day.setHours(8, 0, 0, 0); return day.toISOString(); };
const post = (seq, extra = {}) => ({ id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`, created_at: at(seq), ...extra });
const long = Array.from({ length: 6 }, (_, line) => `line ${line + 1}`).join('\n');

function keptPrefs(kept = new Map()) {
  const parse = (key) => JSON.parse(kept.get(key) || '{}');
  return { kept, getItem: (key) => kept.get(key) ?? null, setItem: (key, value) => kept.set(key, String(value)), removeItem: (key) => kept.delete(key), watch: () => () => {}, refreshAll: async () => true,
    mergeItem: (key, patch) => kept.set(key, JSON.stringify(Object.fromEntries(Object.entries({ ...parse(key), ...patch }).filter(([, value]) => value !== null)))) };
}

async function setup(t, { posts, mutes, prefs = keptPrefs(), phone = false }) {
  const harness = await createPreactHarness(t);
  const [island, { createChatState }, { createChatActions }, { loadMarkdownParser }] = await Promise.all([phone ? 'phone-chat-island' : 'chat-tab-island', 'chat-tab-state', 'chat-tab-actions', 'markdown-model'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  await loadMarkdownParser();
  const channel = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', version: 9, last_seq: posts.at(-1).seq, read_seq: 99 };
  const has = { mutes };
  const api = {
    channels: async (_along, onRest) => { onRest({ groups: [], threads: has.mutes, machines: [], totals: {} }); return [channel]; },
    history: async () => ({ channel, posts, more: false }), thread: async (id) => ({ channel, first: posts.find((one) => one.id === id), posts: [], more: false }),
    waiting: async () => ({ rows: [], more: false }), members: async () => ({ members: [] }), read: async () => channel,
    mailboxes: async () => ({ limit: 100, mailboxes: [] }), wakes: async () => ({ wakes: [] }),
  };
  const state = createChatState({ api, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} }, announce() {} });
  const actions = { ...createChatActions({ api, state, notify() {}, confirm: async () => true }), copyLink() {} };
  const snapshot = harness.signals.signal({ chat: { waiting: 0 }, groups: [{ name: 'web', members: [] }], agents: [] });
  const { container: root } = await harness.mount(harness.html`<${phone ? island.PhoneChat : island.ChatTab} state=${state} snapshot=${snapshot} actions=${actions} prefs=${prefs} />`);
  const act = async (run) => { await harness.act(run); await harness.act(async () => { for (let i = 0; i < 80; i += 1) await Promise.resolve(); }); };
  await act(() => state.setShown(true));
  await act(() => state.show({ channel: 'ch_1' }));
  const row = (seq) => root.querySelector(`.chat-channel-pane article[data-post="po_${seq}"]`);
  return { harness, root, state, prefs, has, act, row, click: (element) => act(() => element.click()) };
}

const three = [post(1, { state: { thread: 'po_1', replies: 3, version: 1 } }), post(2), post(3, { body: long }), post(4)];

test('a muted thread is dimmer and says until when, also after a post of the same author', async (t) => {
  const h = await setup(t, { posts: three, mutes: [{ thread: 'po_1', until: later() }, { thread: 'po_3' }] });
  assert.match(h.row(1).querySelector('.chat-post-head .chat-post-mute').textContent, /^until tomorrow /);
  assert.equal(h.row(1).querySelector('.chat-thread-chip').nextElementSibling.className, 'chat-post-mute', 'after the replies');
  assert.equal(h.row(3).querySelector('.chat-post-head .chat-post-mute').textContent, 'muted▾');
  assert.deepEqual([1, 2, 3, 4].map((seq) => h.row(seq).classList.contains('chat-post-muted')), [true, false, true, false]);
  assert.ok(h.row(4).querySelector('.chat-post-head'), 'what follows it has a name of its own');
  h.has.mutes = [{ thread: 'po_3' }];
  await h.act(() => h.state.refresh());
  assert.equal(h.row(1).querySelector('.chat-post-mute'), null, 'at once as the mute is over');
});

test('it becomes one line and back by hand, in every browser, and a long text keeps its own arrow', async (t) => {
  const prefs = keptPrefs();
  const h = await setup(t, { posts: three, mutes: [{ thread: 'po_3', until: later() }], prefs });
  await h.click(h.row(3).querySelector('.chat-short'));
  assert.ok(h.row(3).querySelector('.chat-text-cut'), 'three lines of the text');
  assert.ok(h.row(3).querySelector('.chat-post-mute'), 'still muted, and no line');
  await h.click(h.row(3).querySelector('.chat-post-mute'));
  assert.ok(h.row(3).classList.contains('chat-post-mutedline'));
  assert.match(h.row(3).querySelector('.chat-folded-mark').textContent, /^until tomorrow /);
  assert.equal(h.harness.document.activeElement, h.row(3).querySelector('.chat-folded-line'), 'the focus stays with it');
  assert.deepEqual(Object.keys(JSON.parse(prefs.kept.get('tclaude.dash.chat.shortposts'))).sort(), ['muted:po_3', 'po_3']);
  await h.click(h.row(3).querySelector('.chat-folded-line'));
  assert.equal(h.row(3).classList.contains('chat-post-mutedline'), false);
  await h.click(h.row(3).querySelector('.chat-short'));
  assert.equal(h.row(3).querySelector('.chat-text-cut'), null, 'all of it can be read');
});

test('another browser shows it as one line too', async (t) => {
  const kept = new Map([['tclaude.dash.chat.shortposts', JSON.stringify({ 'muted:po_3': Date.now() })]]);
  const h = await setup(t, { posts: three, mutes: [{ thread: 'po_3' }], prefs: keptPrefs(kept) });
  assert.ok(h.row(3).classList.contains('chat-post-mutedline'));
});

test('the phone shows the same', async (t) => {
  const h = await setup(t, { posts: three, mutes: [{ thread: 'po_1' }], phone: true });
  assert.equal(h.row(1).querySelector('.chat-post-mute').textContent, 'muted▾');
  await h.click(h.row(1).querySelector('.chat-post-mute'));
  assert.ok(h.row(1).classList.contains('chat-post-mutedline'));
});

test('the times come first, Monday only when it is not tomorrow', async (t) => {
  const { timesOf } = await (await createPreactHarness(t)).importDashboardModule('js/chat-tab-mute.js');
  const labels = (day) => timesOf(new Date(2026, 11, day, 15).getTime()).map(({ label }) => label);
  assert.deepEqual(labels(30), ['For 3 hours', 'Tomorrow', 'Monday'], 'a Wednesday');
  assert.deepEqual(labels(27), ['For 3 hours', 'Tomorrow'], 'a Sunday');
  assert.deepEqual(timesOf(new Date(2026, 11, 28, 6).getTime())[2].at, new Date(2027, 0, 4, 8).toISOString(), 'on a Monday the next one');
});

test('the filter of the channel hides what is muted until later, and is remembered', async (t) => {
  const { createClosed, filterParams, filterItem, readFilter } = await (await createPreactHarness(t)).importDashboardModule('js/chat-tab-filter.js');
  assert.deepEqual(filterParams('later=1'), { not_muted_until: 1 });
  const closed = createClosed(keptPrefs());
  for (const item of ['later=1', 'open=1&later=1', filterItem({ ...readFilter('later=1'), done: 7 }), 'open=1', '']) {
    closed.set('ch_1', item);
    assert.equal(closed.get('ch_1'), item);
  }
});

test('the threads list leaves out what is muted until later, with a number, and says what was muted meanwhile', async (t) => {
  const harness = await createPreactHarness(t);
  const { createThreadList, ThreadsPane } = await harness.importDashboardModule('js/chat-tab-threads.js');
  const { MutesContext } = await harness.importDashboardModule('js/chat-tab-mute.js');
  const asked = [];
  const row = (id) => ({ thread: id, replies: 1, at: at(1), channel: { id: 'ch_1', kind: 'topic', group: 'web', name: 'ui' }, first: { id, author: 'agt_a', author_name: 'ann', body: `thread ${id}`, created_at: at(0) } });
  let rows = [row('po_a'), row('po_b')];
  const threads = createThreadList({ api: { threads: async (what) => { asked.push(what); return { rows: what.state === 'done' ? [] : rows, more: false, next: '', muted: { until: 2, for_good: 1 } }; } } });
  const mutes = harness.signals.signal([{ thread: 'po_b' }]);
  const wanted = [];
  const View = () => harness.html`<${MutesContext.Provider} value=${mutes.value}><${ThreadsPane} threads=${threads} channels=${[]} places=${[]} onShow=${(item) => wanted.push(item)} onOpen=${() => {}} /><//>`;
  const { container } = await harness.mount(harness.html`<${View} />`);
  const act = async (run) => harness.act(async () => { await run(); for (let i = 0; i < 40; i += 1) await Promise.resolve(); });
  await act(() => threads.open(''));
  const button = (text) => [...container.querySelectorAll('button')].find((one) => one.textContent.startsWith(text));
  assert.equal(button('Muted until later').textContent, 'Muted until later (2)');
  assert.equal(button('Muted until later').getAttribute('aria-pressed'), 'false');
  assert.equal(button('Hide muted for good').textContent, 'Hide muted for good (1)');
  assert.equal(container.querySelector('[data-thread="po_b"] .chat-post-mute').textContent, 'muted');
  await act(() => button('Muted until later').click());
  await act(() => button('Hide muted for good').click());
  assert.deepEqual(wanted, ['later=1', 'nogood=1']);
  rows = [row('po_b')];
  mutes.value = [{ thread: 'po_b' }, { thread: 'po_a', until: later() }];
  await act(() => threads.check());
  assert.match(container.querySelector('[data-thread="po_a"]').textContent, /until tomorrow/);
  assert.doesNotMatch(container.textContent, /no longer here/);
  await act(() => threads.open('later=1&nogood=1'));
  assert.deepEqual([asked.at(-1).later, asked.at(-1).noGood], [true, true]);
});

test('questions in what is muted until later are one line, and what is back one message', async (t) => {
  const harness = await createPreactHarness(t);
  const { WaitingPane } = await harness.importDashboardModule('js/chat-tab-waiting.js');
  const { waitingCount } = await harness.importDashboardModule('js/chat-tab-model.js');
  assert.equal(waitingCount({ waiting: 1, back: 1 }), 2);
  const channel = { id: 'ch_1', kind: 'topic', group: 'web', name: 'ui' };
  const asks = (id, more = {}) => ({ thread: id, channel, updated_at: at(1), waits_for: { id: 'operator' }, first: { id, author: 'agt_a', author_name: 'ann', body: `question ${id}`, created_at: at(1) }, ...more });
  const soon = later();
  const after = new Date(Date.parse(soon) + 86_400_000).toISOString();
  const back = { more: 12, last: 9, rows: [
    { id: 9, thread: 'po_1', channel_id: 'ch_1', channel: 'ch:web/ui', name: 'The plan', new: 3, questions: 1 }, { id: 8, thread: 'po_2', channel_id: 'ch_1', channel: 'ch:web/ui', name: 'Quiet', new: 0 },
    { id: 7, machine: 'bob' }, { id: 6, group: 'shop', new: 1 }, { id: 5, thread: 'po_3@bob', channel_id: 'ch_2@bob', channel: 'ch:web/plans@bob' }] };
  const seen = [];
  const muted = [];
  const shown = [];
  const waiting = { phase: 'ready', rows: [asks('now'), asks('two', { muted_until: after }), asks('one', { muted_until: soon })], confirm: [], back };
  const { container } = await harness.mount(harness.html`<${WaitingPane} waiting=${waiting} actions=${{ backSeen: async (what) => { seen.push(what); } }} onMute=${(of) => muted.push(of)} onShow=${(where) => shown.push(where)} onOpen=${() => {}} />`);
  const line = container.querySelector('.chat-waiting-muted > button');
  assert.match(line.textContent, /^2 in threads muted until later · next: tomorrow /);
  assert.doesNotMatch(container.textContent, /question one/);
  await harness.act(() => line.click());
  assert.match(container.textContent, /question one/);
  const message = container.querySelector('.chat-return');
  const facts = [...message.querySelectorAll('li')].map((one) => one.querySelector('.chat-waiting-facts')?.textContent || '');
  assert.deepEqual(facts, ['3 new · 1 question to you · # web/ui', 'nothing new · # web/ui', '', '1 new', '# web/plans@bob']);
  assert.match(message.textContent, /Back: 17 that you had muted[^]*and 12 more/);
  const press = (label) => harness.act(() => [...message.querySelectorAll('button')].find((one) => (one.getAttribute('aria-label') || one.textContent) === label).click());
  await press('Mute again: Quiet');
  await press('Open: The plan');
  await press('Got it');
  assert.deepEqual([muted, shown, seen], [[{ thread: 'po_2' }], [{ channel: 'ch_1', thread: 'po_1' }], [{ id: 9 }, { up_to: 9 }]]);
});

test('the menu of a muted post makes it one line and back', async (t) => {
  const h = await setup(t, { posts: three, mutes: [{ thread: 'po_3', until: later() }] });
  const { menuParts, postEntries } = await h.harness.importDashboardModule('js/chat-tab-post-menu.js');
  const labels = (more) => menuParts(postEntries({ post: three[2], actions: {}, onMute() {}, ...more })).flatMap(({ items }) => items).map(({ label }) => label);
  const line = { on: false, turn() {} };
  assert.ok(!labels({ line }).includes('Fold to one line'), 'not muted');
  assert.ok(!labels({ mute: {} }).includes('Fold to one line'), 'not in its channel');
  const pick = async (label) => {
    await h.act(() => h.row(3).dispatchEvent(Object.assign(new h.harness.window.Event('contextmenu', { bubbles: true, cancelable: true }), { clientX: 5, clientY: 5 })));
    await h.click([...h.harness.document.querySelectorAll('.chat-post-menu [role="menuitem"]')].find((one) => one.textContent === label));
  };
  await pick('Fold to one line');
  assert.ok(h.row(3).querySelector('.chat-folded-muted'));
  assert.equal(h.harness.document.activeElement.className, 'chat-folded-line');
  await pick('Unfold');
  assert.equal(h.row(3).querySelector('.chat-folded-muted'), null);
  assert.equal(h.harness.document.activeElement.className, 'chat-post-mute');
});
