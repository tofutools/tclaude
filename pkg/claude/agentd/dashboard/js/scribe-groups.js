// scribe-groups.js — visibility policy for daemon-created scribe groups.

import { fleetOwnName } from './fleet-merged-model.js';

// The daemon gives stewards a shared scribe-kind group. Check its reserved
// name on its own node, never an agent title or a user group's name alone.
export function scribeGroupVisible(group, visibility = {}) {
  if (!group?.scribe || group.online > 0) return true;
  return fleetOwnName(group) === 'steward' ? !!visibility.steward : !!visibility.scribe;
}
