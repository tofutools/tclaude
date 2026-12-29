// chat-tab-state.js -- what the Chat tab has loaded and what is open in it: the
// channel list, one channel, and a thread beside it.
//
// There is one way in which news arrives, with and without a live connection:
// a channel's version is higher than the one that was read, so what changed is
// read. The live connection brings the versions at once; without it they come
// with the channel list, which is then asked for every POLL_MS.

import { batch, computed, effect, signal, untracked } from '@preact/signals';
import { createFeed } from './chat-tab-feed.js';
import { createChatSearch } from './chat-tab-search.js';
import { NO_MUTES } from './chat-tab-mute.js';
import { filterItem, filterParams, readFilter, rememberedOf } from './chat-tab-filter.js';
import { createThreadPRs } from './chat-tab-prs.js';
import { createRefs } from './chat-tab-refs.js';
import { createElsewhere } from './chat-tab-elsewhere.js';
import { createMachines } from './chat-tab-machines.js';
import { DIRECT_FIRST, keepMore, MORE, PAIRS_FIRST } from './chat-tab-pages.js';
import { createWaitingThere } from './chat-tab-there.js';
import { createThreadList } from './chat-tab-threads.js';
import { CHAT_ELSEWHERE, CHAT_LIST, CHAT_PAGES, CHAT_SEARCH, CHAT_THREADS, CHAT_WAITING, chatLocation, directWith, firstChannel, firstNew, ownChannels } from './chat-tab-model.js';

export const POLL_MS = 2000;
export const NARROW = '(max-width: 1050px)';

export function createChatState({ api, live, timers = globalThis, remember = { get: () => '', set: () => {} }, announce = () => {}, home = false, closedIn = { get: () => '', set: () => {} }, now = Date.now, prefs = null, merged = null }) {
  // mutes are the groups and threads that are muted themselves (chat-tab-mute.js).
  const list = signal({ phase: 'loading', error: null, channels: [], mutes: NO_MUTES });
  const open = signal({ channel: '', thread: '' });
  const channelFeed = signal(null);
  const threadFeed = signal(null);
  const waiting = signal({ phase: 'loading', error: null, rows: [], more: false });
  // along is whether the list has what the operator is not in too. It starts off
  // with every load of the page.
  const along = signal(false);
  // One of CHAT_PAGES, when no channel is open. With home the list is a
  // screen of its own, the one that the bare tab shows (a phone).
  const page = signal(home ? CHAT_LIST : '');
  const search = createChatSearch({ api });
  const threads = createThreadList({ api, along: () => along.peek() });
  // The pages that show one of several things, which their address has too.
  const machines = createMachines({ api, now, ...(prefs ? { prefs } : {}) });
  const elsewhere = createElsewhere({ api, now, closedIn, covered: () => narrow.peek(), onSent: (answer) => machines.seePosts(answer.channel_id, [answer.seq]) });
  const waitingThere = createWaitingThere({ api, now });
  // merged is what waits on the operator's other machines (chat-tab-waiting-merged.js).
  const kept = { [CHAT_SEARCH]: search, [CHAT_THREADS]: threads, [CHAT_ELSEWHERE]: elsewhere, ...(merged ? { [CHAT_WAITING]: merged } : {}) };
  // focus is the post that a hit opened: { post, seq }. via is the page that
  // what is open came from, a search or the threads: { page, item, thread }.
  const focus = signal(null);
  const via = signal(null);
  // filter is what the open channel shows (chat-tab-filter.js), and filtering whether its
  // row is open. closedIn remembers which done threads are hidden in each channel.
  const filter = signal('');
  const filtering = signal(false);
  // searching: the row of the search stays in this channel, although it is switched off.
  const searching = signal(false);
  // Up to where the open channel was read when it was opened. null: the list, which says
  // it, is not there yet.
  let newAfter = null;
  // Days count from when the channel is loaded, so that all its pages are of one filter.
  const readChannel = (channel, item, loaded = now()) => async (part) => {
    if (readFilter(item).mine && newAfter === null) await loadList();
    return api.history(channel, part, filterParams(item, newAfter, loaded));
  };
  // A post of the operator's own stays when it does not fit, but not a done one when those
  // are hidden.
  const channelFeedOf = (channel, item, at = 0) => createFeed(readChannel(channel, item), { at, ownNow: async (id) => {
    const { first } = await api.thread(id, {});
    return first && !(readFilter(item).open && first.state?.done) ? first : null;
  } });
  const versions = new Map();
  const refs = createRefs({ load: (ids) => api.refs(ids), timers });
  const prs = createThreadPRs({ load: (ids) => api.threadPRs(ids), here: () => shown.peek() && here(), timers });
  const shown = signal(false);
  // How many times somebody opened a channel. Closing a thread is none.
  const opens = signal(0);
  // The channel that the operator went to last, { channel }, and not the page by itself.
  const picked = signal(null);
  const told = new Map(); // what the daemon was told is read: a channel's number, a thread's newest answer
  const held = new Set(); // the channel or thread with a post marked unread, while it is open
  let here = () => true; // whether the operator is at the page (chat-tab-presence.js)
  let telling = false;
  let stale = false; // the tab was out of view, and the list was not read since
  // fresh is what was new when the channel was opened, or when the tab came back
  // into view, or what came while nobody was at the page: the posts after one number
  // and up to another. null: not known yet.
  const fresh = signal(null);
  const threadFresh = signal(null); // the same for the thread that is open
  let wasCovered = false;
  let stopReading = null;
  let timer = null;
  let reading = null;
  let past = []; // the channels that were open before, the last one at the end
  let readAgain = false;

  const feeds = () => [channelFeed.peek(), threadFeed.peek()].filter(Boolean);
  const versionNow = () => versions.get(open.peek().channel) || 0;

  const takeVersions = (entries) => {
    for (const [id, version] of entries) if (version > (versions.get(id) || 0)) versions.set(id, version);
    for (const feed of feeds()) if (feed.needsSync(versionNow())) void feed.sync(versionNow());
  };

  // In a narrow window a thread covers the channel (chat-tab.css, NARROW).
  const narrow = signal(false);
  const covered = () => !!open.value.thread && narrow.value;
  // readTo is the last number of the open channel before what a filter hides of the new
  // ones, which is not read. undefined: it hides none, or another channel is open.
  const readTo = (channel = open.peek().channel) => {
    if (!filter.peek() || idOf(channel) !== open.peek().channel) return undefined;
    const counts = channelFeed.peek()?.view.peek().filter;
    if (!counts) return list.peek().channels.find((entry) => entry.id === open.peek().channel)?.read_seq;
    return counts.hidden_new > 0 && counts.hidden_new_from ? counts.hidden_new_from - 1 : undefined;
  };
  // toTell is the next thing that is open, in view, and not told as read yet: the
  // channel, up to its newest post, and the thread beside it. A daemon that
  // keeps no such marks gives a channel no read_seq.
  const toTell = () => {
    const { channel, thread } = open.peek();
    const row = list.peek().channels.find((entry) => entry.id === channel);
    if (!shown.peek() || row?.read_seq === undefined) return null;
    const feed = channelFeed.peek();
    const upTo = readTo() ?? Infinity;
    // Old posts that a hit opened are not everything up to the newest.
    const seq = held.has(channel) || untracked(covered) || !feed || feed.view.peek().newer || feed.needsSync(versionNow()) ? 0 : Math.min(upTo, feed.view.peek().channel?.last_seq || 0);
    if (seq > Math.max(row.read_seq, told.get(channel) || 0)) return { of: channel, upTo: seq, what: { channel, seq } };
    const post = thread && threadFeed.peek()?.view.peek().posts.at(-1)?.id;
    return post && !held.has(thread) && told.get(thread) !== post ? { of: thread, upTo: post, what: { post } } : null;
  };
  // cameSince: something new is there that the line which is there (old) does not stand
  // above, and nobody was at the page. A post marked unread (of) keeps its line.
  const cameSince = (of, old, now, posts) => {
    if (telling || held.has(of) || here()) return false;
    const first = firstNew(posts, now);
    return !!first && first !== firstNew(posts, old);
  };
  // noteNewAnswers does it for the open thread. The daemon says how far it was read
  // when there is an answer in it for the operator.
  const noteNewAnswers = () => {
    const { channel, thread } = open.peek();
    const row = list.peek().channels.find((entry) => entry.id === channel);
    const view = threadFeed.peek()?.view.peek();
    if (!thread || !shown.peek() || row?.read_seq === undefined || view?.phase !== 'ready') return;
    const news = row.unread?.threads?.[thread] || row.unread?.quiet?.[thread];
    // In what is muted nothing is counted: the thread itself says then what was read.
    const after = news ? news.read_seq : row.mute || list.peek().mutes?.threads.some((one) => one.thread === thread) ? view.read : undefined;
    const now = after !== undefined ? { after, upTo: row.last_seq } : { after: 0, upTo: 0 };
    if (!threadFresh.peek() || cameSince(thread, threadFresh.peek(), now, view.posts)) threadFresh.value = now;
  };
  // noteNew keeps what is new, before that is told as read. A channel that a
  // thread covered keeps its line after that, unless more has come.
  const noteNew = () => {
    noteNewAnswers();
    const row = list.peek().channels.find((entry) => entry.id === open.peek().channel);
    const view = channelFeed.peek()?.view.peek();
    if (!shown.peek() || row?.read_seq === undefined || view?.phase !== 'ready') return;
    if (view.newer) return;
    if (untracked(covered)) { wasCovered = true; return; }
    const after = Math.max(row.read_seq, told.get(row.id) || 0);
    // Notices that name nobody raise the numbers, and are not new. In what is muted
    // nothing is counted, nor in a direct message that was closed until now, and the line is there all the same.
    const nothing = !row.mute && !row.closed && !row.unread?.posts && view.channel.last_seq <= row.last_seq;
    const now = { after, upTo: nothing ? after : Math.max(row.last_seq, view.channel.last_seq) };
    if (fresh.peek() === null || (wasCovered && firstNew(view.posts, now)) || cameSince(row.id, fresh.peek(), now, view.posts)) fresh.value = now;
    wasCovered = false;
  };
  // takeRead puts a channel's row, as it is after reading, into the list.
  const takeRead = (row) => {
    list.value = { ...list.peek(), channels: list.peek().channels.map((entry) => (entry.id === row.id && row.last_seq >= entry.last_seq && row.version >= entry.version ? row : entry)) };
    recount();
  };
  // recount asks again how much that is new a filter hides, when more or less of the
  // channel is read than before: that raises no version.
  let counted = { id: '', read: '' };
  const recount = () => {
    const row = list.peek().channels.find((entry) => entry.id === open.peek().channel);
    if (!row) return;
    const now = { id: row.id, read: JSON.stringify([row.read_seq, row.unread]) };
    const feed = channelFeed.peek();
    if (counted.id === now.id && counted.read !== now.read && feed?.view.peek().filter?.hidden_new > 0) void feed.reread();
    counted = now;
  };
  // seeThere notes what was seen on another machine, which doesn't keep it: the channel, up to
  // its newest post, or the answers in a thread by itself or over it.
  const seeThere = () => {
    if (!shown.peek() || page.peek() !== CHAT_ELSEWHERE || !here()) return;
    const channel = elsewhere.channel.feed.peek()?.view.peek();
    const thread = elsewhere.thread.feed.peek()?.view.peek();
    // With a filter, what doesn't fit was not seen. Threads that are done and hidden count as seen.
    const filter = elsewhere.filter.peek();
    if (channel?.phase !== 'ready' || channel.newer || (thread && narrow.peek())) { /* not in view */ }
    else if (filter !== rememberedOf(filter)) machines.seePosts(channel.channel.id, channel.posts.map(({ seq }) => seq));
    else machines.see(channel.channel.id, Math.max(channel.channel.last_seq || 0, ...channel.posts.map(({ seq }) => seq)));
    const answers = thread?.phase === 'ready' ? [thread.first, ...thread.posts].filter(Boolean) : [];
    if (answers.length) machines.seePosts(thread.channel.id, answers.map(({ seq }) => seq));
    const inView = [...(channel?.phase === 'ready' && !(thread && narrow.peek()) ? channel.posts : []), ...answers];
    const of = answers.length ? thread.channel.id : channel?.channel?.id;
    if (inView.length) void machines.showed(of, [...new Set(inView.map(({ id }) => id))]);
  };
  // What fails is told again with the next tick.
  const tellRead = async () => {
    if (stale) return;
    noteNew();
    if (telling || !here()) return;
    telling = true;
    try {
      for (let next = toTell(); next && here(); next = toTell()) {
        const channel = await api.read(next.what);
        told.set(next.of, next.upTo);
        takeRead(channel);
      }
    } catch { /* told again later */ } finally {
      telling = false;
    }
  };

  // readWaiting reads the threads that wait, while they are shown. Always, with
  // the list: archiving a group changes them and raises no version.
  const readWaiting = async () => {
    if (page.peek() === CHAT_THREADS) { await threads.check(); return; }
    if (page.peek() !== CHAT_WAITING) return;
    try {
      const { there, ...rest } = await api.waiting();
      waitingThere.take(there);
      waiting.value = { phase: 'ready', error: null, ...rest };
      if (shown.peek() && page.peek() === CHAT_WAITING) waitingThere.tick();
    } catch (error) {
      waiting.value = { ...waiting.peek(), error, phase: waiting.peek().phase === 'ready' ? 'ready' : 'error' };
    }
  };

  // noteLeft reads the open channel again when it went from the list: it was left
  // in another window.
  const noteLeft = () => {
    const { channel } = open.peek();
    const feed = channelFeed.peek();
    const has = feed?.view.peek().channel;
    if (has?.id === channel && has.version && !has.along && !has.read_only && !list.peek().channels.some((entry) => entry.id === channel)) void feed.reread();
  };
  // How many direct messages are asked for, the operator's own and those between agents.
  let directs = DIRECT_FIRST;
  let pairs = PAIRS_FIRST;
  const isPair = (channel) => channel.along === 'direct';
  const without = (rows, has) => rows.filter(({ id }) => !has.some((one) => one.id === id));
  const laterIn = (mutes) => (mutes?.threads || []).filter(({ until }) => until).map(({ thread }) => thread).join(' ');
  const readList = async () => {
    try {
      let mutes = NO_MUTES;
      let totals = {};
      const { channel: now } = open.peek();
      const read = await api.channels(along.peek(), ({ totals: has, ...rest }) => { mutes = rest; totals = has || {}; }, { direct: directs, open: now });
      const before = along.peek() ? list.peek().channels.filter(isPair) : [];
      // Behind the page is an older one, because it is open.
      const page = read.filter(isPair).slice(0, PAIRS_FIRST);
      const opened = read.filter(isPair).slice(PAIRS_FIRST);
      let kept = keepMore(page, before, pairs);
      pairs = Math.max(PAIRS_FIRST, kept.length);
      kept = [...kept.map((row) => opened.find(({ id }) => id === row.id) || row), ...without(opened, kept)];
      const channels = along.peek() ? [...read.filter((channel) => !isPair(channel)), ...kept] : ownChannels(read);
      const mutedNow = laterIn(mutes);
      const changed = mutedNow !== laterIn(list.peek().mutes);
      list.value = { phase: 'ready', error: null, channels, mutes, along: along.peek(), totals };
      stale = false;
      newAfter ??= channels.find((entry) => entry.id === idOf(open.peek().channel))?.read_seq ?? null;
      recount();
      takeVersions(channels.map((channel) => [channel.id, channel.version]));
      if (shown.peek()) settle();
      noteOpened();
      noteLeft();
      // No post changed by it: the filter that hides them is applied again.
      if (changed && readFilter(filter.peek()).later) void channelFeed.peek()?.reread();
      void tellRead();
    } catch (error) {
      list.value = { ...list.peek(), error, phase: list.peek().phase === 'ready' ? 'ready' : 'error' };
    }
  };

  // loadList reads the list; asked again meanwhile, it reads once more after.
  const loadList = () => {
    if (reading) { readAgain = true; return reading; }
    reading = (async () => {
      do { readAgain = false; await Promise.all([readList(), readWaiting()]); } while (readAgain);
    })().finally(() => { reading = null; });
    return reading;
  };

  const moreDirect = () => { directs += MORE; return loadList(); };
  // morePairs asks for those after the last one, not counting an older one that is open.
  const morePairs = async (again = true) => {
    const last = list.peek().channels.filter(isPair).slice(0, pairs).at(-1);
    if (!last) return;
    const { rows, total } = await api.morePairs(last.id);
    if (!along.peek()) return;
    const { channels, totals } = list.peek();
    const shown = channels.filter(isPair);
    // The list was read meanwhile, and it isn't the last one any more.
    if (shown.slice(0, pairs).at(-1)?.id !== last.id) { if (again) await morePairs(false); return; }
    const next = [...shown.slice(0, pairs), ...without(rows, shown.slice(0, pairs))];
    pairs = next.length;
    list.value = { ...list.peek(), channels: [...channels.filter((channel) => !isPair(channel)), ...next, ...without(shown, next)], totals: { ...totals, pairs: total } };
  };

  // idOf is a channel's id, also for a direct message that is named by whom it is
  // with. One without a first post has no other name.
  const idOf = (channel) => (directWith(channel) && list.peek().channels.find((entry) => entry.address === channel)?.id) || channel;
  // rename gives the open direct message its channel's id, once it has one. The
  // same posts stay open: only the name of what is open changes.
  const rename = () => {
    const { channel, thread } = open.peek();
    if (!directWith(channel)) return;
    const loaded = channelFeed.peek()?.view.peek().channel?.id;
    const id = list.peek().channels.some((entry) => entry.id === loaded) ? loaded : idOf(channel);
    if (id === channel) return;
    // In one that was empty, whatever is there came while it was open.
    if (shown.peek() && !channelFeed.peek()?.view.peek().channel?.version) fresh.value ??= { after: 0, upTo: 0 };
    open.value = { channel: id, thread };
    remember.set(id);
    announce(chatLocation(id, thread, filter.peek()), true);
    for (const feed of feeds()) if (feed.needsSync(versionNow())) void feed.sync(versionNow());
  };
  // settle opens a channel when none is, which corrects the address.
  // noteOpened tells the daemon of a direct message that was opened: it is in the list again
  // when it was closed. Once each time, as another window can close it meanwhile.
  let noted = '';
  const noteOpened = () => {
    const row = list.peek().channels.find((entry) => entry.id === open.peek().channel);
    if (!row || row.id === noted || row.along || !directWith(row.address)) return;
    noted = row.id;
    void api.openDirect?.(row.id).then(() => { if (row.closed) void loadList(); }).catch(() => {});
  };
  const settle = () => {
    rename();
    if (open.peek().channel || page.peek()) return;
    const first = firstChannel(ownChannels(list.peek().channels).filter(({ closed }) => !closed), remember.get());
    if (first) show({ channel: first }, { correction: true });
  };

  // show opens a channel, and a thread beside it; or a page in their place. at is a
  // post to open it at, { post, seq }: in the thread, or else in the channel. item is what
  // a page of kept shows, and again reads that anew. closing: it only closes the thread.
  function show({ channel: named = '', thread = '', page: next = '', item = '', again = false, at = null, filter: wished = null, closing = false }, { correction = false, silent = false, chosen = !correction && !silent } = {}) {
    const channel = idOf(named);
    const before = open.peek();
    // An address can have anything, such as 1000 days.
    const asked = wished === null ? null : filterItem(readFilter(wished));
    const same = before.channel === channel && before.thread === thread && page.peek() === next;
    if (channel && !closing && !(silent && before.channel === channel)) opens.value += 1;
    if (channel && chosen && !closing) picked.value = { channel };
    if (same && channel && asked !== null && asked !== filter.peek()) { setFilter(asked, { silent }); return; }
    if (same && thread && at) {
      // The thread is open already: it goes to that answer.
      threadFeed.peek()?.close();
      batch(() => { focus.value = at; threadFeed.value = createFeed((part) => api.thread(thread, part), { at: at.seq }); });
      void threadFeed.peek().sync(versionNow());
      return;
    }
    if (same && (!kept[next] || item === kept[next].item.peek())) {
      if (again) kept[next]?.open(item, true);
      return;
    }
    const from = [CHAT_SEARCH, CHAT_THREADS].includes(page.peek()) && !next ? { page: page.peek(), item: kept[page.peek()].item.peek(), thread } : null;
    const left = threadFeed.peek()?.view.peek().first;
    if (left?.state) threads.note(left.id, !!left.state.done);
    for (const [name, one] of Object.entries(kept)) if (name !== next) one.stop();
    kept[next]?.open(item, again);
    batch(() => {
      page.value = next;
      if (before.channel !== channel) via.value = from;
      if (before.channel !== channel || before.thread !== thread) focus.value = at;
      open.value = { channel, thread };
      if (before.channel !== channel) {
        told.delete(before.channel);
        held.delete(before.channel);
        fresh.value = null;
        wasCovered = false;
        channelFeed.peek()?.close();
        // A post that a hit opened may not fit: then all is shown.
        const remembered = at && !thread ? '' : closedIn.get(channel);
        filter.value = channel ? asked ?? remembered : '';
        filtering.value = false;
        searching.value = false;
        newAfter = list.peek().channels.find((entry) => entry.id === channel)?.read_seq ?? null;
        channelFeed.value = channel ? channelFeedOf(channel, filter.peek(), thread ? 0 : at?.seq) : null;
      }
      if (before.channel !== channel || before.thread !== thread) {
        told.delete(before.thread);
        held.delete(before.thread);
        threadFresh.value = null;
        threadFeed.peek()?.close();
        // It opens at the first new answer, however many there are after it.
        const unread = list.peek().channels.find((entry) => entry.id === channel)?.unread;
        const news = unread?.threads?.[thread] || unread?.quiet?.[thread];
        threadFeed.value = thread ? createFeed((part) => api.thread(thread, part), { at: at?.seq || (news && news.read_seq + 1) }) : null;
      }
    });
    if (channel) remember.set(channel);
    if (before.channel !== channel) {
      if (before.channel) past = [...past.filter((id) => id !== before.channel), before.channel];
      noted = '';
      noteOpened();
      // An old one that was found isn't in the list, which has only so many.
      if (list.peek().phase === 'ready' && channel && !list.peek().channels.some(({ id, address }) => id === channel || address === channel)) void loadList();
    }
    for (const feed of feeds()) if (feed.needsSync()) void feed.sync(versionNow());
    if (!silent) announce(chatLocation(channel || next, thread || item, filter.peek()), correction);
    else if (channel && filter.peek() !== (wished || '')) announce(chatLocation(channel, thread, filter.peek()), true);
    if (next === CHAT_WAITING) void loadList();
    if (next === CHAT_ELSEWHERE && shown.peek()) elsewhere.tick();
  }

  // setFilter shows other posts of the open channel. It is no step for Back.
  function setFilter(item, { silent = false } = {}) {
    const { channel, thread } = open.peek();
    if (!channel || item === filter.peek()) return;
    // Only what the operator does to that one choice is remembered, and not what a link has.
    const kept = rememberedOf(item);
    if (!silent && kept !== rememberedOf(filter.peek())) closedIn.set(channel, kept);
    channelFeed.peek()?.close();
    batch(() => {
      filter.value = item;
      channelFeed.value = channelFeedOf(channel, item);
    });
    void channelFeed.peek().sync(versionNow());
    if (!silent) announce(chatLocation(channel, thread, item), true);
  }

  // tick asks for the list while nothing else brings news, and tries again
  // what failed.
  const tick = () => {
    timer = timers.setTimeout(tick, POLL_MS);
    if (!live.isOpen() || list.peek().error || (page.peek() === CHAT_WAITING && waiting.peek().error) || (page.peek() === CHAT_THREADS && threads.view.peek().error)) void loadList();
    for (const feed of feeds()) if (feed.needsSync(versionNow())) void feed.sync(versionNow());
    if (page.peek() === CHAT_ELSEWHERE) elsewhere.tick();
    if (page.peek() === CHAT_WAITING) { waitingThere.tick(); merged?.tick(); }
    machines.tick();
    seeThere();
    void tellRead();
  };

  return {
    list,
    open,
    page,
    shown,
    along,
    moreDirect,
    morePairs: () => morePairs(),
    // setAlong shows or hides what the operator is not in, at once, and closes it
    // when it is hidden.
    setAlong(on) {
      along.value = on;
      pairs = PAIRS_FIRST;
      if (!on) {
        const { channel } = open.peek();
        if (list.peek().channels.some((entry) => entry.id === channel && entry.along)) show({ page: CHAT_LIST });
        list.value = { ...list.peek(), along: false, channels: ownChannels(list.peek().channels) };
      }
      if (page.peek() === CHAT_THREADS) threads.retry();
      return loadList();
    },
    waiting,
    waitingThere,
    merged,
    // setThere takes how much there is for the operator on linked machines, by channel.
    setThere: (counts) => machines.setNamed(counts),
    narrow,
    fresh,
    threadFresh,
    // refresh fetches what the operator just changed, without waiting for the
    // live connection to tell.
    refresh: () => loadList(),
    filter,
    filtering,
    searching,
    setFilter,
    readTo,
    // showOwn shows what the operator just posted, which a filter could hide.
    async showOwn(id, channel = open.peek().channel) {
      const feed = channelFeed.peek();
      if (!filter.peek() || !id || idOf(channel) !== open.peek().channel) return;
      const { first } = await api.thread(id, {});
      if (first && feed === channelFeed.peek()) feed.add(first);
    },
    channelFeed,
    threadFeed,
    location: computed(() => chatLocation(open.value.channel || page.value, open.value.thread || kept[page.value]?.item.value || '', filter.value)),
    search,
    threads,
    elsewhere,
    machines,
    focus,
    opens,
    picked,
    via,
    channel: computed(() => list.value.channels.find((entry) => entry.id === open.value.channel) || channelFeed.value?.view.value.channel || null),
    show,
    // unread marks a post of what is open, and what follows it, as not read. It
    // stays so until that is opened again, whatever comes meanwhile.
    async unread(post) {
      const { channel, thread } = open.peek();
      const of = post.thread || channel;
      const last = channelFeed.peek()?.view.peek().channel?.last_seq || post.seq;
      // One that is not open is read as any other when it is opened.
      if (of === channel || of === thread) held.add(of);
      // Reading its thread would read it as well.
      if (post.id === thread) held.add(thread);
      try {
        await api.read({ post: post.id, unread: true });
      } catch (error) {
        held.delete(of);
        if (post.id === thread) held.delete(thread);
        throw error;
      }
      const from = { after: post.seq - 1, upTo: last };
      if (!post.thread && open.peek().channel === channel) fresh.value = from;
      else if (post.thread && open.peek().thread === post.thread) threadFresh.value = from;
    },
    // readAll marks a channel as read with all its threads, up to what the list
    // knows of: what comes meanwhile stays new.
    async readAll({ id, last_seq: seq }) {
      const read = await api.read({ channel: id, seq, all: true });
      takeRead(read);
      const { channel, thread } = open.peek();
      if (channel === id) for (const of of [channel, thread]) held.delete(of);
    },
    // leave goes back to the list, where that is a page of its own (a narrow
    // window).
    leave: () => show({ page: CHAT_LIST }),
    // closing says that a direct message is closed now. When it is the open one, the channel
    // that was open before shows, or else the list: not one that was closed too, whose row
    // may not say so yet.
    closing(id) {
      past = past.filter((one) => one !== id);
      if (open.peek().channel !== id) return;
      const last = !home && past.findLast((id) => list.peek().channels.some((entry) => entry.id === id && !entry.closed));
      show(last ? { channel: last } : { page: CHAT_LIST }, { chosen: false });
      past = past.filter((one) => one !== id);
    },
    // toResults goes back to the page that what is open came from.
    toResults: (how) => show({ page: via.peek().page, item: via.peek().item }, how),
    // restore shows an address: Back and Forward, or a link. The bare tab
    // keeps what is open. chosen: the operator went there just now.
    restore(location, { chosen = false } = {}) {
      if (home && !location?.selection) {
        show({ page: CHAT_LIST }, { silent: true });
        announce(chatLocation(CHAT_LIST), true);
        return;
      }
      if (CHAT_PAGES.includes(location?.selection)) show({ page: location.selection, item: kept[location.selection] ? location.item || '' : '' }, { silent: true });
      else if (location?.selection) show({ channel: location.selection, thread: location.item || '', filter: location.params?.filter ?? null }, { silent: true, chosen });
      else if (open.peek().channel) announce(chatLocation(open.peek().channel, open.peek().thread, filter.peek()), true);
      else if (shown.peek()) settle();
    },
    // take shows a post as the daemon answered it, before the news of it comes.
    take(post) { for (const feed of feeds()) feed.take(post); },
    changed({ versions: next, gone, tasks = [], allTasks = false }) {
      refs.changed({ tasks, channels: Object.keys(next), all: allTasks });
      for (const id of gone) versions.delete(id);
      takeVersions(Object.entries(next));
      void loadList();
    },
    retry() {
      void loadList();
      for (const feed of feeds()) void feed.sync(versionNow());
    },
    // setHere takes what says whether the operator is at the page. seen is for when they
    // came back to it: what is open and in view is read then.
    setHere(says) { here = says; },
    here: () => here(),
    seen: () => { refs.changed({ all: true }); prs.again(); if (shown.peek()) void tellRead(); },
    refs,
    prs,
    findRefs: (words, kind) => api.findRefs(words, kind),
    // findThing asks what one id is, or null when the operator may not see it.
    findThing: async (id) => { const thing = (await api.refs([id]))[id]; return thing && !thing.hidden ? thing : null; },
    // setShown says whether the tab can be seen: a hidden one asks for nothing.
    setShown(now) {
      if (now === shown.peek()) return;
      if (now) { fresh.value = null; threadFresh.value = null; }
      stale = now;
      shown.value = now;
      if (!now) {
        stopReading?.();
        stopReading = null;
        live.stop();
        timers.clearTimeout(timer);
        return;
      }
      live.start();
      prs.again();
      // What is open and in view is read, as soon as it is there.
      const stopSeeing = effect(() => {
        void [elsewhere.channel.feed.value?.view.value, elsewhere.thread.feed.value?.view.value, narrow.value, machines.list.value];
        untracked(seeThere);
      });
      const stopTelling = effect(() => {
        const ready = [channelFeed.value, threadFeed.value].map((feed) => feed?.view.value.phase === 'ready');
        covered();
        if (ready.some(Boolean)) void tellRead();
      });
      stopReading = () => { stopTelling(); stopSeeing(); };
      // This opens a channel too when none is open. Not at once: the router has
      // still to take in the click on the tab that a correction would be of.
      void loadList();
      if (page.peek() === CHAT_ELSEWHERE) elsewhere.tick();
      machines.tick();
      timer = timers.setTimeout(tick, POLL_MS);
    },
  };
}
