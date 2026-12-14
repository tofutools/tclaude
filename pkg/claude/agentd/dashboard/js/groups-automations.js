// groups-automations.js -- a group's Automations: one of the group's regular
// sections (FusedSection, like Task board and Links), listing the cron jobs,
// standing orders and trigger rules that act on the group or one of its
// members (group-automations-model.js), plus the ⏱ chips that show, on each
// member row, how many address that member.
//
// It shares the Links section's mechanics: the blue ＋ (a new cron job for
// the group, the group menu's "⏰ schedule…") sits in the table header's
// untitled first cell while open and on the section line while folded; each
// row's 🗑 deletes behind the Automations tab's confirmation, and so does
// dragging the row onto the shared trash bin. The simple controls run in
// place (run now, enable/disable); ✎ opens the Automations tab's own editor
// for that row (jobs-controller.js), so there is one editor, not two.
//
// Global standing orders and triggers act on every group: they are listed,
// labelled and dimmed, and only their editor is offered here.
//
// A ⏱ chip opens a popover with its rows' switch, ▶ and ✎ in place, and
// "show in section" (a member's narrows the section to that member, the
// other rows dimming) and "＋ add" (a new cron job for that member, or the
// group). ✎ on an editor with more than a few fields (a spawn cron, a
// trigger rule, a standing order with conditions) docks that editor at the
// right edge (the drawer) rather than centring it, so the group stays in
// view.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Menu, MenuItem, MenuSep, Switch } from './ui-components.js';
import { FusedSection } from './groups-processes.js';
import { ResourceTable } from './groups-resources.js';
import { PencilIcon, TrashIcon } from './row-icons.js';
import { registerResourceRemover } from './resource-dnd.js';
import { applySortState, tableSortState, timestampSortValue } from './sort.js';
import { relTime } from './helpers.js';
import { isWizardActive } from './slop.js';
import {
  jobsControllerReady, openAutomationEdit, openCronCreateModal, openStandingOrderCreateModal, openTriggerCreateModal, openWheelCreateModal, runJobsAction,
} from './jobs-controller.js';
import { useDismissablePopover } from './hover-popover.js';
import { announceFusedSections, setFusedSectionOpen } from './groups-fused-sections.js';
import {
  automationCounts, automationsSummary, groupAutomationRows, memberAgentKey,
} from './group-automations-model.js';
import { automationFilter, groupAutomations, setAutomationFilter } from './group-automations-store.js';

const html = htm.bind(h);

// AUTOMATIONS_UNFOLDED_MAX is the most rows a section shows open by default.
export const AUTOMATIONS_UNFOLDED_MAX = 3;

export function automationsSectionAuto(count) {
  return count <= AUTOMATIONS_UNFOLDED_MAX;
}

export const AUTOMATION_COLS = Object.freeze([
  { key: 'ctl', label: '' },
  { key: 'name', label: 'Name', col: 'name' },
  { key: 'kind', label: 'Kind', col: 'kind' },
  { key: 'agent', label: 'Agent', col: 'agent' },
  { key: 'when', label: 'When', col: 'when' },
  { key: 'time', label: 'Next / last', col: 'time' },
  { key: 'on', label: 'On', col: 'on' },
]);

export const AUTOMATION_SORT = 'groupautomations';

const AUTOMATION_ACCESSORS = Object.freeze({
  name: (r) => r.name, kind: (r) => r.kind, agent: (r) => r.agentLabel || null, when: (r) => r.when || null,
  time: (r) => timestampSortValue(r.next || r.last), on: (r) => (r.enabled ? 1 : 0),
});

const KIND_LABEL = Object.freeze({ cron: 'cron', 'standing-order': 'standing', trigger: 'trigger', wheel: 'wheel' });
const ACTIONS = Object.freeze({
  cron: { toggle: 'toggleCron', remove: 'deleteCron', run: 'runCron' },
  'standing-order': { toggle: 'toggleStandingOrder', remove: 'deleteStandingOrder' },
  trigger: { toggle: 'toggleTrigger', remove: 'deleteTrigger' },
  wheel: { toggle: 'toggleWheel', remove: 'deleteWheel' },
});

// isLocalGroup: the page's own group, whose cron jobs and standing orders
// the store holds (in the fused fleet view, home: this node's groups on its
// own page; another node's group shows that node's triggers only).
export function isLocalGroup(group) {
  return !group?.fleet_node || !!group.fleet_node.home;
}

// groupRowsFor is group's rows from the store and the node's trigger rules.
export function groupRowsFor(group, triggers, data = groupAutomations.value) {
  const local = isLocalGroup(group);
  const own = (triggers || []).filter((rule) => !group.fleet_node || rule.fleet_node === group.fleet_node.id);
  return groupAutomationRows(group, {
    crons: local ? data.crons : [], orders: local ? data.orders : [], triggers: own, wheels: local ? (data.wheels || []) : [],
  });
}

// untilText is a future instant as "in 12m" (relTime is for the past).
export function untilText(iso, now = Date.now()) {
  const at = new Date(iso).getTime();
  if (!Number.isFinite(at)) return '';
  const s = Math.max(0, Math.round((at - now) / 1000));
  if (s < 60) return 'due now';
  if (s < 3600) return `in ${Math.floor(s / 60)}m`;
  if (s < 86400) return `in ${Math.floor(s / 3600)}h`;
  return `in ${Math.floor(s / 86400)}d`;
}

function act(name, item) {
  return Promise.resolve(runJobsAction(name, item)).catch(() => false);
}

function revealSection(groupName, doc = document) {
  setFusedSectionOpen(groupName, 'automations', true);
  announceFusedSections();
  const reveal = () => {
    const el = doc.querySelector(`[data-group-automations="${String(groupName).replace(/["\\]/g, '\\$&')}"]`);
    el?.scrollIntoView?.({ block: 'nearest', behavior: 'smooth' });
  };
  if (typeof requestAnimationFrame === 'function') requestAnimationFrame(() => requestAnimationFrame(reveal));
  else reveal();
}

// showGroupAutomations unfolds group's section, narrowed to agentKey ('' for
// every row): what the ⏱ chips do.
export function showGroupAutomations(groupName, agentKey = '', doc = document) {
  setAutomationFilter(groupName, agentKey);
  revealSection(groupName, doc);
}

// memberCounts is group's per-member counts, worked out once per store read
// and group rather than once per member row.
const memberCountCache = new WeakMap();
function memberCounts(group, data = groupAutomations.value) {
  let byGroup = memberCountCache.get(data);
  if (!byGroup) { byGroup = new WeakMap(); memberCountCache.set(data, byGroup); }
  let counts = byGroup.get(group);
  if (!counts) { counts = automationCounts(groupRowsFor(group, [], data)); byGroup.set(group, counts); }
  return counts;
}

// ClockIcon is the automations clock: a line icon in the text's colour, not
// the ⏱ glyph, which sits high beside the count in most fonts. Its chip,
// popover title and filter pill centre it on the text with inline-flex.
function ClockIcon({ paused = false } = {}) {
  if (paused) return PausedClockIcon();
  return html`<svg class="ga-clock" viewBox="0 0 16 16" aria-hidden="true" focusable="false"><circle cx="8" cy="8" r="6.3" fill="none" stroke="currentColor" stroke-width="1.6"/><path d="M8 4.6V8l2.3 1.5" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>`;
}

// PausedClockIcon is the chip's clock when some of its automations are
// paused (operator pick): the clock's lower-right quarter opens for a yellow
// pause mark, drawn in the same SVG so it stays crisp at the chip's 11px and
// needs no knockout against whatever the row behind it is painted.
function PausedClockIcon() {
  return html`<svg class="ga-clock ga-clock-paused" viewBox="0 0 17.5 16" aria-hidden="true" focusable="false"><path d="M8 14.3A6.3 6.3 0 1 1 14.3 8" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/><path d="M8 4.6V8l2.3 1.5" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/><g class="ga-paused-mark"><rect x="10.6" y="8.6" width="2.6" height="7.4" rx=".6"/><rect x="14.6" y="8.6" width="2.6" height="7.4" rx=".6"/></g></svg>`;
}

// pausedText says how many of n automations are paused, for a chip's title.
export function pausedText(n, paused) {
  if (!paused) return '';
  return paused >= n ? 'all paused' : `${n - paused} active, ${paused} paused`;
}

// groupEditable: whether this page can change group's automations here. Edits
// go through the Automations tab's dialogs and actions on this node; the
// fused fleet view reads each node's triggers once, named group@node, so its
// rows stay read-only there.
export function groupEditable(group) {
  return !group?.fleet_node && jobsControllerReady();
}

// editAutomation opens a row's editor: docked at the right edge (the drawer)
// for the editors with more than a few fields, centred for the rest.
export function editAutomation(row) {
  return openAutomationEdit(row.kind, row.item, { drawer: !!row.heavy });
}

function rowTime(row) {
  if (row.next) return untilText(row.next);
  return row.last ? `last ${relTime(row.last)}` : '';
}

// AutomationsPopover is what a ⏱ chip opens: its rows, each with its
// switch, ▶ (cron jobs) and ✎, then "show in section" and "＋ add for …".
// Fixed to the chip's place on screen, so no table cell clips it; it closes on a press outside, Escape, or a scroll.
function AutomationsPopover({ anchor, heading, rows, editable, onShow, onAdd, addLabel, close, panelRef }) {
  const width = 420;
  const rect = anchor.getBoundingClientRect();
  const view = anchor.ownerDocument?.defaultView || globalThis;
  const vw = view.innerWidth || 1200;
  const vh = view.innerHeight || 800;
  const left = Math.max(8, Math.min(rect.left - 12, vw - width - 8));
  // Below the chip, or above it when the room below is short and there is
  // more above (a chip near the bottom of the window), capped to that room.
  const below = vh - rect.bottom - 14;
  const above = rect.top - 14;
  const up = below < 240 && above > below;
  const place = up ? `bottom:${vh - rect.top + 6}px` : `top:${rect.bottom + 6}px`;
  const stop = (event) => event.stopPropagation();
  return html`<div class=${`ui-popover ga-pop${up ? ' up' : ''}`} role="dialog" aria-label=${heading} ref=${panelRef}
      style=${`position:fixed;${place};left:${left}px;width:${width}px;max-height:${Math.max(160, up ? above : below)}px`} onClick=${stop} onMouseDown=${stop}>
    <div class="ga-pop-head"><${ClockIcon} /><strong>${heading}</strong></div>
    <div class="ga-pop-rows">${rows.map((row) => {
      const verbs = ACTIONS[row.kind];
      return html`<div class="ga-pop-row" key=${`${row.kind}-${row.id}`} data-automation=${`${row.kind}:${row.id}`}>
        <span class=${`ui-tag ga-kind ga-kind-${row.kind}`}>${KIND_LABEL[row.kind]}</span>
        <span class="ga-pop-name"><span class="ga-pop-title">${row.name}</span>
          <span class="ga-pop-sub">${[row.when, rowTime(row)].filter(Boolean).join(' · ')}</span></span>
        ${editable
          ? html`<${Switch} class="ga-toggle" checked=${row.enabled} title=${`${row.enabled ? 'Disable' : 'Enable'} ${row.name}`}
              aria-label=${`${row.enabled ? 'Disable' : 'Enable'} ${row.name}`} onChange=${() => act(verbs.toggle, row.item)} />`
          : html`<span class="gq-dim">${row.enabled ? 'on' : 'off'}</span>`}
        <span class="ga-pop-acts">
          ${editable && verbs.run ? html`<${Button} size="sm" icon=${true} class="icon-btn ga-run" title=${`Run ${row.name} now`} aria-label=${`Run ${row.name} now`}
            onClick=${() => act(verbs.run, row.item)}>▶<//>` : null}
          ${editable ? html`<${Button} size="sm" icon=${true} class="icon-btn ga-edit" title=${`Edit ${row.name}`} aria-label=${`Edit ${row.name}`}
            onClick=${() => { close(); editAutomation(row); }}><${PencilIcon} /><//>` : null}
        </span>
      </div>`;
    })}</div>
    <div class="ga-pop-foot">
      <${Button} size="sm" variant="link" class="ga-pop-show" onClick=${() => { close(); onShow(); }}>Show in section<//>
      ${editable && onAdd ? html`<${Button} size="sm" variant="primary" class="ga-pop-add" onClick=${() => { close(); onAdd(); }}>＋ ${addLabel}<//>` : null}
    </div>
  </div>`;
}

// A chip is a ui-tag that opens a popover, so it is a button that must not
// look like one (data-ui-exempt).
function Chip({ count, paused = 0, title, active, attrs = {}, popover }) {
  const [anchor, setAnchor] = useState(null);
  const chipRef = useRef(null);
  const panelRef = useRef(null);
  const close = () => setAnchor(null);
  useDismissablePopover([chipRef, panelRef], !!anchor, close);
  useEffect(() => {
    if (!anchor) return undefined;
    const view = anchor.ownerDocument?.defaultView;
    const onScroll = (event) => { if (!panelRef.current?.contains?.(event.target)) close(); };
    view?.addEventListener?.('scroll', onScroll, true);
    view?.addEventListener?.('resize', close);
    return () => { view?.removeEventListener?.('scroll', onScroll, true); view?.removeEventListener?.('resize', close); };
  }, [anchor]);
  return html`<span class="ga-chip-wrap"><button type="button" data-ui-exempt ref=${chipRef} aria-expanded=${anchor ? 'true' : 'false'} aria-haspopup="dialog"
    class=${`ui-tag ui-tag-accent ga-chip${active || anchor ? ' active' : ''}`} title=${title} aria-label=${title}
    onClick=${(event) => { event.preventDefault(); event.stopPropagation(); setAnchor(anchor ? null : event.currentTarget); }} ...${attrs}><${ClockIcon} paused=${paused > 0} />${count}</button>
    ${anchor && popover({ anchor, close, panelRef })}</span>`;
}

// MemberAutomationChip is a member row's ⏱ N, shown only when some cron job
// or standing order addresses that member. It opens that member's popover.
export function MemberAutomationChip({ group, member }) {
  if (!group || !member || !isLocalGroup(group)) return null;
  const key = memberAgentKey(member);
  if (!key) return null;
  const counts = memberCounts(group);
  const n = counts.byAgent.get(key) || 0;
  if (!n) return null;
  const paused = counts.pausedByAgent.get(key) || 0;
  const label = member.title || 'this agent';
  const active = (automationFilter.value[group.name] || '') === key;
  const target = member.agent_id || member.conv_id;
  const state = pausedText(n, paused);
  return html`<${Chip} count=${n} paused=${paused} active=${active}
    title=${`${n} automation${n === 1 ? '' : 's'} for ${label}${state ? `: ${state}` : ''} (cron jobs, standing orders)`}
    attrs=${{ 'data-automation-chip': key, 'data-paused': paused ? String(paused) : undefined }}
    popover=${(p) => html`<${AutomationsPopover} ...${p} heading=${`${label} · ${n} automation${n === 1 ? '' : 's'}`}
      rows=${groupRowsFor(group, []).filter((row) => row.agentKey === key && row.kind !== 'wheel')} editable=${groupEditable(group)}
      onShow=${() => showGroupAutomations(group.name, key)}
      onAdd=${() => openCronCreateModal({ targetMode: 'solo', target, owner: target })} addLabel=${`add for ${label}`} />`} />`;
}

function AutomationRow({ row, group, editable, dim }) {
  const { kind, item, global } = row;
  const verbs = ACTIONS[kind];
  const wizard = isWizardActive();
  const controls = editable && !global;
  const dragKey = `${kind}:${row.id}@${group}`;
  const draggable = controls;
  useEffect(() => (draggable
    ? registerResourceRemover(`automation:${dragKey}`, () => act(verbs.remove, item))
    : undefined), [draggable, dragKey, item]);
  const dragAttrs = draggable ? { draggable: 'true', 'data-dnd-resource': JSON.stringify({ kind: 'automation', id: dragKey, label: row.name, group }) } : {};
  const editTitle = global ? `Edit this global ${KIND_LABEL[kind]} (it acts on every group)` : `Edit ${row.name}`;
  const timeText = row.next ? untilText(row.next) : (row.last ? relTime(row.last) : '—');
  const timeTitle = [row.next && `next: ${row.next}`, row.last && `last: ${row.last}${row.lastStatus ? ` (${row.lastStatus})` : ''}`].filter(Boolean).join('\n');
  const toggleTitle = `${row.enabled ? 'Disable' : 'Enable'} ${row.name}`;
  return html`<tr class=${`gr-trow ga-row${dim ? ' ga-dim' : ''}${global ? ' ga-global' : ''}`} data-automation=${`${kind}:${row.id}`} ...${dragAttrs}>
    <td class="gr-ctl"><span class="agent-ctl gr-acts"><span class="row-actions">
      ${verbs.run && controls
        ? html`<${Button} size="sm" icon=${true} class="icon-btn ga-run" title=${`Run ${row.name} now`} aria-label=${`Run ${row.name} now`}
            onClick=${() => act(verbs.run, item)}>▶<//>`
        : html`<span class="ga-slot" aria-hidden="true"></span>`}
      ${editable ? html`<${Button} size="sm" icon=${true} class="icon-btn ga-edit" title=${editTitle} aria-label=${editTitle}
        onClick=${() => editAutomation(row)}><${PencilIcon} /><//>` : null}
      ${controls ? html`<${Button} size="sm" icon=${true} class="icon-btn warn gr-remove ga-remove" title=${`Delete ${row.name}`} aria-label=${`Delete ${row.name}`}
        onClick=${() => act(verbs.remove, item)}><${TrashIcon} /><//>` : null}
    </span></span></td>
    <td class="name-cell gr-namecell"><span class="rowname">${row.name}</span>${global ? html`<span class="ui-tag ga-global-tag">global</span>` : null}${row.locked ? html`<span class="ga-lock" title="Locked: read-only for agents">🔒</span>` : null}</td>
    <td><span class=${`ui-tag ga-kind ga-kind-${kind}`}>${KIND_LABEL[kind]}</span></td>
    <td class=${row.agentLabel ? '' : 'gq-dim'}>${row.agentLabel || (global ? 'all groups' : (wizard ? 'whole party' : 'whole group'))}</td>
    <td><span class="id">${row.when || '—'}</span></td>
    <td class="gr-timecell"><span class="last-hook" title=${timeTitle}>${timeText}</span></td>
    <td>${controls
      ? html`<${Switch} class="ga-toggle" checked=${row.enabled} title=${toggleTitle} aria-label=${toggleTitle}
          onChange=${() => act(verbs.toggle, item)} />`
      : html`<span class="gq-dim">${row.enabled ? 'on' : 'off'}</span>`}</td>
  </tr>`;
}

// GroupAutomationsSection is a real group's Automations section. jobs says
// whether this node's cron jobs and standing orders are readable here (a
// peer view below unrestricted trust shows triggers at most).
// AddAutomation is the Automations section's ＋: one menu over every kind
// of automation a group can have, each opening its existing create flow
// prefilled to the group. jobs: cron jobs and standing orders can be made
// here; triggers: trigger rules can; process: the section's processes slot
// ({ onNew, onRun }) when the group runs processes here.
// open/onOpen hold the menu in the section, so it survives the move from the
// folded line to the open section (a new instance) that ＋ itself causes.
// jobsWhy / triggersWhy say why a kind cannot be made here.
export function AddAutomation({ group, wizard = false, jobs = false, triggers = false, wheels = false, jobsWhy = '', triggersWhy = '', wheelsWhy = '', process = null, open = false, onOpen = () => {} }) {
  const setOpen = onOpen;
  const ref = useRef(null);
  const trigger = useRef(null);
  // Mounted already open is that move: focus follows to this button, unless
  // the operator has focused something else meanwhile.
  useEffect(() => {
    const active = typeof document !== 'undefined' ? document.activeElement : null;
    if (open && (!active || active === document.body)) trigger.current?.focus();
  }, []);
  useDismissablePopover(ref, open, (why) => { if (why !== 'away') setOpen(false); });
  const scope = { targetMode: 'group', groupName: group.name, scopeGroup: group.name };
  const pick = (fn) => () => { setOpen(false); fn(); };
  const item = (kind, onClick, name, line, disabled = false, why = '') => html`<${MenuItem} data-automation-new=${kind} class="gr-new-item"
    onClick=${onClick} disabled=${disabled} title=${disabled ? why : undefined}><span class="gr-new-name">${name}</span><span class="gr-new-line">${disabled ? why : line}</span><//>`;
  const title = `Add an automation to ${group.name}: a cron job, standing order, trigger${process ? ' or process' : ''}`;
  return html`<span class="gr-add ga-add" ref=${ref}>
    <${Button} size="sm" variant="primary" class="spawn-btn gr-add-btn ga-add-btn" domRef=${trigger} data-automation-add=${group.name} aria-haspopup="menu"
      aria-expanded=${open ? 'true' : 'false'} title=${title} aria-label=${title} onClick=${() => setOpen(!open)}>
      <span class="gr-add-plus" aria-hidden="true">＋</span><span class="gr-add-caret" aria-hidden="true">▾</span><//>
    ${open && html`<${Menu} size="sm" class="gr-add-menu gr-new-menu">
      ${item('cron', pick(() => openCronCreateModal(scope)), wizard ? '⏱ Ritual…' : '⏱ Cron job…',
        wizard ? 'A recurring ritual, for the party or one hero' : 'On a schedule, for the group or one member', !jobs, jobsWhy)}
      ${item('standing-order', pick(() => openStandingOrderCreateModal(scope)), '📜 Standing order…',
        'Said to members on a session event', !jobs, jobsWhy)}
      ${item('trigger', pick(() => openTriggerCreateModal({ scope: 'group', group: group.name }, { drawer: true })), '⚡ Trigger…',
        'A reaction to a PR, CI or agent-state event', !triggers, triggersWhy)}
      <${MenuSep} />
      ${item('wheel', pick(() => openWheelCreateModal({ group: { name: group.name } }, { drawer: true })), '🎡 Wheel of context…',
        'Weighted reminders a cron job or trigger draws from', !wheels, wheelsWhy)}
      ${process && html`<${MenuSep} />
      ${item('process', pick(process.onNew), wizard ? '◈ New rite' : '◈ New process', wizard ? 'Shape it here, as a graph' : 'Opens the editor here, graph first')}
      ${item('process-run', pick(process.onRun), wizard ? '▶ Begin a rite…' : '▶ Run a process…', wizard ? 'A written one, for the party or one hero' : 'A saved one, for the group or one agent')}`}
    <//>`}
  </span>`;
}

// GroupAutomationsSection is a group's Automations: its cron jobs, standing
// orders and triggers, and, where the Groups tab runs processes (Both), its
// processes: `processes` is that slot ({ body, count, shown, force,
// controls, onNew, onRun }), drawn above the table.
export function GroupAutomationsSection({ group, triggers, processes = null }) {
  const [adding, setAdding] = useState(false);
  const wizard = isWizardActive();
  const data = groupAutomations.value;
  const local = isLocalGroup(group);
  const filterKey = automationFilter.value[group.name] || '';
  const all = groupRowsFor(group, triggers, data);
  const jobsHere = local && data.jobs;
  if (!all.length && !jobsHere && !processes) return null;
  const rows = applySortState(all, AUTOMATION_ACCESSORS, tableSortState(AUTOMATION_SORT, AUTOMATION_COLS));
  const editable = groupEditable(group);
  const summary = [automationsSummary(all), processes?.count ? `${processes.count} process${processes.count === 1 ? '' : 'es'}` : ''].filter(Boolean).join(' · ');
  const matching = filterKey ? all.filter((r) => r.agentKey === filterKey).length : 0;
  const filterLabel = filterKey ? (all.find((r) => r.agentKey === filterKey)?.agentLabel || 'agent') : '';
  const canAdd = editable && (jobsHere || data.triggersOn);
  // Why a kind is greyed: the fused fleet view edits on each node's own page;
  // the Automations tab's editors may not have loaded yet.
  const notHere = group.fleet_node ? 'Made on that node\'s own page' : !editable ? 'The Automations tab is still loading' : '';
  const add = canAdd || processes ? html`<${AddAutomation} group=${group} wizard=${wizard} jobs=${editable && jobsHere} triggers=${editable && !!data.triggersOn}
    wheels=${editable && local && !!data.wheelsOn}
    jobsWhy=${notHere || 'This page does not share cron jobs and standing orders'} triggersWhy=${notHere || 'This page cannot read trigger rules'}
    wheelsWhy=${notHere || 'This page cannot read wheels'}
    open=${adding} onOpen=${setAdding}
    process=${processes ? { onNew: processes.onNew, onRun: processes.onRun } : null} />` : null;
  // Processes bring their own run controls (resume/pause all) beside ＋.
  const head = add || processes?.controls ? html`${add}${processes?.controls}` : null;
  const count = all.length + (processes?.count || 0);
  // The pill sits in the section's fold button, so it is a span, and its
  // click clears the filter without folding.
  const clear = (event) => { event.preventDefault(); event.stopPropagation(); setAutomationFilter(group.name, ''); };
  const filterPill = filterKey ? html`<span class="ga-filter" role="button" tabindex="0" title="Show every automation again"
    onClick=${clear} onKeyDown=${(event) => { if (event.key === 'Enter' || event.key === ' ') clear(event); }}><${ClockIcon} />${filterLabel} · ${matching} ✕</span>` : null;
  // The controls head the open section on their own row when processes
  // come first (or there is no table), else the table's lead cell; folded,
  // they ride the section line.
  const ownRow = !!processes || !rows.length;
  const empty = !rows.length && !processes?.shown && html`<div class="gf-empty ui-empty">${wizard
    ? 'No rituals are bound to this party. The ＋ menu binds one.'
    : `No ${processes ? 'processes, ' : ''}cron jobs, standing orders, triggers or wheels act on this group.${add ? ' The ＋ menu adds one.' : ''}`}</div>`;
  return html`<${FusedSection} group=${group.name} section="automations" label=${wizard ? 'Rituals' : 'Automations'}
      auto=${automationsSectionAuto(count) || !!processes?.shown} force=${!!processes?.force} actions=${null} closedActions=${head}
      attrs=${{ 'data-group-automations': group.name }}
      summary=${html`<span class=${`gf-count${count ? '' : ' zero'}`}>${count}</span>${filterPill}${summary && html`<span class="gf-count ga-summary">${summary}</span>`}`}>
    <div class=${`ga-body${processes?.dropOver ? ' gp-pwf-over' : ''}`} ...${processes?.drop || {}}>
    ${ownRow && head && html`<div class="group-header-actions gf-title-row">${head}</div>`}
    ${processes?.body}
    ${rows.length > 0 && html`<${ResourceTable} cols=${AUTOMATION_COLS} sort=${AUTOMATION_SORT} restCol="when" attrs=${{ class: 'ga-table' }}
          lead=${!ownRow && head ? html`<span class="group-header-actions gf-table-actions">${head}</span>` : null}>${rows.map((row) => html`<${AutomationRow}
            key=${`${row.kind}-${row.id}`} row=${row} group=${group.name} editable=${editable}
            dim=${!!filterKey && row.agentKey !== filterKey} />`)}<//>`}
    ${empty}
    </div>
  <//>`;
}
