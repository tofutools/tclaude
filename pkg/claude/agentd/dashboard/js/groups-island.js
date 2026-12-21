import { h, render } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { GROUP_VIEW_OPTIONS } from './groups-state.js';
import { GroupsNativeList } from './groups-list.js';
import { GroupStandingOrdersDialog } from './groups-standing-orders-dialog.js';
import { GroupsInteractionProvider } from './groups-interactions.js';
import { ConversationSearchPanel } from './conversation-search.js';
import { syncBotAnimations, syncWizardOrbit } from './helpers.js';
import { isWizardActive } from './slop.js';
import {
  RunKindFilter, focusRun, groupsShowRuns, useGroupsFocusRestore,
} from './groups-focus.js';
import { GroupsProcessesFocus } from './groups-processes.js';
import { processContext } from './process-context.js';
import { ViewMenu, ViewMenuHeading, ViewMenuSep, ViewToggle } from './view-menu.js';
import { Button, Input } from './ui-components.js';
import { processesAvailable, triggersReadable } from './feature-availability.js';
import { pageShares } from './peer-view-limits.js';
import { groupAutomations, useGroupAutomationsLoader } from './group-automations-store.js';

const html = htm.bind(h);

// The Groups island stays mounted while the cosmetic theme cycles. Copy pairs
// switch through CSS, but placeholder/title/aria attributes are single-valued
// and the native list chooses them at render time, so both bounded
// components subscribe to the wizard edge and repaint immediately.
export function useWizardTheme() {
  const [wizard, setWizard] = useState(isWizardActive());
  useEffect(() => {
    const onWizard = (event) => setWizard(
      event.detail?.active == null ? isWizardActive() : Boolean(event.detail.active),
    );
    document.addEventListener('tclaude:wizard', onWizard);
    return () => document.removeEventListener('tclaude:wizard', onWizard);
  }, []);
  return wizard;
}

function ViewOption({ option, state, queueRefresh, wizard }) {
  return html`<${ViewToggle}
    id=${`filter-groups-${option.key}`}
    checked=${state.visibility.value[option.key]}
    title=${wizard ? (option.wizardTitle || option.title) : option.title}
    onChange=${(checked) => {
      state.setVisible(option.key, checked);
      queueRefresh();
    }}
  ><span class="theme-copy-regular">${option.label}</span><span class="theme-copy-wizard">${option.wizardLabel || option.label}</span><//>`;
}

function ColumnLabel({ column }) {
  if (!column.wizardLabel) return column.label;
  return html`
    <span class="theme-copy-regular">${column.label}</span>
    <span class="theme-copy-wizard">${column.wizardLabel}</span>
  `;
}

export function GroupsControls({ state, actions }) {
  const inputRef = useRef(null);
  const refreshTimer = useRef(null);
  // While the fused Groups view is on screen these controls drive it, and
  // count what it lists.
  const listed = state.listed.value;
  const current = listed ? { ...state.view.value, ...listed } : state.view.value;
  const badge = state.deviationCount.value;
  const columns = state.columnOptions.value;
  const wizard = useWizardTheme();
  useGroupsFocusRestore(state);

  const queueRefresh = () => {
    clearTimeout(refreshTimer.current);
    refreshTimer.current = setTimeout(() => void actions.refresh(), 250);
  };

  useEffect(() => () => clearTimeout(refreshTimer.current), []);

  // The match count and × live inside the search box, shown only while
  // filtering. The count's live region stays mounted (hidden, empty) so the
  // first count after typing is announced.
  const filtering = Boolean(current.query);

  return html`
    <span class=${`groups-search${filtering ? ' filtering' : ''}`}>
      <span class="groups-search-icon" aria-hidden="true">🔍</span>
      <${Input}
        domRef=${inputRef}
        id="filter-groups"
        aria-label=${wizard ? 'Filter parties' : 'Filter groups'}
        placeholder=${wizard ? 'Filter parties & heroes' : 'Filter groups & members'}
        title=${wizard
          ? 'Matches party name + hero title/class/lore/grove/branch'
          : 'Matches group name + member title/role/descr/cwd/branch'}
        autocomplete="off"
        spellcheck=${false}
        value=${current.query}
        onInput=${(event) => {
          state.setQuery(event.currentTarget.value);
          queueRefresh();
        }}
      />
      <span class="filter-count" id="filter-groups-count" aria-live="polite" hidden=${!filtering}
        title=${wizard ? 'Parties shown / all parties' : 'Groups shown / all groups'}
      >${filtering ? `${current.shownReal} / ${current.total}` : ''}</span>
      ${filtering && html`
        <button data-ui-exempt
          class="clear-filter"
          id="filter-groups-clear"
          type="button"
          title=${wizard ? 'Clear party filter' : 'Clear filter'}
          aria-label=${wizard ? 'Clear party filter' : 'Clear group filter'}
          onClick=${() => {
            state.setQuery('');
            queueRefresh();
            inputRef.current?.focus();
          }}
        >×</button>
      `}
    </span>
    ${conversationSearchAvailable() && html`
      ${/* Ghost by operator exception: this toolbar toggle stays quiet. */ ''}
      <${Button} size="sm" variant="ghost" id="conversation-search-toggle" class="view-btn"
        aria-expanded=${state.contentSearchOpen.value ? 'true' : 'false'}
        title=${wizard ? 'Search the words inside past scrolls' : 'Search the text of past conversations'}
        onClick=${() => { state.contentSearchOpen.value = !state.contentSearchOpen.value; }}
      >${wizard ? '📜 search scrolls' : '📜 search conversations'}<//>
    `}
    ${/* Ghost by operator exception: the view trigger stays quiet. */ ''}
    <${ViewMenu}
      open=${state.viewOpen.value}
      onOpenChange=${(open) => { state.viewOpen.value = open; }}
      label="▾ view"
      badge=${badge}
      variant="ghost"
      ids=${{ button: 'filter-groups-view-btn', menu: 'filter-groups-view-menu', badge: 'filter-groups-view-badge' }}
      title=${wizard
        ? 'Choose which heroes and ethereal parties to show on this tab'
        : 'Choose which members and virtual groups to show on this tab'}
    >
      ${GROUP_VIEW_OPTIONS.map((option) => html`
        <${ViewOption}
          key=${option.key}
          option=${option}
          state=${state}
          queueRefresh=${queueRefresh}
          wizard=${wizard}
        />
      `)}
      <${ViewMenuSep} />
      <${ViewMenuHeading}
        title="Show or hide individual columns in the member tables. The Name and controls columns always stay. Hiding the ID column moves its agent-id / conv-id hover onto the Name."
      >Columns<//>
      <div id="filter-groups-cols" class="view-cols">
        ${columns.map((column) => html`
          <${ViewToggle}
            key=${column.key}
            id=${`filter-groups-col-${column.key}`}
            checked=${column.shown}
            title=${`Show the "${wizard && column.wizardLabel ? column.wizardLabel : column.label}" column`}
            onChange=${(checked) => state.setColumnShown(column.key, checked)}
          ><${ColumnLabel} column=${column} /><//>
        `)}
      </div>
      <${RunKindFilter} state=${state} wizard=${wizard} />
    <//>
  `;
}

// The search reads this node's own transcripts, so a page showing another node
// or the fused view has nothing to offer: the daemon keeps the route local.
function conversationSearchAvailable() {
  const root = document.documentElement.classList;
  return !root.contains('remote-node') && !root.contains('scope-fused');
}

// useGroupsTableControls wires the member tables' sort headers and the
// virtual groups' pagers under `host`.
export function useGroupsTableControls(host, state, actions) {
  useEffect(() => {
    if (!host) return undefined;
    const onClick = (event) => {
      const sortHeader = event.target.closest('th[data-sort-table]');
      if (sortHeader && host.contains(sortHeader)) {
        actions.sort(sortHeader.dataset.sortTable, sortHeader.dataset.sortCol);
        return;
      }
      const pager = event.target.closest('button[data-pager]');
      // A peer's list pager (data-node) is the fused view's (usePeerLists).
      if (!pager || pager.disabled || pager.dataset.node || !host.contains(pager)) return;
      const kind = pager.dataset.list;
      const total = state.snapshot.value?.paging?.[kind]?.total || 0;
      actions.page(kind, pager.dataset.pager, total);
    };
    const onChange = (event) => {
      const pager = event.target.closest('select[data-pager="size"]');
      if (!pager || !host.contains(pager)) return;
      actions.setPageSize(pager.dataset.list, pager.value);
    };
    host.addEventListener('click', onClick);
    host.addEventListener('change', onChange);
    return () => {
      host.removeEventListener('click', onClick);
      host.removeEventListener('change', onChange);
    };
  }, [host]);
}

// useGroupsHover is the group header the pointer is over, under `host`.
// Hover is local Groups presentation state. Delegate from the stable island
// host so keyed group nodes can move across polls without acquiring their
// own listeners. relatedTarget suppresses churn while the pointer moves
// between descendants of the same summary.
export function useGroupsHover(host, groups) {
  const [hoveredGroupKey, setHoveredGroupKey] = useState(null);
  useEffect(() => {
    if (!host) return undefined;
    const summaryFor = (node) => node?.closest?.('.group-box[data-group-key] > .group-summary') || null;
    const onMouseOver = (event) => {
      const summary = summaryFor(event.target);
      if (summary === summaryFor(event.relatedTarget)) return;
      setHoveredGroupKey(summary?.parentElement?.getAttribute('data-group-key') || null);
    };
    const onMouseLeave = () => setHoveredGroupKey(null);
    host.addEventListener('mouseover', onMouseOver);
    host.addEventListener('mouseleave', onMouseLeave);
    return () => {
      host.removeEventListener('mouseover', onMouseOver);
      host.removeEventListener('mouseleave', onMouseLeave);
    };
  }, [host]);

  useEffect(() => {
    if (!hoveredGroupKey) return;
    const present = groups.some((group) =>
      (group.key || group.name) === hoveredGroupKey);
    if (!present) setHoveredGroupKey(null);
  }, [groups, hoveredGroupKey]);
  return hoveredGroupKey;
}

// GroupsLensList is the Groups listing: the one groups tree, framed so each
// group card shows its sections (Agents, Processes, ...) wherever processes
// are available, else the bare tree of member tables. One node's Groups view
// and the fused Groups view both render it, from their own groups, snapshot
// and actions; `rosters` are the groups as the run context names them (see
// groups-process-scope.js).
export function GroupsLensList({
  state, groups, rosters, snapshot, actions, triggers = [], hoveredGroupKey = null, processSource = undefined, wizard,
  showRuns = groupsShowRuns(state),
}) {
  const tree = html`<${GroupsNativeList} groups=${groups} snapshot=${snapshot} actions=${actions}
    triggers=${triggers} hoveredGroupKey=${hoveredGroupKey} />`;
  if (!showRuns) return tree;
  return html`<${GroupsProcessesFocus} groups=${groups} allGroups=${rosters} wizard=${wizard}
    filter=${state.processFilter.value} source=${processSource} fused
    focusedRun=${state.focusedRun.value} onFocusRun=${(run, options) => focusRun(state, run, options)}>${tree}<//>`;
}

export function GroupsList({ host, state, actions, processSource = undefined }) {
  const wizard = useWizardTheme();
  const current = state.view.value;
  // A peer view reads triggers only where the peer lets it (not at all
  // below unrestricted trust): no request, so no refusal to report. Cron
  // jobs and standing orders are the Automations tab's (local_dashboard).
  const triggersEnabled = triggersReadable(state.snapshot.value);
  const jobsEnabled = pageShares('local_dashboard', { snapshot: state.snapshot.value });
  useGroupAutomationsLoader({ jobsEnabled, triggersEnabled, actions });
  const triggers = groupAutomations.value.triggers;

  useEffect(() => {
    syncBotAnimations();
    syncWizardOrbit();
  });

  useGroupsTableControls(host, state, actions);
  const hoveredGroupKey = useGroupsHover(host, current.groups);

  // The process context feeds the Processes sections and the G1 header chips
  // and row badges. One fetch per snapshot poll.
  const processesEnabled = processesAvailable(state.snapshot.value);
  useEffect(() => {
    if (!processesEnabled) return undefined;
    const source = processSource || processContext;
    void source.refresh();
    const poll = () => { void source.refresh(); };
    document.addEventListener('tclaude:snapshot', poll);
    return () => document.removeEventListener('tclaude:snapshot', poll);
  }, [processesEnabled, processSource]);
  // The Process member column is available only where processes are
  // (body.hide-processes, which signals cannot track), so the column menu's
  // cached options recompute when that flips, as on a switch to a peer.
  const processesSeen = useRef(processesEnabled);
  useEffect(() => {
    if (processesSeen.current === processesEnabled) return;
    processesSeen.current = processesEnabled;
    state.rerender();
  }, [processesEnabled]);

  // While fused this list is hidden and the fused Groups view
  // (fleet-merged-island.js) shows the standing-orders dialog and the runs:
  // one copy only, so a process start handed to a group (takeProcessStart)
  // opens where it is seen.
  return html`<${GroupsInteractionProvider}>
    <${BrokerRefusalNotice} snapshot=${state.snapshot.value} />
    ${state.contentSearchOpen.value && conversationSearchAvailable() && html`
      <${ConversationSearchPanel} wizard=${wizard} onClose=${() => { state.contentSearchOpen.value = false; }} />
    `}
    <${GroupsLensList} state=${state} groups=${current.groups} rosters=${state.snapshot.value?.groups} snapshot=${state.snapshot.value}
      actions=${actions} triggers=${triggers} hoveredGroupKey=${hoveredGroupKey} processSource=${processSource} wizard=${wizard}
      showRuns=${!state.listed.value && groupsShowRuns(state)} />
    ${state.standingOrdersDialog.value && !state.standingOrdersDialog.value.node && !document.documentElement.classList.contains('scope-fused') && html`
      <${GroupStandingOrdersDialog}
        key=${state.standingOrdersDialog.value.launchID}
        descriptor=${state.standingOrdersDialog.value}
        actions=${actions}
      />
    `}
  <//>`;
}

// BrokerRefusalNotice is the machine-level half of TCL-761, and the reason
// the per-agent 🚫 badge is not the whole feature.
//
// Two things it covers that a badge cannot. First, refusals the daemon could
// not place on any row at all — a brokered caller whose process ancestry
// reaches no recorded session. Second, and less obvious: a badge is attached
// to the row the daemon RESOLVED, which in the pid-reuse case is a dead
// session — so it can be recorded and then drawn nowhere, because the
// operator hides offline agents or that conv was never in a group. The total
// makes the condition visible even then.
//
// It names the agent and the daemon's reason (broker_refusals_recent). An
// agent the daemon resolved is named outright; one the refused caller only
// CLAIMED is named labelled "(claimed, unverified)" — operator ruling, Dec
// 2026 (broker_refusals.go). A claim never decides which row gets a badge,
// so a forger can put a name here, labelled, but cannot mark a peer's row.
// Text only: names and details render as text, never markup.
//
// The × dismisses the instance on screen. The daemon keeps the dismissal (not
// localStorage, whose origin changes with the dashboard port) and brings the
// notice back as soon as a newer refusal is recorded; per-row badges stay.
export function BrokerRefusalNotice({ snapshot }) {
  const total = Number(snapshot?.broker_refusals_total || 0);
  const unplaceable = Number(snapshot?.broker_refusals_unplaceable || 0);
  // Hide at once on click rather than waiting for the next 2s poll; cleared
  // when the counts change, so a newer refusal shows without delay.
  const [dismissedAt, setDismissedAt] = useState(null);
  const [open, setOpen] = useState(false);
  const key = `${total}/${unplaceable}`;
  if (dismissedAt !== null && dismissedAt !== key) setDismissedAt(null);
  if (dismissedAt === key) return null;
  // A harness can race one final callback against teardown after its session
  // row has gone away. That caller is necessarily unplaceable, and one lost
  // teardown event is not evidence that a live agent's telemetry is stuck.
  // Wait for a repeat before raising the machine-wide alarm. A refusal the
  // daemon DID place remains immediately actionable: it means a caller was
  // resolved to a row that disagreed with its claim, and that row may be
  // hidden even though its per-agent badge was recorded.
  const attributed = Math.max(0, total - unplaceable);
  if (!(total > 0 && (attributed > 0 || unplaceable > 1))) return null;
  const plural = total === 1 ? '' : 's';
  const recent = Array.isArray(snapshot?.broker_refusals_recent) ? snapshot.broker_refusals_recent : [];
  const title = 'These callbacks carry telemetry — status, cost, context, directory — for some agent, and it is being dropped;'
    + ' the affected agent keeps working, so nothing else on the dashboard will look wrong.'
    + ' agentd identifies a brokered caller by walking its process ancestry to a recorded session.'
    + ' An agent it resolved that way is named and its row is marked 🚫. An agent the refused caller only claimed is named “(claimed, unverified)” and its row is not marked: the claim is the very thing agentd could not verify.'
    + ' The daemon log records each refusal with the caller pid.';
  const dismiss = async () => {
    setDismissedAt(key);
    try {
      const r = await fetch('/api/broker-refusals/dismiss', { method: 'POST', credentials: 'same-origin' });
      if (!r.ok) throw new Error(await r.text());
    } catch (err) {
      console.warn('dismissing the broker refusal notice failed', err);
      setDismissedAt(null);
    }
  };
  const close = html`<button data-ui-exempt type="button" class="broker-refusal-notice-dismiss" aria-label="Dismiss this warning"
      title="Dismiss this warning. It comes back if agentd refuses another callback." onClick=${dismiss}>×</button>`;
  if (!recent.length) {
    // A daemon that sends no details: the count, as before.
    const detail = unplaceable === total
      ? ` from ${total === 1 ? 'a caller' : 'callers'} it could not place at all`
      : unplaceable > 0
        ? ` (${unplaceable} from callers it could not place at all)`
        : '';
    return html`<div class="broker-refusal-notice" role="status" title=${title}>
      <span class="broker-refusal-notice-glyph" aria-hidden="true">🚫</span>
      <span>agentd refused ${total} brokered callback${plural}${detail} in the last 15 minutes — telemetry for at least one agent is being lost. Look for a 🚫 on an agent row; if there is none, the affected row is hidden or unplaceable, and the daemon log has the caller pid.</span>
      ${close}
    </div>`;
  }
  const newest = recent[0];
  const reasons = new Set(recent.map((r) => r.reason));
  return html`<div class="broker-refusal-notice" role="status" title=${title}>
    <span class="broker-refusal-notice-glyph" aria-hidden="true">🚫</span>
    <span class="broker-refusal-notice-body">agentd refused ${total} brokered callback${plural} in the last 15 minutes — telemetry for <${BrokerRefusalSubjects} recent=${recent} /> is being lost.
      ${' '}<span class="broker-refusal-reason">Reason: ${newest.reason}</span>${' '}<span class="broker-refusal-hint">(${newest.hint})</span>.${reasons.size > 1 ? ` ${reasons.size - 1} other reason${reasons.size === 2 ? '' : 's'} in the details.` : ''}
      ${' '}<button data-ui-exempt type="button" class="broker-refusal-notice-toggle" aria-expanded=${open ? 'true' : 'false'}
        onClick=${() => setOpen(!open)}>${open ? 'Hide details ▴' : 'Details ▾'}</button>
      ${open && html`<${BrokerRefusalDetails} recent=${recent} />`}
    </span>
    ${close}
  </div>`;
}

// brokerRefusalAgentKey groups refusals by the agent they name and whether
// the daemon verified it.
function brokerRefusalAgentKey(r) {
  return `${r.agent_verified ? 'v' : 'c'}:${r.agent_id || r.agent || ''}`;
}

// BrokerRefusalSubjects names the agents behind the refusals, newest first:
// verified ones plainly, claimed ones labelled unverified.
function BrokerRefusalSubjects({ recent }) {
  const seen = new Map();
  let unnamed = false;
  for (const r of recent) {
    if (!r.agent) { unnamed = true; continue; }
    const k = brokerRefusalAgentKey(r);
    if (!seen.has(k)) seen.set(k, r);
  }
  const named = [...seen.values()];
  if (!named.length) return 'at least one agent';
  const shown = named.slice(0, 3);
  const extra = named.length - shown.length + (unnamed ? 1 : 0);
  return html`${shown.map((r, i) => html`${i > 0 ? (i === shown.length - 1 && !extra ? ' and ' : ', ') : ''}<span class="broker-refusal-agent">${r.agent}</span>${r.agent_verified ? '' : html` <span class="broker-refusal-unverified">(claimed, unverified)</span>`}`)}${extra > 0 ? ` and ${extra} more` : ''}`;
}

function brokerRefusalClock(at) {
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleTimeString([], { hour12: false });
}

// BrokerRefusalDetails lists each refusal: when, which callback, the agent
// (claimed or verified), the caller pid and the daemon's reason.
function BrokerRefusalDetails({ recent }) {
  return html`<div class="broker-refusal-details">
    ${recent.map((r) => html`<div class="broker-refusal-detail">
      <span>${brokerRefusalClock(r.at)}</span>
      <span>${r.event ? `hook ${r.event}` : 'statusline'}</span>
      <span>${r.agent ? (r.agent_verified ? r.agent : `claims ${r.agent}`) : 'unnamed caller'}</span>
      <span>caller pid ${r.caller_pid}</span>
      <span title=${r.detail || ''}>${r.reason}</span>
    </div>`)}
  </div>`;
}

export function mountGroupsIsland({
  filterHost, listHost, state, actions, registerCleanup,
}) {
  state.initialize();
  render(html`<${GroupsControls} state=${state} actions=${actions} />`, filterHost);
  registerCleanup(() => render(null, filterHost));
  render(html`
    <${GroupsList}
      host=${listHost}
      state=${state}
      actions=${actions}
    />
  `, listHost);
  registerCleanup(() => render(null, listHost));
}
