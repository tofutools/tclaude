// chat-tab-writing.js -- what a view of the chat needs to show the open channel and
// to write in it, the same for the Chat tab and the phone.

import { useEffect, useMemo } from 'preact/hooks';
import { createDrafts } from './chat-tab-drafts.js';
import { directWith, isDirect, peopleOf } from './chat-tab-model.js';
import { createOffline } from './chat-tab-offline.js';
import { groupMembers } from './message-access-dialog-model.js';

// useChatWriting gives the open channel with its name, who is online, and what the
// panes take as `writing`. A view adds its own to that, and can bring its drafts.
export function useChatWriting({ state, snapshot, actions, drafts: own = null }) {
  const drafts = useMemo(() => own || createDrafts(), []);
  const offline = useMemo(() => (actions.wakes ? createOffline({ wakes: actions.wakes, start: actions.start }) : null), []);
  const agents = snapshot.value?.agents || [];
  const online = new Set(agents.filter((agent) => agent.online).map((agent) => agent.agent_id));
  const channel = state.channel.value;
  const other = agents.find((agent) => agent.agent_id === directWith(channel?.address));
  // One that has no post yet has no name of its own.
  const opened = channel && isDirect(channel) ? { ...channel, name: channel.name || other?.title || 'an agent' } : channel;
  const members = isDirect(opened) ? [other].filter(Boolean) : groupMembers(snapshot.value, opened?.group);
  useEffect(() => { offline?.seen(online); });
  return { opened, online, writing: { actions, drafts, offline, online, shown: state.shown.value, members, people: peopleOf(members) } };
}
