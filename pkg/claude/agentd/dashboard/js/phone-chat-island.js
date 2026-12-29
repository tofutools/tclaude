// phone-chat-island.js -- the chat on a phone: Home, a channel, and a thread over
// it, each a screen of its own. The state, the panes with their posts and the
// field are the desktop tab's (chat-tab-*.js); the head of a pane is the phone's
// top bar here (phone-page.js), and what a post offers is a touch and hold away.

import { h } from 'preact';
import { useContext, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { cancelCopying, copying } from './chat-tab-new-thread.js';
import htm from 'htm';
import { AgentPickerDialog } from './agent-picker.js';
import { mountChatTab } from './chat-tab-island.js';
import { NewChannelDialog, NO_GROUP } from './chat-tab-new.js';
import { CHAT_ELSEWHERE, CHAT_LIST, CHAT_SEARCH, CHAT_STUCK, CHAT_THREADS, CHAT_WAITING, canWrite, chatLocation, directAddress, directWith, isDirect, needsYou, ownKey, rowPlace, shownLine, toConfirm, waitsForYou } from './chat-tab-model.js';
import { channelClicks, NamesContext, peopleHere, useNames } from './chat-tab-names.js';
import { Owners } from './chat-tab-owner.js';
import { MailboxHead } from './chat-tab-mailboxes.js';
import { StartDirect } from './chat-tab-offline.js';
import { asInList } from './chat-tab-direct.js';
import { useJump } from './chat-tab-news.js';
import { ChannelPane, ThreadNews, ThreadPane, channelFacts, usePlaces } from './chat-tab-panes.js';
import { everywhere, SearchPane, searchItem } from './chat-tab-search.js';
import { AgentsContext, agentsById, StuckContext } from './chat-tab-agents.js';
import { StuckPane, useStuck } from './chat-tab-stuck-page.js';
import { createFinder } from './chat-tab-jump.js';
import { useChannelMembers, writersOf } from './chat-tab-members.js';
import { WaitingPane } from './chat-tab-waiting.js';
import { WaitingThread } from './chat-tab-waiting-far.js';
import { doneThere, ElsewhereChannel, ElsewherePane, elsewherePlace, itemThere, machineOf, mayReact, placeThere, settleThere } from './chat-tab-elsewhere.js';
import { ThreadsPane } from './chat-tab-threads.js';
import { useChatWriting } from './chat-tab-writing.js';
import { toParent } from './nav-back.js';
import { CONTROLS, usePostClicks } from './chat-tab-post-click.js';
import { ChatHome } from './phone-chat-home.js';
import { keptDrafts } from './phone-chat-model.js';
import { RefsContext, useRefs } from './chat-tab-refs.js';
import { WakingNote } from './chat-tab-waking.js';
import { renaming } from './chat-tab-rename.js';
import { linkingPR } from './chat-tab-prs.js';
import { creating, linking } from './chat-tab-tasks.js';
import { cardEvents, cardOf, cardOfChannel } from './chat-tab-card.js';
import { doneItems, proposing, settling } from './chat-tab-propose.js';
import { openCardSheet } from './phone-chat-card.js';
import { FilterContext, filterParts, newText, useFilter, withoutWords } from './chat-tab-filter.js';
import { muteOf, MutesContext, muteText, NO_MUTES } from './chat-tab-mute.js';
import { useFolds } from './chat-tab-tree.js';
import { allItems, keyOf, ShortContext, useShortFolds } from './chat-tab-short.js';
import { menuParts, postEntries, postMenu } from './chat-tab-post-menu.js';
import { useSearchSwitch } from './chat-tab-search-row.js';
import { startReply } from './chat-tab-reply.js';
import { editPost, openChannelSheet, openEmojiSheet, openLinkPRSheet, openLinkSheet, openMuteSheet, openNewTaskSheet, openPostMenu, openRefSheet, openRenameSheet, openThreadSheet } from './phone-chat-sheets.js';
import { agentMenuOpener, useHold } from './phone-hold.js';
import { tabCovered, usePhonePage } from './phone-page.js';
import { richOnPhone } from './chat-tab-editor.js';
import { dashPrefs } from './prefs.js';

const html = htm.bind(h);

// Posts holds a pane: a post in it that is touched and held opens its menu
// (onMenu), and one that is tapped opens its thread (onTap), as in Slack's app.
// onMenu takes the row, and a row of the Threads page is one too. onTap takes the post's id. A name or picture that is held opens its card (onCard).
function Posts({ onMenu, onCard, onTap = null, hidden = false, boxRef = null, children }) {
  const held = useRef(null);
  const rowOf = (event) => (event.target.closest(CONTROLS) ? null : event.target.closest('.chat-post[data-post]'));
  // A pill that is held opens the post's menu, which says who reacted. So does a file's name.
  const heldOf = (event) => event.target.closest('[data-card-click], .chat-stuck, .chat-post-folded:not(.chat-done-run), [data-ref], .chat-thread-row, .chat-anchor') || event.target.closest('.chat-reactions, .chat-file-opens')?.closest('.chat-post[data-post]') || rowOf(event);
  const { holding, handlers } = useHold(() => { const at = held.current; if (at) { if (at.dataset.post || at.dataset.thread) onMenu(at); else onCard(at); } });
  useEffect(() => {
    const row = held.current;
    if (!holding || !row) return undefined;
    row.setAttribute('data-held', '');
    return () => row.removeAttribute('data-held');
  }, [holding]);
  return html`<div ref=${boxRef} class="phone-chat-posts" hidden=${hidden} ...${handlers}
    onPointerDown=${(event) => { held.current = heldOf(event); if (held.current) handlers.onPointerDown(event); }}
    onContextMenu=${(event) => { if (heldOf(event)) event.preventDefault(); }}
    onClick=${(event) => { const row = onTap && !event.defaultPrevented && rowOf(event); if (row) onTap(row.dataset.post); }}>${children}</div>`;
}

// AgentLine is at the top of a direct message: Start for an agent that is offline,
// and how much waits for it; in any channel, the new answers in its threads. With
// neither there is no line.
function AgentLine({ channel, feed, jump, writing, onThread }) {
  const places = usePlaces(channel, feed);
  return html`<div class="phone-chat-agent">
    ${isDirect(channel) && canWrite(channel) && writing.offline && html`<${StartDirect} at=${ownKey(channel)} offline=${writing.offline} />`}
    ${isDirect(channel) && writing.mailbox && html`<${MailboxHead} box=${writing.mailbox} limit=${writing.limit} />`}
    <${ThreadNews} channel=${channel} onThread=${onThread} actions=${writing.actions} places=${places} jump=${jump} />
  </div>`;
}

function ChannelScreen({ state, channel, feed, snapshot, online, writing, active, covered, onThread, onAbout, onCard, onOwnCard, onMenu, filter, jump }) {
  const titled = channel && asInList(channel, state.list.value.channels, snapshot.value);
  const set = withoutWords(filter.item);
  const on = filterParts(set).length;
  const hidden = !filter.open && filter.item ? feed.view.value.filter?.hidden_new || 0 : 0;
  usePhonePage({
    title: channel ? `${isDirect(channel) ? '' : channel.private ? '🔒 ' : '# '}${titled.name}` : '',
    sub: channel ? [titled.steward && '✦ the Steward', channelFacts(channel, snapshot.value, writing.about)].filter(Boolean).join(' · ') : '',
    // What a hit opened is under the search, and what the threads opened under them.
    onBack: () => {
      const via = state.via.peek();
      if (via) toParent(chatLocation(via.page, via.item), () => state.toResults({ correction: true }));
      else toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true }));
    },
    hideNav: true,
    routed: true,
    actions: [...(channel?.version > 0 ? [{ key: 'search', icon: '🔍', label: 'Search in this channel', on: filter.searching, onClick: () => filter.onSearch(!filter.searching) }, !filter.searching && { key: 'filter', icon: `${on ? `▼ ${on}` : '▽'}${hidden ? ` · ${hidden} new` : ''}`, label: `${on ? `Filter: ${filterParts(set, filter.nameOf).join(', ')}` : 'Filter the posts'}${hidden ? `. ${newText(hidden)}` : ''}`, onClick: filter.onToggle }].filter(Boolean) : []), ...(channel && !isDirect(channel) ? [{ key: 'about', icon: 'ⓘ', label: `About ${channel.name}`,
      onClick: () => onAbout() }] : channel?.version > 0 && !channel.along ? [{ key: 'about', icon: '⋯', label: `More about ${channel.name}`, onClick: () => onOwnCard(channel) }] : [])],
  }, active && !covered);
  return html`<${Posts} onCard=${onCard} onMenu=${onMenu} onTap=${onThread} hidden=${covered}>
    ${channel && html`<${AgentLine} channel=${channel} feed=${feed} jump=${jump} writing=${writing} onThread=${onThread} />`}
    <${ChannelPane} jump=${jump} filter=${filter} channel=${channel} online=${online} feed=${feed} fresh=${state.fresh.value} here=${state.here} focus=${covered ? null : state.focus.value} snapshot=${snapshot.value} openThread=""
      onThread=${onThread} onBack=${state.leave} onRetry=${state.retry} writing=${writing} />
  <//>`;
}

function ThreadScreen({ state, channel, feed, writing, active, onAbout, onCard, onMenu, jump }) {
  const short = useContext(ShortContext);
  const { first, phase } = feed.view.value;
  const root = useRef(null);
  // A question to the operator that nobody answered opens with its field ready.
  useEffect(() => {
    if (phase === 'ready' && waitsForYou(first?.state) && !first.state.replies) root.current?.querySelector('.chat-composer :is(textarea, .cm-content)')?.focus();
  }, [phase]);
  const read = feed.view.value.channel;
  const along = channel?.along || '';
  // As in ThreadPane: what waits for the operator they can answer.
  const may = settling(first, read && { ...read, along: needsYou(first?.state) && along !== 'direct' ? '' : along });
  const place = channel || read;
  const mute = state.list.value.mutes?.threads.find((one) => one.thread === first?.id);
  const toChannel = () => {
    const parent = state.open.peek().channel;
    toParent(chatLocation(parent), () => state.show({ channel: parent }, { correction: true }));
  };
  usePhonePage({
    title: (first && shownLine(first)) || 'Thread',
    sub: place?.name ? `${isDirect(place) ? 'with ' : '# '}${place.name}` : '',
    ...(first && channel ? { titleDoes: 'show in the channel', onTitle: () => { jump.wanted = first; toChannel(); } } : {}),
    onBack: () => {
      const via = state.via.peek();
      if (via?.page === CHAT_THREADS && via.thread === state.open.peek().thread) { toParent(chatLocation(via.page, via.item), () => state.toResults({ correction: true })); return; }
      toChannel();
    },
    hideNav: true,
    routed: true,
    actions: first && copying.value?.thread === first.id ? [{ key: 'cancel', icon: 'Cancel', label: 'Cancel the new thread', onClick: cancelCopying }] : [
      ...(may.propose ? [{ key: 'done', icon: '✓ Done?', label: 'I think it’s done', onClick: () => { proposing.value = first.id; } }]
        : may.mark ? [{ key: 'done', icon: may.mark === 'reopen' ? 'Reopen' : '✓ Done', label: may.mark === 'reopen' ? 'Reopen the thread' : 'Mark the thread done', onClick: () => writing.actions.setDone(first.id, may.mark === 'done') }] : []),
      ...(first && !along && writing.actions.mute ? [{ key: 'mute', icon: mute ? '🔕' : '🔔', label: mute ? `${muteText(mute)}: change it` : 'Mute this thread', onClick: () => openMuteSheet({ thread: first.id }, writing.actions) }] : []),
      ...(place && !isDirect(place) ? [{ key: 'about', icon: 'ⓘ', label: 'Who is here', onClick: () => onAbout(writersOf([first, ...feed.view.peek().posts]), place) }]
        : place && first ? [{ key: 'more', icon: '⋯', label: 'More about this thread', onClick: () => openThreadSheet({ items: [...doneItems(first, may, writing.actions), ...allItems(short, first.id, feed)] }) }] : []),
    ],
  }, active);
  return html`<${Posts} onCard=${onCard} onMenu=${onMenu} boxRef=${root}><${ThreadPane} thread=${state.open.value.thread} along=${along} feed=${feed} fresh=${state.threadFresh.value} here=${state.here} focus=${state.focus.value} onClose=${() => {}} onRetry=${state.retry} writing=${writing} /><//>`;
}

function WaitingThreadScreen({ state, writing, active }) {
  const back = () => state.show({ page: CHAT_WAITING });
  const { node } = state.merged.shownNodes.value.find((one) => state.merged.item.value.endsWith(`@${one.node.id}`)) || {};
  usePhonePage({ title: 'Thread', sub: node?.name || '', routed: true, onBack: () => toParent(chatLocation(CHAT_WAITING), back) }, active);
  return html`<${WaitingThread} key=${state.merged.item.value} merged=${state.merged} writing=${writing} here=${state.here} onBack=${back} />`;
}

function WaitingScreen({ state, picks, farPicks, confirms, actions, active }) {
  const onClick = usePostClicks(true); // a tap on a row, as on a post
  usePhonePage({
    title: 'Waiting for you', routed: true,
    onBack: () => toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true })),
  }, active);
  return html`<${WaitingPane} phone merged=${state.merged} farPicks=${farPicks} onClick=${onClick} waiting=${state.waiting.value} there=${state.waitingThere} onShow=${state.show} picks=${picks} confirms=${confirms} actions=${actions} onMute=${actions.mute ? (of) => openMuteSheet(muteOf(state, of), actions) : null} onOpen=${(id, post) => state.show({ channel: id, thread: post })} onBack=${state.leave} onRetry=${state.retry} />`;
}

function StuckScreen({ state, active }) {
  usePhonePage({
    title: 'Stuck in a terminal', routed: true,
    onBack: () => toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true })),
  }, active);
  return html`<${StuckPane} onBack=${state.leave} />`;
}

function SearchScreen({ state, onOpen, snapshot, finder, active }) {
  usePhonePage({
    title: 'Search', routed: true,
    onBack: () => toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true })),
  }, active);
  return html`<${SearchPane} search=${state.search} snapshot=${snapshot.value} channels=${everywhere(state.list.value.channels, finder?.channels.value)}
    onSearch=${(item) => state.show({ page: CHAT_SEARCH, item, again: true }, { correction: true })} onOpen=${onOpen} onBack=${state.leave} />`;
}

function ThreadsScreen({ state, finder, confirms, active, onMenu, onCard }) {
  usePhonePage({
    title: 'Threads', routed: true,
    onBack: () => toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true })),
  }, active);
  return html`<${Posts} onMenu=${onMenu} onCard=${onCard}><${ThreadsPane} threads=${state.threads} confirms=${confirms} channels=${state.list.value.channels} places=${everywhere(state.list.value.channels, finder?.channels.value)}
    onShow=${(item) => state.show({ page: CHAT_THREADS, item, again: true }, { correction: true })} onOpen=${state.show} onBack=${state.leave} /><//>`;
}

// muteAction is the bell in the bar over what is open on another machine.
const muteAction = (mute, what, of, actions) => (actions.mute ? [{ key: 'mute', icon: mute ? '🔕' : '🔔', label: mute ? `${muteText(mute)}: change it` : `Mute this ${what}`, onClick: () => openMuteSheet(of, actions) }] : []);

// reactMenu opens the menu of a post on another machine: its text to copy, the reactions,
// and Reply, for which open(id) shows its thread first.
const reactMenu = (reading, writing, open = null) => (row) => {
  const { posts, first, channel, can } = reading.feed.peek().view.peek();
  const post = [first, ...posts].find((one) => one && one.id === row.dataset.post);
  const reactions = mayReact(can, channel) ? writing.reactions : null;
  if (post && !post.deleted_at) openPostMenu({ post, parts: menuParts(postEntries({ post: { ...post, left_out: 0 }, actions: writing.actions,
    reply: canWrite(channel) && can?.includes('reply') ? () => { open?.(post.id); startReply({ post, drafts: writing.drafts, people: [{ id: post.author, name: post.author_name }] }); } : null })), reactions });
};

// searchActions are the switch for the search of a channel on another machine, and the button for the
// filter while that is off.
function searchActions(filter) {
  if (!filter) return [];
  const on = filterParts(withoutWords(filter.item), undefined, true).length;
  return [{ key: 'search', icon: '🔍', label: 'Search in this channel', on: filter.searching, onClick: () => filter.onSearch(!filter.searching) },
    ...(filter.searching ? [] : [{ key: 'filter', icon: on ? `▼ ${on}` : '▽', label: on ? 'Filter: change it' : 'Filter the posts', onClick: filter.onToggle }])];
}

// What is open on another machine: a channel, and a thread over it or by itself.
function ElsewhereChannelScreen({ state, writing, filter, active, covered, show }) {
  const { address, feed } = state.elsewhere.channel;
  const known = state.machines.find(address.value);
  const channel = feed.value.view.value.channel || known || state.elsewhere.searches.value;
  const machine = machineOf(address.value);
  usePhonePage({
    title: channel ? `# ${channel.name}` : 'Channel', sub: [channel?.kind !== 'main' && channel?.group, machine].filter(Boolean).join(' · '), hideNav: true, routed: true,
    onBack: () => toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true })),
    actions: channel ? [...searchActions(state.elsewhere.searches.value ? filter : null), ...muteAction(known?.mute, 'channel', { channel: { ...channel, mute: known?.mute } }, writing.actions)] : [],
  }, active && !covered);
  const onTap = (post) => { if (!globalThis.getSelection?.()?.toString()) show(post); };
  return html`<${Posts} hidden=${covered} onTap=${onTap} onMenu=${reactMenu(state.elsewhere.channel, writing, show)} onCard=${() => {}}><${ElsewhereChannel} writing=${writing} filter=${filter} elsewhere=${state.elsewhere} known=${known} here=${state.here} onBack=${state.leave} onThread=${show} /><//>`;
}

function ElsewhereThreadScreen({ state, writing, active, channel: parent }) {
  const { address, feed } = state.elsewhere.thread;
  const { first, channel, can, phase } = feed.value.view.value;
  const may = phase === 'ready' && doneThere(can, channel, first);
  const machine = machineOf(address.value);
  usePhonePage({
    title: (first && shownLine(first)) || 'Thread', sub: [elsewherePlace(channel), machine].filter(Boolean).join(' · '), hideNav: true, routed: true,
    onBack: () => (parent ? toParent(chatLocation(CHAT_ELSEWHERE, parent), () => state.show({ page: CHAT_ELSEWHERE, item: parent }, { correction: true }))
      : toParent(chatLocation(CHAT_LIST), () => state.show({ page: CHAT_LIST }, { correction: true }))),
    actions: first ? [...(may?.propose ? [{ key: 'done', icon: '✓ Done?', label: 'I think it’s done', onClick: () => { proposing.value = first.id; } }]
      : may ? [{ key: 'done', icon: may.done ? 'Reopen' : '✓ Done', label: may.done ? 'Reopen the thread' : 'Mark the thread done', onClick: () => settleThere(state.elsewhere, writing.actions.notify).setDone(first.id, !may.done) }] : []), ...muteAction(state.list.value.mutes?.threads.find((one) => one.thread === first.id), 'thread', { thread: first.id }, writing.actions)] : [],
  }, active);
  return html`<${Posts} onMenu=${reactMenu(state.elsewhere.thread, writing)} onCard=${() => {}}><${ElsewherePane} elsewhere=${state.elsewhere} writing=${writing} here=${state.here} onBack=${state.leave} /><//>`;
}

function ElsewhereScreen({ state, writing, filter, active }) {
  const { channel, thread } = placeThere(state.elsewhere.item.value);
  const show = (post) => state.show({ page: CHAT_ELSEWHERE, item: itemThere({ channel, thread: post }) });
  return html`${channel && state.elsewhere.channel.feed.value && html`<${ElsewhereChannelScreen} key=${channel} state=${state} writing=${writing} filter=${filter} active=${active} covered=${!!thread} show=${show} />`}
    ${thread && state.elsewhere.thread.feed.value && html`<${ElsewhereThreadScreen} key=${thread} state=${state} writing=${writing} active=${active} channel=${channel} />`}`;
}

export function PhoneChat({ state, snapshot, actions, active = { value: true }, store = globalThis.localStorage, prefs = dashPrefs }) {
  const jump = useJump(() => state.setFilter(''));
  const { channel, thread } = state.open.value;
  const rich = !!snapshot.value?.chat?.format_on_phone;
  useEffect(() => { richOnPhone.value = rich; }, [rich]);
  const feed = state.channelFeed.value;
  const threadFeed = state.threadFeed.value;
  const drafts = useMemo(() => keptDrafts(store), []);
  const finder = useMemo(() => (actions.everything ? createFinder({ everything: actions.everything, retired: actions.retired }) : null), []);
  const [making, setMaking] = useState('');
  const under = [CHAT_WAITING, CHAT_STUCK, CHAT_THREADS, CHAT_SEARCH, CHAT_ELSEWHERE].includes(state.page.value);
  const { opened, online, boxes, writing: shared } = useChatWriting({ state, snapshot, actions, drafts, nameOf: finder?.nameOf });
  const agents = useMemo(() => agentsById(snapshot.value), [snapshot.value]);
  const { members: inChannel, ready } = useChannelMembers({ channel: opened, snapshot: snapshot.value, load: actions.members, at: actions.membersAt?.value });
  const threadView = threadFeed?.view.value;
  const inThread = useMemo(() => (threadView ? writersOf([threadView.first, ...threadView.posts]) : []), [threadView]);
  const menu = agentMenuOpener();
  const stuck = useStuck({ snapshot, actions, group: opened?.group, show: state.show });
  const folds = useFolds(prefs);
  const short = useShortFolds(prefs, snapshot.value);
  const names = useNames({ operator: snapshot.value?.chat?.operator_name, listed: state.list.value.channels, channels: everywhere(state.list.value.channels, finder?.channels.value), group: opened?.group, direct: isDirect(opened), load: finder?.load, feeds: [feed, threadFeed] });
  const row = useSearchSwitch(prefs, true);
  const filter = useFilter(state, { people: inChannel, nameOf: finder?.nameOf, row });
  const filterThere = useFilter(state.elsewhere, { row });
  // A link and a hit show all of the post they lead to, also a thread's first one.
  const leading = useMemo(() => ({ ...state, show: (where, how) => { if (where.thread && !where.at) short.show(keyOf(where.thread, true)); state.show(where, how); } }), []);
  const things = useRefs(leading, state.findRefs, { few: 2, opensTask: () => !!snapshot.peek()?.chat?.click_opens_task });
  const linkTo = linking.value;
  useEffect(() => {
    if (!linkTo) return;
    linking.value = null;
    openLinkSheet({ post: linkTo, refs: state.refs, find: state.findRefs, actions });
  }, [linkTo]);
  const prTo = linkingPR.value;
  useEffect(() => {
    if (!prTo) return;
    linkingPR.value = null;
    openLinkPRSheet({ post: prTo, actions });
  }, [prTo]);
  const toName = renaming.value;
  useEffect(() => {
    if (!toName) return;
    renaming.value = null;
    openRenameSheet({ post: toName, actions });
  }, [toName]);
  const newFrom = creating.value;
  useEffect(() => {
    if (!newFrom) return;
    creating.value = null;
    openNewTaskSheet({ post: newFrom, snapshot: snapshot.peek(), group: newFrom.board ?? (opened?.group || ''), actions });
  }, [newFrom]);
  const toChannel = useMemo(() => channelClicks((id) => state.show({ channel: id })), []);
  // The line under the field is only read here: who is there opens with ⓘ.
  const reactions = useMemo(() => (shared.reactions ? { ...shared.reactions, open: (post) => openEmojiSheet(post, shared.reactions) } : null), []);
  const writing = { ...shared, reactions, phone: true, snapshot, names, people: peopleHere(inChannel, snapshot.value, boxes, { channel: opened, ready }), actions: { ...actions, ...(menu ? { agentMenu: menu } : {}) }, about: inChannel.map(({ id }) => id) };
  writing.edit = (post) => editPost({ post, channel: opened || threadView?.channel, writing, actions: writing.actions });
  // A thread can be there before its channel is: it says itself where it is (place).
  const about = (those = null, place = opened) => openChannelSheet({ channel: place, now: state.channel, snapshot, boxes, posts: feed?.view.peek().posts, inThread: those, folding: those ? allItems(short, threadView?.first?.id, threadFeed, ' in this thread') : allItems(short, place.id, feed), actions: writing.actions, onCard: ({ id, name }, more) => showCard({ agent: { id, name }, direct: known.find((entry) => directWith(entry.address) === id && !entry.along) }, more), onThreads: (item) => state.show({ page: CHAT_THREADS, item, again: true }) });
  const open = (id) => state.show(rowPlace(id));
  const known = state.list.value.channels;
  const showCard = (of, more = {}) => openCardSheet({ of, snapshot, boxes, actions: writing.actions, current: opened, members: inChannel, folds, you: { channels: known, open: state.open.peek(), show: state.show }, onOpen: open, onThreads: (item) => state.show({ page: CHAT_THREADS, item, again: true }), ...more });
  const latest = useRef(null);
  latest.current = (from) => {
    const thing = from.dataset?.ref && state.refs?.things.peek().get(from.dataset.ref);
    if (thing && ['post', 'task'].includes(thing.kind)) { openRefSheet(thing, things.value.open, actions); return true; }
    const of = cardOf(from, opened ? [opened, ...known] : known);
    if (of) showCard(of);
    return !!of;
  };
  const cardAt = (from) => latest.current(from);
  const menuFor = useRef(null);
  menuFor.current = (row) => {
    const { post, parts } = postMenu({ row, state, short, opened, threadView, channelPosts: feed?.view.peek().posts, writing, actions: writing.actions, open: (where) => state.show(where),
      onMute: actions.mute && ((id) => openMuteSheet({ thread: id }, actions)), edit: writing.edit,
      reply: (post, at) => { if (!row.closest('.chat-thread-pane')) state.show({ channel: at.id, thread: post.id }); startReply({ post, drafts: writing.drafts, people: writing.people, direct: isDirect(at) }); } });
    if (parts.length) openPostMenu({ post, parts, reactions: parts.flatMap(({ items }) => items).some(({ key }) => key === 'react') ? writing.reactions : null });
  };
  const menuAt = (row) => menuFor.current(row);
  // A finger that rests on a name is a hold (Posts), and not a right-click.
  const events = useMemo(() => cardEvents((from) => latest.current(from)), []);
  // What a dialog leads to opens when the dialog has gone: until then it is a step
  // of its own for Back.
  const next = useRef('');
  useEffect(() => {
    if (making || !next.current) return;
    open(next.current);
    next.current = '';
  }, [making]);
  const onThread = (post) => state.show({ channel, thread: post });
  const up = !!active.value;
  return html`<${ShortContext.Provider} value=${short}><${MutesContext.Provider} value=${state.list.value.mutes?.threads || NO_MUTES.threads}><${RefsContext.Provider} value=${things.value}><${FilterContext.Provider} value=${filter}><${NamesContext.Provider} value=${names}><${Owners} snapshot=${snapshot.value} channel=${opened}><${AgentsContext.Provider} value=${agents}><${StuckContext.Provider} value=${stuck}><div class="chat-tab phone-chat" onClickCapture=${toChannel} onClick=${events.onClick} onKeyDown=${events.onKeyDown} data-view=${thread ? 'thread' : channel ? 'channel' : state.page.value === CHAT_WAITING ? 'waiting' : state.page.value === CHAT_STUCK ? 'stuck' : state.page.value === CHAT_SEARCH ? 'search' : state.page.value === CHAT_THREADS ? 'threads' : state.page.value === CHAT_ELSEWHERE ? 'elsewhere' : 'list'}>
    <${ChatHome} onMuteMachine=${actions.mute ? (machine) => openMuteSheet({ machine }, actions) : null} folds=${folds} state=${state} snapshot=${snapshot.value} online=${online} boxes=${boxes} prefs=${prefs} hidden=${!!feed || under} finder=${finder} onSearch=${(q, messages) => state.show({ page: CHAT_SEARCH, item: searchItem({ q, messages }), again: true })} onOpen=${open} onJoin=${actions.join} archived=${actions.archived} archivedAt=${actions.archivedAt?.value} onCard=${(channel) => showCard(cardOfChannel(channel))} onGroup=${(group) => showCard({ group })}
      onNewDirect=${() => setMaking('direct')} onNewChannel=${() => setMaking('channel')} onNewFree=${() => setMaking('free')} />
    ${feed ? html`<${ChannelScreen} jump=${jump} filter=${filter} key=${ownKey(opened) || channel} state=${state} channel=${opened} feed=${feed} snapshot=${snapshot} online=${online} writing=${writing}
        active=${up} covered=${!!thread} onThread=${onThread} onAbout=${about} onCard=${cardAt} onOwnCard=${(own) => showCard(cardOfChannel(own), { folding: allItems(short, own.id, feed) })} onMenu=${menuAt} />`
      : state.page.value === CHAT_WAITING && state.merged?.item.value ? html`<${WaitingThreadScreen} state=${state} writing=${writing} active=${up} />`
      : state.page.value === CHAT_WAITING ? html`<${WaitingScreen} state=${state} farPicks=${shared.farPicks} picks=${shared.picks} confirms=${shared.confirms} actions=${actions} active=${up} />`
      : state.page.value === CHAT_STUCK ? html`<${StuckScreen} state=${state} active=${up} />`
      : state.page.value === CHAT_SEARCH ? html`<${SearchScreen} state=${state} onOpen=${leading.show} snapshot=${snapshot} finder=${finder} active=${up} />`
      : state.page.value === CHAT_THREADS ? html`<${ThreadsScreen} state=${state} finder=${finder} confirms=${shared.confirms} active=${up} onMenu=${menuAt} onCard=${cardAt} />`
      : state.page.value === CHAT_ELSEWHERE ? html`<${ElsewhereScreen} state=${state} writing=${writing} filter=${filterThere} active=${up} />`
      : null}
    ${threadFeed && html`<${ThreadScreen} key=${thread} jump=${jump} state=${state} channel=${opened} feed=${threadFeed} writing=${{ ...writing, about: inThread.map(({ id }) => id) }} active=${up} onAbout=${about} onCard=${cardAt} onMenu=${menuAt} />`}
    <${WakingNote} />
    ${making === 'direct' && html`<${AgentPickerDialog} descriptor=${{ title: 'New direct message', touch: true }} snapshot=${snapshot.value} onClose=${() => setMaking('')}
      onChoose=${(agent) => { next.current = directAddress(agent); setMaking(''); }} />`}
    ${['channel', 'free'].includes(making) && html`<${NewChannelDialog} snapshot=${snapshot.value} where=${making === 'free' ? NO_GROUP : ''} onCreate=${(form) => actions.createChannel(form, (id) => { next.current = id; })} onClose=${() => setMaking('')} />`}
  </div><//><//><//><//><//><//><//><//>`;
}

// A phone is always narrow: a thread covers its channel.
const ALWAYS_NARROW = { matches: true, addEventListener() {}, removeEventListener() {} };

export function mountPhoneChat({ state, dashboard, doc = document, registerCleanup, ...rest }) {
  // Chat in the bar, while the chat is on screen, goes to Home.
  const onAgain = (event) => { if (event.detail?.tab === 'chat' && !tabCovered.peek()) state.leave(); };
  doc.addEventListener('tclaude:tab-reselected', onAgain);
  registerCleanup(() => doc.removeEventListener('tclaude:tab-reselected', onAgain));
  const active = { get value() { return dashboard.activeTab.value === 'chat'; } };
  const Tab = (props) => html`<${PhoneChat} ...${props} active=${active} />`;
  mountChatTab({ ...rest, state, dashboard, doc, registerCleanup, Tab, covered: () => tabCovered.value, width: ALWAYS_NARROW });
}
