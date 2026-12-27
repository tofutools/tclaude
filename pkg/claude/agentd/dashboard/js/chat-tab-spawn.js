// chat-tab-spawn.js -- spawning an agent from a channel, a thread or a direct message, with the
// dialog that Groups has.
// An agent of the group is in its open channels by itself. In a private one it is not, so
// it is added as soon as it is in the group.

import { directWith, isDirect } from './chat-tab-model.js';
import { groupMembers } from './message-access-dialog-model.js';
import { dashPrefs } from './prefs.js';

const EVERY = 2000;
const TRIES = 60;
const pause = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });

const LAST_GROUP = 'tclaude.dash.chat.group';
// noteGroup keeps the group whose channel was open last.
export function noteGroup(channel, prefs = dashPrefs) {
  const group = !channel || isDirect(channel) || channel.no_group ? '' : channel.group;
  if (group && prefs.getItem(LAST_GROUP) !== group) prefs.setItem(LAST_GROUP, group);
}

// spawnGroup is the group that an agent is spawned into from there: { name, fixed }, or null when
// none can be. A channel's own is fixed. Else it can be changed, and is one of the agent that the
// direct message is with, first the one whose channel was open last.
export function spawnGroup(channel, snapshot, last = dashPrefs.getItem(LAST_GROUP) || '') {
  if (!channel || channel.along || channel.read_only || channel.archived_at || channel.machine) return null;
  const alive = (snapshot?.groups || []).filter((group) => !group.archived && !group.virtual).map(({ name }) => name);
  if (!isDirect(channel) && !channel.no_group) return alive.includes(channel.group) && !channel.group_deleted ? { name: channel.group, fixed: true } : null;
  const other = directWith(channel.address);
  const its = isDirect(channel) ? ((snapshot?.agents || []).find((agent) => agent.agent_id === other)?.groups || []).filter((name) => alive.includes(name)) : [];
  const from = its.length ? its : alive;
  return from.length ? { name: from.includes(last) ? last : from[0], fixed: false } : null;
}

// spawnFrom is what the dialog is told of the channel: a note to show, and what to do
// with the new agent. It opens no terminal over the chat.
// thread is the one that the agent is started in, { id, title }; else its task starts one in
// the channel. first is { name, profile } of a try before.
export function spawnFrom({ channel, thread = null, first = null, snapshot, add, notify, wait = pause }) {
  // Its thread is never in a direct message.
  if (isDirect(channel)) return { onSpawned: null, note: 'You write in a direct message, but the thread goes to a channel: everybody in it can read the text. Choose “No thread” to give it to the agent alone.' };
  const free = !!channel.no_group;
  const at = thread ? { thread, ...first } : free ? { thread: { id: channel.id, title: channel.name } } : { place: channel.id };
  // The daemon lets an agent in that is started in a thread there.
  if (!(channel.private || free) || thread) return { note: '', onSpawned: null, ...at };
  const failed = (why) => notify(`The new agent was not added to ${channel.name}${why ? `: ${why}` : ''}. Use “Add agents…” there.`, true);
  return {
    ...at,
    note: free ? `The agent is let into ${channel.name}. One that you queue is not, unless its thread starts there.` : `${channel.name} is private: the agent is added to it once it runs. One that you queue is not.`,
    async onSpawned(answer) {
      // Its thread there has let it in.
      if (free && answer?.chat?.thread && answer.chat.channel === channel.address) return;
      const id = answer?.agent_id;
      if (!id) { failed('it does not run yet'); return; }
      let why = 'it did not come up in time';
      for (let tries = 0; tries < TRIES; tries += 1) {
        if ((free ? snapshot()?.agents || [] : groupMembers(snapshot(), channel.group)).some((agent) => agent.agent_id === id)) {
          try {
            await add(channel, id);
            return;
          } catch (error) {
            why = error.message;
            // A 404 can be an agent that is not all there yet; other refusals stay.
            if (error.status >= 400 && error.status < 500 && error.status !== 404) break;
          }
        }
        await wait(EVERY);
      }
      failed(why);
    },
  };
}
