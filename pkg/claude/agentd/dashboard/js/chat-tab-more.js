// chat-tab-more.js -- the buttons that show more of a long list (chat-tab-pages.js).

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { MORE } from './chat-tab-pages.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const ROWS_FIRST = 10;

// MoreButton shows the next rows. left is how many there are.
export const MoreButton = ({ left, onMore, busy = false }) => left > 0 && html`<${Button} size="sm" class="chat-along-all" disabled=${busy} busy=${busy} onClick=${onMore}>Show ${left > MORE ? `${MORE} more of ${left.toLocaleString()}` : `${left} more`}<//>`;

// SomeRows draws the first rows, and more with each click.
export function SomeRows({ rows, draw }) {
  const [shown, setShown] = useState(ROWS_FIRST);
  return html`${rows.slice(0, shown).map(draw)}<${MoreButton} left=${rows.length - shown} onMore=${() => setShown(shown + MORE)} />`;
}
