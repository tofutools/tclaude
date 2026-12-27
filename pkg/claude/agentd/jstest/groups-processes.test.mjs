import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createPreactHarness, getByRole } from './preact-harness.mjs';
import { comboLabels, comboPick } from './combobox-helpers.mjs';
import { mountNameHost, submitName, waitForNameDialog } from './resource-name-helpers.mjs';
import { holdClock, pass } from './held-clock.mjs';

const FIXTURE = JSON.parse(readFileSync(new URL('./process-context-fixture.json', import.meta.url), 'utf8'));

const GROUPS = [
  { name: 'frontend-squad', members: [
    { conv_id: 'c1', agent_id: 'agt_fe_lead', title: 'fe-lead', online: true, state: { status: 'working' } },
    { conv_id: 'c2', agent_id: 'agt_fe_forms', title: 'fe-dev-forms' },
    { conv_id: 'c3', agent_id: 'agt_fe_charts', title: 'fe-dev-charts' },
  ] },
  { name: 'infra-crew', members: [{ conv_id: 'c4', agent_id: 'agt_infra_lead', title: 'infra-lead' }] },
  { name: 'Ungrouped', virtual: true, members: [] },
];

function fakeSource(harness, { status = 'ready', context = FIXTURE, error = '' } = {}) {
  const source = {
    context: harness.signals.signal(context), status: harness.signals.signal(status), error: harness.signals.signal(error),
    refreshes: 0,
  };
  source.refresh = () => { source.refreshes++; return Promise.resolve(); };
  return source;
}

// startFrom opens a group's start form the way the operator does: ＋, Run
// a process…, then the form's own switch for one agent.
async function startFrom(harness, el, scope = 'group') {
  await harness.act(() => harness.fireEvent(el.querySelector('[data-resource-add]'), 'click'));
  await harness.act(() => harness.fireEvent(el.querySelector('[data-resource-run-process]'), 'click'));
  if (scope === 'agent') await harness.act(() => harness.fireEvent(el.querySelector('[data-start-scope-pick="agent"]'), 'click'));
}

// waitForCondition polls, instead of a fixed number of ticks, for state that
// several chained async loads produce.
async function waitForCondition(harness, condition, message) {
  for (let attempt = 0; attempt < 300; attempt += 1) {
    if (condition()) return;
    await harness.act(() => new Promise((resolve) => setTimeout(resolve, 10)));
  }
  assert.ok(condition(), message);
}

async function settle(harness) {
  for (let i = 0; i < 3; i++) await harness.act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
}

// mountFocus renders the Processes perspective as the Groups tab does: the
// shared groups tree (groups-list.js) inside the focus frame.
async function mountFocus(t, props = {}) {
  const harness = await createPreactHarness(t);
  const [mod, list, interactions] = await Promise.all([
    harness.importDashboardModule('js/groups-processes.js'),
    harness.importDashboardModule('js/groups-list.js'),
    harness.importDashboardModule('js/groups-interactions.js'),
  ]);
  const source = props.source || fakeSource(harness, props.sourceOptions);
  const groups = props.groups || GROUPS;
  const allGroups = props.allGroups || groups;
  const snapshot = { groups: allGroups.filter((group) => !group.virtual) };
  const mounted = await harness.mount(harness.html`<${interactions.GroupsInteractionProvider}>
    <${mod.GroupsProcessesFocus} groups=${groups} allGroups=${allGroups} source=${source}
      filter=${props.filter || 'running'} api=${props.api} wizard=${props.wizard || false}
      focusedRun=${props.focusedRun || null} onFocusRun=${props.onFocusRun || (() => {})} fused=${props.fused || false}>
      <${list.GroupsNativeList} groups=${groups} snapshot=${snapshot} actions=${{}} />
    <//>
  <//>`);
  const group = (name) => mounted.container.querySelector(`[data-process-group="${name}"]`);
  const details = (name) => mounted.container.querySelector(`.group-box[data-group-key="${name}"]`);
  return { harness, mod, source, mounted, root: mounted.container, group, details };
}

test('Running shows each group\'s live runs as graph cards, needs-you first, and an empty group says so', async (t) => {
  const { root, group, source } = await mountFocus(t);
  assert.ok(source.refreshes >= 1, 'mounting the lens loads the context');
  const fe = group('frontend-squad');
  assert.deepEqual([...fe.querySelectorAll('[data-process-run-card]')].map((c) => c.dataset.processRunCard), ['run_migrate', 'run_release', 'run_reindex']);
  assert.equal(fe.querySelectorAll('.gp-needs-you').length, 2);
  const release = fe.querySelector('[data-process-run-card="run_release"]');
  assert.equal(release.querySelector('.gp-card-name').textContent, 'release-2.4');
  assert.match(release.querySelector('.pk-chip.pk-state-waiting').textContent, /^blocked on human · /);
  assert.equal(release.querySelector('.pk-scope').textContent, '⌂ group scope · frontend-squad');
  assert.match(release.querySelector('.gp-card-meta').textContent, /template release-train v7 · owner fe-lead/);
  assert.ok(release.querySelector('.pk-mini-graph [data-process-node="qa"].pk-kind-subprocess'), 'composite nodes render stacked');
  const avatar = release.querySelector('[data-process-node="checkout"] .pk-avatar');
  assert.equal(avatar.textContent, 'F');
  assert.equal(avatar.getAttribute('title'), 'fe-dev-forms');
  const reindex = fe.querySelector('[data-process-run-card="run_reindex"]');
  assert.equal(reindex.querySelector('.pk-scope').textContent, '◉ agent scope · fe-dev-charts');
  const migrate = fe.querySelector('[data-process-run-card="run_migrate"]');
  assert.ok(migrate.querySelector('[data-process-node="apply"].pk-state-waiting'), 'a blocked node reads as blocked on human');

  assert.equal(fe.querySelector('.gp-strip-text').textContent, '2 in processes · 1 working · 0 idle');
  assert.equal(fe.querySelector('.gp-member.busy').getAttribute('title'), '2 performing a process step — fe-dev-forms, fe-dev-charts');
  assert.equal(fe.querySelector('.gp-member.busy .gp-member-count').textContent, '2');
  assert.equal(fe.querySelector('.gp-member.is-working .gp-member-count'), null, 'a lone member gets no count');
  // A group with no processes at all points at its ＋ menu, the one way to
  // make one: no New process button of its own beside it.
  assert.equal(group('infra-crew').querySelector('[data-process-empty="infra-crew"]').textContent, 'No processes yet. The ＋ menu makes one.');
  assert.equal(group('infra-crew').querySelector('[data-process-empty] button'), null, 'no second New process');
  assert.ok(group('infra-crew').querySelector('[data-resource-add="infra-crew"]'), 'the ＋ menu is there');
  assert.equal(group('Ungrouped').querySelector('.gp-empty').textContent, 'No ungrouped agent runs a process.');
  assert.equal(root.querySelector('.gp-toolbar'), null, 'no filter row of its own: the checklist lives on the toolbar icon');
});

test('the ticked run kinds pick the matching runs', async (t) => {
  for (const [filter, cards, planned] of [
    ['done', ['run_hotfix'], []],
    ['planned', [], ['cron_nightly']],
    ['running,planned', ['run_migrate', 'run_release', 'run_reindex'], ['cron_nightly']],
    ['planned,done', ['run_hotfix'], ['cron_nightly']],
    ['running,planned,done', ['run_migrate', 'run_release', 'run_reindex', 'run_hotfix'], ['cron_nightly']],
    ['all', ['run_migrate', 'run_release', 'run_reindex', 'run_hotfix'], ['cron_nightly']],
  ]) {
    await t.test(filter, async (t2) => {
      const { group } = await mountFocus(t2, { filter });
      const fe = group('frontend-squad');
      assert.deepEqual([...fe.querySelectorAll('[data-process-run-card]')].map((c) => c.dataset.processRunCard), cards);
      assert.deepEqual([...fe.querySelectorAll('[data-process-planned]')].map((c) => c.dataset.processPlanned), planned);
    });
  }
  // A group with runs, none of the ticked kinds, says so; a group with no
  // runs at all points at its ＋ menu instead.
  const onlyRunning = { ...FIXTURE, groups: FIXTURE.groups.map((entry) => (entry.group === 'frontend-squad' ? { ...entry, done: [], planned: [] } : entry)) };
  const { group } = await mountFocus(t, { filter: 'planned,done', sourceOptions: { context: onlyRunning } });
  assert.equal(group('frontend-squad').querySelector('.gp-empty:not([data-process-empty])').textContent, 'No planned or done processes.');
  assert.ok(group('infra-crew').querySelector('[data-process-empty="infra-crew"]'));
});

test('an agentd without the read model shows the placeholder', async (t) => {
  const missing = await mountFocus(t, { sourceOptions: { status: 'unavailable', context: null } });
  assert.ok(missing.root.querySelector('[data-groups-processes-placeholder]'));
  assert.equal(missing.root.querySelector('[data-process-group]'), null);
});

test('a failed first load shows the error', async (t) => {
  const failed = await mountFocus(t, { sourceOptions: { status: 'error', context: null, error: '403 forbidden' } });
  assert.match(failed.root.querySelector('[role="alert"]').textContent, /403 forbidden/);
});

test('+ start process starts a run scoped to the group and refreshes', async (t) => {
  const started = [];
  let fail = false;
  const api = {
    listTemplates: async () => [{ id: 'tpl_a', name: 'Alpha' }, { id: 'tpl_b', name: 'Beta' }],
    startGroupRun: async (request) => { if (fail) throw new Error('template needs params'); started.push(request); return { runId: 'run_new' }; },
  };
  const { harness, group, source } = await mountFocus(t, { api });
  const fe = group('frontend-squad');
  await startFrom(harness, fe);
  await settle(harness);
  const form = fe.querySelector('form.gp-start-form');
  assert.equal(form.getAttribute('aria-label'), 'Start a process in frontend-squad');
  assert.equal(form.querySelector('[data-start-scope-pick="group"]').getAttribute('aria-pressed'), 'true', 'for the group, first');
  assert.match(form.textContent, /⌂ frontend-squad/);
  const select = form.querySelector('.gp-start-template');
  assert.deepEqual(await comboLabels(harness, select), ['Alpha', 'Beta']);
  await comboPick(harness, select, 'tpl_b');

  fail = true;
  await harness.act(() => harness.fireEvent(form, 'submit'));
  await settle(harness);
  assert.match(form.querySelector('[role="alert"]').textContent, /template needs params/);
  assert.deepEqual(started, []);

  fail = false;
  const before = source.refreshes;
  await harness.act(() => harness.fireEvent(form, 'submit'));
  await settle(harness);
  assert.deepEqual(started, [{ templateId: 'tpl_b', group: 'frontend-squad', params: {}, authorizeProgramProfiles: [] }]);
  assert.equal(source.refreshes, before + 1);
  assert.equal(fe.querySelector('form'), null, 'the form closes after a start');
});

test('the context source maps 404 to unavailable and keeps the last good context on errors', async (t) => {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/process-context.js');
  const replies = [
    { status: 404, ok: false, json: async () => ({}) },
    { status: 200, ok: true, json: async () => FIXTURE },
    { status: 500, ok: false, statusText: 'Internal', json: async () => ({ error: 'boom' }) },
  ];
  const calls = [];
  const source = mod.createProcessContextSource({ fetchImpl: async (path) => { calls.push(path); return replies.shift(); } });
  await source.refresh();
  assert.equal(source.status.value, 'unavailable');
  await source.refresh();
  assert.equal(source.status.value, 'ready');
  assert.equal(source.context.value.runs.run_release.name, 'release-2.4');
  await source.refresh();
  assert.equal(source.status.value, 'ready', 'a later failure keeps the last good runs on screen');
  assert.equal(source.error.value, 'boom');
  assert.deepEqual(calls, ['/v1/process/context', '/v1/process/context', '/v1/process/context']);

  const now = Date.parse('2026-10-14T12:04:00Z');
  assert.equal(mod.formatRunDuration('2026-10-14T10:00:00Z', now), '2h 04m');
  assert.equal(mod.formatRunDuration('2026-10-14T11:23:00Z', now), '41m');
  assert.equal(mod.formatRunDuration('2026-10-14T12:03:50Z', now), '<1m');
  assert.equal(mod.formatRunDuration('2026-10-12T10:00:00Z', now), '2d 2h');
  assert.equal(mod.formatRunDuration('', now), '');
});

test('a Groups search narrows the groups shown, not the busy strip or performer names', async (t) => {
  const filtered = [{ name: 'frontend-squad', members: [GROUPS[0].members[0]] }];
  const { group } = await mountFocus(t, { groups: filtered, allGroups: GROUPS });
  const fe = group('frontend-squad');
  assert.equal(fe.querySelector('.gp-strip-text').textContent, '2 in processes · 1 working · 0 idle');
  assert.equal(fe.querySelector('[data-process-node="checkout"] .pk-avatar').getAttribute('title'), 'fe-dev-forms');
});

test('starting a run posts the group with idempotency headers', async (t) => {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/process-context.js');
  const calls = [];
  const api = mod.createProcessRunApi({ fetchImpl: async (path, init) => { calls.push({ path, init }); return { ok: true, status: 201, json: async () => ({ runId: 'run_new' }) }; } });
  assert.deepEqual(await api.startGroupRun({ templateId: 'tpl_a', group: 'frontend-squad', attemptKey: '11111111-2222-4333-8444-555555555555' }), { runId: 'run_new' });
  const [{ path, init }] = calls;
  assert.equal(path, '/v1/process/runs');
  assert.equal(init.method, 'POST');
  assert.deepEqual(JSON.parse(init.body), { templateId: 'tpl_a', group: 'frontend-squad', authorizeProgramProfiles: [] });
  assert.equal(init.headers['Idempotency-Key'], '11111111-2222-4333-8444-555555555555');
  assert.match(init.headers['X-Tclaude-Request-Digest'], /^[0-9a-f]{64}$/);
});

test('the run api saves, publishes and pins templates with group metadata outside the template', async (t) => {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/process-context.js');
  const calls = [];
  const api = mod.createProcessRunApi({ fetchImpl: async (path, init = {}) => { calls.push({ path, init }); return { ok: true, status: 200, json: async () => ({ id: 'tpl_new' }) }; } });
  const view = { template: { id: 'draft', name: 'triage', nodes: {} }, edges: [], layout: { nodes: {} } };
  await api.createTemplate(view, { listed: false, pinGroup: 'web shop' });
  await api.createTemplate(view);
  await api.saveTemplate('tpl_a', view, { sourceHash: 'h1' });
  await api.publishTemplate('tpl_a');
  await api.pinProcess('web shop', 'tpl_a');
  await api.unpinProcess('web shop', 'tpl_a');
  await api.getTemplate('tpl_a');
  const bodies = calls.map(({ init }) => (init.body ? JSON.parse(init.body) : null));
  assert.deepEqual(calls.map(({ path, init }) => `${init.method || 'GET'} ${path}`), [
    'POST /v1/process/templates', 'POST /v1/process/templates', 'POST /v1/process/templates/tpl_a',
    'POST /v1/process/templates/tpl_a/listing', 'POST /v1/process/groups/web%20shop/processes',
    'DELETE /v1/process/groups/web%20shop/processes/tpl_a', 'GET /v1/process/templates/tpl_a',
  ]);
  assert.deepEqual(bodies[0], { template: { name: 'triage', nodes: {} }, edges: [], layout: { nodes: {} }, listed: false, pinGroup: 'web shop' });
  assert.deepEqual(bodies[1], { template: { name: 'triage', nodes: {} }, edges: [], layout: { nodes: {} } }, 'no metadata unless asked');
  assert.deepEqual(bodies[2], { template: { id: 'tpl_a', name: 'triage', nodes: {} }, edges: [], layout: { nodes: {} }, sourceHash: 'h1' });
  assert.deepEqual(bodies[3], { listed: true });
  assert.deepEqual(bodies[4], { templateId: 'tpl_a' });
  for (const i of [0, 2, 3, 4]) assert.ok(calls[i].init.headers['Idempotency-Key'], 'creating calls carry an idempotency key');
});

test('the start form asks for params and explicit program authorization', async (t) => {
  const started = [];
  let refuse = true;
  const api = {
    listTemplates: async () => [{ id: 'tpl_a', name: 'Alpha' }],
    templateRequirements: async () => ({
      params: [
        { name: 'issue', type: 'string', required: true, default: '', hasDefault: false, description: 'Tracker issue' },
        { name: 'branch', type: 'string', required: false, default: 'main', hasDefault: true, description: '' },
      ],
      programProfiles: ['ci'],
    }),
    startGroupRun: async (request) => {
      if (refuse) { refuse = false; throw new Error('program profiles require explicit authorization: ci, deploy'); }
      started.push(request);
      return { runId: 'run_new' };
    },
  };
  const { harness, group } = await mountFocus(t, { api });
  const fe = group('frontend-squad');
  await startFrom(harness, fe);
  // The form reads the templates, then the chosen one's requirements.
  await waitForCondition(harness, () => fe.querySelector('form.gp-start-form [data-start-param="issue"]'), 'the start form lists the template params');
  const form = fe.querySelector('form.gp-start-form');
  const submit = form.querySelector('button[type="submit"]');
  assert.ok(submit.disabled, 'a required param blocks the start');
  assert.equal(form.querySelector('[data-start-param="branch"]').value, 'main', 'a default starts out filled in');
  const input = form.querySelector('[data-start-param="issue"]');
  Object.defineProperty(input, 'value', { configurable: true, writable: true, value: 'TCL-1' });
  await harness.act(() => harness.fireEvent(input, 'input'));
  const ci = form.querySelector('[data-start-profile="ci"]');
  assert.ok(!ci.checked, 'program authorization is never pre-ticked');
  await harness.act(() => harness.fireEvent(form, 'submit'));
  await settle(harness);
  assert.ok(form.querySelector('[data-start-profile="deploy"]'), 'a refusal naming more profiles lists them');
  for (const profile of ['ci', 'deploy']) {
    const box = form.querySelector(`[data-start-profile="${profile}"]`);
    Object.defineProperty(box, 'checked', { configurable: true, writable: true, value: true });
    await harness.act(() => harness.fireEvent(box, 'change'));
  }
  await harness.act(() => harness.fireEvent(form, 'submit'));
  await settle(harness);
  assert.deepEqual(started, [{ templateId: 'tpl_a', group: 'frontend-squad', params: { branch: 'main', issue: 'TCL-1' }, authorizeProgramProfiles: ['ci', 'deploy'] }]);
});

test('template start requirements walk stages and inline bodies', async (t) => {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/process-context.js');
  const needs = mod.templateStartRequirements({
    params: { b: { type: 'string', default: 'x' }, a: { type: 'number', required: true } },
    nodes: {
      t: { type: 'task', performer: { kind: 'program', run: 'make', profile: 'ci' }, checks: [{ performer: { kind: 'program', run: 'lint' } }] },
      q: { type: 'subprocess', subprocess: { nodes: { u: { type: 'task', performer: { kind: 'program', run: 'go test', profile: 'test' } } } } },
      h: { type: 'decision', performer: { kind: 'human' } },
    },
  });
  assert.deepEqual(needs.params.map((p) => [p.name, p.required, p.hasDefault]), [['a', true, false], ['b', false, true]]);
  assert.deepEqual(needs.programProfiles, ['', 'ci', 'test']);
  assert.deepEqual(mod.unauthorizedProfiles('program profiles require explicit authorization: <empty>, ci'), ['', 'ci']);
});

test('the Processes perspective is the Agents tree: nesting, summary counts, a subgroup total, and runs instead of members', async (t) => {
  // reindex is agent-scoped: the read model indexes it under its agent, not
  // the group, so it belongs on the member-runs line.
  const context = structuredClone(FIXTURE);
  context.groups[0].active = context.groups[0].active.filter((id) => id !== 'run_reindex');
  context.groups[0].activeCount = 2;
  context.agents.push({ agentId: 'agt_doc', runs: [{ runId: 'run_docs', nodeId: 'fix', index: 2, total: 3, state: 'running' }] });
  context.runs.run_docs = { ...structuredClone(context.runs.run_reindex), runId: 'run_docs', name: 'doc-sweep', scope: { kind: 'agent', agentId: 'agt_doc', state: 'bound' } };
  const groups = [
    { name: 'platform', members: [] },
    { ...GROUPS[0], parent: 'platform' },
    GROUPS[1],
    { name: 'Ungrouped', key: ' ungrouped-virtual', virtual: true, members: [{ conv_id: 'c9', agent_id: 'agt_doc', title: 'doc-bot' }] },
  ];
  const focused = [];
  const { harness, root, group, details } = await mountFocus(t, {
    groups, sourceOptions: { context }, onFocusRun: (value) => focused.push(value),
  });

  assert.ok(details('platform').querySelector('.group-subgroups .group-box[data-group-key="frontend-squad"]'), 'subgroups nest as in Agents');
  assert.equal(root.querySelector('table'), null, 'no member tables');
  assert.equal(root.querySelector('[data-act="spawn-agent"]'), null, 'no agent actions');
  const fe = details('frontend-squad');
  const graphs = [...fe.querySelector(':scope > .group-summary').querySelectorAll('.gpi-graph')].map((graph) => graph.getAttribute('aria-label'));
  assert.deepEqual(graphs, ['2 needs you', '2 running', '1 planned'], 'the summary row counts runs');
  assert.equal(details('infra-crew').querySelector(':scope > .group-summary .gpi-graphs'), null, 'a quiet group shows no graphs');

  const platform = details('platform');
  assert.equal(platform.querySelector(':scope > .group-summary .gpi-graphs'), null, 'no roll-up into the parent');
  assert.equal(platform.querySelector(':scope > .group-summary .gp-subtree-total').textContent, '↳ in subgroups: 2 running · 2 needs you · 1 planned');
  assert.ok(platform.querySelector(':scope > .subtable > [data-fused-section="subgroups"] + .gp-group'), 'the parent\'s own runs follow its subgroups');

  const memberRuns = group('frontend-squad').querySelector('[data-process-member-runs]');
  assert.equal(memberRuns.querySelector('.gp-member-runs-label').textContent, 'Member runs');
  assert.deepEqual([...memberRuns.querySelectorAll('[data-process-member-run]')].map((el) => el.dataset.processMemberRun), ['run_reindex']);
  await harness.act(() => harness.fireEvent(memberRuns.querySelector('button[data-process-run]'), 'click'));
  assert.deepEqual(focused.pop(), { group: 'frontend-squad', runId: 'run_reindex' });

  const ungrouped = details(' ungrouped-virtual');
  assert.equal(ungrouped.querySelector(':scope > .group-summary .gpi-graph').getAttribute('aria-label'), '1 running');
  const agentRuns = group(' ungrouped-virtual').querySelector('[data-process-member-runs]');
  assert.equal(agentRuns.querySelector('.gp-member-runs-label').textContent, 'Agent runs');
  await harness.act(() => harness.fireEvent(agentRuns.querySelector('button[data-process-run]'), 'click'));
  assert.deepEqual(focused.pop(), { group: ' ungrouped-virtual', runId: 'run_docs' });
});

test('an Ungrouped agent run opens in the single-run focus', async (t) => {
  const context = structuredClone(FIXTURE);
  context.agents.push({ agentId: 'agt_doc', runs: [{ runId: 'run_docs', nodeId: 'fix', index: 2, total: 3, state: 'running' }] });
  context.runs.run_docs = { ...structuredClone(context.runs.run_reindex), runId: 'run_docs', name: 'doc-sweep', scope: { kind: 'agent', agentId: 'agt_doc', state: 'bound' } };
  const groups = [GROUPS[0], { name: 'Ungrouped', key: ' ungrouped-virtual', virtual: true, members: [{ conv_id: 'c9', agent_id: 'agt_doc', title: 'doc-bot' }] }];
  const closed = [];
  const { root } = await mountFocus(t, {
    groups, sourceOptions: { context }, focusedRun: { group: ' ungrouped-virtual', runId: 'run_docs' }, onFocusRun: (value) => closed.push(value),
  });
  assert.ok(root.querySelector('[data-run-focus="run_docs"]'), 'the agent run opens');
  assert.equal(root.querySelector('.group-box[data-group-key]'), null, 'the run focus replaces the tree');
  assert.deepEqual(closed, [], 'the run is not treated as stranded');
});

// Kept last: dismissing writes the shared dashPrefs key that folds the panel.
test('New process stores an untitled draft of the group and opens it in place as a graph; one closed untouched is deleted', async (t) => {
  const empty = { ...FIXTURE, runs: {}, groups: (FIXTURE.groups || []).map((entry) => ({ ...entry, active: [], needsYou: [], done: [], planned: [] })) };
  const calls = [];
  let n = 0;
  const api = {
    listTemplates: async () => [],
    createTemplate: async (view, meta) => { n += 1; calls.push(['create', view.template.name, meta]); return { id: `tpl_${n}`, ref: `tpl_${n}@sha256:a`, sourceHash: 'h1', semanticHash: 's1' }; },
    saveTemplate: async (id, view, meta) => { calls.push(['save', id, view.template.name, meta.sourceHash]); return { ref: `${id}@sha256:b`, sourceHash: 'h2' }; },
    deleteTemplate: async (id) => { calls.push(['delete', id]); },
  };
  const { harness, group } = await mountFocus(t, { sourceOptions: { context: empty }, api });
  await settle(harness);
  const infra = () => group('infra-crew');
  assert.equal(infra().querySelector('[data-process-empty]').textContent.trim(), 'No processes yet. The ＋ menu makes one.', 'a fresh group: the ＋ menu, no second button');
  await harness.act(async () => { infra().querySelector('[data-resource-add]').click(); });
  await harness.act(async () => { infra().querySelector('[data-resource-new-process]').click(); });
  await waitForCondition(harness, () => infra().querySelector('[data-mini-editor="tpl_1"]'), 'the draft opens in place');
  assert.deepEqual(calls, [['create', 'Untitled process', { listed: false, pinGroup: 'infra-crew' }]], 'stored at once, the group\'s, not the library\'s');
  const editor = infra().querySelector('[data-mini-editor="tpl_1"]');
  assert.equal(editor.querySelector('[data-mini-title]').value, 'Untitled process');
  assert.equal(editor.querySelector('.gm-toggle .on').textContent, '◈ Graph', 'graph first');
  assert.ok(editor.querySelector('[data-mini-steps]'), 'with Steps beside it');
  assert.ok(editor.querySelector('[data-process-node="mini-first-step"]'), 'the empty canvas offers the first step');
  assert.ok(editor.querySelector('[data-mini-start-from] [data-mini-describe]'), 'and what to start from');
  assert.ok(editor.querySelector('[data-mini-run]').disabled, 'nothing to run yet');
  await harness.act(async () => { editor.querySelector('[data-mini-close]').click(); });
  await waitForCondition(harness, () => calls.some(([kind]) => kind === 'delete'), 'closed untouched, it is deleted');
  assert.deepEqual(calls.at(-1), ['delete', 'tpl_1']);
  assert.equal(infra().querySelector('[data-mini-editor]'), null);
});
test('a new process whose autosave is refused says so, and can be closed without saving', async (t) => {
  const empty = { ...FIXTURE, runs: {}, groups: (FIXTURE.groups || []).map((entry) => ({ ...entry, active: [], needsYou: [], done: [], planned: [] })) };
  const calls = [];
  const api = {
    listTemplates: async () => [],
    createTemplate: async () => ({ id: 'tpl_1', ref: 'tpl_1@sha256:a', sourceHash: 'h1', semanticHash: 's1' }),
    saveTemplate: async (id) => { calls.push(['save', id]); throw new Error('process template head changed'); },
    deleteTemplate: async (id) => { calls.push(['delete', id]); },
  };
  const { harness, group } = await mountFocus(t, { sourceOptions: { context: empty }, api });
  await settle(harness);
  const infra = () => group('infra-crew');
  await harness.act(async () => { infra().querySelector('[data-resource-add]').click(); });
  await harness.act(async () => { infra().querySelector('[data-resource-new-process]').click(); });
  await waitForCondition(harness, () => infra().querySelector('[data-mini-editor="tpl_1"]'), 'the draft opens in place');
  const title = infra().querySelector('[data-mini-title]');
  await harness.act(async () => { title.value = 'Night shift'; harness.fireEvent(title, 'change'); });
  await waitForCondition(harness, () => infra().querySelector('[data-mini-autosave="failed"]'), 'the refused autosave shows');
  assert.equal(infra().querySelector('[data-mini-autosave]').textContent, 'draft · not saved');
  const saves = calls.length;
  await harness.act(async () => { infra().querySelector('[data-mini-drop]').click(); });
  await waitForCondition(harness, () => !infra().querySelector('[data-mini-editor]'), 'it closes without saving');
  assert.equal(calls.length, saves, 'closing it sends nothing more, and nothing is deleted');
});

test('the avatar strip reads each member\'s real status, not just process work', async (t) => {
  const { group, mod } = await mountFocus(t);
  const { memberAvailability } = mod;
  const busy = new Set(['agt_p']);
  const of = (member) => memberAvailability({ agent_id: 'agt_x', ...member }, busy);
  assert.equal(of({ agent_id: 'agt_p', online: true, state: { status: 'idle' } }), 'process');
  assert.equal(of({ online: true, state: { status: 'working' } }), 'working');
  assert.equal(of({ online: true, state: { status: 'main_agent_idle' } }), 'working');
  assert.equal(of({ online: true, state: { status: 'awaiting_permission' } }), 'waiting');
  assert.equal(of({ online: true, state: { status: 'idle' } }), 'idle');
  assert.equal(of({ online: false, state: { status: 'idle' } }), 'offline');

  const infra = group('infra-crew');
  assert.equal(infra.querySelector('.gp-strip-text').textContent, '0 idle · 1 offline');
  assert.equal(group('frontend-squad').querySelector('.gp-member.is-working').getAttribute('title'), '1 working on other tasks (not in a process) — fe-lead');
});

test('the group row mirrors the Agents row: agent process, group process, resume all, pause all', async (t) => {
  const started = [];
  const api = {
    listTemplates: async () => [{ id: 'tpl_a', name: 'Alpha' }],
    startGroupRun: async (request) => { started.push(request); return { runId: 'run_new' }; },
  };
  const calls = [];
  const lists = [];
  const runApi = {
    pause: async (runId) => { calls.push(['pause', runId]); if (runId === 'run_migrate') throw new Error('refused'); },
    resume: async (runId) => { calls.push(['resume', runId]); },
    // The full list holds a run the capped context did not carry.
    listLiveRuns: async (filters) => {
      lists.push(filters);
      return [
        { runId: 'run_release', paused: { by: 'human' } }, { runId: 'run_migrate' }, { runId: 'run_reindex' }, { runId: 'run_extra' },
      ];
    },
  };
  const context = { ...FIXTURE, runs: { ...FIXTURE.runs, run_release: { ...FIXTURE.runs.run_release, paused: { by: 'human' } } } };
  const notes = [];
  const harness = await createPreactHarness(t);
  const [mod, list, interactions] = await Promise.all([
    harness.importDashboardModule('js/groups-processes.js'),
    harness.importDashboardModule('js/groups-list.js'),
    harness.importDashboardModule('js/groups-interactions.js'),
  ]);
  const source = fakeSource(harness, { context });
  const snapshot = { groups: GROUPS.filter((group) => !group.virtual) };
  const { container } = await harness.mount(harness.html`<${interactions.GroupsInteractionProvider}>
    <${mod.GroupsProcessesFocus} groups=${GROUPS} allGroups=${GROUPS} source=${source} filter="done" api=${api} runApi=${runApi}
      notify=${(message, isError) => notes.push([message, isError])} onFocusRun=${() => {}}>
      <${list.GroupsNativeList} groups=${GROUPS} snapshot=${snapshot} actions=${{}} />
    <//>
  <//>`);
  const fe = container.querySelector('[data-process-group="frontend-squad"]');
  const pause = fe.querySelector('[data-process-pause-all]');
  const resume = fe.querySelector('[data-process-resume-all]');
  // The Done filter hides live runs, but the controls still count them.
  assert.match(pause.title, /^Pause 2 running processes/);
  assert.match(resume.title, /^Resume 1 paused process:/);
  const infra = container.querySelector('[data-process-group="infra-crew"]');
  assert.equal(infra.querySelector('[data-process-pause-all]').disabled, true);
  assert.equal(infra.querySelector('[data-process-resume-all]').disabled, true);

  await harness.act(async () => { pause.click(); await new Promise((resolve) => setTimeout(resolve, 0)); });
  assert.deepEqual(lists[0], [{ group: 'frontend-squad' }, { agent: 'agt_fe_lead' }, { agent: 'agt_fe_forms' }, { agent: 'agt_fe_charts' }]);
  assert.deepEqual(calls.map(([kind, id]) => `${kind}:${id}`).sort(), ['pause:run_extra', 'pause:run_migrate', 'pause:run_reindex']);
  assert.equal(notes.length, 1);
  assert.match(notes[0][0], /^Could not pause 1 of 3 processes: .*refused/);
  await harness.act(async () => { fe.querySelector('[data-process-resume-all]').click(); await new Promise((resolve) => setTimeout(resolve, 0)); });
  assert.deepEqual(calls.at(-1), ['resume', 'run_release']);

  await startFrom(harness, fe, 'agent');
  await settle(harness);
  const form = fe.querySelector('form.gp-start-form[data-start-scope="agent"]');
  assert.equal(form.getAttribute('aria-label'), 'Start a process for one agent in frontend-squad');
  const agent = form.querySelector('[data-start-agent]');
  assert.deepEqual(await comboLabels(harness, agent), ['fe-lead', 'fe-dev-forms', 'fe-dev-charts']);
  await comboPick(harness, agent, 'agt_fe_charts');
  await harness.act(() => harness.fireEvent(form, 'submit'));
  await settle(harness);
  assert.equal(started.length, 1);
  assert.equal(started[0].agent, 'agt_fe_charts');
  assert.equal(started[0].group, undefined, 'an agent-scoped run names no group');
});

test('Both shows each group\'s members and runs as sections, each with its controls heading its first column', async (t) => {
  const { harness, root, details } = await mountFocus(t, { fused: true });
  assert.ok(root.querySelector('[data-groups-fused]'));
  assert.equal(root.querySelector('[data-groups-processes]'), null);
  const fe = details('frontend-squad');
  const section = (el, name) => el.querySelector(`:scope > .subtable > [data-fused-section="${name}"]`);
  const head = (el, name) => section(el, name).querySelector(':scope > .gf-section-head');
  const lead = section(fe, 'agents').querySelector('table > thead > tr > th:first-child');
  for (const act of ['spawn-agent', 'power-on-group', 'shutdown-group']) {
    assert.ok(lead.querySelector(`.gf-table-actions [data-act="${act}"]`), `${act} heads the member table's first column`);
    assert.equal(head(fe, 'agents').querySelector(`[data-act="${act}"]`), null, `${act} left the open Agents line`);
  }
  assert.equal(section(fe, 'agents').querySelector('[data-act="create-subgroup"]'), null, 'create subgroup left the Agents section');
  // Every section's add button rides its line folded and heads its content open.
  const subgroups = section(fe, 'subgroups');
  const subgroupsHome = subgroups.classList.contains('open') ? subgroups.querySelector(':scope > .gf-section-body > .gf-title-row') : head(fe, 'subgroups');
  assert.ok(subgroupsHome.querySelector('[data-act="create-subgroup"]'), 'create subgroup sits where the section shows it');
  assert.equal(subgroups.querySelectorAll('[data-act="create-subgroup"]').length, 1, 'one create subgroup button at a time');
  // frontend-squad has no drawing boards, pages or shells: Resources folds,
  // its ＋ on the line.
  assert.equal(section(fe, 'processes').classList.contains('open'), false, 'Resources without resources folds');
  assert.ok(head(fe, 'processes').querySelector('[data-resource-add="frontend-squad"]'), 'folded, ＋ rides the Resources line');
  // The processes live in Automations: its ＋ and the run controls head it.
  const autoRow = section(fe, 'automations').querySelector(':scope > .gf-section-body > .ga-body > .gf-title-row');
  assert.ok(autoRow.querySelector('[data-automation-add="frontend-squad"]'), '＋ heads the open Automations');
  assert.equal(section(fe, 'automations').querySelector('[data-process-start], [data-process-start-agent]'), null, 'the old start buttons are gone');
  assert.ok(autoRow.querySelector('[data-process-pause-all] [data-run-glyph="pause"]'), 'pause never wears the shutdown glyph');
  assert.equal(section(fe, 'processes').querySelector('[data-process-pause-all], [data-process-run-card]'), null, 'Resources holds no processes');
  assert.equal(fe.querySelector(':scope > .subtable > .group-header-actions'), null, 'no separate action row');

  assert.ok(section(fe, 'agents').querySelector('table'), 'the member table shows');
  const runs = section(fe, 'automations');
  assert.ok(runs.classList.contains('open'), 'a group with runs shows them');
  assert.ok(runs.compareDocumentPosition(section(fe, 'processes')) & 2 /* PRECEDING */, 'Automations follows Resources');
  assert.ok(runs.querySelector('[data-process-run-card="run_release"]'));
  assert.equal(root.querySelector('.gf-summary'), null, 'section lines carry no counts: the group header shows them');

  const infra = details('infra-crew');
  const quiet = section(infra, 'processes');
  assert.equal(quiet.classList.contains('open'), false, 'a group with no resources folds them to one line');
  assert.equal(quiet.querySelector('[data-resource-group]'), null);
  assert.ok(quiet.querySelector('.gf-section-actions [data-resource-add="infra-crew"]'), 'a folded section keeps its controls');
  await harness.act(() => harness.fireEvent(quiet.querySelector('.gf-section-toggle'), 'click'));
  assert.equal(section(infra, 'processes').querySelector('[data-quickstart-folded]'), null, 'no Get started line: the ＋ menu does that');
  assert.match(section(infra, 'processes').querySelector('[data-resources-empty="infra-crew"]').textContent, /^No resources yet\. The ＋ menu adds/);
  const { dashPrefs } = await harness.importDashboardModule('js/prefs.js');
  assert.equal(dashPrefs.getItem('tclaude.dash.groups.fused.processes.infra-crew'), '1', 'the choice is remembered');
  await harness.act(() => harness.fireEvent(section(fe, 'agents').querySelector('.gf-section-fill'), 'click'));
  assert.equal(section(fe, 'agents').querySelector('table'), null, 'Agents folds too');
  assert.ok(head(fe, 'agents').querySelector('.gf-section-actions [data-act="spawn-agent"]'), 'folded Agents keeps its controls on the line');
  assert.equal(dashPrefs.getItem('tclaude.dash.groups.fused.agents.frontend-squad'), '0');
  // A control on the folded line unfolds its section, so what it spawns shows.
  // The button must still be in the page when the click reaches the
  // document, where the row actions are delegated.
  const reached = [];
  const spy = (event) => reached.push(event.target.isConnected);
  document.addEventListener('click', spy);
  await harness.act(() => harness.fireEvent(head(fe, 'agents').querySelector('[data-act="spawn-agent"]'), 'click'));
  document.removeEventListener('click', spy);
  assert.deepEqual(reached, [true], 'the clicked spawn button reaches the delegated handler');
  await settle(harness);
  assert.ok(section(fe, 'agents').querySelector('table'), 'spawning from the folded line unfolds Agents');
  assert.equal(dashPrefs.getItem('tclaude.dash.groups.fused.agents.frontend-squad'), '1');
  await harness.act(() => harness.fireEvent(section(infra, 'processes').querySelector('.gf-section-toggle'), 'click'));
  assert.equal(dashPrefs.getItem('tclaude.dash.groups.fused.processes.infra-crew'), '0', 'Processes folded again');
  await harness.act(() => harness.fireEvent(section(infra, 'processes').querySelector('.gf-section-actions [data-resource-add="infra-crew"]'), 'click'));
  await settle(harness);
  assert.ok(section(infra, 'processes').classList.contains('open'), '＋ on the folded line unfolds Resources');
  // The menu survives the move to the title row.
  assert.ok(section(infra, 'processes').querySelector('.gf-title-row [data-resource-add-drawing-board]'), 'the ＋ menu stays open on the title row');
  assert.equal(section(infra, 'processes').querySelector('[data-resource-new-process], [data-resource-run-process]'), null, 'Resources\' ＋ makes no processes');
  assert.equal(document.activeElement, section(infra, 'processes').querySelector('.gf-title-row [data-resource-add]'), 'focus follows the button to the title row');
  // Automations' ＋ lists every kind; Run a process… opens the start form there.
  const infraAuto = () => section(infra, 'automations');
  await harness.act(() => harness.fireEvent(infraAuto().querySelector('[data-automation-add="infra-crew"]'), 'click'));
  assert.deepEqual([...infraAuto().querySelectorAll('[data-automation-new]')].map((el) => el.dataset.automationNew),
    ['cron', 'standing-order', 'trigger', 'wheel', 'process', 'process-run']);
  await harness.act(() => harness.fireEvent(infraAuto().querySelector('[data-automation-new="process-run"]'), 'click'));
  await settle(harness);
  assert.ok(infraAuto().querySelector('form.gp-start-form[data-start-scope="group"]'), 'Run a process… opens the start form');
  assert.ok(infraAuto().classList.contains('open'), 'the form holds Automations open');
});

for (const status of ['idle', 'unavailable']) {
  test(`Both shows the member tree while runs are ${status}`, async (t) => {
    const { root, details } = await mountFocus(t, { fused: true, sourceOptions: { status, context: null } });
    assert.ok(details('frontend-squad').querySelector('table'), 'members show');
    assert.ok(details('frontend-squad').querySelector('[data-act="spawn-agent"]'));
    assert.equal(root.querySelector('[data-fused-section="agents"], [data-fused-section="processes"]'), null, 'no Agents/Processes sections without runs');
    assert.equal(root.querySelector('.groups-processes-placeholder'), null);
  });
}

test('Both links an agent to its steps, a step to its performers, and a run card to all of its agents, on hover only', async (t) => {
  holdClock(t);
  const { harness, root, details } = await mountFocus(t, { fused: true });
  const wait = (ms) => harness.act(() => pass(ms));
  const lines = () => [...root.querySelectorAll('.gf-links path.gf-link')].length;
  const hover = (el) => harness.act(() => el.dispatchEvent(new harness.window.Event('pointerover', { bubbles: true })));
  const fe = details('frontend-squad');
  assert.equal(root.querySelector('.gf-links'), null, 'nothing at rest');

  const forms = fe.querySelector('tr[data-dnd-agent="agt_fe_forms"]');
  await hover(forms.querySelector('td'));
  assert.equal(lines(), 0, 'the first hover waits a moment');
  await wait(160);
  assert.equal(lines(), 2, 'fe-dev-forms performs checkout (release) and verify (migrate)');
  assert.ok(forms.classList.contains('gf-link-hot'));
  const release = fe.querySelector('[data-process-run-card="run_release"]');
  assert.ok(release.querySelector('[data-process-node="checkout"]').classList.contains('gf-link-hot'));
  assert.ok(release.querySelector('[data-process-node="plan"]').classList.contains('gf-link-dim'), 'the rest of the card dims');

  // jsdom lays nothing out, so every end reads as off screen and gets a tag;
  // with a tag showing, moving on to another link waits a short dwell.
  assert.ok(root.querySelector('.gf-link-tag'), 'an off-screen end becomes a tag');
  await hover(release.querySelector('.gp-card-head'));
  await wait(40);
  assert.equal(lines(), 2, 'with a tag showing, a passing hover does not switch at once');
  await wait(300);
  assert.equal(lines(), 3, 'a run card links each agent-performed step: plan, checkout, charts');
  assert.equal(forms.classList.contains('gf-link-dim'), false);

  await hover(release.querySelector('[data-process-node="charts"]'));
  await wait(340);
  assert.equal(lines(), 1, 'a step links only its performer');
  assert.ok(fe.querySelector('tr[data-dnd-agent="agt_fe_charts"]').classList.contains('gf-link-hot'));
  assert.equal(forms.classList.contains('gf-link-hot'), false, 'the previous highlights clear');

  await harness.act(() => root.querySelector('[data-groups-fused]').dispatchEvent(new harness.window.Event('pointerleave')));
  await wait(260);
  assert.equal(root.querySelector('.gf-links'), null, 'leaving the frame clears the links');
  assert.equal(fe.querySelectorAll('.gf-link-hot, .gf-link-dim').length, 0);
});

// tcl-dwzsq0: in Both, the group's Resources section lists the drawing boards
// and pages attached to it, a kind only when it has any, each with the
// operator's agent lock chip; its ＋▾ adds a drawing board, page or shell. The
// processes, with the same lock chip, are in Automations (tk_4f5f885a).
test('Both\'s Resources section lists the group\'s drawing boards and pages with lock chips, hiding empty kinds', async (t) => {
  const context = structuredClone(FIXTURE);
  const fe = context.groups.find((g) => g.group === 'frontend-squad');
  fe.processes = [{ templateId: 'ship', name: 'Ship', ref: 'r1', listed: true, steps: 3, params: [], programProfiles: [], agentsLocked: true }];
  fe.drawingBoards = [{ id: 'sprint', title: 'Sprint drawing board', editing: 2 }];
  const infra = context.groups.find((g) => g.group === 'infra-crew');
  infra.pages = [{ id: 'pg1', name: 'landing', title: 'Landing page', owner: 'agt_infra_lead', kind: 'port', agentsLocked: true },
    { id: 'pg2', name: 'sketch', title: 'sketch', owner: '', kind: 'scratch', groupOwned: true }];
  const calls = [];
  const created = [];
  const api = {
    setResourceLock: async (...args) => { calls.push(args); return {}; },
    drawingBoardIds: async () => ['frontend-squad-drawing-board'],
    createGroupDrawingBoard: async (...args) => { created.push(args); return { id: args[2], title: args[1] }; },
    createGroupPage: async (...args) => { created.push(['page', ...args]); return { id: 'pg_new', name: args[1], title: args[2] }; },
  };
  const { harness, details, source } = await mountFocus(t, { fused: true, api, sourceOptions: { context } });
  await mountNameHost(harness);
  const section = (el) => el.querySelector('[data-fused-section="processes"]');

  const feSection = section(details('frontend-squad'));
  assert.equal(feSection.querySelector('.gf-label').textContent, 'Resources');
  assert.equal(feSection.querySelector('.gf-count').textContent, '1', 'the line counts the resources: a drawing board (the process is an automation)');
  assert.ok(feSection.querySelector('[data-resource-add="frontend-squad"]'), 'one ＋▾ add');
  const feRes = feSection.querySelector('[data-group-resources="frontend-squad"]');
  assert.ok(feRes.querySelector('[data-resource-kind="drawing_boards"]'));
  assert.equal(feRes.querySelector('[data-resource-kind="pages"]'), null, 'a kind with nothing in it is hidden');
  const drawingBoard = feRes.querySelector('[data-resource-drawing-board="sprint"]');
  assert.match(drawingBoard.textContent, /Sprint drawing board/);
  assert.match(drawingBoard.textContent, /2 editing/);
  assert.equal(drawingBoard.querySelector('[data-resource-lock="drawing_board:sprint"]').textContent, '✎ agents can edit');
  const feAuto = details('frontend-squad').querySelector('[data-fused-section="automations"]');
  assert.equal(feSection.querySelector('[data-saved-process="ship"]'), null, 'the process left Resources');
  assert.equal(feAuto.querySelector('[data-resource-lock="process:ship"]').textContent, '🔒 agents: read-only');
  assert.match(feAuto.querySelector('.ga-summary').textContent, /1 process/, 'Automations\' line counts it');
  // One style per kind: rows ending in the lock chip.
  const shipRow = feAuto.querySelector('[data-saved-process="ship"]');
  assert.equal(shipRow.querySelector('.gr-lockcell [data-resource-lock]').dataset.resourceLock, 'process:ship', 'a process row has the lock column');
  assert.equal(drawingBoard.querySelector('.gr-lockcell [data-resource-lock]').dataset.resourceLock, 'drawing_board:sprint', 'and so does a drawing board row');
  assert.equal(shipRow.querySelector('.gr-kindcell').textContent, 'process', 'kind is a column, not a heading');
  assert.deepEqual([...shipRow.children].map((td) => td.className.split(' ').find((c) => c.startsWith('gr-') || c.endsWith('namecell')) || ''),
    ['gr-ctl', 'gq-saved-namecell', '', 'gr-timecell', 'gr-timecell', 'gr-kindcell', 'gr-lockcell', 'gr-meta'],
    'a process row\'s cells follow the header: Last and Age right after State');
  assert.equal(feSection.querySelector('[data-process-run-card]'), null, 'the runs are in Automations');
  assert.ok(feAuto.querySelector('[data-process-run-card]'));

  const infraSection = section(details('infra-crew'));
  assert.ok(infraSection.classList.contains('open'), 'a group with a resource opens its section');
  const page = section(details('infra-crew')).querySelector('[data-resource-page="pg1"]');
  assert.ok(page, 'a group with only a page lists it');
  assert.equal(section(details('infra-crew')).querySelector('[data-resource-kind="drawing_boards"]'), null);
  assert.match(page.textContent, /live · infra-lead/, 'the page names its shower');

  const before = source.refreshes;
  await harness.act(() => harness.fireEvent(page.querySelector('[data-resource-lock="page:pg1"]'), 'click'));
  await settle(harness);
  assert.deepEqual(calls, [['page', 'pg1', false]], 'the chip unlocks a locked page');
  assert.ok(source.refreshes > before, 'and reloads the context');

  // ＋▾ › Drawing board asks for its name first, prefilled as before, and
  // picks an id free among every drawing board, not only the group's.
  await harness.act(() => harness.fireEvent(feSection.querySelector('[data-resource-add="frontend-squad"]'), 'click'));
  await harness.act(() => harness.fireEvent(feSection.querySelector('[data-resource-add-drawing-board]'), 'click'));
  const { input } = await waitForNameDialog(harness, 'the Groups ＋ asks for the drawing board\'s name');
  assert.equal(input.value, 'frontend-squad drawing board');
  assert.equal(created.length, 0, 'nothing is made before the name is given');
  await submitName(harness);
  assert.equal(created.length, 1);
  assert.equal(created[0][0], 'frontend-squad');
  assert.equal(created[0][1], 'frontend-squad drawing board');
  assert.notEqual(created[0][2], 'frontend-squad-drawing-board', 'a taken id elsewhere on the node is not reused');

  // ＋▾ › Page creates a blank page the group owns, named free in the group.
  const infraNow = section(details('infra-crew'));
  assert.match(infraNow.querySelector('[data-resource-page="pg2"]').textContent, /no member has taken it over/);
  await harness.act(() => harness.fireEvent(infraNow.querySelector('[data-resource-add="infra-crew"]'), 'click'));
  await harness.act(() => harness.fireEvent(infraNow.querySelector('[data-resource-add-page]'), 'click'));
  const page2 = await waitForNameDialog(harness, 'the Groups ＋ asks for the page\'s name');
  assert.equal(page2.input.value, 'sketch-2', 'prefilled with the free name: the group already has a sketch');
  await submitName(harness, 'Landing mock');
  assert.deepEqual(created[1], ['page', 'infra-crew', 'sketch-2', 'Landing mock'], 'the typed name is the page\'s title');
});

// tcl-i9elme: a peer's group lists its resources from that node; each lock
// chip toggles only where that node grants this one groups.resources.lock,
// says so otherwise, and a refusal is a toast, never silence.
function peerFetch(resources, { lockStatus = 200, readStatus = 200 } = {}) {
  const calls = [];
  const fetchImpl = async (path, init = {}) => {
    calls.push({ path, method: init.method || 'GET', body: init.body ? JSON.parse(init.body) : null });
    if (path === '/api/resource-locks') {
      if (lockStatus !== 200) return { ok: false, status: lockStatus, json: async () => ({ code: 'permission', error: 'this node does not grant you groups.resources.lock for group:crew' }) };
      return { ok: true, status: 200, json: async () => ({ ok: true }) };
    }
    if (readStatus !== 200) return { ok: false, status: readStatus, json: async () => ({ error: `read failed ${readStatus}` }) };
    return { ok: true, status: 200, json: async () => resources };
  };
  return { fetchImpl, calls };
}

const PEER_GROUP = { name: 'crew@bob', fleet_node: { id: 'inst_bob1234', name: 'bob', local: false }, members: [] };
const PEER_RESOURCES = {
  group: 'crew', canLock: true,
  processes: [{ templateId: 'ship', name: 'Ship', agentsLocked: true }],
  drawingBoards: [{ id: 'plan', title: 'Plan' }],
  pages: [],
};

async function mountPeerResources(t, resources, options) {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/groups-resources.js');
  const peer = peerFetch(resources, options);
  const notes = [];
  const mounted = await harness.mount(harness.html`<${mod.PeerGroupResources} group=${PEER_GROUP} fetchImpl=${peer.fetchImpl} pollMs=${0}
    notify=${(text, error) => notes.push({ text, error: !!error })} />`);
  await settle(harness);
  return { harness, mod, root: mounted.container, peer, notes };
}

test('a peer group lists its resources by its own name and toggles a lock under the grant', async (t) => {
  const { harness, mod, root, peer, notes } = await mountPeerResources(t, PEER_RESOURCES);
  assert.equal(mod.peerGroupName(PEER_GROUP), 'crew');
  assert.equal(peer.calls[0].path, '/api/groups/crew/resources', 'read from the node by the group\'s own name');
  assert.deepEqual([...root.querySelectorAll('[data-resource-kind]')].map((k) => k.dataset.resourceKind), ['processes', 'drawing-boards'], 'an empty kind is hidden');
  const drawingBoard = root.querySelector('[data-resource-lock="drawing_board:plan"]');
  assert.equal(drawingBoard.disabled, false);
  assert.equal(root.querySelector('[data-resource-lock="process:ship"]').textContent, '🔒 agents: read-only');
  assert.equal(root.querySelector('[data-peer-resource="drawing_board:plan"] button.gr-name'), null, 'a peer drawing board is named, not opened here');
  await harness.act(() => harness.fireEvent(drawingBoard, 'click'));
  await settle(harness);
  const lock = peer.calls.find((c) => c.path === '/api/resource-locks');
  assert.deepEqual(lock.body, { kind: 'drawing_board', id: 'plan', locked: true });
  assert.equal(lock.method, 'POST');
  assert.ok(peer.calls.filter((c) => c.path === '/api/groups/crew/resources').length >= 2, 'the list is read again after a change');
  assert.deepEqual(notes.map((n) => n.error), [false]);
});

test('without the grant a peer lock chip is disabled and says why', async (t) => {
  const { root, peer } = await mountPeerResources(t, { ...PEER_RESOURCES, canLock: false });
  const chip = root.querySelector('[data-resource-lock="drawing_board:plan"]');
  assert.equal(chip.disabled, true);
  assert.equal(chip.getAttribute('aria-disabled'), 'true');
  assert.match(chip.title, /bob does not grant you groups\.resources\.lock/);
  assert.equal(peer.calls.some((c) => c.path === '/api/resource-locks'), false);
});

// tcl-xrs9v5: a template pinned to several groups locks only where the node
// grants the lock in each, so its chip follows its own canLock.
const PER_TEMPLATE_RESOURCES = { ...PEER_RESOURCES, processes: [
  { templateId: 'ship', name: 'Ship', agentsLocked: true, canLock: false },
  { templateId: 'solo', name: 'Solo', canLock: true },
  { templateId: 'old', name: 'Old' },
] };

test('a peer template lock chip follows the template, not its group', async (t) => {
  const { root } = await mountPeerResources(t, PER_TEMPLATE_RESOURCES);
  assert.equal(root.querySelector('[data-resource-lock="drawing_board:plan"]').disabled, false, 'the group grants its drawing boards');
  const shared = root.querySelector('[data-resource-lock="process:ship"]');
  assert.equal(shared.disabled, true, 'pinned where the node does not grant the lock');
  assert.match(shared.title, /bob does not grant you groups\.resources\.lock/);
  assert.equal(root.querySelector('[data-resource-lock="process:solo"]').disabled, false);
  assert.equal(root.querySelector('[data-resource-lock="process:old"]').disabled, false, 'a node that does not say per template answers for the group');
});

test('a peer template its node lets this one lock stays lockable in a group that does not', async (t) => {
  const { root: refused } = await mountPeerResources(t, { ...PER_TEMPLATE_RESOURCES, canLock: false });
  assert.equal(refused.querySelector('[data-resource-lock="process:solo"]').disabled, false, 'its own answer wins over the group\'s');
  assert.equal(refused.querySelector('[data-resource-lock="process:old"]').disabled, true);
});

test('a peer refusing a lock toggle is a toast, not silence', async (t) => {
  const { harness, root, notes } = await mountPeerResources(t, PEER_RESOURCES, { lockStatus: 403 });
  await harness.act(() => harness.fireEvent(root.querySelector('[data-resource-lock="process:ship"]'), 'click'));
  await settle(harness);
  assert.equal(notes.length, 1);
  assert.equal(notes[0].error, true);
  assert.match(notes[0].text, /Could not change the lock on Ship: this node does not grant you groups\.resources\.lock/);
});

for (const status of [403, 404]) {
  test(`a peer group read refused with ${status} shows no resources and no error`, async (t) => {
    const { root } = await mountPeerResources(t, PEER_RESOURCES, { readStatus: status });
    assert.equal(root.querySelector('[data-peer-resources]'), null);
    assert.equal(root.querySelector('[data-peer-resources-error]'), null, 'not shown or not served: silent');
  });
}

test('any other peer group read failure says so', async (t) => {
  const { root } = await mountPeerResources(t, PEER_RESOURCES, { readStatus: 502 });
  assert.match(root.querySelector('[data-peer-resources-error]').textContent, /Could not read the resources of crew on bob: read failed 502/);
});

test('a node\'s group cards read it one at a time', async (t) => {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/groups-resources.js');
  let inFlight = 0;
  let most = 0;
  const read = () => mod.queuePeerRead('inst_bob1234', async () => {
    inFlight++;
    most = Math.max(most, inFlight);
    await new Promise((resolve) => setTimeout(resolve, 5));
    inFlight--;
  });
  const failing = mod.queuePeerRead('inst_bob1234', async () => { throw new Error('boom'); });
  await Promise.all([read(), read(), read(), failing.catch(() => {}), read()]);
  assert.equal(most, 1, 'one read in flight per node, a failed one included');
});

test('a peer group card reads again on the dashboard\'s snapshot tick once due, never on its own timer', async (t) => {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/groups-resources.js');
  const tick = harness.signals.signal(null);
  const peer = peerFetch(PEER_RESOURCES);
  const reads = () => peer.calls.filter((c) => c.path === '/api/groups/crew/resources').length;
  await harness.mount(harness.html`<${mod.PeerGroupResources} group=${PEER_GROUP} fetchImpl=${peer.fetchImpl} pollMs=${1000} tick=${tick} />`);
  await settle(harness);
  assert.equal(reads(), 1, 'read once on mount');
  await harness.act(() => { tick.value = Date.now(); });
  await settle(harness);
  assert.equal(reads(), 1, 'a tick before the card is due reads nothing');
  const later = Date.now() + 5000;
  await harness.act(() => { tick.value = later; });
  await settle(harness);
  assert.equal(reads(), 2, 'the first tick after it is due reads again');
  await harness.act(() => { tick.value = later + 10; });
  await settle(harness);
  assert.equal(reads(), 2, 'and then waits a full period');
  await harness.act(() => { tick.value = later + 1000; });
  await settle(harness);
  assert.equal(reads(), 3);
});

// withSnapshot sets the dashboard snapshot the mounted tree reads.
async function withSnapshot(harness, value) {
  const { dashboardState } = await harness.importDashboardModule('js/snapshot-store.js');
  await harness.act(() => { dashboardState.snapshot.value = value; });
  await settle(harness);
}

test('Both lays Ungrouped out as a real group: Agents, then Resources listing the drawing boards in no group, which ⋯ moves into one', async (t) => {
  const snap = {
    groups: [{ id: 1, name: 'frontend-squad', members: [] }, { id: 2, name: 'infra-crew', members: [] }],
    group_resources: [
      { kind: 'drawing_board', id: 'sketch', group_id: 0, title: 'Sketch', state: 'closed', detail: '2 editing' },
      { kind: 'drawing_board', id: 'plan', group_id: 1, title: 'Plan', state: 'closed' },
    ],
  };
  const moved = [];
  const api = { moveDrawingBoard: async (id, group) => { moved.push([id, group]); } };
  const ungrouped = { name: 'Ungrouped', key: ' ungrouped-virtual', virtual: true, members: [{ conv_id: 'c9', agent_id: 'agt_doc', title: 'doc-bot', online: true }] };
  const { harness, details } = await mountFocus(t, { fused: true, api, groups: [GROUPS[0], GROUPS[1], ungrouped], allGroups: [GROUPS[0], GROUPS[1]] });
  await withSnapshot(harness, snap);
  const el = details(' ungrouped-virtual');
  const section = (name) => el.querySelector(`:scope > .subtable > [data-fused-section="${name}"]`);
  assert.ok(section('agents').querySelector('table'), 'the member table sits in an Agents section');
  assert.equal(section('agents').querySelector('.gf-count').textContent, '1');
  const resources = section('processes');
  assert.ok(resources.classList.contains('open'), 'Resources opens while it lists something');
  assert.equal(resources.querySelector('.gf-label').textContent, 'Resources');
  assert.equal(resources.querySelector('.gf-count').textContent, '1');
  assert.deepEqual([...resources.querySelectorAll('[data-resource-drawing-board]')].map((row) => row.dataset.resourceDrawingBoard), ['sketch'], 'only the drawing board in no group');
  assert.match(resources.querySelector('[data-resource-drawing-board="sketch"] .gr-meta').textContent, /2 editing/);
  assert.equal(resources.querySelector('[data-resource-add]'), null, 'no ＋: what is made here belongs in a group');
  await harness.act(() => harness.fireEvent(resources.querySelector('[data-resource-drawing-board="sketch"] .gr-cog'), 'click'));
  await harness.act(() => harness.fireEvent(resources.querySelector('[data-resource-move="sketch"]'), 'click'));
  assert.deepEqual([...resources.querySelectorAll('[data-move-to]')].map((item) => item.dataset.moveTo), ['frontend-squad', 'infra-crew'], 'every group is a target');
  await harness.act(() => harness.fireEvent(resources.querySelector('[data-move-to="infra-crew"]'), 'click'));
  await settle(harness);
  assert.deepEqual(moved, [['sketch', 'infra-crew']]);
});

test('Both folds an empty Ungrouped Resources to its line and says where drawing boards come from', async (t) => {
  const { harness, details } = await mountFocus(t, { fused: true });
  await withSnapshot(harness, { groups: [], group_resources: [{ kind: 'drawing_board', id: 'plan', group_id: 1, title: 'Plan', state: 'closed' }] });
  const resources = details('Ungrouped').querySelector(':scope > .subtable > [data-fused-section="processes"]');
  assert.equal(resources.classList.contains('open'), false);
  assert.equal(resources.querySelector('.gf-count').textContent, '0');
  await harness.act(() => harness.fireEvent(resources.querySelector('.gf-section-toggle'), 'click'));
  const opened = details('Ungrouped').querySelector(':scope > .subtable > [data-fused-section="processes"]');
  assert.match(opened.querySelector('[data-resources-empty]').textContent, /^No resources outside groups\./);
});

test('another node\'s Ungrouped in Both lists none of this node\'s drawing boards, and claims none of its own', async (t) => {
  const peer = { name: 'Ungrouped@lab-b', key: ' ungrouped-virtual@lab-b', virtual: true, fleet_node: { id: 'n2', name: 'lab-b', local: false }, members: [] };
  const { harness, details } = await mountFocus(t, { fused: true, groups: [GROUPS[0], peer], allGroups: [GROUPS[0]] });
  await withSnapshot(harness, { groups: [], group_resources: [{ kind: 'drawing_board', id: 'sketch', group_id: 0, title: 'Sketch', state: 'closed' }] });
  const el = details(' ungrouped-virtual@lab-b');
  assert.ok(el.querySelector(':scope > .subtable > [data-fused-section="agents"]'));
  assert.equal(el.querySelector('[data-fused-section="processes"]'), null, 'no Resources section without runs');
  assert.equal(el.querySelector('[data-resource-drawing-board]'), null);
});
