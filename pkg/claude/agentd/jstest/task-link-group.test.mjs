// A link to a task whose board is not drawn (task-link-group.js, docs/taskboard.md "A task's
// link"): the Groups filter does not hide its group from it, and a group or a node that isn't
// there is said.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const HUB = 'inst_hub00001';
const group = (name, extra = {}) => ({ name, members: [], online: 0, ...extra });
const until = async (check, what) => {
  for (let i = 0; i < 200; i += 1) {
    if (check()) return;
    await new Promise((r) => setTimeout(r, 10));
  }
  assert.fail(`timed out waiting for ${what}`);
};

async function setup(t, { groups = null, fleet = null, listing = null, refresh = null } = {}) {
  const harness = await createPreactHarness(t);
  const [route, overlays, { registerFeatureState }, { createGroupsState, buildGroupsView }, { setFusedGroupListing }, { shellState }, { dashboardState }, { setSelfNode }] = await Promise.all(
    ['task-route', 'overlay-routes', 'feature-state-registry', 'groups-state', 'group-order', 'shell-state', 'snapshot-store', 'node-api'].map((name) => harness.importDashboardModule(`js/${name}.js`)));
  const kept = new Map([['tclaude.dash.filter.groups', 'zzz']]);
  const prefs = { getItem: (key) => kept.get(key) ?? null, setItem: (key, value) => { kept.set(key, value); }, removeItem: (key) => { kept.delete(key); } };
  const state = createGroupsState({ prefs, resetOffsets: () => {}, reorder: (list) => list });
  state.initialize();
  if (groups) state.publish({ groups });
  dashboardState.activeTab.value = 'groups';
  const undo = [registerFeatureState('groups', state)];
  const scope = harness.signals.signal(fleet);
  setSelfNode(fleet ? 'inst_desk0001' : '');
  if (fleet) undo.push(registerFeatureState('fleet', { view: scope }));
  if (refresh) undo.push(registerFeatureState('groups-actions', { refresh: () => refresh(state) }));
  const merged = { current: listing };
  undo.push(setFusedGroupListing(() => merged.current));
  t.after(() => { overlays.restoreOverlays({}); undo.forEach((fn) => fn?.()); setSelfNode(''); dashboardState.activeTab.value = 'groups'; });
  const before = shellState.toast.value.id;
  const said = () => (shellState.toast.value.id === before ? '' : shellState.toast.value.message);
  return { buildGroupsView, route, overlays, state, kept, said, dashboardState, merged, scope, shown: () => state.view.value.groups.map((g) => g.name) };
}

const peers = (extra = {}) => ({ statusLoaded: true, fused: 'all', fleet: { self: { id: 'inst_desk0001', name: 'desk', local: true, online: true }, peers: [{ id: HUB, name: 'hub', online: true, ...extra }] } });
const hubNode = { id: HUB, name: 'hub' };
const deskNode = { id: 'inst_desk0001', name: 'desk', local: true, page: true };
const soon = () => Date.now() + 60_000;

for (const kind of ['task', 'card']) {
  test(`a link to a ${kind} shows the group that the filter hides until the tab is left, and the filter stays`, async (t) => {
    const m = await setup(t, { groups: [group('crew'), group('other')] });
    assert.deepEqual(m.shown(), []);
    m.overlays.restoreOverlays({ [kind]: 'tk_1:crew' });
    await until(() => m.shown().length, 'the group');
    assert.deepEqual(m.shown(), ['crew']);
    assert.equal(m.state.query.value, 'zzz');
    m.dashboardState.activeTab.value = 'chat';
    m.dashboardState.activeTab.value = 'groups';
    assert.deepEqual(m.shown(), [], 'the next visit is filtered again');
    assert.equal(m.kept.get('tclaude.dash.filter.groups'), 'zzz');
    assert.equal(m.said(), '');
  });

  test(`a link to a ${kind} of a group that isn't there says so once the groups are read again, and leaves the address`, async (t) => {
    let reads = 0;
    const m = await setup(t, { groups: [group('crew')], refresh: async () => { reads += 1; } });
    m.overlays.restoreOverlays({ [kind]: 'tk_1:gone' });
    await until(m.said, 'the notice');
    assert.equal(m.said(), 'There is no group “gone” here.');
    assert.equal(reads, 1);
    assert.equal(m.overlays.overlayParams()[kind], '');
    assert.equal(m.state.held.value, null);
  });
}

test('a group newer than the snapshot is found, and a snapshot that is not there yet is waited for', async (t) => {
  const m = await setup(t, { refresh: async (state) => { state.publish({ groups: [group('crew'), group('new')] }); } });
  m.overlays.restoreOverlays({ task: 'tk_1:new' });
  await until(() => m.state.held.value, 'the hold');
  assert.equal(m.said(), '');
  m.state.publish({ groups: [group('crew')] });
  await until(() => m.shown().length, 'the group');
  assert.deepEqual(m.shown(), ['new']);
  assert.equal(m.said(), '');
});

test('the operator\'s own filter ends the hold', async (t) => {
  const m = await setup(t, { groups: [group('crew')] });
  m.overlays.restoreOverlays({ card: 'tk_1:crew' });
  await until(() => m.shown().length, 'the group');
  m.state.setQuery('yyy');
  assert.deepEqual(m.shown(), []);
});

for (const [what, fleet, listing, says] of [
  ['is offline', peers({ online: false }), { groups: [], fleet_nodes: [{ node: hubNode, loaded: false }] }, 'hub is offline, so its group “crew” can\'t be shown.'],
  ['doesn\'t answer', peers(), { groups: [], fleet_nodes: [{ node: hubNode, loaded: false, failure: { status: 502 }, failures: 2 }] }, 'hub doesn\'t answer, so its group “crew” can\'t be shown.'],
  ['has no such group', peers(), { groups: [group('ops@hub', { fleet_node: hubNode })], fleet_nodes: [{ node: hubNode, loaded: true, receivedAt: soon() }] }, 'There is no group “crew” on hub.'],
  ['is not on the page', { ...peers(), fused: null }, null, 'The group “crew” is on hub, which this page doesn\'t show. Pick hub at the top.'],
  ['is not linked', { ...peers(), fleet: { ...peers().fleet, peers: [] } }, null, 'The group “crew” is on a node that isn\'t linked here.'],
]) {
  test(`a link to a task on a node that ${what} says so`, async (t) => {
    const m = await setup(t, { groups: [group('crew')], fleet, listing });
    m.overlays.restoreOverlays({ task: `tk_1@${HUB}:crew` });
    await until(m.said, 'the notice');
    assert.equal(m.said(), says);
    assert.equal(m.route.taskRoute.value, null);
  });
}

test('a linked node\'s group is waited for, unfolded when it comes, and listed in the merged view whatever the filter', async (t) => {
  const crew = group('crew@hub', { fleet_node: hubNode });
  const m = await setup(t, { groups: [group('crew')], fleet: peers(), listing: { groups: [], fleet_nodes: [{ node: hubNode, loaded: false }] } });
  let renders = 0;
  const stop = m.state.renderRevision.subscribe(() => { renders += 1; });
  t.after(stop);
  m.overlays.restoreOverlays({ task: `tk_1@${HUB}:crew` });
  await until(() => m.state.held.value, 'the hold');
  const asked = renders;
  assert.deepEqual(m.shown(), [], 'the group of the same name here is not the one');
  m.merged.current = { groups: [crew], fleet_nodes: [{ node: hubNode, loaded: true }] };
  await until(() => renders > asked, 'the unfolding');
  assert.deepEqual(m.buildGroupsView(m.merged.current, {}, 'zzz', (list) => list, m.state.held.value).groups.map((g) => g.name), ['crew@hub']);
  assert.equal(m.said(), '');
});

// quiet lets the link be looked for a few times more, and nothing may be said of it.
const quiet = async (m, value) => {
  const end = Date.now() + 450;
  await until(() => Date.now() > end, 'some looks');
  assert.equal(m.said(), '');
  assert.equal(m.route.formatTaskRoute(m.route.taskRoute.value), value);
};

test('several nodes: a group of the page\'s own node is unfolded once the list has it', async (t) => {
  const crew = group('crew@desk', { fleet_node: deskNode });
  const m = await setup(t, { groups: [group('crew')], fleet: { ...peers(), statusLoaded: false, fleet: null } });
  let renders = 0;
  t.after(m.state.renderRevision.subscribe(() => { renders += 1; }));
  m.overlays.restoreOverlays({ task: 'tk_1:crew' });
  await quiet(m, 'tk_1:crew');
  const asked = renders;
  m.merged.current = { groups: [crew], fleet_nodes: [{ node: deskNode, loaded: true, receivedAt: 0 }] };
  m.scope.value = peers();
  await until(() => renders > asked, 'the unfolding');
  assert.deepEqual(m.buildGroupsView(m.merged.current, {}, 'zzz', (list) => list, m.state.held.value).groups.map((g) => g.name), ['crew@desk']);
});

test('several nodes without the page\'s own: a link to a group of it says so', async (t) => {
  const m = await setup(t, { groups: [group('crew')], fleet: { ...peers(), fused: [HUB, 'inst_lab00001'] }, listing: { groups: [], fleet_nodes: [] } });
  m.overlays.restoreOverlays({ task: 'tk_1:crew' });
  await until(m.said, 'the notice');
  assert.equal(m.said(), 'The group “crew” is on desk, which this page doesn\'t show. Pick desk at the top.');
});

for (const [what, fleet, node] of [
  ['the fleet', { ...peers(), fleet: null }, null],
  ['a node', peers(), { node: hubNode, loaded: false, failure: { status: 502 }, failures: 1 }],
  ['an older list, without the group,', peers(), { node: hubNode, loaded: true, receivedAt: 1 }],
]) {
  test(`one failed or old read of ${what} says nothing of a link`, async (t) => {
    const m = await setup(t, { groups: [], fleet, listing: { groups: [], fleet_nodes: node ? [node] : [] } });
    m.overlays.restoreOverlays({ task: `tk_1@${HUB}:crew` });
    await quiet(m, `tk_1@${HUB}:crew`);
  });
}

test('in another tab nothing is held or said, and back in Groups the link goes on', async (t) => {
  const m = await setup(t, { groups: [], fleet: peers(), listing: { groups: [], fleet_nodes: [{ node: hubNode, loaded: false }] } });
  m.overlays.restoreOverlays({ task: `tk_1@${HUB}:crew` });
  await until(() => m.state.held.value, 'the hold');
  m.dashboardState.activeTab.value = 'chat';
  m.merged.current = { groups: [], fleet_nodes: [{ node: hubNode, loaded: true, receivedAt: soon() }] };
  await quiet(m, `tk_1@${HUB}:crew`);
  assert.equal(m.state.held.value, null);
  m.dashboardState.activeTab.value = 'groups';
  await until(m.said, 'the notice');
  assert.equal(m.said(), 'There is no group “crew” on hub.');
});
