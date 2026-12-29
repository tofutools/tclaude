import { Fragment, h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { showAgentInGroups } from './cross-links.js';
import { relTime } from './helpers.js';
import { useDismissablePopover, useExclusivePopover, useLeaveGrace } from './hover-popover.js';
import { dashPrefs } from './prefs.js';
import { activityPopoverView } from './shell-model.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

function plural(count, singular, pluralForm = `${singular}s`) {
  return `${count} ${count === 1 ? singular : pluralForm}`;
}

const VIEW_KEY = 'tclaude.dash.activity.view';
const OPEN_KEY = 'tclaude.dash.activity.open';
const VIEWS = [['activity', 'By activity'], ['group', 'By group']];
const labelOf = (state, wizard) => (wizard ? state.wizardLabel || state.label : state.label);

function readOpen(prefs) {
  try { const all = JSON.parse(prefs.getItem(OPEN_KEY) || '[]'); return Array.isArray(all) ? all : []; } catch { return []; }
}

// Fold is a line that opens what is under it, and stays as it was left.
function Fold({ name, folds, className = '', label, count, note = '', children }) {
  const open = folds.open.includes(name);
  return html`<div class=${`activity-hover-fold ${className}`}>
    <button data-ui-exempt type="button" class="activity-hover-fold-line" aria-expanded=${open} onClick=${() => folds.toggle(name)}>
      <span class="activity-hover-fold-arrow" aria-hidden="true">${open ? '▾' : '▸'}</span>
      <span class="activity-hover-state-label">${label}</span>
      <span class="activity-hover-state-count ui-badge">${count}</span>
      ${note && html`<span class="activity-hover-worker-detail">${note}</span>`}
    </button>
    ${open && children}
  </div>`;
}

function Name({ member, onShow }) {
  if (!member.id) return html`<span class="activity-hover-worker-name">${member.name}</span>`;
  return html`<button data-ui-exempt type="button" class="activity-hover-worker-name" onClick=${() => onShow(member)}>${member.name}</button>`;
}

const Names = ({ members, onShow }) => html`<span class="activity-hover-names">${members.map((member, index) => html`<span key=${member.key}>
  <${Name} member=${member} onShow=${onShow} />${member.annotation && html`<span class="activity-hover-worker-annotation"> (${member.annotation})</span>`}${index < members.length - 1 ? ', ' : ''}
</span>`)}</span>`;

const OfflineGroups = ({ groups, onShow }) => html`<div class="activity-hover-rows">${groups.map(({ key, name, members }) => html`<${Fragment} key=${key}>
  <span class="activity-hover-row-label">${name}</span><${Names} members=${members} onShow=${onShow} />
<//>`)}</div>`;

// How long ago an agent did something says much of one that rests, and nothing of one at work.
const agoOf = (state, member) => (['idle', 'crashed'].includes(state.key) ? relTime(member.at) : '');

function ActivityState({ state, wizard, onShow }) {
  return html`
    <div class=${`activity-hover-state activity-hover-state-${state.key}`}>
      <div class="activity-hover-state-heading">
        <span class="activity-hover-state-label">${labelOf(state, wizard)}</span>
        <span class="activity-hover-state-count ui-badge">${state.members.length}</span>
      </div>
      <ul class="activity-hover-workers">
        ${state.members.map((member) => {
          const says = [member.annotation, member.detail].filter(Boolean).join(' · ');
          const ago = agoOf(state, member);
          return html`<li key=${member.key}>
            <span class="activity-hover-who"><${Name} member=${member} onShow=${onShow} />${' '}<span class="activity-hover-worker-group">${member.group}</span></span>
            ${says && html`<span class="activity-hover-worker-detail">${says}</span>`}
            ${ago && html`<span class="activity-hover-worker-ago">${ago}</span>`}
          </li>`;
        })}
      </ul>
    </div>
  `;
}

function ActivityGroup({ group, wizard, folds, onShow }) {
  return html`<section class="activity-hover-group">
    <h3>${group.name}</h3>
    <div class="activity-hover-rows">${group.states.map((state) => html`<${Fragment} key=${state.key}>
      <span class=${`activity-hover-row-label activity-hover-state-${state.key}`}><span class="activity-hover-state-label">${labelOf(state, wizard)}</span></span>
      <${Names} members=${state.members} onShow=${onShow} />
    <//>`)}</div>
    ${group.offline.length > 0 && html`<${Fold} name=${`group:${group.name}`} folds=${folds} label=${wizard ? 'Departed' : 'Offline'} count=${group.offline.length}>
      <div class="activity-hover-folded"><${Names} members=${group.offline} onShow=${onShow} /></div>
    <//>`}
  </section>`;
}

function ActivityHoverPanel({ details, wizard, panelID, headingID, prefs = dashPrefs, onShow = () => {} }) {
  const [view, setView] = useState(() => (prefs.getItem(VIEW_KEY) === 'group' ? 'group' : 'activity'));
  const [open, setOpen] = useState(() => readOpen(prefs));
  if (!details?.groups?.length) return null;
  const { states, groups, quiet, offline, counts } = activityPopoverView(details);
  const choose = (next) => { setView(next); prefs.setItem(VIEW_KEY, next); };
  const folds = { open, toggle: (name) => {
    const next = open.includes(name) ? open.filter((one) => one !== name) : [...open, name];
    setOpen(next);
    prefs.setItem(OPEN_KEY, JSON.stringify(next));
  } };
  const summary = [`${counts.online} online`, counts.starting && `${counts.starting} starting`, counts.crashed && `${counts.crashed} crashed`, counts.offline && `${counts.offline} offline`];
  const inQuiet = quiet.reduce((sum, { members }) => sum + members.length, 0);
  return html`
    <div class="activity-hover-panel ui-popover" id=${panelID} role="dialog" aria-labelledby=${headingID}>
      <div class="activity-hover-head">
        <div class="activity-hover-panel-heading" id=${headingID}>Worker activity</div>
        <div class="ui-seg" role="group" aria-label="Arrange the workers">${VIEWS.map(([key, label]) => html`<${Button} key=${key} size="sm" class=${key === view ? 'active' : ''} pressed=${key === view} onClick=${() => choose(key)}>${label}<//>`)}</div>
      </div>
      <div class="activity-hover-panel-summary">${summary.filter(Boolean).join(', ')}</div>
      ${view === 'group' ? html`
        ${groups.map((group) => html`<${ActivityGroup} key=${group.key} group=${group} wizard=${wizard} folds=${folds} onShow=${onShow} />`)}
        ${quiet.length > 0 && html`<${Fold} name="groups" folds=${folds} className="activity-hover-last" label=${wizard ? 'Only departed' : 'Only offline'} count=${quiet.length} note=${`${quiet.length === 1 ? 'group' : 'groups'}, ${plural(inQuiet, 'agent')}`}>
          <${OfflineGroups} groups=${quiet} onShow=${onShow} />
        <//>`}
      ` : html`
        ${states.map((state) => html`<${ActivityState} key=${state.key} state=${state} wizard=${wizard} onShow=${onShow} />`)}
        ${offline.length > 0 && html`<${Fold} name="offline" folds=${folds} className="activity-hover-last" label=${wizard ? 'Departed' : 'Offline'} count=${counts.offline} note=${`in ${plural(offline.length, 'group')}`}>
          <${OfflineGroups} groups=${offline} onShow=${onShow} />
        <//>`}
      `}
    </div>
  `;
}

// ActivityHover owns only the global/header affordance. The Groups tab keeps
// rendering ActivityModes directly, so its existing modeTitles/title contract
// remains unchanged. Hover, keyboard focus, and an explicit click all expose
// the same panel. The trigger says in words what it shows, without a tooltip of the
// browser's, which would lie over the panel. prefs keep how the panel was left.
export function ActivityHover({
  id,
  className = '',
  label,
  description,
  details,
  wizard = false,
  badge = null,
  prefs = dashPrefs,
  show = showAgentInGroups,
  children,
}) {
  const rootRef = useRef(null);
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const [pinned, setPinned] = useState(false);
  const panelID = `${id || 'activity'}-popover`;
  const headingID = `${panelID}-heading`;
  const open = hovered || focused || pinned;

  const leave = useLeaveGrace(() => setHovered(false));
  const close = () => {
    leave.cancel();
    setPinned(false);
    setHovered(false);
    setFocused(false);
  };
  useExclusivePopover(rootRef, open, () => { leave.cancel(); setHovered(false); setFocused(false); }, pinned);

  useDismissablePopover(rootRef, pinned, close);

  const onBlur = (event) => {
    if (!rootRef.current?.contains(event.relatedTarget)) setFocused(false);
  };
  const onKeyDown = (event) => {
    if (event.key !== 'Escape' || !open) return;
    event.preventDefault();
    event.stopPropagation();
    close();
  };
  const onTriggerClick = () => {
    if (pinned) close();
    else setPinned(true);
  };

  return html`
    <span
      ref=${rootRef}
      class=${`activity-hover${className ? ` ${className}` : ''}${open ? ' is-open' : ''}`}
      onMouseEnter=${() => { leave.cancel(); setHovered(true); }}
      onMouseLeave=${leave.schedule}
      onFocusIn=${() => setFocused(true)}
      onFocusOut=${onBlur}
      onKeyDown=${onKeyDown}
    >
      ${badge}
      <button data-ui-exempt
        id=${id}
        type="button"
        class="activity-hover-trigger"
        aria-haspopup="dialog"
        aria-expanded=${open ? 'true' : 'false'}
        aria-controls=${panelID}
        aria-label=${label}
        aria-description=${description || null}
        onClick=${onTriggerClick}
      >
        <span class="activity-hover-trigger-visual" aria-hidden="true">${children}</span>
      </button>
      <${ActivityHoverPanel}
        details=${details}
        wizard=${wizard}
        panelID=${panelID}
        headingID=${headingID}
        prefs=${prefs}
        onShow=${({ id, to }) => { close(); show({ group: to, node: '', id }); }}
      />
    </span>
  `;
}

export { ActivityHoverPanel };
