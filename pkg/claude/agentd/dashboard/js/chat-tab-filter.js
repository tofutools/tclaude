// chat-tab-filter.js -- the filter at the top of a channel: words, done threads, by whom,
// days, what is for the operator or new, and files. The daemon applies it to the whole
// channel, page by page (docs/chat.md). It stands in the address. To hide done threads
// is remembered for each channel; the rest ends when the channel is left.

import { createContext, h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { clockTime, dayLabel, isDirect, OPERATOR, calledHere } from './chat-tab-model.js';
import { Button, Input, Select } from './ui-components.js';

const html = htm.bind(h);

const WORDS = ['q', 'by', 'from', 'to'];
const SWITCHES = ['open', 'mine', 'files'];

// readFilter reads a filter from the address, and filterItem writes it: "" is none.
export function readFilter(item = '') {
  const params = new URLSearchParams(item);
  return { ...Object.fromEntries(WORDS.map((name) => [name, params.get(name) || ''])), ...Object.fromEntries(SWITCHES.map((name) => [name, params.get(name) === '1'])) };
}
export function filterItem(filter) {
  const params = new URLSearchParams();
  for (const name of WORDS) if (filter[name]?.trim()) params.set(name, filter[name].trim());
  for (const name of SWITCHES) if (filter[name]) params.set(name, '1');
  return params.toString();
}

export const ONLY_OPEN = filterItem({ open: true });

const startOf = (day, plus = 0) => {
  const [year, month, date] = day.split('-').map(Number);
  return new Date(year, month - 1, date + plus).toISOString();
};

// filterParams is what the daemon is asked with. newAfter is up to where the operator had
// read when the channel was opened, so that what is new does not go as it is read; null:
// not known.
export function filterParams(item, newAfter = null) {
  if (!item) return {};
  const filter = readFilter(item);
  return {
    ...(filter.q ? { q: filter.q } : {}), ...(filter.by ? { by: filter.by } : {}),
    ...(filter.from ? { from_time: startOf(filter.from) } : {}), ...(filter.to ? { to_time: startOf(filter.to, 1) } : {}),
    ...(filter.open ? { open: 1 } : {}), ...(filter.files ? { files: 1 } : {}),
    ...(filter.mine ? { for_me: 1, ...(newAfter === null ? {} : { new_after: newAfter }) } : {}),
  };
}

const shortDay = (day) => new Date(`${day}T12:00`).toLocaleDateString(undefined, { day: 'numeric', month: 'short' });

// filterParts says in words what is on.
export function filterParts(item, nameOf = (id) => id) {
  const filter = readFilter(item);
  return [
    filter.q && `“${filter.q}”`, filter.open && 'no done threads', filter.by && `by ${filter.by === OPERATOR ? 'you' : nameOf(filter.by)}`,
    filter.from && `from ${shortDay(filter.from)}`, filter.to && `to ${shortDay(filter.to)}`, filter.mine && 'for you or new', filter.files && 'with files',
  ].filter(Boolean);
}

export const newText = (count) => `${count} new ${count === 1 ? 'is' : 'are'} hidden`;

// createClosed remembers for which channels done threads are hidden, on every device.
const CLOSED = 'tclaude.dash.chat.noclosed';
export function createClosed(prefs) {
  const all = () => { try { return JSON.parse(prefs.getItem(CLOSED) || '{}') || {}; } catch { return {}; } };
  return {
    has: (channel) => !!all()[channel],
    set(channel, on) { if (channel && on !== !!all()[channel]) prefs.mergeItem(CLOSED, { [channel]: on ? 1 : null }); },
  };
}

// FilterContext: onFound({ thread, post, seq }) opens a thread at an answer that was found.
export const FilterContext = createContext(null);

// FoundAnswer says under a post that it is there because of an answer to it.
export function FoundAnswer({ post }) {
  const context = useContext(FilterContext);
  const { found } = post;
  if (!found) return null;
  return html`<button data-ui-exempt type="button" class="chat-found-answer" title="Open the thread at this answer" onClick=${(event) => { event.stopPropagation(); context?.onFound({ thread: post.id, post: found.post, seq: found.seq }); }}>
    <span>↳ ${found.author === OPERATOR ? 'You' : calledHere(found.author, found.author_name) || found.author}, ${dayLabel(found.created_at) === 'Today' ? '' : `${dayLabel(found.created_at)} `}${clockTime(found.created_at)}: </span>${(found.piece || []).map(({ text, match }, index) => (match ? html`<mark key=${index}>${text}</mark>` : text))}</button>`;
}

// FilterButton opens the row. With the row closed it says what is on, and what is new
// and hidden.
export function FilterButton({ item, open, hidden = 0, nameOf, onToggle }) {
  const parts = filterParts(item, nameOf);
  const title = [parts.length ? `Filter: ${parts.join(', ')}` : 'Filter the posts', hidden > 0 && newText(hidden)].filter(Boolean).join('. ');
  return html`<${Button} size="sm" class=${`chat-filter-button${parts.length ? ' active' : ''}`} aria-expanded=${open} title=${title} aria-label=${title} onClick=${onToggle}>▽<span class="chat-filter-word"> Filter</span>${parts.length ? ` · ${parts.length}` : ''}${hidden > 0 && !open ? html` <span class="chat-filter-new">${hidden} new</span>` : ''}<//>`;
}

// rowStays: with something on that is not remembered the row cannot be closed.
export const rowStays = (item) => !!item && item !== ONLY_OPEN;

const TYPING_MS = 300;
// A year that is being typed is not a date yet.
const FIRST_DAY = '2000-01-01';

// FilterRow is the filter. onFilter(item) sets it. counts is what the daemon says of it:
// { matched, total, hidden_new }.
export function FilterRow({ item, channel, people = [], counts = null, focusNow = false, onFilter }) {
  const filter = readFilter(item);
  const [words, setWords] = useState(filter.q);
  const [days, setDays] = useState(false);
  const field = useRef(null);
  const sent = useRef(filter.q);
  // Another filter came from outside: Clear, or Back.
  useEffect(() => { if (filter.q !== sent.current) { sent.current = filter.q; setWords(filter.q); } }, [filter.q]);
  useEffect(() => { if (focusNow) field.current?.focus(); }, []);
  const typing = useRef(0);
  // Whatever changes it takes the words along, so nothing that was typed before comes after it.
  const change = (patch) => { globalThis.clearTimeout(typing.current); const next = { ...filter, q: words, ...patch }; sent.current = next.q.trim(); onFilter(filterItem(next)); };
  useEffect(() => {
    if (words.trim() === filter.q) return undefined;
    typing.current = globalThis.setTimeout(() => change({}), TYPING_MS);
    return () => globalThis.clearTimeout(typing.current);
  }, [words]);
  const toggle = (name, label) => html`<${Button} size="sm" class=${filter[name] ? 'active' : ''} pressed=${filter[name]} onClick=${() => change({ [name]: !filter[name] })}>${label}<//>`;
  const dated = days || filter.from || filter.to;
  const onDay = (name) => (event) => { const day = event.currentTarget.value; if (!day || day >= FIRST_DAY) change({ [name]: day }); };
  const clear = () => { globalThis.clearTimeout(typing.current); setWords(''); setDays(false); sent.current = ''; onFilter(''); };
  return html`<div class="chat-filter" role="search" aria-label="Filter the posts" onKeyDown=${(event) => { if (event.key === 'Enter' && event.target === field.current && !event.isComposing) change({}); }}>
    <${Input} size="sm" domRef=${field} type="search" name="chat-filter-words" value=${words} placeholder="Words, in posts and answers" aria-label="Words, in posts and answers" autocomplete="off" onInput=${(event) => setWords(event.currentTarget.value)} />
    <div class="chat-filter-chips">
      ${toggle('open', 'Hide done')}
      ${!isDirect(channel) && html`<${Select} size="sm" class=${filter.by ? 'active' : ''} name="chat-filter-by" aria-label="By whom" value=${filter.by} onChange=${(event) => change({ by: event.currentTarget.value })}>
        <option value="">By anyone</option><option value=${OPERATOR}>By you</option>${people.map(({ id, name }) => html`<option key=${id} value=${id}>By ${name}</option>`)}
        ${filter.by && filter.by !== OPERATOR && !people.some(({ id }) => id === filter.by) && html`<option value=${filter.by}>By ${filter.by}</option>`}<//>`}
      ${dated ? html`<label>From <${Input} size="sm" type="date" name="chat-filter-from" value=${filter.from} min=${FIRST_DAY} max=${filter.to || null} onChange=${onDay('from')} /></label>
        <label>To <${Input} size="sm" type="date" name="chat-filter-to" value=${filter.to} min=${filter.from || FIRST_DAY} onChange=${onDay('to')} /></label>`
        : html`<${Button} size="sm" onClick=${() => setDays(true)}>Any day<//>`}
      ${toggle('mine', 'For you or new')}
      ${toggle('files', 'With files')}
    </div>
    ${item && html`<div class="chat-filter-says" role="status"><span>${counts ? html`<strong>${counts.matched} of ${counts.total} posts</strong>` : 'Looking…'}</span>
      ${counts?.hidden_new > 0 && html`<button data-ui-exempt type="button" class="chat-filter-hidden" title="Show them: clears the filter" onClick=${clear}>${newText(counts.hidden_new)}</button>`}
      <${Button} size="sm" class="chat-filter-clear" onClick=${clear}>Clear<//></div>`}
  </div>`;
}

// useFilter is what the pane, the row and the button need of the open channel's filter.
export function useFilter(state, { people = [], nameOf } = {}) {
  const item = state.filter.value;
  const open = state.filtering.value;
  const asked = useRef(false);
  return {
    item, open, people, focusNow: asked.current, nameOf: (id) => people.find((one) => one.id === id)?.name || nameOf?.(id) || id,
    onToggle: () => { asked.current = true; state.filtering.value = !open; },
    // The row stays under the hand that changes it, whatever is left on.
    onFilter: (next) => { state.filtering.value = true; state.setFilter(next); },
    onFound: ({ thread, post, seq }) => state.show({ channel: state.open.peek().channel, thread, at: { post, seq } }),
  };
}
