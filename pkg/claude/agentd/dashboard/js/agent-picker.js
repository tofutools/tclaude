// agent-picker.js — the one agent picker (tcl-fmd0ne). The message, access
// and cron dialogs each had their own copy of the pick-an-agent dialog and of
// the solo / group target picker; they share these now, on FilterCombobox, so
// a node with hundreds of agents gets the same ranked, capped, filter-as-you-
// type list everywhere instead of one long flat list or <select>.
//
//   agentPickerItems   agents as FilterCombobox items
//   AgentPickerDialog  the 🔍 dialog: pick one agent, or close for none
//   AgentCombobox      an in-form single choice over a given agent list
//   TargetPicker       solo agent or group (multicast) target of a message
//                      or job

import { Fragment, h } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { Chevron } from './chevron-icon.js';
import { Dialog } from './ui-dialog.js';
import { FilterCombobox } from './filter-combobox.js';
import { CHOICE_CAP, ChoiceCombobox } from './choice-combobox.js';
import { GroupCombobox } from './group-picker.js';
import { agentCandidates, groupMembers, groupsForPicker } from './message-access-dialog-model.js';
import { peopleOrder } from './people-order.js';
import { useSteady } from './use-steady.js';
import { idTooltip } from './helpers.js';
import { AgentReference, agentReferenceGroups } from './agent-reference.js';
import { wizWord } from './slop.js';

const html = htm.bind(h);

// PICKER_CAP is how many agents a picker lists at once; past it, nothing
// typed shows the groups to narrow by, and a query shows its best matches.
export const PICKER_CAP = 30;

function Words({ plain, wizard }) {
  return html`<span class="theme-copy-regular">${plain}</span><span class="theme-copy-wizard">${wizard}</span>`;
}

function useLiveTheme() {
  const [, setRevision] = useState(0);
  useEffect(() => {
    const refresh = () => setRevision((value) => value + 1);
    document.addEventListener('tclaude:wizard', refresh);
    return () => document.removeEventListener('tclaude:wizard', refresh);
  }, []);
}

const agentKey = (agent) => agent.agent_id || agent.key || agent.conv_id;

// agentPickerItem is one agent (a snapshot agent, or a group member) as a
// FilterCombobox item. It sits under its first group, and is found by its
// title, ids, groups, roles and descriptions. identity 'conv' keys it by its
// conversation id, else by its agent id; sudo marks active sudo grants. bare leaves out the id
// and the groups.
export function agentPickerItem(agent, { identity = 'agent', sudo = null, group = '', bare = false, compact = false } = {}) {
  const memberships = agent.memberships || [];
  const groups = agentReferenceGroups(agent, group);
  const key = identity === 'conv' ? agent.conv_id : agentKey(agent);
  const grants = sudo?.get(agentKey(agent))?.length || 0;
  return {
    key,
    label: agent.title || '(unnamed)',
    reference: html`<${AgentReference} agent=${agent} id=${key} group=${group} bare=${bare} compact=${compact} />`,
    title: idTooltip(agent.agent_id || agent.key, agent.conv_id),
    group: groups[0] || '',
    keywords: [agent.agent_id, agent.conv_id, ...groups, ...memberships.flatMap((item) => [item.role, item.descr])].filter(Boolean).join(' '),
    // A list that does not say who is online (an {id, label} choice) shows no dot.
    lead: agent.online === undefined ? null : html`<span class=${agent.online ? 'online' : 'offline'} title=${agent.online ? 'online' : 'offline'}>${agent.online ? '●' : '○'}</span>`,
    tail: html`${agent.note ? html`<small class="muted">${agent.note}</small>` : null}${grants ? html`<span class="sudo-badge" title=${`${grants} active sudo grant(s)`}>🔓</span>` : null}`,
  };
}

// unlike says for an agent whether it is the only one of its name in agents: a short list names
// it by that alone.
const unlike = (agents) => {
  const names = new Map();
  for (const { title } of agents) names.set(title, (names.get(title) || 0) + 1);
  return ({ title }) => !!title && names.get(title) === 1;
};

// choiceAgents turns { id, label } (or { id, title }) choices, the shape
// several dialogs list agents in, into the agents AgentCombobox takes.
export function choiceAgents(choices = []) {
  return choices.map((choice) => ({ agent_id: choice.id, title: choice.label ?? choice.title ?? choice.id, online: choice.online }));
}

// agentPickerItems are the snapshot's agents a picker offers: the online
// ones, or every one with includeOffline. short names the id and the groups only of namesakes.
export function agentPickerItems(snapshot, { includeOffline = false, identity = 'agent', sudo = null, short = false } = {}) {
  const order = peopleOrder();
  const of = (agent) => ({ id: agentKey(agent), name: agent.title || '', online: !!agent.online, groups: agent.groups });
  const agents = agentCandidates(snapshot, { includeOffline }).sort((a, b) => order(of(a), of(b)));
  const bare = short ? unlike(agents) : () => false;
  return agents.map((agent) => agentPickerItem(agent, { identity, sudo, bare: bare(agent), compact: short }));
}

// AgentPickerDialog is the 🔍 dialog. onChoose gets the picked agent's id (its
// conversation id for descriptor.identity 'conv'); onClose means none.
//   descriptor: { title, identity?, showSudo?, includeOfflineHint?, touch? }; touch is for a
//   finger: a short list, no words about keys, and no keyboard over it before one taps the field
//   sudo: the active sudo grants by agent, shown when descriptor.showSudo
export function AgentPickerDialog({ descriptor, snapshot, onChoose, onClose, confirmDiscard, sudo = null }) {
  const [includeOffline, setIncludeOffline] = useState(false);
  const steady = useSteady(includeOffline, ({ key }) => key);
  const items = useMemo(() => steady(agentPickerItems(snapshot, {
    includeOffline, identity: descriptor.identity, sudo: descriptor.showSudo ? sudo : null, short: descriptor.touch,
  })), [snapshot, includeOffline, descriptor.identity, descriptor.showSudo, descriptor.touch, sudo]);
  const { touch } = descriptor;
  const offline = useRef(null); // takes the first focus of a finger's list: it opens no keyboard
  return html`<${Dialog} id="cron-pick-target-modal" dialogClass="add-member-modal" onClose=${onClose}
    dirty=${false} blocked=${false} initialFocusRef=${touch ? offline : undefined} confirmDiscard=${confirmDiscard} title=${touch ? descriptor.title : html`${descriptor.title} <span class="muted"><${Words} plain="— pick agent" wizard="— pick hero"/></span>`}>
    <div class=${`agent-picker${touch ? ' agent-picker-touch' : ''}`}>
      <${FilterCombobox} id="cron-pick-target-list" inputId="cron-pick-target-search" items=${items} value="" multi=${false}
        alwaysOpen autoFocus=${!touch} cap=${PICKER_CAP} ariaLabel="Filter agents"
        placeholder=${touch ? 'Find an agent' : 'Filter by title / role / descr / conv-id / group…'}
        emptyHint=${touch ? `No agent found.${includeOffline ? '' : ' “Offline agents too” shows more.'}` : `No matching conversations. ${includeOffline ? '(Try a different filter.)' : '(Try ticking “Include offline / archived” for a wider pool.)'}`}
        onChange=${(key) => { if (key) onChoose(key); }} />
    </div>
    <div class=${`add-member-foot${touch ? ' add-member-foot-touch' : ''}`}>
      <label title=${descriptor.includeOfflineHint || 'Include offline / archived agents'}>
        <input id="cron-pick-target-all" ref=${offline} type="checkbox" checked=${includeOffline}
          onChange=${(event) => setIncludeOffline(event.currentTarget.checked)} />${touch ? 'Offline agents too' : 'Include offline / archived'}
      </label>
      ${!touch && html`<span class="spacer"></span><span><kbd>↑↓</kbd> nav · <kbd>Enter</kbd> pick · <kbd>Esc</kbd> close</span>`}
    </div>
  </${Dialog}>`;
}

// AgentCombobox is an in-form choice of one agent from agents (snapshot
// agents or group members): ChoiceCombobox over them, × to clear it, and a
// value no agent has stays, marked missing. group names the group agents are
// members of, when they do not say (a group's members). short names the id and the groups only of
// namesakes. Every other prop is
// ChoiceCombobox's (ariaLabel, disabled, attrs, …).
export function AgentCombobox({
  agents, group = '', short = false, placeholder = 'Type to find an agent…', emptyHint = 'No agents.', ariaLabel = 'Find an agent', ...props
}) {
  const items = useMemo(() => {
    const bare = short ? unlike(agents) : () => false;
    // Past the cap the groups are what one narrows by.
    const flat = short && agents.length <= CHOICE_CAP;
    return agents.map((agent) => ({ ...agentPickerItem(agent, { group, bare: bare(agent), compact: short }), ...(flat ? { group: '' } : {}) }));
  }, [agents, group, short]);
  return html`<${ChoiceCombobox} ...${props} className="agent-combobox" clearable items=${items}
    placeholder=${placeholder} emptyHint=${emptyHint} ariaLabel=${ariaLabel} />`;
}

// Free-form fields accept prefixes and recipients outside the snapshot.
// Only decorate exact IDs, leaving resolution of typed names to the server.
export function AgentField({ id, snapshot, value, onChange, placeholder, disabled = false }) {
  const [includeOffline, setIncludeOffline] = useState(false);
  const items = useMemo(() => agentPickerItems(snapshot, { includeOffline }), [snapshot, includeOffline]);
  const agent = useMemo(() => value && agentCandidates(snapshot, { includeOffline: true })
    .find((row) => row.agent_id === value || row.conv_id === value), [snapshot, value]);
  const reference = agent && html`<${AgentReference} agent=${agent} id=${value}/>`;
  const current = agent ? [...agentReferenceGroups(agent), agent.title || value].join('/') : value;
  return html`<div class="agent-field">
    <${FilterCombobox} inputId=${id} items=${items} value=${value} disabled=${disabled}
      selectedLabel=${value || ''} selectedReference=${reference} overlay multi=${false} editable markFirst=${false}
      placeholder=${current || placeholder} ariaLabel=${id.split('-').pop()} onChange=${onChange} cap=${PICKER_CAP}
      emptyHint="No matches. Press Enter to use the exact text."
      listHeader=${(query, commit) => html`<div class="agent-field-tools">
        <${Button} size="sm" variant="ghost" pressed=${includeOffline}
          onClick=${() => setIncludeOffline(!includeOffline)}>${includeOffline ? '✓ ' : ''}Include offline / archived<//>
        ${(query.trim() || value) && html`<${Button} size="sm" variant="ghost" onClick=${() => commit(query.trim())}>
          ${query.trim() ? 'Use as typed' : 'Clear field'}<//>`}
      </div>`} />
    <${Chevron} dir="down" size=${12} />
  </div>`;
}

// TargetPicker is a message's or a job's target: a solo agent (typed, or
// picked inline) or a group to multicast to. A scoped one (value.scopeGroup)
// picks among that group's members, and cannot leave the group.
//   prefix      the ids' prefix (`${prefix}-target`, `${prefix}-group`, …)
//   groupLocked why group mode is unavailable (shown on its 🔒), or ''
//   groupOnly   only a group target fits (a worker spawn's)
//   LockReason  renders groupLocked's reason
export function TargetPicker({ prefix, value, onChange, snapshot, groupLocked = '', groupOnly = false, LockReason = null }) {
  useLiveTheme();
  const scope = value.scopeGroup || '';
  const groups = groupsForPicker(snapshot, scope);
  const members = useMemo(() => (scope ? groupMembers(snapshot, scope) : []), [snapshot, scope]);
  const groupOptions = value.groupName && !groups.includes(value.groupName)
    ? [value.groupName, ...groups] : groups;
  const modeName = `${prefix}-target-mode`;
  const setMode = (mode) => onChange({ ...value, mode });
  return html`<div class="cron-create-target" id=${`${prefix}-target-picker`}>
    <div class="cron-target-modes">
      ${groupOnly ? html`<span class="muted">Group target required for worker spawns</span>` : html`<${Fragment}>
      <label><input type="radio" name=${modeName} value="solo" checked=${value.mode === 'solo'}
        onChange=${() => setMode('solo')} /> <${Words} plain="Solo agent" wizard="Solo hero"/></label>
      <label class=${groupLocked ? 'locked-field' : ''}><input type="radio" name=${modeName} value="group" checked=${value.mode === 'group'}
        disabled=${!!groupLocked} onChange=${() => setMode('group')} /> <${Words} plain="Group (multicast)" wizard="Party (multicast)"/></label>${LockReason && html`<${LockReason} why=${groupLocked}/>`}
      </${Fragment}>`}
    </div>
    ${value.mode === 'solo' && !scope && html`<div class="cron-target-input-row" id=${`${prefix}-target-solo`}>
      <${AgentField} id=${`${prefix}-target`} snapshot=${snapshot} value=${value.target}
        placeholder="agt_ id / title / conv-id / 8+-char prefix"
        onChange=${(target) => onChange({ ...value, target })} />
    </div>`}
    ${value.mode === 'solo' && scope && html`<div class="cron-target-input-row" id=${`${prefix}-target-scoped`}>
      <${AgentCombobox} id=${`${prefix}-scoped-member`} value=${value.target} agents=${members} group=${scope}
        placeholder=${wizWord('Type to find a member…', 'Type to find a hero…')}
        emptyHint=${wizWord('No members in this group.', 'No heroes in this party.')}
        onChange=${(target) => onChange({ ...value, target })} />
    </div>`}
    ${value.mode === 'group' && html`<div class="cron-target-input-row" id=${`${prefix}-target-group`}>
      <${GroupCombobox} id=${`${prefix}-group`} value=${value.groupName} disabled=${!!scope}
        groups=${groupOptions.map((name) => (groups.includes(name) ? name : { value: name, label: `${name} (missing)` }))}
        noneLabel=${groupOptions.length ? wizWord('(pick a group)', '(pick a party)') : wizWord('(no groups — create one first)', '(no parties — form one first)')}
        emptyHint=${wizWord('No groups.', 'No parties.')}
        onChange=${(groupName) => onChange({ ...value, groupName })} />
    </div>`}
  </div>`;
}
