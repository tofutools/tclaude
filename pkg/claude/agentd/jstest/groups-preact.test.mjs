import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent, assertSameNode } from './assertions.mjs';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

function memoryPrefs(initial = {}) {
  const values = new Map(Object.entries(initial));
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function snapshot(groups) {
  return {
    groups,
    pending: [],
    ungrouped: [],
    retired: [],
    conversations: [],
    replaced: [],
    paging: {},
    activity_bots: { regular: 'emoji', slop: 'off', wizard: 'off' },
  };
}

function stateDependencies() {
  return {
    columns: {
      list: () => [{ key: 'id', label: 'ID' }, { key: 'role', label: 'Role' }],
      hidden: () => false,
      setHidden: () => {},
      deviationCount: () => 0,
    },
    reorder: (groups) => groups,
  };
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}

async function mountGroups(t, harness, groups, actions, prefsInitial = {}) {
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({
    prefs: memoryPrefs({
      'tclaude.dash.ungrouped.groups': '0',
      'tclaude.dash.retired.groups': '0',
      ...prefsInitial,
    }),
    resetOffsets: () => {},
    ...stateDependencies(),
  });
  state.initialize();
  state.publish(snapshot(groups));
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${GroupsList} host=${host} state=${state} actions=${actions} />
  `, host);
  t.after(() => host.remove());
  return { state, host, mounted };
}

test('opaque slop host safely retakes nested-root ownership after an imperative pull', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const [{ SlopMachine }, { bindSlopMachineClicks }] = await Promise.all([
    harness.importDashboardModule('js/groups-member-table.js'),
    harness.importDashboardModule('js/slop-fx.js'),
  ]);
  harness.document.body.classList.add('slop');
  const mounted = await harness.mount(harness.html`
    <${SlopMachine} state=${{ status: 'working' }} online=${true} conv="old-conv" />
  `);
  bindSlopMachineClicks();

  const machine = mounted.container.querySelector('.slop-machine');
  harness.fireEvent(machine, 'click', { button: 0 });
  assert.equal(machine.dataset.status, 'pull-spinning');
  assert.equal(machine.querySelectorAll('.slop-pull-reel').length, 3,
    'slop-fx replaces nested-root children with its imperative pull DOM');

  await assert.doesNotReject(() => mounted.rerender(harness.html`
    <${SlopMachine} state=${{ status: 'idle' }} online=${true} conv="new-conv" />
  `));
  assertSameNode(mounted.container.querySelector('.slop-machine'), machine,
    'the parent Preact owner preserves the opaque outer host');
  assert.equal(machine.dataset.status, 'idle');
  assert.equal(machine.dataset.conv, 'new-conv');
  assert.equal(machine.querySelectorAll('.slop-reels-root').length, 1,
    'the status edge installs exactly one fresh nested root');
  assert.equal(machine.querySelectorAll('.slop-reel').length, 3);
  assertAbsent(machine.querySelector('.slop-pull-reel'), 'no imperative pull DOM survives the ownership hand-back');

  // Exercise the old pull's complete 900ms settle + 1800ms restore window.
  // Neither delayed callback may overwrite the newer status/conv identity.
  await pass(2850);
  assert.equal(machine.dataset.status, 'idle');
  assert.equal(machine.dataset.conv, 'new-conv');
  assert.equal(machine.querySelectorAll('.slop-reels-root').length, 1);
  assert.equal(machine.querySelectorAll('.slop-reel').length, 3);
  assertAbsent(machine.querySelector('.slop-pull-reel'), 'all stale pull timers leave the newer nested root untouched');

  await assert.doesNotReject(() => mounted.unmount());
  assertAbsent(mounted.container.querySelector('.slop-machine'));
  assertAbsent(mounted.container.querySelector('.slop-pull-reel'), 'unmount leaves no mutated pull DOM behind');
});

test('Copilot member harness line shows native credits with subscription value', async (t) => {
  const harness = await createPreactHarness(t);
  const { HarnessLine } = await harness.importDashboardModule('js/groups-member-table.js');
  const member = {
    conv_id: 'conv-copilot', online: true,
    state: {
      harness: 'copilot', model: 'gpt-5', virtual_cost_usd: 0.43,
      virtual_cost_credits: 43,
    },
  };
  const mounted = await harness.mount(harness.html`<${HarnessLine} member=${member} snapshot=${{}} />`);
  const line = mounted.container.querySelector('.agent-harness');
  assert.ok(line.querySelector('.harness-mark[data-harness-mark="copilot"]'));
  assert.match(line.textContent, /·gpt-5≈\$0\.43/);
  assert.match(line.title, /WHAT-IF cost this session: 43 credits — \$0\.43 subscription value/);
  assert.match(line.querySelector('.harness-cost-whatif').title,
    /43 credits — \$0\.43 subscription value/);
  await mounted.unmount();
});

test('activity status hides app-server provenance but keeps meaningful details', async (t) => {
  const harness = await createPreactHarness(t);
  const { statusInfo } = await harness.importDashboardModule('js/agent-status.js');

  const idle = statusInfo({ status: 'idle', status_detail: 'app-server snapshot' }, true);
  assert.equal(idle.status, 'idle');
  assert.equal(idle.detail, '');
  assert.equal(idle.title, 'idle');

  const working = statusInfo({ status: 'working', status_detail: 'app-server reconnect' }, true);
  assert.equal(working.title, 'working', 'changing the observer source does not change the primary label');

  const tool = statusInfo({ status: 'working', status_detail: 'Bash' }, true);
  assert.equal(tool.detail, 'Bash');
  assert.equal(tool.title, 'working: Bash', 'meaningful operational detail remains visible');

  const error = statusInfo({ status: 'error', status_detail: 'app-server connection refused' }, true);
  assert.equal(error.detail, 'app-server connection refused',
    'operational details sharing the provenance prefix remain visible');
  assert.equal(error.title, 'error: app-server connection refused');
});

test('stale jackpot hold cleanup cannot mark or overwrite a newer slop identity', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const [{ SlopMachine }, { bindSlopMachineClicks }] = await Promise.all([
    harness.importDashboardModule('js/groups-member-table.js'),
    harness.importDashboardModule('js/slop-fx.js'),
  ]);
  const savedRandom = Math.random;
  Math.random = () => 0; // randomCombo's jackpot branch.
  t.after(() => { Math.random = savedRandom; });
  harness.document.body.classList.add('slop');
  const mounted = await harness.mount(harness.html`
    <${SlopMachine} state=${{ status: 'working' }} online=${true} conv="jackpot-old" />
  `);
  bindSlopMachineClicks();

  const machine = mounted.container.querySelector('.slop-machine');
  harness.fireEvent(machine, 'click', { button: 0 });
  await pass(950);
  assert.equal(machine.dataset.status, 'pull-stopped');
  assert.equal(machine.classList.contains('slop-pull-win'), true,
    'the forced jackpot enters its imperative hold phase');

  await mounted.rerender(harness.html`
    <${SlopMachine} state=${{ status: 'idle' }} online=${true} conv="jackpot-new" />
  `);
  assert.equal(machine.dataset.status, 'idle');
  assert.equal(machine.dataset.conv, 'jackpot-new');
  assert.equal(machine.classList.contains('slop-pull-win'), true,
    'Preact intentionally leaves the unchanged imperative class for token cleanup');

  await pass(1850);
  assert.equal(machine.classList.contains('slop-pull-win'), false,
    'the current stale token clears its win class even after losing DOM ownership');
  assert.equal(machine.dataset.status, 'idle');
  assert.equal(machine.dataset.conv, 'jackpot-new');
  assert.equal(machine.querySelectorAll('.slop-reels-root').length, 1);
  assert.equal(machine.querySelectorAll('.slop-reel').length, 3);
  assertAbsent(machine.querySelector('.slop-pull-reel'));
  await mounted.unmount();
});

test('Groups list preserves keyed disclosure, focus and nodes across reorder/activity polls', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const prefs = memoryPrefs({
    'tclaude.dash.ungrouped.groups': '0',
    'tclaude.dash.retired.groups': '0',
  });
  const state = createGroupsState({ prefs, resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  state.publish(snapshot([
    { name: 'alpha', descr: 'old', members: [{ conv_id: 'alpha-member', title: 'Alpha member', online: true, state: { status: 'working' } }] },
    { name: 'beta', members: [{ conv_id: 'beta-member', title: 'Beta member', online: true, state: { status: 'idle' } }] },
  ]));
  const actions = { sort: () => {}, page: () => {}, setPageSize: () => {} };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${GroupsList}
      host=${host}
      state=${state}
      actions=${actions}
    />
  `, host);

  const alpha = host.querySelector('.group-box[data-group-key="alpha"]');
  const beta = host.querySelector('.group-box[data-group-key="beta"]');
  const inspect = getByRole(alpha, 'button', { name: 'Alpha member' });
  const descr = alpha.querySelector('.group-descr');
  await harness.act(() => alpha.querySelector(':scope > .group-summary > .group-toggle').click());
  assert.equal(alpha.classList.contains('open'), true, 'the fold button opens the group');
  inspect.focus();

  await harness.act(() => harness.fireEvent(descr, 'click'));
  const editor = alpha.querySelector('.group-descr-input');
  await harness.input(editor, 'draft survives poll');

  await harness.act(() => state.publish(snapshot([
    { name: 'beta', members: [{ conv_id: 'beta-member', title: 'Beta member', online: true, state: { status: 'awaiting_input' } }] },
    { name: 'alpha', descr: 'new', members: [{ conv_id: 'alpha-member', title: 'Alpha member', online: true, state: { status: 'working' } }] },
  ])));

  assertSameNode(host.querySelector('.group-box[data-group-key="alpha"]'), alpha);
  assertSameNode(host.querySelector('.group-box[data-group-key="beta"]'), beta);
  assertSameNode(host.querySelector('.group-box[data-group-key]'), beta, 'snapshot reorder moves keyed nodes');
  assert.equal(alpha.classList.contains('open'), true, 'disclosure state is not reset by a reorder');
  assertSameNode(alpha.querySelector('.group-descr-input'), editor, 'native inline editor identity survives publish');
  assert.equal(editor.value, 'draft survives poll', 'poll data cannot overwrite a live draft');
  assert.ok(beta.querySelector('.group-activity'));
  await harness.act(() => harness.fireEvent(editor, 'keydown', { key: 'Escape' }));
  assert.match(alpha.querySelector('.group-descr').textContent, /new/, 'cancel reveals the latest published value');
  inspect.focus();

  harness.document.body.classList.add('wizard');
  await harness.act(() => harness.document.dispatchEvent(new harness.window.CustomEvent(
    'tclaude:wizard', { detail: { active: true } },
  )));
  assertSameNode(host.querySelector('.group-box[data-group-key="alpha"]'), alpha,
    'the theme repaint preserves keyed group disclosure identity');

  const machine = beta.querySelector('.slop-machine');
  const activeReel = harness.document.createElement('span');
  activeReel.textContent = 'spinning';
  machine.replaceChildren(activeReel); // manual reel pull installs foreign children
  await harness.act(() => state.publish(snapshot([
    { name: 'beta', members: [{ conv_id: 'beta-member', title: 'Beta member', online: true, state: { status: 'awaiting_input' } }] },
    { name: 'alpha', descr: 'new', members: [{ conv_id: 'alpha-member', title: 'Alpha member', online: true, state: { status: 'working' } }] },
  ])));
  assertSameNode(machine.firstElementChild, activeReel,
    'a same-status publish preserves an in-flight imperative reel pull');

  await harness.act(() => state.publish(snapshot([
    { name: 'beta', members: [{ conv_id: 'beta-member', title: 'Beta member', online: true, state: { status: 'idle' } }] },
    { name: 'alpha', descr: 'new', members: [{ conv_id: 'alpha-member', title: 'Alpha member', online: true, state: { status: 'working' } }] },
  ])));
  assert.equal(machine.dataset.status, 'idle');
  assert.equal(machine.querySelector('.slop-reel').textContent, '7️⃣',
    'a changed status replaces imperative reel children after a manual pull');

  await harness.act(() => state.publish(snapshot([
    { name: 'beta', members: [] },
    { name: 'alpha', descr: 'new', members: [{ conv_id: 'alpha-member', title: 'Alpha member', online: true, state: { status: 'working' } }] },
  ])));
  assertSameNode(harness.document.activeElement, inspect,
    'a neighboring activity chip disappearing does not replace the keyed action');

  await mounted.unmount();
  host.remove();
});

test('Groups hover state follows semantic keys across polls and clears on disappearance', async (t) => {
  const harness = await createPreactHarness(t);
  const actions = { sort: () => {}, page: () => {}, setPageSize: () => {} };
  const alpha = {
    name: 'alpha', members: [{ conv_id: 'a', online: true, state: { status: 'working' } }],
  };
  const beta = { name: 'beta', members: [] };
  const { state, host, mounted } = await mountGroups(t, harness, [alpha, beta], actions);
  const alphaNode = host.querySelector('.group-box[data-group-key="alpha"]');
  const summary = alphaNode.querySelector(':scope > .group-summary');
  const name = summary.querySelector('.group-name');
  const activity = summary.querySelector('.group-activity');

  await harness.act(() => harness.fireEvent(name, 'mouseover', {
    relatedTarget: harness.document.body,
  }));
  assert.equal(alphaNode.classList.contains('quick-hover'), true);
  await harness.act(() => harness.fireEvent(activity, 'mouseover', { relatedTarget: name }));
  assert.equal(alphaNode.classList.contains('quick-hover'), true,
    'movement within one summary does not clear and reapply hover');

  await harness.act(() => state.publish(snapshot([beta, { ...alpha, descr: 'polled' }])));
  assertSameNode(host.querySelector('.group-box[data-group-key="alpha"]'), alphaNode,
    'the keyed group node survives reorder polling');
  assert.equal(alphaNode.classList.contains('quick-hover'), true,
    'semantic hover state is re-stamped after polling reconciliation');

  await harness.act(() => state.publish(snapshot([beta])));
  assertAbsent(host.querySelector('.quick-hover'));
  await harness.act(() => state.publish(snapshot([alpha, beta])));
  assert.equal(host.querySelector('.group-box[data-group-key="alpha"]').classList.contains('quick-hover'), false,
    'a group that disappears clears its hover key before reinsertion');

  await mounted.unmount();
  host.remove();
});

test('Groups saves the offline Steward choice independently and the palette uses it', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export let lastSnapshot = null;
    export function setLastSnapshot(value) { lastSnapshot = value; }
    export function webTerminalDefault() { return false; }
  `);
  const { groupsState, createGroupsState } = await harness.importDashboardModule('js/groups-state.js');
  const { buildCommands } = await harness.importDashboardModule('js/palette.js');
  const roster = snapshot([
    { name: 'steward', scribe: true, online: 0, members: [] },
    { name: 'process-scribe', scribe: true, online: 0, members: [] },
  ]);
  const prefs = memoryPrefs({ 'tclaude.dash.scribe.groups': '1' });
  const state = createGroupsState({ prefs, ...stateDependencies() });
  state.initialize();
  state.publish(roster);
  const visible = () => state.view.value.groups.filter(group => !group.virtual).map(group => group.name);
  const commands = () => {
    groupsState.visibility.value = state.visibility.value;
    return [...new Set(buildCommands(roster).map(cmd => cmd.groupTarget).filter(Boolean))];
  };
  assert.deepEqual(visible(), ['process-scribe']);
  assert.deepEqual(commands(), visible());
  state.setVisible('steward', true);
  state.setVisible('scribe', false);
  assert.deepEqual(visible(), ['steward']);
  assert.deepEqual(commands(), visible());
  const restored = createGroupsState({ prefs, ...stateDependencies() });
  restored.initialize();
  assert.equal(restored.visibility.value.steward, true);
  assert.equal(restored.visibility.value.scribe, false);
});

test('Groups controls own query, visibility, columns, badge and dropdown behavior', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsControls }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  let hiddenRole = false;
  let refreshes = 0;
  let resets = 0;
  const columns = {
    list: () => [{ key: 'role', label: 'Role', wizardLabel: 'Class' }],
    hidden: () => hiddenRole,
    setHidden: (_key, value) => { hiddenRole = value; },
    deviationCount: () => Number(hiddenRole),
  };
  const state = createGroupsState({
    prefs: memoryPrefs(), resetOffsets: () => { resets++; }, columns,
    reorder: (groups) => groups,
  });
  state.initialize();
  assert.equal(state.visibility.value.retired, false,
    'the retired roster is opt-in so its polling endpoint stays idle by default');
  state.publish(snapshot([
    { name: 'alpha', members: [] },
    { name: 'beta', members: [] },
  ]));
  const mounted = await harness.mount(harness.html`
    <${GroupsControls} state=${state} actions=${{ refresh: () => { refreshes++; } }} />
  `);

  const filter = getByRole(mounted.container, 'textbox', { name: 'Filter groups' });
  assert.equal(filter.placeholder, 'Filter groups & members');
  assert.equal(filter.title, 'Matches group name + member title/role/descr/cwd/branch');
  const idleCount = mounted.container.querySelector('#filter-groups-count');
  assert.ok(idleCount.hasAttribute('hidden') && idleCount.textContent === '', 'the live region stays mounted, hidden and empty, while not filtering');
  assert.equal(mounted.container.querySelector('#filter-groups-clear'), null, 'no × while not filtering');
  await harness.input(filter, 'alpha');
  assert.equal(state.view.value.groups.filter((group) => !group.virtual).length, 1);
  assert.equal(mounted.container.querySelector('#filter-groups-count').textContent, '1 / 2');
  assert.ok(mounted.container.querySelector('#filter-groups-clear'));
  assert.equal(resets, 1);

  await harness.act(() => harness.document.dispatchEvent(new harness.window.CustomEvent(
    'tclaude:wizard', { detail: { active: true } },
  )));
  assert.equal(filter.getAttribute('aria-label'), 'Filter parties');
  assert.equal(filter.placeholder, 'Filter parties & heroes');

  const view = getByRole(mounted.container, 'button', { name: '▾ view' });
  await harness.act(() => harness.fireEvent(view, 'click'));
  assert.equal(view.getAttribute('aria-expanded'), 'true');
  assert.ok(mounted.container.querySelector('#filter-groups-view-menu').classList.contains('open'));

  const conversations = mounted.container.querySelector('#filter-groups-conversations');
  conversations.checked = true;
  await harness.act(() => harness.fireEvent(conversations, 'change'));
  assert.equal(state.visibility.value.conversations, true);
  assert.equal(mounted.container.querySelector('#filter-groups-view-badge').textContent, '1');

  const role = mounted.container.querySelector('#filter-groups-col-role');
  const roleLabel = role.closest('label');
  assert.equal(roleLabel.querySelector('.theme-copy-regular').textContent, 'Role');
  assert.equal(roleLabel.querySelector('.theme-copy-wizard').textContent, 'Class');
  assert.equal(roleLabel.title, 'Show the "Class" column');
  harness.document.body.classList.remove('wizard');
  await harness.act(() => harness.document.dispatchEvent(new harness.window.CustomEvent(
    'tclaude:wizard', { detail: { active: false } },
  )));
  assert.equal(roleLabel.title, 'Show the "Role" column', 'the full label tooltip swaps with the theme');
  role.checked = false;
  await harness.act(() => harness.fireEvent(role, 'change'));
  assert.equal(hiddenRole, true);
  assert.equal(mounted.container.querySelector('#filter-groups-view-badge').textContent, '2');

  await pass(275);
  assert.equal(refreshes, 1, 'query and visibility changes share one debounced refresh');
  await harness.act(() => harness.fireEvent(harness.document.body, 'keydown', { key: 'Escape' }));
  assert.equal(view.getAttribute('aria-expanded'), 'false');
  assertSameNode(harness.document.activeElement, view);

  await mounted.unmount();
});

test('native group chrome preserves hierarchy, virtual DnD and shared menu contracts', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }, { dashPrefs }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
    harness.importDashboardModule('js/prefs.js'),
  ]);
  const state = createGroupsState({
    prefs: memoryPrefs({
      'tclaude.dash.ungrouped.groups': '1',
      'tclaude.dash.retired.groups': '1',
    }),
    resetOffsets: () => {},
    ...stateDependencies(),
  });
  state.initialize();
  const chromeSnapshot = ({ pendingAgentID, retiredAgentID, ungroupedOnline = true } = {}) => ({
    ...snapshot([
      {
        name: 'parent', members: [], mission: 'ship it', source_template: 'delivery',
        pending: [{ label: 'spawn-1', name: 'worker', online: true }],
      },
      { name: 'child', parent: 'parent', members: [] },
    ]),
    ungrouped: [{
      conv_id: 'loose', agent_id: 'agt-loose', title: 'Loose', online: ungroupedOnline,
    }],
    pending: [{ label: 'gate-1', name: 'Gated', online: true, agent_id: pendingAgentID }],
    retired: [{ conv_id: 'retired-1', title: 'Retired', agent_id: retiredAgentID }],
    links: [{ id: 7, from: 'parent', to: 'child', mode: 'direct' }],
  });
  state.publish(chromeSnapshot());
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.id = 'groups-list';
  const localActions = [];
  const mounted = await harness.mount(harness.html`<${GroupsList}
    host=${host} state=${state}
    actions=${{
      sort: () => {}, page: () => {}, setPageSize: () => {},
      toggleQuickPin: (group) => localActions.push(['quick', group.name]),
      toggleForceFold: (group) => localActions.push(['force', group.name]),
    }}
  />`, host);

  const parent = host.querySelector('.group-box[data-dnd-target-group="parent"]');
  const child = host.querySelector('.group-box[data-dnd-target-group="child"]');
  await harness.act(() => harness.fireEvent(parent.querySelector(':scope > .group-summary'), 'mouseover', {
    relatedTarget: harness.document.body,
  }));
  assert.equal(parent.classList.contains('quick-hover'), true);
  dashPrefs.syncItem('tclaude.dash.quickpin.parent', '1');
  await harness.act(() => state.rerender());
  assert.equal(parent.classList.contains('quick-pinned'), true);
  dashPrefs.syncItem('tclaude.dash.quickpin.parent', null);
  await harness.act(() => state.rerender());
  assert.equal(parent.classList.contains('quick-hover'), true,
    'unpinning under a stationary cursor re-stamps the tracked hover class');
  assert.ok(parent.querySelector('.group-subgroups').contains(child));
  assert.equal(parent.querySelector('.cog-btn').dataset.act, 'group-menu');
  assert.equal(parent.querySelector('.cog-btn').getAttribute('aria-expanded'), 'false');
  const groupCog = parent.querySelector('.group-header-cog .cog-btn');
  await harness.act(() => harness.fireEvent(groupCog, 'click'));
  const quickPin = parent.querySelector('.group-header-cog button[data-pinned]');
  assert.equal(quickPin.hasAttribute('data-act'), false,
    'component-local presentation state bypasses the root data-act router');
  await harness.act(() => harness.fireEvent(quickPin, 'click'));
  const forceFold = parent.querySelector('.force-fold-btn');
  assert.equal(forceFold.hasAttribute('data-act'), false);
  await harness.act(() => harness.fireEvent(forceFold, 'click'));
  assert.deepEqual(localActions, [['quick', 'parent'], ['force', 'parent']]);
  assert.ok(parent.querySelector('.group-force-block'));
  assert.ok(parent.querySelector('.group-pending-block tr[data-dnd-pending]'));
  assert.ok(parent.querySelector('[data-group-links="parent"] button[data-act="link-edit"]'));
  assert.match(parent.querySelector('[data-act="power-on-group"]').title, /nothing new is created/);
  assert.match(parent.querySelector('[data-act="stand-down-force"]').title, /Not a delete/);
  assert.match(parent.querySelector('[data-act="cleanup-worktrees-group"]').title, /protected/);
  assert.equal(parent.querySelector('[data-act="link-delete"]').title, 'Remove this link');
  assert.equal(host.querySelector('.group-box[data-dnd-target-ungrouped]').dataset.groupKey, ' ungrouped-virtual');
  const loose = host.querySelector('tr[data-dnd-source-ungrouped][data-key="loose"]');
  assert.ok(loose);
  assert.equal(loose.querySelector('.rowname-text').dataset.editorKey,
    'member:virtual:ungrouped:agt-loose:name',
    'virtual member tables contribute their own interaction identity');
  // A row's menu renders its items once it has been opened.
  await harness.act(() => harness.fireEvent(loose.querySelector('.cog-btn'), 'click'));
  const permanentDelete = loose.querySelector('[data-act="delete-agent"]');
  assert.equal(permanentDelete.dataset.agent, 'agt-loose');
  assert.equal(permanentDelete.dataset.conv, 'loose');
  assert.equal(permanentDelete.dataset.label, 'Loose');
  assert.equal(permanentDelete.querySelector('.theme-copy-wizard').textContent, 'erase hero');

  const pending = host.querySelector('tr[data-key="gate-1"]');
  const retired = host.querySelector('tr[data-key="retired-1"]');
  assert.match(pending.querySelector('[data-act="focus-pending"]').title, /startup gate/);
  assert.match(retired.querySelector('[data-act="reinstate-agent"]').title, /Reinstate/);
  await harness.act(() => state.publish(chromeSnapshot({
    pendingAgentID: 'agt-pending', retiredAgentID: 'agt-retired',
  })));
  assertSameNode(host.querySelector('tr[data-key="gate-1"]'), pending,
    'pending row identity stays label-keyed when agent metadata materializes');
  assertSameNode(host.querySelector('tr[data-key="retired-1"]'), retired,
    'retired row identity stays conv-id-keyed when agent metadata materializes');

  assert.match(retired.closest('.group-box').querySelector('.group-virtual-badge').title,
    /Drag an agent here to retire it/);
  const offlineToggle = harness.document.createElement('input');
  offlineToggle.id = 'filter-groups-offline';
  offlineToggle.checked = false;
  harness.document.body.appendChild(offlineToggle);
  harness.document.body.classList.add('wizard');
  await harness.act(() => state.publish(chromeSnapshot({ ungroupedOnline: false })));
  await harness.act(() => harness.document.dispatchEvent(new harness.window.CustomEvent(
    'tclaude:wizard', { detail: { active: true } },
  )));
  const ungrouped = host.querySelector('.group-box[data-dnd-target-ungrouped]');
  assert.match(ungrouped.querySelector('.subtable .theme-copy-wizard').textContent,
    /slumbering hero.*show slumbering/);
  assert.match(ungrouped.querySelector('.group-virtual-badge').title,
    /cannot be renamed, dispelled, whispered to, or scheduled/);

  await harness.act(() => harness.fireEvent(host, 'mouseleave', { relatedTarget: harness.document.body }));
  harness.document.body.classList.remove('wizard');
  offlineToggle.remove();

  await mounted.unmount();
  host.remove();
});

test('Groups list owns sort and virtual-list pager event routing', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({
    prefs: memoryPrefs({
      'tclaude.dash.ungrouped.groups': '0',
      'tclaude.dash.retired.groups': '0',
    }),
    resetOffsets: () => {},
    ...stateDependencies(),
  });
  state.initialize();
  state.publish({ ...snapshot([]), paging: { retired: { total: 80 } } });
  const calls = [];
  const actions = {
    sort: (...args) => calls.push(['sort', ...args]),
    page: (...args) => calls.push(['page', ...args]),
    setPageSize: (...args) => calls.push(['size', ...args]),
  };
  state.setVisible('retired', true);
  state.publish({ ...snapshot([]), retired: [{
    conv_id: 'retired-1', title: 'Retired', retired_at: '2026-01-01T00:00:00Z',
  }], paging: { retired: { offset: 0, limit: 50, total: 80 } } });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`
    <${GroupsList}
      host=${host}
      state=${state}
      actions=${actions}
    />
  `, host);

  await harness.act(() => harness.fireEvent(host.querySelector('th[data-sort-col]'), 'click'));
  await harness.act(() => harness.fireEvent(host.querySelector('button[data-pager="next"]'), 'click'));
  host.querySelector('select option[value="100"]').selected = true;
  await harness.act(() => harness.fireEvent(host.querySelector('select'), 'change'));
  assert.deepEqual(calls, [
    ['sort', 'retired', 'id'],
    ['page', 'retired', 'next', 80],
    ['size', 'retired', '100'],
  ]);

  await mounted.unmount();
  host.remove();
});

test('a member on a harness that cannot rename keeps its subscription badge', async (t) => {
  const harness = await createPreactHarness(t);
  const group = {
    name: 'alpha',
    members: [{
      conv_id: 'fixed', agent_id: 'agt-fixed', title: 'Fixed', online: true,
      state: { harness: 'codex' }, claude_subscription: { peer: 'peer-1', label: 'Sam', held: true },
    }],
  };
  const { state, host, mounted } = await mountGroups(t, harness, [group], { sort: () => {}, page: () => {}, setPageSize: () => {} });
  await harness.act(() => state.publish({
    ...snapshot([group]), harnesses: [{ name: 'codex', can_rename: false }],
  }));
  assert.ok(host.querySelector('tr[data-key="fixed"] .rowname-fixed'), 'the name is not an editor');
  assert.ok(host.querySelector('tr[data-key="fixed"] .rowname [data-subscription="held"]'));
  await mounted.unmount();
});

test('a group menu cycles its offline override and the member list follows', async (t) => {
  const harness = await createPreactHarness(t);
  const group = {
    name: 'alpha',
    members: [
      { conv_id: 'live', agent_id: 'agt-live', title: 'Live', online: true, state: { status: 'idle' } },
      { conv_id: 'gone', agent_id: 'agt-gone', title: 'Gone', online: false, state: {} },
    ],
  };
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const { dashPrefs } = await harness.importDashboardModule('js/prefs.js');
  const { createGroupsActions } = await harness.importDashboardModule('js/groups-actions.js');
  const { state, host, mounted } = await mountGroups(t, harness, [group], {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    cycleGroupOffline: (target) => createGroupsActions({ state, refresh: async () => {} }).cycleGroupOffline(target),
  });
  const item = () => host.querySelector('[data-offline-override]');
  const offlineRow = () => host.querySelector('tr[data-key="gone"]');
  await harness.act(() => harness.fireEvent(host.querySelector('.group-header-cog .cog-btn'), 'click'));
  assert.equal(item().dataset.offlineOverride, 'inherit');
  assert.ok(offlineRow(), 'the tab default shows offline members');

  await harness.act(() => harness.fireEvent(item(), 'click'));
  assert.equal(item().dataset.offlineOverride, 'show');
  assert.ok(offlineRow());

  await harness.act(() => harness.fireEvent(item(), 'click'));
  assert.equal(item().dataset.offlineOverride, 'hide');
  assert.equal(dashPrefs.getItem('tclaude.dash.group.offline.alpha'), 'hide');
  assert.equal(offlineRow(), null, 'hidden for this group whatever the tab default says');

  await harness.act(() => state.publish(snapshot([{ ...group, members: [group.members[1]] }])));
  assert.match(host.querySelector('.group-box[data-group-key="alpha"]').textContent, /⚙ menu hides offline/,
    'with nobody left to show, the note names the control that hid them');
  await harness.act(() => state.publish(snapshot([group])));

  await harness.act(() => harness.fireEvent(item(), 'click'));
  assert.equal(item().dataset.offlineOverride, 'inherit');
  assert.equal(dashPrefs.getItem('tclaude.dash.group.offline.alpha'), null);
  assert.ok(offlineRow());

  await mounted.unmount();
});

test('native group and member menus share dismissal, focus, flip and publish state', async (t) => {
  const harness = await createPreactHarness(t);
  const actions = { sort: () => {}, page: () => {}, setPageSize: () => {} };
  const group = {
    name: 'alpha',
    members: [{
      conv_id: 'member-1', agent_id: 'agt-member-1', title: 'Member one', online: true,
      state: { status: 'idle' },
    }],
  };
  const { state, host, mounted } = await mountGroups(t, harness, [group], actions);
  const details = host.querySelector('.group-box[data-group-key="alpha"]');
  const groupCog = details.querySelector('.group-header-cog .cog-btn');
  const groupMenu = details.querySelector('.group-header-cog .action-menu');
  const memberCog = details.querySelector('tr[data-key="member-1"] .cog-btn');
  const memberMenu = details.querySelector('tr[data-key="member-1"] .action-menu');

  Object.defineProperty(harness.window, 'innerHeight', { configurable: true, value: 700 });
  groupMenu.getBoundingClientRect = () => ({ bottom: 900, height: 180 });
  groupCog.getBoundingClientRect = () => ({ top: 650 });
  await harness.act(() => harness.fireEvent(groupCog, 'click'));
  assert.equal(groupCog.getAttribute('aria-expanded'), 'true');
  assert.equal(groupMenu.classList.contains('open'), true);
  assert.equal(groupMenu.classList.contains('opens-up'), true, 'overflowing menus flip above the cog');

  await harness.act(() => state.publish(snapshot([{
    ...group, descr: 'published while open', members: [{ ...group.members[0], state: { status: 'working' } }],
  }])));
  assertSameNode(details.querySelector('.group-header-cog .action-menu'), groupMenu);
  assert.equal(groupMenu.classList.contains('open'), true, 'keyed menu state survives a snapshot publish');

  await harness.act(() => harness.fireEvent(memberCog, 'click'));
  assert.equal(groupCog.getAttribute('aria-expanded'), 'false');
  assert.equal(groupMenu.classList.contains('open'), false);
  assert.equal(memberCog.getAttribute('aria-expanded'), 'true');
  assert.equal(memberMenu.classList.contains('open'), true, 'member and group menus are mutually exclusive');

  const delegatedItem = memberMenu.querySelector('button[data-act="terminal-chooser"]');
  await harness.act(() => harness.fireEvent(delegatedItem, 'click'));
  assert.equal(delegatedItem.isConnected, true, 'dismissal leaves the delegated action target connected');
  assert.equal(memberMenu.classList.contains('open'), false, 'a menu item dismisses its menu');

  await harness.act(() => harness.fireEvent(memberCog, 'click'));
  await harness.act(() => harness.fireEvent(harness.document.body, 'pointerdown'));
  assert.equal(memberMenu.classList.contains('open'), false, 'outside click dismisses the menu');

  await harness.act(() => harness.fireEvent(groupCog, 'click'));
  const focusedItem = groupMenu.querySelector('button[data-act="add-member"]');
  focusedItem.focus();
  await harness.act(() => harness.fireEvent(harness.document.body, 'keydown', { key: 'Escape' }));
  assert.equal(groupMenu.classList.contains('open'), false);
  assertSameNode(harness.document.activeElement, groupCog, 'Escape returns focus to the owning cog');

  await mounted.unmount();
});

test('multi-group member copies isolate menus, editors, focus and unmount cleanup', async (t) => {
  const harness = await createPreactHarness(t);
  const member = {
    conv_id: 'shared-member', agent_id: 'agt-shared-member', title: 'Shared member', online: true,
    state: { status: 'idle', harness: 'claude' },
  };
  const alpha = { name: 'alpha', members: [member] };
  const beta = { name: 'beta', members: [member] };
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    renameAgent: async () => true,
  };
  const { state, host, mounted } = await mountGroups(t, harness, [alpha, beta], actions);
  const alphaDetails = host.querySelector('.group-box[data-group-key="alpha"]');
  const betaDetails = host.querySelector('.group-box[data-group-key="beta"]');
  const alphaRow = alphaDetails.querySelector('tr[data-key="shared-member"]');
  const betaRow = betaDetails.querySelector('tr[data-key="shared-member"]');
  const alphaCog = alphaRow.querySelector('.cog-btn');
  const betaCog = betaRow.querySelector('.cog-btn');
  const alphaMenu = alphaRow.querySelector('.action-menu');
  const betaMenu = betaRow.querySelector('.action-menu');

  await harness.act(() => harness.fireEvent(alphaCog, 'click'));
  assert.equal(alphaMenu.classList.contains('open'), true);
  assert.equal(betaMenu.classList.contains('open'), false,
    'opening one membership copy does not open the same agent in another group');

  const alphaTrigger = alphaRow.querySelector('.rowname-text');
  await harness.act(() => harness.fireEvent(alphaTrigger, 'click'));
  const alphaInput = alphaRow.querySelector('.rowname-input');
  assert.ok(alphaInput);
  assertAbsent(betaRow.querySelector('.rowname-input'), 'editing one membership copy does not replace the other group copy');
  assert.equal(alphaRow.draggable, false);
  assert.equal(betaRow.draggable, true);
  await harness.act(() => harness.fireEvent(alphaInput, 'keydown', { key: 'Escape' }));
  const restoredAlphaTrigger = alphaRow.querySelector('.rowname-text');
  assertSameNode(harness.document.activeElement, restoredAlphaTrigger);
  assert.equal(restoredAlphaTrigger.dataset.editorKey,
    'member:group:alpha:agt-shared-member:name');

  await harness.act(() => harness.fireEvent(betaCog, 'click'));
  assert.equal(betaMenu.classList.contains('open'), true);
  await harness.act(() => state.publish(snapshot([{
    ...beta, members: [{ ...member, title: 'Published shared member' }],
  }])));
  const survivingBeta = host.querySelector('.group-box[data-group-key="beta"]');
  const survivingCog = survivingBeta.querySelector('tr[data-key="shared-member"] .cog-btn');
  const survivingMenu = survivingBeta.querySelector('tr[data-key="shared-member"] .action-menu');
  assert.equal(survivingMenu.classList.contains('open'), true,
    'removing another membership leaves the surviving menu registration live');
  survivingMenu.querySelector('button[data-act="terminal-chooser"]').focus();
  await harness.act(() => harness.fireEvent(harness.document.body, 'keydown', { key: 'Escape' }));
  assert.equal(survivingMenu.classList.contains('open'), false);
  assertSameNode(harness.document.activeElement, survivingCog,
    'Escape returns focus through the surviving registration after sibling unmount');

  await mounted.unmount();
});

test('native member and group editors preserve drafts, park DnD and surface busy/error state', async (t) => {
  const harness = await createPreactHarness(t);
  const calls = [];
  let renameAgentResult = async () => true;
  let renameGroupResult = async () => true;
  let patchResult = async () => true;
  let profileChoicesResult = async () => [{ value: 'profile-b', label: 'Profile B' }];
  let setProfileResult = async () => true;
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    reportError: (error) => calls.push(['report-error', error.message || String(error)]),
    renameAgent: (member, value) => { calls.push(['rename-agent', member.conv_id, value]); return renameAgentResult(); },
    renameGroup: (group, value) => { calls.push(['rename-group', group.name, value]); return renameGroupResult(); },
    patchGroup: (group, field, value) => { calls.push(['patch', group.name, field, value]); return patchResult(); },
    pickGroupDirectory: async () => false,
    groupProfileChoices: (kind) => { calls.push(['choices', kind]); return profileChoicesResult(); },
    setGroupProfile: (group, kind, name) => { calls.push(['profile', group.name, kind, name]); return setProfileResult(); },
    openNewGroupProfile: (kind, onSaved) => { calls.push(['new-profile', kind, onSaved]); },
  };
  const group = {
    name: 'alpha', descr: 'old descr', default_cwd: '/tmp/old', max_members: 2,
    default_profile: 'profile-a', sandbox_profile: 'sandbox-a',
    members: [{
      conv_id: 'member-1', agent_id: 'agt-member-1', title: 'Member one', online: true,
      state: { status: 'idle', harness: 'claude' },
    }],
  };
  const { state, host, mounted } = await mountGroups(t, harness, [group], actions);
  const details = host.querySelector('.group-box[data-group-key="alpha"]');
  const summary = details.querySelector(':scope > .group-summary');
  const row = details.querySelector('tr[data-key="member-1"]');

  const agentSave = deferred();
  renameAgentResult = () => agentSave.promise;
  await harness.act(() => harness.fireEvent(row.querySelector('.rowname-text'), 'click'));
  const nameInput = row.querySelector('.rowname-input');
  assert.equal(row.draggable, false);
  await harness.input(nameInput, 'Member / draft!');
  assert.equal(row.querySelector('.inline-editor-hint').textContent,
    'will be renamed to “Member - draft”', 'an invalid draft previews its auto-corrected title');
  await harness.input(nameInput, 'Member draft');
  assertAbsent(row.querySelector('.inline-editor-hint'));
  await harness.act(() => state.publish(snapshot([{
    ...group, members: [{ ...group.members[0], title: 'Published title' }],
  }])));
  assertSameNode(row.querySelector('.rowname-input'), nameInput);
  assert.equal(nameInput.value, 'Member draft', 'member rename draft survives a publish');
  harness.fireEvent(nameInput, 'keydown', { key: 'Enter' });
  await Promise.resolve();
  assert.equal(nameInput.disabled, true);
  assert.equal(row.draggable, false, 'member row stays parked throughout persistence');
  await harness.act(() => agentSave.resolve(true));
  await harness.act(() => Promise.resolve());
  assertAbsent(row.querySelector('.rowname-input'));
  assert.equal(row.draggable, true);
  assert.deepEqual(calls.shift(), ['rename-agent', 'member-1', 'Member draft']);

  renameAgentResult = async () => { throw new Error('rename rejected'); };
  await harness.act(() => harness.fireEvent(row.querySelector('.rowname-text'), 'click'));
  const failedName = row.querySelector('.rowname-input');
  await harness.input(failedName, 'Bad title');
  await harness.act(() => harness.fireEvent(failedName, 'keydown', { key: 'Enter' }));
  await harness.act(() => Promise.resolve());
  assert.equal(failedName.disabled, false);
  assert.equal(failedName.getAttribute('aria-invalid'), 'true');
  assert.equal(failedName.title, 'rename rejected');
  await harness.act(() => harness.fireEvent(failedName, 'keydown', { key: 'Escape' }));
  assert.equal(harness.document.activeElement.dataset.editorKey,
    'member:group:alpha:agt-member-1:name');
  calls.shift();

  const descrTrigger = summary.querySelector('.group-descr');
  await harness.act(() => harness.fireEvent(descrTrigger, 'click'));
  const descrInput = summary.querySelector('.group-descr-input');
  await harness.input(descrInput, 'description draft');
  assert.equal(summary.draggable, false);
  await harness.act(() => state.publish(snapshot([{ ...group, descr: 'new poll descr' }])));
  assertSameNode(summary.querySelector('.group-descr-input'), descrInput);
  assert.equal(descrInput.value, 'description draft');
  await harness.act(() => harness.fireEvent(descrInput, 'keydown', { key: 'Escape' }));
  assert.equal(summary.draggable, true);
  assert.equal(harness.document.activeElement.dataset.editorKey, 'group:alpha:descr');

  const cwdSave = deferred();
  patchResult = () => cwdSave.promise;
  const cwdTrigger = summary.querySelector('.group-default-cwd');
  const cwdText = cwdTrigger.querySelector('.qo-text');
  const routedTerminalGestures = [];
  const recordTerminalGesture = (event) => {
    if (event.target.closest('[data-act="group-web-term"]')) routedTerminalGestures.push(event.type);
  };
  harness.document.addEventListener('click', recordTerminalGesture);
  harness.document.addEventListener('contextmenu', recordTerminalGesture);
  t.after(() => {
    harness.document.removeEventListener('click', recordTerminalGesture);
    harness.document.removeEventListener('contextmenu', recordTerminalGesture);
  });
  for (const modifier of ['ctrlKey', 'metaKey']) {
    await harness.act(() => harness.fireEvent(cwdText, 'click', { [modifier]: true }));
    assertAbsent(summary.querySelector('.group-default-cwd-input'));
  }
  harness.fireEvent(cwdText, 'contextmenu', { ctrlKey: true });
  assert.deepEqual(routedTerminalGestures, ['click', 'click', 'contextmenu'],
    'modified path gestures reach the shared terminal action dispatcher');
  await harness.act(() => harness.fireEvent(cwdText, 'click'));
  const cwdInput = summary.querySelector('.group-default-cwd-input');
  await harness.input(cwdInput, ' /tmp/new ');
  harness.fireEvent(cwdInput, 'keydown', { key: 'Enter' });
  await Promise.resolve();
  assert.equal(cwdInput.disabled, true);
  assert.equal(summary.draggable, false);
  await harness.act(() => cwdSave.resolve(true));
  await harness.act(() => Promise.resolve());
  assertAbsent(summary.querySelector('.group-default-cwd-input'));
  assert.deepEqual(calls.shift(), ['patch', 'alpha', 'default_cwd', '/tmp/new']);

  await harness.act(() => harness.fireEvent(summary.querySelector('.group-max-members'), 'click'));
  const maxInput = summary.querySelector('.group-max-members-input');
  await harness.input(maxInput, '-1');
  await harness.act(() => harness.fireEvent(maxInput, 'keydown', { key: 'Enter' }));
  await harness.act(() => Promise.resolve());
  assert.equal(maxInput.getAttribute('aria-invalid'), 'true');
  assert.match(maxInput.title, /non-negative integer/);
  assert.equal(summary.draggable, false, 'validation errors keep the editor and DnD park live');
  await harness.act(() => harness.fireEvent(maxInput, 'blur'));

  const groupCog = summary.querySelector('.group-header-cog .cog-btn');
  await harness.act(() => harness.fireEvent(groupCog, 'click'));
  await harness.act(() => harness.fireEvent(summary.querySelector('[data-act="rename-group"]'), 'click'));
  const renameInput = summary.querySelector('.group-rename-input');
  assert.equal(summary.draggable, false);
  await harness.act(() => harness.fireEvent(renameInput, 'keydown', { key: 'Escape' }));
  await harness.act(() => Promise.resolve());
  assertSameNode(harness.document.activeElement, groupCog, 'group rename Escape returns to its menu cog');

  const choicesLoad = deferred();
  profileChoicesResult = () => choicesLoad.promise;
  const profileTrigger = summary.querySelector('.group-default-model');
  await harness.act(() => harness.fireEvent(profileTrigger, 'click'));
  const profileSelect = summary.querySelector('.group-default-profile-select');
  assert.equal(profileSelect.disabled, true);
  assert.equal(summary.draggable, false);
  await harness.act(() => state.publish(snapshot([{ ...group, default_profile: 'published-profile' }])));
  assertSameNode(summary.querySelector('.group-default-profile-select'), profileSelect,
    'profile picker identity survives a publish while choices load');
  await harness.act(() => choicesLoad.resolve([{ value: 'profile-b', label: 'Profile B' }]));
  await harness.act(() => Promise.resolve());
  await harness.act(() => Promise.resolve());
  assert.equal(profileSelect.disabled, false);
  assertSameNode(harness.document.activeElement, profileSelect);
  const profileSave = deferred();
  setProfileResult = () => profileSave.promise;
  profileSelect.querySelector('option[value="profile-b"]').selected = true;
  harness.fireEvent(profileSelect, 'change');
  await Promise.resolve();
  assert.equal(profileSelect.disabled, true);
  await harness.act(() => profileSave.resolve(true));
  await harness.act(() => Promise.resolve());
  assertAbsent(summary.querySelector('.group-default-profile-select'));
  assert.deepEqual(calls.splice(0, 2), [
    ['choices', 'profile'],
    ['profile', 'alpha', 'profile', 'profile-b'],
  ]);

  profileChoicesResult = async () => [{ value: 'sandbox-b', label: 'Sandbox B' }];
  setProfileResult = async () => { throw new Error('sandbox rejected'); };
  const sandboxTrigger = summary.querySelector('.group-sandbox-profile');
  await harness.act(() => harness.fireEvent(sandboxTrigger, 'click'));
  const sandboxSelect = summary.querySelector('.group-default-profile-select');
  await harness.act(() => Promise.resolve());
  sandboxSelect.querySelector('option[value="sandbox-b"]').selected = true;
  await harness.act(() => harness.fireEvent(sandboxSelect, 'change'));
  await harness.act(() => Promise.resolve());
  assert.equal(sandboxSelect.disabled, false);
  assert.equal(sandboxSelect.getAttribute('aria-invalid'), 'true');
  assert.equal(sandboxSelect.title, 'sandbox rejected');
  assertSameNode(harness.document.activeElement, sandboxSelect, 'failed persistence restores picker focus');
  await harness.act(() => harness.fireEvent(sandboxSelect, 'keydown', { key: 'Escape' }));
  await harness.act(() => Promise.resolve());
  const restoredSandboxTrigger = summary.querySelector('.group-sandbox-profile');
  assert.equal(sandboxTrigger.isConnected, false, 'the picker replaces its original trigger node');
  assertSameNode(harness.document.activeElement, restoredSandboxTrigger,
    'Escape focuses the locally committed replacement profile trigger');
  assert.equal(restoredSandboxTrigger.dataset.editorKey, 'group:alpha:sandbox_profile');
  calls.splice(0, 2);

  profileChoicesResult = async () => [];
  await harness.act(() => harness.fireEvent(summary.querySelector('.group-sandbox-profile'), 'click'));
  const newSandbox = summary.querySelector('.group-default-profile-select');
  await harness.act(() => Promise.resolve());
  newSandbox.querySelector('option[value="/new-profile"]').selected = true;
  await harness.act(() => harness.fireEvent(newSandbox, 'change'));
  assertAbsent(summary.querySelector('.group-default-profile-select'));
  assert.equal(calls[0][0], 'choices');
  assert.equal(calls[1][0], 'new-profile');
  assert.equal(calls[1][1], 'sandbox');
  assert.equal(calls[1][2]('created-sandbox'), undefined,
    'post-create assignment is reported asynchronously instead of escaping the editor');
  await harness.act(() => Promise.resolve());
  await harness.act(() => Promise.resolve());
  assert.deepEqual(calls.slice(2, 4), [
    ['profile', 'alpha', 'sandbox', 'created-sandbox'],
    ['report-error', 'sandbox rejected'],
  ]);

  // A successful rename still uses the same native editor/action boundary.
  renameGroupResult = async () => true;
  await harness.act(() => harness.fireEvent(groupCog, 'click'));
  await harness.act(() => harness.fireEvent(summary.querySelector('[data-act="rename-group"]'), 'click'));
  const savedRename = summary.querySelector('.group-rename-input');
  await harness.input(savedRename, 'beta');
  await harness.act(() => harness.fireEvent(savedRename, 'keydown', { key: 'Enter' }));
  assert.deepEqual(calls.at(-1), ['rename-group', 'alpha', 'beta']);

  await mounted.unmount();
});

test('native member rows preserve the legacy field, capability and selector matrix', async (t) => {
  const harness = await createPreactHarness(t);
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {}, renameAgent: async () => true,
  };
  const rich = {
    conv_id: 'conv-rich', agent_id: 'agt-rich', title: 'Rich agent', online: true,
    created_at: '2026-07-14T12:00:00Z', role: 'builder', owner: true,
    descr: 'Ships UI', tags: ['frontend', 'tf:native'], notify: 'on', notify_effective: true,
    startup_dir: '/home/user/git/tclaude', current_dir: '/home/user/git/tclaude-wt',
    startup_branch: 'main', startup_branch_url: 'https://github.com/example/tclaude/compare/main',
    branch: 'feature', branch_url: 'https://github.com/example/tclaude/compare/feature',
    branch_pr_number: 42, branch_pr_url: 'https://github.com/example/tclaude/pull/42', branch_pr_state: 'open',
    presented_prs: [
      { number: 43, url: 'https://github.com/example/tclaude/pull/43', state: 'merged', summary: 'Follow-up' },
      { number: 99, url: 'javascript:alert(1)', summary: 'unsafe' },
    ],
    task_ref_url: 'https://linear.app/example/issue/TCL-465', task_ref_label: 'TCL-465',
    task_ref_label_override: 'Native tables',
    state: {
      status: '', status_detail: '', last_hook: '2026-07-15T00:00:00Z', harness: 'claude',
      model: 'Opus 4.8 (1M context)', effort_level: 'high', cost_usd: 0.004,
      virtual_cost_usd: 0.42, remote_control: true, sandbox_mode: 'workspace-write',
      context_pct: 41, context_window_size: 450000, auto_compact_window: 450000,
      tokens_input: 180000, tokens_output: 4500,
      subagent_count: 2,
    },
  };
  const fixed = {
    conv_id: 'conv-fixed', agent_id: 'agt-fixed', title: 'Fixed agent', online: false,
    role: '', descr: '', tags: [], state: { harness: 'codex', exit_reason: 'unexpected', status_detail: 'stale detail' },
  };
  const background = {
    conv_id: 'conv-background', agent_id: 'agt-background', title: 'Background agent', online: true,
    role: '', descr: '', tags: [], state: {
      status: 'main_agent_idle', status_detail: '1 subagent, 2 background shells running',
      subagent_count: 1, bg_shell_count: 2,
    },
  };
  const fullSnapshot = {
    ...snapshot([{ name: 'alpha', members: [rich, fixed, background] }]),
    recorded_sandbox_details_enabled: true,
    harnesses: [
      { name: 'claude', can_rename: true, can_remote_control: true, can_compact: true },
      { name: 'codex', can_rename: false, can_remote_control: false, can_compact: false },
    ],
    sudo: [{ conv_id: 'conv-rich', slug: 'groups.manage', remaining_seconds: 90 }],
  };
  const [{ createGroupsState }, { GroupsList }, { dashPrefs }, { loadSortState }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
    harness.importDashboardModule('js/prefs.js'),
    harness.importDashboardModule('js/sort.js'),
  ]);
  dashPrefs.setItem('tclaude.dash.sort', JSON.stringify({
    members: { col: 'id', dir: 'asc' },
  }));
  loadSortState();
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  state.publish(fullSnapshot);
  // body.hide-processes (a peer without processes) leaves the Process column out.
  harness.document.body.classList.add('hide-processes');
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  const table = host.querySelector('.group-box[data-group-key="alpha"] table');
  const rows = [...table.querySelectorAll('tbody tr')];
  const richRow = rows.find((row) => row.dataset.key === 'conv-rich');
  const fixedRow = rows.find((row) => row.dataset.key === 'conv-fixed');
  const backgroundRow = rows.find((row) => row.dataset.key === 'conv-background');
  assert.deepEqual(rows.map((row) => row.dataset.key), ['conv-rich', 'conv-fixed', 'conv-background'],
    'a persisted sort on hidden ID is ignored in favor of server order');
  assert.equal(table.querySelectorAll('thead th').length, 10);
  assert.equal(richRow.children.length, 10, 'header/body alignment follows the shared visible-column list');
  assert.equal(richRow.className, 'dnd-draggable');
  assert.equal(richRow.draggable, true);
  assert.equal(richRow.dataset.dndSourceGroup, 'alpha');
  assert.equal(richRow.dataset.dndConv, 'conv-rich');
  assert.equal(richRow.dataset.dndAgent, 'agt-rich');
  assert.equal(richRow.dataset.dndLabel, 'Rich agent');

  const dot = richRow.querySelector('.status-dot');
  assert.equal(dot.dataset.act, 'dot-toggle');
  assert.equal(dot.dataset.online, '1');
  assert.equal(dot.dataset.agent, 'agt-rich');
  assert.equal(dot.dataset.conv, 'conv-rich');
  assert.match(dot.title, /Claude Code · Opus 4\.8/);
  const harnessLine = richRow.querySelector('.agent-harness');
  // With the recorded-details opt-in, the sandbox group and remote indicator
  // are the tail of this one line — glyph, adjacent details chevron, then
  // remote — not a second line under the control cell.
  const harnessMark = harnessLine.querySelector('.harness-mark[data-harness-mark="claude"]');
  assert.ok(harnessMark, 'the runtime line starts with the Claude Code product mark');
  assert.equal(harnessMark.title, 'Claude Code');
  assert.equal(harnessMark.getAttribute('aria-label'), 'Claude Code');
  // The fixture records the model as Claude Code emits it for an extended
  // window — "Opus 4.8 (1M context)" — and the line renders the model ALONE.
  // The window belongs to the context meter beside it, which measures the
  // EFFECTIVE window and so stays right under a pinned --auto-compact-window
  // where a name baked at launch could not.
  assert.match(harnessLine.textContent, /·Opus 4\.8hi<1¢≈\$0\.42🔒📱/);
  // The sandbox details button draws the shared chevron, labelled.
  const details = harnessLine.querySelector('.sandbox-details-chevron');
  assert.ok(details.querySelector('svg.chevron-ico'));
  assert.equal(details.getAttribute('aria-label'), 'Recorded sandbox details');
  assert.equal(harnessLine.querySelector('.harness-effort').textContent, 'hi');
  assert.equal(harnessLine.querySelector('.harness-effort').title, 'high');
  assert.match(harnessLine.title, /WHAT-IF cost this session/);
  const sandboxGlyph = harnessLine.querySelector('.sandbox-badge');
  assert.equal(sandboxGlyph.textContent, '🔒');
  assert.equal(sandboxGlyph.title,
    'Status: ON\nImplementation: CC\nProfile: Not recorded\nOpen sandbox details',
    'the glyph tooltip exposes only the compact sandbox summary');
  assert.equal(richRow.querySelector('.remote-badge').dataset.act, 'web-open-window');

  assert.equal(richRow.querySelector('.state-pill').textContent, 'online');
  assert.equal(richRow.querySelector('.state-pill').classList.contains('state-idle'), true,
    'blank online status keeps the legacy idle color');
  assert.equal(richRow.querySelector('.slop-machine').dataset.status, 'idle');
  assert.equal(richRow.querySelector('.slop-machine').textContent, '7️⃣7️⃣7️⃣');
  assert.match(richRow.querySelector('.wizard-pill').textContent, /Meditating/);
  assert.equal(richRow.querySelectorAll('.ctx-meter').length, 2);
  assert.equal(richRow.querySelectorAll('.ctx-seg').length, 10);
  assert.equal(richRow.querySelectorAll('.ctx-seg.lit-green').length, 4);
  assert.equal(richRow.querySelector('.ctx-regular').title,
    'context: 185k / 450k tokens — 41%',
    'the effective context window is enough without an inaccurate auto-compaction note');
  assert.equal(richRow.querySelector('.ctx-mana').title,
    '🔮 Mana: 185k / 450k channeled — 41%',
    'the wizard tooltip also omits the inaccurate auto-compaction note');
  assert.equal(richRow.querySelector('.badge-subagents').textContent, '🤖+2');

  const backgroundPill = backgroundRow.querySelector('.state-pill');
  const backgroundPillWrap = backgroundRow.querySelector('.state-pill-wrap');
  assert.equal(backgroundPill.textContent, 'idle + work');
  assert.equal(backgroundPill.classList.contains('state-working'), true,
    'idle + work keeps the busy treatment while background work is running');
  assert.equal(backgroundPillWrap.getAttribute('tabindex'), '0',
    'the state wrapper is focusable so keyboard and touch users can reveal its full value');
  assert.match(backgroundPillWrap.title, /1 subagent, 2 background shells running/,
    'the compact pill retains the full activity detail on hover');
  assert.match(backgroundPillWrap.getAttribute('aria-label'), /idle; background work is still running/);
  assert.equal(backgroundPillWrap.dataset.fullStatus, backgroundPillWrap.title,
    'the focus/touch tooltip carries the same complete value as the native hover tooltip');
  assert.equal(backgroundRow.querySelector('.badge-subagents').textContent, '🤖+1');
  assert.match(backgroundRow.querySelector('.badge-subagents').getAttribute('aria-label'), /1 sub-agent still running/);
  assert.equal(backgroundRow.querySelector('.badge-bg-shells').textContent, '⚙+2');
  assert.match(backgroundRow.querySelector('.badge-bg-shells').getAttribute('aria-label'), /2 background shell commands still running/);

  assert.match(richRow.querySelector('.role-edit').textContent, /builder owner/);
  assert.equal(richRow.querySelector('.role-edit').hasAttribute('data-owner'), false,
    'direct Preact launchers do not retain legacy form-prefill attributes');
  assert.equal(richRow.querySelector('.descr-edit').hasAttribute('data-tags'), false);
  assert.equal(richRow.querySelector('.agent-tag-tf').title, 'task force: native');
  assert.equal(richRow.querySelector('.task-link').draggable, false);
  assert.equal(richRow.querySelector('.task-edit').dataset.currentTaskLabel, 'Native tables');
  assert.equal(richRow.querySelectorAll('.loc-pair').length, 2);
  assert.equal(richRow.querySelector('.branch-link').draggable, false);
  assert.equal(richRow.querySelector('.pr-state-open').textContent, '#42');
  assert.equal(richRow.querySelector('.pr-state-merged').textContent, '#43');
  assert.equal(richRow.querySelectorAll('[href^="javascript:"]').length, 0);
  assert.match(richRow.querySelector('.sudo-badge').title, /groups\.manage \(expires in 1m30s\)/);

  const menu = richRow.querySelector('.action-menu');
  await harness.act(() => harness.fireEvent(richRow.querySelector('.cog-btn'), 'click'));
  assert.equal(menu.getAttribute('role'), 'menu');
  assert.equal(menu.querySelectorAll('button:not([role="menuitem"])').length, 0);
  assert.equal(menu.querySelector('[data-act="toggle-remote-control"]').dataset.intent, 'off');
  assert.ok(menu.querySelector('[data-act="compact-agent"]'), 'a harness that can compact offers it');
  assert.equal(menu.querySelector('[data-act="retire-agent"]').hasAttribute('data-agent'), false,
    'retire remains deliberately conv-keyed for dangling-agent recovery');
  assert.equal(menu.querySelector('[data-act="perm-edit"]').hasAttribute('data-agent'), false);
  assert.equal(menu.querySelector('[data-act="sudo-grant"]').dataset.agent, 'agt-rich');
  assert.equal(menu.querySelector('[data-act="cron-new"]').hasAttribute('data-conv'), false);
  assert.equal(menu.querySelector('[data-act="cron-new"]').hasAttribute('data-agent'), false);
  assert.match(menu.querySelector('[data-act="cron-new"]').dataset.prefill, /"target":"agt-rich"/);
  assert.equal(menu.querySelectorAll('.ui-menu-sep').length, 4, 'includes the send-elsewhere section');

  assert.equal(fixedRow.querySelector('.rowname-fixed').textContent, 'Fixed agent');
  assertAbsent(fixedRow.querySelector('[data-act="rename-name"]'));
  assertAbsent(fixedRow.querySelector('[data-act="toggle-remote-control"]'));
  assertAbsent(fixedRow.querySelector('[data-act="compact-agent"]'));
  assert.equal(fixedRow.querySelector('.state-pill').classList.contains('state-crashed'), true);
  assert.match(fixedRow.querySelector('.state-pill-wrap').title, /process ended without a clean exit/);
  assert.equal(fixedRow.querySelector('.slop-machine').getAttribute('aria-hidden'), 'true');
  assert.equal(fixedRow.querySelector('.wizard-pill').getAttribute('aria-hidden'), 'true');

  harness.document.body.classList.add('wizard');
  await harness.act(() => harness.document.dispatchEvent(new harness.window.CustomEvent(
    'tclaude:wizard', { detail: { active: true } },
  )));
  assert.equal(menu.querySelector('[data-act="view-agent-messages"] .theme-copy-wizard').textContent, 'view missives');
  assert.equal(table.querySelectorAll('thead .theme-copy-wizard')[0].textContent, 'Class');

  harness.document.body.classList.remove('wizard');
  await mounted.unmount();
  host.remove();
});

test('native member edit launchers carry focus and keep a frozen draft across polls', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }, { GroupsMemberDialog }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
    harness.importDashboardModule('js/member-editor-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  const member = {
    conv_id: 'member-1', agent_id: 'agt-member-1', title: 'Member one', role: 'builder',
    descr: 'old descr', tags: ['one'], owner: false, online: true, state: { status: 'idle' },
  };
  const group = { name: 'alpha', members: [member] };
  state.publish(snapshot([group]));
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    openMemberEditor: state.openMemberEditor,
    closeMemberEditor: state.closeMemberEditor,
    noMemberChanges: () => {},
    saveMemberEditor: async () => ({ succeeded: [], errors: [] }),
    openMemberPermissions: () => {},
  };
  const listHost = harness.document.body.appendChild(harness.document.createElement('div'));
  const dialogHost = harness.document.body.appendChild(harness.document.createElement('div'));
  const list = await harness.mount(harness.html`<${GroupsList} host=${listHost} state=${state} actions=${actions} />`, listHost);
  const dialog = await harness.mount(harness.html`<${GroupsMemberDialog} state=${state} actions=${actions} confirmDiscard=${async () => true} />`, dialogHost);
  const row = listHost.querySelector('tr[data-key="member-1"]');
  const role = row.querySelector('.role-edit');

  await harness.act(() => harness.fireEvent(role, 'click'));
  await harness.act(() => Promise.resolve());
  assert.equal(state.memberEditor.value.focus, 'role');
  assert.equal(harness.document.activeElement.id, 'edit-member-role');
  const roleInput = dialogHost.querySelector('#edit-member-role');
  await harness.input(roleInput, 'reviewer draft');
  await harness.act(() => state.publish(snapshot([{
    name: 'alpha', members: [{ ...member, role: 'published role', descr: 'published descr' }],
  }])));
  assertSameNode(dialogHost.querySelector('#edit-member-role'), roleInput,
    'polling does not remount the active member transaction');
  assert.equal(roleInput.value, 'reviewer draft', 'polling cannot overwrite the local draft');
  dialogHost.querySelector('#edit-member-cancel').click();
  await harness.act(() => Promise.resolve());
  assertSameNode(harness.document.activeElement, role, 'explicit close restores the row-cell invoker');

  const descr = row.querySelector('.descr-edit');
  await harness.act(() => harness.fireEvent(descr, 'keydown', { key: 'Enter', isComposing: true }));
  assert.equal(state.memberEditor.value, null, 'IME composition does not activate a row editor');
  await harness.act(() => harness.fireEvent(descr, 'keydown', { key: 'Enter' }));
  await harness.act(() => Promise.resolve());
  assert.equal(state.memberEditor.value.focus, 'descr');
  assert.equal(harness.document.activeElement.id, 'edit-member-tags',
    'description-cell parity lands on the rendered tag chips field');
  dialogHost.querySelector('#edit-member-cancel').click();
  await harness.act(() => Promise.resolve());

  const cog = row.querySelector('.cog-btn');
  await harness.act(() => harness.fireEvent(cog, 'click'));
  await harness.act(() => harness.fireEvent(row.querySelector('[data-act="edit-member"]'), 'click'));
  await harness.act(() => Promise.resolve());
  assert.equal(state.memberEditor.value.focus, 'title');
  assert.equal(harness.document.activeElement.id, 'edit-member-title-input');
  assert.equal(row.querySelector('.action-menu').classList.contains('open'), false);
  const escape = new harness.window.Event('keydown', { bubbles: true });
  Object.defineProperty(escape, 'key', { value: 'Escape' });
  harness.document.dispatchEvent(escape);
  await harness.act(() => Promise.resolve());
  assertSameNode(harness.document.activeElement, cog, 'menu launch restores focus to the owning cog');

  await dialog.unmount();
  await list.unmount();
  dialogHost.remove();
  listHost.remove();
});

test('an agent that is shown by its id is renamed from the title it has', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const [{ createGroupsState }, { createGroupsActions }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-actions.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  const member = { conv_id: 'member-1', agent_id: 'agt_1', title: 'agt_1', own_title: 'Kari (operator)' };
  state.openMemberEditor(member, { name: 'alpha' });
  assert.equal(state.memberEditor.value.title, 'Kari (operator)');
  assert.equal(state.memberEditor.value.label, 'agt_1');
  let sent = 0;
  const actions = createGroupsActions({ state, refresh: async () => {}, fetchImpl: async () => { sent += 1; return { ok: true }; } });
  assert.equal(await actions.renameAgent(member, 'Kari (operator)'), false);
  assert.equal(sent, 0, 'saving what is there changes nothing');
});

test('member editor preserves dirty, IME, busy, stacked overlay and field-level retry behavior', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsMemberDialog }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/member-editor-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.openMemberEditor({
    conv_id: 'member-1', agent_id: 'agt-member-1', title: 'Member one', role: 'builder',
    descr: 'old', tags: ['one'], owner: false,
  }, { name: 'alpha' }, 'role');
  const saves = [];
  const firstSave = deferred();
  let saveResult = () => firstSave.promise;
  let permissionOverlay = null;
  let confirmOverlay = null;
  let discardCalls = 0;
  let discardResult = null;
  const actions = {
    saveMemberEditor: (_descriptor, changes) => { saves.push(changes); return saveResult(); },
    noMemberChanges: () => {},
    openMemberPermissions: () => {
      permissionOverlay = harness.document.body.appendChild(harness.document.createElement('div'));
      permissionOverlay.id = 'perm-edit-modal';
      permissionOverlay.className = 'modal-overlay show';
      permissionOverlay.style.zIndex = '160';
    },
  };
  const confirmDiscard = () => {
    discardCalls++;
    confirmOverlay = harness.document.body.appendChild(harness.document.createElement('div'));
    confirmOverlay.id = 'confirm-modal';
    confirmOverlay.className = 'modal-overlay show';
    confirmOverlay.style.zIndex = '1000';
    discardResult = deferred();
    return discardResult.promise;
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsMemberDialog}
    state=${state} actions=${actions} confirmDiscard=${confirmDiscard}
  />`, host);
  await harness.input(host.querySelector('#edit-member-role'), 'reviewer');
  await harness.input(host.querySelector('#edit-member-tags'), 'one, two');
  assert.match(host.querySelector('#edit-member-title').textContent, /Edit agent.*Enchant this hero/,
    'plain and wizard copy remain in the Preact-owned dialog');

  const composed = new harness.window.Event('keydown', { bubbles: true, cancelable: true });
  Object.defineProperties(composed, {
    key: { value: 'Enter' }, ctrlKey: { value: true }, isComposing: { value: true },
  });
  host.querySelector('[role="dialog"]').dispatchEvent(composed);
  await harness.act(() => Promise.resolve());
  assert.equal(saves.length, 0, 'Ctrl+Enter does not submit during IME composition');

  harness.fireEvent(harness.document, 'keydown', { key: 'Escape' });
  await harness.act(() => Promise.resolve());
  assert.equal(discardCalls, 1);
  harness.fireEvent(harness.document, 'keydown', { key: 'Escape' });
  await harness.act(() => Promise.resolve());
  assert.equal(discardCalls, 1, 'a stacked discard confirm prevents re-entrant dismissal');
  confirmOverlay.remove();
  discardResult.resolve(false);
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#edit-member-modal'), 'rejected discard preserves the draft');

  host.querySelector('#edit-member-perms').click();
  await harness.act(() => Promise.resolve());
  harness.fireEvent(harness.document, 'keydown', { key: 'Escape' });
  await harness.act(() => Promise.resolve());
  assert.ok(host.querySelector('#edit-member-modal'), 'stacked permissions owns Escape');
  assert.equal(discardCalls, 1, 'the underlying dirty editor does not also ask to discard');
  permissionOverlay.remove();

  host.querySelector('#edit-member-save').click();
  await harness.act(() => Promise.resolve());
  assert.equal(host.querySelector('#edit-member-save').disabled, true);
  assert.equal(host.querySelector('#edit-member-role').disabled, true);
  firstSave.resolve({
    succeeded: ['membership'],
    errors: [{ key: 'tags', message: 'tag rejected' }],
  });
  await harness.act(() => Promise.resolve());
  await harness.act(() => Promise.resolve());
  assert.match(host.querySelector('#edit-member-error').textContent, /tags: tag rejected/);
  assert.equal(host.querySelector('#edit-member-role').disabled, false);
  saveResult = async () => ({ succeeded: ['tags'], errors: [] });
  host.querySelector('#edit-member-save').click();
  await harness.act(() => Promise.resolve());
  assert.deepEqual(saves, [
    { role: 'reviewer', tags: ['one', 'two'] },
    { tags: ['one', 'two'] },
  ], 'retry resends only the field whose independent write failed');
  assert.equal(state.memberEditor.value, null);

  await mounted.unmount();
  host.remove();
});

test('inline rename refreshes immediately and retries after Claude title indexing', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const { createGroupsActions } = await harness.importDashboardModule('js/groups-actions.js');
  const member = {
    agent_id: 'agt-stable',
    conv_id: 'conv-1',
    title: 'Worker old',
  };
  const state = {
    snapshot: { value: snapshot([{ name: 'alpha', members: [member] }]) },
  };
  const sequence = [];
  const actions = createGroupsActions({
    state,
    fetchImpl: async (url, options) => {
      sequence.push(['rename', url, JSON.parse(options.body)]);
      return { ok: true, text: async () => '' };
    },
    refresh: async () => {
      const attempt = sequence.filter(([kind]) => kind === 'refresh').length + 1;
      sequence.push(['refresh', attempt]);
      if (attempt === 2) {
        state.snapshot.value = snapshot([{
          name: 'alpha',
          members: [{ ...member, title: 'Worker new' }],
        }]);
      }
    },
    wait: async (ms) => { sequence.push(['wait', ms]); },
  });

  assert.equal(await actions.renameAgent(member, '  Worker new  '), true);
  assert.deepEqual(sequence, [
    ['rename', '/api/agents/agt-stable/rename', { title: 'Worker new' }],
    ['refresh', 1],
    ['wait', 600],
    ['refresh', 2],
  ], 'the retry follows the immediate stale refresh instead of waiting for the 2s dashboard cadence');
});

test('inline rename skips its delayed retry when the first refresh has the new title', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const { createGroupsActions } = await harness.importDashboardModule('js/groups-actions.js');
  const member = {
    agent_id: 'agt-stable',
    conv_id: 'conv-1',
    title: 'Codex old',
  };
  const state = {
    snapshot: { value: snapshot([{ name: 'alpha', members: [member] }]) },
  };
  let refreshes = 0;
  let waits = 0;
  const actions = createGroupsActions({
    state,
    fetchImpl: async () => ({ ok: true, text: async () => '' }),
    refresh: async () => {
      refreshes++;
      state.snapshot.value = snapshot([{
        name: 'alpha',
        members: [{ ...member, title: 'Codex new' }],
      }]);
    },
    wait: async () => { waits++; },
  });

  assert.equal(await actions.renameAgent(member, 'Codex new'), true);
  assert.equal(refreshes, 1);
  assert.equal(waits, 0, 'direct-store harnesses do not pay the Claude retry delay');
});

test('group standing-order actions use row-versioned assignment endpoints', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const { createGroupsActions } = await harness.importDashboardModule('js/groups-actions.js');
  const calls = [];
  const notices = [];
  const state = {
    openStandingOrders: (group) => calls.push(['open', group.name]),
    closeStandingOrders: () => calls.push(['close']),
  };
  const actions = createGroupsActions({
    state,
    refresh: async () => {},
    notify: (message) => notices.push(message),
    fetchImpl: async (url, options = {}) => {
      calls.push(['fetch', url, options.method || 'GET']);
      return {
        ok: true,
        json: async () => options.method
          ? { order: { id: 7, name: 'shared', row_version: 4 }, assigned: true }
          : { group: 'alpha', orders: [] },
        text: async () => '',
      };
    },
  });

  actions.openStandingOrders({ name: 'alpha' });
  actions.closeStandingOrders();
  assert.deepEqual(await actions.loadStandingOrders('alpha'),
    { group: 'alpha', orders: [] });
  const updated = await actions.setStandingOrderScope(
    'alpha',
    { order: { id: 7, name: 'shared', row_version: 3 } },
    true,
  );
  assert.equal(updated.assigned, true);
  assert.deepEqual(calls, [
    ['open', 'alpha'],
    ['close'],
    ['fetch', '/api/groups/alpha/standing-orders', 'GET'],
    ['fetch', '/api/groups/alpha/standing-orders/7?row_version=3', 'POST'],
  ]);
  assert.deepEqual(notices, ['shared: enabled for alpha']);
});

test('Groups lists a group\'s triggers in its Automations section, global ones labelled', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  state.publish(snapshot([{ id: 3, name: 'alpha', members: [] }]));
  const rules = [
    { id: 1, name: 'everywhere', enabled: true, scope: 'global', group: '', source: 'pr.opened', firings: [] },
    { id: 2, name: 'alpha rule', enabled: true, scope: 'group', group: 'alpha', source: 'ci.failed', firings: [] },
    { id: 3, name: 'beta rule', enabled: true, scope: 'group', group: 'beta', source: 'ci.failed', firings: [] },
  ];
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    loadTriggers: async () => rules, reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const section = mounted.container.querySelector('[data-group-automations="alpha"]');
  assert.ok(section, 'the group has an Automations section');
  assert.equal(mounted.container.querySelector('.group-triggers-section'), null, 'the old read-only Triggers fold is gone');
  const names = [...section.querySelectorAll('tbody .rowname')].map((n) => n.textContent).sort();
  assert.deepEqual(names, ['alpha rule', 'everywhere'], 'its own and the global rule, not another group\'s');
  const global = section.querySelector('tr[data-automation="trigger:1"]');
  assert.ok(global.classList.contains('ga-global'));
  assert.match(global.textContent, /global/);
  await mounted.unmount();
});

test('Groups omits the trigger projection and its API load on a peer that does not offer triggers', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  state.publish({ ...snapshot([{ id: 3, name: 'alpha', members: [] }]), peer_view: { level: 'restricted' } });
  let loads = 0;
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    loadTriggers: async () => { loads += 1; return []; },
    reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => Promise.resolve());
  assert.equal(loads, 0, 'the gated trigger API is not called');
  assert.equal(mounted.container.querySelector('[data-group-automations]'), null);
  await mounted.unmount();
});

test('a peer Groups page asks for triggers only once the peer snapshot says it may (tk_56c664c0)', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  let loads = 0;
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    loadTriggers: async () => { loads += 1; return []; },
    reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => Promise.resolve());
  assert.equal(loads, 0, 'before the snapshot arrives nothing is asked');
  // Below unrestricted trust /api/triggers is local-only on the peer, even
  // where its snapshot offers Triggers.
  await harness.act(() => { state.publish({ ...snapshot([{ id: 3, name: 'alpha', members: [] }]), triggers_enabled: true, peer_view: { level: 'restricted' } }); });
  await harness.act(() => Promise.resolve());
  assert.equal(loads, 0, 'a restricted peer is not asked');
  await harness.act(() => { state.publish({ ...snapshot([{ id: 3, name: 'alpha', members: [] }]), triggers_enabled: true, peer_view: { level: 'unrestricted' } }); });
  await harness.act(() => Promise.resolve());
  assert.equal(loads, 1, 'a peer that trusts this node unrestricted is read');
  await mounted.unmount();
});

test('a local Groups page mounted before its snapshot loads triggers once it arrives', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  let loads = 0;
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    loadTriggers: async () => { loads += 1; return []; },
    reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => Promise.resolve());
  assert.equal(loads, 0);
  await harness.act(() => { state.publish(snapshot([{ id: 3, name: 'alpha', members: [] }])); });
  await harness.act(() => Promise.resolve());
  assert.equal(loads, 1, 'this node is read as soon as its snapshot is in');
  await mounted.unmount();
});

test('agent titles auto-correct to the rename charset like spawn names', async (t) => {
  const harness = await createPreactHarness(t);
  const { normalizeAgentTitle, resolveAgentTitle, agentTitleHint } =
    await harness.importDashboardModule('js/agent-title.js');
  assert.equal(normalizeAgentTitle('  [PO] lead / über\tplanner  '), '[PO] lead - -ber planner');
  assert.equal(normalizeAgentTitle('a'.repeat(63) + ' b c'), 'a'.repeat(63));
  assert.equal(resolveAgentTitle('[PO] lead'), '[PO] lead', 'a valid title is never rewritten');
  assert.equal(resolveAgentTitle('code reviewer!'), 'code reviewer');
  assert.throws(() => resolveAgentTitle('!!!'), /no usable characters/);
  assert.throws(() => resolveAgentTitle('code reviewer!', false), /title must be/);
  assert.deepEqual(agentTitleHint('[PO] lead'), { text: '', warn: false });
  assert.deepEqual(agentTitleHint('code reviewer!'), { text: 'will be renamed to “code reviewer”', warn: false });
  assert.equal(agentTitleHint('code reviewer!', false).warn, true);
});

test('member editor actions keep independent endpoint and stable-selector boundaries', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ saveMemberEditorRequests }, { memberEditorChanges }] = await Promise.all([
    harness.importDashboardModule('js/member-editor-actions.js'),
    harness.importDashboardModule('js/member-editor-island.js'),
  ]);
  const baseline = { title: 'Worker', role: 'builder', descr: 'old', tags: ['one'], owner: false };
  assert.deepEqual(memberEditorChanges(baseline, {
    title: 'Worker two', role: 'reviewer', descr: 'checks', tags: 'one, two, one', owner: true,
  }, false), {
    rename: { title: 'Worker two' }, role: 'reviewer', descr: 'checks', tags: ['one', 'two'], owner: true,
  });
  assert.deepEqual(memberEditorChanges(baseline, {
    title: 'ignored explicit title', role: 'builder', descr: 'old', tags: 'one', owner: false,
  }, true), { rename: { auto: true } }, 'auto-title wins over an explicit title draft');
  assert.deepEqual(memberEditorChanges(baseline, {
    title: 'code reviewer!! (v2)', role: 'builder', descr: 'old', tags: 'one', owner: false,
  }, false), { rename: { title: 'code reviewer- (v2)' } }, 'an invalid title auto-corrects like a spawn name');
  assert.deepEqual(memberEditorChanges(baseline, {
    title: 'Worker!', role: 'builder', descr: 'old', tags: 'one', owner: false,
  }, false), {}, 'a draft that normalizes back to the current title is no change');
  assert.throws(() => memberEditorChanges(baseline, {
    title: 'bad  title', role: 'builder', descr: 'old', tags: 'one', owner: false,
  }, false, false), /title must be 1-64 chars/);
  const requests = [];
  const notices = [];
  let refreshes = 0;
  const result = await saveMemberEditorRequests({
    descriptor: {
      conv: 'conv-1', agent: 'agt-stable', label: 'Worker', group: 'alpha group',
    },
    changes: {
      rename: { title: 'Worker two' }, role: 'reviewer', descr: 'checks',
      tags: ['one'], owner: true,
    },
    refresh: async () => { refreshes++; },
    notify: (...args) => notices.push(args),
    fetchImpl: async (url, options) => {
      requests.push([url, options]);
      if (url.includes('/tags')) return new Response('bad tag', { status: 400 });
      return new Response('', { status: 200 });
    },
  });
  assert.deepEqual(requests.map(([url]) => url), [
    '/api/agents/agt-stable/rename',
    '/api/groups/alpha%20group/members/agt-stable',
    '/api/agents/agt-stable/tags',
    '/api/groups/alpha%20group/owners',
  ]);
  assert.deepEqual(JSON.parse(requests[1][1].body), { role: 'reviewer', descr: 'checks' });
  assert.deepEqual(JSON.parse(requests[3][1].body), { conv: 'agt-stable' });
  assert.deepEqual(result.succeeded, ['rename', 'membership', 'owner']);
  assert.deepEqual(result.errors, [{ key: 'tags', message: 'bad tag' }]);
  assert.equal(refreshes, 1);
  assert.equal(notices.length, 3, 'successful fields retain independent user feedback');
});

test('a pending morph shows on the row beside the state pill', async (t) => {
  const harness = await createPreactHarness(t);
  const { StatePill } = await harness.importDashboardModule('js/groups-member-table.js');
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const pending = { target: { profile: 'sonnet' }, expires_at: '2026-07-15T12:30:00Z' };
  const mounted = await harness.mount(harness.html`<${StatePill} state=${{ status: 'working', pending_morph: pending }} online=${true} conv="c1" />`, host);
  const badge = host.querySelector('[data-morph-pending]');
  assert.ok(badge, 'the row says a morph is pending');
  assert.match(badge.title, /Morph pending to sonnet: it applies when the agent next goes idle, or lapses at/);
  await mounted.unmount();

  const back = await harness.mount(harness.html`<${StatePill} state=${{ status: 'working', pending_morph: { back: true, target: {} } }} online=${true} conv="c1" />`, host);
  assert.match(host.querySelector('[data-morph-pending]').title, /previous launch settings/);
  await back.unmount();

  const none = await harness.mount(harness.html`<${StatePill} state=${{ status: 'idle' }} online=${true} conv="c1" />`, host);
  assert.equal(host.querySelector('[data-morph-pending]'), null);
  await none.unmount();
});

test('missing extension status has a diagnostic badge only while online', async (t) => {
  const harness = await createPreactHarness(t);
  const { StatePill } = await harness.importDashboardModule('js/groups-member-table.js');
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const warning = 'pi reported no status within 30s; check its extension and hook executable';
  const mounted = await harness.mount(harness.html`<${StatePill} state=${{ status: 'running', status_warning: warning }} online=${true} conv="c1" />`, host);
  assert.match(host.textContent, /⚠ status missing/);
  assert.ok([...host.querySelectorAll('[title]')].some((node) => node.title === warning));
  await mounted.unmount();
  const healthy = await harness.mount(harness.html`<${StatePill} state=${{ status: 'idle' }} online=${true} conv="c1" />`, host);
  assert.doesNotMatch(host.textContent, /status missing/);
  await healthy.unmount();
  const offline = await harness.mount(harness.html`<${StatePill} state=${{ status: 'exited', status_warning: warning }} online=${false} conv="c1" />`, host);
  assert.doesNotMatch(host.textContent, /status missing/);
  await offline.unmount();
});

test('the column menu recomputes when processes come and go, as on a switch to a peer', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  // The Process column's availability reads body.hide-processes, which the
  // column store sees only when the menu's options are rebuilt.
  let available = false;
  const state = createGroupsState({
    prefs: memoryPrefs(), resetOffsets: () => {}, reorder: (groups) => groups,
    columns: {
      list: () => (available ? [{ key: 'role', label: 'Role' }, { key: 'process', label: 'Process' }] : [{ key: 'role', label: 'Role' }]),
      hidden: () => false, setHidden: () => {}, deviationCount: () => 0,
    },
  });
  state.initialize();
  const peer = { ...snapshot([{ name: 'alpha', members: [] }]), peer_view: { level: 'restricted' } };
  state.publish(peer);
  const source = { context: harness.signals.signal(null), status: harness.signals.signal('idle'), error: harness.signals.signal(''), refresh: () => Promise.resolve() };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  t.after(() => host.remove());
  await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${{}} processSource=${source} />`, host);
  assert.deepEqual(state.columnOptions.value.map((c) => c.key), ['role']);

  available = true;
  await harness.act(() => state.publish(snapshot([{ name: 'alpha', members: [] }])));
  assert.deepEqual(state.columnOptions.value.map((c) => c.key), ['role', 'process']);

  available = false;
  await harness.act(() => state.publish(peer));
  assert.deepEqual(state.columnOptions.value.map((c) => c.key), ['role']);
});

test('queued spawns ride the member table as rows, even in an empty group', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({
    prefs: memoryPrefs({ 'tclaude.dash.ungrouped.groups': '0', 'tclaude.dash.retired.groups': '0' }),
    resetOffsets: () => {},
    ...stateDependencies(),
  });
  state.initialize();
  state.publish({
    ...snapshot([{ name: 'crew', members: [] }]),
    queued_spawns: [
      { id: 7, group: 'crew', created_at: '2026-07-15T12:00:00Z', draft: { group: 'crew', name: 'db-migration-2', harness: 'claude', model: 'opus', roleRefs: ['dev'] } },
      { id: 8, group: 'other', draft: { group: 'other', name: 'elsewhere' } },
    ],
  });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${{}} />`, host);
  t.after(() => host.remove());

  const rows = host.querySelectorAll('.group-box[data-group-key="crew"] tr.queued-row');
  assert.equal(rows.length, 1, 'only the group\'s own queued spawn gets a row');
  const row = rows[0];
  assert.equal(row.getAttribute('data-dnd-pending'), '1', 'the row drags like a pending spawn: trash only');
  assert.equal(row.getAttribute('data-dnd-queued'), '7');
  assert.equal(row.getAttribute('data-dnd-queued-group'), 'crew');
  assert.equal(row.getAttribute('data-dnd-label'), 'db-migration-2');
  assert.equal(row.querySelector('.queued-name').textContent, 'db-migration-2');
  const { registerAgentSpawnController } = await harness.importDashboardModule('js/agent-spawn-controller.js');
  const opened = [];
  t.after(registerAgentSpawnController({ open: (o) => opened.push(o) }));
  const key = (k) => harness.fireEvent(row.querySelector('.queued-name'), 'keydown', { key: k }).defaultPrevented;
  assert.equal(key('a'), false, 'other keys pass through');
  assert.equal(key(' '), true, 'Space on the queued name activates it without scrolling the page');
  assert.equal(opened.length, 1, 'Space opens the queued spawn for editing');
  assert.equal(host.querySelector('.group-queued-block'), null, 'no separate queued block above the table');
  assert.equal(host.textContent.includes('(no members yet)'), false, 'the queued row stands in for the empty note');
  await mounted.unmount();
});

test("another node's member editor saves to that node", async (t) => {
  const harness = await createPreactHarness(t);
  const { saveMemberEditorRequests } = await harness.importDashboardModule('js/member-editor-actions.js');
  const urls = [];
  await saveMemberEditorRequests({
    descriptor: { conv: 'conv-1', agent: 'agt_stable', label: 'Worker', group: 'build', node: 'inst_forge1234' },
    changes: { rename: { title: 'Worker two' }, role: 'reviewer', tags: ['one'] },
    fetchImpl: async (url) => { urls.push(url); return new Response('', { status: 200 }); },
  });
  assert.deepEqual(urls, [
    '/api/peer/inst_forge1234/agents/agt_stable/rename',
    '/api/peer/inst_forge1234/groups/build/members/agt_stable',
    '/api/peer/inst_forge1234/agents/agt_stable/tags',
  ]);
});

test("add member on another node's group adds there and leaves the page's same-named group alone", async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const { createGroupsActions } = await harness.importDashboardModule('js/groups-actions.js');
  const urls = [];
  const optimistic = [];
  const original = globalThis.fetch;
  globalThis.fetch = async (url) => { urls.push(url); return new Response('[]', { status: 200 }); };
  t.after(() => { globalThis.fetch = original; });
  const state = { optimisticAddMember: (...args) => optimistic.push(args) };
  const actions = createGroupsActions({ state, refresh: async () => {}, fetchImpl: async (url) => { urls.push(`page:${url}`); return new Response('[]', { status: 200 }); } });
  const node = 'inst_abcdefghijklmnop';
  await actions.loadAddMemberPromotionPool({ group: 'crew', node });
  await actions.addExistingMember({ group: 'crew', node }, { agent_id: 'agt_1' });
  await actions.addExistingMember({ group: 'crew' }, { agent_id: 'agt_2' });
  assert.deepEqual(urls, [`/api/peer/${node}/conversations`, `/api/peer/${node}/groups/crew/members`, 'page:/api/groups/crew/members']);
  assert.equal(optimistic.length, 1, "only the page's own group is updated in place");
});

test("another node's member editor locks ownership and permissions with the reason, unless that node trusts this one unrestricted", async (t) => {
  for (const level of ['restricted', 'unrestricted']) {
    await t.test(level, async (t) => {
      const harness = await createPreactHarness(t);
      const [{ createGroupsState }, { GroupsMemberDialog }, { setNodeSnapshotSource }] = await Promise.all([
        harness.importDashboardModule('js/groups-state.js'),
        harness.importDashboardModule('js/member-editor-island.js'),
        harness.importDashboardModule('js/node-api.js'),
      ]);
      setNodeSnapshotSource(() => ({ peer_view: { level } }));
      const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
      state.openMemberEditor({ conv_id: 'member-1', agent_id: 'agt-member-1', title: 'Member one', role: 'builder', owner: false }, { name: 'alpha' }, 'role', 'inst_forge7');
      const host = harness.document.body.appendChild(harness.document.createElement('div'));
      const actions = { saveMemberEditor: async () => {}, noMemberChanges: () => {}, openMemberPermissions: () => {} };
      const mounted = await harness.mount(harness.html`<${GroupsMemberDialog} state=${state} actions=${actions} confirmDiscard=${async () => true} />`, host);
      const locked = level === 'restricted';
      assert.equal(host.querySelector('#edit-member-owner').disabled, locked);
      assert.equal(host.querySelector('#edit-member-perms').disabled, locked);
      if (locked) {
        assert.equal(host.querySelector('#edit-member-owner').getAttribute('aria-disabled'), 'true');
        assert.match(host.querySelector('#edit-member-owner-lock').dataset.why, /ownership and permissions[\s\S]*unrestricted trust/);
        assert.ok(host.querySelector('#edit-member-perms-lock'));
      } else {
        assert.equal(host.querySelector('#edit-member-owner-lock'), null);
      }
      await mounted.unmount();
    });
  }
});

test("another node's group profile picker offers no new profile: its editor saves to the page's node", async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [] };
    export function setLastSnapshot() {}
  `);
  const { createGroupsActions } = await harness.importDashboardModule('js/groups-actions.js');
  const state = { snapshot: { value: snapshot([]) } };
  const there = createGroupsActions({ state, node: 'inst_forge7', refresh: async () => {}, fetchImpl: async () => ({ ok: true, text: async () => '' }) });
  assert.match(there.newProfileLock(), /that node's own dashboard/);
  const here = createGroupsActions({ state, refresh: async () => {}, fetchImpl: async () => ({ ok: true, text: async () => '' }) });
  assert.equal(here.newProfileLock(), '');
});

test('a group header\'s notification hint opens the quick reader and sits beside the fold button', async (t) => {
  const harness = await createPreactHarness(t);
  const actions = { sort: () => {}, page: () => {}, setPageSize: () => {} };
  const alpha = {
    name: 'alpha',
    members: [{ conv_id: 'conv-a', agent_id: 'agt_a', title: 'builder', online: true, state: { status: 'working' } }],
  };
  const { state, host, mounted } = await mountGroups(t, harness, [alpha], actions);
  await harness.act(() => state.publish({
    ...snapshot([alpha]),
    messages_unread: 1,
    messages: [{ id: 7, from_agent: 'agt_a', from_conv: 'conv-a', subject: 'decide', read: false }],
  }));
  const details = host.querySelector('.group-box[data-group-key="alpha"]');
  const hint = details.querySelector(':scope > .group-summary .group-activity button.human-notification-hint');
  assert.ok(hint, 'the group-level hint is a button');

  const opened = [];
  const listen = (event) => opened.push(event.detail);
  harness.document.addEventListener('tclaude:open-human-notification', listen);
  t.after(() => harness.document.removeEventListener('tclaude:open-human-notification', listen));
  harness.fireEvent(hint, 'click');
  assert.equal(opened.length, 1);
  assert.equal(opened[0].messageId, 7);
  assert.equal(opened[0].sender.agent, 'agt_a');
  assert.equal(details.querySelector('.group-toggle').contains(hint), false, 'the hint sits beside the fold button, not inside it');

  await mounted.unmount();
  host.remove();
});
