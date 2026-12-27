// last-group.js — remembers the group the operator most recently
// interacted with, so the command palette's plain "Spawn agent…" can
// default into it (the per-group "Spawn agent in <group>…" variants pin a
// specific one explicitly).
//
// "Interacted with" is recorded from the genuine, user-driven group
// touches: folding / unfolding a group on the Groups tab (the
// "opened/closed" the operator asked for), running a palette group op
// (collapse/expand/focus/hide a group, or spawn-in-group), opening a channel
// of the group in the chat, and any path
// that spawns into / creates a group (spawn modal, template instantiate,
// group import, group create). It is deliberately NOT recorded from the
// spurious `toggle` events the 2s re-render fires for already-open
// <details> — those carry no intent and would otherwise stamp whatever
// group happened to be open last.
//
// Persisted through dashPrefs (server-side SQLite) like the other
// tclaude.dash.* prefs, so the default survives a daemon restart and the
// dashboard's random per-start port.

import { dashPrefs } from './prefs.js';

const KEY = 'tclaude.dash.spawn.lastGroup';
const CHAT_KEY = 'tclaude.dash.chat.lastGroup';

// recordGroupInteraction stamps `name` as the most-recently-touched group.
// A blank name is ignored so an unscoped op (e.g. "expand all groups")
// never clears the memory.
export function recordGroupInteraction(name) {
  if (!name) return;
  try { dashPrefs.setItem(KEY, name); } catch (_) { /* best-effort */ }
}

// lastInteractedGroup returns the remembered group name, or '' when none
// has been recorded yet. Callers verify it still exists in the live
// snapshot before using it — a remembered group may since have been
// deleted or renamed.
export function lastInteractedGroup() {
  try { return dashPrefs.getItem(KEY) || ''; } catch (_) { return ''; }
}

// recordChatGroup notes the group whose channel is open in the chat, whoever opened it.
export function recordChatGroup(name) {
  if (!name) return;
  try { if (dashPrefs.getItem(CHAT_KEY) !== name) dashPrefs.setItem(CHAT_KEY, name); } catch (_) { /* best-effort */ }
}

// spawnDefaultGroup is the group that a spawn starts with: { name, fromChat }. In the Chat tab
// that is the chat's own, whatever was touched in another tab since. A group that is not there
// any more is passed over; name is '' when none is left.
export function spawnDefaultGroup(groups, { inChat = false } = {}) {
  const live = (name) => (groups.some((group) => group.name === name) ? name : '');
  let chat = '';
  try { chat = inChat ? live(dashPrefs.getItem(CHAT_KEY)) : ''; } catch (_) { /* best-effort */ }
  return { name: chat || live(lastInteractedGroup()), fromChat: !!chat };
}
