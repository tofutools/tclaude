import { dashPrefs } from './prefs.js';

const GROUP_ORDER_KEY = 'tclaude.dash.groupOrder';
// The group touched last, and the one whose channel was open last (last-group.js).
const LAST_GROUP_KEYS = ['tclaude.dash.spawn.lastGroup', 'tclaude.dash.chat.lastGroup'];
// What the chat's list has folded by itself (chat-tab-tree.js): { group: open }.
const CHAT_FOLDS_KEY = 'tclaude.dash.chat.folds';
// And its order (chat-tab-order.js): its own of the groups, and { group: channels }.
const CHAT_ORDER_KEY = 'tclaude.dash.chat.groupOrder';
const CHAT_CHANNELS_KEY = 'tclaude.dash.chat.channelOrder';
const MAILBOX_KEY = 'tclaude.dash.mail.mailbox';

const GROUP_KEY_PREFIXES = Object.freeze([
  'tclaude.dash.group.',
  'tclaude.dash.group.offline.',
  'tclaude.dash.quickpin.',
  'tclaude.dash.forcefold.',
  'tclaude.dash.mail.groupexp.',
  'tclaude.dash.groups.fused.agents.',
  'tclaude.dash.groups.fused.processes.',
  'tclaude.dash.groups.fused.subgroups.',
  'tclaude.dash.groups.fused.automations.',
  'tclaude.dash.phone.tree.fold.',
]);

function movePref(prefs, oldKey, newKey) {
  const value = prefs.getItem(oldKey);
  if (value === null) prefs.removeItem(newKey);
  else {
    prefs.removeItem(oldKey);
    prefs.setItem(newKey, value);
  }
}

// Group names are embedded in several durable dashboard preferences. Keep all
// of them attached to the same logical group whichever rename surface was
// used, and remove the old keys so a later group cannot inherit stale state.
export function migrateGroupRenamePrefs(oldName, newName, prefs = dashPrefs) {
  if (!oldName || !newName || oldName === newName) return;
  for (const prefix of GROUP_KEY_PREFIXES) {
    movePref(prefs, prefix + oldName, prefix + newName);
  }

  for (const key of [GROUP_ORDER_KEY, CHAT_ORDER_KEY]) {
    const rawOrder = prefs.getItem(key);
    if (!rawOrder) continue;
    try {
      const order = JSON.parse(rawOrder);
      if (Array.isArray(order) && (order.includes(oldName) || order.includes(newName))) {
        const renamed = [];
        for (const name of order) {
          if (name === newName) continue;
          renamed.push(name === oldName ? newName : name);
        }
        prefs.setItem(key, JSON.stringify(renamed));
      }
    } catch (_) { /* leave malformed preferences for their owning reader */ }
  }

  for (const key of [CHAT_FOLDS_KEY, CHAT_CHANNELS_KEY]) {
    try {
      const { [oldName]: kept, [newName]: stale, ...others } = JSON.parse(prefs.getItem(key) || '{}');
      if (kept !== undefined || stale !== undefined) prefs.setItem(key, JSON.stringify({ ...others, ...(kept === undefined ? {} : { [newName]: kept }) }));
    } catch (_) { /* leave malformed preferences for their owning reader */ }
  }

  for (const key of LAST_GROUP_KEYS) {
    const lastGroup = prefs.getItem(key);
    if (lastGroup === oldName) prefs.setItem(key, newName);
    else if (lastGroup === newName) prefs.removeItem(key);
  }
  const mailbox = prefs.getItem(MAILBOX_KEY);
  if (mailbox === `group:${oldName}`) prefs.setItem(MAILBOX_KEY, `group:${newName}`);
  else if (mailbox === `group:${newName}`) prefs.removeItem(MAILBOX_KEY);
}
