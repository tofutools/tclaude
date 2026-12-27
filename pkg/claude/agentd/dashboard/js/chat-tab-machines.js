// chat-tab-machines.js -- the channels that links open on other machines, as the list has
// them: each machine with its groups, and what is folded.
//
//   createMachines    what the machines say, asked once a minute while the chat is seen
//   machineRows       a machine's groups and channels, as rows of the list
//   useMachineFolds   what is folded; open is how all of it starts
//
// A machine doesn't keep what somebody on another one has read there. So the page does: the
// number of the last post seen in each channel. What is there at first sight counts as seen.

import { batch, computed, signal } from '@preact/signals';
import { useMemo } from 'preact/hooks';
import { clockTime } from './chat-tab-model.js';
import { groupNodes, treeRows } from './chat-tab-tree.js';
import { dashPrefs } from './prefs.js';

export const LIST_MS = 60_000;
export const MACHINE_SEEN = 'tclaude.dash.chat.machines.seen';
const AGAIN_MS = 10_000; // when tclaude here gave no answer

// The answers of a machine that is off or busy.
const OFF = ['peer_unreachable', 'peer_invalid_response', 'peer_failed', 'peer_busy'];

// takeMachines makes the list from an answer: [{ name, why, problem, channels, readAt }], by
// name. One that didn't say what it has (why) keeps the channels that it had, and readAt says
// since when. Only not_found says that nothing is open there.
export function takeMachines(before, { channels = [], silent = [] }, now) {
  const machines = new Map();
  const of = (name) => {
    if (!machines.has(name)) machines.set(name, { name, why: '', problem: '', channels: [], readAt: now });
    return machines.get(name);
  };
  for (const channel of channels) of(channel.machine).channels.push(channel);
  // It is asked for each group by itself, so one can have answered and another not.
  for (const { machine: name, problem, code, groups = [], channels: kept, as_of: asOf } of silent) {
    const machine = of(name);
    if (code === 'not_found') { machine.problem ||= problem; continue; }
    if (!machine.why) machine.problem = problem;
    machine.why ||= OFF.includes(code) ? 'doesn’t answer' : 'can’t be listed now';
    const had = before.find((one) => one.name === name);
    const known = new Set(machine.channels.map(({ id }) => id));
    machine.channels.push(...(kept || had?.channels || []).filter(({ id, group }) => groups.includes(group) && !known.has(id)));
    machine.readAt = kept && asOf ? Date.parse(asOf) : had?.readAt || 0;
  }
  return [...machines.values()].sort((a, b) => a.name.localeCompare(b.name));
}

// offText is what stands beside a machine's name, '' when all is there.
export function offText({ why, problem, channels, readAt }, now = Date.now()) {
  if (!why) return problem && !channels.length ? 'opens nothing' : '';
  if (!channels.length || !readAt) return why;
  const at = new Date(readAt);
  const day = at.toDateString() === new Date(now).toDateString() ? '' : `${at.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })} `;
  return `${why} · as of ${day}${clockTime(at.toISOString())}`;
}

// createMachines keeps that list. tick is for as long as somebody sees the chat.
export function createMachines({ api, now = Date.now, prefs = dashPrefs }) {
  const answered = signal([]);
  const changes = signal(0);
  const seen = () => { try { return JSON.parse(prefs.getItem(MACHINE_SEEN)) || {}; } catch { return {}; } };
  const note = (patch) => { if (Object.keys(patch).length) { prefs.mergeItem(MACHINE_SEEN, patch); changes.value += 1; } };
  const list = computed(() => {
    void changes.value;
    const upTo = seen();
    return answered.value.map((machine) => ({ ...machine, channels: machine.channels.map((channel) => {
      const posts = (channel.last_seq || 0) - (upTo[channel.id] ?? Infinity);
      return posts > 0 ? { ...channel, unread: { posts, named: 0 } } : channel;
    }) }));
  });
  let due = 0;
  let running = false;
  const read = async () => {
    running = true;
    try {
      // Another browser can have seen more meanwhile.
      const [answer] = await Promise.all([api.channelsThere(), answered.peek().length ? prefs.refreshItem?.(MACHINE_SEEN) : null]);
      const next = takeMachines(answered.peek(), answer, now());
      const known = seen();
      note(Object.fromEntries(next.flatMap(({ channels }) => channels).filter(({ id }) => known[id] === undefined).map(({ id, last_seq: last }) => [id, last || 0])));
      batch(() => { answered.value = next; changes.value += 1; });
      due = now() + LIST_MS;
    } catch { due = now() + AGAIN_MS; } finally { running = false; }
  };
  return {
    list,
    find: (id) => list.value.flatMap(({ channels }) => channels).find((channel) => channel.id === id) || null,
    // see notes that a channel was seen up to a post, and seePosts that some posts were, which
    // says it of the channel only when nothing before them is new.
    see(id, seq) { const upTo = seen()[id]; if (id && seq > (upTo ?? -1)) note({ [id]: seq }); },
    seePosts(id, seqs) {
      const upTo = seen()[id];
      if (upTo === undefined) return;
      let last = upTo;
      while (seqs.includes(last + 1)) last += 1;
      if (last > upTo) note({ [id]: last });
    },
    tick() { if (api.channelsThere && !running && now() >= due) void read(); },
  };
}

// The order that the operator gave the groups here is not for one there of the same name.
const NO_ORDER = { getItem: () => null };

// machineRows gives { rows, hidden }: its rows, and what is new in all of it together.
export function machineRows(machine, { folds, current = '' }) {
  const roots = groupNodes({ channels: machine.channels, prefs: NO_ORDER });
  const isOpen = ({ group }) => folds.isOpen(machine.name, group);
  const hidden = { posts: 0, named: 0 };
  for (const { main, inside } of roots) for (const one of [main?.unread, inside]) { hidden.posts += one?.posts || 0; hidden.named += one?.named || 0; }
  return { hidden, rows: roots.flatMap((root) => treeRows(root, { isOpen, current })).map((row) => ({ ...row, depth: row.depth + 1 })) };
}

export const MACHINE_FOLDS = 'tclaude.dash.chat.machines.folds';
const keyOf = (machine, group) => (group === undefined ? machine : `${machine}/${group}`);

export function createMachineFolds(prefs = dashPrefs) {
  const changes = signal(0);
  const stored = () => { try { return JSON.parse(prefs.getItem(MACHINE_FOLDS)) || {}; } catch { return {}; } };
  return {
    // Without a group it is the machine as a whole.
    isOpen: (machine, group) => { void changes.value; return stored()[keyOf(machine, group)] !== false; },
    setOpen(machine, group, open) { prefs.mergeItem(MACHINE_FOLDS, { [keyOf(machine, group)]: open }); changes.value += 1; },
  };
}

export const useMachineFolds = (prefs) => useMemo(() => createMachineFolds(prefs), []);
