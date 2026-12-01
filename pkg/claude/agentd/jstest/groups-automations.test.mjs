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
  assert.equal(model.automationsSummary(rows), '4 cron · 4 standing · 2 triggers');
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
    openCreate: () => true, openEdit: (job) => { calls.push(['edit cron', job.id]); return true; },
    openDuplicate: () => true, openStandingOrderCreate: () => true,
    openStandingOrderEdit: (order) => { calls.push(['edit order', order.id]); return true; },
    openTriggerEdit: (rule) => { calls.push(['edit trigger', rule.id]); return true; },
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
    reportError: (error) => { throw error; },
  };
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${GroupsList} host=${host} state=${state} actions=${actions} />`, host);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const q = (sel) => mounted.container.querySelector(sel);

  assert.equal(q('[data-group-automation-chip="alpha"]').textContent, '8');
  const leadChip = q('[data-automation-chip="a:ag_lead"]');
  assert.equal(leadChip.textContent, '3');
  assert.equal(q('[data-automation-chip="a:ag_dev"]'), null, 'no chip where nothing is scheduled');

  const section = q('[data-group-automations="alpha"]');
  assert.equal(section.classList.contains('open'), false, 'more than three rows start folded');
  await harness.act(() => harness.fireEvent(leadChip, 'click'));
  assert.equal(store.automationFilter.value.alpha, 'a:ag_lead');
  const opened = q('[data-group-automations="alpha"]');
  assert.ok(opened.classList.contains('open'), 'the chip unfolds the section');
  assert.match(opened.querySelector('.ga-filter').textContent, /lead · 3/);
  const dimmed = [...opened.querySelectorAll('tbody tr')].filter((tr) => tr.classList.contains('ga-dim')).map((tr) => tr.dataset.automation).sort();
  assert.equal(dimmed.includes('cron:11'), false);
  assert.equal(dimmed.includes('standing-order:21'), false);
  assert.equal(dimmed.includes('cron:14'), false);
  assert.equal(dimmed.length, 7, 'every other row dims');
  assert.ok(leadChip.classList.contains('active') || q('[data-automation-chip="a:ag_lead"]').classList.contains('active'));

  const row = (key) => q(`tr[data-automation="${key}"]`);
  await harness.act(() => harness.fireEvent(row('cron:11').querySelector('.ga-run'), 'click'));
  await harness.act(() => harness.fireEvent(row('cron:11').querySelector('.ga-toggle'), 'click'));
  await harness.act(() => harness.fireEvent(row('cron:11').querySelector('.ga-edit'), 'click'));
  await harness.act(() => harness.fireEvent(row('standing-order:21').querySelector('.ga-edit'), 'click'));
  await harness.act(() => harness.fireEvent(row('trigger:32').querySelector('.ga-edit'), 'click'));
  await harness.act(() => harness.fireEvent(row('cron:12').querySelector('.ga-remove'), 'click'));
  assert.deepEqual(calls, [
    ['runCron', 11], ['toggleCron', 11], ['edit cron', 11], ['edit order', 21], ['edit trigger', 32], ['deleteCron', 12],
  ]);
  assert.equal(row('trigger:32').querySelector('.ga-remove'), null, 'a global row is not deleted or switched from one group');
  assert.equal(row('trigger:32').querySelector('.ga-toggle'), null);
  assert.equal(row('standing-order:22').querySelector('.ga-run'), null, 'only cron jobs run now');
  assert.equal(row('cron:12').querySelector('.ga-toggle').getAttribute('aria-checked'), 'false', 'a disabled job shows its switch off');

  // Clearing the filter shows every row again.
  await harness.act(() => harness.fireEvent(q('.ga-filter'), 'click'));
  assert.equal(store.automationFilter.value.alpha, '');
  assert.equal(q('[data-group-automations="alpha"] tr.ga-dim'), null);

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
  assert.equal(mounted.container.querySelector('[data-group-automation-chip="empty"]'), null);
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
