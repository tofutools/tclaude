// chat-tab-owner.js -- the sign at the name of an agent that owns the group of the open
// channel. It says who owns it now, also at old posts, and comes from the snapshot. A
// direct message has none.

import { createContext, h } from 'preact';
import { useContext, useMemo } from 'preact/hooks';
import htm from 'htm';
import { isDirect } from './chat-tab-model.js';
import { groupMembers } from './message-access-dialog-model.js';

const html = htm.bind(h);

const OwnersContext = createContext({ group: '', ids: [] });

// Owners tells the names in it who owns channel's group.
export function Owners({ snapshot, channel, children }) {
  const group = channel && !isDirect(channel) ? channel.group || '' : '';
  const ids = group ? groupMembers(snapshot, group).filter((member) => member.owner && member.agent_id).map((member) => member.agent_id).sort() : [];
  // The same value while nobody was made an owner: the rows are not drawn with each snapshot.
  const value = useMemo(() => ({ group, ids }), [group, ids.join(' ')]);
  return html`<${OwnersContext.Provider} value=${value}>${children}<//>`;
}

// useOwns says whether the agent with an id owns the group.
export function useOwns() {
  const { ids } = useContext(OwnersContext);
  return (id) => ids.includes(id);
}

// Crown stands beside the name of the agent with this id, not in it: what is copied is
// the name.
export function Crown({ id }) {
  const { group, ids } = useContext(OwnersContext);
  return ids.includes(id) ? html`<span class="chat-crown" role="img" aria-label=${`Owner of ${group}`} title=${`Owner of ${group}`}>👑</span>` : null;
}
