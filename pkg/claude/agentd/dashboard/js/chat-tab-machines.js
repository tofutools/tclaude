// chat-tab-machines.js -- the channels that links open on other machines, as the list has
// them: each machine with its groups, and what is folded.
//
//   createMachines    what the machines say, asked once a minute while the chat is seen, and how
//                     much there is for the operator, which this machine knows
//   machineRows       a machine's groups and channels, as rows of the list
//   listedMachines    which of them the list has: all, or without those that don't answer
//   useMachineFolds   what is folded; open is how all of it starts
//
// A machine doesn't keep what somebody on another one has read there. So the page does: the
// number of the last post seen in each channel. What is there at first sight counts as seen.

import { batch, computed, signal } from '@preact/signals';
import { h } from 'preact';
import { useMemo } from 'preact/hooks';
import htm from 'htm';
import { clockTime } from './chat-tab-model.js';
import { AllButton, groupNodes, LeftOut, treeRows } from './chat-tab-tree.js';
import { dashPrefs } from './prefs.js';

const html = htm.bind(h);

export const LIST_MS = 60_000;
export const MACHINE_SEEN = 'tclaude.dash.chat.machines.seen';
const SHOWN_MOST = 500; // the daemon takes no more at once
const AGAIN_MS = 10_000; // when tclaude here gave no answer

// The answers of a machine that is off or busy.
const OFF = ['peer_unreachable', 'peer_invalid_response', 'peer_failed', 'peer_busy'];
const SILENT = 'doesn’t answer';
// One that answered before is left out of the list only when it missed this many readings in a row.
const MISSES = 2;

// takeMachines makes the list from an answer: [{ name, why, problem, channels, readAt, missed }], by
// name. One that didn't say what it has (why) keeps the channels that it had, and readAt says
// since when. Only not_found says that nothing is open there. missed is how often in a row it gave
// no answer at all; one that never gave this page any has missed enough.
export function takeMachines(before, { channels = [], silent = [] }, now) {
  const machines = new Map();
  const of = (name) => {
    if (!machines.has(name)) machines.set(name, { name, why: '', problem: '', channels: [], readAt: now, missed: 0 });
    return machines.get(name);
  };
  for (const channel of channels) of(channel.machine).channels.push(channel);
  const spoke = new Set([...channels.map(({ machine }) => machine), ...silent.filter(({ code }) => !OFF.includes(code)).map(({ machine }) => machine)]);
  // It is asked for each group by itself, so one can have answered and another not.
  for (const { machine: name, problem, code, groups = [], channels: kept, as_of: asOf } of silent) {
    const machine = of(name);
    if (code === 'not_found') { machine.problem ||= problem; continue; }
    if (!machine.why) machine.problem = problem;
    machine.why ||= OFF.includes(code) ? SILENT : 'can’t be listed now';
    const had = before.find((one) => one.name === name);
    const known = new Set(machine.channels.map(({ id }) => id));
    machine.channels.push(...(kept || had?.channels || []).filter(({ id, group }) => groups.includes(group) && !known.has(id)));
    machine.readAt = kept && asOf ? Date.parse(asOf) : had?.readAt || 0;
    if (!spoke.has(name)) machine.missed = had ? had.missed + 1 : MISSES;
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

// What another machine sends as a number can be anything.
const isNumber = (seq) => Number.isSafeInteger(seq) && seq >= 0;

// createMachines keeps that list. tick is for as long as somebody sees the chat.
export function createMachines({ api, now = Date.now, prefs = dashPrefs }) {
  const answered = signal([]);
  const named = signal({}); // by channel
  const told = new Map(); // by channel, which posts were said to be shown, and at what number
  const changes = signal(0);
  const seen = () => { try { return JSON.parse(prefs.getItem(MACHINE_SEEN)) || {}; } catch { return {}; } };
  const note = (patch) => { if (Object.keys(patch).length) { prefs.mergeItem(MACHINE_SEEN, patch); changes.value += 1; } };
  const list = computed(() => {
    void changes.value;
    const upTo = seen();
    // waits: something there is for the operator, also in a channel that the list doesn't have.
    const waits = new Set(Object.entries(named.value).filter(([, count]) => count > 0).map(([id]) => id.slice(id.indexOf('@') + 1)));
    return answered.value.map((machine) => ({ ...machine, waits: waits.has(machine.name), channels: machine.channels.map((channel) => {
      // In what is muted nothing is new, but a question has its number.
      const posts = channel.mute ? 0 : (channel.last_seq || 0) - (upTo[channel.id] ?? Infinity);
      const forYou = named.value[channel.id] || 0;
      return posts > 0 || forYou ? { ...channel, unread: { posts: Math.max(0, posts), named: forYou } } : channel;
    }) }));
  });
  // Another browser can have seen more meanwhile, and that is not to be undone.
  let refreshing = null;
  const refresh = () => (refreshing ||= Promise.resolve(prefs.refreshItem?.(MACHINE_SEEN)).then((more) => { if (more) changes.value += 1; }, () => {}).finally(() => { refreshing = null; }));
  // raise notes what next(upTo) makes of the number that is there, when that is more.
  const raise = async (id, next) => {
    const isMore = () => { const upTo = seen()[id]; return next(upTo) > (upTo ?? -1); };
    if (!id || !isMore()) return;
    await refresh();
    if (isMore()) note({ [id]: next(seen()[id]) });
  };
  let due = 0;
  let running = null;
  const readNow = async () => {
    try {
      const [answer] = await Promise.all([api.channelsThere(), refresh()]);
      const next = takeMachines(answered.peek(), answer, now());
      const known = seen();
      // One that said all it has doesn't have the others any more.
      const whole = new Set(next.filter(({ why, problem }) => !why && !problem).map(({ name }) => name));
      const there = new Set(next.flatMap(({ channels }) => channels).map(({ id }) => id));
      note(Object.fromEntries([
        ...Object.keys(known).filter((id) => !there.has(id) && whole.has(id.slice(id.indexOf('@') + 1))).map((id) => [id, null]),
        ...next.flatMap(({ channels }) => channels).filter(({ id }) => known[id] === undefined).map(({ id, last_seq: last }) => [id, isNumber(last) ? last : 0]),
      ]));
      batch(() => { answered.value = next; changes.value += 1; });
      due = now() + LIST_MS;
    } catch { due = now() + AGAIN_MS; } finally { running = null; }
  };
  const read = () => (running ||= readNow());
  return {
    list,
    find: (id) => list.value.flatMap(({ channels }) => channels).find((channel) => channel.id === id) || null,
    setNamed(next = {}) { if (JSON.stringify(next) !== JSON.stringify(named.peek())) named.value = next; },
    // showed says which posts of a channel were in view, while some there are for the operator.
    // A question stays for all that: its number is no reason to say the same again.
    async showed(id, posts) {
      const count = named.peek()[id];
      const what = `${count} ${posts.join(' ')}`;
      if (!count || !posts.length || !api.seenThere || told.get(id) === what) return;
      told.set(id, what);
      try { await api.seenThere(posts.slice(-SHOWN_MOST)); } catch { told.delete(id); }
    },
    // unmuted takes a mute off what is known here: a machine that is off doesn't say it.
    unmuted({ kind, id }) {
      const off = (channel) => channel.mute?.from === kind && (kind === 'machine' ? channel.machine : channel.id) === id;
      answered.value = answered.peek().map((machine) => ({ ...machine, channels: machine.channels.map((channel) => (off(channel) ? { ...channel, mute: undefined } : channel)) }));
    },
    // again asks them now, after something was changed here.
    async again() { await running; await read(); },
    // see notes that a channel was seen up to a post, and seePosts that some posts were, which
    // says it of the channel only when nothing before them is new.
    see: (id, seq) => raise(id, () => (isNumber(seq) ? seq : -1)),
    seePosts: (id, seqs) => raise(id, (upTo) => (upTo === undefined ? -1 : seqs.filter(isNumber).sort((a, b) => a - b).reduce((last, seq) => (seq === last + 1 ? seq : last), upTo))),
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

// listedMachines gives { listed, silent }: silent are the names of those that don't answer, left out
// or not. One stays that has something for the operator, or of which something is open: current is
// that address.
export function listedMachines(machines, { answeringOnly = false, current = '' }) {
  const isSilent = ({ name, missed, waits }) => missed >= MISSES && !waits && !(current.includes('@') && current.slice(current.indexOf('@') + 1) === name);
  return { listed: answeringOnly ? machines.filter((one) => !isSilent(one)) : machines, silent: machines.filter(isSilent).map(({ name }) => name) };
}

const allMachinesText = (all) => (all ? 'On: all machines are shown. Click to leave out those that don’t answer.' : 'Off: without machines that don’t answer. Click to see all.');
export const MachinesButton = ({ folds }) => html`<${AllButton} all=${!folds.answeringOnly()} label="Show all machines" title=${allMachinesText(!folds.answeringOnly())} onAll=${(all) => folds.setAnsweringOnly(!all)} />`;
export function SilentLine({ folds, silent }) {
  if (!silent.length) return null;
  const all = !folds.answeringOnly();
  const doNot = silent.length === 1 ? SILENT : 'don’t answer';
  return html`<${LeftOut} all=${all} names=${silent} text=${`${silent.length} ${all ? 'that ' : 'more, '}${doNot}`} onAll=${(on) => folds.setAnsweringOnly(!on)} />`;
}

// ANSWERING is '1' while the list leaves out the machines that don't answer.
export const ANSWERING = 'tclaude.dash.chat.machines.answeringonly';
export const MACHINE_FOLDS = 'tclaude.dash.chat.machines.folds';
const keyOf = (machine, group) => (group === undefined ? machine : `${machine}/${group}`);

export function createMachineFolds(prefs = dashPrefs) {
  const changes = signal(0);
  const stored = () => { try { return JSON.parse(prefs.getItem(MACHINE_FOLDS)) || {}; } catch { return {}; } };
  return {
    answeringOnly: () => { void changes.value; return prefs.getItem(ANSWERING) === '1'; },
    setAnsweringOnly(on) { prefs.setItem(ANSWERING, on ? '1' : '0'); changes.value += 1; },
    // Without a group it is the machine as a whole.
    isOpen: (machine, group) => { void changes.value; return stored()[keyOf(machine, group)] !== false; },
    setOpen(machine, group, open) { prefs.mergeItem(MACHINE_FOLDS, { [keyOf(machine, group)]: open }); changes.value += 1; },
  };
}

export const useMachineFolds = (prefs) => useMemo(() => createMachineFolds(prefs), []);
