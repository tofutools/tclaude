// automations-subnav.js — the Automations sub-navigation shared by the Jobs
// island (kind views) and the Processes island. Processes is presented as an
// Automations subtab but keeps its own internal tab id and #tab-processes
// section, so both islands render this one row and a cross-island pick goes
// through the hidden nav anchors, which keeps the router's single recording
// path (nav click → tclaude:navigated) intact.
import { h } from 'preact';
import htm from 'htm';
import { $ } from './helpers.js';
import { Tabs } from './ui-tabs.js';
import { featureState } from './feature-state-registry.js';
import { toPath } from './nav-history-core.js';
import { clickNavExactly } from './automations-nav.js';
import { JOBS_KINDS, jobsLocation } from './jobs-state.js';
import { processesAvailable, triggersAvailable } from './feature-availability.js';

const html = htm.bind(h);

export const PROCESSES_SUBTAB = 'processes';

const LABELS = {
  all: 'All',
  'export': 'Exports',
  cron: 'Cron jobs',
  'standing-order': 'Standing orders',
  trigger: 'Triggers',
  wheel: '🎡 Wheels',
  [PROCESSES_SUBTAB]: 'Processes',
};

// automationsSubnavEntries lists the visible entries in display order. A
// peer that does not offer Triggers or Processes shows neither; the phone
// layout, which has no wheel editor, passes { wheels: false }.
export function automationsSubnavEntries(snapshot, { wheels = true } = {}) {
  const kinds = JOBS_KINDS.filter((kind) => (kind !== 'trigger' || triggersAvailable(snapshot)) && (kind !== 'wheel' || wheels));
  return processesAvailable(snapshot) ? [...kinds, PROCESSES_SUBTAB] : kinds;
}

function entryHref(key) {
  return toPath(key === PROCESSES_SUBTAB ? { tab: 'processes' } : jobsLocation(key));
}

// openAutomationsEntry switches to `key` from whichever island is showing.
// Selecting a kind sets the Jobs state BEFORE clicking the Automations anchor
// so the router records the destination once, not the previous kind first.
export function openAutomationsEntry(key) {
  if (key === PROCESSES_SUBTAB) {
    $('nav [data-tab="processes"]')?.click();
    return;
  }
  featureState('jobs')?.setKind?.(key);
  clickNavExactly($('nav [data-tab="jobs"]'));
}

// AutomationsSubnav renders the row. `onSelect(key)` handles a plain
// activation; modified clicks fall through to the anchor's href so the view
// opens in a new browser tab.
export function AutomationsSubnav({ entries, active, onSelect }) {
  return html`<${Tabs} class="jobs-subnav" label="Automation views" value=${active} onSelect=${onSelect}
    items=${entries.map((key) => ({
      key, label: LABELS[key], href: entryHref(key), class: 'jobs-subtab',
      attrs: { 'data-automations-subtab': key },
    }))} />`;
}
