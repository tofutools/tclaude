// task-link-group.js -- the group that a link to a task needs (task-route.js). Only a board
// that is drawn takes up the link, so this shows the group although the Groups filter hides it,
// until the tab is left, and says so when the group or its node isn't there.

import { effect } from '@preact/signals';
import { featureState } from './feature-state-registry.js';
import { fusedGroupListing } from './group-order.js';
import { isPageNode } from './node-api.js';
import { shellToast } from './shell-state.js';
import { dashboardState } from './snapshot-store.js';

const LOOK_MS = 200;

// findLinkedGroup says where a link's group is: { here: true }, { missing: <what to say> }, or
// {} while that is not known yet. stale: it is missing in the page's own snapshot, which may be
// older than the group.
export function findLinkedGroup({ group, node = '' }) {
  if (isPageNode(node)) {
    const snapshot = featureState('groups')?.snapshot?.value;
    if (!snapshot) return {};
    return (snapshot.groups || []).some((g) => g.name === group) ? { here: true } : { missing: `There is no group “${group}” here.`, stale: true };
  }
  const scope = featureState('fleet')?.view?.value;
  if (!scope?.statusLoaded) return {};
  const known = [scope.fleet?.self, ...(scope.fleet?.peers || [])].find((n) => n?.id === node);
  if (!known) return { missing: `The group “${group}” is on a node that isn't linked here.` };
  const { name } = known;
  const there = scope.fused ? (fusedGroupListing()?.fleet_nodes || []).find((n) => n.node.id === node) : null;
  if (there?.loaded) {
    return fusedGroupListing().groups.some((g) => g.fleet_node?.id === node && g.name === `${group}@${there.node.name}`)
      ? { here: true } : { missing: `There is no group “${group}” on ${name}.` };
  }
  if (!known.local && !known.online) return { missing: `${name} is offline, so its group “${group}” can't be shown.` };
  if (scope.fused === null || (scope.fused !== 'all' && !scope.fused.includes(node))) return { missing: `The group “${group}” is on ${name}, which this page doesn't show. Pick ${name} at the top.` };
  return there?.failure ? { missing: `${name} doesn't answer, so its group “${group}” can't be shown.` } : {};
}

// followLinkedGroup holds the group in the list and unfolds it once it is there. wanted says
// whether the location still asks for the link, reveal unfolds, and drop lets go of the link
// when there is nothing to show. Returns what stops it.
export function followLinkedGroup(target, { wanted, reveal, drop, notify = shellToast, timers = globalThis }) {
  let timer = 0;
  let stopped = false;
  let reread = false;
  const look = async () => {
    if (stopped || !wanted()) return;
    const groups = featureState('groups');
    groups?.hold?.(target);
    let found = findLinkedGroup(target);
    if (found.stale && !reread) {
      reread = true;
      try { await featureState('groups-actions')?.refresh?.(); } catch (_) { /* the snapshot as it is, then */ }
      if (stopped || !wanted()) return;
      found = findLinkedGroup(target);
    }
    if (found.here) {
      groups?.setFocusedRun?.(null); // an open run is in the boards' place
      reveal();
    } else if (found.missing) {
      groups?.hold?.(null);
      drop();
      notify(found.missing, true);
    } else {
      timer = timers.setTimeout(look, LOOK_MS);
      timer?.unref?.(); // a page test ends although it never shows its groups
    }
  };
  timer = timers.setTimeout(look, 0);
  return () => { stopped = true; timers.clearTimeout(timer); };
}

effect(() => { if (dashboardState.activeTab.value !== 'groups') featureState('groups')?.hold?.(null); });
