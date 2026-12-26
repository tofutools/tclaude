// chat-tab-order.js -- the order of the groups and channels in the chat's list. The groups
// have that of the Groups tab (group-order.js) while the list goes together with it, and
// else the chat's own. The Groups tab has no channels: their order in a group is always the
// chat's own.

import { useRef, useState } from 'preact/hooks';
import { GROUP_ORDER_KEY, groupOrderPref, insertGroupBeside, setGroupOrderPref, sortGroupsByPref } from './group-order.js';

// '0' when the chat folds and orders its list by itself.
export const SYNC = 'tclaude.dash.chat.foldsync';
export const OWN_ORDER = 'tclaude.dash.chat.groupOrder';
// { group: [the ids of its channels] }, those in no group under ''
export const CHANNEL_ORDER = 'tclaude.dash.chat.channelOrder';

// orderKey is where the order of the groups is read. One that was switched off before the
// chat had an order goes by the Groups tab until something is moved.
const orderKey = (prefs) => (prefs.getItem(SYNC) === '0' && prefs.getItem(OWN_ORDER) !== null ? OWN_ORDER : GROUP_ORDER_KEY);
export const inOrder = (groups, prefs) => sortGroupsByPref(groups, prefs, orderKey(prefs));
// orderNow is a text that is another one when an order is.
export const orderNow = (prefs) => [SYNC, GROUP_ORDER_KEY, OWN_ORDER, CHANNEL_ORDER].map((key) => prefs?.getItem(key)).join('\n');

function channelOrder(prefs, group) {
  try {
    const ids = JSON.parse(prefs.getItem(CHANNEL_ORDER) || '{}')?.[group];
    return Array.isArray(ids) ? ids : [];
  } catch { return []; }
}
// topicsInOrder: one that has no place yet stands after those that have.
export function topicsInOrder(topics, group, prefs) {
  const ids = channelOrder(prefs, group);
  if (!ids.length) return topics;
  const rank = ({ id }) => { const at = ids.indexOf(id); return at < 0 ? ids.length : at; };
  return [...topics].sort((a, b) => rank(a) - rank(b));
}

// keepOwnOrder begins the chat's own order with what is there now.
export const keepOwnOrder = (prefs) => setGroupOrderPref(groupOrderPref(prefs, orderKey(prefs)) || [], prefs, OWN_ORDER);

const isTopic = ({ channel }) => !!channel && channel.kind !== 'main';

// besides are the names (of groups) or ids (of channels) among which a row can be moved, as
// they stand. of is { group } or { channel }, a main channel being its group.
export function besides(roots, of) {
  if (of.channel?.no_group) return roots.find((node) => node.free)?.topics.map(({ id }) => id) || [];
  const name = of.group ?? of.channel.group;
  const among = (nodes) => {
    const known = nodes.filter((node) => node.of);
    const node = known.find((one) => one.group === name);
    if (node) return isTopic(of) ? node.topics.map(({ id }) => id) : known.map(({ group }) => group);
    for (const one of nodes) { const found = among(one.children); if (found.length) return found; }
    return [];
  };
  const names = among(roots);
  return names.includes(isTopic(of) ? of.channel.id : name) ? names : [];
}

// moveBeside puts a group or channel before or after another one beside it. groups are all
// of the snapshot: those without a row here keep their places.
export function moveBeside(of, anchor, before, { roots, groups, prefs }) {
  if (isTopic(of)) {
    const { group = '', id } = of.channel;
    const ids = channelOrder(prefs, group);
    prefs.mergeItem(CHANNEL_ORDER, { [group]: insertGroupBeside([...ids, ...besides(roots, of).filter((one) => !ids.includes(one))], id, anchor, before) });
    return;
  }
  const names = inOrder([...groups], prefs).map(({ name }) => name);
  setGroupOrderPref(insertGroupBeside(names, of.group ?? of.channel.group, anchor, before), prefs, prefs.getItem(SYNC) === '0' ? OWN_ORDER : GROUP_ORDER_KEY);
}

// moveItems are the entries of a row's menu, which stays open for more steps (stays).
// move(of, anchor, before) does it.
export function moveItems(of, roots, move) {
  const names = besides(roots, of);
  if (names.length < 2) return [];
  const at = names.indexOf(isTopic(of) ? of.channel.id : of.group ?? of.channel.group);
  return [
    { key: 'up', label: 'Move up', stays: true, disabled: at === 0, run: () => move(of, names[at - 1], true) },
    { key: 'down', label: 'Move down', stays: true, disabled: at === names.length - 1, run: () => move(of, names[at + 1], false) },
  ];
}

const ofRow = ({ node, channel }) => (channel ? { channel } : { group: node.group });
export const canDrag = (row) => (row.channel ? !row.loose && !!row.inGroup : !!row.node.of);

// dropFor says where what is dragged would land over a row: { anchor, before, key }, key
// being the row with the line. A group goes before or after all of another one, its channels
// and subgroups included. null where it cannot go, or would stay where it is.
export function dropFor(dragged, over, rows, roots, isUpper) {
  if (!over || !canDrag(dragged)) return null;
  const up = dragged.path.slice(0, dragged.channel ? undefined : -1);
  if (!up.every((name, at) => over.path[at] === name)) return null;
  const anchor = dragged.channel ? over.path.length === up.length && canDrag(over) && over.channel?.id : over.path[up.length];
  const own = dragged.channel ? dragged.channel.id : dragged.node.group;
  const names = besides(roots, ofRow(dragged));
  if (!anchor || anchor === own || !names.includes(anchor)) return null;
  const block = dragged.channel ? [over] : rows.filter((row) => row.path[up.length] === anchor && up.every((name, at) => row.path[at] === name));
  const before = isUpper(block[0].key, block.at(-1).key);
  if (names.indexOf(own) === names.indexOf(anchor) + (before ? -1 : 1)) return null;
  return { anchor, before, key: before ? block[0].key : block.at(-1).key };
}

const TYPE = 'application/x-tclaude-chat-order';

// useListDrag moves rows by dragging. on are the handlers of the tree, and look(row) the
// attributes of one of its rows.
export function useListDrag({ rows, roots, folds }) {
  const [dragged, setDragged] = useState('');
  const [drop, setDrop] = useState(null);
  const last = useRef(null); // what a dragover showed, for the drop
  const show = (next) => { if (next?.key !== last.current?.key || next?.before !== last.current?.before) { last.current = next; setDrop(next); } };
  const rowOf = (event) => rows.find(({ key }) => key === event.target.closest?.('[data-row]')?.dataset.row);
  const row = rows.find(({ key }) => key === dragged);
  const end = () => { setDragged(''); show(null); };
  const on = {
    onDragStart: (event) => {
      const from = rowOf(event);
      if (!from || !canDrag(from)) return;
      event.dataTransfer.setData(TYPE, from.key);
      event.dataTransfer.effectAllowed = 'all'; // it is a link too, which can go elsewhere
      setDragged(from.key);
      // Heard there also when the row has gone from the list meanwhile.
      event.target.addEventListener('dragend', end, { once: true });
    },
    onDragOver: (event) => {
      if (!row) return;
      const box = (key) => [...event.currentTarget.querySelectorAll('[data-row]')].find((one) => one.dataset.row === key).getBoundingClientRect();
      const next = dropFor(row, rowOf(event), rows, roots, (first, final) => event.clientY < (box(first).top + box(final).bottom) / 2);
      show(next);
      if (!next) return;
      event.preventDefault();
      event.dataTransfer.dropEffect = 'move';
    },
    onDragLeave: (event) => { if (!event.currentTarget.contains(event.relatedTarget)) show(null); },
    onDrop: (event) => {
      const to = last.current;
      if (!row || !to) return;
      event.preventDefault();
      folds.move(ofRow(row), to.anchor, to.before);
      end();
    },
  };
  const look = ({ key }) => ({ class: `chat-tree-row${key === dragged ? ' chat-dragged' : ''}${drop?.key === key ? ` chat-drop-${drop.before ? 'before' : 'after'}` : ''}`, 'data-row': key });
  return { on, look };
}
