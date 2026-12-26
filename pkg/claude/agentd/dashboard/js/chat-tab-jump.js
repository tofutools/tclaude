// chat-tab-jump.js -- the field on top of the list that finds a channel or an agent.
// It finds everything there is, also what the operator is not in and what is
// archived, whatever "Reading along" says: that one is for the list only.

import { h } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { jumpIn, jumpIndex } from './chat-tab-model.js';
import { Input } from './ui-components.js';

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
export function useJump({ finder, own, snapshot, lately }) {
  const [query, setQuery] = useState('');
  const text = query.trim();
  useEffect(() => {
    if (!finder) return undefined;
    if (text.length < 2) { void finder.lookUp(''); return undefined; }
    const timer = setTimeout(() => void finder.lookUp(text), REST_MS);
    return () => clearTimeout(timer);
  }, [text]);
  const all = finder?.channels.value;
  const gone = finder?.gone.value;
  const { agents, groups } = snapshot || {};
  const looking = !!text;
  const index = useMemo(() => {
    if (!looking) return [];
    const has = new Set(own.map((channel) => channel.id));
    return jumpIndex({ channels: [...own, ...(all || []).filter((channel) => !has.has(channel.id))], agents: agents || [], groups: groups || [], gone, lately });
  }, [looking, own, all, agents, groups, gone, lately]);
  return { query, setQuery, text, found: useMemo(() => jumpIn(index, query), [index, query]) };
}

// JumpField takes onSearch for what Enter does when nothing goes by the text.
export function JumpField({ jump, finder, onOpen, onSearch }) {
  const { query, setQuery, text, found } = jump;
  const onKeyDown = (event) => {
    if (event.isComposing) return;
    if (event.key === 'Enter' && found.length) onOpen(found[0].channel.id);
    else if (event.key === 'Enter' && text && onSearch) onSearch(text);
    else if (event.key === 'Escape' && query) setQuery('');
    else if (event.key === 'ArrowDown') event.currentTarget.closest('.chat-list')?.querySelector('.chat-channel')?.focus();
    else return;
    event.preventDefault();
  };
  return html`<${Input} type="search" size="sm" class="chat-jump" name="chat-jump" value=${query} placeholder="Jump to a channel or an agent" aria-label="Jump to a channel or an agent"
    autocomplete="off" onFocus=${() => void finder?.load()} onInput=${(event) => setQuery(event.currentTarget.value)} onKeyDown=${onKeyDown} />`;
}

