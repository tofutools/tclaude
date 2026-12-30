// chat-tab-search-row.js -- the row under the top of a channel: the field for words, and beside it
// the button for the menus of the filter (chat-tab-filter.js), which open below. A switch at the
// top shows the row or puts it away, for all channels: the computer and the phone remember that
// each for themselves. Words and filter are one filter for the daemon and in the address.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { FilterButton, filterItem, FilterRow, readFilter, rowStays } from './chat-tab-filter.js';
import { useFoundWords } from './chat-tab-found-words.js';
import { isDirect } from './chat-tab-model.js';
import { matchesShortcut, ariaKeyShortcuts, shortcutParts, withShortcut } from './keybindings.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

const TYPING_MS = 300;
// The fields for posts and answers.
const WRITING = '.chat-composer textarea, .chat-composer .cm-content';
const PANE = '.chat-channel-pane';
const ELSEWHERE = '.overlay-window, .xterm, [role="dialog"], [role="menu"]';
const MODAL = '.modal-overlay.show, .manage-overlay.show, dialog[open]';

const SWITCH = 'tclaude.dash.chat.search';

// useSearchSwitch is { on, set(on) }. At first it is on at the computer and off on the phone.
export function useSearchSwitch(prefs, phone) {
  const key = `${SWITCH}${phone ? '.phone' : ''}`;
  const [on, setOn] = useState(() => (prefs.getItem(key) || (phone ? 'off' : 'on')) === 'on');
  return { on, set: (next) => { if (next === on) return; setOn(next); prefs.setItem(key, next ? 'on' : 'off'); } };
}

// SearchButton is the switch among the buttons at the top.
export function SearchButton({ filter, where = 'channel' }) {
  const name = `Search in this ${where}`;
  const label = filter.searching ? 'Put the search away' : name;
  return html`<${Button} size="sm" icon=${true} class="chat-search-button" pressed=${filter.searching} aria-label=${name} title=${withShortcut(label, 'chat-search')} onClick=${() => filter.onSearch(!filter.searching)}>🔍<//>`;
}

// useSearchKey takes the shortcut (keybindings.js) to the field of the open channel, also while
// something is written, and shows the row for it (show, null where there is none). When the field
// has the focus, or no such channel is in view, the keys are the browser's.
export function useSearchKey(shown, show) {
  const latest = useRef(null);
  latest.current = show;
  useEffect(() => {
    if (!shown) return undefined;
    const { document } = globalThis;
    const onKeyDown = (event) => {
      if (event.defaultPrevented || !matchesShortcut(event, 'chat-search')) return;
      // Keys that are held down don't go on to the browser's search.
      if (event.repeat && document.activeElement?.closest?.('.chat-channel-search')) { event.preventDefault(); return; }
      // In a narrow window an open thread lies over its channel.
      const thread = document.activeElement?.closest?.('.chat-thread-pane');
      const pane = thread || document.querySelector(PANE);
      if (!pane || pane.checkVisibility?.() === false) return;
      if (thread && !thread.querySelector('.chat-search-button')) return;
      const field = pane.querySelector('.chat-channel-search input');
      if ((!thread && !latest.current) || (field && field === document.activeElement) || document.querySelector(MODAL) || event.target?.closest?.(ELSEWHERE)) return;
      event.preventDefault();
      if (field) { field.focus(); field.select(); } else if (thread) thread.querySelector('.chat-search-button')?.click();
      else latest.current();
    };
    document.addEventListener('keydown', onKeyDown, true);
    return () => document.removeEventListener('keydown', onKeyDown, true);
  }, [shown]);
}

// ChannelSearch is the row and the menus. filter is useFilter's, and counts what the daemon says
// of it: { matched, total, hidden_new }.
export function ChannelSearch({ filter, channel, name = channel.name, counts = null, phone = false }) {
  const { item, people, onFilter, onWords } = filter;
  const now = readFilter(item);
  const [words, setWords] = useState(now.q);
  const field = useRef(null);
  const sent = useRef(now.q);
  useFoundWords(field, now.q);
  const typing = useRef(0);
  // Where one was writing before the field, for Escape.
  const before = useRef(null);
  // Other words came from outside: Back, or a link.
  useEffect(() => { if (now.q !== sent.current) { sent.current = now.q; setWords(now.q); } }, [now.q]);
  // Whatever changes the filter takes the words along, so nothing that was typed before comes after it.
  const change = (patch, tell = onFilter) => {
    globalThis.clearTimeout(typing.current);
    const next = { ...now, q: words, ...patch };
    sent.current = next.q.trim();
    if (!next.q) setWords('');
    tell(filterItem(next));
  };
  useEffect(() => {
    if (words.trim() === now.q) return undefined;
    typing.current = globalThis.setTimeout(() => change({}, onWords), TYPING_MS);
    return () => globalThis.clearTimeout(typing.current);
  }, [words]);
  const menus = filter.open || rowStays(item);
  // What was typed goes with the row, also when it was not asked for yet.
  useEffect(() => { if (!filter.searching) { globalThis.clearTimeout(typing.current); sent.current = ''; setWords(''); } }, [filter.searching]);
  // Whoever switched the row on just now goes to the field.
  useEffect(() => { if (filter.asked.current && field.current) { filter.asked.current = false; field.current.focus(); field.current.select(); } });
  const empty = () => { change({ q: '' }, onWords); field.current?.focus(); };
  const leave = () => {
    const back = before.current?.isConnected ? before.current : field.current.closest('.chat-channel-pane')?.querySelector(WRITING);
    if (back) back.focus(); else field.current.blur();
  };
  const onKeyDown = (event) => {
    if (event.isComposing) return;
    if (event.key === 'Enter') change({}, onWords);
    if (event.key !== 'Escape') return;
    event.preventDefault();
    if (words) empty(); else leave();
  };
  const label = `Search in ${isDirect(channel) ? '' : '# '}${name}`;
  return html`${filter.searching && html`<div class="chat-channel-search" role="search" aria-label=${label}>
      <span class="chat-search-field"><span class="chat-search-sign" aria-hidden="true">🔍</span>
        <${Input} size="sm" domRef=${field} type="search" name="chat-filter-words" value=${words} placeholder=${label} aria-label=${`${label}, in posts and answers`} aria-keyshortcuts=${phone ? null : ariaKeyShortcuts('chat-search')} autocomplete="off" enterkeyhint="search"
          onFocus=${(event) => { if (event.relatedTarget?.matches?.(WRITING)) before.current = event.relatedTarget; }} onInput=${(event) => setWords(event.currentTarget.value)} onKeyDown=${onKeyDown} />
        <span class="chat-search-end">
          <span class="chat-search-count" role="status">${now.q && (counts ? html`${counts.matched} of ${counts.total}` : '…')}</span>
          ${words ? html`<${Button} size="sm" variant="ghost" icon=${true} class="chat-search-empty" title="Empty the field" aria-label="Empty the field" onClick=${empty}>✕<//>`
            : !phone && html`<span class="chat-search-keys" aria-hidden="true">${shortcutParts('chat-search').map((key) => html`<kbd key=${key}>${key}</kbd>`)}</span>`}
        </span></span>
      <${FilterButton} ...${filter} hidden=${counts?.hidden_new} open=${menus} />
    </div>`}
    ${menus && html`<${FilterRow} filter=${now} channel=${channel} people=${people} counts=${counts} change=${change} there=${filter.there} />`}`;
}
