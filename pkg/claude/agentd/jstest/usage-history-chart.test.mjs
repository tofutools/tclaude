import test from 'node:test';
import assert from 'node:assert/strict';
import { assertAbsent } from './assertions.mjs';
import { createPreactHarness } from './preact-harness.mjs';

test('usage chart renders even time ticks and unified immediate tooltips', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart } = await harness.importDashboardModule('js/usage-history-chart.js');
  const now = Date.UTC(2026, 6, 18, 12);
  const day = 24 * 60 * 60_000;
  const series = {
    provider: 'openai',
    window_name: 'seven_day',
    duration_seconds: 7 * 24 * 60 * 60,
    points: [
      {
        at: new Date(now - 2 * 60 * 60_000).toISOString(), pct: 10, source: 'codex-cli',
        resets_at: new Date(now + 2 * day).toISOString(),
      },
      {
        at: new Date(now).toISOString(), pct: 12.5, source: 'codex-cli',
        resets_at: new Date(now + 7 * day).toISOString(),
      },
    ],
    resets: [
      { at: new Date(now - 3 * day).toISOString(), pct: 2 },
      { at: new Date(now - day).toISOString(), pct: 3.5 },
    ],
    forecast: {
      status: 'before_reset',
      rate_pct_per_hour: 87.5 / 24,
      hits_limit_at: new Date(now + day).toISOString(),
      reset_at: new Date(now + 7 * day).toISOString(),
    },
  };

  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series,
    from: new Date(now - 7 * day).toISOString(),
    generatedAt: new Date(now).toISOString(),
    lookaheadHours: 168,
  }));

  const ticks = [...view.container.querySelectorAll('.usage-x-tick line')];
  assert.equal(ticks.length, 5);
  assert.deepEqual(ticks.map((line) => Number(line.getAttribute('x1'))), [42, 207, 372, 537, 702]);
  const chart = view.container.querySelector('svg');
  assert.equal(chart.getAttribute('role'), 'group');

  const points = [...view.container.querySelectorAll('.usage-point-hit-target')];
  assert.equal(points.filter((item) => item.getAttribute('tabIndex') === '0').length, 1,
    'only the latest sample is in sequential keyboard navigation');
  assert.ok(points.every((item) => item.getAttribute('r') === '8'), 'samples have a generous hover target');
  const hitTargets = [...chart.querySelectorAll('.usage-forecast-hit-target, .usage-marker-hit-target, .usage-point-hit-target')];
  const hoverSurface = chart.querySelector('.usage-chart-hover-surface');
  const chartNodes = [...chart.querySelectorAll('*')];
  assert.ok(hitTargets.every((item) => chartNodes.indexOf(item) < chartNodes.indexOf(hoverSurface)),
    'one interaction surface renders above every object-specific keyboard target');
  const point = points[points.length - 1];
  assert.match(point.getAttribute('aria-label'), /Codex · 7 day window; 12\.5%/);
  assert.match(point.getAttribute('aria-label'), /7d before reset/,
    'screen-reader text includes the point-specific reset timing');
  assert.doesNotMatch(point.getAttribute('aria-label'), /source|codex-cli/i);
  chart.getBoundingClientRect = () => ({ left: 0, top: 0, width: 720, height: 210 });
  const firstPoint = points[0];
  await harness.act(() => harness.fireEvent(hoverSurface, 'mouseenter', {
    clientX: Number(firstPoint.getAttribute('cx')),
    clientY: Number(firstPoint.getAttribute('cy')),
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.observed').textContent,
    /Codex · 7 day window.*10\.0%.*2d 2h before reset/s,
    'the chart selects the sample nearest the pointer');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(point.getAttribute('cx')),
    clientY: Number(point.getAttribute('cy')),
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.observed').textContent,
    /Codex · 7 day window.*12\.5%.*7d before reset/s,
    'a sample wins an exact-distance tie with the now line');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(point.getAttribute('cx')),
    clientY: Number(point.getAttribute('cy')) - 3,
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.observed').textContent, /Sample.*12\.5%/s,
    'a sample gets a small priority margin when a dashed line is slightly closer');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(point.getAttribute('cx')),
    clientY: Number(point.getAttribute('cy')) - 5,
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.now').textContent, /Now/,
    'the now line wins when it is closer than a sample regardless of render order');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(point.getAttribute('cx')) + 6,
    clientY: Number(point.getAttribute('cy')) - Math.sqrt(45),
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip').getAttribute('class'), /\b(now|forecast)\b/,
    'an out-of-range preferred sample cannot suppress an in-range dashed line');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mouseleave'));

  const keyboardPoints = [...view.container.querySelectorAll('.usage-point-hit-target')];
  const keyboardPoint = keyboardPoints[keyboardPoints.length - 1];
  let focusedPrevious = false;
  keyboardPoints[0].addEventListener('focus', () => { focusedPrevious = true; });
  await harness.act(() => harness.fireEvent(keyboardPoint, 'keydown', { key: 'ArrowLeft' }));
  assert.equal(focusedPrevious, true, 'left arrow moves toward the previous sample');
  const movedPoints = [...view.container.querySelectorAll('.usage-point-hit-target')];
  assert.deepEqual(movedPoints.map((item) => item.getAttribute('tabIndex')), ['0', '-1'],
    'roving tab stop follows the arrow-key selection');
  assert.match(view.container.querySelector('.usage-chart-tooltip.observed').textContent,
    /10\.0%.*2d 2h before reset/s, 'historical sample uses its own reported reset boundary');
  await harness.act(() => harness.fireEvent(keyboardPoints[0], 'blur'));

  const reset = view.container.querySelector('.usage-scheduled-reset');
  assert.ok(reset, 'upcoming reset inside lookahead is rendered');
  const resetTarget = reset.querySelector('.usage-marker-hit-target');
  assert.match(resetTarget.getAttribute('aria-label'), /Next reset; Codex · 7 day window/);
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(resetTarget.getAttribute('x1')), clientY: 100,
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.reset').textContent,
    /Next reset.*Codex · 7 day window.*7d remaining/s);
  await harness.act(() => harness.fireEvent(hoverSurface, 'mouseleave'));

  const detectedResetTargets = [...view.container.querySelectorAll('.usage-reset-mark .usage-marker-hit-target')];
  assert.deepEqual(detectedResetTargets.map((item) => item.getAttribute('tabIndex')), ['-1', '0'],
    'detected resets expose one roving tab stop');
  const detectedResetTarget = detectedResetTargets[detectedResetTargets.length - 1];
  assert.match(detectedResetTarget.getAttribute('aria-label'), /new post-reset baseline 3\.5%/);
  await harness.act(() => harness.fireEvent(detectedResetTarget, 'focus'));
  assert.match(view.container.querySelector('.usage-chart-tooltip.reset').textContent,
    /Last reset.*New post-reset baseline: 3\.5%.*1d ago/s);
  await harness.act(() => harness.fireEvent(detectedResetTarget, 'blur'));

  const resetKeyboardTargets = [...view.container.querySelectorAll('.usage-reset-mark .usage-marker-hit-target')];
  let focusedPreviousReset = false;
  resetKeyboardTargets[0].addEventListener('focus', () => { focusedPreviousReset = true; });
  await harness.act(() => harness.fireEvent(resetKeyboardTargets[1], 'keydown', { key: 'ArrowLeft' }));
  assert.equal(focusedPreviousReset, true, 'left arrow moves toward the previous detected reset');
  assert.deepEqual(
    [...view.container.querySelectorAll('.usage-reset-mark .usage-marker-hit-target')]
      .map((item) => item.getAttribute('tabIndex')),
    ['0', '-1'],
  );
  assert.match(view.container.querySelector('.usage-chart-tooltip.reset').textContent, /Previous reset/);
  await harness.act(() => harness.fireEvent(resetKeyboardTargets[0], 'blur'));

  const nowTarget = view.container.querySelector('.usage-now-mark .usage-marker-hit-target');
  // LinkeDOM has no layout: give the frame the chart's 720x210 box so the
  // HTML tooltip has room to move.
  const frame = view.container.querySelector('.usage-chart-frame');
  frame.getBoundingClientRect = () => ({ left: 0, top: 0, width: 720, height: 210 });
  Object.defineProperty(frame, 'clientWidth', { value: 720 });
  Object.defineProperty(frame, 'clientHeight', { value: 210 });
  assertAbsent(view.container.querySelector('.usage-now-mark text'), 'now is labelled by its tooltip only');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(nowTarget.getAttribute('x1')), clientY: 50,
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.now').textContent,
    /Now.*Quota resets in 7d/s);
  const firstNowPosition = view.container.querySelector('.usage-chart-tooltip.now').getAttribute('style');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(nowTarget.getAttribute('x1')), clientY: 100,
  }));
  const secondNowPosition = view.container.querySelector('.usage-chart-tooltip.now').getAttribute('style');
  assert.notEqual(secondNowPosition, firstNowPosition,
    'a vertical marker tooltip follows the cursor along the dashed line');
  await harness.act(() => harness.fireEvent(hoverSurface, 'mouseleave'));

  const forecastTarget = view.container.querySelector('.usage-forecast-hit-target');
  assert.equal(forecastTarget.getAttribute('role'), 'img');
  assert.match(forecastTarget.getAttribute('aria-label'), /100\.0%.*6d before reset/);
  await harness.act(() => harness.fireEvent(hoverSurface, 'mousemove', {
    clientX: Number(forecastTarget.getAttribute('x2')),
    clientY: Number(forecastTarget.getAttribute('y2')),
  }));
  assert.match(view.container.querySelector('.usage-chart-tooltip.forecast').textContent, /Prediction.*100\.0%.*6d before reset/s);
  await harness.act(() => harness.fireEvent(hoverSurface, 'mouseleave'));
  assertAbsent(view.container.querySelector('.usage-chart-tooltip'));

  await view.rerender(harness.preact.h(UsageHistoryChart, {
    series,
    from: new Date(now - 7 * day).toISOString(),
    generatedAt: new Date(now).toISOString(),
    lookaheadHours: 5,
  }));
  assertAbsent(view.container.querySelector('.usage-scheduled-reset'), 'a reset beyond the chosen lookahead is not clamped onto the chart edge');
  assert.match(view.container.querySelector('.usage-forecast-hit-target').getAttribute('aria-label'), /30\.7%/);

  await view.unmount();
});

test('resetless usage charts omit blank tooltip rows and aria separators', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart } = await harness.importDashboardModule('js/usage-history-chart.js');
  const now = Date.UTC(2026, 6, 18, 12);
  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series: {
      provider: 'github', window_name: 'monthly',
      points: [{ at: new Date(now - 60 * 60_000).toISOString(), pct: 7 }],
      resets: [],
      forecast: {
        status: 'projected', rate_pct_per_hour: 1,
        hits_limit_at: new Date(now + 93 * 60 * 60_000).toISOString(),
      },
    },
    from: new Date(now - 24 * 60 * 60_000).toISOString(),
    generatedAt: new Date(now).toISOString(),
    lookaheadHours: 24,
  }));

  for (const target of view.container.querySelectorAll(
    '.usage-forecast-hit-target, .usage-now-mark .usage-marker-hit-target, .usage-point-hit-target',
  )) {
    const label = target.getAttribute('aria-label');
    assert.doesNotMatch(label, /;\s*;/, 'missing reset clause leaves no doubled separator');
    assert.doesNotMatch(label, /;\s*$/, 'missing reset clause leaves no trailing separator');
  }
  const forecast = view.container.querySelector('.usage-forecast-hit-target');
  await harness.act(() => harness.fireEvent(forecast, 'focus'));
  const tooltip = view.container.querySelector('.usage-chart-tooltip.forecast');
  assert.equal(tooltip.children.length, 3, 'title plus two real lines, with no blank reset row');
  assert.doesNotMatch(tooltip.textContent, /reset|unknown/i);
  await view.unmount();
});

test('Copilot usage chart switches its scale and accessible values to AIC', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart } = await harness.importDashboardModule('js/usage-history-chart.js');
  const now = Date.UTC(2026, 8, 8, 12);
  const series = {
    provider: 'github', window_name: 'monthly',
    points: [
      { at: new Date(now - 3600000).toISOString(), pct: 25 },
      { at: new Date(now).toISOString(), pct: 38, used_units: 190, limit_units: 500 },
      { at: new Date(now + 3600000).toISOString(), pct: 10, used_units: 100, limit_units: 1000, excluded: true },
    ],
    resets: [{ at: new Date(now - 2 * 3600000).toISOString(), pct: 10, used_units: 30, limit_units: 300 }],
    forecast: { status: 'flat', rate_pct_per_hour: 0 },
  };
  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series, from: new Date(now - 86400000).toISOString(), generatedAt: new Date(now).toISOString(),
    unit: 'units',
  }));
  assert.match(view.container.querySelector('svg').getAttribute('aria-label'), /AIC/);
  assert.deepEqual([...view.container.querySelectorAll('.usage-grid text')].map((node) => node.textContent), ['0', '500', '1,000']);
  assert.match(view.container.querySelectorAll('.usage-point-hit-target')[0].getAttribute('aria-label'), /125 AIC/,
    'pre-migration percent-only samples are converted with the latest allowance');
  assert.match(view.container.querySelectorAll('.usage-point-hit-target')[1].getAttribute('aria-label'), /190 AIC/);
  assert.match(view.container.querySelector('.usage-reset-mark .usage-marker-hit-target').getAttribute('aria-label'), /30 AIC/,
    'reset markers retain the allowance active when the reset was observed');
  await view.unmount();
});

test('Copilot usage chart in dollars plots the AIC series at one cent each', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart } = await harness.importDashboardModule('js/usage-history-chart.js');
  const now = Date.UTC(2026, 8, 8, 12);
  const series = {
    provider: 'github', window_name: 'monthly',
    points: [
      { at: new Date(now - 3600000).toISOString(), pct: 20, used_units: 100, limit_units: 500 },
      { at: new Date(now).toISOString(), pct: 38, used_units: 190, limit_units: 500 },
    ],
    resets: [],
    forecast: { status: 'flat', rate_pct_per_hour: 0 },
  };
  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series, from: new Date(now - 86400000).toISOString(), generatedAt: new Date(now).toISOString(), unit: 'usd',
  }));
  assert.match(view.container.querySelector('svg').getAttribute('aria-label'), /dollars/);
  assert.deepEqual([...view.container.querySelectorAll('.usage-grid text')].map((node) => node.textContent), ['$0', '$2.50', '$5']);
  assert.match(view.container.querySelectorAll('.usage-point-hit-target')[1].getAttribute('aria-label'), /\$1\.90/);
  await view.unmount();
});

// The SVG is a fixed 720x210 viewBox scaled to the card, so anything drawn in
// it scales with the card: the tooltip used to be 8px text on a 2-up row and
// 14px on a wide single card. It is HTML beside the SVG now, sized in CSS px.
test('usage chart tooltip is HTML over the chart, not scaled SVG inside it', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart, placeChartTooltip } = await harness.importDashboardModule('js/usage-history-chart.js');
  const now = Date.UTC(2026, 6, 18, 12);
  const series = {
    provider: 'anthropic', window_name: 'seven_day',
    points: [
      { at: new Date(now - 7200000).toISOString(), pct: 10 },
      { at: new Date(now).toISOString(), pct: 30 },
    ],
    resets: [],
    forecast: { status: 'flat', rate_pct_per_hour: 0 },
  };
  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series, from: new Date(now - 86400000).toISOString(), generatedAt: new Date(now).toISOString(),
  }));
  const point = [...view.container.querySelectorAll('.usage-point-hit-target')].at(-1);
  await harness.act(() => harness.fireEvent(point, 'focus'));
  const tip = view.container.querySelector('.usage-chart-tooltip');
  assert.ok(tip, 'focusing a sample opens its tooltip');
  assert.equal(tip.tagName, 'DIV');
  assert.equal(tip.closest('svg'), null, 'the tooltip is not drawn inside the scaled SVG');
  assert.equal(tip.parentElement, view.container.querySelector('.usage-chart-frame'),
    'it is positioned within the chart frame that also holds the SVG');
  assert.equal(tip.getAttribute('aria-hidden'), 'true', 'the mark\'s aria-label already carries its text');
  assert.match(tip.querySelector('.usage-tooltip-title').textContent, /Sample/);
  assertAbsent(view.container.querySelector('svg text tspan'), 'no SVG tooltip text remains');
  await view.unmount();

  const frame = { width: 600, height: 200 };
  const tipSize = { width: 200, height: 60 };
  assert.deepEqual(placeChartTooltip({ x: 100, y: 120 }, tipSize, frame), { left: 110, top: 50 },
    'left half: to the right of the mark, above it');
  assert.deepEqual(placeChartTooltip({ x: 500, y: 120 }, tipSize, frame), { left: 290, top: 50 },
    'right half: to the left of the mark');
  assert.deepEqual(placeChartTooltip({ x: 100, y: 20 }, tipSize, frame), { left: 110, top: 30 },
    'below the mark when above would leave the frame');
  assert.deepEqual(placeChartTooltip({ x: 100, y: 195 }, tipSize, { width: 250, height: 200 }), { left: 50, top: 125 },
    'clamped inside a frame narrower than mark + tooltip');
});

// Same scaling problem for the axis ticks: the chart is drawn at its frame's
// measured width, so the viewBox is 1:1 with CSS pixels and the 10px tick
// text renders at 10px on a 639px 2-up card as on an 1122px single card.
test('usage chart draws at its measured width, so tick text is not scaled', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart, usageChartSize } = await harness.importDashboardModule('js/usage-history-chart.js');
  assert.deepEqual(usageChartSize(0), { W: 720, H: 210 }, 'unmeasured: the base size');
  assert.deepEqual(usageChartSize(639), { W: 639, H: 186 }, 'keeps the 720:210 proportion');
  assert.deepEqual(usageChartSize(1122), { W: 1122, H: 327 });
  assert.deepEqual(usageChartSize(400), { W: 400, H: 180 }, 'height floored at the CSS min-height');
  assert.deepEqual(usageChartSize(100), { W: 320, H: 180 }, 'width floored');

  const now = Date.UTC(2026, 6, 18, 12);
  const series = {
    provider: 'anthropic', window_name: 'seven_day',
    points: [
      { at: new Date(now - 7200000).toISOString(), pct: 10 },
      { at: new Date(now).toISOString(), pct: 30 },
    ],
    resets: [],
    forecast: { status: 'flat', rate_pct_per_hour: 0 },
  };
  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series, from: new Date(now - 86400000).toISOString(), generatedAt: new Date(now).toISOString(),
  }));
  const frame = view.container.querySelector('.usage-chart-frame');
  Object.defineProperty(frame, 'clientWidth', { configurable: true, value: 639 });
  await harness.act(() => window.dispatchEvent(new Event('resize')));
  const svg = view.container.querySelector('svg.usage-line-chart');
  assert.equal(svg.getAttribute('viewBox'), '0 0 639 186', 'one viewBox unit per CSS pixel');
  const gridLine = view.container.querySelector('.usage-grid line');
  assert.equal(Number(gridLine.getAttribute('x2')), 639 - 18, 'the plot stretches to the measured width');
  assert.equal(view.container.querySelectorAll('.usage-x-tick').length, 5, 'a 2-up desktop card keeps five ticks');
  Object.defineProperty(frame, 'clientWidth', { configurable: true, value: 330 });
  await harness.act(() => window.dispatchEvent(new Event('resize')));
  assert.equal(view.container.querySelectorAll('.usage-x-tick').length, 2,
    'a narrow chart gets fewer ticks instead of overlapping 10px labels');
  await view.unmount();
});

test('an ignored reset is dimmed, splits nothing, and toggles from the chart', async (t) => {
  const harness = await createPreactHarness(t);
  const { UsageHistoryChart } = await harness.importDashboardModule('js/usage-history-chart.js');
  const now = Date.UTC(2026, 6, 18, 12);
  const hour = 60 * 60_000;
  const at = (offset) => new Date(now + offset).toISOString();
  const series = {
    provider: 'anthropic', window_name: 'seven_day', duration_seconds: 7 * 24 * 3600,
    points: [
      { at: at(-6 * hour), pct: 10 }, { at: at(-5 * hour), pct: 2 },
      { at: at(-3 * hour), pct: 14 }, { at: at(-2 * hour), pct: 16 }, { at: at(0), pct: 18 },
    ],
    resets: [
      { at: at(-5 * hour), pct: 2 },
      { at: at(-3 * hour), pct: 14, ignored: true, ignored_at: at(-3 * hour) },
    ],
    forecast: { status: 'insufficient' },
  };
  const toggled = [];
  const view = await harness.mount(harness.preact.h(UsageHistoryChart, {
    series, from: at(-24 * hour), generatedAt: at(0), lookaheadHours: 5,
    onToggleReset: (reset) => toggled.push(reset),
  }));
  assert.equal(view.container.querySelectorAll('.usage-observed-line').length, 2,
    'only the real reset splits the observed line');
  const marks = [...view.container.querySelectorAll('.usage-reset-mark')];
  assert.deepEqual(marks.map((mark) => mark.getAttribute('class')), ['usage-reset-mark', 'usage-reset-mark ignored']);
  const [realTarget, ignoredTarget] = marks.map((mark) => mark.querySelector('.usage-marker-hit-target'));
  assert.equal(ignoredTarget.getAttribute('role'), 'button');
  assert.equal(ignoredTarget.getAttribute('aria-pressed'), 'true');
  assert.match(ignoredTarget.getAttribute('aria-label'), /^Ignored reset;.*ignored as false.*restore this reset/);
  assert.match(realTarget.getAttribute('aria-label'), /^Last reset;.*ignore this reset as false/,
    'the last reset that took effect is the last reset');

  await harness.act(() => harness.fireEvent(ignoredTarget, 'focus'));
  assert.match(view.container.querySelector('.usage-chart-tooltip.excluded').textContent,
    /Ignored reset.*Click the line to restore this reset/s);
  await harness.act(() => harness.fireEvent(ignoredTarget, 'keydown', { key: 'Enter' }));
  assert.equal(toggled.length, 1);
  assert.equal(toggled[0].ignored, true);

  const hoverSurface = view.container.querySelector('.usage-chart-hover-surface');
  const svg = view.container.querySelector('svg');
  const [, , W, H] = svg.getAttribute('viewBox').split(' ').map(Number);
  svg.getBoundingClientRect = () => ({ left: 0, top: 0, width: W, height: H });
  await harness.act(() => harness.fireEvent(hoverSurface, 'click', {
    clientX: Number(realTarget.getAttribute('x1')), clientY: 20,
  }));
  assert.equal(toggled.length, 2, 'clicking on a reset line away from any point toggles that reset');
  assert.equal(toggled[1].at, series.resets[0].at);
  await view.unmount();
});
