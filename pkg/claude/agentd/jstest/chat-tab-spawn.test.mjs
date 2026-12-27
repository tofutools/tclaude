// js/chat-tab-spawn.js: the Spawn button beside Send, and what the form for a new agent opens with.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const snapshot = {
  groups: [{ name: 'api' }, { name: 'web' }, { name: 'old', archived: true }],
  agents: [{ agent_id: 'agt_b', title: 'bob', groups: ['old', 'web', 'api'] }, { agent_id: 'agt_f', title: 'free', groups: [] }],
};
const main = { id: 'ch_1', kind: 'main', group: 'web', name: 'web', address: 'ch:web/main', version: 1 };
const free = { id: 'ch_2', kind: 'topic', no_group: true, private: true, name: 'release', address: 'ch:/release', version: 1 };
const direct = { id: 'ch_3', kind: 'direct', name: 'bob', address: 'dm:agt_b', version: 1 };

async function setup(t, extra = {}) {
  const harness = await createPreactHarness(t);
  const load = (name) => harness.importDashboardModule(`js/${name}.js`);
  const [{ createChatActions }, { createDrafts }, { Composer }, spawns] = await Promise.all(['chat-tab-actions', 'chat-tab-drafts', 'chat-tab-composer', 'chat-tab-spawn'].map(load));
  const opened = [];
  const told = [];
  const added = [];
  const root = { id: 'po_1', body: 'The export\nmore', seq: 1 };
  const actions = createChatActions({ api: { add: async (...args) => { added.push(args); } }, notify: (text) => told.push(text), snapshot: () => snapshot, openSpawn: async (options) => { opened.push(options); },
    state: { refresh: async () => {}, threadFeed: { peek: () => ({ view: { peek: () => ({ first: root }) } }) } }, ...extra });
  return { harness, actions, drafts: createDrafts(), Composer, opened, told, added, ...spawns };
}

test('an agent goes into the group of the channel, of the other one, or of the channel open last', async (t) => {
  const { spawnGroup, noteGroup } = await setup(t);
  assert.deepEqual(spawnGroup(main, snapshot, 'api'), { name: 'web', fixed: true });
  assert.deepEqual(spawnGroup(free, snapshot, 'web'), { name: 'web', fixed: false });
  assert.deepEqual(spawnGroup(free, snapshot, 'gone'), { name: 'api', fixed: false });
  assert.deepEqual(spawnGroup(direct, snapshot, 'api'), { name: 'api', fixed: false });
  assert.deepEqual(spawnGroup(direct, snapshot, 'old'), { name: 'web', fixed: false });
  assert.deepEqual(spawnGroup({ ...direct, address: 'dm:agt_f' }, snapshot, 'web'), { name: 'web', fixed: false });
  for (const no of [{ ...main, archived_at: 'x' }, { ...main, read_only: true }, { ...main, group: 'old' }, { ...main, along: 'left' }, { ...free, machine: 'laptop' }]) assert.equal(spawnGroup(no, snapshot, 'web'), null);
  assert.equal(spawnGroup(free, { groups: [] }, ''), null);
  const kept = {};
  const prefs = { getItem: (key) => kept[key] || null, setItem: (key, value) => { kept[key] = value; } };
  for (const one of [main, free, direct, null]) noteGroup(one, prefs);
  assert.deepEqual(Object.values(kept), ['web']);
});

test('the form opens with the text and the files, on the channel or the thread', async (t) => {
  const { actions, opened, added } = await setup(t);
  const file = new File(['x'], 'a.txt');
  const given = { text: '\nfix it\n', files: [{ id: 1, file, name: 'a.txt', size: 1, url: 'blob:x' }] };
  let taken = 0;
  const open = async (channel, thread = '') => { await actions.spawnWith(channel, thread, given, () => { taken += 1; }); return opened.at(-1); };

  let options = await open(main);
  assert.deepEqual([options.groupName, options.from.place, options.from.thread, options.from.keeps], ['web', 'ch_1', undefined, true]);
  assert.equal(options.initialMessage, 'fix it');
  assert.deepEqual(options.attachments, [{ id: 1, file, name: 'a.txt', size: 1 }]);
  assert.equal(taken, 0, 'the field keeps it');
  options.from.onSpawned({ agent_id: 'agt_n' });
  assert.equal(taken, 1);

  options = await open(main, 'po_1');
  assert.deepEqual(options.from.thread, { id: 'po_1', title: 'The export' });
  options = await open(free);
  assert.deepEqual([options.groupName, !!options.defaultGroup, options.from.thread], [undefined, true, { id: 'ch_2', title: 'release' }]);
  options.from.onSpawned({ agent_id: 'agt_b', chat: { thread: 'po_9', channel: 'ch:/release' } });
  await new Promise((done) => { setTimeout(done, 0); });
  assert.deepEqual(added, [], 'the thread there has let it in');
  options.from.onSpawned({ agent_id: 'agt_b' });
  options.from.onSpawned({ agent_id: 'agt_b', chat: { thread: 'po_9', channel: 'ch:web/main' } });
  await new Promise((done) => { setTimeout(done, 0); });
  assert.deepEqual(added, [['ch_2', 'agt_b'], ['ch_2', 'agt_b']], 'also when its thread is elsewhere');
  taken = 0;
  options.from.onStored();
  assert.equal(taken, 1, 'in the queue, or in the thread of a failed start');

  options = await open(direct, 'po_1');
  assert.deepEqual([!!options.defaultGroup, options.from.thread, options.from.place], [true, undefined, undefined], 'never in the direct message');
  assert.match(options.from.note, /everybody in it can read the text/);
});

test('the button and Ctrl+Shift+Enter open it, and the field is emptied once the agent is started', async (t) => {
  const { harness, actions, drafts, Composer } = await setup(t);
  const calls = [];
  const draw = (onSpawn) => harness.html`<${Composer} at="ch_1" channel="ch_1" placeholder="Message" people=${[]} members=${[]} actions=${actions} drafts=${drafts} onSpawn=${onSpawn} />`;
  const onSpawn = (draft, taken) => { calls.push({ ...draft, taken }); };
  const mounted = await harness.mount(draw(onSpawn));
  const button = () => mounted.container.querySelector('.chat-spawn-with');
  assert.equal(button().textContent, 'Spawn');
  assert.ok(mounted.container.querySelector('.chat-send').compareDocumentPosition(button()) & 4, 'to the right of Send');
  await harness.act(() => button().click());
  assert.equal(calls[0].text, '', 'an empty field opens it too');
  await harness.act(() => drafts.change('ch_1', { text: 'fix it' }));
  const box = mounted.container.querySelector('textarea');
  const key = (init) => harness.act(() => { const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true }); Object.assign(event, { key: 'Enter', shiftKey: true, ...init }); box.dispatchEvent(event); });
  await key({ ctrlKey: true });
  await key({ metaKey: true });
  await key({});
  assert.deepEqual(calls.slice(1).map(({ text }) => text), ['fix it', 'fix it'], 'Shift+Enter alone starts a line');
  assert.equal(drafts.of('ch_1').peek().text, 'fix it');
  await harness.act(() => drafts.change('ch_1', { text: 'fix it, please' }));
  await harness.act(() => calls[1].taken());
  assert.equal(drafts.of('ch_1').peek().text, 'fix it, please', 'what was written since stays');
  await harness.act(() => button().click());
  await harness.act(() => calls.at(-1).taken());
  assert.equal(drafts.of('ch_1').peek().text, '');
  await mounted.rerender?.(draw(null));
  await mounted.unmount();
  const without = await harness.mount(draw(null));
  assert.equal(without.container.querySelector('.chat-spawn-with'), null);
  await without.unmount();
});

test('the channel that the form was opened in stays a choice for every group', async (t) => {
  const harness = await createPreactHarness(t);
  const { placeOptions, startNow, keptFiles } = await harness.importDashboardModule('js/chat-start-model.js');
  const thread = { id: 'ch_2', title: 'release' };
  assert.deepEqual(placeOptions({ group: 'web', default: '', places: [] }, { thread })[0], { value: 'ch_2', label: 'In this channel: release' });
  assert.deepEqual([startNow('ch_2', false, thread), startNow('ch_1', false, thread), startNow('', false, thread)], ['ch_2', '', '']);
  const file = {};
  assert.deepEqual([keptFiles([{ file }], [{ file }]), keptFiles([], [{ file }]), keptFiles([])], [true, false, true]);
});
