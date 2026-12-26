import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const topic = { id: 'ch_2', kind: 'topic', group: 'web', name: 'bugs', description: 'What is broken' };
const snapshot = {
  groups: [{ name: 'web', members: [{ agent_id: 'agt_a', title: 'ann', role: 'lead', online: true }, { agent_id: 'agt_b', title: 'bob' }] }, { name: 'data', members: [{ agent_id: 'agt_g', title: 'gus' }] }],
  agents: [{ agent_id: 'agt_a', title: 'ann', online: true, groups: ['web'] }, { agent_id: 'agt_b', title: 'bob', groups: ['web'] }, { agent_id: 'agt_g', title: 'gus', groups: ['data'] }],
};

async function setup(t) {
  const harness = await createPreactHarness(t);
  const manage = await harness.importDashboardModule('js/chat-tab-manage.js');
  const click = (root, text) => harness.act(() => [...root.querySelectorAll('button')].find((one) => one.textContent.trim() === text).click());
  const type = (field, value) => harness.act(() => { field.value = value; field.dispatchEvent(new field.ownerDocument.defaultView.Event('input', { bubbles: true })); });
  const settle = () => harness.act(async () => { for (let i = 0; i < 40; i += 1) await Promise.resolve(); });
  return { harness, manage, click, type, settle };
}

test('only what the daemon lets the operator do is offered', async (t) => {
  const { manage: { allowedIn } } = await setup(t);
  const can = (channel) => Object.entries(allowedIn(channel, snapshot)).filter(([, yes]) => yes).map(([what]) => what);
  assert.deepEqual(can(topic), ['edit', 'rename', 'invite', 'spawn', 'archive', 'leave']);
  assert.deepEqual(can({ ...topic, kind: 'main' }), ['edit', 'invite', 'spawn', 'leave'], 'its name is the group\'s');
  assert.deepEqual(can({ ...topic, along: 'left' }), ['edit', 'rename', 'invite', 'spawn', 'archive'], 'one that was left cannot be left');
  assert.deepEqual(can({ ...topic, read_only: true, archived_at: 'then' }), ['reopen']);
  assert.deepEqual(can({ ...topic, group: 'gone', read_only: true, archived_at: 'then' }), [], 'its group is archived or deleted');
  assert.deepEqual(can({ ...topic, kind: 'direct', address: 'dm:agt_a' }), []);
});

test('an agent is spawned with the dialog of Groups, and invited to a private channel once it is in the group', async (t) => {
  const { harness, manage: { channelItems } } = await setup(t);
  const { createChatActions } = await harness.importDashboardModule('js/chat-tab-actions.js');
  const { spawnFrom } = await harness.importDashboardModule('js/chat-tab-spawn.js');
  const opened = [];
  const actions = createChatActions({ api: {}, state: {}, notify() {}, confirm() {}, openSpawn: (options) => { opened.push(options); }, snapshot: () => snapshot });
  const items = (channel) => channelItems({ channel, snapshot, actions, onManage() {} });
  await items(topic).find(({ key }) => key === 'spawn').run();
  assert.equal(opened[0].groupName, 'web');
  assert.deepEqual(opened[0].from, { note: '', onSpawned: null }, 'an open channel has it by itself');
  assert.equal(items({ ...topic, read_only: true }).some(({ key }) => key === 'spawn'), false);

  const said = []; const invited = []; let now = snapshot; let waits = 0; let refuse = 1;
  const wait = async () => { waits += 1; if (waits === 2) now = { ...snapshot, groups: [{ name: 'web', members: [{ agent_id: 'agt_new' }] }] }; };
  const invite = async (channel, id) => { if (refuse) { refuse -= 1; throw new Error('is gone'); } invited.push([channel.id, id]); };
  const from = spawnFrom({ channel: { ...topic, private: true }, snapshot: () => now, invite, notify: (text) => said.push(text), wait });
  assert.match(from.note, /bugs is private/);
  await from.onSpawned({ agent_id: 'agt_new' });
  assert.deepEqual([invited, waits, said], [[['ch_2', 'agt_new']], 3, []], 'waits for the group, and tries again');
  await from.onSpawned({});
  await from.onSpawned({ agent_id: 'agt_never' });
  assert.match(said[0], /not invited to bugs: it does not run yet/);
  assert.match(said[1], /did not come up in time/);
  waits = 2;
  const refused = spawnFrom({ channel: { ...topic, private: true }, snapshot: () => now, invite: async () => { throw Object.assign(new Error('it is archived'), { status: 409 }); }, notify: (text) => said.push(text), wait });
  await refused.onSpawned({ agent_id: 'agt_new' });
  assert.match(said[2], /it is archived/);
  assert.equal(waits, 2, 'a refusal is said at once');
});

test('an open channel takes in guests only, a private one the group too', async (t) => {
  const { manage: { invitable } } = await setup(t);
  const names = (channel, members, query) => { const { own, others } = invitable({ channel, snapshot, members, query }); return [own, others].map((part) => part.map(({ name, note }) => `${name}: ${note}`)); };
  assert.deepEqual(names(topic, []), [[], ['gus: data, offline']]);
  assert.deepEqual(names({ ...topic, private: true }, [{ id: 'agt_b' }]), [['ann: lead'], ['gus: data, offline']]);
  assert.deepEqual(names({ ...topic, private: true }, [], 'bo'), [['bob: offline'], []]);
});

test('the menu edits a channel: only what was changed is sent, and a refusal stays in the form', async (t) => {
  const { harness, manage: { ChannelMenu, EditChannelDialog }, click, type, settle } = await setup(t);
  const did = [];
  const menu = await harness.mount(harness.html`<${ChannelMenu} channel=${topic} snapshot=${snapshot} actions=${{ archive: ({ id }) => did.push(['archive', id]) }} onManage=${(what) => did.push(what)} />`);
  await click(menu.container, '⋯');
  await click(menu.container, 'Edit name and description…');
  await click(menu.container, '⋯');
  await click(menu.container, 'Archive the channel');
  assert.deepEqual(did, ['edit', ['archive', 'ch_2']]);
  await menu.unmount();

  const sent = [];
  let closed = 0;
  const actions = { editChannel: async (channel, change) => { sent.push(change); if (change.name === 'taken') throw new Error('the name is in use'); } };
  const { container, unmount } = await harness.mount(harness.html`<${EditChannelDialog} channel=${topic} snapshot=${snapshot} actions=${actions} onClose=${() => { closed += 1; }} />`);
  const doc = container.ownerDocument;
  const name = doc.querySelector('[name="chat-channel-name"]');
  await type(name, 'taken');
  await click(doc, 'Save');
  await settle();
  assert.match(doc.body.textContent, /the name is in use/);
  assert.equal(closed, 0);
  await type(name, 'errors');
  await click(doc, 'Save');
  await settle();
  assert.deepEqual(sent, [{ name: 'taken' }, { name: 'errors' }]);
  assert.equal(closed, 1);
  await unmount();
});

test('archived channels are asked for when they are unfolded, and again when the list changed', async (t) => {
  const { harness, manage: { ArchivedBlock }, settle } = await setup(t);
  let asked = 0;
  const load = async () => { asked += 1; return [{ id: 'ch_9', name: 'old', group: 'web' }]; };
  const row = (channel, hint) => harness.html`<a key=${channel.id}>${channel.name} ${hint}</a>`;
  const view = (channels, at = 0) => harness.html`<${ArchivedBlock} load=${load} at=${at} channels=${channels} row=${row} />`;
  const mounted = await harness.mount(view([topic]));
  await settle();
  assert.equal(asked, 0);
  await harness.act(() => mounted.container.querySelector('button').click());
  await settle();
  assert.equal(asked, 1);
  assert.match(mounted.container.textContent, /Archived channels 1.*old web/s);
  await mounted.rerender(view([topic, { id: 'ch_3' }]));
  await settle();
  assert.equal(asked, 2);
  await mounted.rerender(view([topic, { id: 'ch_3' }], 1));
  await settle();
  assert.equal(asked, 3, 'one the operator is not in was opened again');
  await mounted.unmount();
});
