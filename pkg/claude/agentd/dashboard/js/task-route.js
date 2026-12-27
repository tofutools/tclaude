// task-route.js -- a task's own dashboard URL (docs/taskboard.md "A task's
// link"): /groups?task=<task-id>[@<node>]:<group>. Opening it unfolds the
// group and its Task board, scrolls to the task and opens its edit form;
// opening or closing the form records or steps back a history entry, so
// Back closes it and a shared link opens it.
//
// It is an overlay route (overlay-routes.js), the reader's and the library
// manager's mechanism: this module holds the task the location asks for, a
// board that holds that task opens its form (groups-taskboard.js
// TaskboardRows), and the board announces the form opening and closing.
//
// /groups?card=<the same> is its sibling that opens nothing: the board shows
// the task's card, outlined for a moment. What hides the card (a fold, a
// filter, a hidden column) is out of the way for as long as the address asks
// for it, and what the operator has remembered of these stays as it is.
//
// The id and the node come first and the group last, as is: an id (tk_…)
// and a node (inst_…) have a fixed alphabet, a group name may hold ':' or
// '@'.

import { createContext } from 'preact';
import { effect, signal } from '@preact/signals';
import { announceOverlay, registerOverlayRoute } from './overlay-routes.js';
import { revealDropTarget } from './drop-landing.js';
import { featureState } from './feature-state-registry.js';
import { holdFolds, releaseFolds } from './groups-fused-sections.js';
import { writeClipboard } from './insecure-origin.js';
import { dashboardState } from './snapshot-store.js';
import { followLinkedGroup } from './task-link-group.js';

const TASK_ID = /^tk_[0-9a-z]+$/;
const NODE_ID = /^inst_[0-9a-z]+$/;

// parseTaskRoute reads a `task` value: { taskId, node, group }, or null.
export function parseTaskRoute(value) {
  const text = String(value || '');
  const colon = text.indexOf(':');
  if (colon <= 0) return null;
  const head = text.slice(0, colon);
  const group = text.slice(colon + 1);
  const [taskId, node = '', extra] = head.split('@');
  if (extra !== undefined || !TASK_ID.test(taskId) || (node && !NODE_ID.test(node)) || !group) return null;
  return { taskId, node, group };
}

// formatTaskRoute is the `task` value for a task on a group's board; node is
// the linked node's id, '' for this one.
export function formatTaskRoute({ taskId, node = '', group }) {
  return `${taskId}${node ? `@${node}` : ''}:${group}`;
}

// taskPath is a task's dashboard path, for an <a href> or a copied link. On a
// peer's own view (remote-node.js) the page is that node's, so the link keeps
// node=, as every location there does (nav-history.js preservedQuery).
export function taskPath(target) {
  return groupsPath({ task: formatTaskRoute(target) });
}

// cardPath is the path that shows a task's card on its board and opens
// nothing. The phone's Board is a view of its own (phone-history.js).
export function cardPath(target) {
  return groupsPath({ card: formatTaskRoute(target), ...(onPhone() ? { own: 'board' } : {}) });
}

export const onPhone = () => globalThis.document?.documentElement?.dataset?.layout === 'phone';

function groupsPath(params) {
  const query = new URLSearchParams(params);
  const remote = globalThis.__tclaudeRemoteNode?.id;
  if (remote) query.set('node', remote);
  return `/groups?${query}`;
}

// taskURL is the whole link, on this dashboard's origin.
export function taskURL(target, origin = globalThis.location?.origin || '') {
  return `${origin}${taskPath(target)}`;
}

// sameTask says whether two route targets name one task on one board.
export function sameTask(a, b) {
  return !!a && !!b && a.taskId === b.taskId && (a.node || '') === (b.node || '') && a.group === b.group;
}

// TaskLink is the board a task title sits on, { group, node }, so the
// title's <a href> and the ⋯ Copy link can name the task. A board
// (TaskboardRows) provides it; outside one a title has no link.
export const TaskLink = createContext(null);

// copyLinkItem is the ⋯ menu's Copy link for a task on `board`.
export function copyLinkItem(taskId, board) {
  return {
    label: 'Copy link',
    attrs: { 'data-task-menu': 'copy-link', title: "The task's dashboard link: it opens the board at the task, its edit form open" },
    run: () => { writeClipboard(taskURL({ taskId, node: board.node, group: board.group })); },
  };
}

// taskRoute is the task the location asks for (its form open), or null.
export const taskRoute = signal(null);

// openTaskRoute records that a board opened a task's form: a history step,
// unless the location already names it (a restore, or the form reopened on
// itself).
export function openTaskRoute(target) {
  if (sameTask(taskRoute.value, target)) return;
  taskRoute.value = { ...target };
  announceOverlay();
}

// closeTaskRoute records that the form for `target` closed: Back, when the
// entry before is the one without it.
export function closeTaskRoute(target) {
  if (!sameTask(taskRoute.value, target)) return;
  taskRoute.value = null;
  announceOverlay({ closed: true });
}

// dropTaskRoute lets go of a task the location asks for that its board
// cannot open (gone, on another board by now, or a read-only board): the
// location drops it in place, so no later location carries it and no form
// opens out of nowhere later.
export function dropTaskRoute(target) {
  if (!sameTask(taskRoute.value, target)) return;
  taskRoute.value = null;
  announceOverlay({ replace: true });
}

// reveal unfolds a link's group and its Task board, so that the board draws the task.
function reveal(target, prefs) {
  try { revealDropTarget({ group: target.group, node: target.node, section: 'taskboard', prefs }); } catch (_) { /* a link must never break the page */ }
}

// A link (or Back/Forward) asks for a task: the board of its group opens the
// form, once that is there and unfolded.
let stopTask = () => {};
function askTask(target) {
  taskRoute.value = target;
  stopTask();
  if (!target) return;
  reveal(target);
  stopTask = followLinkedGroup(target, { wanted: () => taskRoute.peek() === target, reveal: () => reveal(target), drop: () => dropTaskRoute(target) });
}

registerOverlayRoute('task', {
  value: () => (taskRoute.value ? formatTaskRoute(taskRoute.value) : ''),
  restore: (value) => askTask(parseTaskRoute(value)),
});

// shownCard is the card that the location asks a board to show, with n to
// tell one ask from the next, or null. A board that went there sets played:
// one that is drawn again meanwhile stays where the operator is.
export const shownCard = signal(null);
let asks = 0;
let stopCard = () => {};

function setShownCard(target) {
  const released = releaseFolds();
  stopCard();
  if (target && !onPhone()) {
    const n = asks + 1;
    reveal(target, holdFolds);
    stopCard = followLinkedGroup(target, { wanted: () => shownCard.peek()?.n === n, reveal: () => reveal(target, holdFolds), drop: dropCard });
  } else if (released) featureState('groups')?.rerender?.();
  shownCard.value = target ? { ...target, n: ++asks } : null;
}

// leaveCard lets go of the card: its view was left.
export function leaveCard() {
  if (shownCard.peek()) setShownCard(null);
}

// dropCard takes the card out of the location in place; its board can't show it.
export function dropCard() {
  leaveCard();
  announceOverlay({ replace: true });
}

// openCardAsTask opens the form of a task that its board can't show, in
// place of the card, as a link to the task does.
export function openCardAsTask(target) {
  setShownCard(null);
  askTask(target);
  announceOverlay({ replace: true });
}

registerOverlayRoute('card', {
  value: () => (shownCard.peek() ? formatTaskRoute(shownCard.peek()) : ''),
  restore: (value) => setShownCard(parseTaskRoute(value)),
});

// Another tab ends it, before the router records the way there.
effect(() => { if (dashboardState.activeTab.value !== 'groups') leaveCard(); });
