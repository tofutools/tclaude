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

test('effectiveSubview keeps the request with both halves and collapses to the only one otherwise', async (t) => {
  const harness = await createPreactHarness(t);
  const { effectiveSubview, usageLocation } = await harness.importDashboardModule('js/usage-hub-state.js');
  const both = { loaded: true, quota: true, costs: true };
  assert.equal(effectiveSubview('overview', both), 'overview');
  assert.equal(effectiveSubview('costs', both), 'costs');
  assert.equal(effectiveSubview('overview', { loaded: true, quota: false, costs: true }), 'costs');
  assert.equal(effectiveSubview('costs', { loaded: true, quota: true, costs: false }), 'quota');
  assert.equal(effectiveSubview('costs', { loaded: false, quota: false, costs: false }), 'costs',
    'a deep link holds its view until the first snapshot says otherwise');
  assert.deepEqual(usageLocation('overview'), { tab: 'usage' });
  assert.deepEqual(usageLocation('quota'), { tab: 'usage', subtab: 'quota' });
});

test('Usage hub Overview summarises both halves and subtab clicks announce one navigation', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: true, cost_tab_visible: true });
  const { harness, state, quotaState, costsState, section } = ctx;
  assert.equal(quotaState.view.value.polling, true, 'the Overview keeps quota data fresh');
  assert.equal(costsState.view.value.polling, true, 'the Overview keeps costs data fresh');
  assert.equal(costsState.view.value.active, false, 'but the Costs view itself is not on screen');

  const mounted = await harness.mount(harness.html`<${ctx.hubIsland.UsageHubApp} state=${state}
    quotaState=${quotaState} costsState=${costsState} />`);
  const tabs = [...mounted.container.querySelectorAll('.usage-subtab')];
  assert.deepEqual(tabs.map((tab) => tab.textContent), ['Overview', 'Quota2 windows', 'Costs$4.00 mtd'],
    'Quota and Costs carry their at-a-glance badges');
  assert.deepEqual(tabs.map((tab) => tab.getAttribute('href')), ['/usage', '/usage/quota', '/usage/costs']);
  assert.equal(section.getAttribute('data-subview'), 'overview');

  const text = mounted.container.textContent;
  assert.match(text, /\$4\.00/, 'spend KPI shows the span total');
  assert.match(text, /1 \/ 2/, 'one of two windows is predicted to run out');
  assert.match(text, /Claude 5 hour window/, 'next quota wall names the window');
  assert.equal(mounted.container.querySelectorAll('.usage-ov-quota').length, 2);
  const agents = [...mounted.container.querySelectorAll('.usage-ov-agents tbody tr')].map((row) => row.textContent);
  assert.deepEqual(agents.map((row) => row.replace(/\s+/g, ' ').trim()), ['alphaagt_a$3.00', 'betaagt_b$1.00'],
    'top agents fold their day slices together and keep their ids');
  assert.match(text, /⚠ limit in 1h · 2h without quota/, 'compact quota status names the gap without quota');
  assert.match(text, /✓ resets before the limit/);
  assert.match(text, /in 1h.*Claude 5 hour window · 2h without quota/, 'next wall says how long the window goes dry');
  const bars = mounted.container.querySelectorAll('.usage-ov-chart rect.bar');
  assert.equal(bars.length, 3, 'one bar segment per provider and day');
  assert.ok([...bars].every((bar) => /cost-seg-h\d/.test(bar.getAttribute('class'))), 'bars use the Costs provider palette');
  assert.match(mounted.container.querySelector('.usage-ov-legend').textContent, /claude.*codex/);

  const navigated = [];
  const onNav = (event) => navigated.push(event.detail.location);
  harness.document.addEventListener('tclaude:navigated', onNav);
  t.after(() => harness.document.removeEventListener('tclaude:navigated', onNav));
  await harness.act(() => harness.fireEvent(tabs[2], 'click', { button: 0 }));
  assert.deepEqual(navigated, [{ tab: 'usage', subtab: 'costs' }]);
  assert.equal(state.subview.value, 'costs');
  assert.equal(section.getAttribute('data-subview'), 'costs');
  assert.equal(mounted.container.querySelector('.usage-overview'), null, 'the Overview steps aside');
  assert.equal(costsState.view.value.active, true);
  assert.equal(quotaState.view.value.polling, false, 'quota stops polling off its view and the Overview');

  await harness.act(() => harness.fireEvent(mounted.container.querySelector('.usage-subtab.active'), 'click', { button: 0 }));
  assert.equal(navigated.length, 1, 're-selecting the current view is not a navigation');

  // A router restore (Back) moves the view silently.
  assert.equal(state.applyLocation({ tab: 'usage' }), true);
  assert.equal(state.subview.value, 'overview');
  assert.equal(navigated.length, 1);
  await mounted.unmount();
});

test('Usage hub with one half still offers all three views by default', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: false, cost_tab_visible: true });
  const { harness, state, quotaState, costsState, section } = ctx;
  const mounted = await harness.mount(harness.html`<${ctx.hubIsland.UsageHubApp} state=${state}
    quotaState=${quotaState} costsState=${costsState} />`);
  const tabs = [...mounted.container.querySelectorAll('.usage-subnav [data-usage-subtab]')].map((a) => a.dataset.usageSubtab);
  assert.ok(mounted.container.querySelector('.usage-subnav'), 'the subnav shows with only costs');
  assert.deepEqual(tabs, ['overview', 'quota', 'costs']);
  assert.equal(state.subview.value, 'overview');
  assert.equal(section.getAttribute('data-subview'), 'overview');
  const body = harness.document.body.classList;
  assert.equal(body.contains('hide-usage-quota'), false, 'the empty Quota view stays reachable');
  assert.equal(body.contains('hide-usage-costs'), false);
  assert.equal(body.contains('hide-usage-tab'), false);
  assert.equal(state.select('quota'), true);
  assert.equal(state.subview.value, 'quota');

  await harness.act(() => { ctx.snapshot.value = { usage_tab_visible: false, cost_tab_visible: false }; });
  assert.equal(body.contains('hide-usage-tab'), true, 'the tab still hides when both halves are off');
  await mounted.unmount();
});

test('Usage hub with one half and usage_collapse_subviews shows it directly and gates the other on a body class', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: false, cost_tab_visible: true, usage_collapse_subviews: true });
  const { harness, state, quotaState, costsState, section } = ctx;
  const mounted = await harness.mount(harness.html`<${ctx.hubIsland.UsageHubApp} state=${state}
    quotaState=${quotaState} costsState=${costsState} />`);
  assert.equal(mounted.container.querySelector('.usage-subnav'), null, 'no subnav for a single view');
  assert.equal(state.subview.value, 'costs');
  assert.deepEqual(state.location.value, { tab: 'usage', subtab: 'costs' });
  assert.equal(section.getAttribute('data-subview'), 'costs');
  const body = harness.document.body.classList;
  assert.equal(body.contains('hide-usage-quota'), true);
  assert.equal(body.contains('hide-usage-costs'), false);
  assert.equal(body.contains('hide-usage-tab'), false);

  await harness.act(() => { ctx.snapshot.value = { usage_tab_visible: false, cost_tab_visible: false, usage_collapse_subviews: true }; });
  assert.equal(body.contains('hide-usage-tab'), true, 'the tab hides only when both halves are off');
  await mounted.unmount();
});

test('Usage hub open() is one navigation from outside or inside the tab', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: true, cost_tab_visible: true });
  const { harness, state } = ctx;
  harness.document.body.insertAdjacentHTML('beforeend', '<nav><a data-tab="usage"></a></nav>');
  const nav = harness.document.querySelector('nav [data-tab="usage"]');
  let clicks = 0;
  nav.addEventListener('click', () => { clicks += 1; nav.classList.add('active'); });
  const navigated = [];
  const onNav = (event) => navigated.push(event.detail.location);
  harness.document.addEventListener('tclaude:navigated', onNav);
  t.after(() => harness.document.removeEventListener('tclaude:navigated', onNav));
  assert.equal(state.open('costs', harness.document), true);
  assert.equal(clicks, 1, 'off the tab: the nav click records the location');
  assert.deepEqual(navigated, []);
  assert.equal(state.subview.value, 'costs');
  state.open('quota', harness.document);
  assert.equal(clicks, 1);
  assert.deepEqual(navigated, [{ tab: 'usage', subtab: 'quota' }], 'on the tab: announced like a subnav click');
  state.open('quota', harness.document);
  assert.equal(navigated.length, 1, 'already there: nothing to record');
  assert.equal(state.open('nope', harness.document), false);
});

test('pure Overview helpers', async (t) => {
  const harness = await createPreactHarness(t);
  const { nextQuotaWall, topCostAgents, spanLabel } = await harness.importDashboardModule('js/usage-hub-island.js');
  const item = (status, at) => ({ atRisk: ['before_reset', 'projected', 'limit'].includes(status), status, forecast: { hits_limit_at: at } });
  const soon = item('before_reset', '2026-07-24T01:00:00Z');
  const later = item('projected', '2026-07-25T01:00:00Z');
  assert.equal(nextQuotaWall([later, soon, item('after_reset', '2026-07-23T00:00:00Z')]), soon);
  const spent = item('limit', '');
  assert.equal(nextQuotaWall([soon, spent]), spent, 'a window already at its limit wins');
  assert.equal(nextQuotaWall([item('flat', '')]), null);
  assert.deepEqual(topCostAgents([{ conv_id: 'c', title: 'z', cost_usd: 0 }]), [], 'zero-cost agents are dropped');
  assert.equal(spanLabel({ span: '7d' }), 'Last 7d');
  assert.equal(spanLabel({ span: 'calmonth', monthLabel: 'June 2026' }), 'June 2026');
});

test('Overview spend chart inspects a day, a provider slice, the projection and the legend', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: true, cost_tab_visible: true });
  const { harness, state, quotaState, costsState } = ctx;
  const { spendSlots } = await harness.importDashboardModule('js/usage-overview-charts.js');
  const { slots, recorded } = spendSlots(costsState.view.value);
  assert.equal(recorded, 4);
  const day10 = slots.findIndex((slot) => slot.day === '2026-07-10');
  assert.equal(slots[day10].accumulated, 4, 'the running total includes earlier days');
  assert.equal(slots[day10].agentCount, 2);
  assert.deepEqual(slots[day10].top.map((agent) => agent.title), ['alpha', 'beta']);
  const last = slots[slots.length - 1];
  assert.equal(last.projected, true);
  assert.equal(last.day, '2026-07-31');
  assert.ok(Math.abs(last.accumulated - costsState.view.value.projection.total) < 1e-9,
    'the projected running total lands on the projection the legend quotes');

  const mounted = await harness.mount(harness.html`<${ctx.hubIsland.UsageHubApp} state=${state}
    quotaState=${quotaState} costsState=${costsState} />`);
  const plot = mounted.container.querySelector('.usage-ov-plot');
  plot.getBoundingClientRect = () => ({ left: 0, top: 0, width: slots.length * 10, height: 150 });
  const tip = () => mounted.container.querySelector('.usage-ov-tip');
  const hover = (index, target = plot) => harness.act(() => harness.fireEvent(target, 'mousemove', { clientX: index * 10 + 5, clientY: 50 }));

  await hover(day10);
  let text = tip().textContent.replace(/\s+/g, ' ');
  assert.match(text, /2026-07-10 · Fri/);
  assert.match(text, /codex\$1\.00claude\$2\.00day total\$3\.00accumulated\$4\.00share of span75\.0%/);
  assert.match(text, /2 agentsalpha\$2\.00beta\$1\.00/, 'the day names its agents');
  assert.ok(mounted.container.querySelector('.usage-ov-dot'), 'a marker sits on the running total');
  assert.ok(mounted.container.querySelector('g.hovered'), 'the hovered day stands out');

  const codexBar = mounted.container.querySelector('g.hovered rect[data-provider="codex"]');
  await hover(day10, codexBar);
  const focusedRow = tip().querySelector('.usage-ov-tip-focused');
  assert.match(focusedRow.textContent, /codex/, 'the hovered slice is singled out');
  assert.match(focusedRow.querySelector('.cost-tip-sw').getAttribute('class'), /cost-seg-h\d/, 'and keeps its swatch');
  assert.doesNotMatch(focusedRow.getAttribute('class'), /cost-series-/,
    'no cost-series-* class, whose Costs swatch rule would blank the provider colour');
  const stacked = [...mounted.container.querySelectorAll('g.hovered rect.bar')]
    .sort((a, b) => Number(a.getAttribute('y')) - Number(b.getAttribute('y'))).map((bar) => bar.getAttribute('data-provider'));
  const listed = [...tip().querySelectorAll('.cost-tip-row .cost-tip-sw[class*="cost-seg-h"]')]
    .map((sw) => sw.parentElement.querySelector('.cost-tip-name').textContent);
  assert.deepEqual(listed, stacked, 'the breakdown reads top-down like the stack');
  assert.ok(codexBar.getAttribute('class').includes('focused'));

  await hover(slots.length - 1);
  text = tip().textContent.replace(/\s+/g, ' ');
  assert.match(text, /2026-07-31 · Fri · projection/);
  assert.match(text, /projected accumulated≈\$/);
  assert.match(text, /average over \d+ recorded day/);

  await harness.act(() => harness.fireEvent(plot, 'mouseleave'));
  assert.equal(tip(), null);

  await harness.act(() => harness.fireEvent(plot, 'focus'));
  assert.match(tip().textContent, /2026-07-10/, 'focus inspects the latest recorded day');
  await harness.act(() => harness.fireEvent(plot, 'keydown', { key: 'ArrowLeft' }));
  assert.match(tip().textContent, /2026-07-09/);
  assert.match(mounted.container.querySelector('.usage-ov-chart-status').textContent, /2026-07-09, \$1\.00 that day/);
  await harness.act(() => harness.fireEvent(plot, 'keydown', { key: 'Escape' }));
  assert.equal(tip(), null);

  const legend = mounted.container.querySelector('.usage-ov-legend .legend-provider:nth-child(2)');
  await harness.act(() => harness.fireEvent(legend, 'mouseenter'));
  const focused = [...mounted.container.querySelectorAll('rect.bar.focused')];
  assert.equal(focused.length, 1);
  assert.equal(focused[0].getAttribute('data-provider'), 'codex', 'a legend entry singles out its provider');
  await harness.act(() => harness.fireEvent(legend, 'mouseleave'));
  assert.equal(mounted.container.querySelectorAll('rect.bar.focused').length, 0);
  await mounted.unmount();
});

test('Overview quota sparkline reads samples, the forecast and the reset', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: true, cost_tab_visible: true });
  const { harness, state, quotaState, costsState } = ctx;
  const { sparkGeometry, sparkInspect } = await harness.importDashboardModule('js/usage-overview-charts.js');
  const series = quotaPayload().series[0];
  const at = (iso) => new Date(iso).getTime();
  const now = at('2026-07-24T00:00:00Z');
  const geometry = sparkGeometry(series.points, series.forecast, now);
  const minute = 60_000;
  assert.deepEqual(sparkInspect(series.points, geometry, at('2026-07-23T22:50:00Z'), minute),
    { kind: 'observed', at: at('2026-07-23T23:00:00Z'), pct: 40, nearReset: false });
  const forecast = sparkInspect(series.points, geometry, at('2026-07-24T00:45:00Z'), minute);
  assert.equal(forecast.kind, 'forecast');
  assert.equal(forecast.pct, 100, 'the forecast caps at the limit');
  assert.equal(sparkInspect(series.points, geometry, at('2026-07-24T00:15:00Z'), minute).pct, 85);
  assert.equal(sparkInspect(series.points, geometry, at('2026-07-24T03:00:00Z'), minute).nearReset, true);

  const mounted = await harness.mount(harness.html`<${ctx.hubIsland.UsageHubApp} state=${state}
    quotaState=${quotaState} costsState=${costsState} />`);
  const wrap = mounted.container.querySelector('.usage-ov-spark-wrap');
  wrap.getBoundingClientRect = () => ({ left: 0, top: 0, width: 240, height: 40 });
  const ratio = (iso) => (at(iso) - geometry.from) / geometry.span * 240;
  await harness.act(() => harness.fireEvent(wrap, 'mousemove', { clientX: ratio('2026-07-23T23:45:00Z'), clientY: 10 }));
  let tip = mounted.container.querySelector('.usage-ov-spark-tip');
  assert.match(tip.textContent, /Observed\s*70\.0%/);
  assert.ok(mounted.container.querySelector('.usage-ov-spark .guide'));
  await harness.act(() => harness.fireEvent(wrap, 'mousemove', { clientX: ratio('2026-07-24T00:15:00Z'), clientY: 10 }));
  tip = mounted.container.querySelector('.usage-ov-spark-tip');
  assert.match(tip.textContent, /Prediction\s*≈85%/);
  assert.match(tip.textContent, /30\.0%\/h recent pace/);
  assert.match(tip.textContent, /resets in 3h \(2h 45m after this\)/);
  await harness.act(() => harness.fireEvent(wrap, 'mouseleave'));
  assert.equal(mounted.container.querySelector('.usage-ov-spark-tip'), null);
  await mounted.unmount();
});

test('quota sparkline geometry spans the whole window and runs dry from the predicted limit to the reset', async (t) => {
  const harness = await createPreactHarness(t);
  const { sparkGeometry, sparkInspect } = await harness.importDashboardModule('js/usage-overview-charts.js');
  const at = (iso) => new Date(iso).getTime();
  const hour = 3_600_000;
  const week = 7 * 24 * hour;
  // The operator's weekly card: the tail of last week (to 55%), a reset, then
  // this week climbing to 62% with 3.5 days left and a pace that hits 100% in
  // 46h, so 1d 14h of the week runs without quota.
  const reset = '2026-12-10T12:00:00Z';
  const prev = '2026-12-03T12:00:00Z';
  const now = at(reset) - 84 * hour;
  const weekPoints = [
    { at: '2026-12-01T00:00:00Z', pct: 40, resets_at: prev }, { at: '2026-12-03T11:00:00Z', pct: 55, resets_at: prev },
    { at: '2026-12-03T13:00:00Z', pct: 1, resets_at: reset }, { at: '2026-12-05T00:00:00Z', pct: 20, resets_at: reset },
    { at: new Date(now).toISOString(), pct: 62, resets_at: reset },
  ];
  const hitsAt = now + 46 * hour;
  const weekly = {
    status: 'before_reset', reset_at: reset, hits_limit_at: new Date(hitsAt).toISOString(), rate_pct_per_hour: 38 / 46,
  };
  const g = sparkGeometry(weekPoints, weekly, now, week / 1000);
  assert.equal(g.from, at(reset) - week, 'the axis starts at the window start');
  assert.equal(g.to, at(reset), 'and ends at the reset, not at the predicted limit');
  assert.deepEqual(g.points.map((point) => point.pct), [1, 20, 62], 'last week\'s tail is not drawn');
  assert.ok(Math.abs(g.hit - hitsAt) < 1000, 'the forecast hits the limit at the predicted time');
  assert.equal(g.forecastEnd, g.hit);
  assert.equal(g.projected, 100);
  assert.deepEqual(g.dry, { from: g.hit, to: at(reset) }, 'then runs without quota until the reset');
  const tolerance = 60_000;
  const mid = sparkInspect(g.points, g, now + 23 * hour, tolerance);
  assert.equal(mid.kind, 'forecast');
  assert.equal(Math.round(mid.pct), 81, 'halfway to the limit the forecast is halfway up');
  assert.equal(sparkInspect(g.points, g, now + 70 * hour, tolerance).pct, 100, 'the dry stretch reads as the limit');

  // Without a window length the current window is the run of samples that
  // declare this reset.
  const noLength = sparkGeometry(weekPoints, weekly, now);
  assert.equal(noLength.from, at('2026-12-03T13:00:00Z'));
  assert.equal(noLength.to, at(reset));

  // A forecast that holds until the reset draws to the reset and never runs dry.
  const calm = sparkGeometry(weekPoints, {
    ...weekly, status: 'after_reset', rate_pct_per_hour: 0.2, hits_limit_at: new Date(now + 190 * hour).toISOString(),
  }, now, week / 1000);
  assert.equal(calm.hit, null);
  assert.equal(calm.dry, null);
  assert.equal(calm.forecastEnd, at(reset));
  assert.ok(Math.abs(calm.projected - (62 + 0.2 * 84)) < 1e-9);

  // A 5h window at its limit runs dry from its last sample.
  const fiveReset = '2026-12-07T15:00:00Z';
  const fivePoints = [{ at: '2026-12-07T11:00:00Z', pct: 50, resets_at: fiveReset }, { at: '2026-12-07T12:00:00Z', pct: 100, resets_at: fiveReset }];
  const full = sparkGeometry(fivePoints, { status: 'limit', reset_at: fiveReset }, at('2026-12-07T12:05:00Z'), 18000);
  assert.equal(full.from, at('2026-12-07T10:00:00Z'));
  assert.equal(full.projected, null);
  assert.deepEqual(full.dry, { from: at('2026-12-07T12:00:00Z'), to: at(fiveReset) });
  assert.equal(sparkInspect(full.points, full, at('2026-12-07T14:00:00Z'), tolerance).pct, 100);

  // No reset declared: first sample to the predicted limit, capped a week out.
  const open = sparkGeometry(fivePoints.map(({ at: when, pct }) => ({ at: when, pct: pct / 2 })),
    { status: 'projected', hits_limit_at: '2026-12-30T00:00:00Z', rate_pct_per_hour: 0.1 }, at('2026-12-07T12:05:00Z'));
  assert.equal(open.from, at('2026-12-07T11:00:00Z'));
  assert.equal(open.to, at('2026-12-07T12:05:00Z'), 'a limit more than a week out does not stretch the axis');

  // No reset and a limit inside the week: the axis ends on the server's
  // predicted limit and the marker sits exactly there, with nothing dry after.
  const nearHit = '2026-12-08T00:00:00Z';
  const soon = sparkGeometry(fivePoints.map(({ at: when, pct }) => ({ at: when, pct: pct / 2 })),
    { status: 'projected', hits_limit_at: nearHit, rate_pct_per_hour: 4 }, at('2026-12-07T12:05:00Z'));
  assert.equal(soon.to, at(nearHit));
  assert.equal(soon.hit, at(nearHit));
  assert.equal(soon.dry, null);
});

test('Overview spend chart: a click keeps reading the clicked day and leaving clears it', async (t) => {
  const ctx = await setup(t, { usage_tab_visible: true, cost_tab_visible: true });
  const { harness, state, quotaState, costsState } = ctx;
  const { spendSlots } = await harness.importDashboardModule('js/usage-overview-charts.js');
  const { slots } = spendSlots(costsState.view.value);
  const day9 = slots.findIndex((slot) => slot.day === '2026-07-09');
  const mounted = await harness.mount(harness.html`<${ctx.hubIsland.UsageHubApp} state=${state}
    quotaState=${quotaState} costsState=${costsState} />`);
  const plot = mounted.container.querySelector('.usage-ov-plot');
  plot.getBoundingClientRect = () => ({ left: 0, top: 0, width: slots.length * 10, height: 150 });
  await harness.act(() => harness.fireEvent(plot, 'mousemove', { clientX: day9 * 10 + 5, clientY: 50 }));
  await harness.act(() => harness.fireEvent(plot, 'mousedown'));
  await harness.act(() => harness.fireEvent(plot, 'focus'));
  assert.match(mounted.container.querySelector('.usage-ov-tip').textContent, /2026-07-09/);
  await harness.act(() => harness.fireEvent(plot, 'mouseleave'));
  assert.equal(mounted.container.querySelector('.usage-ov-tip'), null);
  await mounted.unmount();
});
