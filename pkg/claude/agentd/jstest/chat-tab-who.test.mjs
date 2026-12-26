// js/chat-tab-who.js, chat-tab-new.js: who is in a new channel, channels in no group, and
// the Steward as a member.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const agent = (id, title, online, groups = []) => ({ agent_id: `agt_${id}`, title, online, groups });
const snapshot = { steward_active: 'agt_s', agents: [agent('s', 'sam', true), agent('a', 'ann', true, ['web']), agent('b', 'bob', false, ['web'])],
  groups: [{ name: 'web', members: [{ agent_id: 'agt_a', title: 'ann', role: 'dev' }, { agent_id: 'agt_b', title: 'bob' }] }, { name: 'empty', members: [] }, { name: 'old', archived: true, members: [{ agent_id: 'agt_a' }] }] };

test('agents and groups can be chosen, and the Steward by its role, while there is one', async (t) => {
  const harness = await createPreactHarness(t);
  const { whoItems, whoAsked } = await harness.importDashboardModule('js/chat-tab-who.js');
  assert.deepEqual(whoItems(snapshot).map(({ key, hint }) => [key, hint]), [['steward', 'sam now'], ['agt_a', 'web'], ['agt_s', 'in no group'], ['group:web', 'group, 2 agents'], ['agt_b', 'web']]);
  assert.equal(whoItems({ ...snapshot, steward_active: undefined })[0].key, 'agt_a');
  assert.deepEqual(whoAsked(['steward', 'group:web', 'agt_s']), { members: ['steward', 'agt_s'], groups: ['web'] });
});

async function dialog(t, props) {
  const harness = await createPreactHarness(t);
  const { NewChannelDialog } = await harness.importDashboardModule('js/chat-tab-new.js');
  const asked = [];
  const mounted = await harness.mount(harness.html`<${NewChannelDialog} snapshot=${snapshot} onCreate=${async (what) => asked.push(what)} onClose=${() => {}} ...${props} />`);
  const doc = mounted.container.ownerDocument;
  const type = (field, value) => harness.act(() => { field.value = value; field.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  const key = (field, name, more = {}) => harness.act(() => { const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true }); for (const [what, value] of Object.entries({ key: name, ...more })) Object.defineProperty(event, what, { value }); field.dispatchEvent(event); });
  const create = () => harness.act(async () => { [...doc.querySelectorAll('button')].find((one) => one.textContent === 'Create').click(); });
  return { harness, mounted, doc, asked, type, key, create, who: () => doc.querySelector('.chat-who input'), chips: () => [...doc.querySelectorAll('.chat-who-chip')].map((one) => one.textContent.replace(/\s+/g, ' ').trim()) };
}

test('a channel in no group has the Steward from the start, and whom was chosen', async (t) => {
  const { harness, mounted, doc, asked, type, key, create, who, chips } = await dialog(t, { where: '/' });
  assert.deepEqual(chips(), ['✦ Steward✕']);
  assert.equal(doc.querySelector('[name="chat-channel-private"]'), null, 'it is always private');
  assert.match(doc.querySelector('.chat-manage-note').textContent, /Only you and those in it/);
  await type(who(), 'web');
  await key(who(), 'Enter');
  assert.match(chips()[1], /web all 2 in it now/);
  await type(who(), 'bo');
  await key(who(), 'Enter');
  await key(who(), 'Backspace');
  assert.equal(chips().length, 2, 'Backspace in the empty field takes the last one off');
  await type(who(), 'bo');
  await key(who(), 'Enter');
  await harness.act(() => doc.querySelector('[aria-label="Take off Steward"]').click());
  await type(doc.querySelector('[name="chat-channel-name"]'), ' plans ');
  await create();
  assert.deepEqual(asked, [{ name: 'plans', description: '', no_group: true, members: ['agt_b'], groups: ['web'] }]);
  await mounted.unmount();
});

test('what is typed and not chosen is not left out unsaid, and no key takes somebody by itself', async (t) => {
  const { harness, mounted, doc, asked, type, key, create, who, chips } = await dialog(t, { where: '/' });
  await type(doc.querySelector('[name="chat-channel-name"]'), 'plans');
  await type(who(), 'bob');
  await key(who(), 'Enter', { ctrlKey: true });
  await create();
  assert.deepEqual([asked.length, chips().length], [0, 1]);
  assert.match(doc.querySelector('#chat-new-channel').textContent, /“bob” is not chosen yet/);
  await key(who(), 'Enter');
  assert.equal(chips().length, 2);
  await key(who(), 'Enter');
  assert.equal(chips().length, 2, 'a second Enter takes nobody');
  await key(who(), 'ArrowDown');
  await key(who(), 'Enter');
  assert.equal(chips().length, 3, 'with the arrows it does');
  await key(who(), 'Backspace', { repeat: true });
  assert.equal(chips().length, 3, 'nor does a held Backspace take them off');
  await harness.act(() => doc.querySelector('[aria-label="Take off Steward"]').click());
  assert.equal(doc.activeElement, doc.querySelector('.chat-who-off'), 'the focus stays in the box');
  await create();
  assert.equal(asked[0].members.includes('agt_b'), true);
  await mounted.unmount();
});

test('in a group the field is for others, and without a Steward it is empty', async (t) => {
  const { mounted, doc, asked, type, create, chips } = await dialog(t, { where: 'web', snapshot: { ...snapshot, steward_active: '' } });
  assert.deepEqual(chips(), []);
  assert.match(doc.querySelector('.chat-manage-note').textContent, /Everyone in web is in it anyway/);
  await type(doc.querySelector('[name="chat-channel-name"]'), 'plans');
  await create();
  assert.deepEqual(asked, [{ name: 'plans', description: '', group: 'web', private: false, members: [], groups: [] }]);
  await mounted.unmount();
});

test('who could not be added is said in the channel, and tried again', async (t) => {
  const harness = await createPreactHarness(t);
  const { createChatActions } = await harness.importDashboardModule('js/chat-tab-actions.js');
  const { NotAdded } = await harness.importDashboardModule('js/chat-tab-who.js');
  const added = []; const opened = []; let refuse = true;
  const api = { createChannel: async () => ({ id: 'ch_n', not_added: [{ agent: 'agt_b', name: 'bob', reason: 'a deny' }, { group: 'web', reason: 'busy' }] }),
    add: async (_, id) => { if (refuse && id === 'agt_b') throw new Error('still a deny'); added.push(id); } };
  const actions = createChatActions({ api, state: { refresh: async () => {}, show() {} }, notify() {}, snapshot: () => snapshot });
  await actions.createChannel({ name: 'n' }, (id) => opened.push(id));
  assert.deepEqual(opened, ['ch_n'], 'the channel is there all the same');
  const view = (id) => harness.html`<${NotAdded} channel=${{ id }} actions=${actions} />`;
  const mounted = await harness.mount(view('ch_n'));
  assert.match(mounted.container.textContent, /Not added: bob \(a deny\), the group web \(busy\)/);
  await harness.act(async () => { await actions.addAgain({ id: 'ch_n' }); });
  assert.deepEqual(added, ['agt_a']);
  assert.match(mounted.container.textContent, /Not added: bob \(still a deny\)/);
  refuse = false;
  await harness.act(async () => { await actions.addAgain({ id: 'ch_n' }); });
  assert.equal(mounted.container.textContent, '');
  await mounted.unmount();
});

test('channels in no group have an order of their own, and are not under Deleted groups', async (t) => {
  const harness = await createPreactHarness(t);
  const { createFolds, freeNode, freeRows, groupNodes } = await harness.importDashboardModule('js/chat-tab-tree.js');
  const { dropFor } = await harness.importDashboardModule('js/chat-tab-order.js');
  const kept = {}; const prefs = { getItem: (key) => kept[key] ?? null, setItem(key, value) { kept[key] = value; }, mergeItem(key, patch) { kept[key] = JSON.stringify({ ...JSON.parse(kept[key] || '{}'), ...patch }); } };
  const free = (name) => ({ id: `ch_${name}`, kind: 'topic', name, no_group: true, private: true });
  const channels = [free('b'), free('a'), { id: 'ch_web', kind: 'main', group: 'web', name: 'web' }, { id: 'ch_x', kind: 'topic', name: 'x', group_deleted: true }];
  const folds = createFolds({ prefs, Channel: null, redraw() {} });
  folds.shows({ channels, groups: snapshot.groups }, snapshot.groups);
  const names = () => freeNode({ channels, prefs }).topics.map(({ name }) => name).join(' ');
  assert.equal(names(), 'a b');
  assert.deepEqual(groupNodes({ channels, groups: snapshot.groups, prefs }).map(({ group, topics }) => [group, topics.length]), [['web', 0], ['', 1]]);
  folds.moves({ channel: free('b') }).find(({ key }) => key === 'up').run();
  assert.equal(names(), 'b a');
  const node = freeNode({ channels, prefs });
  const rows = freeRows(node);
  assert.deepEqual(dropFor(rows[0], rows[1], rows, [node], () => false), { anchor: 'ch_a', before: false, key: 'ch_a' });
  assert.deepEqual(folds.moves({ group: 'web' }), [], 'a group is not moved among them');
});

test('a channel in no group is found and written with its address', async (t) => {
  const harness = await createPreactHarness(t);
  const { channelChoices, channelLabel, nameQuery, pathOf, placeOf } = await harness.importDashboardModule('js/chat-tab-model.js');
  const channels = [{ id: 'ch_1', kind: 'topic', name: 'release', no_group: true, private: true }, { id: 'ch_2', kind: 'topic', name: 'release', group: 'web' }];
  assert.deepEqual(nameQuery('see #/rel', 9), { sign: '#', from: 4, query: '/rel' });
  assert.deepEqual(channelChoices(channels, 'web', 'rel').map(({ text }) => text), ['#release', '#/release']);
  assert.deepEqual(channelChoices(channels, '', '/rel').map(({ text }) => text), ['#/release', '#web/release']);
  assert.equal(channelLabel({ text: '/release', name: 'release' }), '#/release');
  assert.deepEqual([placeOf(channels[0]), pathOf(channels[0])], ['in no group', '/release']);
});

test('the Steward is a member by its role, and is taken out as that', async (t) => {
  const harness = await createPreactHarness(t);
  const { adminItem, useChannelMembers } = await harness.importDashboardModule('js/chat-tab-members.js');
  const { createChatActions } = await harness.importDashboardModule('js/chat-tab-actions.js');
  let seen; const Probe = ({ channel, answer }) => { seen = useChannelMembers({ channel, snapshot, load: async () => answer }); return null; };
  const see = async (channel, answer) => { const mounted = await harness.mount(harness.html`<${Probe} channel=${channel} answer=${answer} />`); await harness.act(async () => { await new Promise((done) => { setTimeout(done, 0); }); }); await mounted.unmount(); return seen; };
  const open = { id: 'ch_1', kind: 'topic', group: 'web', name: 'plans', version: 1 };
  const guest = await see(open, { members: [{ id: 'agt_s', name: 'sam', steward: true }], steward: true });
  assert.deepEqual(guest.members.map(({ id, steward = false, byRole = false }) => [id, steward, byRole]), [['agt_a', false, false], ['agt_b', false, false], ['agt_s', true, true]]);
  assert.equal(adminItem({ channel: open, id: 'agt_s', name: 'sam', members: guest.members, actions: {} }), null, 'a role is no admin');
  const own = await see(open, { members: [{ id: 'agt_a', name: 'ann', steward: true }], steward: true });
  assert.deepEqual(own.members.filter(({ steward }) => steward).map(({ id, byRole = false }) => [id, byRole]), [['agt_a', false]]);
  // As the daemon says it, through the page's own API.
  const { createChatAPI } = await harness.importDashboardModule('js/chat-tab-api.js');
  const api = createChatAPI({ fetchImpl: async () => ({ ok: true, status: 200, json: async () => ({ channel: open, members: [], pending: [], steward: true }), text: async () => '' }) });
  assert.equal((await see(open, await api.members('ch_1'))).vacant, true);

  const out = []; const said = [];
  const actions = createChatActions({ api: { takeOut: async (_, id) => out.push(id) }, state: { refresh: async () => {} }, notify: (text) => said.push(text) });
  await actions.takeOut(open, guest.members[2]);
  await actions.takeOut(open, { ...guest.members[2], invited: true, byRole: false });
  await actions.takeOut(open, own.members[0]);
  await actions.takeOut(open, { steward: true });
  assert.deepEqual(out, ['steward', 'agt_s', 'steward', 'steward', 'steward']);
  assert.deepEqual(said, ['sam is no longer in plans.', 'sam is no longer in plans.', 'The Steward is no longer in plans. ann stays, as one of web.', 'The Steward is no longer in plans.']);
});

test('the Steward stands first among those to add, and is not invited', async (t) => {
  const harness = await createPreactHarness(t);
  const { InviteDialog } = await harness.importDashboardModule('js/chat-tab-manage.js');
  const channel = { id: 'ch_1', kind: 'topic', name: 'plans', no_group: true, private: true, version: 1 };
  const shown = async (steward) => {
    const mounted = await harness.mount(harness.html`<${InviteDialog} channel=${channel} snapshot=${snapshot} actions=${{ members: async () => ({ members: [], steward }) }} onClose=${() => {}} />`);
    const doc = mounted.container.ownerDocument;
    await harness.act(async () => { await new Promise((done) => { setTimeout(done, 0); }); });
    const rows = () => [...doc.querySelectorAll('.chat-invite-list label')].map((one) => one.textContent.trim());
    const add = rows();
    await harness.act(() => [...doc.querySelectorAll('.chat-how button')].find((one) => one.textContent === 'Invite').click());
    const invite = rows();
    assert.doesNotMatch(doc.querySelector('.chat-invite-list').textContent, /guests/, 'all are the same in no group');
    await mounted.unmount();
    return [add, invite];
  };
  const [add, invite] = await shown(false);
  assert.match(add[0], /✦ Steward.*sam now/);
  assert.equal(add.length, 4);
  assert.equal(invite.length, 3);
  assert.equal((await shown(true))[0].length, 3, 'not twice');
});
