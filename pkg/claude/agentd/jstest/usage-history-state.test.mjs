import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

function fakePrefs(entries = []) {
  const values = new Map(entries);
  return {
    values,
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
    mergeItem: (key, patch) => {
      const merged = JSON.parse(values.get(key) || '{}');
      for (const [name, fields] of Object.entries(patch)) merged[name] = { ...merged[name], ...fields };
      values.set(key, JSON.stringify(merged));
    },
    refreshItem: async () => true,
  };
}

test('usage spans are stored per series with legacy globals as the default', async (t) => {
  const harness = await createPreactHarness(t);
  const { createUsageHistoryState } = await harness.importDashboardModule('js/usage-history-state.js');
  const prefs = fakePrefs([
    ['tclaude.dash.usage.historyHours', '720'],
    ['tclaude.dash.usage.lookaheadHours', '24'],
    ['tclaude.dash.usage.seriesSpans', JSON.stringify({ 'anthropic:seven_day': { hours: 24, lookaheadHours: 5 } })],
  ]);
  const state = createUsageHistoryState({ subview: harness.signals.signal('quota'),
    snapshot: harness.signals.signal({ usage_tab_visible: true }),
    activeTab: harness.signals.signal('usage'),
    prefs,
  });

  assert.deepEqual(state.view.value.spanFor('anthropic:seven_day'),
    { hours: 168, lookaheadHours: 168, algo: 'span', unit: 'percent' });
  assert.equal(state.initialize(), true);
  assert.equal(state.initialize(), false);
  assert.deepEqual(state.view.value.spanFor('anthropic:seven_day'),
    { hours: 24, lookaheadHours: 5, algo: 'span', unit: 'percent' }, 'a stored per-series entry wins');
  assert.deepEqual(state.view.value.spanFor('openai:five_hour'),
    { hours: 720, lookaheadHours: 24, algo: 'span', unit: 'percent' },
    'series without an entry fall back to the legacy global spans and the default algorithm');
  assert.equal(state.view.value.defaultHours, 720);
  assert.deepEqual(state.view.value.spanOverrides, { 'anthropic:seven_day': 24 },
    'only non-default history spans are sent as request overrides');

  assert.equal(state.setSeriesLookaheadHours('openai:five_hour', 5), true);
  assert.deepEqual(state.view.value.spanFor('openai:five_hour'), { hours: 720, lookaheadHours: 5, algo: 'span', unit: 'percent' });
  assert.deepEqual(state.view.value.spanOverrides, { 'anthropic:seven_day': 24 },
    'changing a lookahead never adds a history override');
  assert.equal(state.setSeriesHours('openai:five_hour', 2160), true);
  assert.deepEqual(state.view.value.spanOverrides, { 'anthropic:seven_day': 24, 'openai:five_hour': 2160 });
  assert.deepEqual(JSON.parse(prefs.values.get('tclaude.dash.usage.seriesSpans')), {
    'anthropic:seven_day': { hours: 24, lookaheadHours: 5 },
    'openai:five_hour': { hours: 2160, lookaheadHours: 5 },
  });

  assert.equal(state.setSeriesForecastAlgo('openai:five_hour', 'recent'), true);
  assert.deepEqual(state.view.value.spanFor('openai:five_hour'), { hours: 2160, lookaheadHours: 5, algo: 'recent', unit: 'percent' });
	assert.equal(state.setSeriesUnit('github:monthly', 'units'), true);
	assert.equal(state.view.value.spanFor('github:monthly').unit, 'units');
	assert.equal(state.setSeriesUnit('github:monthly', 'usd'), true);
	assert.equal(state.view.value.spanFor('github:monthly').unit, 'usd');
	assert.equal(state.setSeriesUnit('github:monthly', 'dollars'), false);
  assert.deepEqual(state.view.value.spanOverrides, { 'anthropic:seven_day': 24, 'openai:five_hour': 2160 },
    'the prediction algorithm is read from the payload the server already sent, never requested');
  assert.equal(state.setSeriesForecastAlgo('openai:five_hour', 'guesswork'), false, 'unknown algorithm rejected');
  assert.equal(state.setSeriesForecastAlgo('a:b:c', 'recent'), false, 'grammar-breaking key rejected');

  assert.equal(state.setSeriesHours('openai:five_hour', 12), false, 'unknown history span rejected');
  assert.equal(state.setSeriesLookaheadHours('openai:five_hour', 12), false, 'unknown lookahead rejected');
  assert.equal(state.setSeriesHours('', 24), false, 'empty series key rejected');
  assert.equal(state.setSeriesHours('a:b:c', 24), false, 'key breaking the server spans grammar rejected');
  assert.equal(state.setSeriesHours('a,b:c', 24), false, 'key with comma rejected');
  assert.equal(state.setDefaultHours(2160), true, 'activity-only history can widen the default request');
  assert.equal(state.view.value.defaultHours, 2160);
  assert.equal(prefs.values.get('tclaude.dash.usage.historyHours'), '2160');
  assert.equal(state.setDefaultHours(12), false, 'unknown activity-only history span rejected');
});

test('usage span store drops entries that would break the request grammar', async (t) => {
  const harness = await createPreactHarness(t);
  const { createUsageHistoryState } = await harness.importDashboardModule('js/usage-history-state.js');
  const stored = {
    'bad:extra:colon': { hours: 24 },
    'bad,comma:window': { hours: 24 },
    'openai:five_hour': { hours: 24 },
  };
  for (let i = 0; i < 150; i++) stored[`provider${i}:window`] = { hours: 24 };
  const prefs = fakePrefs([['tclaude.dash.usage.seriesSpans', JSON.stringify(stored)]]);
  const state = createUsageHistoryState({ subview: harness.signals.signal('quota'),
    snapshot: harness.signals.signal({ usage_tab_visible: true }),
    activeTab: harness.signals.signal('usage'),
    prefs,
  });
  state.initialize();
  const overrides = state.view.value.spanOverrides;
  assert.equal(overrides['bad:extra:colon'], undefined, 'grammar-breaking key dropped on load');
  assert.equal(overrides['bad,comma:window'], undefined, 'comma key dropped on load');
  assert.equal(overrides['openai:five_hour'], 24, 'valid entry survives');
  assert.ok(Object.keys(overrides).length <= 100, 'entry count capped below the server override limit');
});

test('a choice saves its own field, and another device\'s choices are taken over on refresh', async (t) => {
  const harness = await createPreactHarness(t);
  const { createUsageHistoryState } = await harness.importDashboardModule('js/usage-history-state.js');
  const key = 'tclaude.dash.usage.seriesSpans';
  const prefs = fakePrefs([[key, JSON.stringify({ 'anthropic:seven_day': { hours: 168, algo: 'span' } })]]);
  const state = createUsageHistoryState({ subview: harness.signals.signal('quota'),
    snapshot: harness.signals.signal({ usage_tab_visible: true }), activeTab: harness.signals.signal('usage'), prefs });
  state.initialize();
  // The desktop changes the range and another window; this page is stale.
  prefs.values.set(key, JSON.stringify({ 'anthropic:seven_day': { hours: 24, algo: 'span', unit: 'usd' }, 'openai:five_hour': { algo: 'fit' } }));
  assert.equal(state.setSeriesForecastAlgo('anthropic:seven_day', 'recent'), true);
  assert.deepEqual(JSON.parse(prefs.values.get(key)), {
    'anthropic:seven_day': { hours: 24, algo: 'recent', unit: 'usd' }, 'openai:five_hour': { algo: 'fit' },
  }, 'the stale page changed only its own field');
  assert.equal(await state.refreshSpans(), true, 'a new history range asks for a new payload');
  assert.equal(state.view.value.spanFor('anthropic:seven_day').hours, 24);
  assert.equal(state.view.value.spanFor('openai:five_hour').algo, 'fit');
  prefs.values.set(key, JSON.stringify({ 'anthropic:seven_day': { hours: 24, algo: 'fit' } }));
  assert.equal(await state.refreshSpans(), false, 'another prediction reads the payload at hand');
  assert.equal(state.view.value.spanFor('anthropic:seven_day').algo, 'fit');
});

test('usage span store tolerates corrupt persisted JSON', async (t) => {
  const harness = await createPreactHarness(t);
  const { createUsageHistoryState } = await harness.importDashboardModule('js/usage-history-state.js');
  const prefs = fakePrefs([
    ['tclaude.dash.usage.seriesSpans', '{not json'],
  ]);
  const state = createUsageHistoryState({ subview: harness.signals.signal('quota'),
    snapshot: harness.signals.signal({ usage_tab_visible: true }),
    activeTab: harness.signals.signal('usage'),
    prefs,
  });
  state.initialize();
  assert.deepEqual(state.view.value.spanFor('anthropic:seven_day'),
    { hours: 168, lookaheadHours: 168, algo: 'span', unit: 'percent' });
  assert.deepEqual(state.view.value.spanOverrides, {});
});

test('a monthly allowance defaults to 30 days; a span picked for it is still sent', async (t) => {
  const harness = await createPreactHarness(t);
  const { seriesDefaultHours } = await harness.importDashboardModule('js/usage-history-state.js');
  assert.equal(seriesDefaultHours('github:monthly', 168), 720);
  assert.equal(seriesDefaultHours('github:monthly', 2160), 2160, 'a longer default stays');
  assert.equal(seriesDefaultHours('anthropic:seven_day', 168), 168);
});
