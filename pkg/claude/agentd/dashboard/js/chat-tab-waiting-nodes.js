// chat-tab-waiting-nodes.js -- whose chats Waiting for you looks at beside this machine's, as
// { self, nodes }: on the computer the ticked ones, and on the phone, which has no ticking, all that
// are linked. A page that shows another machine's dashboard has that one alone.

import { fleetState } from './fleet-state.js';
import { remoteNodeID } from './fleet-model.js';
import { uniqueNodeNames } from './fleet-merged-model.js';
import { tickedNodes } from './fleet-scope.js';

const NOBODY = { self: null, nodes: [] };
// Two machines can have given themselves the same name.
function of(fleet, nodes) {
  const names = uniqueNodeNames([fleet.self, ...fleet.peers].map((node) => ({ node })));
  const named = (node) => ({ ...node, name: names.get(node.id) });
  return { self: named(fleet.self), nodes: nodes.filter((node) => !node.local).map(named) };
}

export function tickedMachines(state = fleetState, remote = remoteNodeID()) {
  const fleet = state.fleet.value;
  const fused = state.fused.value;
  return !fleet || !fused || remote ? NOBODY : of(fleet, tickedNodes(fleet, fused));
}

export function allMachines(state = fleetState, remote = remoteNodeID()) {
  const fleet = state.fleet.value;
  return !fleet || remote ? NOBODY : of(fleet, fleet.peers);
}
