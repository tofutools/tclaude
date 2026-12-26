import { dashPrefs } from './prefs.js';

const GROUP_ORDER_KEY = 'tclaude.dash.groupOrder';
const LAST_GROUP_KEY = 'tclaude.dash.spawn.lastGroup';
// What the chat's list has folded by itself (chat-tab-tree.js): { group: open }.
const CHAT_FOLDS_KEY = 'tclaude.dash.chat.folds';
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

  const rawOrder = prefs.getItem(GROUP_ORDER_KEY);
  if (rawOrder) {
    try {
      const order = JSON.parse(rawOrder);
      if (Array.isArray(order) && (order.includes(oldName) || order.includes(newName))) {
        const renamed = [];
        for (const name of order) {
          if (name === newName) continue;
          renamed.push(name === oldName ? newName : name);
        }
        prefs.setItem(GROUP_ORDER_KEY, JSON.stringify(renamed));
      }
    } catch (_) { /* leave malformed preferences for their owning reader */ }
  }

  try {
    const { [oldName]: open, [newName]: stale, ...folds } = JSON.parse(prefs.getItem(CHAT_FOLDS_KEY) || '{}');
    if (open !== undefined || stale !== undefined) prefs.setItem(CHAT_FOLDS_KEY, JSON.stringify({ ...folds, ...(open === undefined ? {} : { [newName]: open }) }));
  } catch (_) { /* leave malformed preferences for their owning reader */ }

  const lastGroup = prefs.getItem(LAST_GROUP_KEY);
  if (lastGroup === oldName) prefs.setItem(LAST_GROUP_KEY, newName);
  else if (lastGroup === newName) prefs.removeItem(LAST_GROUP_KEY);
  const mailbox = prefs.getItem(MAILBOX_KEY);
  if (mailbox === `group:${oldName}`) prefs.setItem(MAILBOX_KEY, `group:${newName}`);
  else if (mailbox === `group:${newName}`) prefs.removeItem(MAILBOX_KEY);
}
