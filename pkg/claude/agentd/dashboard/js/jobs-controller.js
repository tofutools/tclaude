// Dependency-free launcher seam for cron dialogs owned by the Jobs island.
// External rows may describe a launch, but only the registered Jobs state may
// open or mutate dialog state.
let controller = null;

export function registerJobsController(value) {
  if (!value || typeof value !== 'object') throw new TypeError('jobs controller is required');
  if (controller) throw new Error('jobs controller is already registered');
  controller = value;
  return () => { if (controller === value) controller = null; };
}

function requireController() {
  if (!controller) throw new Error('Jobs dialogs are not ready');
  return controller;
}

// node names another node's agent or group (blank: the page's): the dialog
// reads that node's snapshot and creates the job there.
export function openCronCreateModal(prefill = {}, node = '') {
  return requireController().openCreate(prefill, node);
}

// options.node names another node's group: the order is created there.
export function openStandingOrderCreateModal(prefill = {}, options = {}) {
  return requireController().openStandingOrderCreate(prefill, options);
}

// prefill seeds the rule (scope: 'group', group: name); options.drawer docks
// the editor at the right edge.
export function openTriggerCreateModal(prefill = {}, options = {}) {
  return requireController().openTriggerCreate(prefill, options);
}

// prefill seeds a new wheel of context (group: name links it to a group);
// options.drawer docks the editor at the right edge.
export function openWheelCreateModal(prefill = {}, options = {}) {
  return requireController().openWheelCreate(prefill, options);
}

// Whether the Jobs island has registered (its dialogs and actions are there to
// open and run). The Groups tab's Automations section offers its row controls
// only then.
export function jobsControllerReady() {
  return !!controller;
}

// openAutomationEdit opens the Automations tab's own editor for one row of a
// group's Automations section: kind is 'cron', 'standing-order' or 'trigger'.
// options.drawer docks it at the right edge (the editors with more than a
// few fields), so the group stays in view beside it.
export function openAutomationEdit(kind, item, options = {}) {
  const c = requireController();
  if (kind === 'cron') return c.openEdit(item, options);
  if (kind === 'standing-order') return c.openStandingOrderEdit(item, options);
  if (kind === 'trigger') return c.openTriggerEdit(item, options);
  if (kind === 'wheel') return c.openWheelEdit(item, options);
  throw new Error(`unknown automation kind ${kind}`);
}

// runJobsAction runs one of the Jobs actions (toggleCron, runCron, deleteCron,
// toggleStandingOrder, deleteStandingOrder, toggleTrigger, deleteTrigger) on
// item, with its confirmations and toasts.
export function runJobsAction(name, item) {
  const fn = requireController().actions?.[name];
  if (typeof fn !== 'function') throw new Error(`unknown jobs action ${name}`);
  return fn(item);
}

// AUTOMATIONS_CHANGED is the document event a cron job, standing order or
// trigger mutation announces, so views that list them (the Groups tab's
// Automations sections) re-read rather than wait for their next poll.
export const AUTOMATIONS_CHANGED = 'tclaude:automations-changed';

export function announceAutomationsChanged(doc = globalThis.document) {
  doc?.dispatchEvent?.(new CustomEvent(AUTOMATIONS_CHANGED));
}
