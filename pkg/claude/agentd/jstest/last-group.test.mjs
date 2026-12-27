// js/last-group.js: the group that a spawn from the command palette starts with, with the real
// chat state and palette around it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const channel = (id, group, extra = {}) => ({ id, address: `ch:${group}/${id}`, kind: 'main', group, name: group, version: 1, last_seq: 1, ...extra });
const CHANNELS = [channel('ch_shop', 'shop'), channel('ch_launch', 'shop', { kind: 'topic', name: 'launch' }), channel('ch_data', 'data'),
  channel('ch_free', '', { kind: 'topic', name: 'free', no_group: true }), channel('dm_1', '', { kind: 'direct', address: 'dm:agt_1', name: 'ann' })];

async function setup(t, { home = false } = {}) {
  // Before the harness's own, which takes the document away.
  const cleanups = [];
  t.after(() => { for (const run of cleanups) run(); });
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', 'export let lastSnapshot = null; export function setLastSnapshot(v) { lastSnapshot=v; } export function webTerminalDefault() { return false; }');
  await harness.replaceDashboardModule('js/agent-spawn-controller.js', 'export const opened = []; export function openAgentSpawnModal(options) { opened.push(options); } export function openRemoteAgentSpawn() {} export function refreshAgentSpawnSandboxPolicy() {} export function registerAgentSpawnController() {}');
  harness.document.body.innerHTML = '<nav><button data-tab="groups"></button><button data-tab="chat" class="active"></button></nav><div id="chat"></div><div id="badge"></div>';
  const [{ mountChatTab }, { createChatState }, { buildCommands }, { opened }, last] = await Promise.all(
    ['chat-tab-island', 'chat-tab-state', 'palette', 'agent-spawn-controller', 'last-group'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  const { signal } = harness.signals;
  const api = {
    channels: async () => CHANNELS, waiting: async () => ({ rows: [], more: false }), threads: async () => ({ rows: [], more: false }),
    history: async (id) => ({ channel: CHANNELS.find((one) => one.id === id), posts: [], more: false }),
    thread: async () => ({ channel: CHANNELS[1], first: null, posts: [], more: false }), openDirect: async () => {}, search: async () => ({}),
    read: async () => CHANNELS[0],
  };
  const state = createChatState({ api, home, live: { isOpen: () => true, start() {}, stop() {} }, timers: { setTimeout: () => 1, clearTimeout() {} } });
  const snapshot = { chat: { waiting: 0 }, groups: ['shop', 'data', 'other'].map((name) => ({ name, members: [] })), agents: [], profiles: [{ name: 'reviewer', harness: 'claude' }], harnesses: [{ name: 'claude' }] };
  const dashboard = { snapshot: signal(snapshot), activeTab: signal('chat') };
  const doc = harness.document;
  await harness.act(() => mountChatTab({ host: doc.querySelector('#chat'), badgeHost: doc.querySelector('#badge'), state, actions: {}, dashboard, doc, Tab: () => null, width: null,
    presence: { here: () => true, stop() {} }, registerCleanup: (run) => cleanups.push(run) }));
  const settle = () => harness.act(async () => { for (let i = 0; i < 60; i += 1) await Promise.resolve(); });
  await settle();
  const go = async (...args) => { await harness.act(() => state.show(...args)); await settle(); };
  const tab = (name) => { for (const one of doc.querySelectorAll('nav [data-tab]')) one.classList.toggle('active', one.dataset.tab === name); };
  // What the palette offers now: the group of the plain command, and of the one with a profile.
  const offers = () => {
    const commands = buildCommands(snapshot);
    const plain = commands.find(({ label }) => label === 'Spawn agent…');
    const profile = commands.find(({ label }) => label === 'Spawn reviewer…');
    opened.length = 0;
    plain.run();
    profile.run();
    const [a, b] = opened;
    assert.equal(a.groupName ?? b.groupName, undefined, 'it can be changed in the form');
    assert.equal(b.defaultGroup, a.defaultGroup || '');
    assert.equal(b.profileName, 'reviewer');
    if (a.defaultGroup) { assert.match(plain.hint, new RegExp(`defaults to ${a.defaultGroup} `)); assert.match(profile.hint, new RegExp(`· ${a.defaultGroup}`)); }
    return a.defaultGroup || '';
  };
  const restore = async (selection, chosen, item = '') => {
    await harness.act(() => doc.dispatchEvent(new harness.window.CustomEvent('tclaude:restore-location', { detail: { location: { tab: 'chat', selection, item }, chosen } })));
    await settle();
  };
  return { go, tab, offers, restore, state, last, settle, harness };
}

test('in the Chat tab a spawn starts with the group of the open channel', async (t) => {
  const { go, offers, last, tab } = await setup(t);
  await go({ channel: 'ch_data' });
  assert.equal(offers(), 'data');
  await go({ channel: 'ch_launch' });
  assert.equal(offers(), 'shop', 'a channel further down in it');
  await go({ channel: 'ch_launch', thread: 'po_1' });
  assert.equal(offers(), 'shop', 'with a thread open');
  last.recordGroupInteraction('other');
  assert.equal(offers(), 'shop', 'whatever was touched in another tab since');
  tab('groups');
  assert.equal(offers(), 'other', 'which counts there');
});

test('with no channel of a group open it is the group that was open last in the chat', async (t) => {
  const { go, offers, last } = await setup(t);
  await go({ channel: 'ch_data' });
  last.recordGroupInteraction('other');
  for (const where of [{ channel: 'dm_1' }, { channel: 'ch_free' }, { page: 'threads' }, { page: 'waiting' }, { page: 'search', item: '' }, { page: 'elsewhere', item: 'po_12ab@laptop' }]) {
    await go(where);
    assert.equal(offers(), 'data', JSON.stringify(where));
  }
});

test('a channel that the operator opens counts in the other tabs too, one that the page opens does not', async (t) => {
  const { go, offers, last, tab, restore, state } = await setup(t);
  assert.equal(state.open.value.channel, 'ch_data', 'the page opened one at the start');
  assert.equal(offers(), 'data');
  assert.equal(last.lastInteractedGroup(), '');
  await restore('ch_shop', false);
  assert.equal(offers(), 'shop');
  assert.equal(last.lastInteractedGroup(), '', 'Back, or a reload');
  await go({ channel: 'ch_data' });
  assert.equal(last.lastInteractedGroup(), 'data', 'a click');
  await restore('ch_launch', true);
  assert.equal(last.lastInteractedGroup(), 'shop', 'a link or a command from another tab');
  tab('groups');
  assert.equal(offers(), 'shop');
  // Touched in Groups since: what the chat still shows doesn't take it back.
  last.recordGroupInteraction('other');
  await go({ channel: 'ch_launch', thread: '', closing: true });
  await restore('ch_data', false);
  assert.equal(offers(), 'other');
});

test('a group that is gone is passed over', async (t) => {
  const { last } = await setup(t);
  last.recordChatGroup('gone');
  last.recordGroupInteraction('shop');
  const groups = [{ name: 'shop' }];
  assert.deepEqual(last.spawnDefaultGroup(groups, { inChat: true }), { name: 'shop', fromChat: false });
  assert.deepEqual(last.spawnDefaultGroup([], { inChat: true }), { name: '', fromChat: false });
});
