// chat-tab-members.js -- who is in a channel or a thread: the panel at the right, and
// the button that opens it.

import { h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { SpawnIcon } from './spawn-icon.js';
import { AgentsContext, agentStatus, KIND_ORDER, StatusDot } from './chat-tab-agents.js';
import { directAddress, directWith, isDirect, OPERATOR } from './chat-tab-model.js';
import { MailboxCount } from './chat-tab-mailboxes.js';
import { shortAgentId } from './helpers.js';
import { groupMembers } from './message-access-dialog-model.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

// How long after a failure who is in a channel is asked for again.
const AGAIN_MS = 5000;

const isAgent = (id) => !!id && id.startsWith('agt_');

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

// useMembers are the agents of a channel. A direct message has the other one, an open
// channel its group's and the guests that the daemon knows of, asked for when it is
// opened. Of a private one the daemon says it, again with each change.
// at is another reason to ask again (actions.membersAt).
export function useMembers({ channel, snapshot, load, at = 0 }) {
  const [stored, setStored] = useState({ of: '', members: [] });
  const asks = !!load && !!channel?.version && !directWith(channel.address);
  const id = channel?.id || '';
  const version = channel?.private ? channel.version : 0;
  useEffect(() => {
    if (!asks) return undefined;
    let live = true;
    let timer = null;
    const ask = () => load(id).then((members) => { if (live) setStored({ of: id, members }); }, () => { if (live) timer = setTimeout(ask, AGAIN_MS); });
    void ask();
    return () => { live = false; clearTimeout(timer); };
  }, [asks, id, version, at]);
  if (!channel) return [];
  const roster = groupMembers(snapshot, channel.group);
  const role = (agent) => roster.find((member) => member.agent_id === agent)?.role || '';
  const said = stored.of === id ? stored.members.filter((member) => member.id !== OPERATOR).map((member) => ({ ...member, role: role(member.id) })) : [];
  if (channel.private && !directWith(channel.address)) return said;
  if (isDirect(channel)) return isAgent(directWith(channel.address)) ? [{ id: directWith(channel.address), name: channel.name, role: '' }] : [];
  const own = roster.filter((member) => member.agent_id).map((member) => ({ id: member.agent_id, name: member.title || member.agent_id, role: member.role || '' }));
  const has = new Set(own.map((member) => member.id));
  return [...own, ...said.filter((member) => member.guest && !has.has(member.id))];
}

// membersShown is a part of the panel: who fits the text, those who need the operator
// first. Agents that are gone are only there when they are looked for.
export function membersShown(members, agents, query) {
  const words = query.trim().toLowerCase().replace(/^@/, '');
  return members.map((member) => ({ ...member, agent: agents.get(member.id) || null, status: agentStatus(agents.get(member.id)) }))
    .filter(({ id, name, agent }) => (words ? name.toLowerCase().includes(words) || id.startsWith(words) || id.startsWith(`agt_${words}`) : agent))
    .sort((a, b) => (KIND_ORDER.indexOf(a.status?.kind) + 1 || 9) - (KIND_ORDER.indexOf(b.status?.kind) + 1 || 9)
      || a.name.localeCompare(b.name, undefined, { sensitivity: 'base', numeric: true }));
}

function Member({ member, group, box, limit, open, onToggle, onOpen, onTakeOut, actions }) {
  const { id, name, role, agent, status } = member;
  const act = (run) => () => { onToggle(); void run(); };
  return html`<li class="chat-member"><button data-ui-exempt type="button" class="chat-member-row" aria-expanded=${open} onClick=${onToggle}>
      <${StatusDot} id=${id} said />
      <span class="chat-member-name"><strong>${name}</strong> <small title=${id}>${shortAgentId(id)}</small>
        <small class="chat-member-does">${[role || (member.guest && 'guest'), status?.text || 'retired or deleted'].filter(Boolean).join(' · ')}</small></span>
      <${MailboxCount} box=${box} limit=${limit} />
    </button>
    ${open && html`<div class="chat-member-acts">
      ${agent && html`<${Button} size="sm" onClick=${act(() => onOpen(directAddress(id)))}>Message<//>`}
      ${agent?.online && html`<${Button} size="sm" onClick=${act(() => actions.terminal(agent, group))}>Terminal<//>`}
      ${agent && !agent.online && !agent.waking && html`<${Button} size="sm" onClick=${act(() => actions.startNow({ id, name }))}>Start<//>`}
      ${agent && html`<${Button} size="sm" onClick=${act(() => (actions.agentMenu ? actions.agentMenu({ agentId: id, name }) : actions.showInGroups(agent, group)))}>${actions.agentMenu ? 'More…' : 'Show in Groups'}<//>`}
      <${Button} size="sm" onClick=${act(() => actions.copyId(id))}>Copy id<//>
      ${onTakeOut && member.invited && html`<${Button} size="sm" variant="danger" title="Take out of this channel" onClick=${act(() => onTakeOut(member))}>Take out<//>`}
    </div>`}
  </li>`;
}

export function MembersButton({ writing }) {
  const { membersButton: at } = writing;
  return at ? html`<${Button} size="sm" class="chat-members-button" pressed=${at.open} aria-label=${`Members, ${at.count}`} title=${at.open ? 'Hide the members' : 'Show who is here, and what they do'} onClick=${at.onClick}>👥 ${at.count}<//>` : null;
}

// MembersList shows parts: [{ key, title, members }], the thread's before the
// channel's, and a field that finds in them. group is the group whose rows "Show in
// Groups" goes to, and onTakeOut takes one out who was invited; with actions.agentMenu (a phone) the agent's menu is there instead.
export function MembersList({ parts, group, boxes, query, setQuery, onOpen, onTakeOut = null, actions }) {
  const agents = useContext(AgentsContext);
  const [open, setOpen] = useState('');
  const shown = parts.map((part) => ({ ...part, members: membersShown(part.members, agents, query) }));
  return html`<${Input} type="search" size="sm" class="chat-members-find" name="chat-members-find" value=${query} placeholder="Find by name or id" aria-label="Find a member by name or id" autocomplete="off"
      onInput=${(event) => setQuery(event.currentTarget.value)} />
    <div class="chat-members-list">
      ${shown.map((part) => html`<div class="chat-members-part" key=${part.key}>
        ${shown.length > 1 && html`<h3 class="ui-eyebrow">${part.title} <small>${part.members.length}</small></h3>`}
        <ul>${part.members.map((member) => { const key = `${part.key} ${member.id}`; return html`<${Member} key=${member.id} member=${member} group=${group} box=${boxes.by[member.id]} limit=${boxes.limit}
          open=${open === key} onToggle=${() => setOpen(open === key ? '' : key)} onOpen=${onOpen} onTakeOut=${part.key === 'channel' ? onTakeOut : null} actions=${actions} />`; })}</ul>
        ${!part.members.length && html`<p class="ui-empty chat-none">${query.trim() ? 'Nobody here goes by that.' : 'No agents here.'}</p>`}
      </div>`)}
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
    <div class="chat-head"><h2 class="chat-title">Members</h2>${onInvite && html`<${Button} size="sm" class="chat-invite" onClick=${onInvite}>＋ Invite<//>`}${onSpawn && html`<${Button} size="sm" class="chat-spawn" onClick=${onSpawn} aria-label="Spawn agent into this group" title="Spawn agent: start a new one in this group"><${SpawnIcon} /><//>`}<${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Hide the members" title="Hide the members (Esc)">✕<//></div>
    <${MembersList} ...${rest} query=${query} setQuery=${setQuery} />
  </aside>`;
}
