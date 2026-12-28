// chat-tab-names.js -- what the text field needs to offer names, and a text to lead to the
// channels that it names: the channels that the operator can read, and who was here lately.

import { createContext, h } from 'preact';
import { useContext, useMemo } from 'preact/hooks';
import htm from 'htm';
import { placeOf } from './chat-tab-absent.js';
import { agentsById } from './chat-tab-agents.js';
import { mailboxText } from './chat-tab-mailboxes.js';
import { channelLabel, channelParts, chatLocation, latelyIn } from './chat-tab-model.js';
import { toPath } from './nav-history-core.js';

const html = htm.bind(h);

// NamesContext: all are the channels that are known, by id, and listed those that the list
// keeps up to date; group is that of the open one;
// operator is what the operator calls themselves, '' for nothing; direct: it is a direct message;
// load() reads the rest of the channels; lately() are the ids of who wrote or was named.
// outside: it is a place on another machine, where nobody can name everybody at once.
export const NO_NAMES = { all: new Map(), listed: new Map(), group: '', operator: '', load() {}, lately: () => [] };
export const NamesContext = createContext(NO_NAMES);

function useById(channels) {
  const now = channels.map((channel) => [channel.id, channel.name, channel.group, channel.private, channel.archived_at].join(' ')).join('\n');
  return useMemo(() => new Map(channels.map((channel) => [channel.id, channel])), [now]);
}

// useNames is its value. It is the same one for as long as no channel, and not the operator, has another name.
export function useNames({ listed, channels, group = '', operator = '', direct = false, load = () => {}, feeds = [] }) {
  const all = useById(channels);
  const kept = useById(listed);
  return useMemo(() => ({ all, listed: kept, group, operator, direct, load, lately: () => latelyIn(feeds.flatMap((feed) => { const view = feed?.view.peek(); return view ? [view.first, ...(view.posts || [])] : []; })) }), [all, kept, group, operator, direct, load, ...feeds]);
}

// peopleHere is whom a post in the open channel can name: its members, guests too, and
// the other agents, with where they are not (away). ready says that all members are known.
export function peopleHere(members, snapshot, boxes, { channel = null, ready = false } = {}) {
  // Who is in a group is an agent too, also when the list of agents has not come.
  const agents = new Map([...(snapshot?.groups || []).flatMap((group) => group.members || []).map((member) => [member.agent_id, member]), ...agentsById(snapshot)]);
  const here = new Set(members.map(({ id }) => id));
  const away = `Not in this ${placeOf(channel)}`;
  const others = ready ? (snapshot?.agents || []).filter((agent) => agent.agent_id && agent.title && !here.has(agent.agent_id))
    .map((agent) => ({ id: agent.agent_id, name: agent.title, online: !!agent.online, groups: agent.groups || [], note: (agent.groups || []).join(', '), away })) : [];
  return members.filter(({ id, name }) => name && agents.has(id)).map(({ id, name, role }) => {
    const note = mailboxText(boxes.by[id], boxes.limit);
    return { id, name, online: !!agents.get(id).online, groups: agents.get(id).groups || [], ...(role ? { role } : {}), ...(note ? { note } : {}) };
  }).concat(others);
}

// ChannelNames is a text with the channels in it as links. In a row that leads somewhere
// itself (row) a link cannot be in it, and the click is taken from the row. plain draws the
// text between them.
export function ChannelNames({ text, channels, row = false, plain = (part) => part }) {
  const { listed } = useContext(NamesContext);
  return channelParts(text, channels).map((part, index) => {
    if (typeof part === 'string') return plain(part);
    const { link } = part;
    const label = channelLabel(link, listed.get(link.id));
    const title = `${label.slice(1)}${link.archived_at ? ', archived' : ''}`;
    return row ? html`<span key=${index} class="chat-channel-link" data-chat-channel=${link.id} title=${title}>${label}</span>`
      : html`<a key=${index} class="chat-channel-link" data-chat-channel=${link.id} href=${toPath(chatLocation(link.id))} title=${title}>${label}</a>`;
  });
}

// channelClicks goes on what holds all of the chat, for the capture: before the row. A
// click that opens a tab of its own is the browser's.
export const channelClicks = (onOpen) => (event) => {
  const name = event.target.closest?.('[data-chat-channel]');
  if (!name || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
  event.preventDefault();
  event.stopPropagation();
  onOpen(name.dataset.chatChannel);
};
