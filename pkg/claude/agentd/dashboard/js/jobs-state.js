import { batch, computed, signal } from '@preact/signals';
import { dashboardState } from './snapshot-store.js';
import { dashPrefs } from './prefs.js';
import {
  JOBS_COLS, nextSort, persistedTableSort, persistTableSort,
} from './sort.js';
import { cronJobToPrefill, standingOrderToPrefill } from './jobs-dialog-model.js';

const FILTER_KEY = 'tclaude.dash.filter.jobs';
const KIND_KEY = 'tclaude.dash.jobs.kind';
const PAGE_SIZE_KEY = 'tclaude.dash.list.jobs.pagesize';
const SORT_KEY = 'tclaude.dash.sort';
export const JOBS_PAGE_SIZES = [25, 50, 100, 200];
export const JOBS_KINDS = ['all', 'export', 'cron', 'standing-order', 'trigger', 'wheel'];
export const JOBS_KIND_SUBTABS = Object.freeze({
  all: '',
  'export': 'exports',
  cron: 'cron-jobs',
  'standing-order': 'standing-orders',
  trigger: 'triggers',
  wheel: 'wheels',
});
const DEFAULT_PAGE_SIZE = 50;

export function jobsLocation(kind) {
  const normalized = JOBS_KINDS.includes(kind) ? kind : 'all';
  const subtab = JOBS_KIND_SUBTABS[normalized];
  return subtab ? { tab: 'jobs', subtab } : { tab: 'jobs' };
}

export function jobsKindForLocation(loc) {
  if (!loc || loc.tab !== 'jobs' || !loc.subtab) return 'all';
  return JOBS_KINDS.find((kind) => JOBS_KIND_SUBTABS[kind] === loc.subtab) || 'all';
}

function errorMessage(error) {
  return error ? String(error.message || error) : null;
}

export function createJobsState({ snapshot = dashboardState.snapshot, prefs = dashPrefs } = {}) {
  const query = signal('');
  const kind = signal('all');
  const filters = signal({});
  const showGroupCounts = signal(false);
  const offset = signal(0);
  const limit = signal(DEFAULT_PAGE_SIZE);
  const sort = signal(null);
  const request = signal({
    phase: 'idle',
    requestId: 0,
    hasLoaded: false,
    error: null,
  });
  const dialog = signal(null);
  const orderDialog = signal(null);
  const triggerDialog = signal(null);
  const triggerRevision = signal(0);
  const wheelDialog = signal(null);
  const wheelRevision = signal(0);
  let initialized = false;
  let nextLaunchID = 0;

  const params = computed(() => {
    const search = new URLSearchParams({
      offset: String(offset.value),
      limit: String(limit.value),
    });
    // Triggers and wheels have their own REST collections rather than
    // participating in the paged /api/jobs union. Keep the background
    // dashboard poll valid while one of those sub-views is active.
    const own = kind.value === 'trigger' || kind.value === 'wheel';
    if (kind.value !== 'all' && !own) search.set('kind', kind.value);
    const value = query.value.trim();
    if (value && !own) search.set('q', value);
    if (!own) {
      if (showGroupCounts.value) search.set('counts', '1');
      for (const [key, filter] of Object.entries(filters.value)) {
        if (filter) search.set(key, filter);
      }
      if (sort.value) {
        search.set('sort', sort.value.col);
        search.set('dir', sort.value.dir);
      }
    }
    return search.toString();
  });
  const location = computed(() => jobsLocation(kind.value));

  const view = computed(() => {
    const value = snapshot.value;
    const loaded = request.value.hasLoaded;
    const rows = loaded ? value?.jobs || [] : [];
    const paging = (loaded && value?.paging?.jobs) || {
      offset: offset.value,
      limit: limit.value,
      total: rows.length,
      total_unfiltered: rows.length,
    };
    return {
      // The server orders the complete match set. Reordering the returned
      // window would break its tie breaks and missing-value placement.
      rows,
      filters: filters.value,
      paging,
      activeExports: value?.export_jobs_active || 0,
      query: query.value,
      kind: kind.value,
      sort: sort.value,
      request: request.value,
      dialog: dialog.value,
      orderDialog: orderDialog.value,
      triggerDialog: triggerDialog.value,
      wheelDialog: wheelDialog.value,
      dashboard: value,
    };
  });

  function initialize() {
    if (initialized) return false;
    initialized = true;
    query.value = prefs.getItem(FILTER_KEY) || '';
    const savedKind = prefs.getItem(KIND_KEY) || '';
    kind.value = JOBS_KINDS.includes(savedKind) ? savedKind : 'all';
    const savedLimit = Number.parseInt(prefs.getItem(PAGE_SIZE_KEY) || '', 10);
    limit.value = JOBS_PAGE_SIZES.includes(savedLimit) ? savedLimit : DEFAULT_PAGE_SIZE;
    const savedSort = prefs === dashPrefs
      ? persistedTableSort('jobs')
      : (() => {
          try { return JSON.parse(prefs.getItem(SORT_KEY) || '{}')?.jobs; }
          catch { return null; }
        })();
    if (savedSort && (savedSort.col === 'next' || JOBS_COLS.some(c => c.col === savedSort.col)) &&
        (savedSort.dir === 'asc' || savedSort.dir === 'desc')) {
      sort.value = savedSort;
    }
    return true;
  }

  // The dashboard snapshot is shared. Only its jobs window belongs to
  // this selection. Invalidate before even the debounced search starts.
  function select(change) {
    batch(() => {
      const before = params.value;
      const previousKind = kind.value;
      change();
      if (before !== params.value || previousKind !== kind.value) {
        request.value = { phase: 'loading', requestId: 0, hasLoaded: false, error: null };
      }
    });
  }

  function setQuery(value) {
    const next = String(value ?? '');
    select(() => {
      query.value = next;
      offset.value = 0;
    });
    if (next) prefs.setItem(FILTER_KEY, next);
    else prefs.removeItem(FILTER_KEY);
  }

  function setKind(value) {
    const next = JOBS_KINDS.includes(value) ? value : 'all';
    if (kind.value === next) return false;
    select(() => {
      kind.value = next;
      if (next === 'export' || next === 'trigger' || next === 'wheel') {
        filters.value = {};
        showGroupCounts.value = false;
      }
      offset.value = 0;
    });
    if (next === 'all') prefs.removeItem(KIND_KEY);
    else prefs.setItem(KIND_KEY, next);
    return true;
  }

  function applyLocation(loc) {
    return setKind(jobsKindForLocation(loc));
  }

  function setFilters(next) {
    select(() => {
      filters.value = next;
      offset.value = 0;
    });
  }

  function cycleSort(col) {
    setSort(nextSort(sort.value, col));
  }

  function setSort(next) {
    select(() => {
      sort.value = next;
      offset.value = 0;
    });
    if (prefs === dashPrefs) persistTableSort('jobs', next);
    else {
      let all = {};
      try { all = JSON.parse(prefs.getItem(SORT_KEY) || '{}') || {}; } catch { /* replace malformed value */ }
      if (next) all.jobs = next;
      else delete all.jobs;
      prefs.setItem(SORT_KEY, JSON.stringify(all));
    }
  }

  function page(action, total) {
    const current = offset.value;
    const size = limit.value;
    const last = total > 0 ? Math.floor((total - 1) / size) * size : 0;
    const destinations = {
      first: 0,
      prev: Math.max(0, current - size),
      next: Math.min(last, current + size),
      last,
    };
    if (!(action in destinations) || destinations[action] === current) return false;
    select(() => { offset.value = destinations[action]; });
    return true;
  }

  function setPageSize(value) {
    const size = JOBS_PAGE_SIZES.includes(Number(value)) ? Number(value) : DEFAULT_PAGE_SIZE;
    select(() => {
      limit.value = size;
      offset.value = 0;
    });
    prefs.setItem(PAGE_SIZE_KEY, String(size));
  }

  function syncServedOffset(value) {
    if (typeof value === 'number' && value >= 0) offset.value = value;
  }

  function beginRequest(requestId) {
    request.value = { ...request.value, phase: 'loading', requestId, error: null };
  }

  function acceptsRequest(requestId) {
    return request.value.requestId === requestId;
  }

  function commitRequest(requestId) {
    if (request.value.requestId !== requestId) return false;
    request.value = { phase: 'ready', requestId, hasLoaded: true, error: null };
    return true;
  }

  function failRequest(requestId, error) {
    if (request.value.requestId !== requestId) return false;
    request.value = { ...request.value, phase: 'error', error: errorMessage(error) };
    return true;
  }

  function discardRequest(requestId) {
    if (request.value.requestId !== requestId) return false;
    request.value = {
      ...request.value,
      phase: request.value.hasLoaded ? 'ready' : 'idle',
      error: null,
    };
    return true;
  }

  // A successful cron create/edit response is canonical server state. Publish
  // that row immediately; the next authoritative poll replaces the full page.
  function upsertCron(cron) {
    const value = snapshot.value;
    if (!value || !cron) return false;
    const rows = [...(value.jobs || [])];
    const index = rows.findIndex(row => row.kind === 'cron' && row.cron?.id === cron.id);
    const next = { kind: 'cron', cron };
    // Replace only a row already present in this server-selected window. A new
    // row may not match the active query/page; the Jobs mutation action triggers a refetch.
    if (index < 0) return false;
    rows[index] = next;
    snapshot.value = { ...value, jobs: rows };
    return true;
  }

  function anyDialogOpen() {
    return !!(dialog.value || orderDialog.value || triggerDialog.value || wheelDialog.value);
  }

  function openCronDialog(descriptor) {
    if (anyDialogOpen()) return false;
    dialog.value = { ...descriptor, launchID: ++nextLaunchID };
    return true;
  }

  function openCronCreate(prefill = {}, node = '') {
    return openCronDialog({ kind: 'create', prefill: { ...prefill }, originalExpr: '', originalTarget: '', node: String(node || '') });
  }

  // { drawer: true } docks the editor at the right edge (the Groups tab's
  // ✎, which keeps the group in view) instead of centring it.
  function openCronEdit(job = {}, { drawer = false } = {}) {
    return openCronDialog({
      kind: 'edit', id: job.id, job: { ...job }, prefill: cronJobToPrefill(job), drawer: !!drawer,
      originalExpr: job.cron_expr || '',
      originalTarget: job.target_agent || job.target_conv || '',
    });
  }

  function openCronDuplicate(job = {}) {
    return openCronDialog({
      kind: 'duplicate', sourceID: job.id, job: { ...job },
      prefill: cronJobToPrefill(job, { duplicate: true }),
      originalExpr: '', originalTarget: '',
    });
  }

  function closeCronDialog() {
    dialog.value = null;
  }

  function openStandingOrderDialog(descriptor) {
    if (anyDialogOpen()) return false;
    orderDialog.value = { ...descriptor, launchID: ++nextLaunchID };
    return true;
  }

  function openStandingOrderCreate(prefill = {}, { onCancel = null, node = '' } = {}) {
    return openStandingOrderDialog({ kind: 'create', prefill: { ...prefill }, onCancel, node: String(node || '') });
  }

  function openStandingOrderEdit(order = {}, { drawer = false } = {}) {
    return openStandingOrderDialog({
      kind: 'edit', id: order.id, order: { ...order }, drawer: !!drawer,
      prefill: standingOrderToPrefill(order),
    });
  }

  function closeStandingOrderDialog({ cancelled = false } = {}) {
    const closing = orderDialog.value;
    orderDialog.value = null;
    if (cancelled && typeof closing?.onCancel === 'function') closing.onCancel();
  }

  function openTriggerDialog(descriptor) {
    if (anyDialogOpen()) return false;
    triggerDialog.value = { ...descriptor, launchID: ++nextLaunchID };
    return true;
  }

  // prefill seeds the new rule (a group's Automations ＋ sets its scope to
  // the group); drawer docks the editor at the right edge.
  function openTriggerCreate(prefill = {}, { drawer = false } = {}) {
    return openTriggerDialog({ kind: 'create', rule: { ...prefill }, drawer: !!drawer });
  }

  function openTriggerEdit(rule = {}, { drawer = false } = {}) {
    return openTriggerDialog({ kind: 'edit', rule: { ...rule }, drawer: !!drawer });
  }

  function closeTriggerDialog() {
    triggerDialog.value = null;
  }

  function invalidateTriggers() {
    triggerRevision.value += 1;
  }

  // A wheel of context's editor (wheels-ui.js). prefill seeds a new wheel
  // (a group's Automations ＋ links it to the group); drawer docks it at the
  // right edge.
  // It may open over a cron job's or trigger's editor (its "✎ edit wheel"),
  // as their pickers do; not over another wheel's.
  function openWheelDialog(descriptor) {
    if (wheelDialog.value) return false;
    wheelDialog.value = { ...descriptor, launchID: ++nextLaunchID };
    return true;
  }

  function openWheelCreate(prefill = {}, { drawer = false } = {}) {
    if (anyDialogOpen()) return false;
    return openWheelDialog({ kind: 'create', wheel: { ...prefill }, drawer: !!drawer });
  }

  function openWheelEdit(wheel = {}, { drawer = false, over = false } = {}) {
    if (!over && anyDialogOpen()) return false;
    return openWheelDialog({ kind: 'edit', id: wheel.id, wheel: { ...wheel }, drawer: !!drawer, over: !!over });
  }

  function closeWheelDialog() {
    wheelDialog.value = null;
  }

  function invalidateWheels() {
    wheelRevision.value += 1;
  }

  return Object.freeze({
    query, kind, offset, limit, sort, filters, setFilters, showGroupCounts, request, dialog, orderDialog, triggerDialog, triggerRevision, wheelDialog, wheelRevision, params, view, location,
    initialize, setQuery, setKind, applyLocation, cycleSort, setSort, page, setPageSize, syncServedOffset,
    beginRequest, acceptsRequest,
    commitRequest, failRequest, discardRequest, upsertCron,
    openCronCreate, openCronEdit, openCronDuplicate, closeCronDialog,
    openStandingOrderCreate, openStandingOrderEdit, closeStandingOrderDialog,
    openTriggerCreate, openTriggerEdit, closeTriggerDialog, invalidateTriggers,
    openWheelCreate, openWheelEdit, closeWheelDialog, invalidateWheels,
  });
}

export const jobsState = createJobsState();
