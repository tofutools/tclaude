// chat-tab-search.js -- the page of a search in the chat: agents, channels and direct
// messages by name, and what was written, when that is asked for.
//
//   createChatSearch   what is asked and what was found
//   SearchPane         the page

import { h } from 'preact';
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { AsyncLoadState } from './async-load-state.js';
import { Avatar } from './chat-tab-posts.js';
import { authorName, cardFor, cardForChannel, chatLocation, clockTime, dayLabel, directAddress, isDirect, OPERATOR, placeOf } from './chat-tab-model.js';
import { ChannelNames } from './chat-tab-names.js';
import { toPath } from './nav-history-core.js';
import { Button, Check, Input, Select } from './ui-components.js';

const html = htm.bind(h);

// What a search asks for. The filters are for messages alone.
const NOTHING = { q: '', messages: false, from: '', in: '', after: '', before: '' };
const FILTERS = ['from', 'in', 'after', 'before'];

// searchItem writes a search for the address, and readSearch reads it from there.
export function searchItem(asked) {
  const params = new URLSearchParams();
  if (asked.q?.trim()) params.set('q', asked.q.trim());
  if (asked.messages) {
    params.set('messages', '1');
    for (const name of FILTERS) if (asked[name]) params.set(name, asked[name]);
  }
  return params.toString();
}
export function readSearch(item = '') {
  const params = new URLSearchParams(item);
  const asked = { ...NOTHING, messages: params.get('messages') === '1' };
  for (const name of ['q', ...FILTERS]) asked[name] = params.get(name) || '';
  return asked;
}

// A day as the operator's clock has it: before it, and from the one after it.
const startOf = (day, plus = 0) => {
  const [year, month, date] = day.split('-').map(Number);
  return new Date(year, month - 1, date + plus).toISOString();
};

function paramsOf(asked) {
  return {
    ...(asked.q ? { q: asked.q } : {}),
    ...(asked.messages ? { messages: 1 } : {}),
    ...(asked.from ? { from: asked.from } : {}),
    ...(asked.in ? { in: asked.in } : {}),
    ...(asked.after ? { since: startOf(asked.after, 1) } : {}),
    ...(asked.before ? { until: startOf(asked.before) } : {}),
  };
}

const EMPTY = { phase: 'idle', error: null, agents: [], channels: [], direct: [], moreNames: false, messages: false, whole: false, hits: [], more: false, loadingOlder: false };

// createChatSearch keeps one search: a new one ends the one before it, and one that
// is opened again, by Back, is still there with its place.
export function createChatSearch({ api }) {
  const item = signal('');
  const view = signal(EMPTY);
  let request = null;
  const start = () => {
    request?.abort();
    request = new AbortController();
    return request;
  };
  const run = async () => {
    const asked = readSearch(item.peek());
    const mine = start();
    self.top = 0;
    if (!searchItem({ ...asked, messages: true }).replace('messages=1', '')) { view.value = EMPTY; return; }
    view.value = { ...EMPTY, phase: 'loading' };
    try {
      const found = await api.search(paramsOf(asked), mine.signal);
      if (mine.signal.aborted) return;
      view.value = { ...EMPTY, phase: 'ready', agents: found.agents, channels: found.channels, direct: found.direct, moreNames: !!found.more_names,
        messages: found.messages, whole: !!found.whole, hits: found.hits, more: found.more };
    } catch (error) {
      if (!mine.signal.aborted) view.value = { ...EMPTY, phase: 'error', error };
    }
  };
  const self = {
    item,
    view,
    top: 0, // how far the page was scrolled
    // again asks once more for what is there: somebody searched, and did not go back.
    open(next, again = false) {
      if (!again && next === item.peek() && ['ready', 'loading'].includes(view.peek().phase)) return;
      item.value = next;
      void run();
    },
    retry: () => void run(),
    async older() {
      const { hits, more, loadingOlder } = view.peek();
      if (!more || loadingOlder) return;
      const mine = start();
      view.value = { ...view.peek(), loadingOlder: true, error: null };
      try {
        const found = await api.search({ ...paramsOf(readSearch(item.peek())), before: hits.at(-1).post.id }, mine.signal);
        if (!mine.signal.aborted) view.value = { ...view.peek(), loadingOlder: false, hits: [...hits, ...found.hits], more: found.more };
      } catch (error) {
        if (!mine.signal.aborted) view.value = { ...view.peek(), loadingOlder: false, error };
      }
    },
    // stop ends what is still being asked for, when the page is left.
    stop() {
      request?.abort();
      const { phase, loadingOlder } = view.peek();
      if (phase === 'loading') view.value = EMPTY;
      else if (loadingOlder) view.value = { ...view.peek(), loadingOlder: false };
    },
  };
  return self;
}

// Whether the operator is in it, in words, for what they are not in.
const NOT_IN = { direct: 'between two agents, you are not in it', private: 'private, you are not in it', left: 'you left it' };

export const nameOf = (channel) => (isDirect(channel) ? channel.name : `${channel.private ? '🔒' : '#'} ${channel.name}`);
const factsOf = (channel) => [
  isDirect(channel) ? 'direct message' : placeOf(channel),
  NOT_IN[channel.along],
  channel.group_deleted ? 'its group is deleted' : channel.archived_at ? 'archived' : channel.read_only && 'its group is archived',
].filter(Boolean).join(' · ');

// FoundRow leads to a channel, or to a post in it.
export function FoundRow({ to, what, onOpen, before = null, children, class: look = 'chat-hit', ...rest }) {
  const onClick = (event) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
    event.preventDefault();
    onOpen(what);
  };
  return html`<li>${before}<a class=${look} href=${toPath(to)} onClick=${onClick} ...${rest}>${children}</a></li>`;
}

// A hit is a line of text: the marks of its Markdown are left out.
const plain = (text) => text.replace(/[*`~]+/g, '');

function Hit({ hit, onOpen }) {
  const { post, channel, piece } = hit;
  const what = { channel: channel.id, thread: post.thread || '', at: { post: post.id, seq: post.seq } };
  const place = [nameOf(channel), factsOf(channel), post.thread && 'in a thread'].filter(Boolean).join(' · ');
  return html`<${FoundRow} to=${chatLocation(what.channel, what.thread)} what=${what} onOpen=${onOpen}>
    <${Avatar} post=${post} />
    <span class="chat-hit-text">
      <span class="chat-hit-head"><strong ...${cardFor(post.author, authorName(post))}>${authorName(post)}</strong> <time datetime=${post.created_at}>${dayLabel(post.created_at)}, ${clockTime(post.created_at)}</time></span>
      <span class="chat-hit-piece">${post.state?.name && html`<b class="chat-hit-name">${post.state.name}</b> `}${post.title && html`<b>${post.title}</b> `}${piece.map((part, index) => (part.match ? html`<mark key=${index}>${plain(part.text)}</mark>` : html`<${ChannelNames} key=${index} text=${plain(part.text)} channels=${post.channels} row />`))}
        ${!piece.length && !post.title && (post.files || []).map((file) => file.filename).join(', ')}</span>
      <small ...${cardForChannel(channel)}>${place}</small>
    </span>
  <//>`;
}

function Names({ title, rows }) {
  return rows.length > 0 && html`<h3 class="ui-eyebrow">${title}</h3><ul>${rows}</ul>`;
}

const byName = (a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base', numeric: true });

// everywhere is each channel that is known: those in the list, and all that the field
// over it has read.
export const everywhere = (listed, all) => [...new Map([...(all || []), ...listed].map((channel) => [channel.id, channel])).values()];

const options = (list, chosen, none) => html`<option value="">${none}</option>${list.map(({ id, name }) => html`<option key=${id} value=${id}>${name}</option>`)}
  ${chosen && !list.some(({ id }) => id === chosen) && html`<option value=${chosen}>${chosen}</option>`}`;

// PlaceSelect chooses one of the channels, or all.
export function PlaceSelect({ name, value, channels, onChange }) {
  const places = channels.map((channel) => ({ id: channel.id, name: isDirect(channel) || !placeOf(channel) ? channel.name : `${placeOf(channel)} / ${channel.name}` })).sort(byName);
  return html`<${Select} size="sm" name=${name} value=${value} onChange=${(event) => onChange(event.currentTarget.value)}>${options(places, value, 'Everywhere')}<//>`;
}

// Filters say whose messages, where and when.
function Filters({ asked, snapshot, channels, onChange }) {
  const agents = (snapshot?.agents || []).filter((agent) => agent.agent_id && agent.title).map((agent) => ({ id: agent.agent_id, name: agent.title })).sort(byName);
  const change = (name) => (event) => onChange({ [name]: event.currentTarget.value });
  return html`<div class="chat-search-filters">
    <label>From <${Select} size="sm" name="chat-search-from" value=${asked.from} onChange=${change('from')}>${options([{ id: OPERATOR, name: 'You' }, ...agents], asked.from, 'Anybody')}<//></label>
    <label>In <${PlaceSelect} name="chat-search-in" value=${asked.in} channels=${channels} onChange=${(channel) => onChange({ in: channel })} /></label>
    <label>After <${Input} size="sm" type="date" name="chat-search-after" value=${asked.after} onChange=${change('after')} /></label>
    <label>Before <${Input} size="sm" type="date" name="chat-search-before" value=${asked.before} onChange=${change('before')} /></label>
  </div>`;
}

// SearchPane shows a search, and asks for another by onSearch(item). onOpen gets
// { channel, thread, at } of what was clicked.
export function SearchPane({ search, snapshot, channels, onSearch, onOpen, onBack }) {
  const item = search.item.value;
  const { phase, error, agents, channels: found, direct, moreNames, messages, whole, hits, more, loadingOlder } = search.view.value;
  const [asked, setAsked] = useState(() => readSearch(item));
  useEffect(() => { setAsked(readSearch(item)); }, [item]);
  const field = useRef(null);
  const box = useRef(null);
  useLayoutEffect(() => {
    if (!item) field.current?.focus();
    if (box.current) box.current.scrollTop = search.top;
  }, [item]);
  // ask puts a change to the form, and searches at once when there is something to
  // search for.
  const ask = (change) => {
    const next = { ...asked, ...change };
    setAsked(next);
    if (next.q.trim() || FILTERS.some((name) => next[name])) onSearch(searchItem(next));
  };
  const onSubmit = (event) => { event.preventDefault(); ask({}); };
  const names = agents.length + found.length + direct.length;
  const channelRow = (channel) => html`<${FoundRow} key=${channel.id} to=${chatLocation(channel.id)} what=${{ channel: channel.id }} onOpen=${onOpen}>
    <span class="chat-hit-text"><span class="chat-hit-name">${nameOf(channel)}</span><small>${[factsOf(channel), channel.description].filter(Boolean).join(' · ')}</small></span><//>`;
  return html`<section class="chat-pane chat-channel-pane chat-search" aria-label="Search">
    <div class="chat-head">
      <${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>
      <h2 class="chat-title">Search</h2>
    </div>
    <form class="chat-search-form" role="search" onSubmit=${onSubmit}>
      <div class="chat-search-line"><${Input} domRef=${field} type="search" name="chat-search" aria-label="Search the chat" placeholder=${asked.messages ? 'Words, or “a phrase” in quotes' : 'An agent or a channel, by name or id'}
        autocomplete="off" enterkeyhint="search" value=${asked.q} onInput=${(event) => setAsked({ ...asked, q: event.currentTarget.value })} />
        <${Button} type="submit" variant="primary">Search<//></div>
      <${Check} name="chat-search-messages" checked=${asked.messages} onChange=${(event) => ask({ messages: event.currentTarget.checked, ...(event.currentTarget.checked ? {} : { from: '', in: '', after: '', before: '' }) })}>Also search in messages<//>
      ${asked.messages && html`<${Filters} asked=${asked} snapshot=${snapshot} channels=${channels} onChange=${ask} />`}
    </form>
    <div class="chat-search-found" ref=${box} onScroll=${(event) => { search.top = event.currentTarget.scrollTop; }}>
      ${(phase === 'loading' || phase === 'error') && html`<${AsyncLoadState} label="Search" retry=${search.retry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`}
      ${phase === 'ready' && html`
        <${Names} title="Agents" rows=${agents.map((agent) => html`<${FoundRow} key=${agent.agent_id} to=${chatLocation(directAddress(agent.agent_id))} what=${{ channel: directAddress(agent.agent_id) }} onOpen=${onOpen}>
          <span class="chat-hit-text"><span class="chat-hit-name">${agent.name}${agent.retired && html` <span class="ui-tag">retired</span>`}</span>
            <small>${[agent.agent_id.slice(0, 12), agent.roles?.join(', '), agent.groups?.join(', ')].filter(Boolean).join(' · ')}</small></span><//>`)} />
        <${Names} title="Channels" rows=${found.map(channelRow)} />
        <${Names} title="Direct messages" rows=${direct.map(channelRow)} />
        ${moreNames && html`<p class="chat-search-note">There are more names. Write more of the one you want.</p>`}
        <${Names} title="Messages" rows=${hits.map((hit) => html`<${Hit} key=${hit.post.id} hit=${hit} onOpen=${onOpen} />`)} />
        ${error && html`<p class="chat-search-note" role="alert">${error.message}</p>`}
        ${more && html`<${Button} size="sm" busy=${loadingOlder} disabled=${loadingOlder} onClick=${search.older}>${loadingOlder ? 'Searching…' : 'Older messages'}<//>`}
        ${!names && !hits.length && html`<p class="ui-empty chat-none">Nothing found.</p>`}
        ${whole && !hits.length && html`<p class="chat-search-note">Words of up to 3 letters are searched whole.</p>`}
        ${!messages && html`<p class="chat-search-note">Messages were not searched. <${Button} size="sm" onClick=${() => ask({ messages: true })}>Search in messages<//></p>`}`}
    </div>
  </section>`;
}
