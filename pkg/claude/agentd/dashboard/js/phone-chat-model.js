// phone-chat-model.js -- the phone chat's own rules, without a page: what the
// field on Home finds, which groups are folded, and the texts that are kept.
// What waits, what is new and how channels are listed is chat-tab-model.js's.

import { effect } from '@preact/signals';
import { createDrafts } from './chat-tab-drafts.js';
import { directAddress, directChannels, directWith, isDirect } from './chat-tab-model.js';

// jumpTo is what the field on Home finds: channels by their name or their
// group's, and agents by name, those too that nobody has written with yet. What
// begins with the words comes first.
export function jumpTo(channels = [], agents = [], query = '') {
  const words = query.trim().toLowerCase().replace(/^[#@]/, '');
  if (!words) return [];
  const direct = directChannels(channels);
  const known = new Set(direct.map((channel) => directWith(channel.address)));
  const rows = [
    ...channels.filter((channel) => !isDirect(channel)).map((channel) => ({ channel, name: channel.name, hint: channel.group === channel.name ? '' : channel.group })),
    ...direct.map((channel) => ({ channel, name: channel.name, hint: '' })),
    ...agents.filter((agent) => agent.agent_id && agent.title && !known.has(agent.agent_id))
      .map((agent) => ({ channel: { id: directAddress(agent.agent_id), address: directAddress(agent.agent_id), kind: 'direct', name: agent.title }, name: agent.title, hint: '' })),
  ];
  const rank = ({ name, hint }) => (name.toLowerCase().startsWith(words) ? 0 : name.toLowerCase().includes(words) ? 1 : hint?.toLowerCase().includes(words) ? 2 : 3);
  return rows.map((row) => ({ ...row, rank: rank(row) })).filter((row) => row.rank < 3)
    .sort((a, b) => a.rank - b.rank || a.name.localeCompare(b.name, undefined, { sensitivity: 'base', numeric: true }));
}

// shownTopics are the channels under a group's main one: folded, only those with
// something new.
export const shownTopics = (topics, folded) => (folded ? topics.filter(({ unread }) => unread?.posts > 0 || unread?.named > 0) : topics);

const read = (store, key, fallback) => {
  try { return JSON.parse(store.getItem(key) || '') ?? fallback; } catch { return fallback; }
};
const write = (store, key, value) => {
  try { store.setItem(key, JSON.stringify(value)); } catch { /* not kept */ }
};

const FOLDED = 'tclaude.dash.phone.chat.folded';
export const foldedGroups = (prefs) => {
  const names = read(prefs, FOLDED, []);
  return new Set(Array.isArray(names) ? names : []);
};
export const saveFoldedGroups = (prefs, folded) => write(prefs, FOLDED, [...folded]);

const TEXTS = 'tclaude.phone.chat.drafts';
const TEXTS_KEPT = 50;

// keptDrafts are the drafts of chat-tab-drafts.js whose texts outlive the page: a
// phone drops an app that is out of sight. Files and whom it asks are not kept.
export function keptDrafts(store, drafts = createDrafts()) {
  const watched = new Set();
  const of = (at) => {
    const draft = drafts.of(at);
    if (!watched.has(at)) {
      watched.add(at);
      const kept = new Map(read(store, TEXTS, [])).get(at);
      if (kept) drafts.change(at, { text: kept });
      let last = kept || '';
      effect(() => {
        const { text } = draft.value;
        if (text === last) return;
        last = text;
        const texts = new Map(read(store, TEXTS, []));
        texts.delete(at);
        if (text.trim()) texts.set(at, text);
        write(store, TEXTS, [...texts].slice(-TEXTS_KEPT));
      });
    }
    return draft;
  };
  return { ...drafts, of };
}
