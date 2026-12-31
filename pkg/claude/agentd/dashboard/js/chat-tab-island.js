// chat-tab-island.js -- the Chat tab: places the list, the channel and the
// thread, and connects the state (chat-tab-state.js) to the page: the address,
// whether the tab shows, and the badge. It exists only while the snapshot has
// the chat (features.chat).

import { h, render } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { effect, untracked } from '@preact/signals';
import { rowOf } from './chat-tab-folds.js';
import { keyOf, ShortContext, useShortFolds } from './chat-tab-short.js';
import { ChannelList, ForYouCount } from './chat-tab-list.js';
import { NewChannelDialog, NO_GROUP } from './chat-tab-new.js';
import { CHAT_ELSEWHERE, CHAT_SEARCH, CHAT_STUCK, CHAT_THREADS, CHAT_WAITING, chatLocation, directAddress, forYou, forYouText, isDirect, locationOf, ownKey, rowPlace, waitingCount } from './chat-tab-model.js';
import { clearStatus, ProfileDialog } from './chat-tab-profile.js';
import { remoteNodeID } from './fleet-model.js';
import { channelClicks, NamesContext, peopleHere, useNames } from './chat-tab-names.js';
import { Owners } from './chat-tab-owner.js';
import { AgentsContext, agentsById, StuckContext } from './chat-tab-agents.js';
import { StuckCard, StuckPane, useStuck } from './chat-tab-stuck-page.js';
import { createFinder } from './chat-tab-jump.js';
import { showInChannel, useJump } from './chat-tab-news.js';
import { EditChannelDialog, InviteDialog, allowedIn } from './chat-tab-manage.js';
import { toField, useTakeFocus } from './chat-tab-focus.js';
import { Card, cardEvents, cardOf, hoverEvents } from './chat-tab-card.js';
import { useHoverCard } from './chat-tab-hover.js';
import { besidePanel } from './chat-tab-place.js';
import { PushDialog } from './push-dialog.js';
import { MembersPanel, useChannelMembers, withWriters, writersOf } from './chat-tab-members.js';
import { FilterContext, useFilter } from './chat-tab-filter.js';
import { useSearchKey, useSearchSwitch } from './chat-tab-search-row.js';
import { EmojiPopover } from './chat-tab-emoji.js';
import { MuteDialog, muteOf, MutesContext, NO_MUTES } from './chat-tab-mute.js';
import { RefCard, RefsContext, useRefs } from './chat-tab-refs.js';
import { WakingNote } from './chat-tab-waking.js';
import { LinkPRDialog } from './chat-tab-prs.js';
import { LinkTaskDialog, NewTaskFromThread } from './chat-tab-tasks.js';
import { asInList } from './chat-tab-direct.js';
import { ChannelPane, ThreadPane } from './chat-tab-panes.js';
import { startReply } from './chat-tab-reply.js';
import { asked, PostMenu, postMenu } from './chat-tab-post-menu.js';
import { RenameDialog } from './chat-tab-rename.js';
import { useChatWriting } from './chat-tab-writing.js';
import { everywhere, SearchPane, searchItem } from './chat-tab-search.js';
import { ElsewhereChannel, ElsewherePane, itemThere, placeThere } from './chat-tab-elsewhere.js';
import { ThreadsPane } from './chat-tab-threads.js';
import { createPresence } from './chat-tab-presence.js';
import { usePostClicks } from './chat-tab-post-click.js';
import { useOpening } from './chat-tab-posts.js';
import { WaitingPane } from './chat-tab-waiting.js';
import { WaitingThread } from './chat-tab-waiting-far.js';
import { countThere } from './chat-tab-waiting-merged.js';
import { AgentPickerDialog } from './agent-picker.js';
import { useFolds } from './chat-tab-tree.js';
import { useChatCommands } from './chat-tab-commands.js';
import { Grip, useWidths } from './chat-tab-widths.js';
import { NARROW } from './chat-tab-state.js';
import { recordChatGroup, recordGroupInteraction } from './last-group.js';
import { dashPrefs } from './prefs.js';
import { toPath } from './nav-history-core.js';

const html = htm.bind(h);

// Whether the panel with the members is open.
const MEMBERS = 'tclaude.dash.chat.members';
// Where it stands beside a channel and a thread (chat-tab.css). Else it lies over the thread.
const ROOM = '(min-width: 1600px)';
// The channels opened last, the newest first, for the field on top of the list.
const LATELY = 'tclaude.dash.chat.lately';
const LATELY_MAX = 20;

// About as long as a tooltip takes.
const AGENT_CARD_MS = 600;

// useMedia says whether a media query fits, as it changes.
function useMedia(query) {
  const media = useMemo(() => globalThis.matchMedia?.(query), [query]);
  const [fits, setFits] = useState(() => media?.matches ?? true);
  useEffect(() => {
    if (!media) return undefined;
    const look = () => setFits(media.matches);
    look();
    media.addEventListener('change', look);
    return () => media.removeEventListener('change', look);
  }, [media]);
  return fits;
}

export function ChatTab({ state, snapshot, actions, prefs = dashPrefs }) {
  const { channel, thread } = state.open.value;
  const onWaiting = state.page.value === CHAT_WAITING;
  const onStuck = state.page.value === CHAT_STUCK;
  // A thread of another machine that waits, beside the list of them.
  const farThread = onWaiting ? state.merged?.item.value || '' : '';
  const onSearching = state.page.value === CHAT_SEARCH;
  const onThreads = state.page.value === CHAT_THREADS;
  const toSearch = (item) => state.show({ page: CHAT_SEARCH, item, again: true });
  const toThreads = (item = '') => state.show({ page: CHAT_THREADS, item, again: true });
  // What is open on another machine, and beside: a thread there, next to its channel.
  const there = placeThere(state.page.value === CHAT_ELSEWHERE ? state.elsewhere.item.value : '');
  const beside = there.channel && there.thread;
  const showThere = (thread) => state.show({ page: CHAT_ELSEWHERE, item: itemThere({ channel: there.channel, thread }) });
  const feed = state.channelFeed.value;
  const threadFeed = state.threadFeed.value;
  const finder = useMemo(() => (actions.everything ? createFinder({ everything: actions.everything, retired: actions.retired }) : null), []);
  const { opened, online, boxes, writing } = useChatWriting({ state, snapshot, actions, nameOf: finder?.nameOf });
  const picking = writing.reactions?.picking.value;
  const folds = useFolds(prefs);
  const short = useShortFolds(prefs, snapshot.value);
  const widths = useWidths(prefs);
  const [making, setMaking] = useState('');
  const agents = useMemo(() => agentsById(snapshot.value), [snapshot.value]);
  // 'asked' was opened by a click just now, and takes the focus.
  const [wanted, setMembers] = useState(() => prefs.getItem(MEMBERS) === 'on');
  // What was opened last is seen: a thread puts the panel away where it would lie over it, and
  // gives it back as it closes. over is the thread that the panel was asked for since.
  const room = useMedia(ROOM);
  const [over, setOver] = useState('');
  useEffect(() => setOver(''), [thread, room]);
  const members = (!thread || room || over === thread) && wanted;
  const showMembers = (on) => { setMembers(on && 'asked'); setOver(on ? thread : ''); prefs.setItem(MEMBERS, on ? 'on' : 'off'); };
  // The focus goes to the field of the thread, or of the channel when none is open.
  const hideMembers = ({ byKey = false } = {}) => {
    showMembers(false);
    const pane = globalThis.document.querySelector(`.chat-${thread ? 'thread' : 'channel'}-pane`);
    if (!toField(pane, byKey)) pane?.querySelector('.chat-members-button')?.focus();
  };
  const [lately, setLately] = useState(() => (prefs.getItem(LATELY) || '').split(' ').filter(Boolean));
  useEffect(() => {
    if (!channel) return;
    const next = [channel, ...lately.filter((id) => id !== channel)].slice(0, LATELY_MAX);
    setLately(next);
    prefs.setItem(LATELY, next.join(' '));
  }, [channel]);
  const { members: inChannel, pending, ready, vacant } = useChannelMembers({ channel: opened, snapshot: snapshot.value, load: actions.members, at: actions.membersAt?.value });
  const threadView = threadFeed?.view.value;
  const channelPosts = feed?.view.value.posts;
  const inThread = useMemo(() => (threadView ? writersOf([threadView.first, ...threadView.posts]) : []), [threadView]);
  const names = useNames({ operator: snapshot.value?.chat?.operator_name, listed: state.list.value.channels, channels: everywhere(state.list.value.channels, finder?.channels.value), group: opened?.group, direct: isDirect(opened), load: finder?.load, feeds: [feed, threadFeed] });
  const people = peopleHere(inChannel, snapshot.value, boxes, { channel: opened, ready });
  const row = useSearchSwitch(prefs);
  const filter = useFilter(state, { people: inChannel, nameOf: finder?.nameOf, row });
  const filterThere = useFilter(state.elsewhere, { row });
  const searched = feed ? opened?.version > 0 && filter : state.elsewhere.searches.value && filterThere;
  useSearchKey(state.shown.value, searched ? () => searched.onSearch(true) : null);
  // A link and a hit show all of the post they lead to, also a thread's first one.
  const leading = useMemo(() => ({ ...state, show: (where, how) => { if (where.thread && !where.at) short.show(keyOf(where.thread, true)); state.show(where, how); } }), []);
  const things = useRefs(leading, state.findRefs, { opensTask: () => !!snapshot.peek()?.chat?.click_opens_task });
  const toChannel = useMemo(() => channelClicks((id) => state.show({ channel: id })), []);
  // Those who wrote here and are gone are found by name, in the panel.
  const everInChannel = useMemo(() => withWriters(inChannel, channelPosts, agents), [inChannel, channelPosts, agents]);
  // In a direct message the one agent is said at the top: no button there.
  const about = (those, one = false) => ({ about: those.map(({ id }) => id), onMembers: () => showMembers(true), membersButton: !one && { open: !!members, count: those.filter(({ id }) => agents.has(id)).length, onClick: () => showMembers(!members) } });
  const can = allowedIn(opened, snapshot.value);
  // A dialog keeps the channel it was opened for: Back opens another one under it.
  const [managing, setManaging] = useState(null);
  const manage = (what, channel = opened) => setManaging({ what, channel });
  const known = state.list.value.channels;
  useChatCommands({ state, snapshot, finder, lately, opened, participants: { channel: inChannel, thread: inThread }, first: thread ? threadView?.first : null, writing, actions, folding: { short, feed, threadFeed }, notify: actions.notify, members: () => showMembers(true),
    make: (group) => setMaking(group === NO_GROUP ? 'free' : { group }), manage: (what, channel, how = '', thread = '') => setManaging(thread ? { what, thread } : { what, channel, how }) });
  // The card that is open: whose, where, and of what element.
  const cards = useHoverCard(AGENT_CARD_MS);
  const { card } = cards;
  const stuck = useStuck({ snapshot, actions, group: opened?.group, show: state.show, leave: () => cards.close() });
  // What it can do is for the channel that is open.
  useEffect(() => cards.close(), [channel, thread]);
  const latest = useRef(null);
  const jump = useJump(() => state.setFilter(''));
  // A second click on a member closes its card, and the first one keeps a card that came by itself.
  const again = useRef(null);
  again.current = (from) => {
    if (!from.matches('.chat-member-row') || card?.from !== from) return false;
    if (card.pinned) cards.close(); else cards.pin();
    return true;
  };
  latest.current = (from, at) => {
    const of = cardOf(from, opened ? [opened, ...known] : known);
    if (of && at) cards.open(from, from.dataset.card, { of, at: besidePanel(from) || at });
    return of;
  };
  // The menu of a post, or of a row of the Threads page.
  const [menu, setMenu] = useState(null);
  const menuFor = useRef(null);
  menuFor.current = (row, at) => {
    const { parts } = postMenu({ row, state, short, opened, threadView, channelPosts, writing, actions, open: (at) => state.show(at), onMute: actions.mute && ((id) => setManaging({ what: 'mute', thread: id })), edit: (post, pane) => { asked.value = { id: post.id, pane }; },
      reply: (post, at) => { if (!row.closest('.chat-thread-pane') && thread !== post.id) state.show({ channel: at.id, thread: post.id }); startReply({ post, drafts: writing.drafts, people, direct: isDirect(at) }); } });
    if (!parts.length) return false;
    setMenu({ parts, at, from: row, n: (menu?.n || 0) + 1 });
    return true;
  };
  const events = useMemo(() => ({ ...cardEvents((from, at) => latest.current(from, at), (row, at) => menuFor.current(row, at), (from) => again.current(from)), ...hoverEvents((from, id, place) => cards.rest(from, `${from.matches('.chat-stuck') ? '!' : ''}${id} ${from.closest('[data-post]')?.dataset.post || ''}`, () => ({ of: from.matches('.chat-stuck') ? { stuck: id } : latest.current(from), at: besidePanel(from) || place() })), cards.leave) }), []);
  const clickOpens = !!snapshot.value?.chat?.click_opens_thread;
  const onPostClick = usePostClicks(clickOpens);
  // Whoever was invited is taken out from where the members are.
  const inPanel = card?.of.agent && card.from.closest('.chat-member') && inChannel.some((member) => member.id === card.of.agent.id && (member.invited || member.steward));
  const closeManaging = () => setManaging(null);
  const opening = useOpening(thread);
  const takeFocus = useTakeFocus({ opens: state.opens.value, shown: state.shown.value, thread });
  const closeThread = () => (farThread ? state.show({ page: CHAT_WAITING }) : beside ? showThere('') : state.show({ channel, closing: true }));
  const byEscape = useRef(false);
  const onKeyDown = (event) => {
    events.onKeyDown(event);
    // One that ends a composition, or closes a viewer over the page, is not for
    // the thread.
    if (event.key !== 'Escape' || !(thread || beside || farThread) || event.defaultPrevented || event.isComposing || event.target.closest('[role="dialog"]')) return;
    event.preventDefault();
    byEscape.current = true;
    closeThread();
  };
  // Closing the thread takes the focus with it: to the channel's field, or else to the post it is of.
  const inPane = thread || beside || farThread;
  useEffect(() => {
    if (!inPane) return undefined;
    return () => {
      const { activeElement, body } = globalThis.document;
      const byKey = byEscape.current;
      byEscape.current = false;
      if (activeElement && activeElement !== body && activeElement.isConnected) return;
      if (toField(globalThis.document.querySelector('.chat-channel-pane'), byKey)) return;
      rowOf(inPane)
        ?.querySelector('.chat-thread-chip, .chat-post-reply, .chat-folded-replies, .chat-folded-line')?.focus();
    };
  }, [inPane]);
  const rootThere = state.elsewhere.thread.feed.value?.view.value.first?.id;
  const muteThere = { mute: state.list.value.mutes?.threads.find((one) => one.thread === rootThere), onMute: actions.mute ? (id) => setManaging({ what: 'mute', thread: id }) : null };
  return html`<${ShortContext.Provider} value=${short}><${MutesContext.Provider} value=${state.list.value.mutes?.threads || NO_MUTES.threads}><${RefsContext.Provider} value=${things.value}><${FilterContext.Provider} value=${filter}><${NamesContext.Provider} value=${names}><${Owners} snapshot=${snapshot.value} channel=${opened}><${AgentsContext.Provider} value=${agents}><${StuckContext.Provider} value=${stuck}><div class="chat-tab" style=${widths.style} data-click-opens=${clickOpens ? 'on' : null} data-members=${members && feed ? 'on' : null} data-view=${inPane ? 'thread' : channel ? 'channel' : onWaiting ? 'waiting' : onStuck ? 'stuck' : onSearching ? 'search' : onThreads ? 'threads' : there.channel || there.thread ? 'elsewhere' : 'list'} onKeyDown=${onKeyDown} onPointerDown=${events.onPointerDown} onPointerMove=${events.onPointerMove} onPointerOut=${events.onPointerOut} onContextMenu=${events.onContextMenu} onClickCapture=${toChannel} onClick=${(event) => { events.onClick(event); onPostClick(event); if (over && event.target.closest?.('.chat-post') && !event.target.closest('a, button, [data-card-click]')) setOver(''); }}>
    <${ChannelList} folds=${folds} prefs=${prefs} list=${state.list.value} current=${channel || there.channel || (there.thread && state.elsewhere.thread.feed.value?.view.value.channel?.id) || state.page.value} machines=${state.machines?.list.value} openThere=${there.channel || there.thread} onMuteMachine=${actions.mute ? (machine) => setManaging({ what: 'mute', machine }) : null} waiting=${waitingCount(snapshot.value?.chat) + countThere.value} online=${online} boxes=${boxes} hrefOf=${(id) => toPath(locationOf(id))}
      onOpen=${(id) => state.show(rowPlace(id))} onWaiting=${() => state.show({ page: CHAT_WAITING })} onThreads=${() => toThreads()} onNewDirect=${() => setMaking('direct')} onNewChannel=${() => setMaking('channel')} onNewFree=${() => setMaking('free')} onRetry=${state.retry}
      along=${state.along.value} onAlong=${state.setAlong} onMorePairs=${state.morePairs} onMoreDirect=${state.moreDirect} onJoin=${actions.join} onClose=${actions.closeDirect} finder=${finder} lately=${lately} snapshot=${snapshot.value} archived=${actions.archived} archivedAt=${actions.archivedAt?.value} onSearch=${(q, messages) => toSearch(searchItem({ q, messages }))} />
    ${feed ? html`<${ChannelPane} jump=${jump} mainOf=${(group) => state.list.value.channels.find((one) => one.kind === 'main' && one.group === group && !one.along)} onOpen=${(id) => state.show({ channel: id })} titled=${asInList(opened, state.list.value.channels, snapshot.value)} filter=${filter} key=${ownKey(opened) || channel} channel=${opened} online=${online} feed=${feed} fresh=${state.fresh.value} here=${state.here} focus=${thread ? null : state.focus.value} via=${state.via.value?.page} onResults=${() => state.toResults()} onThreads=${toThreads} snapshot=${snapshot.value} openThread=${thread} openPost=${threadView?.first} opening=${opening}
      takeFocus=${takeFocus} onThread=${(post) => state.show({ channel, thread: post === thread ? '' : post, closing: post === thread })} onBack=${state.leave} onRetry=${state.retry} onManage=${manage} writing=${{ ...writing, people, ...about(inChannel, isDirect(opened) && !opened.along) }} />`
      : onWaiting ? html`<${WaitingPane} merged=${state.merged} farPicks=${writing.farPicks} waiting=${state.waiting.value} there=${state.waitingThere} onShow=${state.show} picks=${writing.picks} confirms=${writing.confirms} actions=${actions} onMute=${actions.mute ? (of) => setManaging({ what: 'mute', ...muteOf(state, of) }) : null} onOpen=${(id, post) => state.show({ channel: id, thread: post })} onBack=${state.leave} onRetry=${state.retry} />`
      : onStuck ? html`<${StuckPane} onBack=${state.leave} />`
      : onSearching ? html`<${SearchPane} search=${state.search} snapshot=${snapshot.value} channels=${everywhere(state.list.value.channels, finder?.channels.value)} onSearch=${toSearch} onOpen=${leading.show} onBack=${state.leave} />`
      : onThreads ? html`<${ThreadsPane} threads=${state.threads} confirms=${writing.confirms} channels=${state.list.value.channels} places=${everywhere(state.list.value.channels, finder?.channels.value)} onShow=${toThreads} onOpen=${state.show} onBack=${state.leave} />`
      : there.channel && state.elsewhere.channel.feed.value ? html`<${ElsewhereChannel} onMute=${actions.mute ? (of) => setManaging({ what: 'mute', channel: of }) : null} writing=${writing} filter=${filterThere} elsewhere=${state.elsewhere} known=${state.machines.find(there.channel)} here=${state.here} onBack=${state.leave} onThread=${(post) => showThere(post === there.thread ? '' : post)} />`
      : there.thread && state.elsewhere.thread.feed.value ? html`<${ElsewherePane} ...${muteThere} elsewhere=${state.elsewhere} writing=${writing} here=${state.here} onBack=${state.leave} />`
      : html`<div class="chat-pane chat-channel-pane">${state.list.value.channels.length > 0 && html`<p class="ui-empty chat-none">Pick a channel in the list.</p>`}</div>`}
    ${threadFeed && html`<${ThreadPane} key=${thread} thread=${thread} onShow=${(post) => showInChannel(jump, post, state.narrow.peek() ? closeThread : null)} mute=${state.list.value.mutes?.threads.find((one) => one.thread === threadView?.first?.id)} onMute=${actions.mute ? (id) => setManaging({ what: 'mute', thread: id }) : null} via=${state.via.value?.page} onResults=${() => state.toResults()} along=${opened?.along || ''} feed=${threadFeed} fresh=${state.threadFresh.value} here=${state.here} focus=${state.focus.value} onClose=${closeThread} onRetry=${state.retry} writing=${{ ...writing, people, ...about(inThread) }} />`}
    ${farThread && state.merged.reading.feed.value && html`<${WaitingThread} key=${farThread} merged=${state.merged} writing=${writing} here=${state.here} onBack=${closeThread} onClose=${closeThread} />`}
    ${beside && state.elsewhere.thread.feed.value && html`<${ElsewherePane} ...${muteThere} key=${beside} elsewhere=${state.elsewhere} writing=${writing} here=${state.here} outside=${state.narrow.value} onClose=${closeThread} />`}
    ${members && feed && html`<${MembersPanel} key=${`${channel} ${thread}`} boxes=${boxes} focusNow=${members === 'asked'} onFocused=${() => setMembers(true)} onInvite=${can.invite ? () => manage('invite') : null} onSpawn=${can.spawn && actions.spawn ? () => actions.spawn(opened) : null} pending=${pending} vacant=${vacant}
      onTakeOut=${can.invite ? (member) => actions.takeOut(opened, member) : null} onTakeBack=${can.invite ? (one) => actions.takeBack(opened, one) : null} onClose=${hideMembers}
      parts=${[...(thread ? [{ key: 'thread', title: 'In this thread', members: inThread }] : []), { key: 'channel', title: 'In the channel', members: everInChannel }]} />`}
    <${Grip} panel="list" onWidth=${widths.set} />
    ${(threadFeed || beside || farThread) && html`<${Grip} key="thread-grip" panel="thread" onWidth=${widths.set} />`}
    ${members && feed && html`<${Grip} key="members-grip" panel="members" onWidth=${widths.set} />`}
    ${card?.of.stuck && html`<${StuckCard} key=${card.n} ...${card} hold=${cards.hold} onPin=${cards.pin} onClose=${() => cards.close(card.n)} />`}
    ${card && !card.of.stuck && html`<${Card} key=${card.n} ...${card} snapshot=${snapshot.value} boxes=${boxes} actions=${actions} current=${opened} members=${inChannel} folds=${folds} onMute=${(group) => setManaging({ what: 'mute', group })} you=${{ channels: known, open: state.open.value, show: state.show, onPush: () => setMaking('push'), onClearStatus: () => clearStatus(actions) }} onProfile=${remoteNodeID() ? null : (profile) => setMaking({ profile })} hold=${cards.hold} onPin=${cards.pin} onClose=${() => cards.close(card.n)}
      onOpen=${(id) => state.show({ channel: id })} onThreads=${toThreads} onManage=${(what) => manage(what, card.of.channel || card.of.direct)} onTakeOut=${can.invite && inPanel ? (member) => actions.takeOut(opened, member) : null} />`}
    ${menu && html`<${PostMenu} key=${menu.n} ...${menu} onClose=${() => setMenu((now) => (now === menu ? null : now))} />`}
    ${picking && html`<${EmojiPopover} key=${picking.post.id} from=${picking.from} lately=${writing.reactions.lately()} onPick=${(emoji) => writing.reactions.add(picking.post, emoji)} onClose=${writing.reactions.close} />`}
    <${WakingNote} />
    ${things.card && html`<${RefCard} card=${things.card} hold=${things.hold} onClose=${things.close} />`}
    ${state.refs && html`<${LinkTaskDialog} refs=${state.refs} find=${state.findRefs} actions=${actions} />`}
    <${LinkPRDialog} actions=${actions} />
    <${RenameDialog} actions=${actions} />
    <${NewTaskFromThread} snapshot=${snapshot.value} channel=${opened} actions=${actions} />
    ${making === 'direct' && html`<${AgentPickerDialog} descriptor=${{ title: 'New direct message' }} snapshot=${snapshot.value} onClose=${() => setMaking('')}
      onChoose=${(agent) => { setMaking(''); state.show({ channel: directAddress(agent) }); }} />`}
    ${making === 'push' && html`<${PushDialog} onClose=${() => setMaking('')} />`}
    ${making.profile && html`<${ProfileDialog} of=${making.profile} onClose=${() => setMaking('')} />`}
    ${(['channel', 'free'].includes(making) || making.group) && html`<${NewChannelDialog} snapshot=${snapshot.value} where=${making === 'free' ? NO_GROUP : making.group || opened?.group} onCreate=${actions.createChannel} onClose=${() => setMaking('')} />`}
    ${managing?.what === 'edit' && html`<${EditChannelDialog} channel=${managing.channel} snapshot=${snapshot.value} actions=${actions} onClose=${closeManaging} />`}
    ${managing?.what === 'mute' && html`<${MuteDialog} of=${managing} mutes=${state.list.value.mutes} actions=${actions} onClose=${closeManaging} />`}
    ${managing?.what === 'invite' && html`<${InviteDialog} how=${managing.how || 'add'} channel=${managing.channel} snapshot=${snapshot.value} actions=${actions} onClose=${closeManaging} />`}
  </div><//><//><//><//><//><//><//><//>`;
}

export function ChatBadge({ snapshot }) {
  const count = forYou(snapshot.value?.chat) + countThere.value;
  return html`<${ForYouCount} inTab count=${count} text=${forYouText(count)} />`;
}

// mountChatTab connects them. The phone has a Tab of its own (phone-chat-island.js),
// where covered() says that another view lies over it, and width is always narrow.
export function mountChatTab({ host, badgeHost, state, actions, dashboard, machines = null, doc = document, registerCleanup, Tab = ChatTab, covered = () => false, width = globalThis.matchMedia?.(NARROW), presence = createPresence({ doc, onBack: () => state.seen() }) }) {
  state.setHere(presence.here);
  const onRestore = (event) => { if (event.detail?.location?.tab === 'chat') state.restore(event.detail.location, { chosen: !!event.detail.chosen }); };
  doc.addEventListener('tclaude:restore-location', onRestore);
  const show = () => state.setShown(!!dashboard.snapshot.value?.chat && dashboard.activeTab.value === 'chat' && !covered() && doc.visibilityState !== 'hidden');
  const stop = effect(show);
  const measure = () => { state.narrow.value = !!width?.matches; };
  measure();
  width?.addEventListener('change', measure);
  // A count that changed by something the chat has no news of, such as a group
  // that was archived.
  const stopCountingThere = effect(() => { const chat = dashboard.snapshot.value?.chat; untracked(() => state.setThere(chat?.there)); });
  // machines answers { self, nodes }: the other machines whose chats are looked at too.
  const { merged } = state;
  const stopMachines = merged && machines ? effect(() => {
    const { self, nodes } = dashboard.snapshot.value?.chat ? machines() : { self: null, nodes: [] };
    untracked(() => { merged.self.value = self; merged.setNodes(nodes); });
  }) : () => {};
  const stopLooking = merged ? effect(() => { const on = state.shown.value && state.page.value === CHAT_WAITING; untracked(() => merged.look(on)); }) : () => {};
  const stopCountingFar = merged ? effect(() => { const { rows } = state.waitingThere.view.value; untracked(() => merged.setMine(rows)); countThere.value = Math.max(0, merged.count.value); }) : () => {};
  let counted;
  const stopCounting = effect(() => {
    const count = dashboard.snapshot.value?.chat && waitingCount(dashboard.snapshot.value.chat);
    if (counted !== undefined && count !== counted && state.page.peek() === CHAT_WAITING) void state.refresh();
    counted = count;
  });
  // The group whose channel is open is the one that a spawn starts with here, and elsewhere too
  // once the operator went to it. Which group it is can be known later than the channel.
  let noted = null;
  const stopNotingGroup = effect(() => {
    const picked = state.picked.value;
    const channel = state.channel.value;
    if (!channel?.group || channel.no_group || isDirect(channel)) return;
    untracked(() => {
      recordChatGroup(channel.group);
      if (picked && picked !== noted && picked.channel === channel.id) { noted = picked; recordGroupInteraction(channel.group); }
    });
  });
  // Switched off while it is open: the tab goes, so leave it.
  const stopLeaving = effect(() => {
    if (dashboard.snapshot.value && !dashboard.snapshot.value.chat && dashboard.activeTab.value === 'chat') {
      doc.querySelector('nav [data-tab="groups"]')?.click();
    }
  });
  doc.addEventListener('visibilitychange', show);
  render(html`<${Tab} state=${state} snapshot=${dashboard.snapshot} actions=${actions} />`, host);
  render(html`<${ChatBadge} snapshot=${dashboard.snapshot} />`, badgeHost);
  registerCleanup(() => {
    presence.stop();
    stop();
    stopLeaving();
    stopNotingGroup();
    stopCounting();
    stopCountingThere();
    stopMachines();
    stopLooking();
    stopCountingFar();
    merged?.close();
    width?.removeEventListener('change', measure);
    state.setShown(false);
    doc.removeEventListener('visibilitychange', show);
    doc.removeEventListener('tclaude:restore-location', onRestore);
    render(null, host);
    render(null, badgeHost);
  });
}
