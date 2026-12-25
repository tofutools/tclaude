// chat-tab-model.js -- the Chat tab's rules, without a page: what waits for
// the operator, how channels are listed, how changed posts are taken in, and
// how a channel reads. The components only draw what these say.
// (chat-window.js is something else: an agent's terminal in a window.)

export const OPERATOR = 'operator';

// waitsForYou: the thread waits for the operator to answer. The one place that
// says so.
export function waitsForYou(thread) {
  return !!thread && !thread.done && thread.waits_for?.id === OPERATOR;
}

// threadStatus is what a thread's chip says: 'you', 'done', 'other' (it waits
// for `name`) or 'open'.
export function threadStatus(thread) {
  if (waitsForYou(thread)) return { kind: 'you', text: 'waiting for you' };
  if (thread?.done) return { kind: 'done', text: 'done' };
  if (thread?.waits_for) return { kind: 'other', text: `waiting for ${thread.waits_for.name}` };
  return { kind: 'open', text: 'open' };
}

// channelTree lists the channels by group: its main channel, and the others
// under it by name. A channel whose group's main one is missing still shows.
// Direct messages belong to no group and are not in this list.
export function channelTree(channels = []) {
  const groups = new Map();
  for (const channel of channels) {
    if (channel.kind === 'direct') continue;
    const key = channel.group || '';
    if (!groups.has(key)) groups.set(key, { group: key, main: null, topics: [] });
    const entry = groups.get(key);
    if (channel.kind === 'main' && !entry.main) entry.main = channel;
    else entry.topics.push(channel);
  }
  const byName = (a, b) => a.localeCompare(b, undefined, { sensitivity: 'base', numeric: true });
  const out = [...groups.values()].sort((a, b) => byName(a.group, b.group));
  for (const entry of out) entry.topics.sort((a, b) => byName(a.name, b.name));
  return out;
}

// firstChannel is what the bare tab opens: the one open last, or the first in
// the list that has posts.
export function firstChannel(channels, last = '') {
  if (channels.some((channel) => channel.id === last)) return last;
  const rows = channelTree(channels).flatMap(({ main, topics }) => [...(main ? [main] : []), ...topics]);
  return (rows.find((channel) => channel.last_seq > 0) || rows[0])?.id || '';
}

const newest = (post) => Math.max(post.version || 0, post.state?.version || 0);

// takePosts puts posts that were read into the ones that are shown, by id, the
// older of two readings losing. `from` is the number that the shown posts begin
// at when there are older ones: a changed post from before that is left out, or
// it would stand next to posts that are not its neighbours.
export function takePosts(shown, read, from = 0) {
  const byID = new Map(shown.map((post) => [post.id, post]));
  let changed = false;
  for (const post of read) {
    const have = byID.get(post.id);
    if (have ? newest(have) >= newest(post) : post.seq < from) continue;
    byID.set(post.id, post);
    changed = true;
  }
  return changed ? [...byID.values()].sort((a, b) => a.seq - b.seq) : shown;
}

const dayOf = (iso) => { const d = new Date(iso); return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime(); };

export function dayLabel(iso, now = Date.now()) {
  const day = dayOf(iso);
  const today = dayOf(now);
  const days = Math.round((today - day) / 86400000);
  if (days === 0) return 'Today';
  if (days === 1) return 'Yesterday';
  return new Date(day).toLocaleDateString(undefined, {
    weekday: 'long', day: 'numeric', month: 'long', ...(new Date(today).getFullYear() === new Date(day).getFullYear() ? {} : { year: 'numeric' }),
  });
}

export const clockTime = (iso) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });

// A post follows on from the one above it, without a name of its own, when the
// same participant wrote both within this time.
const FOLLOWS_MS = 5 * 60 * 1000;

const isNotice = (post) => !!post.source && !post.mentions?.length && !post.state;

// timeline is what a channel or a thread shows, in order: a line per day,
// posts, and runs of automatic notices folded into one line. A notice that
// names somebody or has a thread is not folded away. The day of `since` gets no
// line at the top.
export function timeline(posts, { now = Date.now(), since = '' } = {}) {
  const items = [];
  let day = since ? dayOf(since) : null;
  let above = null;
  for (const post of posts) {
    const its = dayOf(post.created_at);
    if (its !== day) {
      items.push({ kind: 'day', key: `day-${its}`, label: dayLabel(post.created_at, now) });
      day = its;
      above = null;
    }
    const last = items[items.length - 1];
    if (isNotice(post)) {
      if (last?.kind === 'notices') last.posts.push(post);
      else items.push({ kind: 'notices', key: `notices-${post.id}`, posts: [post] });
      above = null;
      continue;
    }
    const follows = !!above && above.author === post.author && !above.source && !post.source && !above.state
      && new Date(post.created_at) - new Date(above.created_at) < FOLLOWS_MS;
    items.push({ kind: 'post', key: post.id, post, follows });
    above = post;
  }
  return items;
}

// noticeSources names what folded notices came from, each once.
export const noticeSources = (posts) => [...new Set(posts.map((post) => post.author_name || post.source))].join(', ');

const escaped = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// mentionParts splits a text at the names that the post mentions. The daemon
// says which names those are, so that `@home` in a path is not one.
export function mentionParts(text, mentions = []) {
  const byName = new Map();
  for (const mention of mentions) {
    for (const name of [mention.name, mention.id]) if (name) byName.set(name.toLowerCase(), mention);
  }
  if (!byName.size || !text.includes('@')) return [text];
  const names = [...byName.keys()].sort((a, b) => b.length - a.length).map(escaped).join('|');
  const parts = [];
  let at = 0;
  for (const match of text.matchAll(new RegExp(`(?<![\\p{L}\\p{N}_@])@(${names})(?![\\p{L}\\p{N}_-])`, 'giu'))) {
    if (match.index > at) parts.push(text.slice(at, match.index));
    // The pattern folds more letters together than toLowerCase does (ſ is an s).
    const mention = byName.get(match[1].toLowerCase());
    parts.push(mention ? { mention, text: match[0] } : match[0]);
    at = match.index + match[0].length;
  }
  if (at < text.length) parts.push(text.slice(at));
  return parts;
}

// AVATAR_LOOKS is how many colours an author's square can have (chat-tab.css).
export const AVATAR_LOOKS = 6;

// authorLook is an author's initials and colour, the same everywhere.
export function authorLook(id, name = '') {
  if (id === OPERATOR) return { initials: 'You', look: 'you' };
  const words = name.split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  const initials = (words.length > 1 ? words[0][0] + words[1][0] : (words[0] || '?').slice(0, 2)).toUpperCase();
  let hash = 0;
  for (const char of id || name) hash = (hash * 31 + char.codePointAt(0)) >>> 0;
  return { initials, look: String(hash % AVATAR_LOOKS) };
}

export const authorName = (post) => (post.author === OPERATOR ? 'You' : post.author_name || post.author);

// CHAT_LIST stands where a channel's id would: the list alone, which is a page
// of its own in a narrow window. The bare tab opens a channel instead.
export const CHAT_LIST = 'list';

// chatLocation is the address of a channel, and of a thread beside it, by
// their ids: a rename breaks no link.
export function chatLocation(channel = '', thread = '') {
  return { tab: 'chat', ...(channel ? { selection: channel, ...(thread ? { item: thread } : {}) } : {}) };
}
