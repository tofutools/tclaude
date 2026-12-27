// chat-tab-tree.js -- the groups in the chat's list as a tree: a group's channels, and
// under them its subgroups with theirs. What is folded, and the order (chat-tab-order.js), is
// what the Groups tab has (tclaude.dash.group.<name>), or, with that switched off, the chat's
// own.

import { h } from 'preact';
import { useEffect, useMemo } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { channelTree, freeChannels } from './chat-tab-model.js';
import { longer, NO_MUTES } from './chat-tab-mute.js';
import { featureState } from './feature-state-registry.js';
import { CHANNEL_ORDER, inOrder, keepOwnOrder, moveBeside, moveItems, orderNow, OWN_ORDER, SYNC, topicsInOrder } from './chat-tab-order.js';
import { GROUP_ORDER_KEY } from './group-order.js';
import { announceFusedSections, setFusedSectionOpen, setGroupBoxOpen, subgroupsSectionOpen } from './groups-fused-sections.js';
import { distributePendingToGroups } from './groups-state.js';
import { buildGroupTree, realGroupOpen } from './groups-view-model.js';
import { dashPrefs } from './prefs.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// What the chat has folded when it folds by itself: { group: open }.
export const OWN_FOLDS = 'tclaude.dash.chat.folds';
const ofGroups = (key) => key === GROUP_ORDER_KEY || (key.startsWith('tclaude.dash.group.') && !key.startsWith('tclaude.dash.group.offline.')) || key.startsWith('tclaude.dash.groups.fused.subgroups.');

const add = (a, b) => ({ posts: a.posts + (b?.posts || 0), named: a.named + (b?.named || 0) });
const NONE = { posts: 0, named: 0 };

// groupNodes are the groups as the Groups tab nests and orders them, those only that have
// a channel or something under them that has: { group, main, topics, children, of, inside, mute }.
// of is the snapshot's group, null for one that is not in it; those come last. inside is
// what is new under the row, all together. online: an agent in it is, or in a group under it,
// also one without a row.
export function groupNodes({ channels = [], groups = [], mutes = NO_MUTES, prefs = dashPrefs }) {
  const byGroup = new Map(channelTree(channels).map((entry) => [entry.group, entry]));
  const real = inOrder(groups.filter((group) => !group.virtual), prefs);
  const known = new Map(real.map((group) => [group.name, group]));
  const muted = new Map(mutes.groups.map((one) => [one.group, { ...one, from: 'group' }]));
  const awake = new Set();
  const node = (group, children, mute = null) => {
    const { main = null, topics = [] } = byGroup.get(group) || {};
    if (!main && !topics.length && !children.length) return null;
    const inside = children.reduce((sum, child) => add(add(sum, child.main?.unread), child.inside), topics.reduce((sum, { unread }) => add(sum, unread), NONE));
    return { group, main, topics: topicsInOrder(topics, group, prefs), children, of: known.get(group) || null, inside, mute, online: awake.has(group) };
  };
  const from = ({ group, children }, above = null) => {
    const mute = longer(above, muted.get(group.name));
    const under = children.map((child) => from(child, mute));
    if (children.some((child) => awake.has(child.group.name)) || known.get(group.name).members?.some(({ online }) => online)) awake.add(group.name);
    return node(group.name, under.filter(Boolean), mute);
  };
  return [
    ...buildGroupTree(real.map(({ name, parent }) => ({ name, parent })), () => true).map((root) => from(root)).filter(Boolean),
    ...[...byGroup.keys()].filter((group) => !known.has(group)).map((group) => node(group, [])),
  ];
}

// freeNode has the channels in no group as its topics, and freeRows are their rows.
export const freeNode = ({ channels = [], prefs = dashPrefs }) => ({ group: '', free: true, main: null, topics: topicsInOrder(freeChannels(channels), '', prefs), children: [], of: null, inside: NONE });
// NO_CHANNELS says what they are for, while there is none.
export const NO_CHANNELS = 'For a topic of more than one group.';
export const freeRows = (node) => node.topics.map((channel) => ({ key: channel.id, depth: 0, path: [''], channel, inGroup: true }));

// ONLINE is '1' while the list has only the groups with somebody online.
export const ONLINE = 'tclaude.dash.chat.onlineonly';

// withSomebody leaves of the roots the groups with an agent online, those with something new,
// that of the channel `current`, and the groups above them. away are the names of the others:
// of a group that goes with all under it, only its own.
export function withSomebody(roots, current = '') {
  const away = [];
  const keep = (node) => {
    if (node.free) return node;
    const from = away.length;
    const children = node.children.map(keep).filter(Boolean);
    const news = add(node.inside, node.main?.unread);
    if (children.length || node.online || news.posts > 0 || news.named > 0
      || (current && [node.main, ...node.topics].some((channel) => channel?.id === current))) return { ...node, children };
    away.splice(from, Infinity, node.group);
    return null;
  };
  return { roots: roots.map(keep).filter(Boolean), away };
}

export const foldable = (node) => node.topics.length > 0 || node.children.length > 0;

// treeRows are a node's rows from top to bottom: { key, depth, path, node } for a group's own,
// with open and what is new in it while it is folded (hidden), and
// { key, depth, path, channel } for a topic. path are the groups from the root to it. Of what
// is folded only the channel `current` has a row, which is loose.
export function treeRows(root, { isOpen, current = '' }) {
  const rows = [];
  const walk = (node, depth, above) => {
    const path = [...above, node.group];
    const open = foldable(node) && isOpen(node);
    const row = { key: `group ${node.group}`, depth, path, node, open, hidden: NONE };
    rows.push(row);
    if (open) {
      for (const channel of node.topics) rows.push({ key: channel.id, depth: depth + 1, path, channel, inGroup: !!node.of });
      for (const child of node.children) walk(child, depth + 1, path);
      return;
    }
    const channel = current && within(node, current);
    if (channel) rows.push({ key: channel.id, depth: depth + 1, path, channel, loose: true });
    row.hidden = { posts: node.inside.posts - (channel?.unread?.posts || 0), named: node.inside.named - (channel?.unread?.named || 0) };
  };
  walk(root, 0, []);
  return rows;
}

function within(node, id) {
  const topic = node.topics.find((channel) => channel.id === id);
  if (topic) return topic;
  for (const child of node.children) {
    const found = child.main?.id === id ? child.main : within(child, id);
    if (found) return found;
  }
  return null;
}

function readOwn(prefs) {
  try {
    const own = JSON.parse(prefs.getItem(OWN_FOLDS) || '{}');
    return own && typeof own === 'object' ? own : {};
  } catch { return {}; }
}

// createFolds says what is folded and changes it. start() listens for the Groups tab here,
// and for the same dashboard's other pages: those of this browser at once, and one on
// another device whenever this page comes back into view.
export function createFolds({ prefs = dashPrefs, doc = globalThis.document, Channel = globalThis.BroadcastChannel, redraw = () => { announceFusedSections(); featureState('groups')?.rerender?.(); } } = {}) {
  const changes = signal(0);
  const synced = () => prefs.getItem(SYNC) !== '0';
  const matters = (key) => [SYNC, ONLINE, OWN_FOLDS, OWN_ORDER, CHANNEL_ORDER].includes(key) || (synced() && ofGroups(key));
  const changed = () => { changes.value += 1; };
  const shared = (node) => realGroupOpen(node.of || { name: node.group }, prefs)
    && (!node.children.length || subgroupsSectionOpen(node.of, prefs));
  const isOpen = (node) => {
    // The channels of deleted groups are in no group of the Groups tab.
    if (synced() && node.group) return shared(node);
    return readOwn(prefs)[node.group] ?? (node.group ? shared(node) : true);
  };
  const took = () => { changed(); if (synced()) redraw(); };
  const refresh = async () => { if (await prefs.refreshAll?.(matters)) took(); };
  // What the list is made of (useGroupTree), and all groups there are. Its rows are made
  // anew for each move: a menu can be ahead of the list.
  let shown = { of: {}, groups: [], current: '' };
  const onlineOnly = () => prefs.getItem(ONLINE) === '1';
  const listed = (nodes, current) => (onlineOnly() ? withSomebody(nodes, current).roots : nodes);
  const roots = () => [freeNode({ ...shown.of, prefs }), ...groupNodes({ ...shown.of, prefs })];
  const move = (of, anchor, before) => {
    moveBeside(of, anchor, before, { roots: roots(), groups: shown.groups, prefs });
    took();
  };
  return {
    changes,
    synced,
    isOpen,
    shows(of, groups, current) { shown = { of, groups, current }; },
    onlineOnly,
    setOnlineOnly(on) { prefs.setItem(ONLINE, on ? '1' : '0'); changed(); },
    // move puts a group or channel ({ group } or { channel }) beside another one, and
    // moves are the entries of its menu that do it.
    move,
    moves: (of) => moveItems(of, listed(roots(), shown.current), move),
    nodeOf(group) {
      const find = (nodes) => { for (const node of nodes) { const found = node.group === group ? node : find(node.children); if (found) return found; } return null; };
      return find(roots());
    },
    setOpen(node, open) {
      if (!synced() || !node.group) prefs.mergeItem(OWN_FOLDS, { [node.group]: open });
      else {
        setGroupBoxOpen(node.group, open, prefs);
        // The Groups tab folds the subgroups by themselves too: they show when both are open.
        if (open && node.children.length) setFusedSectionOpen(node.group, 'subgroups', true, prefs);
        redraw();
      }
      changed();
    },
    // setSynced(false) begins with what is folded now, and the order there is.
    setSynced(on, roots) {
      if (!on) {
        const own = {};
        const keep = (node) => { if (foldable(node)) own[node.group] = isOpen(node); node.children.forEach(keep); };
        roots.forEach(keep);
        prefs.setItem(OWN_FOLDS, JSON.stringify(own));
        keepOwnOrder(prefs);
      }
      prefs.setItem(SYNC, on ? '1' : '0');
      changed();
      // What other pages folded in Groups meanwhile was not taken in here.
      if (on) void refresh();
    },
    start() {
      const channel = typeof Channel === 'function' ? new Channel('tclaude-chat-folds') : null;
      const unwatch = prefs.watch?.((key, value) => {
        if (!matters(key)) return;
        changed();
        channel?.postMessage({ key, value });
      });
      if (channel) {
        channel.onmessage = ({ data }) => {
          if (typeof data?.key !== 'string' || !matters(data.key)) return;
          prefs.syncItem(data.key, data.value);
          took();
          // What was folded there while this page had its own is not known here.
          if (data.key === SYNC && synced()) void refresh();
        };
      }
      const seen = () => { if (doc.visibilityState !== 'hidden') void refresh(); };
      doc.addEventListener('visibilitychange', seen);
      return () => {
        unwatch?.();
        channel?.close();
        doc.removeEventListener('visibilitychange', seen);
      };
    },
  };
}

export function useFolds(prefs) {
  const folds = useMemo(() => createFolds({ prefs }), []);
  useEffect(() => folds.start(), []);
  return folds;
}

// useGroupTree gives the roots and, for each of them that the list has (listed), its rows, and
// free, those in no group. away are the groups with nobody online, left out or not. opened is the
// channel that is open, current the one that has a row in any case.
export function useGroupTree({ channels, mutes, snapshot, folds, prefs, current = '', opened = current }) {
  void folds.changes.value;
  // As the Groups tab has them: one with an agent on its way is open there.
  const groups = useMemo(() => distributePendingToGroups(snapshot?.groups || [], snapshot?.pending || []).groups, [snapshot?.groups, snapshot?.pending]);
  const order = orderNow(prefs);
  const roots = useMemo(() => groupNodes({ channels, groups, mutes, prefs }), [channels, groups, mutes, order]);
  const free = useMemo(() => freeNode({ channels, prefs }), [channels, order]);
  folds.shows({ channels, groups, mutes }, snapshot?.groups || [], opened);
  const some = withSomebody(roots, opened);
  const listed = folds.onlineOnly() ? some.roots : roots;
  return { roots, listed, away: some.away, free, some: roots.some(foldable), trees: listed.map((root) => ({ key: root.group, rows: treeRows(root, { isOpen: folds.isOpen, current }) })) };
}

const SyncIcon = () => html`<svg class="chat-sync-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 11a8 8 0 0 0-14.3-4L4 9M4 4v5h5M4 13a8 8 0 0 0 14.3 4L20 15M20 20v-5h-5" /></svg>`;

export function SyncButton({ folds, roots }) {
  void folds.changes.value;
  const on = folds.synced();
  return html`<${Button} size="sm" class="chat-fold-sync" pressed=${on} aria-label="Fold and order together with the Groups tab" onClick=${() => folds.setSynced(!on, roots)}
    title=${on ? 'On: a group that you fold or move here is folded or moved in the Groups tab too, and the other way round. Click to give this list a folding and an order of its own.'
      : 'Off: this list has a folding and an order of its own. Click to have those of the Groups tab.'}><${SyncIcon} /><//>`;
}

// OnlineButton is on while all groups are shown; off, those with nobody online are left out. AwayLine says at the end how many they
// are, and has the same switch.
export const allGroupsText = (all) => (all ? 'On: all groups are shown. Click to see only those with somebody online, or with something new.' : 'Off: only groups with somebody online, or with something new. Click to see all.');
export function OnlineButton({ folds }) {
  void folds.changes.value;
  const all = !folds.onlineOnly();
  return html`<${AllButton} all=${all} label="Show all groups" title=${allGroupsText(all)} onAll=${(on) => folds.setOnlineOnly(!on)} />`;
}

// AllButton is on while a list is shown whole, and LeftOut the line below it: text says how many are
// left out, or would be, and names who.
export const AllButton = ({ all, label, title, onAll }) => html`<${Button} size="sm" class="chat-all-groups" pressed=${all} aria-label=${label} title=${title} onClick=${() => onAll(!all)}><span class="chat-all-groups-sign" aria-hidden="true"></span><//>`;
export const LeftOut = ({ all, names, text, onAll }) => html`<p class="chat-away" title=${names.join(', ')}>${text} · <button data-ui-exempt type="button" onClick=${() => onAll(!all)}>${all ? 'Hide' : 'Show'}</button></p>`;

export function AwayLine({ folds, away }) {
  void folds.changes.value;
  if (!away.length) return null;
  const on = folds.onlineOnly();
  return html`<${LeftOut} all=${!on} names=${away} text=${on ? `${away.length} more, nobody online` : `${away.length} with nobody online`} onAll=${(all) => folds.setOnlineOnly(!all)} />`;
}

// treeKey does what the left and right arrow do in a tree: fold and unfold, and go to the
// row above or below in it. rows are the elements, row the one that has the focus.
export function treeKey(event, rows, row) {
  const level = Number(row.getAttribute('aria-level'));
  if (!level || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  const open = row.getAttribute('aria-expanded');
  const at = rows.indexOf(row);
  const levelOf = (one) => Number(one?.getAttribute('aria-level'));
  event.preventDefault();
  if (event.key === 'ArrowRight') {
    if (open === 'false') row.parentElement.querySelector('.chat-tree-fold').click();
    else if (open === 'true' && levelOf(rows[at + 1]) > level) rows[at + 1].focus();
  } else if (open === 'true') row.parentElement.querySelector('.chat-tree-fold').click();
  else rows.slice(0, at).findLast((one) => levelOf(one) > 0 && levelOf(one) < level)?.focus();
}
