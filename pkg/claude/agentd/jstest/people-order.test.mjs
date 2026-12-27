// The one order of people in every list to choose from: the same ones always come in the
// same order, however the data came, and an open list does not reorder.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

// Every order of a few rows.
const orders = (rows) => (rows.length < 2 ? [rows] : rows.flatMap((row, at) => orders([...rows.slice(0, at), ...rows.slice(at + 1)]).map((rest) => [row, ...rest])));
const agent = (id, title, group, online = true) => ({ agent_id: `agt_${id}`, title, online, groups: group ? [group] : [] });
const AGENTS = [agent('5', 'lead', 'bork'), agent('4', 'lead', 'shop'), agent('3', 'lead', 'shop'), agent('1', 'lead', 'handyman', false), agent('2', 'eb-lead', 'bork'), agent('6', 'leader', 'shop')];
const ids = (rows) => rows.map(({ id }) => id.replace('agt_', ''));

const load = async (t, name) => (await createPreactHarness(t)).importDashboardModule(`js/${name}.js`);

test('@: how well it fits, lately, this group, online, name, group, id, whatever order they came in', async (t) => {
  const { mentionChoices } = await load(t, 'chat-tab-model');
  const people = AGENTS.map(({ agent_id: id, title: name, online, groups }) => ({ id, name, online, groups }));
  for (const rows of orders(people)) {
    assert.deepEqual(ids(mentionChoices(rows, 'lead', [], { group: 'shop' })), ['3', '4', '5', '1', '6', '2']);
    assert.deepEqual(ids(mentionChoices(rows, 'lead', ['agt_1', 'agt_5'], { group: 'shop' })), ['1', '5', '3', '4', '6', '2']);
    assert.deepEqual(ids(mentionChoices(rows, 'lead')), ['5', '3', '4', '1', '6', '2']);
  }
});

test('adding to a channel, a new channel and the agent picker have the same order', async (t) => {
  const harness = await createPreactHarness(t);
  const { invitable } = await harness.importDashboardModule('js/chat-tab-manage.js');
  const { whoItems } = await harness.importDashboardModule('js/chat-tab-who.js');
  const { agentPickerItems } = await harness.importDashboardModule('js/agent-picker.js');
  const { jumpIn, jumpIndex } = await harness.importDashboardModule('js/chat-tab-model.js');
  const channel = { id: 'ch_1', group: 'elsewhere', private: true };
  for (const agents of orders(AGENTS)) {
    const snapshot = { agents, groups: [] };
    assert.deepEqual(ids(invitable({ channel, snapshot, members: [], query: '@Lead' }).others), ['5', '3', '4', '1', '6', '2'], 'an exact name is first');
    assert.deepEqual(ids(invitable({ channel, snapshot, members: [] }).others), ['2', '5', '3', '4', '6', '1']);
    assert.deepEqual(whoItems(snapshot).map(({ key }) => key.slice(4)), ['2', '5', '3', '4', '6', '1']);
    assert.deepEqual(agentPickerItems(snapshot, { includeOffline: true }).map(({ key }) => key.slice(4)), ['2', '5', '3', '4', '6', '1']);
    assert.deepEqual(jumpIn(jumpIndex({ agents }), 'lead').filter(({ name }) => name === 'lead').map(({ id }) => id.slice(4)), ['5', '1', '3', '4']);
  }
});

test('@channel comes after those who are read while the list is open', async (t) => {
  const harness = await createPreactHarness(t);
  const { mentionChoices } = await harness.importDashboardModule('js/chat-tab-model.js');
  const { useSteady } = await harness.importDashboardModule('js/use-steady.js');
  let shown;
  const List = ({ people, query }) => { shown = mentionChoices(people, query, [], { steady: useSteady(query) }).map(({ id }) => id); return null; };
  const person = (name) => ({ id: name, name, online: true });
  for (const query of ['', 'c']) {
    const mounted = await harness.mount(harness.html`<${List} people=${[]} query=${query} />`);
    assert.deepEqual(shown, ['channel']);
    await mounted.rerender(harness.html`<${List} people=${[person('cleo'), person('carl')]} query=${query} />`);
    assert.deepEqual(shown, ['carl', 'cleo', 'channel']);
    await mounted.unmount();
  }
});

test('channels of the same name keep their order', async (t) => {
  const { channelChoices } = await load(t, 'chat-tab-model');
  const channels = ['c', 'a', 'b'].map((id) => ({ id, name: 'bugs', no_group: true, kind: 'topic' }));
  for (const rows of orders(channels)) assert.deepEqual(channelChoices(rows, '', 'bugs').map(({ id }) => id), ['a', 'b', 'c']);
});

test('an open list keeps its rows where they are; new ones come at the end, and typing orders anew', async (t) => {
  const harness = await createPreactHarness(t);
  const { useSteady } = await harness.importDashboardModule('js/use-steady.js');
  let shown;
  const List = ({ query, rows }) => { shown = useSteady(query)(rows.map((id) => ({ id }))).map(({ id }) => id).join(''); return null; };
  const mounted = await harness.mount(harness.html`<${List} query="l" rows=${['a', 'b', 'c']} />`);
  const draw = (query, rows) => mounted.rerender(harness.html`<${List} query=${query} rows=${rows} />`);
  assert.equal(shown, 'abc');
  await draw('l', ['c', 'b', 'a']);
  assert.equal(shown, 'abc', 'somebody went offline');
  await draw('l', ['d', 'c', 'a']);
  assert.equal(shown, 'acd', 'one gone, one new');
  await draw('l', ['b', 'd', 'c', 'a']);
  assert.equal(shown, 'abcd', 'who comes back is where they were');
  await draw('le', ['b', 'd', 'c', 'a']);
  assert.equal(shown, 'bdca');
});
