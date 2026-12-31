import { cronRunSucceeded } from './jobs-format.js';
import { announceNodeChanged, nodeFetch } from './node-api.js';
import { announceAutomationsChanged } from './jobs-controller.js';
import { pausedWithTrust } from './made-by.js';

// requestOnNode sends a JSON mutation to another node, failing as
// requestMutation does (error.body carries the answer).
async function requestOnNode(node, path, { method, body }) {
  const response = await nodeFetch(node)(path, {
    method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), credentials: 'same-origin',
  });
  const text = await response.text();
  let result = {};
  try { result = text ? JSON.parse(text) : {}; } catch (_) { result = text; }
  if (!response.ok) {
    const error = new Error(`dashboard mutation failed: HTTP ${response.status}`);
    error.status = response.status;
    error.body = result;
    throw error;
  }
  return result;
}

// wheelUsers names the cron jobs and triggers that draw from a wheel.
export function wheelUsers(users) {
  return (users || []).map((u) => `${u.kind === 'trigger' ? 'trigger' : 'cron job'} ${u.name || u.id}`).join(', ');
}

export function createJobsActions({
  nodeName = '',
  state,
  requestMutation,
  refresh,
  confirm,
  notify,
  download,
} = {}) {
  if (!state || typeof state.upsertCron !== 'function') {
    throw new TypeError('jobs actions require state');
  }
  for (const [name, dependency] of Object.entries({
    requestMutation, refresh, confirm, notify, download,
  })) {
    if (typeof dependency !== 'function') throw new TypeError(`jobs actions require ${name}`);
  }

  function detail(error) {
    let value = error?.message || String(error);
    if (error?.body != null) {
      const body = typeof error.body === 'string'
        ? error.body
        : (error.body.error || error.body.message || JSON.stringify(error.body));
      if (body) value += `: ${body}`;
    }
    return value;
  }

  function confirmDisable(kind, item, body) {
    return confirm({
      title: `Disable this ${kind}?`,
      body,
      meta: [item.name || '#' + item.id, nodeName].filter(Boolean).join(' · '),
      okLabel: 'Disable',
    });
  }

  async function run(label, operation) {
    try {
      await operation();
      announceAutomationsChanged();
      if (label) notify(label);
      return true;
    } catch (error) {
      notify(`Request failed: ${detail(error)}`, true);
      return false;
    }
  }

  // What was saved, but could start no agents as things are.
  function tellWarnings(answer) {
    for (const warning of answer?.warnings || []) notify(`Saved, but ${warning}`, true);
  }

  function standingOrderCAS(order) {
    return `row_version=${encodeURIComponent(order.row_version)}`;
  }

  return Object.freeze({
    refresh,
    openCronCreate: state.openCronCreate,
    openCronEdit: state.openCronEdit,
    openCronDuplicate: state.openCronDuplicate,
    closeCronDialog: state.closeCronDialog,
    openStandingOrderCreate: state.openStandingOrderCreate,
    openStandingOrderEdit: state.openStandingOrderEdit,
    closeStandingOrderDialog: state.closeStandingOrderDialog,
    openTriggerCreate: state.openTriggerCreate,
    openTriggerEdit: state.openTriggerEdit,
    closeTriggerDialog: state.closeTriggerDialog,
    loadTriggers: async () => {
      const response = await requestMutation('/api/triggers', { method: 'GET', refreshAfter: false });
      const rules = Array.isArray(response?.triggers) ? response.triggers : [];
      return Promise.all(rules.map(async (rule) => {
        const history = await requestMutation(`/api/triggers/${encodeURIComponent(rule.id)}/firings?limit=1`, {
          method: 'GET', refreshAfter: false,
        });
        return { ...rule, firings: Array.isArray(history?.firings) ? history.firings : [] };
      }));
    },
    loadTriggerFirings: async (id) => {
      const response = await requestMutation(`/api/triggers/${encodeURIComponent(id)}/firings?limit=20`, {
        method: 'GET', refreshAfter: false,
      });
      return Array.isArray(response?.firings) ? response.firings : [];
    },
    loadTriggerDetail: (id) => requestMutation(`/api/triggers/${encodeURIComponent(id)}`, {
      method: 'GET', refreshAfter: false,
    }),
    // The limits seen so far, as "<provider>:<window>": what a rule on usage.reset can be for.
    loadUsageWindows: async () => {
      const response = await requestMutation('/api/usage/rules', { method: 'GET', refreshAfter: false });
      return Array.isArray(response?.windows) ? response.windows : [];
    },
    saveTrigger: async ({ editing, id, payload }) => {
      try {
        const trigger = await requestMutation(editing
          ? `/api/triggers/${encodeURIComponent(id)}` : '/api/triggers', {
          method: editing ? 'PATCH' : 'POST', body: payload, refreshAfter: false,
        });
        state.invalidateTriggers();
        announceAutomationsChanged();
        notify(`trigger ${editing ? 'saved' : 'created'}: ${trigger?.name || ('#' + (trigger?.id || ''))}`);
        tellWarnings(trigger);
        return trigger;
      } catch (error) {
        throw new Error(detail(error), { cause: error });
      }
    },
    // Wheels of context (wheels-ui.js): their own REST collection, each
    // change a CAS on the wheel's revision.
    openWheelCreate: state.openWheelCreate,
    openWheelEdit: state.openWheelEdit,
    closeWheelDialog: state.closeWheelDialog,
    loadWheels: async () => {
      const response = await requestMutation('/api/wheels', { method: 'GET', refreshAfter: false });
      return Array.isArray(response?.wheels) ? response.wheels : [];
    },
    loadWheelDraws: async (id, limit = 20) => {
      const response = await requestMutation(`/api/wheels/${encodeURIComponent(id)}/draws?limit=${limit}`, {
        method: 'GET', refreshAfter: false,
      });
      return Array.isArray(response?.draws) ? response.draws : [];
    },
    // saveWheel throws, so the editor can show why; a revision conflict says
    // the wheel changed underneath it.
    saveWheel: async ({ id, payload }) => {
      try {
        const wheel = await requestMutation(id ? `/api/wheels/${encodeURIComponent(id)}` : '/api/wheels', {
          method: id ? 'PATCH' : 'POST', body: payload, refreshAfter: false,
        });
        state.invalidateWheels();
        announceAutomationsChanged();
        notify(`wheel ${id ? 'saved' : 'created'}: ${wheel?.name || payload.name}`);
        return wheel;
      } catch (error) {
        if (error?.body?.error === 'revision_conflict') {
          const conflict = new Error('This wheel changed while you edited it. Close the editor and open it again to see the current version.');
          conflict.body = error.body;
          throw conflict;
        }
        throw new Error(detail(error));
      }
    },
    // A refused toggle or delete (a stale revision, most often from the
    // Groups tab's slower read) re-reads every list, so a retry has the
    // current wheel.
    toggleWheel: async (wheel) => {
      const ok = await run(`wheel ${wheel.enabled ? 'disabled' : 'enabled'}: ${wheel.name}`, () => requestMutation(
        `/api/wheels/${encodeURIComponent(wheel.id)}`,
        { method: 'PATCH', body: { revision: wheel.revision, enabled: !wheel.enabled }, refreshAfter: false },
      ));
      state.invalidateWheels();
      if (!ok) announceAutomationsChanged();
      return ok;
    },
    // deleteWheel: a wheel a cron job or trigger draws from cannot go; the
    // refusal names them, so the operator knows what to change first.
    deleteWheel: async (wheel) => {
      const users = wheel.used_by || [];
      if (users.length) {
        notify(`${wheel.name} is in use: point ${wheelUsers(users)} at another wheel or at fixed text first`, true);
        return false;
      }
      const yes = await confirm({
        title: 'Delete wheel?',
        body: 'Removes the wheel, its messages and its draw history. Messages already sent stay.',
        meta: wheel.name, okLabel: 'Delete wheel',
      });
      if (!yes) return false;
      try {
        await requestMutation(`/api/wheels/${encodeURIComponent(wheel.id)}?revision=${encodeURIComponent(wheel.revision)}`, {
          method: 'DELETE', refreshAfter: false,
        });
      } catch (error) {
        const inUse = error?.body?.error === 'wheel_in_use' ? error.body.used_by || [] : null;
        notify(inUse
          ? `${wheel.name} is in use: point ${wheelUsers(inUse)} at another wheel or at fixed text first`
          : `Request failed: ${detail(error)}`, true);
        state.invalidateWheels();
        announceAutomationsChanged();
        return false;
      }
      state.invalidateWheels();
      announceAutomationsChanged();
      notify(`wheel deleted: ${wheel.name}`);
      return true;
    },
    toggleTrigger: (rule) => {
      const verb = rule.enabled ? 'disable' : 'enable';
      return run(`trigger ${verb}: ${rule.name}`, async () => tellWarnings(await requestMutation(
        `/api/triggers/${encodeURIComponent(rule.id)}/${verb}?row_version=${encodeURIComponent(rule.row_version)}`,
        { method: 'POST', refreshAfter: false },
      )));
    },
    deleteTrigger: async (rule) => {
      const yes = await confirm({
        title: 'Delete trigger?',
        body: 'Removes the trigger and its firing history. Spawned workers and messages are unaffected.',
        meta: rule.name,
        okLabel: 'Delete trigger',
      });
      if (!yes) return false;
      return run(`trigger delete: ${rule.name}`, () => requestMutation(
        `/api/triggers/${encodeURIComponent(rule.id)}?row_version=${encodeURIComponent(rule.row_version)}`,
        { method: 'DELETE', refreshAfter: false },
      ));
    },
    // Another node's job is explained by that node, in its own timezone.
    explainCron: (expr, node = '') => (node
      ? requestOnNode(node, '/api/cron/explain', { method: 'POST', body: { expr } })
      : requestMutation('/api/cron/explain', { body: { expr }, refreshAfter: false })),
    // The hook catalog of the node an order is saved on.
    loadStandingOrderHooks: async (node = '') => {
      const response = await nodeFetch(node)('/api/standing-order-hooks', { headers: { Accept: 'application/json' } });
      if (!response.ok) throw new Error(`hook catalog request failed (${response.status})`);
      return response.json();
    },
    loadCronLogs: async (id) => {
      const response = await requestMutation(`/api/cron/${encodeURIComponent(id)}/logs?limit=25`, {
        method: 'GET', refreshAfter: false,
      });
      return Array.isArray(response?.runs) ? response.runs : [];
    },
    saveCron: async ({ path, method, payload, node = '' }) => {
      try {
        // Another node's job is that node's: this node's Jobs list is not
        // touched, the node's copy is re-read.
        const cron = node
          ? await requestOnNode(node, path, { method, body: payload })
          : await requestMutation(path, { method, body: payload, refreshAfter: false });
        if (node) announceNodeChanged(node);
        else state.upsertCron(cron);
        announceAutomationsChanged();
        notify(`cron ${method === 'PATCH' ? 'saved' : 'created'}: ${cron?.name || ('#' + (cron?.id || ''))}`);
        tellWarnings(cron);
        void refresh();
        return cron;
      } catch (error) {
        throw new Error(detail(error), { cause: error });
      }
    },
    saveStandingOrder: async ({ path, method, payload, node = '' }) => {
      try {
        const order = node
          ? await requestOnNode(node, path, { method, body: payload })
          : await requestMutation(path, { method, body: payload, refreshAfter: false });
        if (node) announceNodeChanged(node);
        announceAutomationsChanged();
        notify(`standing order ${method === 'PATCH' ? 'saved' : 'created'}: ${order?.name || ('#' + (order?.id || ''))}`);
        if (order?.hook_setup_warning) {
          notify(`Standing order saved, but hook setup needs attention: ${order.hook_setup_warning}`, true);
        }
        void refresh();
        return order;
      } catch (error) {
        throw new Error(detail(error), { cause: error });
      }
    },
    downloadExport: (job) => download(job.id),
    dismissExport: async (job) => {
      const yes = await confirm({
        title: 'Dismiss this export?',
        body: 'Removes the export job from the Automations list and deletes its file from the server (if one was delivered). A still-running job is discarded when it lands.',
        meta: job.title || job.conv_label || ('#' + job.id),
        okLabel: 'Dismiss',
      });
      if (!yes) return false;
      return run(`export job dismiss: ${job.title || job.conv_label || ('#' + job.id)}`, () =>
        requestMutation(`/api/export-jobs/${encodeURIComponent(job.id)}`, { method: 'DELETE' }));
    },
    toggleCron: async (job) => {
      if (job.enabled && !await confirmDisable('cron job', job, 'Scheduled runs will pause until you enable this job again.')) return false;
      const verb = job.enabled ? 'disable' : 'enable';
      return run(`cron ${verb}: ${job.name}`, async () =>
        tellWarnings(await requestMutation(`/api/cron/${encodeURIComponent(job.id)}/${verb}`, { method: 'POST' })));
    },
    runCron: async (job) => {
      const spawn = job.action_kind === 'spawn';
      const yes = await confirm({
        title: 'Fire this cron job now?',
        body: spawn
          ? 'Attempts the configured worker spawn immediately. The firing is re-authorized and recorded in run history. Stamps last_run_at so the regular cadence resumes from now.'
          : "Sends the job's message to its target immediately. Stamps last_run_at so the regular cadence resumes from now.",
        meta: job.name,
        okLabel: 'Fire now',
      });
      if (!yes) return false;
      try {
        const result = await requestMutation(`/api/cron/${encodeURIComponent(job.id)}/run-now`, { method: 'POST' });
        const status = result?.status || 'unknown';
        const succeeded = cronRunSucceeded(status);
        announceAutomationsChanged();
        notify(`cron run now: ${job.name} — ${status}`, !succeeded);
        return succeeded;
      } catch (error) {
        notify(`Request failed: ${detail(error)}`, true);
        return false;
      }
    },
    deleteCron: async (job) => {
      const yes = await confirm({
        title: 'Delete cron job?',
        body: 'Removes the job and its run history. The target itself is unaffected; you can re-create the job with `tclaude agent cron add`.',
        meta: job.name,
        okLabel: 'Delete job',
      });
      if (!yes) return false;
      return run(`cron delete: ${job.name}`, () =>
        requestMutation(`/api/cron/${encodeURIComponent(job.id)}`, { method: 'DELETE' }));
    },
    toggleStandingOrder: async (order) => {
      const verb = order.enabled ? 'disable' : 'enable';
      if (order.enabled && !await confirmDisable('standing order', order, 'This order will stop responding to events until you enable it again.')) return false;
      if (!order.enabled && order.disabled_reason && !pausedWithTrust(order)) {
        const yes = await confirm({
          title: 'Re-enable automatically disabled order?',
          body: `This order was disabled automatically (${order.disabled_reason}). Re-enabling is an explicit override and clears that retirement marker.`,
          meta: order.name,
          okLabel: 'Re-enable order',
        });
        if (!yes) return false;
      }
      return run(`standing order ${verb}: ${order.name}`, () =>
        requestMutation(`/api/standing-orders/${encodeURIComponent(order.id)}/${verb}?${standingOrderCAS(order)}`,
          { method: 'POST' }));
    },
    deleteStandingOrder: async (order) => {
      const yes = await confirm({
        title: 'Delete standing order?',
        body: 'Removes the order and its evaluation history. The target itself is unaffected.',
        meta: order.name,
        okLabel: 'Delete order',
      });
      if (!yes) return false;
      return run(`standing order delete: ${order.name}`, () =>
        requestMutation(`/api/standing-orders/${encodeURIComponent(order.id)}?${standingOrderCAS(order)}`,
          { method: 'DELETE' }));
    },
  });
}
