import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

function memoryPrefs() {
  const values = new Map();
  return { getItem: (k) => values.get(k) ?? null, setItem: (k, v) => values.set(k, String(v)), removeItem: (k) => values.delete(k) };
}

function snapshot(groups) {
  return { groups, pending: [], ungrouped: [], retired: [], conversations: [], replaced: [], paging: {}, activity_bots: { regular: 'emoji', slop: 'off', wizard: 'off' } };
}

function stateDependencies() {
  return {
    columns: { list: () => [{ key: 'id', label: 'ID' }], hidden: () => false, setHidden: () => {}, deviationCount: () => 0 },
    reorder: (groups) => groups,
  };
}

const lead = { agent_id: 'ag_lead', conv_id: 'cv_lead', title: 'lead', online: true, state: { status: 'idle' } };
const dev = { agent_id: 'ag_dev', conv_id: 'cv_dev', title: 'dev', online: true, state: { status: 'idle' } };
const alpha = { id: 3, name: 'alpha', members: [lead, dev] };

const crons = [
  { id: 11, name: 'nudge lead', group_id: 3, group_name: 'alpha', target_kind: 'conv', target_agent: 'ag_lead', interval_seconds: 1800, enabled: true, next_due_at: '2099-01-01T00:00:00Z' },
  { id: 12, name: 'standup', group_id: 3, group_name: 'alpha', target_kind: 'group', interval_seconds: 7200, enabled: false },
  { id: 13, name: 'spawn reviewer', group_id: 3, group_name: 'alpha', target_kind: 'group', action_kind: 'spawn', cron_expr: '0 9 * * *', cron_desc: 'at 09:00', enabled: true },
  { id: 14, name: 'elsewhere', group_id: 4, group_name: 'beta', target_kind: 'conv', target_agent: 'ag_lead', interval_seconds: 60, enabled: true },
];
const orders = [
  { id: 21, name: 'lead on idle', target: { kind: 'conv', agent: 'ag_lead' }, trigger: { label: 'agent.idle' }, enabled: true },
  { id: 22, name: 'alpha wide', target: { kind: 'group', group_id: 3, group_name: 'alpha' }, trigger: { label: 'stop' }, enabled: true },
  { id: 23, name: 'attached', target: { kind: 'group', group_id: 9, group_name: 'other' }, additional_groups: [{ kind: 'group', group_id: 3, group_name: 'alpha' }], trigger: { label: 'stop' }, enabled: true },
  { id: 24, name: 'everyone', target: { kind: 'global' }, trigger: { label: 'stop' }, enabled: true },
  { id: 25, name: 'stranger', target: { kind: 'conv', agent: 'ag_other' }, trigger: { label: 'stop' }, enabled: true },
];
const triggers = [
  { id: 31, name: 'alpha trigger', scope: 'group', group: 'alpha', source: 'pr.opened', enabled: true, firings: [] },
  { id: 32, name: 'global trigger', scope: 'global', source: 'ci.failed', enabled: true, firings: [] },
];
const wheels = [
  { id: 'whl_alpha', name: 'alpha nudges', group: { id: 3, name: 'alpha' }, owner: null, mode: 'bag', enabled: true, locked: true,
    entries: [{ id: 1, text: 'a', weight: 2 }, { id: 2, text: 'b', weight: 1 }], used_by: [{ kind: 'cron', id: '11', name: 'nudge lead' }] },
  { id: 'whl_lead', name: 'lead lessons', group: null, owner: { agent: 'ag_lead', title: 'lead' }, mode: 'weighted', enabled: true, entries: [], used_by: [] },
  { id: 'whl_other', name: 'elsewhere', group: { id: 4, name: 'beta' }, owner: null, mode: 'weighted', enabled: true, entries: [], used_by: [] },
];
const jobRows = [...crons.map((cron) => ({ kind: 'cron', cron })), ...orders.map((order) => ({ kind: 'standing-order', order })), { kind: 'export', export: { id: 1 } }];

test('a group\'s automations are its cron jobs, the orders that reach it or a member, and its triggers; chips count only its own', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/group-automations-model.js');
  const rows = model.groupAutomationRows(alpha, { crons, orders, triggers });
  const ids = rows.map((r) => `${r.kind}:${r.id}`).sort();
  assert.deepEqual(ids, ['cron:11', 'cron:12', 'cron:13', 'cron:14', 'standing-order:21', 'standing-order:22', 'standing-order:23', 'standing-order:24', 'trigger:31', 'trigger:32'].sort());
  const byId = Object.fromEntries(rows.map((r) => [`${r.kind}:${r.id}`, r]));
  assert.equal(byId['cron:11'].agentKey, 'a:ag_lead');
  assert.equal(byId['cron:11'].agentLabel, 'lead');
  assert.equal(byId['cron:11'].when, 'every 30m');
  assert.equal(byId['cron:13'].when, 'at 09:00');
  assert.equal(byId['cron:13'].heavy, true, 'a spawn cron has the full editor');
  assert.equal(byId['standing-order:24'].global, true);
  assert.equal(byId['trigger:32'].global, true);
  const counts = model.automationCounts(rows);
  assert.equal(counts.group, 8, 'global rows are every group\'s, not counted');
  assert.equal(counts.byAgent.get('a:ag_lead'), 3, 'the crons (one of another group) and the order that address lead');
  assert.equal(counts.byAgent.get('a:ag_dev'), undefined);
  assert.equal(counts.pausedByAgent.get('a:ag_lead'), undefined, 'every job that addresses lead is enabled');
  const paused = model.automationCounts(model.groupAutomationRows(alpha, { crons: crons.map((c) => (c.id === 14 ? { ...c, enabled: false } : c)), orders }));
  assert.equal(paused.byAgent.get('a:ag_lead'), 3, 'a paused job still counts in the total');
  assert.equal(paused.pausedByAgent.get('a:ag_lead'), 1);
  assert.equal(model.automationsSummary(rows), '4 cron · 4 standing · 2 triggers');
  // Wheels: the one linked to the group and the one a member keeps as its
  // memory, never another group's; they count on no chip.
  const withWheels = model.groupAutomationRows(alpha, { wheels });
  assert.deepEqual(withWheels.map((r) => `${r.id}|${r.agentLabel}|${r.when}|${!!r.locked}`),
    ['whl_alpha||2 messages · used by 1|true', 'whl_lead|lead|0 messages · unused|false']);
  assert.equal(model.automationCounts(withWheels).group, 0);
  assert.equal(model.automationsSummary(withWheels), '2 wheels');
  const loose = model.groupAutomationRows(alpha, { crons: [{ id: 15, name: 'no group', group_id: 0, target_kind: 'conv', target_agent: 'ag_dev', interval_seconds: 60 }] });
  assert.deepEqual(loose.map((r) => r.agentLabel), ['dev'], 'a member\'s job outside any group is still the member\'s');
});

test('the Groups tab shows ⏱ chips and an Automations section whose controls run the Automations tab\'s actions', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }, controllerMod, store] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
    harness.importDashboardModule('js/jobs-controller.js'),
    harness.importDashboardModule('js/group-automations-store.js'),
  ]);
  const calls = [];
  const unregister = controllerMod.registerJobsController({
    openCreate: (prefill) => { calls.push(['create cron', prefill]); return true; },
    openEdit: (job, options = {}) => { calls.push(['edit cron', job.id, !!options.drawer]); return true; },
    openDuplicate: () => true,
    openStandingOrderCreate: (prefill) => { calls.push(['create order', prefill]); return true; },
    openTriggerCreate: (prefill, options = {}) => { calls.push(['create trigger', prefill, !!options.drawer]); return true; },
    openStandingOrderEdit: (order, options = {}) => { calls.push(['edit order', order.id, !!options.drawer]); return true; },
    openTriggerEdit: (rule, options = {}) => { calls.push(['edit trigger', rule.id, !!options.drawer]); return true; },
    openWheelCreate: (prefill, options = {}) => { calls.push(['create wheel', prefill, !!options.drawer]); return true; },
    actions: {
      toggleCron: async (job) => { calls.push(['toggleCron', job.id]); return true; },
      runCron: async (job) => { calls.push(['runCron', job.id]); return true; },
      deleteCron: async (job) => { calls.push(['deleteCron', job.id]); return true; },
    },
  });
  t.after(unregister);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  state.publish({ ...snapshot([alpha]), triggers_enabled: true });
  let jobLoads = 0;
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    loadTriggers: async () => triggers,
    loadAutomationJobs: async () => { jobLoads += 1; return jobRows; },
    loadWheels: async () => wheels,
    reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const q = (sel) => mounted.container.querySelector(sel);

  assert.equal(q('[data-group-automation-chip]'), null, 'the group header carries no chip');
  const leadChip = q('[data-automation-chip="a:ag_lead"]');
  assert.equal(leadChip.textContent, '3');
  assert.equal(q('[data-automation-chip="a:ag_dev"]'), null, 'no chip where nothing is scheduled');

  const section = q('[data-group-automations="alpha"]');
  assert.equal(section.classList.contains('open'), false, 'more than three rows start folded');
  // The chip opens lead's popover: its three rows, each with its controls.
  await harness.act(() => harness.fireEvent(leadChip, 'click'));
  const pop = q('.ga-pop');
  assert.ok(pop, 'the chip opens a popover');
  // The clock is the SVG line icon wherever the chip's count shows, never the
  // ⏱ glyph, which renders high beside the text.
  assert.ok(leadChip.querySelector('svg.ga-clock') && pop.querySelector('.ga-pop-head svg.ga-clock'));
  assert.doesNotMatch(pop.querySelector('.ga-pop-head').textContent, /⏱/);
  assert.equal(leadChip.getAttribute('aria-expanded'), 'true');
  assert.deepEqual([...pop.querySelectorAll('.ga-pop-row')].map((r) => r.dataset.automation).sort(), ['cron:11', 'cron:14', 'standing-order:21']);
  const popRow = (key) => pop.querySelector(`.ga-pop-row[data-automation="${key}"]`);
  await harness.act(() => harness.fireEvent(popRow('cron:11').querySelector('.ga-run'), 'click'));
  await harness.act(() => harness.fireEvent(popRow('cron:11').querySelector('.ga-toggle'), 'change'));
  assert.equal(popRow('standing-order:21').querySelector('.ga-run'), null, 'only cron jobs run now');
  assert.deepEqual(calls.splice(0), [['runCron', 11], ['toggleCron', 11]]);
  await harness.act(() => harness.fireEvent(pop.querySelector('.ga-pop-add'), 'click'));
  assert.deepEqual(calls.splice(0), [['create cron', { targetMode: 'solo', target: 'ag_lead', owner: 'ag_lead' }]]);
  assert.equal(q('.ga-pop'), null, 'adding closes the popover');
  await harness.act(() => harness.fireEvent(leadChip, 'click'));
  await harness.act(() => harness.fireEvent(q('.ga-pop .ga-pop-row[data-automation="cron:11"] .ga-edit'), 'click'));
  assert.deepEqual(calls.splice(0), [['edit cron', 11, false]], 'a simple job edits in the centred dialog');
  await harness.act(() => harness.fireEvent(leadChip, 'click'));
  await harness.act(() => harness.fireEvent(q('.ga-pop .ga-pop-show'), 'click'));
  assert.equal(q('.ga-pop'), null);
  assert.equal(store.automationFilter.value.alpha, 'a:ag_lead');
  const opened = q('[data-group-automations="alpha"]');
  assert.ok(opened.classList.contains('open'), 'the chip unfolds the section');
  assert.match(opened.querySelector('.ga-filter').textContent, /lead · 3/);
  assert.ok(opened.querySelector('.ga-filter svg.ga-clock'), 'the filter pill draws the same clock');
  const dimmed = [...opened.querySelectorAll('tbody tr')].filter((tr) => tr.classList.contains('ga-dim')).map((tr) => tr.dataset.automation).sort();
  assert.equal(dimmed.includes('cron:11'), false);
  assert.equal(dimmed.includes('standing-order:21'), false);
  assert.equal(dimmed.includes('cron:14'), false);
  assert.equal(dimmed.length, 9, 'every other row dims, the two wheels too');
  assert.ok(leadChip.classList.contains('active') || q('[data-automation-chip="a:ag_lead"]').classList.contains('active'));

  const row = (key) => q(`tr[data-automation="${key}"]`);
  await harness.act(() => harness.fireEvent(row('cron:11').querySelector('.ga-run'), 'click'));
  await harness.act(() => harness.fireEvent(row('cron:11').querySelector('.ga-toggle'), 'change'));
  await harness.act(() => harness.fireEvent(row('cron:11').querySelector('.ga-edit'), 'click'));
  await harness.act(() => harness.fireEvent(row('standing-order:21').querySelector('.ga-edit'), 'click'));
  await harness.act(() => harness.fireEvent(row('trigger:32').querySelector('.ga-edit'), 'click'));
  await harness.act(() => harness.fireEvent(row('cron:12').querySelector('.ga-remove'), 'click'));
  await harness.act(() => harness.fireEvent(row('cron:13').querySelector('.ga-edit'), 'click'));
  assert.deepEqual(calls, [
    ['runCron', 11], ['toggleCron', 11], ['edit cron', 11, false], ['edit order', 21, false], ['edit trigger', 32, true], ['deleteCron', 12],
    ['edit cron', 13, true],
  ], 'heavy editors (trigger rules, spawn crons) open in the drawer');
  assert.equal(row('trigger:32').querySelector('.ga-remove'), null, 'a global row is not deleted or switched from one group');
  assert.equal(row('trigger:32').querySelector('.ga-toggle'), null);
  assert.equal(row('standing-order:22').querySelector('.ga-run'), null, 'only cron jobs run now');
  assert.ok(row('cron:12').querySelector('input.ui-switch.ga-toggle'), 'the switch is the standard ui-switch');

  // Clearing the filter shows every row again.
  await harness.act(() => harness.fireEvent(q('.ga-filter'), 'click'));
  assert.equal(store.automationFilter.value.alpha, '');
  assert.equal(q('[data-group-automations="alpha"] tr.ga-dim'), null);

  // The section's ＋ is one menu over every kind, each opening its own
  // create flow prefilled to the group (the trigger editor in the drawer).
  calls.splice(0);
  const plus = () => q('[data-automation-add="alpha"]');
  // ＋ on the folded line unfolds the section and its menu stays open there.
  await harness.act(() => harness.fireEvent(q('[data-group-automations="alpha"] .gf-section-fill'), 'click'));
  assert.equal(q('[data-group-automations="alpha"]').classList.contains('open'), false, 'folded');
  await harness.act(() => harness.fireEvent(plus(), 'click'));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.ok(q('[data-group-automations="alpha"]').classList.contains('open'), '＋ on the folded line unfolds Automations');
  assert.ok(q('[data-automation-new="cron"]'), 'the menu survives the move into the open section');
  assert.equal(harness.document.activeElement, plus(), 'focus follows the button');
  await harness.act(() => harness.fireEvent(plus(), 'click'));
  assert.equal(q('[data-automation-new]'), null);
  await harness.act(() => harness.fireEvent(plus(), 'click'));
  assert.deepEqual([...q('[data-group-automations="alpha"]').querySelectorAll('[data-automation-new]')].map((el) => el.dataset.automationNew),
    ['cron', 'standing-order', 'trigger', 'wheel'], 'no processes outside Both');
  for (const kind of ['cron', 'standing-order', 'trigger', 'wheel']) {
    if (!q('[data-automation-new]')) await harness.act(() => harness.fireEvent(plus(), 'click'));
    await harness.act(() => harness.fireEvent(q(`[data-automation-new="${kind}"]`), 'click'));
    assert.equal(q('[data-automation-new]'), null, 'a pick closes the menu');
  }
  const scope = { targetMode: 'group', groupName: 'alpha', scopeGroup: 'alpha' };
  assert.deepEqual(calls.splice(0), [['create cron', scope], ['create order', scope],
    ['create trigger', { scope: 'group', group: 'alpha' }, true], ['create wheel', { group: { name: 'alpha' } }, true]]);

  // A mutation anywhere announces itself, and the section re-reads at once.
  const before = jobLoads;
  await harness.act(async () => { controllerMod.announceAutomationsChanged(harness.document); await new Promise((r) => setTimeout(r, 0)); });
  assert.equal(jobLoads, before + 1);
  await mounted.unmount();
});

test('without the Jobs island\'s controller the section is read-only, and with no automations it offers no chip', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
  state.initialize();
  state.publish(snapshot([alpha, { id: 4, name: 'empty', members: [] }]));
  const actions = {
    sort: () => {}, page: () => {}, setPageSize: () => {},
    loadAutomationJobs: async () => [{ kind: 'cron', cron: crons[0] }],
    reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const section = mounted.container.querySelector('[data-group-automations="alpha"]');
  assert.ok(section.classList.contains('open'), 'one row starts open');
  assert.equal(section.querySelector('.ga-run, .ga-edit, .ga-remove, .ga-toggle, .ga-add-btn'), null, 'no controls without the Automations editor');
  assert.ok(mounted.container.querySelector('[data-group-automations="empty"] .gf-empty'), 'an empty group says so');
  await mounted.unmount();
});

test('untilText reads a future instant', async (t) => {
  const harness = await createPreactHarness(t);
  const { untilText } = await harness.importDashboardModule('js/groups-automations.js');
  const now = Date.parse('2026-01-01T00:00:00Z');
  assert.equal(untilText('2026-01-01T00:00:30Z', now), 'due now');
  assert.equal(untilText('2026-01-01T00:12:00Z', now), 'in 12m');
  assert.equal(untilText('2026-01-01T03:00:00Z', now), 'in 3h');
  assert.equal(untilText('2026-01-03T00:00:00Z', now), 'in 2d');
  assert.equal(untilText('nope', now), '');
});

test('a job naming only a member\'s conv counts on that member; a disabled job shows no next run', async (t) => {
  const harness = await createPreactHarness(t);
  const model = await harness.importDashboardModule('js/group-automations-model.js');
  const rows = model.groupAutomationRows(alpha, { crons: [
    { id: 41, name: 'conv only', group_id: 0, target_kind: 'conv', target_conv: 'cv_dev', interval_seconds: 60, enabled: true, next_due_at: '2099-01-01T00:00:00Z' },
    { id: 42, name: 'off', group_id: 3, group_name: 'alpha', target_kind: 'group', interval_seconds: 60, enabled: false, next_due_at: '2000-01-01T00:00:00Z' },
  ] });
  const byId = Object.fromEntries(rows.map((r) => [r.id, r]));
  assert.equal(byId[41].agentKey, 'a:ag_dev', 'keyed as the member row keys itself');
  assert.equal(model.automationCounts(rows).byAgent.get('a:ag_dev'), 1);
  assert.equal(byId[41].next, '2099-01-01T00:00:00Z');
  assert.equal(byId[42].next, '', 'a disabled job is not due');
});

test('the poll re-reads the jobs only; a change re-reads triggers too; a failing source keeps the other\'s data', async (t) => {
  const harness = await createPreactHarness(t);
  const store = await harness.importDashboardModule('js/group-automations-store.js');
  const prev = { crons: [{ id: 1 }], orders: [], triggers: [{ id: 9 }], loaded: true, jobs: true };
  let triggerReads = 0;
  const data = await store.loadGroupAutomations({ loadJobs: async () => [{ kind: 'cron', cron: { id: 2 } }], loadTriggers: null }, prev);
  assert.deepEqual(data.crons.map((c) => c.id), [2]);
  assert.deepEqual(data.triggers, [], 'no trigger loader: none readable');
  await assert.rejects(
    store.loadGroupAutomations({ loadJobs: async () => { throw new Error('jobs down'); }, loadTriggers: async () => { triggerReads += 1; return [{ id: 10 }]; } }, prev),
    (error) => {
      assert.equal(error.message, 'jobs down');
      assert.deepEqual(error.data.crons.map((c) => c.id), [1], 'the failed source keeps its last data');
      assert.deepEqual(error.data.triggers.map((r) => r.id), [10], 'the other source still lands');
      return true;
    },
  );
  assert.equal(triggerReads, 1);

  // Through the hook: mount reads both, the poll only the jobs, a change both.
  const controller = await harness.importDashboardModule('js/jobs-controller.js');
  let jobs = 0; let rules = 0; let clock = 0;
  const actions = { loadAutomationJobs: async () => { jobs += 1; return []; }, loadTriggers: async () => { rules += 1; return []; }, reportError: () => {} };
  function Probe() { store.useGroupAutomationsLoader({ jobsEnabled: true, triggersEnabled: true, actions, doc: harness.document, now: () => clock }); return null; }
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${Probe} />`, host);
  await harness.act(() => new Promise((r) => setTimeout(r, 0)));
  assert.deepEqual([jobs, rules], [1, 1]);
  clock = store.REFRESH_MS;
  await harness.act(async () => { harness.document.dispatchEvent(new harness.document.defaultView.CustomEvent('tclaude:snapshot')); await new Promise((r) => setTimeout(r, 0)); });
  assert.deepEqual([jobs, rules], [2, 1], 'the poll leaves the per-rule firing reads alone');
  await harness.act(async () => { controller.announceAutomationsChanged(harness.document); await new Promise((r) => setTimeout(r, 0)); });
  assert.deepEqual([jobs, rules], [3, 2]);
  await mounted.unmount();
});

test('in the fused fleet view the section is read-only, even for this node\'s groups', async (t) => {
  const harness = await createPreactHarness(t);
  const [controllerMod, { GroupAutomationsSection }, store] = await Promise.all([
    harness.importDashboardModule('js/jobs-controller.js'),
    harness.importDashboardModule('js/groups-automations.js'),
    harness.importDashboardModule('js/group-automations-store.js'),
  ]);
  const unregister = controllerMod.registerJobsController({ openCreate: () => true, openEdit: () => true, openDuplicate: () => true, openStandingOrderCreate: () => true, actions: {} });
  t.after(unregister);
  store.groupAutomations.value = { crons: [crons[0]], orders: [], triggers: [], loaded: true, jobs: true };
  const home = { ...alpha, name: 'alpha@desk', fleet_node: { id: 'inst_self', home: true, local: true } };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupAutomationsSection} group=${home} triggers=${[{ id: 5, name: 'r', scope: 'group', group: 'alpha@desk', fleet_node: 'inst_self', source: 'pr.opened', enabled: true }]} />`, host);
  const section = mounted.container.querySelector('[data-group-automations="alpha@desk"]');
  assert.equal(section.querySelectorAll('tbody tr').length, 2, 'this node\'s cron job and its trigger');
  assert.equal(section.querySelector('.ga-run, .ga-edit, .ga-remove, .ga-toggle, [draggable="true"]'), null);
  const peer = { ...alpha, name: 'alpha@forge', fleet_node: { id: 'inst_forge', home: false, local: false } };
  const other = await harness.mount(harness.html`<${GroupAutomationsSection} group=${peer} triggers=${[]} />`, host.appendChild(harness.document.createElement('div')));
  assert.equal(other.container.querySelector('[data-group-automations]'), null, 'another node\'s group never matches this node\'s jobs by id');
  await mounted.unmount(); await other.unmount();
  store.groupAutomations.value = { crons: [], orders: [], triggers: [], loaded: false, jobs: false };
});

test('the editor openers carry the drawer flag; the Automations tab still opens them centred', async (t) => {
  const harness = await createPreactHarness(t);
  const { createJobsState } = await harness.importDashboardModule('js/jobs-state.js');
  const state = createJobsState({ snapshot: harness.signals.signal(null), prefs: { getItem: () => null, setItem: () => {}, removeItem: () => {} } });
  assert.equal(state.openTriggerEdit({ id: 1 }, { drawer: true }), true);
  assert.equal(state.triggerDialog.value.drawer, true);
  state.closeTriggerDialog();
  assert.equal(state.openCronEdit({ id: 2 }), true);
  assert.equal(state.dialog.value.drawer, false, 'the Automations tab still opens it centred');
});

// group-reorder.js imports the dashboard entry module, which needs a full
// page to boot, so the guard is checked at its source: the header's control
// selector names .ui-popover, which the header's hover cards carry.
test('a press inside a popover on the group header does not start a group drag', async () => {
  const { readFileSync } = await import('node:fs');
  const source = readFileSync(new URL('../dashboard/js/group-reorder.js', import.meta.url), 'utf8');
  const guard = source.match(/const ctl = e\.target\.closest\('([^']+)'\);/);
  assert.ok(guard, 'the header drag guard is where it was');
  assert.ok(guard[1].split(',').map((s) => s.trim()).includes('.ui-popover'));
});

test('a member\'s ⏱ chip marks paused automations with a yellow ‖ and says how many in its title', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createGroupsState }, { GroupsList }] = await Promise.all([
    harness.importDashboardModule('js/groups-state.js'),
    harness.importDashboardModule('js/groups-island.js'),
  ]);
  const leadJobs = (enabled) => [
    { kind: 'cron', cron: { ...crons[0], enabled: enabled[0] } },
    { kind: 'cron', cron: { ...crons[3], enabled: enabled[1] } },
    { kind: 'standing-order', order: { ...orders[0], enabled: enabled[2] } },
  ];
  const mountWith = async (enabled) => {
    const state = createGroupsState({ prefs: memoryPrefs(), resetOffsets: () => {}, ...stateDependencies() });
    state.initialize();
    state.publish(snapshot([alpha]));
    const actions = {
      sort: () => {}, page: () => {}, setPageSize: () => {},
      loadTriggers: async () => [], loadAutomationJobs: async () => leadJobs(enabled), loadWheels: async () => [],
      reportError: (error) => { throw error; },
    };
    const host = harness.document.body.appendChild(harness.document.createElement('div'));
    const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
    await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
    const chip = mounted.container.querySelector('[data-automation-chip="a:ag_lead"]');
    const view = { text: chip.textContent, title: chip.getAttribute('title'), paused: chip.getAttribute('data-paused'), mark: !!chip.querySelector('svg.ga-clock-paused .ga-paused-mark') };
    await harness.act(() => mounted.unmount());
    host.remove();
    return view;
  };

  const active = await mountWith([true, true, true]);
  assert.deepEqual(active, { text: '3', title: '3 automations for lead (cron jobs, standing orders)', paused: null, mark: false }, 'all active: today\'s chip');
  const mixed = await mountWith([true, false, true]);
  assert.deepEqual(mixed, { text: '3', title: '3 automations for lead: 2 active, 1 paused (cron jobs, standing orders)', paused: '1', mark: true }, 'one paused: the mark, the total unchanged');
  const all = await mountWith([false, false, false]);
  assert.deepEqual(all, { text: '3', title: '3 automations for lead: all paused (cron jobs, standing orders)', paused: '3', mark: true });
});
