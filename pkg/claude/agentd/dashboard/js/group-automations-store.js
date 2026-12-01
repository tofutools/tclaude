// group-automations-store.js -- the page node's cron jobs, standing orders
// and trigger rules as the Groups tab's Automations sections and ⏱ chips read
// them (group-automations-model.js picks each group's share).
//
// The Groups list loads them (useGroupAutomationsLoader): on mount, at once
// whenever a mutation announces itself (jobs-controller.js
// AUTOMATIONS_CHANGED, which every Jobs action and editor save sends), and
// otherwise at most every REFRESH_MS on the dashboard's snapshot poll, so a
// job another agent adds shows without a reload.

import { signal } from '@preact/signals';
import { useEffect, useRef } from 'preact/hooks';
import { AUTOMATIONS_CHANGED } from './jobs-controller.js';

export const REFRESH_MS = 30_000;

const EMPTY = Object.freeze({ crons: [], orders: [], triggers: [], loaded: false, jobs: false });

export const groupAutomations = signal(EMPTY);

// The per-group filter: group name → the member agent key its Automations
// section is narrowed to ('' or absent: every row).
export const automationFilter = signal({});

export function setAutomationFilter(group, agentKey) {
  automationFilter.value = { ...automationFilter.value, [group]: agentKey || '' };
}

// jobsFromList splits /api/jobs rows into cron jobs and standing orders.
export function jobsFromList(rows) {
  const crons = [];
  const orders = [];
  for (const row of Array.isArray(rows) ? rows : []) {
    if (row?.kind === 'cron' && row.cron) crons.push(row.cron);
    else if (row?.kind === 'standing-order' && row.order) orders.push(row.order);
  }
  return { crons, orders };
}

// loadGroupAutomations reads them once. loadJobs resolves to /api/jobs rows
// (null: not readable here), loadTriggers to trigger rules (null: likewise).
export async function loadGroupAutomations({ loadJobs, loadTriggers }) {
  const [rows, triggers] = await Promise.all([
    loadJobs ? loadJobs() : null,
    loadTriggers ? loadTriggers() : null,
  ]);
  const { crons, orders } = jobsFromList(rows);
  return { crons, orders, triggers: Array.isArray(triggers) ? triggers : [], loaded: true, jobs: rows != null };
}

// useGroupAutomationsLoader keeps groupAutomations current while the caller
// is mounted. A failed read keeps the last good data and is reported.
export function useGroupAutomationsLoader({ jobsEnabled, triggersEnabled, actions, doc = globalThis.document, now = () => Date.now() }) {
  // The latest actions, without re-arming the loader on every new object.
  const actionsRef = useRef(actions);
  actionsRef.current = actions;
  const canJobs = typeof actions?.loadAutomationJobs === 'function';
  const canTriggers = typeof actions?.loadTriggers === 'function';
  useEffect(() => {
    const loadJobs = jobsEnabled && canJobs ? () => actionsRef.current.loadAutomationJobs() : null;
    const loadTriggers = triggersEnabled && canTriggers ? () => actionsRef.current.loadTriggers() : null;
    if (!loadJobs && !loadTriggers) {
      groupAutomations.value = EMPTY;
      return undefined;
    }
    let live = true;
    let last = 0;
    let inflight = null;
    let again = false;
    // A change announced mid-read reads again once that read lands, so the
    // section never settles on data from before the change.
    const load = () => {
      if (inflight) { again = true; return inflight; }
      last = now();
      inflight = loadGroupAutomations({ loadJobs, loadTriggers })
        .then((data) => { if (live) groupAutomations.value = data; })
        .catch((error) => { if (live) actionsRef.current?.reportError?.(error); })
        .finally(() => {
          inflight = null;
          if (again && live) { again = false; void load(); }
        });
      return inflight;
    };
    const onPoll = () => { if (now() - last >= REFRESH_MS) void load(); };
    const onChange = () => { void load(); };
    void load();
    doc?.addEventListener?.('tclaude:snapshot', onPoll);
    doc?.addEventListener?.(AUTOMATIONS_CHANGED, onChange);
    return () => {
      live = false;
      doc?.removeEventListener?.('tclaude:snapshot', onPoll);
      doc?.removeEventListener?.(AUTOMATIONS_CHANGED, onChange);
    };
  }, [jobsEnabled, triggersEnabled, canJobs, canTriggers]);
}
