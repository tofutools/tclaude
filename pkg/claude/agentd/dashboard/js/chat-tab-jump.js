// chat-tab-jump.js -- the field on top of the list that finds a channel or an agent.
// It finds every channel, also what the operator is not in, whatever "Reading along"
// says: that one is for the list only. Of what only grows it has the newest
// (chat-tab-pages.js): archived channels, and direct messages between agents.

import { h } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { jumpIn, jumpIndex } from './chat-tab-model.js';
import { Check, Input } from './ui-components.js';
import { useSteady } from './use-steady.js';

const html = htm.bind(h);

// How long the typing rests before retired agents are asked for.
const REST_MS = 250;

// createFinder reads what the list has not: all channels when the field is entered,
// and the retired agents that a text fits.
export function createFinder({ everything, retired }) {
  const channels = signal(null);
  const gone = signal([]);
  const names = new Map(); // of the retired agents that were found
  let asked = 0;
  return {
    channels,
    gone,
    async load() {
      const all = await everything().catch(() => null);
      if (all) channels.value = all;
    },
    async lookUp(text) {
      const mine = ++asked;
      const rows = text ? await retired(text).catch(() => []) : [];
      for (const { agent_id: id, title } of rows) if (id && title) names.set(id, title);
      if (mine === asked) gone.value = rows;
    },
    // nameOf is for one that was found and has nothing written yet: nobody else knows it.
    nameOf: (id) => names.get(id) || '',
  };
}

// useJump is the field's text and what it finds. own are the channels that the list
// has, in the names it gives them.
// there are the channels of other machines.
export function useJump({ finder, own, snapshot, lately, there }) {
  const [query, setText] = useState('');
  const [messages, setMessages] = useState(false);
  const setQuery = (to) => { setText(to); if (!to.trim()) setMessages(false); };
  const text = query.trim();
  useEffect(() => {
    if (!finder) return undefined;
    if (text.length < 2) { void finder.lookUp(''); return undefined; }
    const timer = setTimeout(() => void finder.lookUp(text), REST_MS);
    return () => clearTimeout(timer);
  }, [text]);
  const all = finder?.channels.value;
  const gone = finder?.gone.value;
  const { agents, groups, steward_active: seat, steward_roster: roster } = snapshot || {};
  const looking = !!text;
  const index = useMemo(() => {
    if (!looking) return [];
    const has = new Set(own.map((channel) => channel.id));
    return jumpIndex({ channels: [...own, ...(all || []).filter((channel) => !has.has(channel.id))], agents: agents || [], groups: groups || [], gone, lately, there, stewards: { steward_active: seat, steward_roster: roster } });
  }, [looking, own, all, agents, groups, gone, lately, there, seat, roster]);
  const steady = useSteady(query, ({ channel }) => channel.id);
  const search = (go) => { setQuery(''); go(text, messages); };
  return { query, setQuery, text, messages, setMessages, search, found: useMemo(() => steady(jumpIn(index, query)), [index, query]) };
}

// JumpField opens the first hit with Enter. Where there is a search (onSearch(text,
// messages)), Enter goes there when nothing goes by the text, or when the messages are
// to be searched too: that is asked for with each search anew.
export function JumpField({ jump, finder, onOpen, onSearch }) {
  const { query, setQuery, text, found, messages, setMessages, search } = jump;
  const onKeyDown = (event) => {
    if (event.isComposing) return;
    if (event.key === 'Enter' && found.length && !messages) onOpen(found[0].channel.id);
    else if (event.key === 'Enter' && text && onSearch) search(onSearch);
    else if (event.key === 'Escape' && query) setQuery('');
    else if (event.key === 'ArrowDown') event.currentTarget.closest('.chat-list')?.querySelector('.chat-channel')?.focus();
    else return;
    event.preventDefault();
  };
  return html`<${Input} type="search" size="sm" class="chat-jump" name="chat-jump" value=${query} placeholder="Jump to a channel or an agent" aria-label="Jump to a channel or an agent"
      autocomplete="off" onFocus=${() => void finder?.load()} onInput=${(event) => setQuery(event.currentTarget.value)} onKeyDown=${onKeyDown} />
    ${text && onSearch && html`<${Check} labelClass="chat-jump-messages" name="chat-jump-messages" checked=${messages} onChange=${(event) => setMessages(event.currentTarget.checked)}>Also search in messages<//>`}`;
}

// SearchRow is the last row under what was found.
export function SearchRow({ jump, onSearch }) {
  return onSearch && html`<button data-ui-exempt type="button" class="chat-channel chat-search-row" onClick=${() => jump.search(onSearch)}>
    <span class="chat-channel-mark" aria-hidden="true">🔍</span><span class="chat-channel-name">Search for “${jump.text}”</span></button>`;
}
