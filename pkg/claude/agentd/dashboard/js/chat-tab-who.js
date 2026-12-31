// chat-tab-who.js -- who is in a new channel from the start: agents, whole groups and the
// Steward, as chips in a field that finds them by name.

import { h } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { stewardName } from './chat-tab-model.js';
import { StatusDot } from './chat-tab-agents.js';
import { FilterCombobox } from './filter-combobox.js';
import { byName, peopleOrder } from './people-order.js';
import { Button } from './ui-components.js';
import { useSteady } from './use-steady.js';

const html = htm.bind(h);

// STEWARD is the role: whoever has the seat is in the channel.
export const STEWARD = 'steward';
const GROUP = 'group:';
// So many are shown before a text is typed.
const FIRST = 20;

// stewardNow is the agent that has the seat, or null: { id, name }.
export function stewardNow(snapshot) {
  const id = snapshot?.steward_active;
  return id ? { id, name: stewardName((snapshot.agents || []).find((agent) => agent.agent_id === id)?.title || id, id, snapshot) } : null;
}

// whoItems are all that can be let in, by the key they are chosen with.
export function whoItems(snapshot) {
  const order = peopleOrder();
  const steward = stewardNow(snapshot);
  const agents = (snapshot?.agents || []).filter((agent) => agent.agent_id)
    .map((agent) => ({ key: agent.agent_id, label: stewardName(agent.title || agent.agent_id, agent.agent_id, snapshot), online: !!agent.online, lead: html`<${StatusDot} id=${agent.agent_id} />`, hint: (agent.groups || []).join(', ') || 'in no group', of: { id: agent.agent_id, name: agent.title || agent.agent_id, online: !!agent.online, groups: agent.groups || [] } }))
    .sort((a, b) => order(a.of, b.of));
  const groups = (snapshot?.groups || []).filter((group) => !group.archived && !group.virtual)
    .map(({ name, members = [] }) => ({ key: GROUP + name, label: name, count: members.filter((member) => member.agent_id).length }))
    .filter(({ count }) => count > 0).map((group) => ({ ...group, lead: '👥', hint: `group, ${group.count} ${group.count === 1 ? 'agent' : 'agents'}` })).sort((a, b) => byName(a.label, b.label));
  return [
    ...(steward ? [{ key: STEWARD, label: 'Steward', lead: '✦', hint: `${steward.name} now` }] : []),
    ...agents.filter(({ online }) => online), ...groups, ...agents.filter(({ online }) => !online),
  ];
}

// whoAsked is what the daemon is asked for them.
export const whoAsked = (keys) => ({ members: keys.filter((key) => !key.startsWith(GROUP)), groups: keys.filter((key) => key.startsWith(GROUP)).map((key) => key.slice(GROUP.length)) });

// WhoField has value as chips, the keys of whoItems. One that has gone meanwhile keeps its chip.
// onTyped says what is typed there and not chosen.
export function WhoField({ snapshot, value, onChange, onTyped, disabled = false }) {
  const [query, setQueryNow] = useState('');
  const root = useRef(null);
  const setQuery = (text) => { setQueryNow(text); onTyped?.(text.trim()); };
  const steady = useSteady(query, ({ key }) => key);
  const items = useMemo(() => steady(whoItems(snapshot)), [snapshot, query]);
  const by = new Map(items.map((item) => [item.key, item]));
  const left = items.filter(({ key }) => !value.includes(key));
  const nameOf = (key) => by.get(key)?.label || key.replace(GROUP, '');
  const note = ({ count }) => (count === 1 ? 'the 1 in it now' : `all ${count} in it now`);
  // The focus stays in the box when a chip's button goes: on the next one's, or the field.
  const off = useRef(-1);
  useEffect(() => {
    if (off.current < 0) return;
    const chips = [...root.current.querySelectorAll('.chat-who-off')];
    (chips[Math.min(off.current, chips.length - 1)] || root.current.querySelector('input')).focus();
    off.current = -1;
  }, [value]);
  // Backspace in the empty field takes the last one off, but not while it is held.
  const onKeyDown = (event) => {
    if (event.key !== 'Backspace' || event.repeat || event.isComposing || query || !value.length || event.target.tagName !== 'INPUT') return;
    event.preventDefault();
    onChange(value.slice(0, -1));
  };
  return html`<div class="chat-who" ref=${root} onKeyDown=${onKeyDown}>
    ${value.map((key, at) => html`<span class="chat-who-chip" key=${key}>${by.get(key)?.lead} ${nameOf(key)}${by.get(key)?.count ? html` <small>${note(by.get(key))}</small>` : ''}
      <button data-ui-exempt type="button" class="chat-who-off" aria-label=${`Take off ${nameOf(key)}`} disabled=${disabled} onClick=${() => { off.current = at; onChange(value.filter((one) => one !== key)); }}>✕</button></span>`)}
    <${FilterCombobox} markFirst=${false} items=${query.trim() ? left : left.slice(0, FIRST)} value=${[]} cap=${FIRST} onQuery=${setQuery} disabled=${disabled}
      placeholder="Agents or groups" emptyHint="Nobody goes by that." ariaLabel="Who is in it: agents or groups" onChange=${(keys) => { onChange([...value, ...keys.filter((key) => !value.includes(key))]); }} />
  </div>`;
}

// NotAdded says who is not in a channel that was just made, and why (actions.notAdded).
export function NotAdded({ channel, actions }) {
  const left = actions.notAdded?.value;
  if (!left || left.channel !== channel?.id) return null;
  return html`<div class="chat-not-added" role="status"><span>Not added: ${left.who.map(({ agent, name, group, reason }) => `${name || agent || `the group ${group}`} (${reason})`).join(', ')}.</span>
    <${Button} size="sm" busy=${left.busy} disabled=${left.busy} onClick=${() => actions.addAgain(channel)}>Try again<//>
    <${Button} size="sm" aria-label="Close" onClick=${() => { actions.notAdded.value = null; }}>✕<//></div>`;
}
