// task-link-group.js -- the group that a link to a task needs (task-route.js). Only a board
// that is drawn takes up the link, so this shows the group although the Groups filter hides it,
// until the tab is left, and says so when the group or its node isn't there.

import { effect } from '@preact/signals';
import { featureState } from './feature-state-registry.js';
import { isTicked, parseFused } from './fleet-scope.js';
import { fusedGroupListing } from './group-order.js';
import { isPageNode, selfNodeID } from './node-api.js';
import { shellToast } from './shell-state.js';
import { dashboardState } from './snapshot-store.js';

const LOOK_MS = 200;

// findLinkedGroup says where a link's group is: { here: true }, { missing: <what to say> }, or
// {} while that is not known yet. asked is when the link was: an older answer of a node may lack
// a new group. stale: it is missing in the page's own snapshot, which may be older too.
export function findLinkedGroup({ group, node = '' }, asked = 0) {
  const page = isPageNode(node);
  if (page) {
    const snapshot = featureState('groups')?.snapshot?.value;
    if (!snapshot) return {};
    if (!(snapshot.groups || []).some((g) => g.name === group)) return { missing: `There is no group “${group}” here.`, stale: true };
  }
  const scope = featureState('fleet')?.view?.value;
  const fused = scope ? scope.fused : parseFused(globalThis.location?.search);
  // No fleet, and the page leaves the fused view.
  if (page && (!fused || scope?.noFleet)) return { here: true };
  // A read of the fleet that failed says nothing: the next one does.
  if (!scope || (!scope.fleet && !scope.noFleet)) return {};
  const id = page ? globalThis.__tclaudeRemoteNode?.id || selfNodeID() : node;
  const known = [scope.fleet?.self, ...(scope.fleet?.peers || [])].find((n) => n?.id === id);
  if (!known) return { missing: `The group “${group}” is on a node that isn't linked here.` };
  const { name } = known;
  const listing = fused ? fusedGroupListing() : null;
  const there = (listing?.fleet_nodes || []).find((n) => n.node.id === id);
  if (there?.loaded && listing.groups.some((g) => g.fleet_node?.id === id && g.name === `${group}@${there.node.name}`)) return { here: true };
  if (!known.local && !known.online) return { missing: `${name} is offline, so its group “${group}” can't be shown.` };
  if (!fused || !isTicked(fused, id)) return { missing: `The group “${group}” is on ${name}, which this page doesn't show. Pick ${name} at the top.` };
  if (page) return {};
  // One failed read is followed by another.
  if (there?.failure && there.failures > 1) return { missing: `${name} doesn't answer, so its group “${group}” can't be shown.` };
  return there?.loaded && !there.failure && there.receivedAt >= asked ? { missing: `There is no group “${group}” on ${name}.` } : {};
}

// followLinkedGroup holds the group in the list and unfolds it once it is there. wanted says
// whether the location still asks for the link, reveal unfolds, and drop lets go of the link
// when there is nothing to show. In another tab it waits for the way back. Returns what stops it.
export function followLinkedGroup(target, { wanted, reveal, drop, notify = shellToast, timers = globalThis }) {
  const asked = Date.now();
  let timer = 0;
  let stopped = false;
  let reread = false;
  const away = () => dashboardState.activeTab.peek() !== 'groups';
  const look = async () => {
    timer = 0;
    if (stopped || away() || !wanted()) return;
    const groups = featureState('groups');
    groups?.hold?.(target);
    let found = findLinkedGroup(target, asked);
    if (found.stale && !reread) {
      reread = true;
      try { await featureState('groups-actions')?.refresh?.(); } catch (_) { /* the snapshot as it is, then */ }
      if (stopped || away() || !wanted()) return;
      found = findLinkedGroup(target, asked);
    }
    if (found.here) {
      stop();
      groups?.setFocusedRun?.(null); // an open run is in the boards' place
      reveal();
    } else if (found.missing) {
      stop();
      groups?.hold?.(null);
      drop();
      notify(found.missing, true);
    } else later(LOOK_MS);
  };
  function later(ms) {
    timers.clearTimeout(timer);
    timer = timers.setTimeout(look, ms);
    timer?.unref?.(); // a page test ends although it never shows its groups
  }
  const leave = dashboardState.activeTab.subscribe((tab) => { if (tab === 'groups') later(0); });
  function stop() { stopped = true; timers.clearTimeout(timer); leave(); }
  return stop;
}

effect(() => { if (dashboardState.activeTab.value !== 'groups') featureState('groups')?.hold?.(null); });
