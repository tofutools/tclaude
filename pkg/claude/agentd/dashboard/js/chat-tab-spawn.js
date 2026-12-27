// chat-tab-spawn.js -- spawning an agent from a channel, with the dialog that Groups has.
// An agent of the group is in its open channels by itself. In a private one it is not, so
// it is added as soon as it is in the group.

import { groupMembers } from './message-access-dialog-model.js';

const EVERY = 2000;
const TRIES = 60;
const pause = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });

// spawnFrom is what the dialog is told of the channel: a note to show, and what to do
// with the new agent. It opens no terminal over the chat.
// thread is the one that the agent is started in, { id, title }; else its task starts one in
// the channel. first is { name, profile } of a try before.
export function spawnFrom({ channel, thread = null, first = null, snapshot, add, notify, wait = pause }) {
  const at = thread ? { thread, ...first } : { place: channel.id };
  // The daemon lets an agent in that is started in a thread there.
  if (!channel.private || thread) return { note: '', onSpawned: null, ...at };
  const failed = (why) => notify(`The new agent was not added to ${channel.name}${why ? `: ${why}` : ''}. Use “Add agents…” there.`, true);
  return {
    ...at,
    note: `${channel.name} is private: the agent is added to it once it runs. One that you queue is not.`,
    async onSpawned(answer) {
      const id = answer?.agent_id;
      if (!id) { failed('it does not run yet'); return; }
      let why = 'it did not come up in time';
      for (let tries = 0; tries < TRIES; tries += 1) {
        if (groupMembers(snapshot(), channel.group).some((member) => member.agent_id === id)) {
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
