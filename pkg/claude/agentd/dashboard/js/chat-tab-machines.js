// chat-tab-machines.js -- the channels that links open on other machines, as the list has
// them: each machine with its groups, and what is folded.
//
//   createMachines    what the machines say, asked once a minute while the chat is seen
//   machineRows       a machine's groups and channels, as rows of the list
//   useMachineFolds   what is folded; open is how all of it starts

import { signal } from '@preact/signals';
import { useMemo } from 'preact/hooks';
import { clockTime } from './chat-tab-model.js';
import { groupNodes, treeRows } from './chat-tab-tree.js';
import { dashPrefs } from './prefs.js';

export const LIST_MS = 60_000;
const AGAIN_MS = 10_000; // when tclaude here gave no answer

// The answers of a machine that is off or busy, whose channels may be there all the same.
const OFF = ['peer_unreachable', 'peer_invalid_response', 'peer_failed', 'peer_busy'];

// takeMachines makes the list from an answer: [{ name, off, problem, channels, readAt }], by
// name. A machine that is off keeps the channels that it had, and readAt says since when.
export function takeMachines(before, { channels = [], silent = [] }, now) {
  const machines = new Map();
  const of = (name) => {
    if (!machines.has(name)) machines.set(name, { name, off: false, problem: '', channels: [], readAt: now });
    return machines.get(name);
  };
  for (const channel of channels) of(channel.machine).channels.push(channel);
  // It is asked for each group by itself, so one can have answered and another not.
  for (const { machine: name, problem, code, channels: kept, as_of: asOf } of silent) {
    const machine = of(name);
    if (!OFF.includes(code)) { machine.problem ||= problem; continue; }
    if (machine.off) continue;
    machine.off = true;
    const had = before.find((one) => one.name === name);
    const answered = new Set(machine.channels.map(({ group }) => group));
    machine.channels.push(...(kept || had?.channels || []).filter(({ group }) => !answered.has(group)));
    machine.readAt = kept && asOf ? Date.parse(asOf) : had?.readAt || 0;
  }
  return [...machines.values()].sort((a, b) => a.name.localeCompare(b.name));
}

// offText is what stands beside a machine's name, '' when it is there.
export function offText({ off, problem, channels, readAt }, now = Date.now()) {
  if (!off) return problem && !channels.length ? 'opens nothing' : '';
  if (!channels.length || !readAt) return 'doesn’t answer';
  const at = new Date(readAt);
  const day = at.toDateString() === new Date(now).toDateString() ? '' : `${at.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })} `;
  return `doesn’t answer · as of ${day}${clockTime(at.toISOString())}`;
}

// createMachines keeps that list. tick is for as long as somebody sees the chat.
export function createMachines({ api, now = Date.now }) {
  const list = signal([]);
  let due = 0;
  let running = false;
  const read = async () => {
    running = true;
    try {
      list.value = takeMachines(list.peek(), await api.channelsThere(), now());
      due = now() + LIST_MS;
    } catch { due = now() + AGAIN_MS; } finally { running = false; }
  };
  return {
    list,
    find: (id) => list.value.flatMap(({ channels }) => channels).find((channel) => channel.id === id) || null,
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
