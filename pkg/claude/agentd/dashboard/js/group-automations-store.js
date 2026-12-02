// group-automations-store.js -- the page node's cron jobs, standing orders,
// wheels of context and trigger rules as the Groups tab's Automations sections and ⏱ chips read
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

const EMPTY = Object.freeze({ crons: [], orders: [], triggers: [], wheels: [], loaded: false, jobs: false, triggersOn: false, wheelsOn: false });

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

// loadGroupAutomations reads them into a copy of prev. loadJobs resolves to
// /api/jobs rows, loadTriggers to trigger rules, loadWheels to wheels (any
// null: not read this time, prev's kept). A source that fails keeps prev's share too, so one
// failing read never blanks the other; the first error is rethrown with the
// merged data on it (error.data).
export async function loadGroupAutomations({ loadJobs, loadTriggers, loadWheels = null }, prev = EMPTY) {
  const [jobs, rules, wheels] = await Promise.allSettled([
    loadJobs ? loadJobs() : null,
    loadTriggers ? loadTriggers() : null,
    loadWheels ? loadWheels() : null,
  ]);
  const data = { ...prev, loaded: true };
  if (loadJobs && jobs.status === 'fulfilled') Object.assign(data, jobsFromList(jobs.value), { jobs: true });
  if (!loadJobs) Object.assign(data, { crons: [], orders: [], jobs: false });
  // triggersOn: this page reads trigger rules (so it may offer to make one).
  if (loadTriggers && rules.status === 'fulfilled') Object.assign(data, { triggers: Array.isArray(rules.value) ? rules.value : [], triggersOn: true });
  if (!loadTriggers) Object.assign(data, { triggers: [], triggersOn: false });
  // wheelsOn: this page reads wheels (so it may offer to make one).
  if (loadWheels && wheels.status === 'fulfilled') Object.assign(data, { wheels: Array.isArray(wheels.value) ? wheels.value : [], wheelsOn: true });
  if (!loadWheels) Object.assign(data, { wheels: [], wheelsOn: false });
  const failed = [jobs, rules, wheels].find((r) => r.status === 'rejected');
  if (failed) {
    const error = failed.reason instanceof Error ? failed.reason : new Error(String(failed.reason));
    error.data = data;
    throw error;
  }
  return data;
}

// useGroupAutomationsLoader keeps groupAutomations current while the caller
// is mounted. A failed read keeps the last good data and is reported.
export function useGroupAutomationsLoader({ jobsEnabled, triggersEnabled, actions, doc = globalThis.document, now = () => Date.now() }) {
  // The latest actions, without re-arming the loader on every new object.
  const actionsRef = useRef(actions);
  actionsRef.current = actions;
  const canJobs = typeof actions?.loadAutomationJobs === 'function';
  const canTriggers = typeof actions?.loadTriggers === 'function';
  const canWheels = typeof actions?.loadWheels === 'function';
  useEffect(() => {
    const loadJobs = jobsEnabled && canJobs ? () => actionsRef.current.loadAutomationJobs() : null;
    // Wheels are this node's, like its cron jobs: read where those are.
    const loadWheels = jobsEnabled && canWheels ? () => actionsRef.current.loadWheels() : null;
    const loadTriggers = triggersEnabled && canTriggers ? () => actionsRef.current.loadTriggers() : null;
    if (!loadJobs && !loadTriggers) {
      groupAutomations.value = EMPTY;
      return undefined;
    }
    let live = true;
    let last = 0;
    let inflight = null;
    let again = false;
    let reported = false;
    // A change announced mid-read reads again once that read lands, so the
    // section never settles on data from before the change. The poll reads
    // only the jobs: trigger rules cost a request each (their latest
    // firing), so they are read on mount and on a change, not every poll.
    const load = (withTriggers = true) => {
      if (inflight) { again = again || withTriggers; return inflight; }
      last = now();
      inflight = loadGroupAutomations({ loadJobs, loadWheels, loadTriggers: withTriggers ? loadTriggers : (loadTriggers && (() => groupAutomations.value.triggers)) }, groupAutomations.value)
        .then((data) => { if (live) { groupAutomations.value = data; reported = false; } })
        .catch((error) => {
          if (!live) return;
          if (error?.data) groupAutomations.value = error.data;
          // A lasting failure is reported once, not on every poll.
          if (!reported) { reported = true; actionsRef.current?.reportError?.(error); }
        })
        .finally(() => {
          inflight = null;
          if (again && live) { again = false; void load(); }
        });
      return inflight;
    };
    const onPoll = () => { if (now() - last >= REFRESH_MS) void load(false); };
    const onChange = () => { void load(); };
    void load();
    doc?.addEventListener?.('tclaude:snapshot', onPoll);
    doc?.addEventListener?.(AUTOMATIONS_CHANGED, onChange);
    return () => {
      live = false;
      doc?.removeEventListener?.('tclaude:snapshot', onPoll);
      doc?.removeEventListener?.(AUTOMATIONS_CHANGED, onChange);
    };
  }, [jobsEnabled, triggersEnabled, canJobs, canTriggers, canWheels]);
}
