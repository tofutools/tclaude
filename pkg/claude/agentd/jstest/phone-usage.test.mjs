import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const prefs = { getItem: () => null, setItem: () => {}, removeItem: () => {}, mergeItem: () => {}, refreshItem: async () => false };

function quotaPayload() {
  const point = (at, pct) => ({ at, pct, resets_at: '2026-07-24T03:00:00Z' });
  return {
    from: '2026-07-23T00:00:00Z', generated_at: '2026-07-24T00:00:00Z', coverage_warnings: [],
    series: [{
      provider: 'anthropic', window_name: 'five_hour', duration_seconds: 18000,
      points: [point('2026-07-23T22:00:00Z', 10), point('2026-07-23T23:00:00Z', 40), point('2026-07-23T23:45:00Z', 70)],
      forecast: { status: 'before_reset', hits_limit_at: '2026-07-24T01:00:00Z', reset_at: '2026-07-24T03:00:00Z', rate_pct_per_hour: 30 },
    }, {
      provider: 'openai', window_name: 'seven_day', duration_seconds: 604800,
      points: [point('2026-07-23T12:00:00Z', 5), point('2026-07-23T23:00:00Z', 6)],
      forecast: { status: 'after_reset', hits_limit_at: '2026-08-10T00:00:00Z', reset_at: '2026-07-26T00:00:00Z', rate_pct_per_hour: 0.1 },
    }],
  };
}

function costsPayload() {
  return {
    from: '2026-07-01', to: '2026-07-31', first_day: '2026-07-01',
    days: [{ day: '2026-07-09', cost_usd: 1, real_cost_usd: 1 }, { day: '2026-07-10', cost_usd: 3, real_cost_usd: 3 }],
    agents: [
      { agent_id: 'agt_a', conv_id: 'c1', day: '2026-07-09', title: 'alpha', harness: 'claude', model: 'opus', cost_usd: 1, real_cost_usd: 1, cost_kind: 'real' },
      { agent_id: 'agt_a', conv_id: 'c1', day: '2026-07-10', title: 'alpha', harness: 'claude', model: 'opus', cost_usd: 2, real_cost_usd: 2, cost_kind: 'real' },
      { agent_id: 'agt_b', conv_id: 'c2', day: '2026-07-10', title: 'beta', harness: 'codex', model: 'gpt', cost_usd: 1, real_cost_usd: 1, cost_kind: 'real' },
    ],
    total_usd: 4, real_total_usd: 4, what_if_total_usd: 0,
  };
}

async function setup(t, snap) {
  const harness = await createPreactHarness(t);
  const [hubState, hubIsland, quotaMod, costsMod] = await Promise.all([
    harness.importDashboardModule('js/usage-hub-state.js'),
    harness.importDashboardModule('js/usage-hub-island.js'),
    harness.importDashboardModule('js/usage-history-state.js'),
    harness.importDashboardModule('js/costs-state.js'),
  ]);
  const snapshot = harness.signals.signal(snap);
  const activeTab = harness.signals.signal('usage');
  const state = hubState.createUsageHubState({ snapshot, activeTab });
  const quotaState = quotaMod.createUsageHistoryState({ snapshot, activeTab, subview: state.subview, prefs });
  const costsState = costsMod.createCostsState({ snapshot, activeTab, subview: state.subview, prefs, now: () => new Date(2026, 6, 10, 12) });
  quotaState.initialize();
  costsState.initialize();
  quotaState.beginRequest(1);
  quotaState.commitRequest(1, quotaPayload());
  costsState.beginRequest(1);
  costsState.commitRequest(1, costsPayload());
  const section = harness.document.createElement('section');
  section.id = 'tab-usage';
  harness.document.body.append(section);
  return { harness, hubState, hubIsland, snapshot, activeTab, state, quotaState, costsState, section };
}


// The phone hub: Overview as before, Quota and Costs as phone summaries.
async function mountPhone(t, pickSpan = () => {}) {
  const ctx = await setup(t, { usage_tab_visible: true, cost_tab_visible: true });
  const mounted = await ctx.harness.mount(ctx.harness.html`<${ctx.hubIsland.UsageHubApp} state=${ctx.state}
    quotaState=${ctx.quotaState} costsState=${ctx.costsState} phone=${true} pickSpan=${pickSpan} />`);
  const chip = (name) => [...mounted.container.querySelectorAll('.phone-usage-chips .ui-tab')]
    .find((tab) => tab.textContent.startsWith(name));
  return { ...ctx, mounted, chip };
}

const squash = (text) => text.replace(/\s+/g, ' ').trim();

test('phone Usage: the subnav is a chip row with the desktop subtab counts, and the Overview stays', async (t) => {
  const { mounted } = await mountPhone(t);
  assert.equal(mounted.container.querySelector('.usage-subnav'), null, 'no boxed segmented control');
  const chips = [...mounted.container.querySelectorAll('.phone-usage-chips .ui-tab')].map((tab) => squash(tab.textContent));
  assert.deepEqual(chips, ['Overview', 'Quota 2 windows', 'Costs $4.00 mtd']);
  assert.ok(mounted.container.querySelector('.usage-overview'), 'the Overview is the hub one');
  assert.equal(mounted.container.querySelector('.phone-usage-quota'), null);
});

test('phone Usage Quota: one card per window, the one at risk first', async (t) => {
  const { harness, mounted, chip, state } = await mountPhone(t);
  await harness.act(() => harness.fireEvent(chip('Quota'), 'click', { button: 0 }));
  assert.equal(state.subview.value, 'quota');
  assert.equal(mounted.container.querySelector('.usage-overview'), null);
  const cards = [...mounted.container.querySelectorAll('.phone-quota-card')];
  assert.equal(cards.length, 2);
  assert.deepEqual(cards.map((card) => card.getAttribute('aria-label')), ['Claude 5 hour window', 'Codex 7 day window']);
  const [risk, calm] = cards;
  assert.ok(risk.classList.contains('at-risk'));
  assert.equal(risk.querySelector('.phone-quota-pct').textContent, '70%');
  assert.equal(risk.querySelector('[role="meter"]').getAttribute('aria-valuenow'), '70');
  assert.ok(risk.querySelector('.phone-quota-bar b').classList.contains('bad'), 'a window at risk has a red bar');
  assert.equal(risk.querySelector('.phone-quota-meta').textContent, 'resets in 3h · sampled 15m ago');
  assert.equal(risk.querySelector('.phone-quota-status').textContent, '⚠ limit in 1h · 2h without quota');
  assert.ok(risk.querySelector('.usage-ov-spark'), 'a sparkline');
  assert.equal(calm.querySelector('.phone-quota-pct').textContent, '6%');
  assert.ok(calm.querySelector('.phone-quota-bar b').classList.contains('ok'));
  assert.equal(calm.querySelector('.phone-quota-status').textContent, '✓ resets before the limit');
  assert.equal(mounted.container.querySelector('.usage-forecast-controls, .usage-series-card'), null, 'no desktop forecast controls');
});

test('phone Usage Quota: a prediction choice redraws its own card at once, in place, and says what it means', async (t) => {
  const { harness, mounted, chip, quotaState } = await mountPhone(t);
  const payload = quotaPayload();
  payload.series[0].forecasts = {
    span: payload.series[0].forecast,
    recent: { status: 'before_reset', hits_limit_at: '2026-07-24T00:30:00Z', reset_at: '2026-07-24T03:00:00Z', rate_pct_per_hour: 60 },
    fit: { status: 'after_reset', hits_limit_at: '2026-07-24T06:00:00Z', reset_at: '2026-07-24T03:00:00Z', rate_pct_per_hour: 5 },
  };
  await harness.act(() => { quotaState.beginRequest(2); quotaState.commitRequest(2, payload); });
  await harness.act(() => harness.fireEvent(chip('Quota'), 'click', { button: 0 }));
  const cards = () => [...mounted.container.querySelectorAll('.phone-quota-card')];
  const read = () => ({
    line: cards()[0].querySelector('line.forecast').getAttribute('x2') + ',' + cards()[0].querySelector('line.forecast').getAttribute('y2'),
    status: cards()[0].querySelector('.phone-quota-status').textContent,
    note: cards()[0].querySelector('.phone-quota-note').textContent,
    picked: cards()[0].querySelector('[aria-checked="true"]').textContent,
  });
  const pick = (name) => harness.act(() => harness.fireEvent(
    [...cards()[0].querySelectorAll('.phone-quota-algos .ui-tab')].find((tab) => tab.textContent === name), 'click', { button: 0 }));
  assert.deepEqual([...cards()[0].querySelectorAll('.phone-quota-algos .ui-tab')].map((tab) => tab.textContent), ['Span', 'Recent', 'Fit']);
  const span = read();
  assert.equal(span.picked, 'Span');
  await pick('Recent');
  const recent = read();
  assert.equal(recent.status, '⚠ limit in 30m · 2h 30m without quota');
  await pick('Fit');
  const fit = read();
  assert.equal(fit.status, '✓ resets before the limit');
  assert.equal(new Set([span.line, recent.line, fit.line]).size, 3, 'three different lines');
  assert.equal(new Set([span.note, recent.note, fit.note]).size, 3, 'three different explanations');
  assert.equal(cards()[0].dataset.series, 'anthropic:five_hour', 'no longer at risk, the card stays where it was tapped');
  assert.equal(cards()[1].querySelector('[aria-checked="true"]').textContent, 'Span', 'the other window keeps its own choice');
  await harness.act(() => quotaState.setSeriesHours('openai:seven_day', 24));
  assert.equal(cards()[1].querySelector('.phone-quota-note').textContent, 'Straight line from first to last sample since the reset, at most the last 24h');
  await harness.act(() => quotaState.setSeriesForecastAlgo('openai:seven_day', 'recent'));
  payload.series[1].forecasts = { ...payload.series[0].forecasts };
  await harness.act(() => { quotaState.beginRequest(3); quotaState.commitRequest(3, { ...payload }); });
  assert.equal(cards()[0].dataset.series, 'openai:seven_day', 'new data puts the window now at risk first');
});

test('phone Usage Costs: the total, per provider, per model and the top agents; a span chip picks the span', async (t) => {
  const picked = [];
  const { harness, mounted, chip } = await mountPhone(t, (key) => picked.push(key));
  await harness.act(() => harness.fireEvent(chip('Costs'), 'click', { button: 0 }));
  const root = mounted.container.querySelector('.phone-usage-costs');
  assert.ok(root);
  assert.equal(root.querySelector('.phone-cost-big').textContent, '$4.00');
  const lists = [...root.querySelectorAll('.phone-section')].map((section) => ({
    title: section.getAttribute('aria-label'),
    rows: [...section.querySelectorAll('.phone-cost-row')].map((row) => squash(row.textContent)),
  }));
  assert.deepEqual(lists, [
    { title: 'By provider', rows: ['claude1 agent$3.0075%', 'codex1 agent$1.0025%'] },
    { title: 'By model', rows: ['opusclaude$3.0075%', 'gptcodex$1.0025%'] },
    { title: 'Top agents', rows: ['alphaagt_a$3.00', 'betaagt_b$1.00'] },
  ]);
  const spans = [...root.querySelectorAll('.phone-cost-spans .ui-tab')];
  assert.deepEqual(spans.map((tab) => tab.textContent), ['This month', 'Last 7d', 'Last 30d', 'Last 90d']);
  await harness.act(() => harness.fireEvent(spans[0], 'click', { button: 0 }));
  assert.deepEqual(picked, [], 'the current span is not picked again');
  await harness.act(() => harness.fireEvent(spans[1], 'click', { button: 0 }));
  assert.deepEqual(picked, ['7d']);
});

test('phone Usage Costs: the daily spend bars stack by provider; a tapped day shows its breakdown, else the latest day', async (t) => {
  const { harness, mounted, chip } = await mountPhone(t);
  await harness.act(() => harness.fireEvent(chip('Costs'), 'click', { button: 0 }));
  const chart = mounted.container.querySelector('.phone-usage-costs [role="group"][aria-label="Daily spend"]');
  assert.ok(chart, 'the chart sits in the Costs view');
  const next = chart.nextElementSibling;
  assert.equal(next.getAttribute('aria-label'), 'By provider', 'between the total and the per-provider list');
  const days = () => [...chart.querySelectorAll('.phone-spend-day')];
  assert.deepEqual(days().map((day) => day.getAttribute('aria-label')), ['Jul 9, $1.00', 'Jul 10, $3.00']);
  const stacks = days().map((day) => [...day.querySelectorAll('.phone-spend-stack i')].map((seg) => seg.className));
  assert.deepEqual(stacks, [['cost-seg-h0'], ['cost-seg-h0', 'cost-seg-h1']], 'the Overview\'s provider palette, in its order');
  assert.match(days()[0].querySelector('.phone-spend-stack').style.height, /^33\.33/, 'scaled to the tallest day');
  assert.equal(days()[1].querySelector('.phone-spend-stack').style.height, '100%');
  assert.deepEqual([...chart.querySelectorAll('.phone-spend-legend span')].map((item) => item.textContent), ['claude', 'codex']);
  const detail = () => squash(chart.querySelector('.phone-spend-detail').textContent);
  assert.equal(detail(), 'Jul 10 · latest$3.00claude$2.00codex$1.00', 'nothing tapped: the latest day');
  assert.ok(days().every((day) => day.getAttribute('aria-pressed') === 'false'), 'and no day outlined');

  await harness.act(() => harness.fireEvent(days()[0], 'click', { button: 0 }));
  assert.equal(detail(), 'Jul 9$1.00claude$1.00codex$0.00', 'a provider idle that day reads $0');
  assert.deepEqual(days().map((day) => day.classList.contains('picked')), [true, false]);
  assert.equal(days()[0].getAttribute('aria-pressed'), 'true');
  assert.equal(chart.querySelector('[role="status"]').textContent, 'Jul 9: $1.00; claude $1.00, codex $0.00', 'a tap is read out in one line');
  await harness.act(() => harness.fireEvent(days()[0], 'click', { button: 0 }));
  assert.equal(detail(), 'Jul 10 · latest$3.00claude$2.00codex$1.00', 'tapping it again lets go');
});

test('phone Usage Costs: a span without spend says so in place of the chart', async (t) => {
  const harness = await createPreactHarness(t);
  const { PhoneSpendChart, spendBars, dayBreakdown } = await harness.importDashboardModule('js/phone-usage.js');
  const empty = { providers: [], narrowed: { days: [{ day: '2026-07-01', cost_usd: 0 }], agents: [] } };
  assert.deepEqual(spendBars(empty).days, [], 'a span of $0 days has no bars');
  assert.equal(dayBreakdown(spendBars(empty), null), null);
  const view = await harness.mount(harness.html`<${PhoneSpendChart} costs=${empty} />`);
  assert.equal(view.container.querySelector('.phone-spend-day'), null);
  assert.equal(squash(view.container.textContent), 'Daily spendNo spend in this span.');
});

test('phone Usage helpers', async (t) => {
  const harness = await createPreactHarness(t);
  const { quotaBarTone, spanChips, costTotals } = await harness.importDashboardModule('js/phone-usage.js');
  assert.equal(quotaBarTone({ latest: { pct: 20 } }), 'ok');
  assert.equal(quotaBarTone({ latest: { pct: 70 } }), 'warn');
  assert.equal(quotaBarTone({ latest: { pct: 95 } }), 'bad');
  assert.equal(quotaBarTone({ latest: { pct: 10 }, atRisk: true }), 'bad');
  assert.equal(quotaBarTone({ latest: null }), 'ok');
  assert.deepEqual(spanChips({ span: 'calmonth', monthLabel: 'August 2026' }).map((chip) => chip.key),
    ['month', '7d', '30d', '90d', 'calmonth'], 'a browsed month shows as its own chip');
  // Only the models narrowed (opus kept): codex has no kept model, so it is
  // not a provider row, and the rows add up to the total.
  const totals = costTotals({
    narrowed: {
      total_usd: 3,
      agents: [
        { agent_id: 'a', provider: 'anthropic', model: 'opus', cost_usd: 1 },
        { agent_id: 'a', provider: 'anthropic', model: 'opus', cost_usd: 1 },
        { agent_id: 'b', provider: 'anthropic', model: 'opus', cost_usd: 1 },
      ],
    },
    providers: ['anthropic', 'codex'], models: ['gpt', 'opus'],
    selectedProviders: new Set(['anthropic', 'codex']), selectedModels: new Set(['opus']),
    rows: [],
  });
  assert.deepEqual(totals.providers.map((p) => [p.key, p.cost, p.agentCount, p.share]), [['anthropic', 3, 2, 1]]);
  assert.deepEqual(totals.models.map((m) => [m.key, m.subs]), [['opus', ['anthropic']]]);
  assert.equal(totals.narrowed, true);
});
