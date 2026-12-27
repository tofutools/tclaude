// chat-tab-emoji.js -- the picker for an emoji: those used lately, a search by name, and
// all of them in their groups. The list comes from the daemon when a picker is first
// opened. The arrow keys go through the emojis while the focus is in the search.
// There are some two thousand, and rows in the page only for those near what is in sight.
// These rows stay: as one scrolls, one that is left behind takes the place and the emojis of
// one that comes. An element put into the page makes the browser look at all rules with
// body:has(…) again, and style a good part of the page; so does `hidden`, which some of these
// name, and that is why a cell without an emoji has a style instead. Every row has the same height, so
// the place of each is known, and nothing is measured to go there.

import { h } from 'preact';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { under } from './chat-tab-card.js';
import { canDraw, createPainter } from './chat-tab-emoji-draw.js';
import { placeFor } from './chat-tab-place.js';
import { useDismissablePopover } from './hover-popover.js';
import { requestJSON } from './request-json.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

const COLUMNS = 9;
const PHONE_COLUMNS = 7; // as in phone-chat.css
// The heights of a row and of the line above a group, as in chat-tab.css and phone-chat.css.
const ROW = 34;
const PHONE_ROW = 48;
const TITLE = 28;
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

// layOut says where the groups' names and the rows of emojis stand in the list, y down:
// { titles: [{ group, y }], rows: [{ group, y, first, emojis }], height }, first being the
// number of the row's first emoji.
export function layOut(parts, columns, row) {
  const titles = [];
  const rows = [];
  let y = 0;
  let first = 0;
  for (const { group, emojis } of parts) {
    titles.push({ group, y });
    y += TITLE;
    for (let from = 0; from < emojis.length; from += columns, y += row) rows.push({ group, y, first: first + from, emojis: emojis.slice(from, from + columns) });
    first += emojis.length;
  }
  return { titles, rows, height: y };
}

const idOf = (slot, column) => `chat-emoji-${slot}-${column}`;
// Row is one of the rows that stay: the number slot, which shows `row` now, or nothing. With
// a painter the emojis are pictures in one canvas, and the buttons are over it.
function Row({ slot, row, columns, painter }) {
  const canvas = useRef(null);
  useLayoutEffect(() => (row ? painter?.paint(canvas.current, row.emojis.map(([emoji]) => emoji), row.y) : undefined), [row, painter]);
  return useMemo(() => html`<div class="chat-emoji-row" role="group" aria-label=${row?.group} style=${row ? `top:${row.y}px` : 'display:none'} data-first=${row?.first}>${painter && html`<canvas ref=${canvas} aria-hidden="true"></canvas>`}${Array.from({ length: columns }, (_, n) => {
    const [emoji, names = ''] = row?.emojis[n] || [];
    return html`<button data-ui-exempt type="button" role="option" tabindex="-1" id=${idOf(slot, n)} style=${emoji ? null : 'display:none'} aria-label=${names.split(' ')[0].replaceAll('_', ' ') || emoji}>${painter ? null : emoji}</button>`;
  })}</div>`, [row, painter]);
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
  const columns = phone ? PHONE_COLUMNS : COLUMNS;
  const row = phone ? PHONE_ROW : ROW;
  // half is which half of a page the grid begins in: the rows to two halves above and below
  // what is in sight are there, so that they change only now and then as one scrolls.
  const page = useRef(268);
  const [half, setHalf] = useState(0);
  const show = () => {
    const top = grid.current.scrollTop || 0;
    page.current = grid.current.clientHeight || page.current;
    painter?.at(top);
    setHalf(Math.floor(top / (page.current / 2)));
  };
  const look = () => {
    frame.current = 0;
    if (!grid.current) return;
    show();
    if (clicked.current) return;
    const top = (grid.current.scrollTop || 0) + 12;
    const at = titles.filter((one) => SIGNS[one.group] && one.y <= top).at(-1);
    setGroup(at?.group || Object.keys(SIGNS)[0]);
  };
  const looks = useRef(null);
  looks.current = look;
  const later = () => { frame.current ||= globalThis.requestAnimationFrame(() => looks.current()); };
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
  const { titles, rows, height } = useMemo(() => layOut(parts, columns, row), [parts]);
  const [painter, setPainter] = useState(null);
  useLayoutEffect(() => {
    if (phone || !canDraw()) return undefined;
    const one = createPainter({ grid: grid.current, row, columns });
    setPainter(one);
    return one.stop;
  }, []);
  // First what a click on a sign shows, then the rest.
  useEffect(() => {
    if (!painter || !groups) return;
    const screen = columns * Math.ceil(page.current / row);
    const some = (from, to) => groups.flatMap(({ emojis }) => emojis.slice(from, to).map(([emoji]) => emoji));
    painter.ahead([...some(0, screen), ...some(screen)]);
  }, [painter, groups]);
  // The row number n is in the slot n % slots, as long as it is among those that are there.
  const slots = Math.ceil(3.5 * page.current / row) + 1;
  const begin = Math.max(0, rows.findIndex((one) => one.y + row > (half - 2) * page.current / 2));
  const cellOf = (index) => {
    const n = rows.findLastIndex((one) => one.first <= index);
    return n >= begin && n < begin + slots ? idOf(n % slots, index - rows[n].first) : null;
  };
  // There are many: only the one that is chosen, and the one before, are touched.
  useLayoutEffect(() => {
    const now = cellOf(at) && grid.current.querySelector(`#${cellOf(at)}`);
    now?.setAttribute('aria-selected', 'true');
    return () => now?.removeAttribute('aria-selected');
  }, [at, parts, half, painter]);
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
    const { y } = rows.findLast((one) => one.first <= next) || { y: 0 };
    // With the first row of a group its name.
    const from = titles.some((one) => one.y + TITLE === y) ? y - TITLE : y;
    if (from < grid.current.scrollTop) grid.current.scrollTop = from;
    else if (y + row > grid.current.scrollTop + page.current) grid.current.scrollTop = y + row - page.current;
    show();
  };
  const indexOf = ({ target }) => {
    const option = target.closest?.('[role="option"]');
    return option ? Number(option.parentNode.dataset.first) + Number(option.id.split('-').at(-1)) : undefined;
  };
  // Only a mouse that moves chooses: the grid also scrolls under one that rests.
  const mouse = useRef('');
  const onPointerMove = (event) => {
    const now = `${event.clientX} ${event.clientY}`;
    const index = indexOf(event);
    if (!phone && mouse.current && mouse.current !== now && index !== undefined) setAt(index);
    mouse.current = now;
  };
  const goTo = (group) => {
    const title = titles.find((one) => one.group === group);
    if (!title) return;
    grid.current.scrollTop = title.y;
    show();
  };
  const list = useMemo(() => html`<div class="chat-emoji-list" role="presentation" style=${`height:${height}px`}>
    ${titles.map(({ group, y }) => html`<h3 key=${group} class="ui-eyebrow" style=${`top:${y}px`}>${group}</h3>`)}
    ${Array.from({ length: slots }, (_, slot) => {
      const n = begin + ((slot - begin) % slots + slots) % slots;
      return html`<${Row} key=${slot} slot=${slot} row=${rows[n]} columns=${columns} painter=${painter} />`;
    })}</div>`, [rows, begin, slots, painter]);
  const [emoji, names = ''] = all[at] || [];
  return html`<div class="chat-emoji">
    <${Input} domRef=${search} type="search" name="chat-emoji-search" placeholder="Search an emoji" aria-label="Search an emoji" role="combobox" aria-expanded="true" aria-controls="chat-emoji-grid" aria-activedescendant=${all.length ? cellOf(at) : null}
      autocomplete="off" autocapitalize="off" spellcheck="false" value=${text} onKeyDown=${onKeyDown} onInput=${(event) => { inside.current = false; setText(event.currentTarget.value); setAt(0); grid.current.scrollTop = 0; show(); }} />
    <div class="chat-emoji-groups" style=${text.trim() ? 'visibility: hidden' : null}>${Object.keys(SIGNS).map((one) => html`<button data-ui-exempt key=${one} type="button" title=${one} aria-label=${one} aria-current=${group === one && !text.trim() ? 'true' : null}
      onClick=${() => { if (!groups) return; clicked.current = true; setGroup(one); goTo(one); }}>${SIGNS[one]}</button>`)}</div>
    <div ref=${grid} id="chat-emoji-grid" class="chat-emoji-grid" role="listbox" aria-label="Emojis" onClick=${(event) => { const index = indexOf(event); if (index !== undefined) pick(index); }}
      onPointerMove=${onPointerMove} onScroll=${later} onWheel=${byHand} onTouchMove=${byHand} onPointerDown=${byHand}>${list}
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
