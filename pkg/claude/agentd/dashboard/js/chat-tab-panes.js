// chat-tab-panes.js -- the open channel, and the thread beside it.

import { h } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { ChannelMark } from './chat-tab-list.js';
import { sendingIn, withPicks } from './chat-tab-choices.js';
import { Composer } from './chat-tab-composer.js';
import { PostList, PostRow, ThreadStatus } from './chat-tab-posts.js';
import { ResultsButton, ThreadsButton, threadsItem } from './chat-tab-threads.js';
import { ProposeLine, ToConfirm, doneItems, proposing, settling } from './chat-tab-propose.js';
import { aboutOf, statusWords } from './faces.js';
import { Arrows, threadPlaces, useJump, useWanted } from './chat-tab-news.js';
import { useFoundWords } from './chat-tab-found-words.js';
import { authorName, alongText, canWrite, cardForChannel, chatLocation, directWith, isDirect, newsByThread, newsInThreads, OPERATOR, ownKey, threadStatus, needsYou, toConfirm } from './chat-tab-model.js';
import { Activity, agentStatus } from './chat-tab-agents.js';
import { StuckBar } from './chat-tab-stuck.js';
import { allowedIn, ChannelMenu } from './chat-tab-manage.js';
import { MembersButton } from './chat-tab-members.js';
import { FilterButton, rowStays, withoutWords } from './chat-tab-filter.js';
import { ChannelSearch, SearchButton } from './chat-tab-search-row.js';
import { noteGroup } from './chat-tab-spawn.js';
import { MuteButton } from './chat-tab-mute.js';
import { MailboxHead } from './chat-tab-mailboxes.js';
import { DirectGroups, groupsWith, StewardMark } from './chat-tab-direct.js';
import { PlaceMenu, useReading } from './chat-tab-short.js';
import { StartDirect } from './chat-tab-offline.js';
import { Button, Input } from './ui-components.js';
import { NotAdded } from './chat-tab-who.js';
import { ReplyContext, startReply } from './chat-tab-reply.js';
import { copying, NewThreadPanel, stopCopying } from './chat-tab-new-thread.js';

const html = htm.bind(h);

function FeedState({ feed, label, onRetry }) {
  const { phase, error } = feed.view.value;
  if (phase !== 'ready') {
    return html`<${AsyncLoadState} label=${label} retry=${onRetry} request=${{ phase, hasLoaded: false, error: error?.message || null }} />`;
  }
  return error ? html`<p class="chat-stale" role="status">No news at the moment: ${error.message}. Trying again.</p>` : null;
}

// channelFacts is the line beside a channel's name. ids are those in it (useChannelMembers): with
// its guests, and without who is gone. A direct message has the agent's groups first.
export function channelFacts(channel, snapshot, ids) {
  const groups = groupsWith(channel, snapshot);
  return [groups.length > 2 ? `${groups[0]} +${groups.length - 1}` : groups.join(', '), ...factsOf(channel, snapshot, ids)].filter(Boolean).join(' · ');
}

// openThreads is how many of the channel's threads are not done, '' for none.
export const openThreads = ({ open_threads: count = 0 }) => (count ? `${count} open ${count === 1 ? 'thread' : 'threads'}` : '');

// Facts is that line at the top of a channel, where the open threads lead to their list.
function Facts({ channel, snapshot, ids, onThreads }) {
  const threads = openThreads(channel);
  const facts = factsOf(channel, snapshot, ids);
  return html`<span class="chat-facts">${facts.map((fact, index) => (fact === PLACE ? html`<span class="chat-fact-place">${fact} · </span>` : html`${index > 0 && facts[index - 1] !== PLACE && ' · '}${fact === threads && onThreads
    ? html`<button data-ui-exempt type="button" class="chat-open-threads" title="Show them" onClick=${() => onThreads(threadsItem({ in: channel.id }))}>${fact}</button>` : fact}`))}</span>`;
}

// PLACE gives way before the agent's state does.
const PLACE = 'direct message';

function factsOf(channel, snapshot, ids) {
  if (isDirect(channel)) {
    const other = (snapshot?.agents || []).find((agent) => agent.agent_id === directWith(channel.address));
    return [...(!directWith(channel.address) ? ['direct message between two agents', 'reading along'] : [PLACE, statusWords(aboutOf(directWith(channel.address)).status), agentStatus(other)?.text || 'offline']), openThreads(channel)].filter(Boolean);
  }
  const here = new Set(ids);
  const members = (snapshot?.agents || []).filter((agent) => here.has(agent.agent_id));
  const maker = channel.created_by === OPERATOR ? 'you'
    : (snapshot?.agents || []).find((agent) => agent.agent_id === channel.created_by)?.title;
  return [
    channel.no_group ? 'in no group' : channel.kind === 'topic' && channel.group && `under ${channel.group}`,
    channel.private ? 'private' : 'open',
    channel.links_in?.length > 0 && `also ${channel.links_in.length > 2 ? `${channel.links_in.length} groups` : channel.links_in.join(' and ')} by a link`,
    members.length > 0 && `${members.length} ${members.length === 1 ? 'member' : 'members'}, ${members.filter((agent) => agent.online).length} online`,
    openThreads(channel),
    channel.kind === 'topic' && maker && `made by ${maker}`,
    channel.read_only && 'archived, read only',
    channel.along === 'private' && 'reading along',
  ].filter(Boolean);
}

// usePlaces are the threads with news in what a feed has of its channel.
export function usePlaces(channel, feed, openThread = '') {
  const { posts, older, newer, filter } = feed.view.value;
  return useMemo(() => threadPlaces(channel?.unread, openThread, { posts, older, newer, filter }), [channel?.unread, openThread, posts, older, newer, filter]);
}

// ThreadNews leads to the answers for the operator in a channel's threads, which can
// be far up: one thread with each click. The other button marks all as read.
// The arrows only scroll to them (chat-tab-news.js).
export function ThreadNews({ channel, openThread = '', onThread, actions, places = [], jump }) {
  const news = newsInThreads(channel.unread, openThread);
  return news && html`<span class="chat-news-group"><${Button} size="sm" class="chat-thread-news" title=${`${news.text} ${news.where}: open the one that has waited longest`} onClick=${() => onThread(news.next)}>${news.text}<span class="chat-thread-news-where"> ${news.where}</span><//><${Arrows} places=${places} jump=${jump} unread=${channel.unread} /></span>
    <${Button} size="sm" title="The channel and all its threads" onClick=${() => actions.readAll(channel)}>Mark all read<//>`;
}

// Bottom is where a pane is written in, or why it is not.
function Bottom({ channel, thread = '', placeholder, writing, endRef, upRef, snapshot = null, takeFocus = null }) {
  useEffect(() => noteGroup(channel), [channel?.id]);
  if (!channel) return null;
  const unsent = () => {
    const { text } = writing.drafts.of(thread || ownKey(channel)).value;
    return text.trim() && html`<div class="chat-unsent">${channel.along ? 'Not sent' : 'Not confirmed'}: <span>${text}</span></div>`;
  };
  if (channel.along && !channel.read_only) {
    return html`${writing.about && html`${writing.phone && html`<${StuckBar} about=${writing.about} />`}<div class="chat-below"><${Activity} about=${writing.about} onMembers=${writing.onMembers} bar=${!!writing.phone} /></div>`}<div class="chat-read-only chat-reads-along"><span>👁 ${thread ? 'You are reading along.' : alongText(channel)}${unsent()}</span>
      ${!thread && channel.along !== 'direct' && html`<${Button} size="sm" onClick=${() => writing.actions.join(channel)}>Join<//>`}</div>`;
  }
  if (!canWrite(channel)) {
    return html`<div class="chat-read-only chat-is-archived"><span>This channel is archived. It can be read, not written in.${unsent()}</span>
      ${!thread && allowedIn(channel, snapshot).reopen && html`<${Button} size="sm" variant="primary" onClick=${() => writing.actions.reopen(channel)}>Open it again<//>`}</div>`;
  }
  return html`<${Composer} at=${thread || ownKey(channel)} place=${ownKey(channel)} version=${channel.version} takeFocus=${takeFocus} focusNow=${!takeFocus && !thread && isDirect(channel) && !channel.version} channel=${channel.id} thread=${thread} placeholder=${placeholder} ...${writing} onSend=${() => endRef.current?.()} onUp=${(sent) => upRef.current?.(sent)}
    onSpawn=${writing.actions.spawnWith && writing.actions.spawnsFrom(channel) ? (draft, taken) => writing.actions.spawnWith(channel, thread, draft, taken) : null} />`;
}

// useReply is for ReplyContext, the same as long as one can write: a row is not drawn again for it.
function useReply(writing, channel, open = null) {
  const now = useRef(null);
  now.current = (post) => { open?.(post); startReply({ post, drafts: writing.drafts, people: writing.people, direct: isDirect(channel) }); };
  return useMemo(() => (writing ? (post) => now.current(post) : null), [!!writing]);
}

// nothingYet says what one does in a channel where nobody has written.
const nothingYet = (channel) => (!canWrite(channel) ? 'Nothing here yet.'
  : isDirect(channel) ? 'Nothing here yet. The agent gets what you write.' : 'Nothing here yet. Write to all here, or name an agent with @ to wake it.');

// titled is the channel with the name that the list gives it (asInList).
// focus is the post that a hit opened. via is the page that the channel was opened from, if
// any, and onResults goes back there.
export function ChannelPane({ channel, feed, fresh, focus = null, snapshot, openThread, openPost = null, opening = null, takeFocus = null, onThread, onBack, via = '', onResults, onThreads = null, onRetry, onManage = null, writing, online, here, filter = null, mainOf = null, onOpen = null, titled = channel, jump: given = null }) {
  const end = useRef(null);
  const last = useRef(null);
  const own = useJump();
  const jump = given || own;
  useWanted(jump, channel?.id, openThread);
  const places = usePlaces(channel, feed, openThread);
  const counts = feed.view.value.filter;
  const reading = useReading();
  // It opens the thread, whose field is the one that is filled in.
  const reply = useReply(canWrite(channel) && writing, channel, (post) => { if (openThread !== post.id) onThread(post.id); });
  return html`<${ReplyContext.Provider} value=${reply}><section class="chat-pane chat-channel-pane" aria-label=${channel ? `Channel ${channel.name}` : 'Channel'}>
    <div class="chat-head"><div class="chat-head-name">
      ${via ? html`<${ResultsButton} via=${via} onResults=${onResults} />`
        : html`<${Button} size="sm" class="chat-back" onClick=${onBack} aria-label="Back to the channels">‹<//>`}
      ${channel && html`<h2 class="chat-title"><span class="chat-title-card" ...${cardForChannel(channel, { click: true })} role="button" tabindex="0" title=${titled.full ? `${titled.full}: details` : 'Details'}><${ChannelMark} channel=${channel} online=${online} /> ${titled.name}</span></h2>
        <${StewardMark} channel=${titled} />
        <div class="chat-head-about"><${DirectGroups} channel=${channel} snapshot=${snapshot} mainOf=${mainOf} onOpen=${onOpen} />
          <${Facts} channel=${channel} snapshot=${snapshot} ids=${writing.about} onThreads=${onThreads} /></div>`}
      </div>
      ${channel && html`<div class="chat-head-tools">
        ${canWrite(channel) && isDirect(channel) && writing.offline && html`<${StartDirect} at=${ownKey(channel)} offline=${writing.offline} />`}
        ${isDirect(channel) && writing.mailbox && html`<${MailboxHead} box=${writing.mailbox} limit=${writing.limit} />`}
        <${ThreadNews} channel=${channel} openThread=${openThread} onThread=${onThread} actions=${writing.actions} places=${places} jump=${jump} />
        ${onThreads && channel.version > 0 && html`<${ThreadsButton} channel=${channel} onThreads=${onThreads} />`}
        ${filter && channel.version > 0 && html`${!filter.searching && html`<${FilterButton} ...${filter} hidden=${counts?.hidden_new} open=${filter.open || rowStays(filter.item)} />`}<${SearchButton} filter=${filter} />`}
        <${MembersButton} writing=${writing} />
        ${(!isDirect(channel) || (directWith(channel.address) && channel.version > 0)) && onManage && html`<${ChannelMenu} channel=${channel} feed=${feed} snapshot=${snapshot} actions=${writing.actions} onManage=${onManage} />`}</div>`}
    </div>
    <${NotAdded} channel=${channel} actions=${writing.actions} />
    ${channel?.description && html`<p class="chat-description">${channel.description}</p>`}
    ${filter && channel?.version > 0 && html`<${ChannelSearch} filter=${filter} channel=${channel} name=${titled.name} counts=${counts} phone=${!!writing.phone} />`}
    <${FeedState} feed=${feed} label="Posts" onRetry=${onRetry} />
    ${feed.view.value.phase === 'ready' && html`<${PostList} of=${channel?.id} reading=${reading} feed=${feed} fresh=${fresh} focus=${focus} here=${here} news=${newsByThread(channel?.unread)} label=${`Posts in ${channel?.name || 'the channel'}`} openThread=${openThread} openPost=${openPost} opening=${opening} onThread=${onThread} places=${places} jump=${jump} marks=${!writing.phone}
      writing=${canWrite(channel) ? writing : null} endRef=${end} upRef=${last}
      empty=${html`<p class="ui-empty chat-none">${filter?.item ? (withoutWords(filter.item) ? 'No post fits the filter.' : 'Nothing found with these words.') : nothingYet(channel)}</p>`} />
      <${Bottom} channel=${channel} placeholder=${`Message ${isDirect(channel) ? '' : '# '}${channel?.name || ''}`} writing=${writing} endRef=${end} upRef=${last} snapshot=${snapshot} takeFocus=${takeFocus} />`}
  </section><//>`;
}

// mute is the thread's, and onMute opens the form for it. onShow goes to its post in the channel.
export function ThreadPane({ thread = '', mute = null, onMute = null, onShow = null, feed, fresh = null, focus = null, along, via = '', onResults, onClose, onRetry, writing, here }) {
  const { first, phase, posts, channel: read } = feed.view.value;
  // What waits for the operator they can answer, wherever it is.
  const channel = read && { ...read, along: needsYou(first?.state) && along !== 'direct' ? '' : along };
  const mine = canWrite(channel) ? writing : null;
  const reading = useReading();
  const reply = useReply(mine, channel);
  const can = settling(first, channel);
  const count = first?.state?.replies ?? posts.length;
  // The focus goes along: in a narrow window the button that opened the thread
  // is out of sight, and Esc is for whoever has the focus.
  const [words, setWords] = useState(null);
  const field = useRef(null);
  const query = words?.trim().toLowerCase() || '';
  const matches = (post) => post && !post.deleted_at && [post.body, post.title, post.state?.name, authorName(post)].some((text) => text?.toLowerCase().includes(query));
  const results = useMemo(() => query ? posts.filter(matches) : posts, [query, posts]);
  useFoundWords(field, query, true);
  const rootMatch = !query || !!matches(first);
  const { older, newer, loadingOlder, loadingNewer, error } = feed.view.value;
  useEffect(() => {
    if (!query || error || loadingOlder || loadingNewer) return;
    if (older) void feed.loadOlder();
    else if (newer) void feed.loadNewer();
  }, [feed, query, older, newer, loadingOlder, loadingNewer, error]);
  const searching = words !== null;
  useEffect(() => { if (searching) field.current?.focus(); }, [searching]);
  const pane = useRef(null);
  const closeSearch = () => {
    setWords(null);
    pane.current?.focus({ preventScroll: true });
  };
  const cancel = (event) => {
    if (searching && event.key === 'Escape' && !event.isComposing && !event.defaultPrevented) {
      event.preventDefault();
      closeSearch();
    }
  };
  // Leaving the thread ends the ticking in it.
  const its = useRef(thread); // also when it is left before it is there
  its.current = first?.id || its.current;
  useEffect(() => () => { if (its.current) stopCopying(its.current); }, []);
  const picked = writing.picks?.picks.value;
  const status = withPicks(first?.state, first?.id, writing.picks);
  const sending = useMemo(() => sendingIn(writing.picks, first, posts), [picked, first, posts]);
  const end = useRef(null);
  const last = useRef(null);
  useEffect(() => { pane.current?.focus({ preventScroll: true }); }, []);
  // Then the field to reply in gets it, once it is there, unless somebody has gone on to
  // something else by then. Not on the phone: the keyboard would cover the thread.
  const ready = phase === 'ready';
  useEffect(() => {
    const { activeElement, body } = globalThis.document;
    if (!ready || writing.phone || (activeElement && activeElement !== body && activeElement !== pane.current)) return;
    pane.current?.querySelector('.chat-composer :is(textarea, .cm-content)')?.focus({ preventScroll: true });
  }, [ready]);
  return html`<${ReplyContext.Provider} value=${reply}><section class="chat-pane chat-thread-pane" aria-label="Thread" tabindex="-1" ref=${pane} onKeyDown=${cancel}>
    <div class="chat-head"><div class="chat-head-name">
      ${via && html`<${ResultsButton} via=${via} onResults=${onResults} />`}
      <h2 class="chat-title">${onShow && first ? html`<button data-ui-exempt type="button" class="chat-title-go" title="Show in the channel" aria-label="Thread: show in the channel" onClick=${() => onShow(first)}>Thread</button>` : 'Thread'}</h2>
      ${status && threadStatus(status).kind !== 'open' && !toConfirm(status) && html`<${ThreadStatus} thread=${status} />`}
      </div><div class="chat-head-tools">
      ${can.propose && html`<${Button} size="sm" variant="success" class="chat-think-done" title="Whoever began it confirms, or says what is missing" onClick=${() => { proposing.value = first.id; }} aria-label="I think it’s done"><span class="chat-head-wide">I think it’s done</span><span class="chat-head-slim">Done?</span><//>`}
      ${can.mark && html`<${Button} size="sm" variant=${can.mark === 'reopen' || first.author !== OPERATOR ? '' : 'success'} class="chat-done" onClick=${() => writing.actions.setDone(first.id, can.mark === 'done')}>${can.mark === 'reopen' ? 'Reopen' : can.propose ? 'Mark done' : '✓ Mark done'}<//>`}
      ${onMute && first && !along && html`<${MuteButton} mute=${mute} what="thread" onMute=${() => onMute(first.id)} />`}
      ${ready && html`<${SearchButton} where="thread" filter=${{ searching, onSearch: (on) => on ? setWords('') : closeSearch() }} />`}
      <${MembersButton} writing=${writing} />
      ${!writing.phone && ready && first && html`<${PlaceMenu} place=${first.id} feed=${feed} what="thread" items=${[...doneItems(first, can, writing.actions), ...(channel && writing.actions.copyLink ? [{ key: 'link', label: 'Copy link', run: () => writing.actions.copyLink(chatLocation(channel.id, first.id)) }] : [])]} />`}
      <${Button} size="sm" class="chat-close" onClick=${onClose} aria-label="Close this pane" title="Close this pane (Esc)">✕<//>
    </div></div>
    ${searching && html`<div class="chat-channel-search">
      <span class="chat-search-field"><span class="chat-search-sign" aria-hidden="true">🔍</span>
        <${Input} size="sm" domRef=${field} type="search" value=${words} placeholder="Filter this thread" aria-label="Filter this thread" autocomplete="off"
          onInput=${(event) => setWords(event.target.value)} />
      </span>
      <span role="status">${query && (error ? 'Incomplete' : older || newer ? 'Searching…' : results.length + Number(rootMatch) || 'No matches')}</span>
      <${Button} size="sm" onClick=${closeSearch} aria-label="Close thread search">✕<//>
    </div>`}
    ${mine && html`<${ProposeLine} first=${first} actions=${mine.actions} phone=${!!writing.phone} />`}
    <${ToConfirm} first=${first} actions=${can.confirm ? writing.actions : null} />
    <${FeedState} feed=${feed} label="Thread" onRetry=${onRetry} />
    ${ready && first && writing.actions.newThread && copying.value?.thread === first.id && html`<${NewThreadPanel} key="copying" feed=${feed} actions=${writing.actions} canFold=${!!mine} phone=${!!writing.phone} />`}
    ${phase === 'ready' && html`<${PostList} query=${query} matches=${query ? results : null} onMatch=${closeSearch} of=${first?.id} reading=${reading} feed=${feed} fresh=${fresh} focus=${focus} here=${here} fromNew label="Replies" since=${first?.created_at} writing=${mine} endRef=${end} upRef=${last} anchor=${first} sending=${sending}
      before=${rootMatch && first && html`<div class="chat-first"><${PostRow} root post=${first} writing=${mine && { ...mine, offline: null }} />
        ${!query && html`<div class="chat-day" role="separator"><span>${count ? `${count} ${count === 1 ? 'reply' : 'replies'}` : 'No replies yet'}</span></div>`}</div>`} />
      <${Bottom} channel=${channel} thread=${first?.id} placeholder="Reply in thread" writing=${writing} endRef=${end} upRef=${last} />`}
  </section><//>`;
}
