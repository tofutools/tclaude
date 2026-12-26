// chat-tab-emoji.js -- the picker for an emoji: those used lately, a search by name, and
// all of them in their groups. The list comes from the daemon when a picker is first
// opened. The arrow keys go through the emojis while the focus is in the search.

import { h } from 'preact';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { under } from './chat-tab-card.js';
import { placeFor } from './chat-tab-place.js';
import { useDismissablePopover } from './hover-popover.js';
import { requestJSON } from './request-json.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

const COLUMNS = 9;
const PHONE_COLUMNS = 7; // as in phone-chat.css
const FOUND_MAX = 12 * COLUMNS;
// The daemon's groups, and what stands for each in the row that leads to it.
const SIGNS = { Smileys: '😀', People: '👋', 'Animals & Nature': '🐻', 'Food & Drink': '🍎', Activities: '⚽', 'Travel & Places': '✈️', Objects: '💡', Symbols: '🔣', Flags: '🏁' };

let list = null;
// loadEmojis answers [{ group, emojis: [[emoji, names, words]] }]. One that failed is
// tried again with the next picker.
export function loadEmojis(fetchImpl) {
  list ||= requestJSON('/v1/chat/emojis', { fetchImpl }).catch((error) => { list = null; throw error; });
  return list;
}

// findEmojis are those that every word of the text begins a name or a word of, a name
// before a word. The text can be :a_name: or the emoji too.
export function findEmojis(groups, text) {
  const asked = text.trim().toLowerCase().replace(/^:|:$/g, '');
  const words = asked.split(/[\s_]+/).filter(Boolean);
  if (!words.length) return [];
  const found = [];
  for (const { emojis } of groups) {
    for (const one of emojis) {
      const [emoji, names, more] = one;
      const all = names.split(' ');
      const parts = names.split(/[ _-]+/);
      const rank = emoji === text.trim() || all.includes(asked) ? 0
        : all.some((name) => name.startsWith(asked)) ? 1
          : words.every((word) => parts.some((part) => part.startsWith(word))) ? 2
            : words.every((word) => [...parts, ...more.split(' ')].some((part) => part.startsWith(word))) ? 3 : -1;
      if (rank >= 0) found.push([rank, one]);
    }
  }
  return found.sort((a, b) => a[0] - b[0]).slice(0, FOUND_MAX).map(([, one]) => one);
}

// step is where an arrow key goes from the emoji number `at`. sizes are how many each
// group has: every group begins a new row.
export function step(sizes, at, key, columns = COLUMNS) {
  const rows = [];
  let first = 0;
  for (const size of sizes) {
    for (let from = 0; from < size; from += columns) rows.push([first + from, Math.min(columns, size - from)]);
    first += size;
  }
  if (!first) return 0;
  if (key === 'ArrowRight') return Math.min(first - 1, at + 1);
  if (key === 'ArrowLeft') return Math.max(0, at - 1);
  const row = rows.findIndex(([from, length]) => at < from + length);
  const next = rows[row + (key === 'ArrowDown' ? 1 : -1)];
  return next ? next[0] + Math.min(at - rows[row][0], next[1] - 1) : at;
}

// EmojiPicker calls onPick(emoji). lately are emojis. On the phone nothing takes the
// focus: the keyboard would cover them.
export function EmojiPicker({ lately, onPick, phone = false, load = loadEmojis }) {
  const [groups, setGroups] = useState(null);
  const [error, setError] = useState('');
  const [text, setText] = useState('');
  const [at, setAt] = useState(0);
  // Left and right are the text's until the arrows have gone to the emojis.
  const inside = useRef(false);
  const grid = useRef(null);
  const search = useRef(null);
  // group is the one marked in the line: that at the top of the grid, or the one that was
  // clicked until one scrolls oneself, as a short last one never gets to the top. Those used
  // lately have no sign, and stand with the first.
  const [group, setGroup] = useState(Object.keys(SIGNS)[0]);
  const clicked = useRef(false);
  const frame = useRef(0);
  const look = () => {
    frame.current = 0;
    if (!grid.current || clicked.current) return;
    const top = grid.current.getBoundingClientRect().top + 12;
    const at = [...grid.current.children].filter((one) => SIGNS[one.dataset.group] && one.getBoundingClientRect().top <= top).at(-1);
    setGroup(at?.dataset.group || Object.keys(SIGNS)[0]);
  };
  const later = () => { frame.current ||= globalThis.requestAnimationFrame(look); };
  const byHand = () => { clicked.current = false; };
  useEffect(() => () => globalThis.cancelAnimationFrame?.(frame.current), []);
  // The list is another one after a search, and stands at its top.
  useLayoutEffect(() => { if (!text.trim()) { byHand(); later(); } }, [!text.trim()]);
  const get = () => { setError(''); load().then(setGroups, (cause) => setError(cause.message)); };
  useEffect(() => { get(); if (!phone) search.current.focus({ preventScroll: true }); }, []);
  const parts = useMemo(() => {
    if (text.trim()) return [{ group: 'Found', emojis: findEmojis(groups || [], text) }];
    const known = new Map((groups || []).flatMap(({ emojis }) => emojis.map((one) => [one[0], one])));
    return [{ group: 'Used lately', emojis: lately.map((emoji) => known.get(emoji) || [emoji, '', '']) }, ...(groups || [])];
  }, [groups, text]);
  const all = useMemo(() => parts.flatMap(({ emojis }) => emojis), [parts]);
  const cell = (index) => grid.current?.querySelector(`[data-at="${index}"]`);
  // There are many: only the one that is chosen, and the one before, are touched.
  useLayoutEffect(() => {
    const now = cell(at);
    now?.setAttribute('aria-selected', 'true');
    return () => now?.removeAttribute('aria-selected');
  }, [at, parts]);
  const pick = (index) => { if (all[index]) onPick(all[index][0]); };
  const onKeyDown = (event) => {
    if (event.isComposing) return;
    if (event.key === 'Enter') { event.preventDefault(); pick(at); return; }
    const across = event.key === 'ArrowLeft' || event.key === 'ArrowRight';
    if (!(across ? inside.current || !text : event.key === 'ArrowUp' || event.key === 'ArrowDown')) return;
    event.preventDefault();
    inside.current = true;
    byHand();
    const next = step(parts.map(({ emojis }) => emojis.length), at, event.key);
    setAt(next);
    cell(next)?.scrollIntoView?.({ block: 'nearest' });
  };
  const indexOf = (event) => event.target.closest?.('[data-at]')?.dataset.at;
  // Only a mouse that moves chooses: the grid also scrolls under one that rests.
  const mouse = useRef('');
  const onPointerMove = (event) => {
    const now = `${event.clientX} ${event.clientY}`;
    const index = indexOf(event);
    if (!phone && mouse.current && mouse.current !== now && index !== undefined) setAt(Number(index));
    mouse.current = now;
  };
  // Groups out of sight have only about their height until they are drawn, so it is looked at once more then.
  const goTo = (group, again = true) => {
    const box = grid.current;
    const part = [...(box?.children || [])].find((one) => one.dataset.group === group);
    if (!part) return;
    box.scrollTop += part.getBoundingClientRect().top - box.getBoundingClientRect().top;
    if (again) globalThis.requestAnimationFrame(() => globalThis.requestAnimationFrame(() => goTo(group, false)));
  };
  const cells = useMemo(() => {
    let index = 0;
    return parts.map(({ group, emojis }) => html`<div class="chat-emoji-group" style=${`--rows: ${Math.ceil(emojis.length / (phone ? PHONE_COLUMNS : COLUMNS))}`} key=${group} data-group=${group} role="group" aria-label=${group}>
      <h3 class="ui-eyebrow">${group}</h3>
      <div class="chat-emoji-cells">${emojis.map(([emoji, names]) => {
        const name = names.split(' ')[0];
        return html`<button data-ui-exempt type="button" role="option" tabindex="-1" id=${`chat-emoji-${index}`} data-at=${index++} aria-label=${name.replaceAll('_', ' ') || emoji}>${emoji}</button>`;
      })}</div></div>`);
  }, [parts]);
  const [emoji, names = ''] = all[at] || [];
  return html`<div class="chat-emoji">
    <${Input} domRef=${search} type="search" name="chat-emoji-search" placeholder="Search an emoji" aria-label="Search an emoji" role="combobox" aria-expanded="true" aria-controls="chat-emoji-grid" aria-activedescendant=${all.length ? `chat-emoji-${at}` : null}
      autocomplete="off" autocapitalize="off" spellcheck="false" value=${text} onKeyDown=${onKeyDown} onInput=${(event) => { inside.current = false; setText(event.currentTarget.value); setAt(0); grid.current.scrollTop = 0; }} />
    <div class="chat-emoji-groups" style=${text.trim() ? 'visibility: hidden' : null}>${Object.keys(SIGNS).map((one) => html`<button data-ui-exempt key=${one} type="button" title=${one} aria-label=${one} aria-current=${group === one && !text.trim() ? 'true' : null}
      onClick=${() => { if (!groups) return; clicked.current = true; setGroup(one); goTo(one); }}>${SIGNS[one]}</button>`)}</div>
    <div ref=${grid} id="chat-emoji-grid" class="chat-emoji-grid" role="listbox" aria-label="Emojis" onClick=${(event) => { const index = indexOf(event); if (index !== undefined) pick(Number(index)); }}
      onPointerMove=${onPointerMove} onScroll=${later} onWheel=${byHand} onTouchMove=${byHand} onPointerDown=${byHand}>${cells}
      ${error ? html`<p class="ui-error" role="alert">${error} <${Button} size="sm" onClick=${get}>Try again<//></p>` : !groups ? html`<p class="ui-empty">Loading…</p>` : !all.length && html`<p class="ui-empty">No emoji is called that.</p>`}</div>
    ${!phone && html`<p class="chat-emoji-name">${emoji && html`<span>${emoji}</span> ${names && `:${names.split(' ')[0]}:`}`}</p>`}
  </div>`;
}

// EmojiPopover is the picker on the desktop, beside the button that opened it (from).
export function EmojiPopover({ from, lately, onPick, onClose }) {
  const root = useRef(null);
  const [place, setPlace] = useState(null);
  useLayoutEffect(() => { setPlace(placeFor(root.current, under(from))); }, []);
  const close = (why) => {
    if (why === 'away') return;
    if (why !== 'outside') (from.isConnected ? from : globalThis.document.querySelector('.chat-scroll'))?.focus({ preventScroll: true });
    onClose();
  };
  useDismissablePopover(root, true, close);
  return html`<div ref=${root} class="chat-emoji-popover ui-popover" role="dialog" aria-label="Add a reaction" style=${place ? `left:${place.left}px;top:${place.top}px` : 'left:0;top:0;opacity:0'}>
    <${EmojiPicker} lately=${lately} onPick=${(emoji) => { close(); onPick(emoji); }} />
  </div>`;
}
