// chat-tab-members.js -- who is in a channel or a thread: the panel at the right, and
// the button that opens it.

import { h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { SpawnIcon } from './spawn-icon.js';
import { AgentsContext, agentStatus, KIND_ORDER, StatusDot } from './chat-tab-agents.js';
import { clockTime, dayLabel, directAddress, directWith, isAgent, isDirect, OPERATOR } from './chat-tab-model.js';
import { Signs } from './chat-tab-owner.js';
import { HarnessLogo, runsOn } from './chat-tab-runs.js';
import { MailboxCount } from './chat-tab-mailboxes.js';
import { shortAgentId } from './helpers.js';
import { groupMembers } from './message-access-dialog-model.js';
import { byNameAndPlace } from './people-order.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

// How long after a failure who is in a channel is asked for again.
const AGAIN_MS = 5000;


// writersOf are the agents in posts: who wrote them, is asked or is named, each once.
export function writersOf(posts) {
  const by = new Map();
  const add = (id, name) => { if (isAgent(id) && !by.has(id)) by.set(id, { id, name: name || id }); };
  for (const post of posts.filter(Boolean)) {
    add(post.author, post.author_name);
    add(post.state?.waits_for?.id, post.state?.waits_for?.name);
    for (const { id, name } of post.mentions || []) add(id, name);
  }
  return [...by.values()];
}

// useChannelMembers gives the agents of a channel as members. A direct message has the other one, an open
// channel its group's and the guests that the daemon knows of, asked for when it is
// opened. Of a private one the daemon says it, again with each change.
// at is another reason to ask again (actions.membersAt), members_version the daemon's.
// pending are those who are invited and have not
// answered: [{ id, name, invited_by, invited_at }]. ready says that nobody is missing. steward
// says that the role is in, whoever has it: that one has steward too, and byRole when it is in
// for nothing else.
export function useChannelMembers({ channel, snapshot, load, at = 0 }) {
  const [stored, setStored] = useState({ of: '', members: [], pending: [], steward: false });
  const asks = !!load && !!channel?.version && !directWith(channel.address);
  const id = channel?.id || '';
  const version = channel?.members_version ?? (channel?.private ? channel.version : 0);
  useEffect(() => {
    if (!asks) return undefined;
    let live = true;
    let timer = null;
    const ask = () => load(id).then(({ members, pending = [], steward = false }) => { if (live) setStored({ of: id, members, pending, steward }); }, () => { if (live) timer = setTimeout(ask, AGAIN_MS); });
    void ask();
    return () => { live = false; clearTimeout(timer); };
  }, [asks, id, version, at]);
  const ready = !asks || stored.of === id;
  if (!channel) return { members: [], pending: [], ready };
  const roster = groupMembers(snapshot, channel.group);
  const role = (agent) => roster.find((member) => member.agent_id === agent)?.role || '';
  const said = stored.of === id ? stored.members.filter((member) => member.id !== OPERATOR).map((member) => ({ ...member, role: role(member.id), byRole: !!member.steward && !member.invited && (!!channel.private || !roster.some((one) => one.agent_id === member.id)) })) : [];
  const steward = stored.of === id && stored.steward;
  const seated = said.find((member) => member.steward)?.id;
  const vacant = steward && !seated;
  const pending = stored.of === id ? stored.pending : [];
  if (channel.private && !directWith(channel.address)) return { members: said, pending, ready, steward, vacant };
  if (isDirect(channel)) return { members: isAgent(directWith(channel.address)) ? [{ id: directWith(channel.address), name: channel.name, role: '' }] : [], pending: [], ready };
  const own = roster.filter((member) => member.agent_id).map((member) => ({ id: member.agent_id, name: member.title || member.agent_id, role: member.role || '', ...(member.agent_id === seated ? { steward: true } : {}) }));
  const has = new Set(own.map((member) => member.id));
  return { members: [...own, ...said.filter((member) => (member.guest || member.steward) && !has.has(member.id))], pending, ready, steward, vacant };
}

const fits = (words, id, name) => name.toLowerCase().includes(words) || id.startsWith(words) || id.startsWith(`agt_${words}`);

// membersShown is a part of the panel: who fits the text, those who need the operator
// first. Agents that are gone are only there when they are looked for.
export function membersShown(members, agents, query) {
  const words = query.trim().toLowerCase().replace(/^@/, '');
  return members.map((member) => ({ ...member, agent: agents.get(member.id) || null, status: agentStatus(agents.get(member.id)) }))
    .filter(({ id, name, agent }) => (words ? fits(words, id, name) : agent))
    .sort((a, b) => (KIND_ORDER.indexOf(a.status?.kind) + 1 || 9) - (KIND_ORDER.indexOf(b.status?.kind) + 1 || 9)
      || byNameAndPlace({ ...a, groups: a.agent?.groups }, { ...b, groups: b.agent?.groups }));
}

// adminItem makes the agent an admin of channel, or no longer one: null where there are no
// admins, and for whoever is not in the channel. short leaves the channel's name to where
// it stands.
export function adminItem({ channel, id, name, members, actions, short = false }) {
  if (!channel || channel.kind !== 'topic' || channel.read_only || !members.some((member) => member.id === id && !member.byRole)) return null;
  const is = !!channel.admins?.includes(id);
  const label = is ? 'Remove as admin' : 'Make admin';
  const full = `${label} of ${channel.name}`;
  return { key: 'admin', label: short ? label : full, title: full, run: () => actions.setAdmin(channel, { id, name }, !is) };
}

// agentItems are what one can do with an agent, in the panel and on its card. main is the
// first of them: Groups' own Focus window where a window on the daemon's machine is of
// use, else the terminal in the page. group is where it is shown, admin its adminItem.
export function agentItems({ agent, id, name, group = '', actions, onOpen, admin = null, onTakeOut = null }) {
  const window = !!actions.windowHere?.();
  const online = !!agent?.online;
  return [
    agent && { key: 'message', label: 'Message', run: () => onOpen(directAddress(id)) },
    online && window && { key: 'focus', main: true, icon: '👁', label: 'Focus window', run: () => actions.focusWindow(agent, group) },
    online && { key: 'terminal', main: !window, label: 'Terminal', run: () => actions.terminal(agent, group) },
    agent && !online && !agent.external_steward && { key: 'start', main: true, label: agent.waking ? 'Starting…' : 'Start', disabled: !!agent.waking, run: () => actions.startNow({ id, name }) },
    agent && (actions.agentMenu ? { key: 'more', label: 'More…', opens: true, run: () => actions.agentMenu({ agentId: id, name, group }) }
      : { key: 'groups', label: 'Show in Groups', run: () => actions.showInGroups(agent, group) }),
    agent?.conv_id && { key: 'permissions', label: 'Permissions…', run: () => actions.permissions(agent) },
    admin,
    { key: 'copy', label: 'Copy id', run: () => actions.copyId(id) },
    onTakeOut && { key: 'out', label: 'Take out', title: 'Take out of this channel', danger: true, run: () => onTakeOut() },
  ].filter(Boolean);
}

function Member({ member, group, box, limit, open, onToggle, onOpen, adminOf, onTakeOut, actions }) {
  const { id, name, role, agent, status } = member;
  const act = (run) => () => { onToggle(); void run(); };
  return html`<li class="chat-member"><button data-ui-exempt type="button" class="chat-member-row" aria-expanded=${open} data-card=${id} data-card-name=${name} onClick=${onToggle}>
      <${StatusDot} id=${id} said />
      <span class="chat-member-name"><strong>${name}</strong> ${member.steward && html`<span class="ui-tag chat-steward" title="In the channel for as long as it is the Steward">✦ Steward</span>`} <${Signs} id=${id} /><${HarnessLogo} id=${id} /> <small title=${id}>${shortAgentId(id)}</small>
        <small class="chat-member-does">${[runsOn(agent)?.model, role || (member.guest && 'guest'), status?.text || 'retired or deleted'].filter(Boolean).join(' · ')}</small></span>
      <${MailboxCount} box=${box} limit=${limit} />
    </button>
    ${open && html`<div class="chat-member-acts">
      ${agentItems({ agent, id, name, group, actions, onOpen, admin: adminOf?.(member), onTakeOut: onTakeOut && (member.invited || member.steward) ? () => onTakeOut(member) : null }).filter((item) => !item.disabled)
        .map((item) => html`<${Button} key=${item.key} size="sm" variant=${item.danger ? 'danger' : undefined} title=${item.title} onClick=${act(item.run)}>${item.label}<//>`)}
    </div>`}
  </li>`;
}

// invitedWhen is who asked, and when: the day too, when that is not today.
function invitedWhen({ invited_by: by, invited_at: at }) {
  const day = dayLabel(at);
  return `by ${by?.id === OPERATOR ? 'you' : by?.name || 'somebody'}, ${day === 'Today' ? '' : `${day} `}${clockTime(at)}`;
}

// Pending are those who are invited and have not answered.
function Pending({ pending, agents, onTakeBack }) {
  return html`<div class="chat-members-part"><h3 class="ui-eyebrow">Invited, no answer yet <small>${pending.length}</small></h3>
    <ul>${pending.map((one) => html`<li key=${one.id} class="chat-member chat-member-pending" data-card=${one.id} data-card-name=${one.name}>
      <${StatusDot} id=${one.id} said />
      <span class="chat-member-name"><strong>${one.name}</strong> <small title=${one.id}>${shortAgentId(one.id)}</small>
        <small class="chat-member-does">${[invitedWhen(one), agentStatus(agents.get(one.id))?.text].filter(Boolean).join(' · ')}</small></span>
      ${onTakeBack && html`<${Button} size="sm" aria-label=${`Take back the invitation of ${one.name}`} onClick=${() => onTakeBack(one)}>Take back<//>`}
    </li>`)}</ul></div>`;
}

export function MembersButton({ writing }) {
  const { membersButton: at } = writing;
  return at ? html`<${Button} size="sm" class="chat-members-button" pressed=${at.open} aria-label=${`Members, ${at.count}`} title=${at.open ? 'Hide the members' : 'Show who is here, and what they do'} onClick=${at.onClick}>👥 ${at.count}<//>` : null;
}

// MembersList shows parts: [{ key, title, members }], the thread's before the
// channel's, and a field that finds in them. group is the group whose rows "Show in
// Groups" goes to, and onTakeOut takes one out who was invited. adminOf gives the channel's
// members their adminItem. vacant says that the Steward is in and nobody has the seat. pending are the invited ones, whom onTakeBack no longer asks; with actions.agentMenu (a phone) the agent's menu is there instead.
export function MembersList({ parts, pending = [], vacant = false, group, boxes, query, setQuery, onOpen, adminOf = null, onTakeOut = null, onTakeBack = null, actions }) {
  const agents = useContext(AgentsContext);
  const [open, setOpen] = useState('');
  const words = query.trim().toLowerCase().replace(/^@/, '');
  const asked = pending.filter(({ id, name }) => fits(words, id, name));
  const shown = parts.map((part) => ({ ...part, members: membersShown(part.members, agents, query) }));
  return html`<${Input} type="search" size="sm" class="chat-members-find" name="chat-members-find" value=${query} placeholder="Find by name or id" aria-label="Find a member by name or id" autocomplete="off"
      onInput=${(event) => setQuery(event.currentTarget.value)} />
    <div class="chat-members-list">
      ${vacant && !words && html`<p class="chat-manage-note chat-vacant">✦ The Steward is in this channel, but nobody is it now. ${onTakeOut && html`<${Button} size="sm" onClick=${() => onTakeOut({ steward: true })}>Take out<//>`}</p>`}
      ${shown.map((part) => html`<div class="chat-members-part" key=${part.key}>
        ${shown.length > 1 && html`<h3 class="ui-eyebrow">${part.title} <small>${part.members.length}</small></h3>`}
        <ul>${part.members.map((member) => { const key = `${part.key} ${member.id}`; return html`<${Member} key=${member.id} member=${member} group=${group} box=${boxes.by[member.id]} limit=${boxes.limit}
          open=${open === key} onToggle=${() => setOpen(open === key ? '' : key)} onOpen=${onOpen} adminOf=${part.key === 'channel' ? adminOf : null} onTakeOut=${part.key === 'channel' ? onTakeOut : null} actions=${actions} />`; })}</ul>
        ${!part.members.length && html`<p class="ui-empty chat-none">${query.trim() ? 'Nobody here goes by that.' : 'No agents here.'}</p>`}
      </div>`)}
      ${asked.length > 0 && html`<${Pending} pending=${asked} agents=${agents} onTakeBack=${onTakeBack} />`}
    </div>`;
}

// withWriters adds those who wrote in the posts and are gone: they are found by name.
export function withWriters(members, posts, agents) {
  const has = new Set(members.map(({ id }) => id));
  return [...members, ...writersOf(posts || []).filter(({ id }) => !has.has(id) && !agents.has(id))];
}

// MembersPanel is that at the right of the panes.
export function MembersPanel({ focusNow, onFocused, onClose, onInvite = null, onSpawn = null, ...rest }) {
  const [query, setQuery] = useState('');
  const root = useRef(null);
  // Once: the next channel's panel leaves the focus where it is.
  useEffect(() => {
    if (!focusNow) return;
    root.current?.querySelector('input')?.focus();
    onFocused();
  }, []);
  const onKeyDown = (event) => {
    if (event.key !== 'Escape' || event.isComposing || event.defaultPrevented) return;
    event.preventDefault();
    if (query) setQuery(''); else onClose();
  };
  return html`<aside ref=${root} class="chat-pane chat-members" aria-label="Members" onKeyDown=${onKeyDown}>
    <div class="chat-head"><h2 class="chat-title">Members</h2>${onInvite && html`<${Button} size="sm" class="chat-invite" onClick=${onInvite}>＋ Add<//>`}${onSpawn && html`<${Button} size="sm" class="chat-spawn" onClick=${onSpawn} aria-label="Spawn agent into this group" title="Spawn agent: start a new one in this group"><${SpawnIcon} /><//>`}<${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Hide the members" title="Hide the members (Esc)">✕<//></div>
    <${MembersList} ...${rest} query=${query} setQuery=${setQuery} />
  </aside>`;
}
