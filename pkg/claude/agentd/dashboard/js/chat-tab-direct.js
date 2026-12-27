// chat-tab-direct.js -- the direct messages in the chat's list, on the computer and the phone:
// a shortcut to the most recent ones. One can be closed there, which changes nothing in it,
// and is back when it is opened or something new comes. The daemon keeps which are closed.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { directChannels, directWith, isDirect } from './chat-tab-model.js';
import { MoreButton } from './chat-tab-more.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// So many are in the list when the snapshot does not say (Config, chat.direct_shown).
const SHOWN = 10;

// directRows are those in the list by name (all), and of them the ones that show before
// "more" is unfolded: the limit most recent ones (0 is all), and always the open one
// (current) and what is new or waits for the operator.
export function directRows(channels, { limit = SHOWN, current = '' } = {}) {
  const all = directChannels(channels).filter((channel) => !channel.closed || channel.id === current);
  const at = (channel) => Date.parse(channel.recent_at || '') || 0;
  const recent = new Set(limit > 0 ? all.filter(({ closed }) => !closed).sort((a, b) => at(b) - at(a) || (a.id < b.id ? -1 : 1)).slice(0, limit) : all);
  const shown = all.filter((channel) => recent.has(channel) || channel.id === current || channel.waits || channel.unread?.posts > 0 || channel.unread?.named > 0);
  return { all, shown };
}

// DirectRows draws them, each with row(channel).
// There are total of them, of which onMore gets more.
export function DirectRows({ channels, snapshot, current, row, total = 0, onMore = null }) {
  const [open, setOpen] = useState(false);
  const { all, shown } = directRows(channels, { limit: snapshot?.chat?.direct_shown, current });
  const left = onMore ? total - all.length : 0;
  const more = all.length + Math.max(0, left) - shown.length;
  return html`${(open ? all : shown).map(row)}
    ${open && html`<${MoreButton} left=${left} onMore=${onMore} />`}
    ${more > 0 && html`<${Button} size="sm" class="chat-along-all chat-direct-more" aria-expanded=${open} onClick=${() => setOpen(!open)}>${open ? 'Show fewer' : `${more} more`}<//>`}`;
}

// closeItems is the entry of the menus. One without a post is in no list.
export function closeItems({ channel, actions, what = '' }) {
  if (!actions.closeDirect || !isDirect(channel) || !directWith(channel.address) || channel.along || !channel.version || channel.closed) return [];
  return [{ key: 'close', label: `Close${what && ` ${what}`}`, run: () => actions.closeDirect(channel) }];
}

// Closable is a row with the ✕ at its end. By keyboard the focus goes to the row beside it.
export function Closable({ channel, onClose, children }) {
  const close = (event) => {
    const { parentElement: own } = event.currentTarget;
    if (event.detail === 0) (own.nextElementSibling || own.previousElementSibling)?.querySelector?.('.chat-channel')?.focus();
    onClose(channel);
  };
  return html`<div class="chat-direct-row">${children}
    <button data-ui-exempt type="button" class="chat-direct-close" aria-label=${`Close ${channel.name}`} title="Close: only here in the list. It comes back with the next message, or when you open it." onClick=${close}>✕</button></div>`;
}
