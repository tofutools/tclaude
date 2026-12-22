import { batch, computed, signal } from '@preact/signals';
import { dashboardState } from './snapshot-store.js';
import { dashPrefs } from './prefs.js';
import { usageHubState } from './usage-hub-state.js';
import { USAGE_DEFAULT_FORECAST_ALGO, USAGE_FORECAST_ALGOS, usageSeriesSort } from './usage-history-model.js';

// Per-series (provider × quota window) spans live under one JSON pref key.
// The legacy global keys seed the default span so an operator's last global
// choice carries over to series without an explicit per-series entry.
const SERIES_SPANS_KEY = 'tclaude.dash.usage.seriesSpans';
const LEGACY_HISTORY_HOURS_KEY = 'tclaude.dash.usage.historyHours';
const LEGACY_LOOKAHEAD_HOURS_KEY = 'tclaude.dash.usage.lookaheadHours';
const HISTORY_HOURS = [24, 168, 720, 2160];
const LOOKAHEAD_HOURS = [5, 24, 168, 720];
const DEFAULT_HISTORY_HOURS = 168;
const DEFAULT_LOOKAHEAD_HOURS = 168;
const FORECAST_ALGOS = USAGE_FORECAST_ALGOS.map((algo) => algo.id);

// A monthly allowance (Copilot's) defaults to 30 days, as the server does
// for a series the request names no span for (usageMonthlyDefaultSpan in
// usage_history.go): a week of a month hides how the month went.
const MONTHLY_DEFAULT_HOURS = 720;
export function seriesDefaultHours(key, fallbackHours) {
  return String(key).endsWith(':monthly') ? Math.max(fallbackHours, MONTHLY_DEFAULT_HOURS) : fallbackHours;
}

function errorMessage(error) { return String(error?.message || error); }

// A key must match the server's spans grammar (provider:window, both
// colon/comma-free) and the entry count stays under the server's override
// cap — otherwise one poisoned persisted entry would make every
// /api/usage-history request 400 until the preference is cleared by hand.
const SERIES_KEY_PATTERN = /^[^:,]+:[^:,]+$/;
const MAX_SERIES_SPAN_ENTRIES = 100;

function parseStoredSpans(raw) {
  if (!raw) return {};
  try {
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    const out = {};
    for (const [key, value] of Object.entries(parsed)) {
      if (!SERIES_KEY_PATTERN.test(key)) continue;
      if (Object.keys(out).length >= MAX_SERIES_SPAN_ENTRIES) break;
      const entry = {};
      if (HISTORY_HOURS.includes(Number(value?.hours))) entry.hours = Number(value.hours);
      if (LOOKAHEAD_HOURS.includes(Number(value?.lookaheadHours))) entry.lookaheadHours = Number(value.lookaheadHours);
      if (FORECAST_ALGOS.includes(value?.algo)) entry.algo = value.algo;
      if (['percent', 'units', 'usd'].includes(value?.unit)) entry.unit = value.unit;
      if (Object.keys(entry).length) out[key] = entry;
    }
    return out;
  } catch {
    return {};
  }
}

export function createUsageHistoryState({
  snapshot = dashboardState.snapshot,
  activeTab = dashboardState.activeTab,
  // Quota is the Usage tab's quota subtab; the hub owns which view is up.
  subview = usageHubState.subview,
  prefs = dashPrefs,
} = {}) {
  const seriesSpans = signal({});
  const defaultSpan = signal({
    hours: DEFAULT_HISTORY_HOURS, lookaheadHours: DEFAULT_LOOKAHEAD_HOURS, algo: USAGE_DEFAULT_FORECAST_ALGO,
  });
  const payload = signal(null);
  const request = signal({ phase: 'idle', requestId: 0, hasLoaded: false, error: null });
  let initialized = false;
  const spanFor = (spans, fallback, key) => ({
    hours: spans[key]?.hours ?? seriesDefaultHours(key, fallback.hours),
    lookaheadHours: spans[key]?.lookaheadHours ?? fallback.lookaheadHours,
    algo: spans[key]?.algo ?? fallback.algo,
    unit: spans[key]?.unit ?? 'percent',
  });
  const view = computed(() => {
    const snap = snapshot.value;
    const spans = seriesSpans.value;
    const fallback = defaultSpan.value;
    return {
      defaultHours: fallback.hours,
      payload: payload.value,
      series: [...(payload.value?.series || [])].sort(usageSeriesSort),
      spanFor: (key) => spanFor(spans, fallback, key),
      spanOverrides: Object.fromEntries(Object.entries(spans)
        .filter(([key, entry]) => entry.hours !== undefined && entry.hours !== seriesDefaultHours(key, fallback.hours))
        .map(([key, entry]) => [key, entry.hours])),
      request: request.value,
      // active: the Quota view is on screen. polling: its payload must stay
      // fresh, which the Usage Overview also needs while it is up.
      active: activeTab.value === 'usage' && subview.value === 'quota',
      polling: activeTab.value === 'usage' && (subview.value === 'quota' || subview.value === 'overview'),
      activeTab: activeTab.value,
      snapshotLoaded: snap !== null,
      visible: !!snap?.usage_tab_visible,
    };
  });
  function initialize() {
    if (initialized) return false;
    initialized = true;
    const legacyHours = Number(prefs.getItem(LEGACY_HISTORY_HOURS_KEY));
    const legacyLookahead = Number(prefs.getItem(LEGACY_LOOKAHEAD_HOURS_KEY));
    batch(() => {
      defaultSpan.value = {
        ...defaultSpan.value,
        hours: HISTORY_HOURS.includes(legacyHours) ? legacyHours : DEFAULT_HISTORY_HOURS,
        lookaheadHours: LOOKAHEAD_HOURS.includes(legacyLookahead) ? legacyLookahead : DEFAULT_LOOKAHEAD_HOURS,
      };
      seriesSpans.value = parseStoredSpans(prefs.getItem(SERIES_SPANS_KEY));
    });
    return true;
  }
  // Every device shares the one pref, so a change saves its own field only: a
  // page with an old copy must not put its other choices over newer ones.
  function persistSpan(key, patch) {
    seriesSpans.value = { ...seriesSpans.value, [key]: { ...seriesSpans.value[key], ...patch } };
    prefs.mergeItem(SERIES_SPANS_KEY, { [key]: patch });
  }
  // refreshSpans takes over the choices another device saved. It resolves
  // true when a history range changed, which needs a new payload; the other
  // choices only re-read the one at hand.
  async function refreshSpans() {
    if (!initialized || !(await prefs.refreshItem(SERIES_SPANS_KEY))) return false;
    const before = JSON.stringify(view.value.spanOverrides);
    seriesSpans.value = parseStoredSpans(prefs.getItem(SERIES_SPANS_KEY));
    return JSON.stringify(view.value.spanOverrides) !== before;
  }
  function setSeriesHours(key, value) {
    const parsed = Number(value);
    if (typeof key !== 'string' || !SERIES_KEY_PATTERN.test(key) || !HISTORY_HOURS.includes(parsed)) return false;
    persistSpan(key, { hours: parsed });
    return true;
  }
  // The prediction algorithm is a pure reading of the payload the server
  // already sent — every algorithm rides on every response — so unlike the
  // history span it never triggers a reload.
  function setSeriesForecastAlgo(key, value) {
    if (typeof key !== 'string' || !SERIES_KEY_PATTERN.test(key) || !FORECAST_ALGOS.includes(value)) return false;
    persistSpan(key, { algo: value });
    return true;
  }
  function setSeriesLookaheadHours(key, value) {
    const parsed = Number(value);
    if (typeof key !== 'string' || !SERIES_KEY_PATTERN.test(key) || !LOOKAHEAD_HOURS.includes(parsed)) return false;
    persistSpan(key, { lookaheadHours: parsed });
    return true;
  }
  function setSeriesUnit(key, value) {
    if (typeof key !== 'string' || !SERIES_KEY_PATTERN.test(key) || !['percent', 'units', 'usd'].includes(value)) return false;
    persistSpan(key, { unit: value });
    return true;
  }
  function setDefaultHours(value) {
    const parsed = Number(value);
    if (!HISTORY_HOURS.includes(parsed)) return false;
    defaultSpan.value = { ...defaultSpan.value, hours: parsed };
    prefs.setItem(LEGACY_HISTORY_HOURS_KEY, String(parsed));
    return true;
  }
  function beginRequest(requestId) { request.value = { ...request.value, phase: 'loading', requestId, error: null }; }
  function commitRequest(requestId, data) {
    if (request.value.requestId !== requestId) return false;
    batch(() => {
      payload.value = data;
      request.value = { phase: 'ready', requestId, hasLoaded: true, error: null };
    });
    return true;
  }
  function failRequest(requestId, error) {
    if (request.value.requestId !== requestId) return false;
    payload.value = null;
    request.value = { phase: 'error', requestId, hasLoaded: false, error: errorMessage(error) };
    return true;
  }
  function failMutation(error) {
    request.value = {
      ...request.value, phase: 'error', hasLoaded: payload.value !== null, error: errorMessage(error),
    };
  }
  return Object.freeze({
    seriesSpans, defaultSpan, payload, request, view,
    initialize, refreshSpans, setDefaultHours, setSeriesHours, setSeriesLookaheadHours, setSeriesForecastAlgo, setSeriesUnit,
    beginRequest, commitRequest, failRequest, failMutation,
  });
}

export const usageHistoryState = createUsageHistoryState();
