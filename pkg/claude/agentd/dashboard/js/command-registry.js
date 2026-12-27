// command-registry.js -- extension seam for the dashboard command palette.
//
// Feature islands register command builders, while palette.js remains the one
// global shortcut/search surface. Builders run only when the palette opens (or
// is rebuilt for a theme change), so contextual commands can inspect live
// feature state without coupling the shell island to that state.

import { matchesShortcut } from './keybindings.js';

export const COMMAND_PALETTE_OPEN_EVENT = 'tclaude:command-palette-open';
// A builder has more to offer than when the palette opened.
export const COMMANDS_CHANGED_EVENT = 'tclaude:commands-changed';

const providers = new Map();

export function registerCommandProvider(key, builder) {
  if (!key) throw new TypeError('command provider needs a key');
  if (typeof builder !== 'function') throw new TypeError('command provider needs a builder');
  providers.set(key, builder);
  return () => {
    if (providers.get(key) === builder) providers.delete(key);
  };
}

export function buildRegisteredCommands(context = {}) {
  const commands = [];
  for (const builder of providers.values()) {
    const built = builder(context);
    if (Array.isArray(built)) commands.push(...built);
  }
  return commands;
}

// The chord is the registry's 'palette' entry, matched by key position
// (event.code) so it sits on the same key on every layout.
export function isCommandPaletteShortcut(event) {
  if (!event || event.type !== 'keydown' || event.repeat) return false;
  return matchesShortcut(event, 'palette');
}

export function requestCommandPalette(documentRef = document, detail = {}) {
  const event = new CustomEvent(COMMAND_PALETTE_OPEN_EVENT, { cancelable: true, detail });
  documentRef.dispatchEvent(event);
  return event.defaultPrevented;
}
