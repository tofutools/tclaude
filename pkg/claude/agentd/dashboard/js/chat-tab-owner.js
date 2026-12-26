// chat-tab-owner.js -- the signs at an agent's name: a crown when it owns the group of the
// open channel, a shield when it is an admin of the channel. They say who is that now, also
// at old posts. A direct message has none.

import { createContext, h } from 'preact';
import { useContext, useMemo } from 'preact/hooks';
import htm from 'htm';
import { isDirect } from './chat-tab-model.js';
import { groupMembers } from './message-access-dialog-model.js';

const html = htm.bind(h);

const OwnersContext = createContext({ group: '', name: '', ids: [], admins: [] });

// Owners tells the names in it who owns channel's group, and who its admins are.
export function Owners({ snapshot, channel, children }) {
  const group = channel && !isDirect(channel) ? channel.group || '' : '';
  const place = group || (channel?.no_group && !isDirect(channel));
  const name = place ? channel.name : '';
  const ids = group ? groupMembers(snapshot, group).filter((member) => member.owner && member.agent_id).map((member) => member.agent_id).sort() : [];
  const admins = place ? [...(channel.admins || [])].sort() : [];
  // The same value while nobody was made one: the rows are not drawn with each snapshot.
  const value = useMemo(() => ({ group, name, ids, admins }), [group, name, ids.join(' '), admins.join(' ')]);
  return html`<${OwnersContext.Provider} value=${value}>${children}<//>`;
}

// useSigned says whether the agent with an id has a sign.
export function useSigned() {
  const { ids, admins } = useContext(OwnersContext);
  return (id) => ids.includes(id) || admins.includes(id);
}

// Signs stand beside the name of the agent with this id, not in it: what is copied is
// the name.
export function Signs({ id }) {
  const { group, name, ids, admins } = useContext(OwnersContext);
  return html`${ids.includes(id) && html`<span class="chat-crown" role="img" aria-label=${`Owner of ${group}`} title=${`Owner of ${group}`}>👑</span>`}
    ${admins.includes(id) && html`<span class="chat-admin" role="img" aria-label=${`Admin of ${name}`} title=${`Admin of ${name}`}><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 2.5 4 5.6v6c0 5 3.4 8.3 8 9.9 4.6-1.6 8-4.9 8-9.9v-6z" /></svg></span>`}`;
}
