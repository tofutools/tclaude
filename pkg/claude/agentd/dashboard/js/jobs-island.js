import { UNGROUPED_VKEY } from './virtual-groups.js';
import { jumpToGroup, showAgentInGroups, showPeerInGroups } from './cross-links.js';
import { buildGroupsView, groupsState } from './groups-state.js';
import { fleetOwnName } from './fleet-merged-model.js';
import { groupMembersView } from './groups-view-model.js';
import { AutomationRow } from './automation-trash.js';
import { JobFilters } from './jobs-filters.js';
import { Fragment, h, render } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { JOBS_COLS } from './sort.js';
import { JOBS_PAGE_SIZES } from './jobs-state.js';
import { AutomationsSubnav, PROCESSES_SUBTAB, automationsSubnavEntries, openAutomationsEntry } from './automations-subnav.js';
import { cronRunSucceeded, formatJobInterval } from './jobs-format.js';
import { EXPORT_STEPS, activeExportStepIndex, fmtBytes } from './export-progress.js';
import { groupShowOffline, offlineDefault, idTooltip, relTime, shortAgentId } from './helpers.js';
import { AsyncLoadState } from './async-load-state.js';
import { JobsCronDialogRoot } from './jobs-dialog-island.js';
import { JobsStandingOrderDialogRoot } from './jobs-standing-order-dialog-island.js';
import { TriggerDialogRoot, TriggerWorkspace } from './jobs-triggers.js';
import { DrawnEntry, WheelDialogRoot, WheelsWorkspace, agentName } from './wheels-ui.js';
import { registerJobsController } from './jobs-controller.js';
import { createPeerJobsActions, usePeerJobs } from './fused-jobs.js';
import { fleetState } from './fleet-state.js';
import { tickedNodes } from './fleet-scope.js';
import { dashboardState } from './snapshot-store.js';
import { shellConfirm, shellToast } from './shell-state.js';
import { LockReason } from './lock-reason.js';
import { Pager } from './pager.js';
import { Button, Input } from './ui-components.js';
import { pageTriggersReadable, triggersAvailable } from './feature-availability.js';
import { pageShares } from './peer-view-limits.js';
import { groupScopeLabel, localStamp } from './cell-format.js';
import { TableHead } from './table-kit.js';
import { NodePill } from './cell-parts.js';
import { MadeBy, pausedWithTrust } from './made-by.js';

const html = htm.bind(h);

function ExportSpinner() {
  return html`<span class="export-spinner" style=${`animation-delay:-${Date.now() % 800}ms`} aria-hidden="true"></span>`;
}

function ExportStepper({ status }) {
  const active = activeExportStepIndex(status);
  return html`<span class="export-stepper">
    ${EXPORT_STEPS.map((step, index) => html`
      ${index > 0 && html`<span class="export-chip-sep" aria-hidden="true">→</span>`}
      <span class=${`export-chip ${index < active ? 'done' : index === active ? 'active' : 'pending'}`}>
        ${index < active && '✓ '}${index === active && html`<${ExportSpinner} />`}${step.short}
      </span>
    `)}
  </span>`;
}

// Use the Groups view's own filters, including each group's offline override.
// A job may point to a member of several groups, only one of them visible.
function cronDestination(snapshot, node, group, matches, preferred) {
  const view = buildGroupsView(snapshot, groupsState.visibility.value, groupsState.query.value, undefined, groupsState.held.value);
  const groups = node ? view.groups.filter(row => row.fleet_node?.id === node) : view.groups;
  if (group) {
    return groups.some(row => !row.virtual && fleetOwnName(row) === group) ? { group, node, header: true } : null;
  }
  const visible = groups.filter(row => {
    if (row.virtual && row.key !== UNGROUPED_VKEY) return false;
    const showOffline = row.virtual ? offlineDefault('groups') : groupShowOffline(row.name);
    return groupMembersView(row, showOffline).visible.some(matches);
  });
  const row = visible.find(item => fleetOwnName(item) === preferred) || visible[0];
  if (!row) return null;
  const agent = row.members.find(matches);
  return { id: agent.agent_id || agent.conv_id, group: row.virtual ? '' : fleetOwnName(row), node };
}

function showCronTarget(job, peer, name) {
  const isGroup = job.target_kind === 'group';
  const group = isGroup ? job.group_name : '';
  const matches = row => job.target_agent ? row.agent_id === job.target_agent : row.conv_id === job.target_conv;
  const unavailable = () => shellToast(`Couldn’t show ${name} in Groups. Check the Groups filters and hidden groups.`, true);
  if (isGroup && !group) return unavailable();
  const missing = () => {
    if (dashboardState.activeTab.value === 'groups') unavailable();
  };
  const resolve = snapshot => cronDestination(snapshot, peer, group, matches, job.group_name);
  if (peer) return showPeerInGroups(peer, resolve, missing);
  // Read the latest roster on click. An old job may outlive its agent or group.
  const snapshot = dashboardState.snapshot.value;
  if (!isGroup && snapshot?.retired?.some(matches)) return shellToast(`${name} is retired. Turn on “Show retired” in Groups.`, true);
  if (!snapshot || (!isGroup && !snapshot.agents?.some(matches))) {
    return shellToast(`Couldn’t find ${name} in Groups. Check hidden groups and retired agents.`, true);
  }
  const target = resolve(snapshot);
  if (!target) return unavailable();
  return group ? jumpToGroup(group, missing) : showAgentInGroups(target, missing);
}

function CronTarget({ job, peer }) {
  if (job.target_kind === 'group') {
    const name = groupScopeLabel(job.group_name, job.group_id);
    return html`<${Button} variant="link" class="cron-link" title="Show group in Groups"
      onClick=${() => showCronTarget(job, peer, name)}><span class="tag">${name}</span><//>`;
  }
  if (job.target_conv || job.target_agent) {
    const name = job.target_label || shortAgentId(job.target_agent, job.target_conv);
    const title = idTooltip(job.target_agent, job.target_conv);
    return html`<${Button} variant="link" class="cron-link rowname" title=${`Show in Groups · ${title}`}
      onClick=${() => showCronTarget(job, peer, name)}>${name}<//>`;
  }
  return html`<span class="muted">(no target)</span>`;
}

function CronSchedule({ job }) {
  const immediate = job.run_immediately
    ? html`<div class="muted" title="This job opted into an immediate run on create or when the setting was turned on">immediate opt-in</div>`
    : null;
  const offline = job.queue_when_offline
    ? html`<div class="muted" title="Scheduled messages are retained when recipients are offline">queues offline</div>`
    : null;
  if (job.cron_expr) {
    return html`<${Fragment}><span class="id" title=${job.cron_desc || ''}>cron: ${job.cron_expr}</span>${immediate}${offline}</${Fragment}>`;
  }
  return html`<${Fragment}><span class="id">every ${formatJobInterval(job.interval_seconds)}</span>${immediate}${offline}</${Fragment}>`;
}

function CronStatus({ status }) {
  if (!status) return html`<span class="state-pill state-offline" title="never run">never run</span>`;
  const failed = /denied|failed|error|deadline|feature_disabled|profile_disabled|profile_operator_only/.test(status);
  const cls = cronRunSucceeded(status)
    ? 'state-working'
    : failed ? 'state-error' : 'state-awaiting';
  return html`<span class=${`state-pill ${cls}`} title=${status}>${status}</span>`;
}

function CronActionSummary({ job }) {
  if (job.action_kind !== 'spawn') {
    return job.body_wheel_id
      ? html`<span class="ui-tag cron-action-kind message wheel-kind" data-cron-wheel=${job.body_wheel_id}
          title=${`Sends one message drawn from wheel ${job.body_wheel_name || job.body_wheel_id}`}>🎡 ${job.body_wheel_name || 'wheel (gone)'}</span>`
      : html`<span class="ui-tag cron-action-kind message">✉ message</span>`;
  }
  const roles = (job.spawn_roles || []).join(', ');
  const policy = job.spawn_concurrency_policy || 'Forbid';
  return html`<${Fragment}>
    <span class="ui-tag cron-action-kind spawn">⚡ spawn</span>
    <div class="muted cron-spawn-summary">${job.spawn_profile || 'profile missing'}
      ${roles ? ` · roles ${roles}` : ''} · ${policy}
      ${policy === 'Allow' ? ` up to ${job.spawn_max_live_workers || 1}` : ''}
    </div>
  </${Fragment}>`;
}

// WheelRunLog is a wheel-drawing job's runs, one row per recipient: when,
// which agent, the message drawn (its colour and number on the wheel, and its
// subject; the body on hover) and the run's status. A run that drew nothing
// (the wheel was off, empty or gone) is one row saying why.
function WheelRunLog({ runs, wheel }) {
  const index = new Map((wheel?.entries || []).map((entry, i) => [entry.id, i]));
  const rows = runs.flatMap((run) => (run.draws?.length
    ? run.draws.map((draw) => ({ key: `${run.id}-${draw.id}`, run, draw }))
    : [{ key: `${run.id}`, run, draw: null }]));
  return html`<table class="cron-wheel-log ui-compact"><thead><tr><th>When</th><th>Agent</th><th>Drawn</th><th>Status</th></tr></thead><tbody>
    ${rows.map(({ key, run, draw }) => html`<tr key=${key}>
      <td>${localStamp(run.fired_at, { empty: 'unknown time' })}</td>
      <td>${draw?.recipient ? html`<span title=${draw.recipient}>${agentName(dashboardState.snapshot.value, draw.recipient)}</span>` : html`<span class="muted">—</span>`}</td>
      <td>${draw ? html`<${DrawnEntry} draw=${draw} index=${index.get(draw.entry_id)} />`
        : html`<span class="muted" title=${run.error_msg || ''}>${run.error_msg || 'nothing drawn'}</span>`}</td>
      <td><${CronStatus} status=${run.status || 'unknown'} /></td></tr>`)}
  </tbody></table>`;
}

function CronRunInspector({ id, runs, loading, error, onRefresh, wheel = null, drawsFromWheel = false }) {
  return html`<div class="cron-run-inspector" id=${id}>
    <div class="cron-run-inspector-head"><strong>Recent runs</strong>
      <span class="muted">${drawsFromWheel
        ? 'One row per recipient: the message drawn for each agent, in its wheel colour.'
        : 'Recorded scheduler outcomes; worker identity appears when a spawn reached a managed worker.'}</span>
      <${Button} size="sm" onClick=${onRefresh} disabled=${loading}>refresh<//></div>
    ${error && html`<div class="jobs-error ui-error-box" role="alert">${error}<${Button} size="sm" onClick=${onRefresh}>retry<//></div>`}
    ${loading ? html`<div class="muted">Loading run history…</div>` : !error && runs.length === 0
      ? html`<div class="muted">No runs recorded.</div>`
      : drawsFromWheel ? html`<${WheelRunLog} runs=${runs} wheel=${wheel} />`
      : html`<div class="cron-runs">${runs.map((run) => html`<div class="cron-run" key=${run.id}>
          <span>${localStamp(run.fired_at, { empty: 'unknown time' })}</span>
          <${CronStatus} status=${run.status || 'unknown'} />
          <span class="muted cron-run-detail" title=${run.error_msg || ''}>${run.error_msg || ''}</span>
          <span class="cron-run-worker">${run.worker_agent
            ? html`<code title=${run.worker_agent}>${shortAgentId(run.worker_agent, '')}</code>`
            : html`<span class="muted">no worker</span>`}
            ${run.worker_id ? html`<span class="muted"> · worker #${run.worker_id}</span>` : null}</span>
        </div>`)}</div>`}
  </div>`;
}

function AutomationLight({ item, kind, onToggle, reason }) {
  const name = item.name || '#' + item.id;
  const action = `${item.enabled ? 'Disable' : 'Enable'} ${kind} ${name}`;
  const status = item.enabled ? 'Enabled' : reason || 'Disabled';
  return html`<button data-ui-exempt type="button" class=${item.enabled ? 'status-dot status-dot-online' : 'status-dot status-dot-offline'}
    title=${`${status} · ${action}`} aria-label=${action} onClick=${onToggle}>${item.enabled ? '●' : '○'}</button>`;
}

function CronRow({ job, actions, triggersEnabled, peer = '' }) {
  const [expanded, setExpanded] = useState(false);
  const [runs, setRuns] = useState(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [wheel, setWheel] = useState(null);
  const isSpawn = job.action_kind === 'spawn';
  const drawsFromWheel = !isSpawn && !!job.body_wheel_id;
  const actionSummary = isSpawn ? job.spawn_instruction_template : job.body;
  const bodySummary = (actionSummary || '').replace(/\s+/g, ' ').trim();
  const editBlocked = isSpawn && !triggersEnabled;
  const edit = {
    disabled: editBlocked,
    onClick: () => actions.openCronEdit(job),
    title: editBlocked ? 'This node has Triggers off, so its spawn jobs cannot be edited' : 'Edit this cron job',
  };
  const loadRuns = async () => {
    setLoading(true); setError('');
    try {
      // A wheel job's log colours each drawn message as its wheel does.
      const [rows, wheels] = await Promise.all([
        actions.loadCronLogs(job.id),
        drawsFromWheel && actions.loadWheels ? actions.loadWheels().catch(() => []) : null,
      ]);
      setRuns(rows);
      if (wheels) setWheel(wheels.find((w) => w.id === job.body_wheel_id) || null);
    }
    catch (err) { setError(err?.message || String(err)); }
    finally { setLoading(false); }
  };
  const toggleRuns = () => {
    const next = !expanded;
    setExpanded(next);
    if (next && !loading) void loadRuns();
  };
  const toggle = () => actions.toggleCron(job);
  const removeRow = () => actions.deleteCron(job);
  return html`<${Fragment}>
  <${AutomationRow} remove=${removeRow} data-key=${`cron-${job.id}`} class=${expanded ? 'cron-row expanded' : 'cron-row'}>
    <td><${AutomationLight} item=${job} kind="cron job" onToggle=${toggle} /></td>
    <td><${Button} variant="link" class="cron-link" ...${edit} aria-label=${`Edit cron job ${job.name || '#' + job.id}`}>
      <span class="tag">⏰ cron</span><//></td>

    <td title=${bodySummary}>
      <div class="rowname">
        ${job.name && html`<${Button} variant="link" class="cron-link" ...${edit}>${job.name}<//>`}
        <small class="muted">#${job.id}</small>
      </div>
      ${job.subject && html`<div class="muted">${job.subject}</div>`}
      <${CronActionSummary} job=${job} />
      <${MadeBy} item=${job} />
      ${editBlocked && html`<div class="cron-feature-note">Triggers are off on this node · editing unavailable</div>`}
    </td>
    <td>
      <${CronTarget} job=${job} peer=${peer} />
      <div class="muted" title=${job.operator_authored ? 'Fires as the human operator (recipients see “the human operator”)' : idTooltip(job.owner_agent, job.owner_conv)}>
        by ${job.operator_authored ? 'the operator' : (job.owner_label || shortAgentId(job.owner_agent, job.owner_conv))}
      </div>
    </td>
    <td><${CronStatus} status=${job.last_run_status} /></td>
    <td><span class="last-hook">${relTime(job.last_run_at) || '—'}</span></td>
    <td><${CronSchedule} job=${job} />
      ${job.enabled && job.next_due_at && html`<div class="jobs-next" title="Next scheduled run (local time)">Next ${localStamp(job.next_due_at)}</div>`}
    </td>
    <td><div class="row-actions">
      <${Button} size="sm" onClick=${() => actions.runCron(job)} title="Fire this job immediately (also stamps last_run_at)">run now<//>
      <${Button} size="sm" onClick=${toggleRuns} aria-expanded=${expanded ? 'true' : 'false'} aria-controls=${`cron-run-inspector-${job.id}`}
        title="Show recorded run outcomes">${expanded ? 'hide logs' : 'logs'}<//>
      <${Button} size="sm" ...${edit}>edit<//>
      <${Button} size="sm" disabled=${editBlocked} onClick=${() => actions.openCronDuplicate(job)}
        title=${editBlocked ? 'This node has Triggers off, so its spawn jobs cannot be duplicated' : 'Duplicate this cron job'}>duplicate<//>
      <${Button} size="sm" class=${job.enabled ? 'warn' : ''} onClick=${toggle}
        title=${job.enabled ? 'Pause this cron job' : 'Re-enable this cron job'}>
        ${job.enabled ? 'disable' : 'enable'}
      <//>
      <${Button} size="sm" variant="ghost danger" onClick=${removeRow} title="Delete this cron job">delete<//>
    </div></td>
  <//>
  ${expanded && html`<tr class="cron-run-inspector-row"><td colspan=${JOBS_COLS.length}>
    <${CronRunInspector} id=${`cron-run-inspector-${job.id}`} runs=${runs || []} loading=${loading} error=${error} onRefresh=${loadRuns}
      wheel=${wheel} drawsFromWheel=${drawsFromWheel} />
  </td></tr>`}
  </${Fragment}>`;
}

function StandingOrderTarget({ order }) {
  const target = order.target || {};
  if (target.kind === 'global') {
    return html`<${Fragment}>
      <span class="tag">global</span>
      ${(order.additional_groups || []).map((group) => html`
        <div class="muted" key=${group.group_id}>also ${groupScopeLabel(group.group_name, group.group_id)}</div>
      `)}
    </${Fragment}>`;
  }
  if (target.kind === 'group') {
    return html`<${Fragment}>
      <span class="tag">${groupScopeLabel(target.group_name, target.group_id)}</span>
      ${target.role && html`<div class="muted">role:${target.role}</div>`}
      ${(order.additional_groups || []).map((group) => html`
        <div class="muted" key=${group.group_id}>also ${groupScopeLabel(group.group_name, group.group_id)}</div>
      `)}
    </${Fragment}>`;
  }
  if (target.agent) {
    return html`<${Fragment}>
      <span class="rowname" title=${idTooltip(target.agent, target.conv)}>
        ${shortAgentId(target.agent, target.conv)}
      </span>
      ${(order.additional_groups || []).map((group) => html`
        <div class="muted" key=${group.group_id}>also ${groupScopeLabel(group.group_name, group.group_id)}</div>
      `)}
    </${Fragment}>`;
  }
  return html`<span class="muted">(no target)</span>`;
}

function StandingOrderOutcome({ evaluation }) {
  if (!evaluation) return html`<span class="state-pill state-offline" title="never evaluated">never evaluated</span>`;
  const outcome = evaluation.outcome || 'unknown';
  const cls = outcome === 'delivered'
    ? 'state-working'
    : outcome === 'not-evaluated-trimmed'
      ? 'state-error'
      : evaluation.problem
        ? 'state-awaiting'
        : 'state-offline';
  return html`<${Fragment}>
    <span class=${`state-pill ${cls}`} title=${evaluation.detail || outcome}>${outcome}</span>
    ${evaluation.detail && html`<div class="muted order-evaluation-detail" title=${evaluation.detail}>${evaluation.detail}</div>`}
  </${Fragment}>`;
}

function StandingOrderCapability({ capability }) {
  if (!capability) {
    return html`<${Fragment}>
      <span class="state-pill state-offline" title="Target harnesses could not be resolved">unknown</span>
      <div class="muted">target capability</div>
    </${Fragment}>`;
  }
  const value = capability;
  const status = value.status;
  const cls = status === 'supported' ? 'state-working' : status === 'degraded' ? 'state-awaiting' : 'state-error';
  return html`<${Fragment}>
    <span class=${`state-pill ${cls}`} title=${value.detail || status}>${status}</span>
    <div class="muted">${value.transport || 'none'}</div>
  </${Fragment}>`;
}

function StandingOrderRow({ order, actions }) {
  const summary = (order.summary || '').replace(/\s+/g, ' ').trim();
  const toggle = () => actions.toggleStandingOrder(order);
  const removeRow = () => actions.deleteStandingOrder(order);
  return html`<${AutomationRow} remove=${removeRow} data-key=${`standing-order-${order.id}`}>
    <td><${AutomationLight} item=${order} kind="standing order" onToggle=${toggle} reason=${order.disabled_reason} /></td>
    <td><span class="tag">📌 order</span></td>

    <td title=${summary}>
      <div class="rowname">${order.name} <small class="muted">#${order.id}</small></div>
      <div class="muted">${summary}</div>
      <div class="muted">revision ${order.revision || 1} · ${order.cadence || 'always'}
        ${Number(order.cooldown_seconds) > 0 ? ` · ${order.cooldown_seconds}s minimum interval` : ''}
        ${Number(order.debounce_seconds) > 0 ? ` · ${order.debounce_seconds}s trailing-edge debounce` : ''}</div>
      <${MadeBy} item=${order} />
    </td>
    <td>
      <${StandingOrderTarget} order=${order} />
      <div class="muted" title=${order.operator_authored ? 'Authored by the human operator' : idTooltip(order.owner_agent, order.owner_conv)}>
        by ${order.operator_authored ? 'the operator' : shortAgentId(order.owner_agent, order.owner_conv)}
      </div>
    </td>
    <td><${StandingOrderOutcome} evaluation=${order.last_evaluation} /></td>
    <td><span class="last-hook">${relTime(order.last_evaluation?.at || order.updated_at) || '—'}</span></td>
    <td>
      <div class="rowname">${order.trigger?.label || order.trigger?.event || '—'}</div>
      <div class="muted">requires ${order.timing || 'next-turn'}</div>
      <${StandingOrderCapability} capability=${order.capability} />
    </td>
    <td><div class="row-actions">
      <${Button} size="sm" onClick=${() => actions.openStandingOrderEdit(order)}
        title="Edit this standing order">edit<//>
      <${Button} size="sm" class=${order.enabled ? 'warn' : ''} onClick=${toggle}
        title=${order.enabled
          ? 'Disable this standing order'
          : order.disabled_reason && !pausedWithTrust(order)
            ? `Re-enable and clear automatic marker: ${order.disabled_reason}`
            : 'Re-enable this standing order'}>
        ${order.enabled ? 'disable' : 'enable'}
      <//>
      <${Button} size="sm" variant="ghost danger" onClick=${removeRow}
        title="Delete this standing order and its evaluation history">delete<//>
    </div></td>
  <//>`;
}

function ExportName({ job }) {
  const name = job.title || job.artifact_name;
  if (!name) return html`<span class="muted">(${job.preset || 'untitled'})</span>`;
  return html`<${Fragment}>
    <div class="rowname">${name}</div>
    ${job.title && job.artifact_name && html`<div class="muted">${job.artifact_name}</div>`}
  </${Fragment}>`;
}

function ExportStatus({ job }) {
  if (job.status === 'ready') return html`<span class="ej-status ready">✓ ready</span>`;
  if (job.status === 'failed') {
    return html`<${Fragment}>
      <span class="ej-status failed">✗ failed</span>
      ${job.error && html`<div class="ej-error ui-hint" title=${job.error}>${job.error}</div>`}
    </${Fragment}>`;
  }
  return html`<${ExportStepper} status=${job.status} />`;
}

function ExportRow({ job, actions }) {
  const settled = job.status === 'ready' || job.status === 'failed';
  const removeRow = () => actions.dismissExport(job);
  return html`<${AutomationRow} remove=${removeRow} data-key=${`export-${job.id}`}>
    <td>${!settled
      ? html`<span class="online" title="in flight">◐</span>`
      : job.status === 'ready'
        ? html`<span class="online" title="ready">●</span>`
        : html`<span class="offline" title="failed">○</span>`}</td>
    <td><span class="tag">📋 export</span></td>

    <td><${ExportName} job=${job} /><small class="muted">#${job.id}</small></td>
    <td><span class="rowname" title=${job.conv_id || ''}>${job.conv_label || '(unknown)'}</span></td>
    <td><${ExportStatus} job=${job} /></td>
    <td><span class="last-hook">${relTime(job.created_at) || '—'}</span></td>
    <td>${job.artifact_size ? fmtBytes(job.artifact_size) : html`<span class="muted">—</span>`}</td>
    <td><div class="row-actions">
      ${job.ready && html`<${Button} size="sm" onClick=${() => actions.downloadExport(job)} title="Download this export">⤓ download<//>`}
      <${Button} size="sm" variant="ghost danger" onClick=${removeRow}
        title="Dismiss — removes this export job from the list and deletes its file (if one was delivered)">dismiss<//>
    </div></td>
  <//>`;
}

function SortHead({ active, onSort }) {
  return html`<${TableHead} cols=${JOBS_COLS} activeCol=${active?.col} dir=${active?.dir} onSort=${onSort} />`;
}

function JobsPager({ state, paging, refresh, disabled = false }) {
  return html`<${Pager} layout="range" total=${paging.total || 0} offset=${paging.offset || 0} limit=${state.limit.value} disabled=${disabled}
    onAction=${(action) => { if (state.page(action, paging.total || 0)) void refresh(); }}
    sizes=${JOBS_PAGE_SIZES} sizeOption=${(size) => `${size}/page`} onPageSize=${(size) => { state.setPageSize(size); void refresh(); }} />`;
}

function EmptyJobs({ kind }) {
  if (kind === 'standing-order') {
    return html`<div class="empty">No standing orders yet. Use <strong>+ new standing order</strong>
      above to add a session-boundary reminder.</div>`;
  }
  if (kind === 'cron') {
    return html`<div class="empty">No cron jobs yet. Use <strong>
      <span class="cron-open-label-regular">+ new cron job</span>
      <span class="cron-open-label-wizard">⏳ Bind a recurring ritual</span></strong> above.
    </div>`;
  }
  if (kind === 'export') {
    return html`<div class="empty">No export jobs yet. Start one from an agent row's ⚙ menu →
      <strong>summary…</strong>.
    </div>`;
  }
  return html`<div class="empty">No exports, cron jobs, or standing orders yet. Agent exports appear here
    when started (an agent row's ⚙ menu → <strong>summary…</strong>); create a cron job with the <strong>
    <span class="cron-open-label-regular">+ new cron job</span>
    <span class="cron-open-label-wizard">⏳ Bind a recurring ritual</span></strong> button above.
  </div>`;
}

const JOB_KIND_COUNT_LABELS = {
  'export': ['export', 'exports'],
  cron: ['cron job', 'cron jobs'],
  'standing-order': ['standing order', 'standing orders'],
};

// FusedPeerJobs lists the other ticked nodes' automations under this node's
// (fused-jobs.js): one tbody per peer, headed by its node pill, its rows run
// through that node's routes. A peer that does not share them is locked.
function FusedPeerJobs({ state, fleet, active, triggersEnabled, confirm, notify, fetchFor }) {
  const fleetValue = fleet.fleet.value;
  const fused = fleet.fused.value;
  const peers = fleetValue && fused && !globalThis.__tclaudeRemoteNode ? tickedNodes(fleetValue, fused).filter((n) => !n.local) : [];
  const { byNode, reload } = usePeerJobs({ peers, params: state.params.value, active, ...(fetchFor ? { fetchFor } : {}) });
  const bound = useRef({});
  if (!peers.length) return null;
  const actionsFor = (node) => {
    if (!bound.current[node.id]) bound.current[node.id] = createPeerJobsActions(node, { confirm, notify, reload: () => reload(node.id), ...(fetchFor ? { fetchFor } : {}) });
    return bound.current[node.id];
  };
  return peers.map((node) => {
    const entry = byNode[node.id];
    return html`<tbody key=${node.id} class="fused-jobs-node" style=${`--nc:${node.color}`}>
      <tr class="fused-jobs-head"><td colspan=${JOBS_COLS.length}><${NodePill} node=${node} />
        ${!entry ? html` <span class="muted">loading…</span>`
          : entry.why ? html` <span class="muted">not shared</span> <${LockReason} why=${entry.why} />`
          : html` <span class="muted">${entry.rows.length} ${entry.rows.length === 1 ? 'automation' : 'automations'}</span>`}</td></tr>
      ${(entry?.rows || []).map((row) => row.kind === 'cron'
        ? html`<${CronRow} key=${`cron-${node.id}-${row.cron?.id}`} peer=${node.id} job=${row.cron || {}} actions=${actionsFor(node)} triggersEnabled=${triggersEnabled} />`
        : html`<${StandingOrderRow} key=${`standing-order-${node.id}-${row.order?.id}`} order=${row.order || {}} actions=${actionsFor(node)} />`)}
    </tbody>`;
  });
}

export function JobsApp({ state, actions, fleet = fleetState, activeTab = dashboardState.activeTab, confirm = shellConfirm, notify = shellToast, fetchFor = undefined }) {
  const current = state.view.value;
  const triggersKnown = current.dashboard != null;
  const triggersEnabled = triggersAvailable(current.dashboard);
  // Readable: offered, and this page may read the rules (a peer's page waits
  // for its snapshot; a restricted peer keeps them local). A remembered
  // Triggers view on a page that may not read them shows Automations. The
  // choice (this operator's own pref) heals away only where Automations is
  // this page's own view, on a node without Triggers: a restricted peer's
  // snapshot always says triggers_enabled false, and its page must not
  // forget what was chosen on this node's.
  const triggersReady = pageTriggersReadable(current.dashboard);
  const healsKind = pageShares('local_dashboard', { snapshot: current.dashboard });
  const subnavEntries = automationsSubnavEntries(current.dashboard);
  const displayKind = triggersKnown && !triggersReady && current.kind === 'trigger' ? 'all' : current.kind;
  // A fused view lists the other ticked nodes' automations after this node's.
  const fusedPeers = !!(fleet.fused.value && fleet.fleet.value && !globalThis.__tclaudeRemoteNode
    && tickedNodes(fleet.fleet.value, fleet.fused.value).some((n) => !n.local));
  const inputRef = useRef(null);
  const refreshTimer = useRef(null);
  useEffect(() => () => clearTimeout(refreshTimer.current), []);
  useEffect(() => {
    if (!triggersKnown || triggersEnabled || !healsKind || current.kind !== 'trigger') return;
    if (state.setKind('all')) void actions.refresh();
    document.dispatchEvent(new CustomEvent('tclaude:navigated', {
      detail: { location: state.location.value },
    }));
  }, [triggersKnown, triggersEnabled, healsKind, current.kind]);

  const queueRefresh = () => {
    clearTimeout(refreshTimer.current);
    refreshTimer.current = setTimeout(() => void actions.refresh(), 250);
  };
  const onQuery = (value) => {
    state.setQuery(value);
    queueRefresh();
  };
  const paging = current.paging;
  const total = paging.total || 0;
  const totalAll = paging.total_unfiltered || 0;
  // Triggers and wheels have views of their own, with their own filter.
  const ownView = displayKind === 'trigger' || displayKind === 'wheel';
  const filtered = current.query || Object.values(current.filters).some(Boolean);
  const count = ownView || !current.request.hasLoaded ? '' : filtered
    ? `${total} / ${totalAll}`
    : `${totalAll} ${displayKind === 'all'
      ? `item${totalAll === 1 ? '' : 's'}`
      : JOB_KIND_COUNT_LABELS[displayKind][totalAll === 1 ? 0 : 1]}`;

  const activateKind = (value) => {
    if (state.setKind(value)) void actions.refresh();
    document.dispatchEvent(new CustomEvent('tclaude:navigated', {
      detail: { location: state.location.value },
    }));
  };
  const selectEntry = (key) => {
    if (key === PROCESSES_SUBTAB) openAutomationsEntry(key);
    else activateKind(key);
  };

  return html`<div class="jobs-island">
    <${AutomationsSubnav} entries=${subnavEntries} active=${displayKind} onSelect=${selectEntry} />
    <div class="jobs-browser">
    ${!ownView && html`<${JobFilters} state=${state} refresh=${actions.refresh} />`}
    <div class="jobs-results">
    ${!ownView && html`<div class="filter-bar">
      <${Input} domRef=${inputRef} id="filter-jobs" aria-label="Filter automations"
        placeholder="Search name, agent, message, status or ID…"
        autocomplete="off" spellcheck=${false} value=${current.query}
        onInput=${(event) => onQuery(event.currentTarget.value)} />
      <span class="filter-count" id="filter-jobs-count" aria-live="polite">${count}</span>
      <button data-ui-exempt class="clear-filter" id="filter-jobs-clear" title="Clear filter" aria-label="Clear automation filter"
        onClick=${() => { onQuery(''); inputRef.current?.focus(); }}>×</button>
      <span class="spacer"></span>
      ${(displayKind === 'all' || displayKind === 'cron') && html`
        <${Button} id="cron-create-open" variant="primary" title="Schedule a new recurring cron job"
          onClick=${() => actions.openCronCreate({})}>
          <span class="cron-open-label-regular">+ new cron job</span>
          <span class="cron-open-label-wizard">⏳ Bind a recurring ritual</span>
        <//>`}
      ${(displayKind === 'all' || displayKind === 'standing-order') && html`
        <${Button} id="standing-order-create-open" variant="primary"
          title="Create a standing instruction triggered at session boundaries"
          onClick=${() => actions.openStandingOrderCreate({})}>+ new standing order<//>`}
      ${displayKind === 'all' && html`
        <${Button} id="wheel-create-open-all" title="Make a wheel of context: reminder messages a cron job or trigger draws from"
          onClick=${() => actions.openWheelCreate()}>🎡 new wheel<//>`}
    </div>`}
    ${displayKind === 'wheel' ? html`<${WheelsWorkspace} state=${state} actions=${actions} notify=${notify} />`
    : displayKind === 'trigger' ? (triggersReady
      ? html`<${TriggerWorkspace} state=${state} actions=${actions} />`
      : html`<div class="empty">Loading triggers…</div>`) : html`<${Fragment}>
    <${AsyncLoadState} label=${displayKind === 'all' ? 'Automations' : JOB_KIND_COUNT_LABELS[displayKind][1]} request=${current.request}
      retry=${() => void actions.refresh()} errorClass="jobs-error ui-error-box" />
    ${current.request.hasLoaded && (total > 0 || state.offset.value > 0) && html`<${JobsPager} state=${state} paging=${paging} refresh=${actions.refresh}
      disabled=${(paging.offset || 0) !== state.offset.value} />`}
    <div id="jobs-list" aria-busy=${!current.request.hasLoaded && current.request.phase === 'loading' ? 'true' : 'false'}>
      ${!current.request.hasLoaded
        ? null
        : current.rows.length === 0 && !fusedPeers
          ? filtered ? html`<div class="empty">No matching automations. Try a different search or reset the filters.</div>`
            : html`<${EmptyJobs} kind=${displayKind} />`
          : html`<${Fragment}>
            <table>
              <${SortHead} active=${current.sort} onSort=${(col) => { state.cycleSort(col); void actions.refresh(); }} />
              <tbody>${current.rows.map((row) => row.kind === 'cron'
                ? html`<${CronRow} key=${`cron-${row.cron?.id}`} job=${row.cron || {}} actions=${actions}
                    triggersEnabled=${triggersEnabled} />`
                : row.kind === 'standing-order'
                  ? html`<${StandingOrderRow} key=${`standing-order-${row.order?.id}`}
                    order=${row.order || {}} actions=${actions} />`
                  : html`<${ExportRow} key=${`export-${row.export?.id}`} job=${row.export || {}} actions=${actions} />`
              )}</tbody>
              <${FusedPeerJobs} state=${state} fleet=${fleet} active=${activeTab.value === 'jobs'} triggersEnabled=${triggersEnabled}
                confirm=${confirm} notify=${notify} fetchFor=${fetchFor} />
            </table>

          </${Fragment}>`}
    </div></${Fragment}>`}
    </div></div>
  </div>`;
}

export function JobsBadge({ state }) {
  const count = state.view.value.activeExports;
  return html`<span id="jobs-badge" class="tab-badge ui-badge" hidden=${count === 0}>${count}</span>`;
}

export function mountJobsIsland({
  host, badgeHost, dialogHost, state, actions, confirmDiscard, registerCleanup,
}) {
  state.initialize();
  const restore = (event) => {
    const loc = event.detail?.location;
    if (loc?.tab === 'jobs' && state.applyLocation(loc)) void actions.refresh();
  };
  document.addEventListener('tclaude:restore-location', restore);
  registerCleanup(() => document.removeEventListener('tclaude:restore-location', restore));
  const controller = {
    openCreate: state.openCronCreate,
    openEdit: state.openCronEdit,
    openDuplicate: state.openCronDuplicate,
    openStandingOrderCreate: state.openStandingOrderCreate,
    openStandingOrderEdit: state.openStandingOrderEdit,
    openTriggerCreate: state.openTriggerCreate,
    openTriggerEdit: state.openTriggerEdit,
    openWheelCreate: state.openWheelCreate,
    openWheelEdit: state.openWheelEdit,
    actions,
  };
  let unregister = null;
  let cleaned = false;
  const cleanup = () => {
    if (cleaned) return;
    const failures = [];
    const attempt = (step) => { try { step(); } catch (error) { failures.push(error); } };
    attempt(() => { unregister?.(); unregister = null; });
    attempt(() => state.closeCronDialog());
    attempt(() => state.closeStandingOrderDialog());
    attempt(() => state.closeTriggerDialog());
    attempt(() => state.closeWheelDialog());
    attempt(() => render(null, dialogHost));
    attempt(() => render(null, badgeHost));
    attempt(() => render(null, host));
    if (failures.length) throw new AggregateError(failures, 'Jobs cleanup failed');
    cleaned = true;
  };
  try {
    unregister = registerJobsController(controller);
    render(html`<${JobsApp} state=${state} actions=${actions} />`, host);
    render(html`<${JobsBadge} state=${state} />`, badgeHost);
    render(html`<${Fragment}>
      <${JobsCronDialogRoot} state=${state} actions=${actions} confirmDiscard=${confirmDiscard}/>
      <${JobsStandingOrderDialogRoot} state=${state} actions=${actions} confirmDiscard=${confirmDiscard}/>
      <${TriggerDialogRoot} state=${state} actions=${actions}/>
      <${WheelDialogRoot} state=${state} actions=${actions} confirmDiscard=${confirmDiscard}/>
    </${Fragment}>` , dialogHost);
    registerCleanup(cleanup);
  } catch (error) {
    try { cleanup(); } catch (cleanupError) {
      throw new AggregateError([error, cleanupError], 'Jobs initialization failed');
    }
    throw error;
  }
}
