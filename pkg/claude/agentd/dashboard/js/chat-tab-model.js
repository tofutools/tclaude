// chat-tab-model.js -- the Chat tab's rules, without a page: what waits for
// the operator, how channels are listed, how changed posts are taken in, and
// how a channel reads. The components only draw what these say.
// (chat-window.js is something else: an agent's terminal in a window.)

import { withoutSpoilers } from './chat-spoiler-text.js';
import { agentGroupMark, clashPrefixes } from './agent-group-prefix.js';
import { byName, byNameAndPlace, peopleOrder } from './people-order.js';

export const OPERATOR = 'operator';

// waitsForYou: the thread waits for the operator to answer. The one place that
// says so.
export function waitsForYou(thread) {
  return !!thread && !thread.done && thread.waits_for?.id === OPERATOR;
}

// waitingText says how many threads wait for the operator.
export const waitingText = (count) => `${count} ${count === 1 ? 'thread waits' : 'threads wait'} for you`;

// forYou is the number on Chat, on the desktop and the phone: all that has an amber
// number in the list, a new question once. The daemon counts it; an older one, whose
// page is looked at from here, does not, and then the larger of the two is said.
export const forYou = (chat) => chat?.for_you ?? Math.max(waitingCount(chat), chat?.unread?.named || 0);
export const forYouText = (count) => `${count} for you: new posts for you, and threads that wait for you`;

// unreadOf is what is new for the operator, in a channel or in several together:
// isNew makes it bold, `named` counts what is for them (it names or asks them, or
// answers in a thread that they are in), and `text` says that. The one place that says so.
export function unreadOf(unread) {
  const { posts = 0, named = 0 } = unread || {};
  return { isNew: posts > 0, named, text: named > 0 ? `${named} new for you` : '' };
}

// newsByThread is what is new in a channel's threads, by thread. In a done one it is quiet:
// { quiet } is how much, and nothing counts it.
export function newsByThread(unread) {
  const quiet = Object.entries(unread?.quiet || {});
  return quiet.length ? { ...unread.threads, ...Object.fromEntries(quiet.map(([id, { named }]) => [id, { quiet: named }])) } : unread?.threads;
}
export const quietText = (count) => (count > 0 ? `${count} new since you last looked, in what is done` : '');

// newsInThreads is what is new for the operator in a channel's threads, but for the
// one that is open: `text` says how much, `where` in how many, and `next` is the thread to begin with,
// the one that has waited longest. null when there is none.
export function newsInThreads(unread, openThread = '') {
  const threads = Object.entries(unread?.threads || {}).filter(([id]) => id !== openThread)
    .sort(([, a], [, b]) => (a.last_seq || 0) - (b.last_seq || 0));
  if (!threads.length) return null;
  const count = threads.reduce((sum, [, { named }]) => sum + named, 0);
  return { next: threads[0][0], text: `${count} new for you`, where: threads.length === 1 ? 'in a thread' : `in ${threads.length} threads` };
}

// waitingCount is the number at Waiting for you: the questions, what is to be confirmed, and
// what is for the operator on linked machines.
export const waitingCount = (chat) => (chat?.waiting || 0) + (chat?.confirm || 0) + (chat?.back || 0) + Object.values(chat?.there || {}).reduce((sum, count) => sum + count, 0);

// toConfirm says whether somebody thinks that a thread is done, and the operator is to say.
export const toConfirm = (thread) => thread?.proposed?.to?.id === OPERATOR && !thread.done;
// needsYou: the operator can answer in it wherever it is, also where they only read along.
export const needsYou = (thread) => waitsForYou(thread) || toConfirm(thread);

// untoldText says that whoever a thread waits for, on another machine, will not answer; '' when they can.
export const untoldText = (thread) => ({ refused: 'was not told', closed: 'can’t read it any more' }[thread?.waits_for && thread.waits_untold] || '');

// threadStatus is what a thread's chip says: 'you', 'done', 'other' (it waits
// for `name`) or 'open'.
export function threadStatus(thread) {
  if (waitsForYou(thread)) return { kind: 'you', text: 'waiting for you' };
  if (thread?.done) return { kind: 'done', text: 'done' };
  if (thread?.proposed) return { kind: 'proposed', text: toConfirm(thread) ? 'done?' : `done? ${thread.proposed.to.name} confirms` };
  if (thread?.waits_for) {
    const who = calledHere(thread.waits_for.id, thread.waits_for.name), untold = untoldText(thread);
    return { kind: 'other', text: untold ? `${who} ${untold}` : `waiting for ${who}` };
  }
  return { kind: 'open', text: 'open' };
}

// isThread: there is a thread to speak of. A post has a state too for its tasks alone, and keeps
// it when they are taken off.
export const isThread = (state) => !!state && !(!state.replies && !state.done && !state.waits_for && !state.proposed);

// channelTree lists the channels by group: its main channel, and the others
// under it by name. A channel whose group's main one is missing still shows.
// Direct messages, and channels in no group (freeChannels), are not in this list.
export function channelTree(channels = []) {
  const groups = new Map();
  for (const channel of channels) {
    if (channel.kind === 'direct' || channel.no_group) continue;
    const key = channel.group || '';
    if (!groups.has(key)) groups.set(key, { group: key, main: null, topics: [] });
    const entry = groups.get(key);
    if (channel.kind === 'main' && !entry.main) entry.main = channel;
    else entry.topics.push(channel);
  }
  const out = [...groups.values()].sort((a, b) => byName(a.group, b.group));
  for (const entry of out) entry.topics.sort(byNameAndPlace);
  return out;
}

// A direct message goes by whom it is with, dm:<agent id>, until it has a first
// post and with it a channel's id.
const DIRECT = 'dm:';
export const isDirect = (channel) => channel?.kind === 'direct';
export const directAddress = (agent) => DIRECT + agent;
export const directWith = (address = '') => (address.startsWith(DIRECT) ? address.slice(DIRECT.length) : '');

// isThere: an id of somebody or a channel on another machine, of whom nothing more is known here.
const isThere = (id) => /^(?:peer:|(?:(?:agt|ch)_[^@]*|operator|somebody)@)/.test(id);
export const isAgent = (id) => !!id && id.startsWith('agt_') && !isThere(id);

// cardFor is what an element needs for the card of an agent, a channel or the operator
// (chat-tab-card.js). click also opens it with a click, nameCard with the keyboard too.
export function cardFor(id, name, { click = false } = {}) {
  if (!id || isThere(id)) return {};
  if (isAgent(id)) name = agentNames()?.get(id) || name;
  return { 'data-card': id, 'data-card-name': name, ...(click ? { 'data-card-click': '' } : {}) };
}
export const nameCard = (id, name) => (isAgent(id) || id === OPERATOR ? { ...cardFor(id, name, { click: true }), role: 'button', tabIndex: 0 } : {});
// A group that has no channel to open: what holds its row is muted from there.
export const GROUP_CARD = 'group:';
// A direct message with one agent has the agent's card.
// shownChannels are those that something on the page was made for: an archived one, or one
// of a search hit, is in no list of the page.
export const shownChannels = new Map();
export function cardForChannel(channel, options) {
  if (channel.id) shownChannels.set(channel.id, channel);
  const agent = channel.along ? '' : directWith(channel.address);
  return cardFor(isAgent(agent) ? agent : channel.id, channel.name, options);
}

// ownKey is what a channel goes by in the page, for its pane and its drafts: a
// direct message has the same one before and after its first post.
export const ownKey = (channel) => (directWith(channel?.address) ? channel.address : channel?.id || '');

// A Steward's agent is named with a suffix, -c9a6bc94, which only tells it from the Stewards before it.
const STEWARD_SUFFIX = /-[0-9a-f]{8}$/i;
const isSteward = (id, { steward_active: seat, steward_roster: roster, agents } = {}) => !!id && (id === seat
  || !!roster?.some((one) => one.agent_id === id) || !!agents?.some((agent) => agent.agent_id === id && agent.chat_short_name));
export const stewardName = (name, id, snapshot) => (isSteward(id, snapshot) ? name.replace(STEWARD_SUFFIX, '') || name : name);

// Aliases are keyed by identity, independent of the current role. Conflicts
// affect the spelling sent to the daemon, never the displayed author.
export function chatAliases(snapshot) {
  const aliases = new Map();
  const agents = snapshot?.agents || [];
  const eligible = new Set((snapshot?.steward_roster || []).map((entry) => entry.agent_id));
  if (snapshot?.steward_active) eligible.add(snapshot.steward_active);
  const counts = new Map();
  for (const { agent_id: id, title: full, chat_short_name: saved } of agents) {
    if (!id || !full || (!saved && !eligible.has(id))) continue;
    const name = full.replace(STEWARD_SUFFIX, '') || full;
    if (name === full) continue;
    const key = name.toLowerCase();
    counts.set(key, (counts.get(key) || 0) + 1);
    aliases.set(id, { id, name, full });
  }
  for (const item of aliases.values()) {
    const prefix = beginsWith(escaped(item.name));
    if (counts.get(item.name.toLowerCase()) > 1) item.duplicate = true;
    if (notWritten(item.name, operatorName()) || agents.some((agent) => agent.agent_id !== item.id && prefix.test(agent.title || ''))) item.whole = true;
  }
  return aliases;
}

let aliasesOf = () => new Map();
export const nameAliasesBy = (read) => { aliasesOf = read; };
const aliasOf = (id) => id && aliasesOf().get(id);
// A post keeps the spelling that identified each mention when it was written.
// Look up the current name only after matching that spelling to an id.
let agentNames = () => null;
export const nameAgentsBy = (names) => { agentNames = names; };
// calledHere is what an agent is called in the chat: the Steward by its short name.
export const calledHere = (id, name) => (aliasOf(id)?.name || agentNames()?.get(id) || name);
// bothNames are the names that people can be written with: the Steward has two.
export const bothNames = (people) => people.flatMap((person) => (aliasOf(person.id) ? [person, { ...person, name: aliasOf(person.id).name }] : [person]));

// peopleInEdit are the people that a post can name when it is changed. If its short name was
// another Steward's there it goes on meaning that one, and the one of now is written with all of it.
export function peopleInEdit(people, mentions) {
  if (!mentions?.length) return people;
  const conflicts = (person) => {
    const alias = aliasOf(person.id)?.name.toLowerCase();
    return alias && mentions.some(({ id, name, written }) => id !== person.id && [name, written].some((word) => word?.toLowerCase() === alias));
  };
  return people.some(conflicts) ? people.map((person) => (conflicts(person) ? { ...person, whole: true } : person)) : people;
}

const counted = (keys) => { const times = new Map(); for (const key of keys) times.set(key, (times.get(key) || 0) + 1); return times; };

// directChannels are the operator's own direct messages, by name, as the lists show them:
// - a Steward goes without its suffix, unless another one is then called the same. full is
//   its whole name, and steward says that it has the seat now;
// - agents of the same name have the start of their group before it (prefix), as the tabs of
//   Collab do. mark is that group with the agent's others;
// - those of the same group too have their short id behind it.
export function directChannels(channels = [], snapshot = {}) {
  const own = channels.filter((channel) => isDirect(channel) && directWith(channel.address));
  const short = (channel) => stewardName(channel.name, directWith(channel.address), snapshot);
  const direct = own.map((channel) => ({
    channel, name: short(channel),
    mark: agentGroupMark(snapshot, directWith(channel.address)),
  }));
  const prefixes = clashPrefixes(direct.map(({ channel, name, mark }) => ({ key: channel.address, name, group: mark?.group || '' })));
  const key = ({ name, mark }) => `${mark?.group || ''}/${name.toLowerCase()}`;
  const times = counted(direct.map(key));
  const place = ({ channel, name, mark }) => ({ id: channel.id, name, group: mark?.group });
  return direct.sort((a, b) => byNameAndPlace(place(a), place(b))).map((one) => {
    const { channel, name, mark } = one;
    const prefix = prefixes.get(channel.address);
    return {
      ...channel, name: times.get(key(one)) > 1 ? `${name} · ${directWith(channel.address).slice(0, 12)}` : name,
      ...(name !== channel.name && { full: channel.name }), ...(prefix && { prefix, mark }),
      ...(directWith(channel.address) === snapshot?.steward_active && { steward: true }),
    };
  });
}

// A channel with `along` is one that the operator is not in: 'direct' between two
// agents, 'private', or 'left'. alongChannels gives those in the list by that, the
// direct ones in the daemon's order, the newest post first. The rest of the list
// is ownChannels.
export const ownChannels = (channels = []) => channels.filter((channel) => !channel.along);
export function alongChannels(channels = []) {
  const byPlace = (a, b) => byName(`${a.group || ''}/${a.name}`, `${b.group || ''}/${b.name}`) || byNameAndPlace(a, b);
  const of = (along) => channels.filter((channel) => channel.along === along);
  return { direct: of('direct'), private: of('private').sort(byPlace), left: of('left').sort(byPlace) };
}

// alongText is the line in place of the field, in what is read along.
export function alongText(channel) {
  if (channel.along === 'left') return 'You left this channel.';
  if (channel.along === 'private') return 'You are reading along. Those in the channel do not see that you read it.';
  const names = channel.name.split(', ');
  return `You are reading along. Only ${names.length === 2 ? names.join(' and ') : 'the two of them'} can write here, and they do not see that you read it.`;
}

// What stands beside something the operator is not in, when it is found.
export const placeHint = (channel) => (channel.read_only || channel.archived_at ? 'archived' : { private: 'private, you are not in it', left: 'you left it', direct: 'between agents' }[channel.along] || '');
const JUMP_MAX = 60;

// jumpIndex is what the field over the list can find, made once and not with each
// letter: channels by name, group and description, and agents by name, id, role and
// group, those too that nobody has written with yet. gone are retired agents, and
// lately the ids of the channels opened last, the newest first. there are the channels of
// other machines. stewards is the snapshot's part about them.
export function jumpIndex({ channels = [], agents = [], groups = [], gone = [], lately = [], there = [], stewards = {} }) {
  const opened = new Map(lately.map((id, at) => [id, at - lately.length]));
  const by = new Map(agents.map((agent) => [agent.agent_id, agent]));
  const roles = new Map();
  for (const { members = [] } of groups) for (const { agent_id: id, role } of members) if (id && role) roles.set(id, (roles.get(id) || new Set()).add(role));
  const retired = new Set(gone.map((agent) => agent.agent_id));
  const facts = (id) => [...(by.get(id)?.groups || []), ...(roles.get(id) || []), !by.has(id) && retired.has(id) && 'retired'].filter(Boolean).join(', ');
  const row = (place, channel, name, hint, more = '', id = '') => ({ place, channel, name, hint, id, of: { id: id || channel.id, name, groups: by.get(id)?.groups || [channel.group || ''] }, order: opened.get(channel.id) ?? (channel.version === undefined ? (/^(working|main_agent_idle|awaiting_)/.test(by.get(id)?.state?.status || '') && by.get(id).online ? 1 : 2) : 0), its: name.toLowerCase(), more: `${hint} ${more}`.toLowerCase() });
  const own = ownChannels(channels);
  // Keep the search terms intact. Disambiguate display names with the stable ID.
  const names = new Map([...gone, ...agents].map((agent) => [agent.agent_id, agent.title || agent.agent_id]));
  for (const channel of own) if (isDirect(channel) && directWith(channel.address)) names.set(directWith(channel.address), channel.name);
  const scope = { ...stewards, agents };
  const called = counted([...names].map(([id, name]) => stewardName(name, id, scope).toLowerCase()));
  const nameOf = (id, name) => {
    const short = stewardName(name, id, scope);
    return called.get(short.toLowerCase()) > 1 && short !== name ? `${short} · ${id.slice(0, 12)}` : short;
  };
  const withAgent = (place, agent, hint) => row(place, { id: directAddress(agent.agent_id), address: directAddress(agent.agent_id), kind: 'direct', name: agent.title || agent.agent_id, ...(agent.agent_id === stewards.steward_active && { steward: true }) }, nameOf(agent.agent_id, agent.title || agent.agent_id), hint, agent.title, agent.agent_id);
  // What is found has all its groups beside it, and needs no prefix.
  const direct = directChannels(own, { ...stewards, agents }).map((channel) => (channel.prefix ? { ...channel, prefix: undefined } : channel));
  const known = new Set(direct.map((channel) => directWith(channel.address)));
  return [
    ...own.filter((channel) => !isDirect(channel)).map((channel) => row(placeHint(channel) ? 1 : 0, channel, channel.name, [placeHint(channel), placeOf(channel)].filter(Boolean).join(' · '), channel.description)),
    ...direct.map((channel) => row(!by.has(directWith(channel.address)) && retired.has(directWith(channel.address)) ? 2 : 0, channel, channel.full ? nameOf(directWith(channel.address), channel.full) : channel.name, facts(directWith(channel.address)), channel.full, directWith(channel.address))),
    ...agents.filter((agent) => agent.agent_id && agent.title && !known.has(agent.agent_id)).map((agent) => withAgent(0, agent, facts(agent.agent_id))),
    ...channels.filter((channel) => channel.along).map((channel) => row(1, channel, isDirect(channel) ? channel.name.split(', ').join(' and ') : channel.name, [placeHint(channel), placeOf(channel)].filter(Boolean).join(' · '), channel.description)),
    ...there.map((channel) => row(1, channel, channel.name, [`on ${channel.machine}`, channel.kind !== 'main' && channel.group].filter(Boolean).join(' · '), channel.description)),
    ...gone.filter((agent) => agent.agent_id && !by.has(agent.agent_id) && !known.has(agent.agent_id)).map((agent) => withAgent(2, agent, 'retired')),
  ];
}

// jumpIn finds in it, the best match first. Of those that match as well come first what
// was opened lately, then the operator's channels, then agents not written with yet,
// those at work first. What the operator is not in follows, in the
// daemon's order. Retired agents are last, however well they match.
export function jumpIn(index, query) {
  const words = query.trim().toLowerCase().replace(/^[#@]/, '');
  if (!words) return [];
  const isId = (id) => id.startsWith(words) || (words.length > 3 && id.startsWith(`agt_${words}`));
  const found = [[], [], [], [], []];
  for (const row of index) {
    const rank = row.its === words ? 0 : row.its.startsWith(words) || (row.id && isId(row.id)) || (words.startsWith('ch_') && row.channel.id.startsWith(words)) ? 1
      : row.its.includes(words) ? 2 : row.more.includes(words) ? 3 : 4;
    if (rank < 4) found[row.place === 2 ? 4 : rank].push(row);
  }
  const out = [];
  for (const rows of found) {
    for (const place of [0, 1, 2]) {
      if (out.length >= JUMP_MAX) return out.slice(0, JUMP_MAX);
      const its = rows.filter((row) => row.place === place);
      out.push(...(place ? its : its.sort((a, b) => a.order - b.order || byNameAndPlace(a.of, b.of))));
    }
  }
  return out.slice(0, JUMP_MAX);
}

// firstChannel is what the bare tab opens: the one open last, or the first in
// the list that has posts.
export function firstChannel(channels, last = '') {
  if (channels.some((channel) => channel.id === last)) return last;
  const rows = channelTree(channels).flatMap(({ main, topics }) => [...(main ? [main] : []), ...topics]);
  return (rows.find((channel) => channel.last_seq > 0) || rows[0])?.id || '';
}

export const newest = (post) => Math.max(post.version || 0, post.state?.version || 0);

// takePosts puts posts that were read into the ones that are shown, by id, the
// older of two readings losing. `from` is the number that the shown posts begin
// at when there are older ones: a changed post from before that is left out, or
// it would stand next to posts that are not its neighbours. With again a reading of the
// same age wins too: what a filter found in a post changes without the post.
export function takePosts(shown, read, from = 0, again = false) {
  const byID = new Map(shown.map((post) => [post.id, post]));
  let changed = false;
  for (const post of read) {
    const have = byID.get(post.id);
    if (have ? newest(have) > newest(post) || (!again && newest(have) === newest(post)) : post.seq < from) continue;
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

// withOpen puts the post of the open thread among those of its channel when a filter keeps it
// out, at its place. Not where older or newer posts are still to be loaded in between: it
// would look as if there were none.
export function withOpen(posts, open, { older = false, newer = false } = {}) {
  if (!open?.seq || posts.some(({ id }) => id === open.id)) return posts;
  if ((older && !(open.seq > posts[0]?.seq)) || (newer && !(open.seq < posts.at(-1)?.seq))) return posts;
  const at = posts.findIndex(({ seq }) => seq > open.seq);
  return at < 0 ? [...posts, open] : [...posts.slice(0, at), open, ...posts.slice(at)];
}

// timeline is what a channel or a thread shows, in order: a line per day,
// posts, and runs of automatic notices folded into one line. A notice that
// names somebody or has a thread is not folded away. The day of `since` gets no
// line at the top.
// Only replies and direct messages share an author line. Each channel post starts its own thread.
export function timeline(posts, { now = Date.now(), since = '', fresh = null, groupByAuthor = true } = {}) {
  const first = firstNew(posts, fresh);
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
    if (post === first) {
      items.push({ kind: 'new', key: 'new' });
      above = null;
    }
    const last = items[items.length - 1];
    if (isNotice(post)) {
      if (last?.kind === 'notices') last.posts.push(post);
      else items.push({ kind: 'notices', key: `notices-${post.id}`, posts: [post] });
      above = null;
      continue;
    }
    const follows = !!above && above.copied?.copy === post.copied?.copy && writerOf(above).author === writerOf(post).author && above.from_machine === post.from_machine && !above.source && !post.source && !above.state
      && new Date(writerOf(post).created_at) - new Date(writerOf(above).created_at) < FOLLOWS_MS;
    // What the thread says stands on the line with the name.
    items.push({ kind: 'post', key: post.id, post, follows: follows && !isThread(post.state) });
    above = groupByAuthor ? post : null;
  }
  return items;
}

// noticeSources names what folded notices came from, each once.
// firstNew is the post that the line "New" stands above, of those after one
// number of the channel and up to another: somebody else's, and not a notice
// that is folded away.
export const firstNew = (posts, fresh) => (fresh ? posts.find((post) => post.seq > fresh.after && post.seq <= fresh.upTo
  && post.author !== OPERATOR && !post.deleted_at && !isNotice(post)) : undefined);
export const noticeSources = (posts) => [...new Set(posts.map((post) => calledHere(post.author, post.author_name) || post.source))].join(', ');

const escaped = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// mentionParts splits a text at the names that the post mentions. The daemon
// says which names those are, so that `@home` in a path is not one.
export function mentionParts(text, mentions = []) {
  const byName = new Map();
  for (const mention of mentions) {
    for (const name of [mention.name, mention.written, mention.id]) if (name) byName.set(name.toLowerCase(), mention);
  }
  // Stored spellings win over any alias introduced after this post.
  for (const mention of mentions) {
    const alias = aliasOf(mention.id);
    if (alias) for (const name of [alias.name, alias.full]) if (!byName.has(name.toLowerCase())) byName.set(name.toLowerCase(), mention);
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

// channelParts splits a text at the channels that the post names, as the daemon found them
// (agentwire/chat_links.go has the same rules for where a name begins and ends).
export function channelParts(text, channels = []) {
  if (!channels.length || !text.includes('#')) return [text];
  const byText = new Map(channels.map((link) => [link.text, link]));
  const names = [...byText.keys()].sort((a, b) => b.length - a.length).map(escaped).join('|');
  const parts = [];
  let at = 0;
  for (const match of text.matchAll(new RegExp(`(?<![\\p{L}\\p{N}\\p{M}_./@\`#\\\\&=?])#(${names})(?![\\p{L}\\p{N}\\p{M}_]|[-./@][\\p{L}\\p{N}_])`, 'giu'))) {
    const link = byText.get(match[1].toLowerCase());
    if (!link) continue;
    if (match.index > at) parts.push(text.slice(at, match.index));
    parts.push({ link, text: match[0] });
    at = match.index + match[0].length;
  }
  if (at < text.length) parts.push(text.slice(at));
  return parts;
}

// channelLabel is what the channel is called now, with its group if that was written too.
export function channelLabel(link, known = null) {
  const { group, name, kind } = known || link;
  return `#${link.text.includes('/') ? `${group || ''}/${kind === 'main' ? 'main' : name}` : name}`;
}

// freeChannels are those in no group, by name.
export const freeChannels = (channels = []) => channels.filter((channel) => channel.no_group).sort(byNameAndPlace);

// placeOf is where a channel is, in words, or '' for its group's main one: a channel in no
// group is not one whose group was deleted.
export const placeOf = (channel) => (channel.no_group ? 'in no group' : channel.group === channel.name ? '' : channel.group || '');
// pathOf is its name with the group's before it.
export const pathOf = (channel) => (placeOf(channel) ? `${channel.no_group ? '' : channel.group}/${channel.name}` : channel.name);

// AVATAR_LOOKS is how many colours an author's square can have (chat-tab.css).
export const AVATAR_LOOKS = 6;

// operatorName is what the operator calls themselves, '' for nothing: faces.js says it, from the
// snapshot.
let operatorName = () => '';
export const nameOperatorBy = (name) => { operatorName = name; };

// authorLook is an author's initials and colour, the same everywhere, for who has no picture (faces.js).
export function authorLook(id, name = '') {
  const own = id === OPERATOR;
  if (own && !operatorName()) return { initials: 'You', look: 'you' };
  const words = (own ? operatorName() : name).split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  const initials = (words.length > 1 ? words[0][0] + words[1][0] : (words[0] || '?').slice(0, 2)).toUpperCase();
  if (own) return { initials, look: 'you' };
  let hash = 0;
  for (const char of id || name) hash = (hash * 31 + char.codePointAt(0)) >>> 0;
  return { initials, look: String(hash % AVATAR_LOOKS) };
}

// youOf is the operator as the word for them, with the machine when they wrote from another one.
export const youOf = (post, you = 'You') => `${you}${post.from_machine ? `, from ${post.from_machine}` : ''}`;
// writerOf is a post as its writer has it: a copy (copied) belongs to who made it, and shows whose
// words it has and from when.
export const writerOf = (post) => (post.copied ? { ...post, copied: null, author: post.copied.author, author_name: post.copied.author_name, created_at: post.copied.written_at } : post);
// copiedBy is who made a copy.
export const foldedBy = ({ by, by_name: name }) => (by === OPERATOR ? operatorName() || 'you' : calledHere(by, name) || by);
export const copiedBy = (post) => (post.author === OPERATOR ? operatorName() || 'you' : calledHere(post.author, post.copied.by) || post.author);
// shortAuthor is who wrote a post that is only told of (is_copy, author_name): the daemon has
// said there already that it is a copy, and whose.
export const shortAuthor = (post, you) => (post.copied || post.is_copy ? (post.copied ? authorName(post) : post.author_name) : post.author === OPERATOR ? youOf(post, you) : authorName(post));
// A copy says so wherever its author is named.
export const authorName = (post) => (post.copied ? `${authorName(writerOf(post))}, copied here by ${copiedBy(post)}` : post.author === OPERATOR ? youOf(post, operatorName() || 'You') : calledHere(post.author, post.author_name) || post.author);

// These stand where a channel's id would. CHAT_LIST is the list alone, which is
// a page of its own in a narrow window; the bare tab opens a channel instead.
// CHAT_WAITING is every thread that waits for somebody. CHAT_STUCK is every agent that waits in
// its terminal (chat-tab-stuck-page.js). CHAT_SEARCH is a search: what
// it is for stands where a thread's id would (searchItem in chat-tab-search.js).
// CHAT_THREADS is the open or the done threads, and which stands there too (threadsItem in
// chat-tab-threads.js). CHAT_ELSEWHERE is a channel or a thread on a linked machine, by its
// address (placeThere in chat-tab-elsewhere.js).
export const CHAT_LIST = 'list';
export const CHAT_WAITING = 'waiting';
export const CHAT_STUCK = 'stuck';
export const CHAT_SEARCH = 'search';
export const CHAT_THREADS = 'threads';
export const CHAT_ELSEWHERE = 'elsewhere';
export const CHAT_PAGES = [CHAT_LIST, CHAT_WAITING, CHAT_STUCK, CHAT_THREADS, CHAT_SEARCH, CHAT_ELSEWHERE];

// chatLocation is the address of a channel, and of a thread beside it, by
// their ids: a rename breaks no link. filter is what the channel shows.
export function chatLocation(channel = '', thread = '', filter = '') {
  return { tab: 'chat', ...(channel ? { selection: channel, ...(thread ? { item: thread } : {}) } : {}), ...(filter ? { params: { filter } } : {}) };
}

// rowPlace is what to show for a row of the list, whose channel can be on another machine.
export const rowPlace = (id) => (id.startsWith('ch_') && id.includes('@') ? { page: CHAT_ELSEWHERE, item: id } : { channel: id });
export const locationOf = (id) => { const { channel, page, item } = rowPlace(id); return chatLocation(channel || page, item); };

// What the operator can do: write where nothing is archived and they are in, change the posts
// of their own, and delete any. An automatic notice is nobody's to change.
// canPickIn: what waits for the operator they can answer wherever it is, but for a
// direct message between two agents.
export const canPickIn = (channel) => !!channel && !channel.read_only && channel.along !== 'direct';
export const canWrite = (channel) => !!channel && !channel.read_only && !channel.along;
// wordsOf is what the author of a post can change: of an answer that was picked the
// line with the pick stays, and only the words under it are theirs.
export const wordsOf = (post) => (post.pick ? post.pick.words || '' : post.body);
export const canEdit = (post) => post.author === OPERATOR && !post.source && !post.copied && !post.deleted_at;
export const canDelete = (post) => !post.deleted_at;

// peopleOf is whom a post in a channel can name: the agents of its group.
export const peopleOf = (members = []) => members.filter((member) => member.agent_id && member.title)
  .map((member) => ({ id: member.agent_id, name: member.title, online: !!member.online, ...(member.groups ? { groups: member.groups } : {}), ...(member.note ? { note: member.note } : {}) }));

// latelyIn are those who wrote the posts or were named in them, the latest first.
export function latelyIn(posts) {
  const ids = [];
  for (const post of posts.filter(Boolean).sort((a, b) => b.seq - a.seq)) ids.push(post.author, ...(post.mentions || []).map(({ id }) => id));
  return [...new Set(ids)];
}

// nameQuery is the name that is being typed at the caret, of somebody (sign @) or of a
// channel (sign #), or the words for a task or a thread (sign [[), or null.
export function nameQuery(text, caret) {
  const before = text.slice(0, caret);
  const thing = /\[\[([^[\]\n]*)$/.exec(before);
  if (thing) return { sign: '[[', from: thing.index, query: thing[1] };
  const match = /(?:^|[^\p{L}\p{N}_@/])(@)([\p{L}\p{N}_-]*)$/u.exec(before) || /(?:^|[^\p{L}\p{N}\p{M}_./@`#\\&=?])(#)((?:\/|\/?[\p{L}\p{N}][\p{L}\p{N}\p{M}_/-]*)?)$/u.exec(before);
  return match ? { sign: match[1], from: caret - match[2].length - 1, query: match[2] } : null;
}

const EVERYBODY = { id: 'channel', name: 'channel', hint: 'everybody in the channel' };
// Words that choose whom a post wakes, wherever they stand in it (agentwire/chat_waking.go).
const SILENT = { id: 'silent', name: 'silent', hint: 'wakes nobody; they read it later' };
const ONLY = { id: 'only', name: 'only', hint: 'wakes only those you name' };
const WORDS = new Set([EVERYBODY, SILENT, ONLY]);
// A line of somebody else's words.
export const QUOTE = /^[ \t]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)*>/;

// wakingParts splits a text at these words, which are { waking } then. Where they don't count, as in
// code, a quote or a link, it isn't asked.
export function wakingParts(text, word = 'silent|only') {
  const parts = [];
  let at = 0;
  for (const match of text.matchAll(new RegExp(`(?<![\\p{L}\\p{N}_/.@\`])@(?:${word})(?![\\p{L}\\p{N}_]|[-./@][\\p{L}\\p{N}_])`, 'giu'))) {
    if (match.index > at) parts.push(text.slice(at, match.index));
    parts.push({ waking: match[0] });
    at = match.index + match[0].length;
  }
  if (at < text.length) parts.push(text.slice(at));
  return parts;
}
// So many are in the list; it scrolls.
const NAME_ROWS = 50;
// So many of those who are not in the channel, before anything is typed.
const AWAY_ROWS = 3;
// Names that mean somebody else in a post, or that it cannot be written with. One that begins
// with a name of the operator would be theirs (chatNames.find in daemon/chat/chat_mentions.go).
const beginsWith = (names) => new RegExp(`^(?:${names})(?![\\p{L}\\p{N}_]|[-./@][\\p{L}\\p{N}_])`, 'iu');
const notWritten = (name, operator) => /^channel$/i.test(name) || !/^\p{L}/u.test(name)
  || beginsWith(`operator|silent|only${operator && `|${escaped(operator)}`}`).test(name);

// nameFit is how well a name fits what was typed: 0 it is it, 1 it begins with it, 2 a
// later word of it does, 3 it is in it, -1 not at all.
function nameFit(name, typed) {
  const own = name.toLowerCase();
  if (own === typed) return 0;
  if (own.startsWith(typed)) return 1;
  if (own.split(/[^\p{L}\p{N}]+/u).some((word) => word.startsWith(typed))) return 2;
  return own.includes(typed) ? 3 : -1;
}

function personFit({ id, name, full = '', role = '' }, typed) {
  const fits = [name, full].filter(Boolean).map((one) => nameFit(one, typed)).filter((one) => one >= 0);
  const fit = fits.length ? Math.min(...fits) : -1;
  if (fit >= 0 || typed.length < 2) return fit;
  if (role && nameFit(role, typed) >= 0) return 4;
  return id.startsWith('agt_') && (id.startsWith(typed) || id.startsWith(`agt_${typed}`)) ? 5 : -1;
}

const ranked = (rows, order) => rows.filter(({ fit }) => fit >= 0).sort((a, b) => a.fit - b.fit || order(a.of, b.of)).map(({ of }) => of);

// fitting are the people whose name, role or id fits what was typed, those it fits best
// first, and among equals in the order (people-order.js).
export const fitting = (people, typed, order) => ranked(people.map((of) => ({ of, fit: personFit(of, typed.toLowerCase()) })), order);

// writtenThere: the name of somebody on another machine works in a post there when it is one word
// and ends as the id does. A machine that has no label here has another name in the two.
const writtenThere = ({ id, name }) => !id.includes('@') || (name.endsWith(id.slice(id.indexOf('@'))) && !/\s/.test(name));

// mentionChoices are the people that fit what was typed, in the order of peopleOrder:
// lately are who wrote here or was named, and group is that of the channel. steady keeps
// an open list as it is (useSteady). operator is the operator's name for themselves.
// An agent goes by its id when another one has its name too, or the name cannot be used
// (writtenThere). everybody offers @channel, waking the words that choose whom a post wakes, and
// direct leaves out @only.
// Those who are not in the channel (away) come after all others, and few until one types.
// The Steward goes by its short name, and is found by its whole one too (full).
export function mentionChoices(all, query = '', lately = [], { group = '', steady = (rows) => rows, operator = '', everybody = true, waking = false, direct = false } = {}) {
  const typed = query.toLowerCase();
  all = all.map((person) => {
    const alias = aliasOf(person.id);
    if (!alias || person.whole) return person;
    if (alias.duplicate) return { ...person, name: alias.name, full: alias.full, explicit: true, hint: person.id };
    return alias.whole ? person : { ...person, name: alias.name, full: alias.full };
  });
  const people = all.filter(({ away }) => !away);
  const count = new Map();
  for (const { name } of people) count.set(name.toLowerCase(), (count.get(name.toLowerCase()) || 0) + 1);
  const order = peopleOrder({ lately, group });
  const others = all.filter(({ away }) => away);
  const elsewhere = new Map(count);
  for (const { name } of others) elsewhere.set(name.toLowerCase(), (elsewhere.get(name.toLowerCase()) || 0) + 1);
  const rank = (those, part) => steady(fitting(those, typed, order), part);
  // Everybody comes after all that fit as well, also after those who were read later: Enter takes the first.
  const here = rank(people, 'here');
  for (const word of [everybody && EVERYBODY, waking && SILENT, waking && !direct && ONLY].filter(Boolean)) {
    const fit = personFit(word, typed);
    if (fit >= 0) here.splice(here.findLastIndex((person) => personFit(person, typed) <= fit) + 1, 0, word);
  }
  return [...here.slice(0, NAME_ROWS), ...rank(others, 'away').slice(0, typed ? NAME_ROWS : AWAY_ROWS)]
    .map((person) => {
      const shared = !WORDS.has(person) && ((person.away ? elsewhere : count).get(person.name.toLowerCase()) > 1 || !writtenThere(person) || notWritten(person.name, operator));
      return { ...person, text: `@${shared || person.explicit ? person.id : person.name}`, hint: person.hint || (shared ? person.id : '') };
    });
}

// channelChoices are the channels that fit what was typed, those of the group first among
// equals. One of another group is written with its group. A number is that of a PR.
export function channelChoices(channels, group = '', query = '') {
  if (/^\p{N}+$/u.test(query)) return [];
  const typed = query.toLowerCase();
  const own = channels.filter((channel) => group && channel.group === group && !channel.archived_at);
  const alone = (name) => own.filter((channel) => channel.name.toLowerCase() === name.toLowerCase()).length === 1 && !/^\p{N}+$/u.test(name);
  const full = (channel) => `${channel.group || ''}/${channel.kind === 'main' ? 'main' : channel.name}`;
  const fit = (channel) => (typed.includes('/') ? nameFit(full(channel), typed) : nameFit(channel.name, typed));
  return ranked(channels.filter((channel) => !isDirect(channel) && (channel.group || channel.no_group) && !channel.archived_at && !channel.group_deleted && !channel.read_only).map((of) => ({ of, fit: fit(of) })),
    (a, b) => (b.group === group) - (a.group === group) || (a.group || '').localeCompare(b.group || '') || (b.kind === 'main') - (a.kind === 'main') || byNameAndPlace(a, b)).slice(0, NAME_ROWS)
    .map((channel) => ({ id: channel.id, name: channel.name, full: full(channel), private: !!channel.private, hint: channel.group === group || channel.kind === 'main' ? '' : channel.no_group ? 'in no group' : channel.group,
      text: `#${channel.group === group && alone(channel.name) ? channel.name : full(channel)}` }));
}

// nameIsWhole says that what stands there already is the text of a choice, or of the first one its id, a
// channel's name with the group, or its name when no other one has it. On a phone Enter starts a line then.
export function nameIsWhole(choices, query) {
  const typed = query.toLowerCase();
  if (!typed || !choices.length) return false;
  const [{ id, full = '' }] = choices;
  if (choices.some((choice) => choice.text.slice(1).toLowerCase() === typed)) return true;
  return [id, full].some((one) => one.toLowerCase() === typed) || (choices[0].name.toLowerCase() === typed && choices[1]?.name.toLowerCase() !== typed);
}

// putMention writes the chosen name where it was being typed.
export function putMention(text, caret, { from }, choice) {
  const rest = text.slice(caret);
  const written = `${choice.text}${/^\s/.test(rest) ? '' : ' '}`;
  return { text: text.slice(0, from) + written + rest, caret: from + written.length };
}

// postTitle is a post in one line, for a list of threads.
// plainLine is a line without the marks of its Markdown.
const plainLine = (one) => one.replace(/^(\s*(#+|[>*+-])\s+)+/, '').replace(/^\s*```.*/, '').replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/[*`~]+/g, '').trim();
export function postTitle(body = '') {
  const line = withoutSpoilers(body).split('\n').map(plainLine).find(Boolean) || '';
  return line.length > 160 ? `${line.slice(0, 159).trimEnd()}…` : line;
}

// postNotes says what a message that agents sent each other was besides its text.
export const postNotes = (post) => [
  post.also_to?.length && `also to ${post.also_to.map(({ name }) => name).join(', ')}`,
  post.earlier_generation && 'to an earlier generation',
  post.cut && 'cut here: the mailbox has the whole message',
].filter(Boolean).join(' · ');

// postLine is a post in one line, whatever it is made of: the name of its thread, if that has one.
export const postLine = (post) => (post.deleted_at ? 'This post was deleted.' : post.state?.name || post.title || postTitle(post.body || '') || (post.files || []).map((file) => file.filename).join(', ') || (post.task_for ? 'Read the thread: it is your task.' : ''));

// asYou is a line of a post for the operator's own screen: their mention is "@you", or the name
// they gave themselves, and the Steward's its short name. What is edited, copied or given to an
// agent keeps what was written.
export const asYou = (text, mentions) => (mentions?.some(({ id }) => id === OPERATOR || aliasOf(id) || agentNames()?.has(id))
  ? mentionParts(text, mentions).map((part) => (typeof part === 'string' ? part : part.mention.id === OPERATOR ? `@${operatorName() || 'you'}` : mentionText(part))).join('') : text);
// mentionText is how a part of mentionParts shows an agent.
export const mentionText = ({ mention, text }) => `@${calledHere(mention.id, text.slice(1))}`;
export const shownLine = (post) => asYou(postLine(post), post.mentions);

// startNote is how the start of an agent went, '' for one that is there.
export const startNote = (start) => ({ starting: 'starting…', failed: `couldn't be started: ${start?.why}` }[start?.state] || '');

// postShort is a post in a few lines of text, the name of its thread, and what else it has.
export function postShort(post) {
  const files = post.deleted_at ? [] : post.files || []; // no names, so covered ones count too
  const pictures = files.filter((file) => file.previewable && !file.video && !file.audio).length;
  const other = files.length - pictures;
  const text = post.deleted_at ? 'This post was deleted.' : [post.title, ...withoutSpoilers(post.body || '').slice(0, 4000).split('\n').map(plainLine)].filter(Boolean).slice(0, 4).join('\n');
  return { name: (!post.deleted_at && post.state?.name) || '', text: text.length > 600 ? `${text.slice(0, 599).trimEnd()}…` : text, more: [pictures && `🖼 ${pictures} picture${pictures > 1 ? 's' : ''}`, other && `📎 ${other} file${other > 1 ? 's' : ''}`].filter(Boolean).join(' · ') };
}

// waitedFor is how long ago something was, in one unit.
export function waitedFor(iso, now = Date.now()) {
  const minutes = Math.max(0, Math.floor((now - new Date(iso)) / 60000));
  if (minutes < 1) return 'just now';
  if (minutes < 60) return `${minutes} min`;
  if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} h`;
  return `${Math.floor(minutes / 1440)} days`;
}
