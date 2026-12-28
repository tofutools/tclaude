// js/chat-tab-commands.js: the chat's commands in the command palette, and how they rank.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const agent = (id, title, groups, online = true) => ({ agent_id: `agt_${id}`, title, groups, online });
const group = (name) => ({ name, members: [] });
const snapshot = { chat: { waiting: 2 }, groups: [group('data'), group('shop')],
  agents: [agent('a1a1a1a1', 'lead', ['shop']), agent('b2b2b2b2', 'lead', ['data'], false), agent('c3c3c3c3', 'release', ['shop']), agent('d4d4d4d4', 'leader', ['shop'])] };
const room = (id, name, more = {}) => ({ id: `ch_${id}`, name, kind: 'topic', group: 'shop', version: 3, last_seq: 3, ...more });
const channels = [room('11110000', 'shop', { kind: 'main' }), room('22220000', 'release', { group: 'data' }), room('33330000', 'design'), room('44440000', 'old', { read_only: true, archived_at: 'x' }),
  { id: 'ch_55550000', kind: 'direct', address: 'dm:agt_a1a1a1a1', name: 'lead', version: 2, private: true }];

async function setup(t, { lead = true, lately = [] } = {}) {
  const harness = await createPreactHarness(t);
  const { placeCommands, pageCommands, hereCommands } = await harness.importDashboardModule('js/chat-tab-commands.js');
  const { createPaletteState } = await harness.importDashboardModule('js/palette-state.js');
  const did = [];
  const does = { show: (where) => did.push(where), manage: (...what) => did.push(what), make: (name) => did.push(name), settings() {}, post: (id) => did.push(id), members() {} };
  const { lately: talk, places, more } = placeCommands({ snapshot, channels, lately, group: 'shop', does });
  const { waiting, rest } = pageCommands({ snapshot, does });
  const chat = [waiting, ...talk, ...rest, ...places, ...more].map((one) => ({ ...one, lead }));
  const other = ['Focus window: lead', 'Hide window: lead', 'Stop agent: lead', 'Message group: data…', 'Go to Costs', 'Go to Chat', 'Create new group… add'].map((label) => ({ label, keywords: `x ${label.toLowerCase()}`, run: () => did.push(label) }));
  const palette = createPaletteState({ snapshot: harness.signals.signal(snapshot), commandBuilder: () => (lead ? [...chat, ...other] : [...other, ...chat]) });
  palette.show();
  const find = (text) => { palette.setQuery(text); return palette.filtered.value.map(({ label, hint }) => (/^DM/.test(label) ? `${label} (${hint})` : label)); };
  return { harness, hereCommands, does, did, palette, find };
}

test('a direct message is found by name, group and id, in every tab', async (t) => {
  for (const lead of [true, false]) {
    const { find, palette, did } = await setup(t, { lead });
    const [shop, data] = ['DM lead (shop · online)', 'DM lead (data)'];
    assert.deepEqual(find('dm lead').slice(0, 3), [shop, data, 'DM leader (shop · online)'], 'the group that is open first');
    for (const text of ['dm data lead', 'dm lead in group data', 'agt_b2b2b2b2', 'b2b2', 'agt_b2']) assert.equal(find(text)[0], data, text);
    assert.ok(find('message lead').includes(shop));
    find('dm data lead');
    palette.runSelected();
    assert.deepEqual(did, [{ channel: 'dm:agt_b2b2b2b2' }]);
  }
});

test('a channel is found by its name, with its group and by its id', async (t) => {
  for (const lead of [true, false]) {
    const { find } = await setup(t, { lead });
    for (const text of ['ch release', 'channel data/release', '#release', 'ch_22220000', 'ch_2222', 'go to release']) assert.equal(find(text)[0], 'Go to #release', text);
    assert.ok(find('add design').includes('Add somebody to #design…'));
    assert.ok(!find('somebody').some((label) => label.includes('#old')), 'an archived one takes nobody');
  }
});

test('the bare name is enough in the chat, and elsewhere stands below what was first', async (t) => {
  const here = await setup(t, { lately: ['ch_22220000'] });
  assert.deepEqual(here.find('release').slice(0, 2), ['Go to #release', 'DM release (shop · online)'], 'the one used last first');
  assert.equal(here.find('lead')[0], 'DM lead (shop · online)');
  assert.equal(here.find('desi')[0], 'Go to #design');
  const there = await setup(t, { lead: false });
  assert.deepEqual(there.find('lead').slice(0, 4), ['Focus window: lead', 'DM lead (shop · online)', 'DM lead (data)', 'Hide window: lead']);
  assert.equal(there.find('focus lead')[0], 'Focus window: lead');
  assert.equal(there.find('costs')[0], 'Go to Costs');
  assert.equal(there.find('chat')[0], 'Go to Chat');
  assert.equal(there.find('add')[0], 'Create new group… add', 'one word keeps its first row');
  assert.equal(there.find('add somebody')[0], 'Add somebody to #shop…');
});

test('nothing typed shows what waits and the latest, and any words can be searched for', async (t) => {
  const { find, palette, did } = await setup(t, { lately: ['ch_33330000', 'dm:agt_c3c3c3c3'] });
  assert.deepEqual(find('').slice(0, 3), ['Go to Waiting for you', 'Go to #design', 'DM release (shop · online)']);
  assert.deepEqual(find('umlaut in the receipt'), ['Search messages for “umlaut in the receipt”']);
  palette.runSelected();
  assert.deepEqual(did.at(-1), { page: 'search', item: 'q=umlaut+in+the+receipt&messages=1', again: true });
  assert.deepEqual(palette.recent.value, [], 'a search is no command to repeat');
  palette.show();
  assert.equal(find('po_0123456789ab')[0], 'Go to po_0123456789ab');
  assert.ok(!find('design').some((label) => label.startsWith('Search messages')));
  find('make a channel in data');
  palette.runSelected();
  assert.equal(did.at(-1), 'data');
});

test('what is open has its commands, and only those that are possible', async (t) => {
  const { hereCommands, does, did } = await setup(t);
  const actions = { mute: true, unmute() {}, copyLink: (where) => did.push(where), readAll: (channel) => did.push(['read', channel.id]), setDone: (...what) => did.push(what) };
  const first = { id: 'po_1', author: 'agt_a1a1a1a1', body: 'Do it', state: {} };
  const list = (opened, more = {}) => hereCommands({ opened, first: null, snapshot, mutes: { threads: [], groups: [] }, writing: {}, actions, does, ...more });
  const labels = (commands) => commands.map(({ label }) => label);
  assert.deepEqual(labels(list({ ...channels[2], unread: { posts: 2 } })), ['Add somebody to this channel…', 'Invite somebody to this channel…', 'Search in this channel', 'Mute this channel…', 'Mark this channel as read', 'Copy the link to this channel', 'Show who is in this channel']);
  assert.deepEqual(labels(list(channels[4])), ['Search in this conversation', 'Mute this conversation…', 'Copy the link to this conversation']);
  assert.deepEqual(labels(list(channels[3])), ['Search in this channel', 'Copy the link to this channel', 'Show who is in this channel']);
  const thread = list(channels[2], { first }).slice(0, 5);
  assert.deepEqual(labels(thread), ['Mark this thread done', 'Propose this thread as done', 'Mute this thread…', 'Copy the link to this thread', 'Link a task to this thread…']);
  thread[0].run();
  assert.deepEqual(did.at(-1), ['po_1', true]);
  // As in the thread's head: also where it is only read along, and to confirm what is proposed.
  assert.ok(labels(list({ ...channels[2], along: 'left' }, { first })).includes('Mark this thread done'));
  assert.ok(!labels(list({ ...channels[2], read_only: true }, { first })).includes('Mark this thread done'));
  const asked = labels(list(channels[2], { first: { ...first, state: { ...first.state, proposed: { by: { id: 'agt_a' }, to: { id: 'operator' }, post: 'po_2' } } } }));
  assert.deepEqual(asked.filter((one) => /done/.test(one)), ['Confirm that this thread is done']);
  const feed = (last_seq) => ({ view: { peek: () => ({ channel: { last_seq }, posts: [] }) } });
  const folding = { short: { setAll: (...what) => did.push(what) }, feed: feed(7), threadFeed: feed(9) };
  const fold = list(channels[2], { first: { ...first, body: 'word '.repeat(30) }, folding }).filter(({ label }) => /old all/.test(label));
  assert.deepEqual(labels(fold), ['Fold all posts', 'Unfold all posts', 'Fold all posts in this thread', 'Unfold all posts in this thread']);
  assert.equal(fold[0].hint, '#design');
  assert.ok(fold[2].hint.length <= 40, 'the command itself has room');
  fold[0].run();
  assert.deepEqual(did.at(-1), ['ch_33330000', 7, true]);
  fold[3].run();
  assert.deepEqual(did.at(-1), ['po_1', 9, false]);
});

test('what comes while the palette is open keeps the row that is selected', async (t) => {
  const harness = await createPreactHarness(t);
  const { createPaletteState } = await harness.importDashboardModule('js/palette-state.js');
  const rows = [{ label: 'One', run() {} }, { label: 'Two', run() {} }];
  const palette = createPaletteState({ snapshot: harness.signals.signal({}), commandBuilder: () => rows.slice() });
  palette.refresh();
  assert.equal(palette.commands.value.length, 0, 'closed, it builds nothing');
  palette.show();
  palette.move(1);
  rows.unshift({ label: 'New', run() {} });
  palette.refresh();
  assert.equal(palette.selectedCommand().label, 'Two');
  palette.show();
  rows.unshift({ label: 'Newest', run() {} });
  palette.refresh();
  assert.equal(palette.selectedCommand().label, 'Newest', 'nobody moved: the first row is the best');
});

test('with hundreds of agents and channels a letter is ranked quickly', async (t) => {
  const harness = await createPreactHarness(t);
  const { placeCommands } = await harness.importDashboardModule('js/chat-tab-commands.js');
  const { rankCommands } = await harness.importDashboardModule('js/palette-score.js');
  const many = Array.from({ length: 500 }, (_, at) => at);
  const big = { ...snapshot, agents: many.map((at) => agent(`${at}`.padStart(8, '0'), `worker-${at}`, ['shop'])) };
  const { places, more } = placeCommands({ snapshot: big, channels: many.map((at) => room(`${at}`.padStart(8, 'a'), `topic-${at}`)), does: {} });
  const from = performance.now();
  assert.equal(rankCommands([...places, ...more].map((one) => ({ ...one, lead: true })), 'worker-499')[0].label, 'DM worker-499');
  const took = performance.now() - from;
  t.diagnostic(`${places.length + more.length} commands in ${took.toFixed(1)} ms`);
});

test('two of one name in the same groups, or no longer agents, have their id beside them', async (t) => {
  const harness = await createPreactHarness(t);
  const { placeCommands } = await harness.importDashboardModule('js/chat-tab-commands.js');
  const gone = (id) => ({ id: `ch_${id}`, kind: 'direct', address: `dm:agt_${id}`, name: 'lead', version: 1, private: true });
  const agents = [agent('a1a1a1a1', 'fix', ['shop']), agent('b2b2b2b2', 'fix', ['shop']), agent('c3c3c3c3', 'lead', ['shop'])];
  const { lately, places, more } = placeCommands({ snapshot: { ...snapshot, agents }, channels: [gone('d4d4d4d4e5'), gone('e5e5e5e5f6')], does: {} });
  const hints = [...lately, ...places, ...more].filter(({ id }) => id?.startsWith('chat-dm:')).map(({ label, hint }) => `${label}: ${hint}`).sort();
  assert.deepEqual(hints, ['DM fix: shop · agt_a1a1a1a1 · online', 'DM fix: shop · agt_b2b2b2b2 · online', 'DM lead: no longer an agent · agt_d4d4d4d4', 'DM lead: no longer an agent · agt_e5e5e5e5', 'DM lead: shop · online']);
});
