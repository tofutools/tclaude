import test from 'node:test';
import assert from 'node:assert/strict';
import { assertSameNode } from './assertions.mjs';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { holdClock, pass } from './held-clock.mjs';

function prefs() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function choose(select, value) {
  for (const option of select.options) {
    if (option.value === value) option.setAttribute('selected', '');
    else option.removeAttribute('selected');
  }
  Object.defineProperty(select, 'value', { configurable: true, writable: true, value });
}

function controlForLabel(root, prefix) {
  return [...root.querySelectorAll('label')]
    .find((label) => label.textContent.trim().startsWith(prefix))?.querySelector('input,select,textarea');
}

function page(name = 'Daily summary') {
  return {
    export_jobs_active: 1,
    jobs: [
      { kind: 'cron', cron: {
        id: 1, name, enabled: true, target_kind: 'group', group_name: 'alpha',
        owner_label: 'Johan', last_run_status: 'ok', last_run_at: '2026-07-11T10:00:00Z',
        interval_seconds: 300, subject: 'Status', body: 'Send status',
      } },
      { kind: 'export', export: {
        id: 2, title: 'Agent export', conv_label: 'worker', conv_id: 'conv-2',
        status: 'ready', ready: true, artifact_name: 'summary.md', artifact_size: 2048,
        created_at: '2026-07-11T11:00:00Z',
      } },
      { kind: 'standing-order', order: {
        id: 3, name: 'pr-early', revision: 2, enabled: true, operator_authored: true,
        target: { kind: 'group', group_id: 7, group_name: 'tclaude', role: 'worker' },
        summary: 'Push the PR early.', trigger: { event: 'session.start', label: 'session start (compact)' },
        timing: 'same-continuation', cadence: 'once-per-generation',
        capability: { status: 'degraded', transport: 'hook-context', detail: 'OpenCode uses a queued turn.' },
        last_evaluation: {
          at: '2026-07-11T12:00:00Z', outcome: 'not-evaluated-trimmed',
          problem: true, detail: 'Tool input was trimmed.',
        },
      } },
    ],
    paging: { jobs: { offset: 0, limit: 50, total: 3, total_unfiltered: 3 } },
  };
}

test('unavailable cron targets report the clicked name and stay in Automations', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  const { createJobsState } = await harness.importDashboardModule('js/jobs-state.js');
  const { JobsApp } = await harness.importDashboardModule('js/jobs-island.js');
  const { dashboardState } = await harness.importDashboardModule('js/snapshot-store.js');
  const { groupsState } = await harness.importDashboardModule('js/groups-state.js');
  const { shellState } = await harness.importDashboardModule('js/shell-state.js');
  const data = page();
  const agent = { agent_id: 'agt_stevie', title: 'Stevie', online: true, groups: ['alpha'] };
  data.jobs.push({ kind: 'cron', cron: { id: 8, name: 'nightly', target_agent: agent.agent_id, target_label: agent.title } });
  dashboardState.activeTab.value = 'jobs';
  dashboardState.snapshot.value = data;
  const state = createJobsState({ snapshot: dashboardState.snapshot, prefs: prefs() });
  state.initialize();
  state.beginRequest(1);
  state.commitRequest(1);
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${{}} />`);
  const click = async (name, pattern) => {
    const target = getByRole(mounted.container, 'button', { name });
    await harness.act(() => target.click());
    assert.match(shellState.toast.value.message, pattern);
    assert.equal(dashboardState.activeTab.value, 'jobs');
  };
  await click('Stevie', /find Stevie in Groups/);
  await click('group:alpha', /show group:alpha in Groups/);
  dashboardState.snapshot.value = { ...data, retired: [agent] };
  await click('Stevie', /Stevie is retired/);
  dashboardState.snapshot.value = {
    ...data, agents: [agent], groups: [{ name: 'steward', scribe: true, online: 0, members: [{ ...agent, online: false }] }],
  };
  groupsState.visibility.value = { ...groupsState.visibility.value, scribe: true, steward: false };
  await click('Stevie', /show Stevie in Groups/);
  dashboardState.snapshot.value = { ...data, agents: [agent], groups: [{ name: 'alpha', members: [agent] }] };
  groupsState.query.value = 'unrelated';
  await click('Stevie', /show Stevie in Groups/);
  assert.equal(groupsState.query.value, 'unrelated');
  await mounted.unmount();
});

test('Jobs island renders reactively and preserves keyed DOM/focus across polls', async (t) => {
  holdClock(t);
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp, JobsBadge }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const snapshot = harness.signals.signal(null);
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  snapshot.value = page();
  state.beginRequest(1);
  state.commitRequest(1);
  const calls = [];
  const actions = {
    refresh: async () => { calls.push('refresh'); },
    openCronCreate: () => calls.push('create'), openCronEdit: () => calls.push('edit'),
    openCronDuplicate: () => calls.push('duplicate'),
    runCron: () => calls.push('run'), toggleCron: () => calls.push('toggle'),
    deleteCron: () => calls.push('delete'), downloadExport: () => calls.push('download'),
    dismissExport: () => calls.push('dismiss'),
    openStandingOrderCreate: () => calls.push('order-create'),
    openStandingOrderEdit: () => calls.push('order-edit'),
    toggleStandingOrder: () => calls.push('order-toggle'),
    deleteStandingOrder: () => calls.push('order-delete'),
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  const badge = await harness.mount(harness.html`<${JobsBadge} state=${state} />`);
  assert.equal(badge.container.querySelector('#jobs-badge').textContent, '1');
  assert.equal(badge.container.querySelector('#jobs-badge').hidden, false);

  const filter = getByRole(mounted.container, 'textbox', { name: 'Filter automations' });
  assert.equal(filter.value, '');
  await harness.act(() => {
    snapshot.value = { ...page(), groups: [
      { name: 'store', members: [] }, { name: 'payments', parent: 'store', members: [] },
    ] };
  });
  const group = mounted.container.querySelector('.jobs-group-choice[title="store"]');
  assert.ok(group);
  assert.equal(group.nextElementSibling, getByRole(mounted.container, 'button', { name: 'Collapse store' }),
    'the fold control follows the name so it cannot indent the parent');
  await harness.act(() => harness.fireEvent(group, 'click'));
  assert.equal(new URLSearchParams(state.params.value).get('group'), 'store');
  const child = () => mounted.container.querySelector('.jobs-group-choice[title="payments"]');
  const filterState = state.params.value;
  assert.ok(child());
  await harness.act(() => harness.fireEvent(getByRole(mounted.container, 'button', { name: 'Collapse store' }), 'click'));
  assert.equal(child(), null);
  assert.equal(state.params.value, filterState, 'folding changes only the visible tree');
  assert.equal(group.getAttribute('aria-pressed'), 'true');
  const find = mounted.container.querySelector('[name="jobs-group-search"]');
  await harness.input(find, 'pay');
  assert.ok(child(), 'search finds a hidden descendant');
  await harness.input(find, '');
  assert.equal(child(), null, 'clearing search restores folded branches');
  await harness.act(() => harness.fireEvent(getByRole(mounted.container, 'button', { name: 'Expand store' }), 'click'));
  assert.ok(child());
  assert.equal(state.params.value, filterState);
  await harness.act(() => harness.fireEvent(mounted.container.querySelector('.jobs-pin'), 'click'));
  await harness.act(() => harness.fireEvent(child(), 'click'));
  await harness.act(() => harness.fireEvent(getByRole(mounted.container, 'button', { name: 'Collapse store' }), 'click'));
  assert.equal(child(), null);
  assert.match(mounted.container.querySelector('.jobs-group-active').textContent, /payments/);
  await harness.act(() => harness.fireEvent(group, 'click'));
  assert.equal(mounted.container.querySelector('.jobs-group-active'), null);
  const enabled = mounted.container.querySelector('select[aria-label="Enabled state"]');
  const outcome = mounted.container.querySelector('select[aria-label="Last result"]');
  await harness.act(() => {
    choose(enabled, 'enabled');
    harness.fireEvent(enabled, 'change');
  });
  await harness.act(() => {
    choose(outcome, 'failed');
    harness.fireEvent(outcome, 'change');
  });
  const params = new URLSearchParams(state.params.value);
  assert.equal(params.get('state'), 'enabled');
  assert.equal(params.get('result'), 'failed');
  assert.equal(params.get('group'), 'store');
  const clear = getByRole(mounted.container, 'button', { name: 'Reset' });
  await harness.act(() => harness.fireEvent(clear, 'click'));
  assert.doesNotMatch(state.params.value, /group=|state=|result=/);
  let navigated = null;
  harness.document.addEventListener('tclaude:navigated', (event) => { navigated = event.detail?.location; });
  const standingOrders = getByRole(mounted.container, 'tab', { name: 'Standing orders' });
  assert.equal(standingOrders.getAttribute('href'), '/automations/standing-orders');
  await harness.act(() => harness.fireEvent(standingOrders, 'click', { button: 0 }));
  assert.equal(state.kind.value, 'standing-order');
  assert.deepEqual(navigated, { tab: 'jobs', subtab: 'standing-orders' });
  assert.match(state.params.value, /kind=standing-order/);
  assert.equal(standingOrders.getAttribute('aria-selected'), 'true');
  assert.match(mounted.container.textContent, /Loading standing orders/);
  assert.equal(mounted.container.querySelector('#jobs-list table'), null);
  assert.ok(calls.includes('refresh'));
  const allJobs = getByRole(mounted.container, 'tab', { name: 'All' });
  assert.equal(allJobs.getAttribute('href'), '/automations');
  await harness.act(() => harness.fireEvent(allJobs, 'click', { button: 0 }));
  assert.equal(state.kind.value, 'all');
  const cronJobs = getByRole(mounted.container, 'tab', { name: 'Cron jobs' });
  const space = harness.fireEvent(cronJobs, 'keydown', { key: ' ' });
  assert.equal(space.defaultPrevented, true, 'Space is handled like the former native button');
  assert.equal(state.kind.value, 'cron');
  await harness.act(() => harness.fireEvent(allJobs, 'click', { button: 0 }));
  assert.equal(state.kind.value, 'all');
  const settle = async (id) => harness.act(() => {
    state.beginRequest(id);
    state.commitRequest(id);
  });
  assert.equal(mounted.container.querySelector('#jobs-list table'), null);
  assert.equal(mounted.container.querySelector('#filter-jobs-count').textContent, '');
  assert.match(mounted.container.textContent, /Loading automations/);
  await settle(10);
  const cronRow = mounted.container.querySelector('tr[data-key="cron-1"]');
  const orderRow = mounted.container.querySelector('tr[data-key="standing-order-3"]');
  const cronLight = getByRole(cronRow, 'button', { name: 'Disable cron job Daily summary' });
  assert.equal(cronLight.textContent, '●');
  await harness.act(() => cronLight.click());
  await harness.act(() => getByRole(orderRow, 'button', { name: 'Disable standing order pr-early' }).click());
  assert.deepEqual(calls.splice(-2), ['toggle', 'order-toggle']);
  assert.equal(mounted.container.querySelector('[data-key="export-2"] .status-dot'), null);
  assert.match(orderRow.textContent, /pr-early/);
  assert.match(orderRow.textContent, /not-evaluated-trimmed/);
  assert.ok(orderRow.querySelector('.state-error'), 'trimmed evaluation is visually distinct');
  await harness.act(() => harness.fireEvent(getByRole(orderRow, 'button', { name: 'edit' }), 'click'));
  await harness.act(() => harness.fireEvent(getByRole(orderRow, 'button', { name: 'disable' }), 'click'));
  assert.ok(calls.includes('order-edit'));
  assert.ok(calls.includes('order-toggle'));
  const edit = getByRole(cronRow, 'button', { name: 'edit' });
  for (const name of ['Edit cron job Daily summary', 'Daily summary']) {
    await harness.act(() => harness.fireEvent(getByRole(cronRow, 'button', { name }), 'click'));
  }
  assert.equal(calls.filter(call => call === 'edit').length, 2);
  assert.equal(getByRole(cronRow, 'button', { name: 'group:alpha' }).title, 'Show group in Groups');
  edit.focus();
  const selectedTextNode = cronRow.querySelector('.rowname').firstChild;

  await harness.act(() => {
    snapshot.value = page('Daily summary');
    state.beginRequest(2);
    state.commitRequest(2);
  });
  assertSameNode(mounted.container.querySelector('tr[data-key="cron-1"]'), cronRow);
  assertSameNode(cronRow.querySelector('.rowname').firstChild, selectedTextNode,
    'unchanged text node remains a valid browser-selection anchor');
  assertSameNode(harness.document.activeElement, edit);

  await harness.act(() => {
    snapshot.value = {
      ...page('Daily summary'),
      paging: { jobs: { offset: 0, limit: 50, total: 60, total_unfiltered: 60 } },
    };
  });
  const nextPage = () => getByRole(mounted.container, 'button', { name: 'Next page' });
  await harness.act(() => harness.fireEvent(edit, 'click'));
  assert.ok(calls.includes('edit'));
  const duplicate = getByRole(cronRow, 'button', { name: 'duplicate' });
  await harness.act(() => harness.fireEvent(duplicate, 'click'));
  assert.ok(calls.includes('duplicate'));
  const kindHeader = [...mounted.container.querySelectorAll('th')]
    .find((header) => header.textContent.includes('Kind'));
  await harness.act(() => harness.fireEvent(kindHeader, 'keydown', { key: 'Enter' }));
  assert.equal(mounted.container.querySelector('#jobs-list table'), null);
  await settle(11);
  assert.equal(mounted.container.querySelector('th[aria-sort="ascending"]').textContent.includes('Kind'), true);

  assert.equal(state.offset.value, 0, 'sorting starts at the first page');
  await harness.input(filter, 'cron');
  assert.equal(state.query.value, 'cron');
  await pass(275);
  assert.ok(calls.includes('refresh'));

  assert.equal(mounted.container.querySelector('#jobs-list table'), null);
  await settle(12);
  await harness.act(() => harness.fireEvent(nextPage(), 'click'));
  assert.equal(state.offset.value, 50, 'failed successor request targets the next page');
  await harness.act(() => {
    state.beginRequest(3);
    state.failRequest(3, new Error('network down'));
  });
  assert.match(getByRole(mounted.container, 'alert').textContent, /network down/);
  assert.equal(mounted.container.querySelectorAll('tbody tr').length, 0, 'old page stays hidden on failure');
  assert.equal(mounted.container.querySelector('[aria-label="Next page"]'), null);
  const retry = getByRole(mounted.container, 'button', { name: 'Retry' });
  const refreshesBeforeRetry = calls.filter((call) => call === 'refresh').length;
  await harness.act(() => harness.fireEvent(retry, 'click'));
  assert.equal(calls.filter((call) => call === 'refresh').length, refreshesBeforeRetry + 1);
  assert.equal(mounted.container.querySelector('[aria-label="Next page"]'), null);
  assert.match(state.params.value, /offset=50/, 'Retry keeps targeting the failed requested page');
  await badge.unmount();
  await mounted.unmount();
});

test('Standing-order target renders from the stable agent without a live conversation', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const snapshot = harness.signals.signal(null);
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  const data = page();
  data.jobs[2].order.target = { kind: 'conv', agent: 'agt_persistent', conv: '' };
  snapshot.value = data;
  state.beginRequest(1);
  state.commitRequest(1);

  const actions = {
    refresh: () => {}, openCronCreate: () => {}, openCronEdit: () => {}, openCronDuplicate: () => {}, runCron: () => {},
    toggleCron: () => {}, deleteCron: () => {}, downloadExport: () => {}, dismissExport: () => {},
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  const row = mounted.container.querySelector('tr[data-key="standing-order-3"]');
  assert.match(row.textContent, /agt_persiste/);
  assert.doesNotMatch(row.textContent, /no target/);
  await mounted.unmount();
});

test('cron spawn rows expose honest action and worker outcomes while a peer without triggers keeps editing inert', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const data = page();
  data.jobs = [{ kind: 'cron', cron: {
    id: 11, name: 'night-review', enabled: true, target_kind: 'group', group_name: 'alpha',
    owner_label: 'Johan', last_run_status: 'permission_denied', last_run_at: '2026-07-11T10:00:00Z',
    interval_seconds: 3600, action_kind: 'spawn', spawn_profile: 'reviewer',
    spawn_roles: ['reviewer'], spawn_instruction_template: 'Review the queue',
    spawn_concurrency_policy: 'Allow', spawn_max_live_workers: 2,
  } }];
  data.paging.jobs = { offset: 0, limit: 50, total: 1, total_unfiltered: 1 };
  const snapshot = harness.signals.signal(data);
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize(); state.beginRequest(1); state.commitRequest(1);
  let logLoads = 0;
  const actions = {
    refresh: () => {}, openCronCreate: () => {}, openCronEdit: () => {}, openCronDuplicate: () => {},
    runCron: () => {}, toggleCron: () => {}, deleteCron: () => {},
    loadCronLogs: async () => {
      logLoads += 1;
      if (logLoads > 1) return [
        { id: 3, fired_at: '2026-07-11T11:00:00Z', status: 'spawn_failed', error_msg: 'a long actionable failure detail that must remain fully available to the operator' },
      ];
      return [
        { id: 2, fired_at: '2026-07-11T10:00:00Z', status: 'permission_denied', error_msg: 'owner lacks permission' },
        { id: 1, fired_at: '2026-07-11T09:00:00Z', status: 'spawned', worker_id: 42, worker_agent: 'agt_worker_identity' },
      ];
    },
    downloadExport: () => {}, dismissExport: () => {},
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  const row = mounted.container.querySelector('tr[data-key="cron-11"]');
  assert.match(row.textContent, /⚡ spawn/);
  assert.match(row.textContent, /reviewer.*Allow.*up to 2/);
  assert.ok(row.querySelector('.state-error'), 'the real permission denial is never painted as success');
  await harness.act(() => harness.fireEvent(getByRole(row, 'button', { name: 'logs' }), 'click'));
  await harness.act(() => Promise.resolve());
  assert.equal(logLoads, 1);
  const inspector = mounted.container.querySelector('.cron-run-inspector-row');
  assert.match(inspector.textContent, /permission_denied/);
  assert.match(inspector.textContent, /owner lacks permission/);
  assert.match(inspector.textContent, /spawned/);
  assert.match(inspector.textContent, /agt_worker/);
  assert.match(inspector.textContent, /worker #42/);
  await harness.act(() => harness.fireEvent(getByRole(row, 'button', { name: 'hide logs' }), 'click'));
  await harness.act(() => harness.fireEvent(getByRole(row, 'button', { name: 'logs' }), 'click'));
  await harness.act(() => Promise.resolve());
  assert.equal(logLoads, 2, 'each expansion refreshes the ledger rather than reusing a stale snapshot');
  const refreshedDetail = mounted.container.querySelector('.cron-run-detail');
  assert.match(refreshedDetail.textContent, /long actionable failure detail/);
  assert.equal(refreshedDetail.title, refreshedDetail.textContent, 'full error detail is exposed accessibly');

  await harness.act(() => { snapshot.value = { ...data, peer_view: { level: 'restricted' } }; });
  const gatedRow = mounted.container.querySelector('tr[data-key="cron-11"]');
  assert.equal(getByRole(gatedRow, 'button', { name: 'edit' }).disabled, true);
  assert.equal(gatedRow.querySelectorAll('.cron-link:disabled').length, 2);
  assert.equal(getByRole(gatedRow, 'button', { name: 'duplicate' }).disabled, true);
  assert.match(getByRole(gatedRow, 'button', { name: 'edit' }).title, /Triggers off/);
  assert.match(gatedRow.textContent, /Triggers are off on this node.*editing unavailable/);
  assert.match(gatedRow.textContent, /⚡ spawn/, 'history on such a peer remains readable');
  await mounted.unmount();
});

test('Triggers sub-view stays absent and a stale deep link falls back on a peer without triggers', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const snapshot = harness.signals.signal({ ...page(), peer_view: { level: 'restricted' } });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.setKind('trigger');
  state.beginRequest(1);
  state.commitRequest(1);
  let triggerLoads = 0;
  const actions = {
    refresh: () => {}, loadTriggers: async () => { triggerLoads += 1; return []; },
    openCronCreate: () => {}, openCronEdit: () => {}, openCronDuplicate: () => {}, runCron: () => {},
    toggleCron: () => {}, deleteCron: () => {}, downloadExport: () => {}, dismissExport: () => {},
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  await harness.act(() => Promise.resolve());
  assert.equal(mounted.container.querySelector('[role="tab"][href="/automations/triggers"]'), null);
  assert.equal(mounted.container.querySelector('.trigger-filter-bar'), null);
  assert.equal(triggerLoads, 0, 'the gated trigger API is not called');
  assert.equal(state.kind.value, 'all', 'a stale trigger deep link returns to Automations');
  await mounted.unmount();
});

test('Jobs island exposes loading, empty, badge, and retry states', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const snapshot = harness.signals.signal(null);
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.beginRequest(1);
  const actions = {
    refresh: () => {}, openCronCreate: () => {}, openCronEdit: () => {}, openCronDuplicate: () => {}, runCron: () => {},
    toggleCron: () => {}, deleteCron: () => {}, downloadExport: () => {}, dismissExport: () => {},
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  assert.match(mounted.container.textContent, /Loading automations/);

  await harness.act(() => state.failRequest(1, new Error('offline')));
  assert.match(getByRole(mounted.container, 'alert').textContent, /offline/);
  assert.doesNotMatch(mounted.container.textContent, /No exports, cron jobs, or standing orders yet/,
    'a failed first load is not an empty result');

  state.beginRequest(2);

  await harness.act(() => {
    snapshot.value = { jobs: [], export_jobs_active: 0, paging: { jobs: { total: 0, total_unfiltered: 0 } } };
    state.commitRequest(2);
  });
  assert.match(mounted.container.textContent, /No exports, cron jobs, or standing orders yet/);
  assert.equal(mounted.container.querySelector('#filter-jobs-count').textContent, '0 items');
  await mounted.unmount();
});

test('production loader dynamically mounts and unmounts the Jobs feature graph', async (t) => {
  const harness = await createPreactHarness(t);
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  host.id = 'jobs-root';
  const badgeHost = harness.document.body.appendChild(harness.document.createElement('span'));
  badgeHost.id = 'jobs-badge-root';
  const dialogHost = harness.document.body.appendChild(harness.document.createElement('div'));
  dialogHost.id = 'jobs-cron-dialog-root';
  let refreshes = 0;
  const [{ mountJobsFeature }, { openCronCreateModal }, { jobsState }] = await Promise.all([
    harness.importDashboardModule('js/preact-loader.js'),
    harness.importDashboardModule('js/jobs-controller.js'),
    harness.importDashboardModule('js/jobs-state.js'),
  ]);
  const cleanup = await mountJobsFeature({
    requestMutation: async () => {}, refresh: async () => { refreshes += 1; }, confirm: async () => true,
    notify: () => {}, download: () => {}, confirmDiscard: async () => true,
  });
  assert.equal(typeof cleanup, 'function');
  assert.ok(host.querySelector('#filter-jobs'));
  assert.ok(badgeHost.querySelector('#jobs-badge'));
  assert.equal(dialogHost.childElementCount, 0);
  await harness.act(() => harness.document.dispatchEvent(new harness.window.CustomEvent(
    'tclaude:restore-location',
    { detail: { location: { tab: 'jobs', subtab: 'standing-orders' } } },
  )));
  assert.equal(jobsState.kind.value, 'standing-order',
    'a deep-link/history restore selects the matching Automations view');
  assert.equal(refreshes, 1, 'restoring a different view refreshes its server-side window');
  await harness.act(() => openCronCreateModal({
    targetMode: 'solo', target: 'agt_one', interval: '5m', body: 'hello',
  }));
  assert.ok(dialogHost.querySelector('#cron-create-modal'), 'launcher-only controller opens the Jobs-owned dialog');
  cleanup();
  assert.equal(host.childElementCount, 0);
  assert.equal(badgeHost.childElementCount, 0);
  assert.equal(dialogHost.childElementCount, 0);
});

test('Triggers sub-view renders rule summaries and expands the firing inspector', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  const snapshot = harness.signals.signal({ ...page(), groups: [{ id: 2, name: 'alpha' }] });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.beginRequest(1);
  state.commitRequest(1);
  const rule = {
    id: 7, name: 'review new PRs', row_version: 3, enabled: true,
    operator_authored: true, scope: 'group', group: 'alpha', source: 'ci.failed',
    author_is_agent: false, draft_filter: 'only', debounce_seconds: 60, cooldown_seconds: 300,
    actions: [{ type: 'message', message: { target: 'pr.author_agent', body_template: 'Review {{pr.url}}' } }],
  };
  const firing = {
    id: 9, outcome: 'partial_failure', detail: 'one action denied', event_ref: 'pr.opened:agt_author:https://example/pr/2',
    source: 'ci.failed', previous_state: 'success', current_state: 'failure',
    fact_observed_at: '0001-01-01T00:00:00Z', dwell_started_at: '0001-01-01T00:00:00Z',
    started_at: '2026-07-11T11:00:00Z', finished_at: '2026-07-11T11:00:01Z',
    actions: [
      { id: 10, action_type: 'message', outcome: 'permission_denied', detail: 'message.send not held' },
      { id: 11, action_type: 'spawn', outcome: 'max_live_workers', detail: 'one worker still active' },
    ],
  };
  let toggleSucceeds = false;
  const actions = {
    refresh: async () => {}, loadTriggers: async () => [{ ...rule, firings: [firing] }],
    loadTriggerDetail: async () => ({ ...rule, firings: [firing], dwell_states: [] }), toggleTrigger: async () => toggleSucceeds,
    deleteTrigger: async () => true, openTriggerCreate: state.openTriggerCreate,
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  const tab = getByRole(mounted.container, 'tab', { name: 'Triggers' });
  assert.equal(tab.getAttribute('href'), '/automations/triggers');
  await harness.act(() => harness.fireEvent(tab, 'click', { button: 0 }));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.equal(state.kind.value, 'trigger');
  assert.doesNotMatch(state.params.value, /kind=trigger/, 'the separate trigger collection never leaks into /api/jobs');
  const row = mounted.container.querySelector('tr[data-key="trigger-7"]');
  assert.match(row.textContent, /review new PRs/);
  assert.match(row.textContent, /group:alpha/);
  const open = harness.fireEvent(row, 'keydown', { key: 'Enter' });
  assert.equal(open.defaultPrevented, true);
  await harness.act(() => Promise.resolve());
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.match(mounted.container.querySelector('.trigger-inspector').textContent, /permission_denied/);
  assert.match(mounted.container.querySelector('.trigger-inspector').textContent, /message.send not held/);
  assert.match(mounted.container.querySelector('.trigger-firing-context').textContent, /ci.failed/);
  assert.match(mounted.container.querySelector('.trigger-firing-context').textContent, /success → failure/,
    'recorded CI transition evidence is shown without inferring live state');
  assert.doesNotMatch(mounted.container.querySelector('.trigger-firing-context').textContent, /0001|observed|dwell began/,
    'Go zero timestamps are not presented as real PR firing evidence');
  assert.equal(mounted.container.querySelectorAll('.trigger-verdicts .trigger-fail').length, 0,
    'valid configured alternatives are never presented as failed event facts');
  assert.equal(mounted.container.querySelectorAll('.trigger-action-outcome .trigger-fail').length, 2,
    'permission and concurrency failures are both visibly failures');
  const enabled = row.querySelector('input[type="checkbox"]');
  enabled.checked = false;
  await harness.act(() => harness.fireEvent(enabled, 'change'));
  assert.equal(enabled.checked, true, 'failed toggle rolls the native control back to server state');
  toggleSucceeds = true;
  await harness.act(() => harness.fireEvent(getByRole(mounted.container, 'button', { name: '+ new trigger' }), 'click'));
  assert.equal(state.triggerDialog.value.kind, 'create');
  await mounted.unmount();
});

test('Trigger editor uses stacked WHEN WHERE THEN steps and shows spawn authority provenance', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { TriggerDialogRoot }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-triggers.js'),
  ]);
  const snapshot = harness.signals.signal({ groups: [{ id: 2, name: 'alpha' }], harnesses: [
    { name: 'claude', display_name: 'Claude Code', can_observe_awaiting_input: true },
    { name: 'codex', display_name: 'Codex CLI', can_observe_awaiting_input: true },
    { name: 'copilot', display_name: 'GitHub Copilot CLI', can_observe_awaiting_input: false },
  ] });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.openTriggerCreate();
  let convertedSaved = null;
  const mounted = await harness.mount(harness.html`<${TriggerDialogRoot} state=${state} actions=${{
    saveTrigger: async (request) => { convertedSaved = request; return {}; },
  }} />`);
  assert.match(mounted.container.textContent, /WHEN/);
  assert.match(mounted.container.textContent, /WHERE/);
  assert.match(mounted.container.textContent, /THEN/);
  let source = mounted.container.querySelector('.trigger-fields select');
  assert.deepEqual([...source.options].map((option) => option.value),
    ['pr.opened', 'pr.updated', 'pr.merged', 'ci.failed', 'ci.succeeded', 'agent.idle', 'agent.awaiting_input', 'usage.reset']);
  await harness.input(controlForLabel(mounted.container, 'Debounce (seconds)'), '600');
  const then = [...mounted.container.querySelectorAll('.trigger-step-head')]
    .find((button) => button.textContent.includes('THEN'));
  await harness.act(() => harness.fireEvent(then, 'click'));
  assert.match(mounted.container.textContent, /Firings are re-authorized as the owning principal/);
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{pr.url}}/);
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{event.previous_state}}/);
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{event.current_state}}/);
  const when = [...mounted.container.querySelectorAll('.trigger-step-head')]
    .find((button) => button.textContent.includes('WHEN'));
  await harness.act(() => harness.fireEvent(when, 'click'));
  source = mounted.container.querySelector('.trigger-fields select');
  await harness.act(() => {
    choose(source, 'agent.awaiting_input');
    harness.fireEvent(source, 'change');
  });
  const sustained = mounted.container.querySelector('.trigger-fields input[type="number"][min="1"]');
  assert.equal(sustained.value, '300', 'entering the state-source family applies a valid sustained default');
  assert.equal(controlForLabel(mounted.container, 'Debounce after dwell').value, '600',
    'source conversion keeps the evaluator delay visible instead of silently clearing or hiding it');
  assert.match(mounted.container.textContent, /Debounce then delays firing after the dwell matures/);
  assert.doesNotMatch(mounted.container.textContent, /Draft PRs/, 'PR-only predicates are not presented as state predicates');
  const capabilities = mounted.container.querySelector('.trigger-harness-capabilities');
  assert.match(capabilities.textContent, /Claude Codeobservable/);
  assert.match(capabilities.textContent, /Codex CLIobservablerequires a ready managed app-server/);
  assert.match(capabilities.textContent, /GitHub Copilot CLIunknown only/);
  await harness.act(() => harness.fireEvent(then, 'click'));
  assert.ok(mounted.container.querySelector('.trigger-placeholder-chips'));
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{event.source}}/);
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{agent.id}}/);
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{event.fact_result}}/);
  assert.doesNotMatch(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{pr.url}}/,
    'state actions only offer placeholders backed by state-event facts');
  const kind = mounted.container.querySelector('.trigger-action-editor-head select');
  choose(kind, 'message');
  await harness.act(() => harness.fireEvent(kind, 'change'));
  const target = mounted.container.querySelector('.trigger-action-fields select');
  assert.deepEqual([...target.options].map((option) => option.value), ['agent', 'group'],
    'a converted state message offers the selected fact agent, not a PR author');
  await harness.input(mounted.container.querySelector('.trigger-name-field input'), 'waiting question');
  await harness.input(mounted.container.querySelector('.trigger-template-field textarea'), 'Answer {{agent.id}}');
  await harness.act(() => harness.fireEvent(mounted.container.querySelector('#trigger-modal form'), 'submit'));
  assert.equal(convertedSaved.payload.source, 'agent.awaiting_input');
  assert.equal(convertedSaved.payload.for_seconds, 300);
  assert.equal(convertedSaved.payload.debounce_seconds, 600);
  assert.equal(convertedSaved.payload.actions[0].message.target, 'agent');
  await mounted.unmount();

  state.closeTriggerDialog();
  state.openTriggerEdit({
    id: 9, name: 'merged PR follow-up', enabled: true, row_version: 2, source: 'pr.merged',
    scope: 'global', draft_filter: 'include', actions: [{ type: 'message', message: {
      target: 'pr.author_agent', subject_template: '', body_template: 'Merged {{pr.url}}',
    } }],
  });
  let saved = null;
  const edited = await harness.mount(harness.html`<${TriggerDialogRoot} state=${state} actions=${{
    saveTrigger: async (request) => { saved = request; return {}; },
  }} />`);
  assert.match(edited.container.querySelector('.trigger-step-summary').textContent, /a PR is merged/);
  await harness.act(() => harness.fireEvent(edited.container.querySelector('#trigger-modal form'), 'submit'));
  assert.equal(saved.payload.source, 'pr.merged',
    'editing an additive source preserves it instead of resetting to pr.opened');
  await edited.unmount();
});

test('State-source trigger authoring persists dwell duration and targets the selected fact agent', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { TriggerDialogRoot }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-triggers.js'),
  ]);
  const snapshot = harness.signals.signal({ groups: [], harnesses: [
    { name: 'claude', display_name: 'Claude Code', can_observe_awaiting_input: true },
  ] });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.openTriggerEdit({
    id: 12, name: 'wake idle agent', enabled: true, row_version: 4,
    source: 'agent.idle', for_seconds: 120, cooldown_seconds: 60,
    scope: 'global', draft_filter: 'include', actions: [{ type: 'message', message: {
      target: 'agent', subject_template: 'Still idle', body_template: 'Wake {{agent.id}}',
    } }],
  });
  let saved = null;
  const mounted = await harness.mount(harness.html`<${TriggerDialogRoot} state=${state} actions=${{
    saveTrigger: async (request) => { saved = request; return {}; },
  }} />`);
  assert.match(mounted.container.querySelector('.trigger-step-summary').textContent, /stays idle for 2m/);
  assert.equal(mounted.container.querySelector('.trigger-fields input[type="number"][min="1"]').value, '120');
  const then = [...mounted.container.querySelectorAll('.trigger-step-head')]
    .find((button) => button.textContent.includes('THEN'));
  await harness.act(() => harness.fireEvent(then, 'click'));
  const target = mounted.container.querySelector('.trigger-action-fields select');
  assert.deepEqual([...target.options].map((option) => option.value), ['agent', 'group']);
  assert.match(target.options[0].textContent, /selected fact agent/);
  assert.match(mounted.container.querySelector('.trigger-placeholder-chips').textContent, /{{event.dwell_started_at}}/);
  await harness.act(() => harness.fireEvent(mounted.container.querySelector('#trigger-modal form'), 'submit'));
  assert.equal(saved.payload.source, 'agent.idle');
  assert.equal(saved.payload.for_seconds, 120);
  assert.equal(saved.payload.actions[0].message.target, 'agent');
  await mounted.unmount();
});

test('A rule on a usage limit names the limit, how full it was, and whom it is for', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { TriggerDialogRoot, whenSummary, actionSummary }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-triggers.js'),
  ]);
  const snapshot = harness.signals.signal({ groups: [{ name: 'crew', members: [] }], harnesses: [], agents: [{ agent_id: 'agt_lead', conv_id: 'c1', title: 'Lead', online: false }] });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  const edit = () => state.openTriggerEdit({
    id: 21, name: 'go on', enabled: true, row_version: 1, source: 'usage.reset', scope: 'global', draft_filter: 'include',
    usage_window: 'anthropic:five_hour', usage_min_percent: 90,
    actions: [{ type: 'message', message: { target: 'agent', agent: 'agt_lead', body_template: 'Go on' } }],
  });
  edit();
  let saved = null;
  const mounted = await harness.mount(harness.html`<${TriggerDialogRoot} state=${state} actions=${{
    loadUsageWindows: async () => ['github:monthly', 'anthropic:five_hour'], saveTrigger: async (request) => { saved = request; return {}; },
  }} />`);
  const root = mounted.container;
  const submit = () => harness.act(() => harness.fireEvent(root.querySelector('#trigger-modal form'), 'submit'));
  const step = (name) => harness.act(() => harness.fireEvent([...root.querySelectorAll('.trigger-step-head')].find((one) => one.textContent.includes(name)), 'click'));
  const pick = (select, value) => harness.act(() => { choose(select, value); harness.fireEvent(select, 'change'); });
  await harness.act(async () => { await Promise.resolve(); });
  assert.match(root.querySelector('.trigger-step-summary').textContent, /Claude 5 hour · at least 90% used/);
  assert.deepEqual([...controlForLabel(root, 'Limit').options].map((one) => one.value),
    ['', 'anthropic:five_hour', 'anthropic:seven_day', 'openai:five_hour', 'openai:seven_day', 'github:monthly']);
  assert.match(root.textContent, /resets several times a day/);
  assert.match(root.textContent, /message Lead/);
  assert.doesNotMatch(root.textContent, /Draft PRs|Sustained for/);
  await harness.input(root.querySelector('[name="trigger-usage-min"]'), '');
  assert.match(root.querySelector('.trigger-step-summary').textContent, /every reset/);
  await submit();
  assert.equal(saved.payload.usage_min_percent, 0);
  assert.equal(saved.payload.usage_window, 'anthropic:five_hour');
  assert.equal(saved.payload.actions[0].message.agent, 'agt_lead');

  // For a group, or a new agent, the rule must name the group.
  saved = null;
  await harness.act(edit);
  await step('THEN');
  assert.match(root.querySelector('.trigger-placeholder-chips').textContent, /{{usage.window}}/);
  await pick(root.querySelector('.trigger-action-fields select'), 'group');
  await submit();
  assert.equal(saved, null, 'not without one');
  assert.match(root.textContent, /a group is required for what it does/);
  await pick(root.querySelector('.trigger-action-fields select'), 'agent');

  // Another event takes the limit and the agent away.
  await step('WHEN');
  await pick(root.querySelector('.trigger-fields select'), 'pr.merged');
  await submit();
  assert.equal(saved.payload.usage_window, '');
  assert.equal(saved.payload.actions[0].message.target, 'pr.author_agent');
  assert.equal(saved.payload.actions[0].message.agent, undefined);
  await mounted.unmount();

  assert.equal(whenSummary({ source: 'usage.reset' }), 'usage.reset · any limit · every reset');
  assert.equal(actionSummary({ type: 'message', message: { target: 'agent', agent: 'agt_lead', agent_name: 'Lead' } }), 'message Lead');
});

test('State trigger inspector renders persisted unknown observations and firing facts honestly', async (t) => {
  const harness = await createPreactHarness(t);
  const { TriggerWorkspace } = await harness.importDashboardModule('js/jobs-triggers.js');
  const rule = {
    id: 14, name: 'question dwell', enabled: true, row_version: 2,
    operator_authored: true, scope: 'global', source: 'agent.awaiting_input',
    for_seconds: 300, cooldown_seconds: 60, draft_filter: 'include',
    actions: [{ type: 'message', message: { target: 'agent', body_template: 'Answer {{agent.id}}' } }],
    firings: [],
  };
  const detail = {
    ...rule,
    dwell_states: [{
      rule_id: 14, agent_id: 'agt_unknown_state', result: 'unknown', harness: 'copilot',
      detail: 'harness does not expose awaiting-input observation; awaiting_permission is explicitly excluded',
      fact_observed_at: '2026-08-15T10:00:00Z', true_since: '0001-01-01T00:00:00Z',
      fired_at: '0001-01-01T00:00:00Z', updated_at: '2026-08-15T10:00:00Z',
    }],
    firings: [{
      id: 31, outcome: 'ok', source: 'agent.awaiting_input', agent_id: 'agt_answering',
      agent_harness: 'claude', fact_result: 'true', fact_observed_at: '2026-08-15T10:05:00Z',
      dwell_started_at: '2026-08-15T10:00:00Z', started_at: '2026-08-15T10:05:00Z',
      actions: [{ id: 32, action_type: 'message', outcome: 'queued' }],
    }],
  };
  const state = {
    triggerRevision: harness.signals.signal(0), openTriggerCreate: () => {}, openTriggerEdit: () => {},
  };
  const actions = {
    loadTriggers: async () => [rule], loadTriggerDetail: async () => detail,
    toggleTrigger: async () => true, deleteTrigger: async () => true,
  };
  const mounted = await harness.mount(harness.html`<${TriggerWorkspace} state=${state} actions=${actions} />`);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const row = mounted.container.querySelector('tr[data-key="trigger-14"]');
  assert.match(row.textContent, /for 5m/);
  await harness.act(() => harness.fireEvent(row, 'click'));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  const inspector = mounted.container.querySelector('.trigger-inspector');
  assert.match(inspector.textContent, /Current agent observations/);
  assert.match(inspector.textContent, /unknown/);
  assert.match(inspector.textContent, /awaiting_permission is explicitly excluded/);
  assert.doesNotMatch(inspector.textContent, /0001|true since/,
    'zero true_since is absence, not fabricated year-1 evidence');
  assert.ok(inspector.querySelector('.trigger-fact-result.unknown'));
  assert.equal(inspector.querySelectorAll('.trigger-dwell-state .trigger-fail').length, 0,
    'an unavailable fact is rendered unknown, never false');
  assert.match(inspector.querySelector('.trigger-firing-context').textContent, /agt_answer/);
  assert.match(inspector.querySelector('.trigger-firing-context').textContent, /claude/);
  assert.ok(inspector.querySelector('.trigger-firing-context .trigger-fact-result.true'));
  await mounted.unmount();
});

test('creating a trigger invalidates and reloads the visible list', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }, { TriggerDialogRoot }, { createJobsActions }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
    harness.importDashboardModule('js/jobs-triggers.js'),
    harness.importDashboardModule('js/jobs-actions.js'),
  ]);
  const snapshot = harness.signals.signal({ ...page(), groups: [{ id: 2, name: 'alpha' }] });
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.setKind('trigger');
  state.beginRequest(1);
  state.commitRequest(1);
  let rules = [];
  const requests = [];
  const actions = createJobsActions({
    state,
    requestMutation: async (path, options) => {
      requests.push(`${options.method} ${path}`);
      if (path === '/api/triggers' && options.method === 'GET') return { triggers: rules };
      if (path.endsWith('/firings?limit=1')) return { firings: [] };
      if (path === '/api/triggers' && options.method === 'POST') {
        rules = [{ id: 7, row_version: 1, operator_authored: true, ...options.body }];
        return rules[0];
      }
      throw new Error(`unexpected request ${options.method} ${path}`);
    },
    refresh: async () => {}, confirm: async () => true, notify: () => {}, download: () => {},
  });
  const mounted = await harness.mount(harness.html`<${harness.preact.Fragment}>
    <${JobsApp} state=${state} actions=${actions} />
    <${TriggerDialogRoot} state=${state} actions=${actions} />
  </${harness.preact.Fragment}>`);
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.match(mounted.container.textContent, /No triggers yet/);
  await harness.act(() => harness.fireEvent(getByRole(mounted.container, 'button', { name: '+ new trigger' }), 'click'));
  const name = mounted.container.querySelector('.trigger-name-field input');
  await harness.input(name, 'new name');
  const then = [...mounted.container.querySelectorAll('.trigger-step-head')]
    .find((button) => button.textContent.includes('THEN'));
  await harness.act(() => harness.fireEvent(then, 'click'));
  const actionFields = mounted.container.querySelector('.trigger-action-fields');
  await harness.input(actionFields.querySelector('input'), 'sol-med');
  await harness.input(actionFields.querySelector('textarea'), 'Review {{pr.url}}');
  await harness.act(() => harness.fireEvent(mounted.container.querySelector('#trigger-modal form'), 'submit'));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  await harness.act(() => new Promise((resolve) => setTimeout(resolve, 0)));
  assert.equal(state.triggerDialog.value, null);
  const updatedRow = mounted.container.querySelector('tr[data-key="trigger-7"]');
  assert.ok(updatedRow, `updated trigger row missing (${requests.join(', ')}): ${mounted.container.textContent}`);
  assert.match(updatedRow.textContent, /new name/,
    'successful POST refreshes the still-mounted trigger list');
  await mounted.unmount();
});

test('a fused view lists the other nodes\' automations under their node pills and runs them there', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }, { createFleetState }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
    harness.importDashboardModule('js/fleet-state.js'),
  ]);
  const snapshot = harness.signals.signal(null);
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  snapshot.value = page();
  state.beginRequest(1);
  state.commitRequest(1);
  const fleet = createFleetState({ search: '?nodes=all' });
  const peer = (id, label) => ({ instance_id: id, label, trusted: true, online: true, level: 'restricted' });
  fleet.setStatus({ enabled: true, instance_id: 'inst_self', name: 'desk', hub: { state: 'connected' }, peers: [peer('inst_forge', 'forge'), peer('inst_mac0', 'mac')] });
  const calls = [];
  const fetchFor = (id) => async (path, init = {}) => {
    calls.push([id, init.method || 'GET', path]);
    if (id === 'inst_mac0') return { ok: false, status: 403, json: async () => ({}), text: async () => '' };
    if (path.startsWith('/api/jobs?')) {
      return { ok: true, json: async () => ({ rows: [
        { kind: 'cron', cron: { id: 7, name: 'ci-sweep', enabled: true, action_kind: 'message', target_agent: 'agt_ci', target_label: 'runner' } },
        { kind: 'export', export: { id: 3 } },
      ] }) };
    }
    return { ok: true, status: 200, text: async () => '{}' };
  };
  const actions = { refresh: async () => {} };
  const questions = [];
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} fleet=${fleet}
    activeTab=${harness.signals.signal('jobs')} confirm=${async question => { questions.push(question); return true; }} notify=${() => {}} fetchFor=${fetchFor} />`);
  await harness.act(() => new Promise((r) => setTimeout(r, 0)));
  const c = mounted.container;
  const heads = [...c.querySelectorAll('.fused-jobs-head')].map((h) => h.textContent.replace(/\s+/g, ' ').trim());
  assert.deepEqual(heads, ['forge 1 automation', 'mac not shared 🔒'], "a peer's exports stay on that node; a peer without unrestricted trust is locked");
  assert.match([...c.querySelectorAll('.fused-jobs-head .lock-why')].at(-1).dataset.why, /needs unrestricted trust from mac/);
  assert.ok(calls.some(([id, , path]) => id === 'inst_forge' && path === `/api/jobs?${state.params.value}`), 'the same filter and page as this node');
  const forgeRow = c.querySelector('.fused-jobs-node tr:not(.fused-jobs-head)');
  assert.match(getByRole(forgeRow, 'button', { name: 'runner' }).title, /Show in Groups/);
  const disable = getByRole(forgeRow, 'button', { name: 'Disable cron job ci-sweep' });
  calls.length = 0;
  await harness.act(() => disable.click());
  await harness.act(() => new Promise((r) => setTimeout(r, 0)));
  assert.equal(questions[0].meta, 'ci-sweep · forge');
  assert.deepEqual(calls.slice(0, 2).map(([id, method, path]) => `${id} ${method} ${path.split('?')[0]}`),
    ['inst_forge POST /api/cron/7/disable', 'inst_forge GET /api/jobs'], "it runs on forge's routes, then re-reads forge's list");
  await mounted.unmount(); fleet.dispose();
});

test('Triggers stays out of the subnav only on a peer that does not offer it', async (t) => {
  const harness = await createPreactHarness(t);
  const { automationsSubnavEntries } = await harness.importDashboardModule('js/automations-subnav.js');
  assert.equal(automationsSubnavEntries(null).includes('trigger'), true, 'this node before its snapshot');
  assert.equal(automationsSubnavEntries(null).includes('processes'), true);
  assert.equal(automationsSubnavEntries({ peer_view: { level: 'restricted' } }).includes('trigger'), false);
  assert.equal(automationsSubnavEntries({}).includes('trigger'), true);
});

test("A remembered Triggers view on a peer's page reads no rules until the peer's snapshot says it shares them", async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createJobsState }, { JobsApp }] = await Promise.all([
    harness.importDashboardModule('js/jobs-state.js'),
    harness.importDashboardModule('js/jobs-island.js'),
  ]);
  globalThis.__tclaudeRemoteNode = { id: 'inst_forge' };
  t.after(() => { delete globalThis.__tclaudeRemoteNode; });
  // The view was last left on Triggers (on this node's own page); the
  // island mounts on the peer's page before the peer's snapshot arrives.
  const snapshot = harness.signals.signal(null);
  const state = createJobsState({ snapshot, prefs: prefs() });
  state.initialize();
  state.setKind('trigger');
  let triggerLoads = 0;
  const actions = {
    refresh: () => {}, loadTriggers: async () => { triggerLoads += 1; return []; },
    openCronCreate: () => {}, openCronEdit: () => {}, openCronDuplicate: () => {}, runCron: () => {},
    toggleCron: () => {}, deleteCron: () => {}, downloadExport: () => {}, dismissExport: () => {},
  };
  const mounted = await harness.mount(harness.html`<${JobsApp} state=${state} actions=${actions} />`);
  const flush = async () => harness.act(async () => { for (let i = 0; i < 6; i += 1) await Promise.resolve(); });
  await flush();
  assert.equal(triggerLoads, 0, 'not before the snapshot');
  assert.match(mounted.container.textContent, /Loading triggers/);

  // A restricted peer keeps them local; its snapshot always says
  // triggers_enabled false (an older one may still say true).
  for (const enabled of [false, true]) {
    await harness.act(() => { snapshot.value = { ...page(), triggers_enabled: enabled, peer_view: { level: 'restricted', included: ['groups'], omitted: [] } }; });
    await flush();
    assert.equal(triggerLoads, 0, `a restricted peer is not asked (triggers_enabled ${enabled})`);
    assert.equal(mounted.container.querySelector('.triggers-workspace'), null);
    assert.equal(state.kind.value, 'trigger', "a restricted peer's page does not forget the choice made on this node's");
  }

  await harness.act(() => { snapshot.value = { ...page(), triggers_enabled: true, peer_view: { level: 'unrestricted', included: [], omitted: [] } }; });
  await flush();
  assert.equal(triggerLoads, 1, 'unrestricted trust reads them');
  assert.ok(mounted.container.querySelector('.triggers-workspace'));
  await mounted.unmount();
});

test('Trigger and wheel views hide initial counts and ignore earlier reads completing last', async (t) => {
  const harness = await createPreactHarness(t);
  for (const [file, component, name] of [
    ['jobs-triggers', 'TriggerWorkspace', 'trigger'],
    ['wheels-ui', 'WheelsWorkspace', 'wheel'],
  ]) {
    const Workspace = (await harness.importDashboardModule('js/' + file + '.js'))[component];
    const revision = harness.signals.signal(0);
    const state = { view: harness.signals.signal({ dashboard: {} }), [name + 'Revision']: revision };
    const pending = [];
    const fetch = () => new Promise(resolve => pending.push(resolve));
    const actions = { loadTriggers: fetch, loadWheels: fetch };
    const mounted = await harness.mount(harness.html`<${Workspace} actions=${actions} state=${state} />`);
    const root = mounted.container;
    assert.equal(root.querySelector('.filter-count').textContent, '');
    assert.match(root.textContent, new RegExp('Loading ' + name + 's'));
    await harness.act(() => { revision.value++; });
    await harness.act(() => pending[1]([]));
    await harness.act(() => pending[0]([{ id: 8, name: 'stale' }]));
    assert.equal(root.querySelector('.filter-count').textContent, '0 ' + name + 's');
    assert.doesNotMatch(root.textContent, /stale/);
    await harness.act(() => { revision.value++; });
    assert.doesNotMatch(root.textContent, /Loading/);
    await mounted.unmount();
  }
});
