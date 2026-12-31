import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

function fakePrefs(initial = {}) {
  const values = new Map(Object.entries(initial));
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
    values,
  };
}

test('Jobs state explicitly owns query, paging, sort, requests, and derived rows', async (t) => {
  const harness = await createPreactHarness(t);
  const { createJobsState } = await harness.importDashboardModule('js/jobs-state.js');
  const snapshot = harness.signals.signal(null);
  const prefs = fakePrefs({
    'tclaude.dash.filter.jobs': 'agent one',
    'tclaude.dash.jobs.kind': 'cron',
    'tclaude.dash.list.jobs.pagesize': '25',
    'tclaude.dash.sort': JSON.stringify({ jobs: { col: 'name', dir: 'desc' }, sudo: { col: 'slug', dir: 'asc' } }),
  });
  const state = createJobsState({ snapshot, prefs });

  assert.equal(state.initialize(), true);
  assert.equal(state.initialize(), false);
  assert.equal(state.query.value, 'agent one');
  assert.equal(state.kind.value, 'cron');
  assert.deepEqual(state.location.value, { tab: 'jobs', subtab: 'cron-jobs' });
  assert.equal(state.limit.value, 25);
  assert.equal(state.params.value, 'offset=0&limit=25&kind=cron&q=agent+one&sort=name&dir=desc');

  assert.equal(state.setKind('standing-order'), true);
  assert.equal(state.kind.value, 'standing-order');
  assert.equal(state.offset.value, 0);
  assert.equal(prefs.values.get('tclaude.dash.jobs.kind'), 'standing-order');
  assert.match(state.params.value, /kind=standing-order/);
  assert.equal(state.setKind('standing-order'), false);
  assert.equal(state.applyLocation({ tab: 'jobs', subtab: 'exports' }), true);
  assert.equal(state.kind.value, 'export');
  assert.deepEqual(state.location.value, { tab: 'jobs', subtab: 'exports' });
  assert.equal(state.applyLocation({ tab: 'jobs', subtab: 'standing-orders' }), true);
  assert.equal(state.kind.value, 'standing-order');
  assert.equal(state.applyLocation({ tab: 'jobs' }), true);
  assert.equal(state.kind.value, 'all');
  assert.deepEqual(state.location.value, { tab: 'jobs' });

  state.setQuery('cron & owner');
  assert.equal(state.offset.value, 0);
  assert.match(state.params.value, /q=cron%20%26%20owner|q=cron\+%26\+owner/);
  assert.equal(prefs.values.get('tclaude.dash.filter.jobs'), 'cron & owner');

  assert.equal(state.page('next', 80), true);
  assert.equal(state.offset.value, 25);
  assert.equal(state.page('last', 80), true);
  assert.equal(state.offset.value, 75);
  state.setPageSize(100);
  assert.equal(state.limit.value, 100);
  assert.equal(state.offset.value, 0);

  state.cycleSort('kind');
  assert.deepEqual(state.sort.value, { col: 'kind', dir: 'asc' });
  const persistedSort = JSON.parse(prefs.values.get('tclaude.dash.sort'));
  assert.deepEqual(persistedSort.sudo, { col: 'slug', dir: 'asc' }, 'other table preferences survive');

  state.beginRequest(1);
  state.beginRequest(2);
  assert.equal(state.commitRequest(1), false, 'stale request cannot settle newer state');
  snapshot.value = {
    export_jobs_active: 2,
    jobs: [
      { kind: 'export', export: { id: 2, title: 'Zed' } },
      { kind: 'cron', cron: { id: 1, name: 'Alpha' } },
    ],
    paging: { jobs: { offset: 0, limit: 100, total: 2, total_unfiltered: 3 } },
  };
  assert.equal(state.commitRequest(2), true);
  assert.equal(state.view.value.activeExports, 2);
  assert.deepEqual(state.view.value.rows.map((row) => row.kind), ['export', 'cron'], 'preserve the server page order');
  state.page('next', 250);
  state.setFilters({ group: 'one & two', state: 'enabled', result: 'failed' });
  assert.equal(state.offset.value, 0);
  assert.match(state.params.value, /group=one\+%26\+two&state=enabled&result=failed/);
  state.setFilters({});

  assert.equal(state.view.value.rows.length, 0);
  state.beginRequest(3);
  state.commitRequest(3);
  state.upsertCron({ id: 1, name: 'Updated' });
  assert.equal(state.view.value.rows.find((row) => row.kind === 'cron').cron.name, 'Updated');
  assert.equal(state.upsertCron({ id: 99, name: 'Outside this page' }), false);
  assert.equal(state.view.value.rows.length, 2, 'canonical refetch, not local insertion, owns new rows');
  state.beginRequest(4);
  state.failRequest(4, new Error('jobs endpoint unavailable'));
  assert.equal(state.request.value.phase, 'error');
  assert.equal(state.request.value.hasLoaded, true);
  assert.equal(state.view.value.rows.length, 2, 'failed refresh retains the last successful page');

  assert.equal(state.openCronCreate({ targetMode: 'solo', target: 'agt_one' }), true);
  const launchID = state.dialog.value.launchID;
  assert.equal(state.openCronEdit({ id: 4 }), false, 'an active draft keeps ownership');
  snapshot.value = { ...snapshot.value, export_jobs_active: 3 };
  assert.equal(state.dialog.value.launchID, launchID, 'snapshot polling cannot replace the draft descriptor');
  state.closeCronDialog();
  assert.equal(state.openCronEdit({
    id: 4, name: 'daily', target_kind: 'conv', target_agent: 'agt_one',
    cron_expr: '@daily', enabled: true,
  }), true);
  assert.equal(state.dialog.value.kind, 'edit');
  assert.equal(state.dialog.value.prefill.cronExpr, '@daily');
  state.closeCronDialog();
  assert.equal(state.openCronDuplicate({
    id: 4, name: 'daily', target_kind: 'conv', target_agent: 'agt_one',
    interval_seconds: 300, enabled: true,
  }), true);
  assert.equal(state.dialog.value.kind, 'duplicate');
  assert.equal(state.dialog.value.prefill.name, 'daily-copy');
  state.closeCronDialog();

  let cancelReturns = 0;
  const returnOnCancel = () => { cancelReturns += 1; };
  assert.equal(state.openStandingOrderCreate(
    { target: 'agt_one' }, { onCancel: returnOnCancel },
  ), true);
  assert.equal(state.orderDialog.value.kind, 'create');
  assert.equal(state.openCronCreate({}), false, 'only one automation editor owns the overlay');
  state.closeStandingOrderDialog();
  assert.equal(cancelReturns, 0, 'normal close after save does not return to the caller');
  assert.equal(state.openStandingOrderCreate(
    { target: 'agt_one' }, { onCancel: returnOnCancel },
  ), true);
  state.closeStandingOrderDialog({ cancelled: true });
  assert.equal(cancelReturns, 1, 'explicit cancellation returns to the launching surface');
  assert.equal(state.openStandingOrderEdit({
    id: 9, name: 'pr-early', revision: 2, row_version: 4, enabled: true,
    updated_at: '2026-07-29T12:00:00Z',
    target: { kind: 'conv', agent: 'agt_one' },
    summary: 'Push early.', trigger: { sources: ['compact'] },
    timing: 'same-continuation', cadence: 'always',
  }), true);
  assert.equal(state.orderDialog.value.kind, 'edit');
  assert.equal(state.orderDialog.value.prefill.revision, 2);
  assert.equal(state.orderDialog.value.prefill.rowVersion, 4);
  assert.equal(state.orderDialog.value.prefill.target, 'agt_one');
});

test('Jobs parameter changes immediately invalidate requests but retain requested paging', async (t) => {
  const harness = await createPreactHarness(t);
  const { createJobsState } = await harness.importDashboardModule('js/jobs-state.js');
  const snapshot = harness.signals.signal({
    jobs: [],
    paging: { jobs: { offset: 0, limit: 25, total: 80, total_unfiltered: 80 } },
  });
  const state = createJobsState({ snapshot, prefs: fakePrefs() });
  state.initialize();
  state.setPageSize(25);

  state.beginRequest(10);
  assert.equal(state.acceptsRequest(10), true);
  state.setQuery('new query');
  assert.equal(state.acceptsRequest(10), false, 'old-query response is invalid immediately');
  assert.equal(state.commitRequest(10), false);

  state.beginRequest(11);
  assert.equal(state.page('next', 80), true);
  assert.equal(state.offset.value, 25);
  assert.equal(state.acceptsRequest(11), false, 'old-page response is invalid immediately');
  state.beginRequest(12);
  assert.equal(state.failRequest(12, new Error('network down')), true);
  assert.equal(state.request.value.phase, 'error');
  assert.equal(state.offset.value, 25, 'failed request does not restore the previous offset');
});

test('only the response for the current Automations selection can restore its rows', async (t) => {
  const harness = await createPreactHarness(t);
  const { createJobsState } = await harness.importDashboardModule('js/jobs-state.js');
  const snapshot = harness.signals.signal({
    jobs: [{ kind: 'cron', cron: { id: 1 } }],
    paging: { jobs: { total: 45, total_unfiltered: 60, counts: { shop: 3 } } },
  });
  const state = createJobsState({ snapshot, prefs: fakePrefs() });
  state.initialize();
  state.beginRequest(1);
  state.commitRequest(1);
  state.beginRequest(2);
  assert.equal(state.view.value.rows.length, 1, 'poll retains the visible window');
  state.setKind('cron');
  assert.equal(state.view.value.rows.length, 0);
  assert.equal(state.view.value.paging.total, 0);
  state.beginRequest(3);
  state.setKind('all');
  assert.equal(state.commitRequest(2), false, 'returning to All cannot revive a previous poll');
  state.beginRequest(4);
  state.commitRequest(4);
  assert.equal(state.failRequest(3, 'late cron error'), false);
  assert.equal(state.view.value.rows.length, 1);
  state.setQuery('  ');
  assert.equal(state.view.value.rows.length, 1, 'same effective search');
  state.setFilters({ group: 'shop' });
  assert.equal(state.view.value.paging.counts, undefined);
  state.beginRequest(5);
  state.commitRequest(5);
  state.setPageSize(100);
  assert.equal(state.view.value.rows.length, 0);
});
