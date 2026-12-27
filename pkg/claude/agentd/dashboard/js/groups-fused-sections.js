// groups-fused-sections.js -- the fold state of a group's sections: the
// Agents and Processes sections of each group card, and its Subgroups
// section. A choice is remembered per group and section; with none, Agents
// shows, Processes shows only when it has something in it, and Subgroups
// shows only when there are some and the group has no members of its own
// (see groups-list.js), so a quiet group
// costs one line rather than a block.

import { signal } from '@preact/signals';
import { dashPrefs } from './prefs.js';

function prefKey(group, section) {
  return `tclaude.dash.groups.fused.${section}.${group}`;
}

// held are the folds that a link opened to show what is in them, for as long
// as the address asks for it (task-route.js). They read as open, and what is
// remembered stays as it was. holdFolds takes them in place of the prefs;
// the operator's own choice ends the hold on its fold.
const held = new Set();
export const holdFolds = { getItem: () => null, setItem: (key) => { held.add(key); } };
export const foldHeld = (key) => held.has(key);
export function releaseFolds() {
  if (!held.size) return false;
  held.clear();
  announceFusedSections();
  return true;
}

// fusedSectionOpen is the remembered choice, or `auto` when there is none.
export function fusedSectionOpen(group, section, auto, prefs = dashPrefs) {
  if (held.has(prefKey(group, section))) return true;
  const saved = prefs.getItem(prefKey(group, section));
  return saved === null ? auto : saved === '1';
}

export function setFusedSectionOpen(group, section, open, prefs = dashPrefs) {
  held.delete(prefKey(group, section));
  prefs.setItem(prefKey(group, section), open ? '1' : '0');
}

// setGroupBoxOpen remembers a group box's fold (groups-list.js's GroupBox):
// `key` is the box's data-group-key, group@node in the fused view. A box
// set from outside it redraws on announceFusedSections.
export function setGroupBoxOpen(key, open, prefs = dashPrefs) {
  held.delete(`tclaude.dash.group.${key}`);
  prefs.setItem(`tclaude.dash.group.${key}`, open ? '1' : '0');
}

// fusedSectionsRevision is read by every drawn section (FusedSection) and
// group box (GroupBox), so
// announceFusedSections redraws them all at once after a choice was set
// from outside them (a drop landing, a cross-link jump). Without it a
// section memoized under an unchanged snapshot kept its old fold until the
// next poll changed its props.
export const fusedSectionsRevision = signal(0);

export function announceFusedSections() {
  fusedSectionsRevision.value += 1;
}

// subgroupsSectionAuto is the Subgroups default: open only for a group whose
// own body would otherwise be empty, such as a pure container of subgroups.
export function subgroupsSectionAuto(group) {
  return !(group.members || []).length;
}

// subgroupsSectionOpen says whether a group's subgroups are drawn, which
// decides who owns their activity bots (see group-tree-activity.js).
export function subgroupsSectionOpen(group, prefs = dashPrefs) {
  return fusedSectionOpen(group.name, 'subgroups', subgroupsSectionAuto(group), prefs);
}

// revealGroupPath opens every ancestor of a group, its row and its Subgroups
// section, so a hand-off into a nested group (a spawn, a process start)
// lands somewhere drawn. `groups` are the snapshot's real groups.
export function revealGroupPath(name, groups, prefs = dashPrefs) {
  const byName = new Map((groups || []).map((group) => [group.name, group]));
  const seen = new Set([name]);
  let parent = byName.get(name)?.parent;
  while (parent && byName.has(parent) && !seen.has(parent)) {
    seen.add(parent);
    prefs.setItem(`tclaude.dash.group.${parent}`, '1');
    setFusedSectionOpen(parent, 'subgroups', true, prefs);
    parent = byName.get(parent).parent;
  }
}
