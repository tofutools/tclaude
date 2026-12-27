// chat-marks.js -- the chat's marks outside its own tab: on a group's line and
// an agent's row in Groups, and the line in Messages. What they say and where a
// click leads is here and nowhere else; what counts as new is unreadOf's
// (chat-tab-model.js) and the daemon's (snapshot.chat, chat_marks.go). While the
// chat is off the snapshot has no chat and nothing shows.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { createChatAPI } from './chat-tab-api.js';
import { asYou, chatLocation, postTitle, unreadOf, waitedFor, calledHere } from './chat-tab-model.js';
import { NARROW } from './chat-tab-state.js';
import { fleetOwnName } from './fleet-merged-model.js';
import { useDismissablePopover } from './hover-popover.js';
import { toPath } from './nav-history-core.js';
import { usePanelPlacement } from './pr-checks-hover.js';
import { Button, uiButtonClass } from './ui-components.js';

const html = htm.bind(h);
const api = createChatAPI();
const NOTHING = { posts: 0, named: 0 };

// chatMark is what a mark says of `unread` ({ posts, named }), null when nothing
// is new. Amber (`you`) is for the operator: named, asked, or a direct message.
export function chatMark(unread) {
  const { isNew, named, text } = unreadOf(unread);
  if (!isNew && !named) return null;
  const { posts } = unread;
  return {
    you: named > 0,
    text: [named > 0 && '@you', isNew && `${posts} new`].filter(Boolean).join(' · '),
    label: [text, isNew && `${posts} new ${posts === 1 ? 'post' : 'posts'}`].filter(Boolean).join(', '),
  };
}

// What is new in a group of this node, and from one agent.
export const groupNews = (snapshot, group) => (group.fleet_node && !group.fleet_node.local ? null : snapshot?.chat?.groups?.[fleetOwnName(group)]);
export const agentNews = (snapshot, member) => snapshot?.chat?.agents?.[member.agent_id];

// newsLocation is where a post is: its thread, or its channel. One that names the
// operator opens as a thread also when nobody answered yet, as it can be far up;
// not in a narrow window, where a thread covers the channel and the post would
// stay unread.
const isNarrow = () => !!globalThis.matchMedia?.(NARROW)?.matches;
export const newsLocation = ({ channel, thread, post, named }, narrow = isNarrow()) => chatLocation(channel, thread || (named && !narrow ? post : ''));

async function navigate(path) {
  const { navigateToPath } = await import('./nav-history.js');
  return navigateToPath(path);
}

// ChatLink opens a place in the chat. A modified click is the browser's.
function ChatLink({ to, onOpen, children, ...props }) {
  const path = toPath(to);
  return html`<a ...${props} href=${path} draggable=${false} onClick=${(event) => {
    event.stopPropagation();
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
    event.preventDefault();
    onOpen?.();
    void navigate(path);
  }}>${children}</a>`;
}

const chipClass = (mark) => `chat-mark ui-tag ui-tag-${mark?.you ? 'warn' : 'accent'}`;

export function AgentChatMark({ member, snapshot }) {
  const news = agentNews(snapshot, member);
  const mark = chatMark(news);
  if (!mark) return null;
  const label = `${mark.label} from ${member.title || member.agent_id}: open in the chat`;
  return html`<${ChatLink} class=${chipClass(mark)} to=${newsLocation(news)} title=${label} aria-label=${label}>💬 ${mark.text}<//>`;
}

function NewsRow({ row, onOpen }) {
  const { post } = row;
  const text = asYou(postTitle(post.body), post.mentions) || post.files?.map((file) => file.filename).join(', ') || 'A post';
  return html`<li><${ChatLink} class="chat-news-row" onOpen=${onOpen} to=${newsLocation({ ...row, post: post.id })}>
    <span class="chat-news-facts">${row.private ? '🔒' : '#'} ${row.channel_name} · ${waitedFor(post.created_at)}${row.new > 1 ? ` · ${row.new} new` : ''}
      ${row.waits ? html` <span class=${chipClass({ you: true })}>◆ waiting for you</span>` : row.named ? html` <span class=${chipClass({ you: true })}>@you</span>` : null}</span>
    <span class="chat-news-text"><strong>${calledHere(post.author, post.author_name) || post.author}</strong> ${text}</span>
  <//></li>`;
}

// NewsWindow is the small window on a group's mark: its newest conversations with
// something new. It reads them when it opens, and again when the counts change.
function NewsWindow({ group, unread, close, panelRef, placement, source }) {
  const [news, setNews] = useState({ phase: 'loading', rows: [], channels: [], error: null });
  const [marking, setMarking] = useState(false);
  const live = useRef(true);
  useEffect(() => () => { live.current = false; }, []);
  const load = async () => {
    try {
      const next = await source.unread(fleetOwnName(group));
      if (live.current) setNews({ phase: 'ready', error: null, ...next });
    } catch (error) {
      if (live.current) setNews((now) => ({ ...now, phase: now.phase === 'ready' ? 'ready' : 'error', error }));
    }
  };
  useEffect(() => { void load(); }, [unread.posts, unread.named]);
  // Only what the window was told of: a post that comes meanwhile stays new.
  const markAll = async () => {
    setMarking(true);
    try {
      for (const { channel, seq } of news.channels) await source.read({ channel, seq, all: true });
      if (live.current) close('read');
    } catch (error) {
      if (live.current) { setMarking(false); setNews((now) => ({ ...now, error })); }
    }
  };
  const style = placement && !placement.hidden
    ? `top:${placement.top}px;left:${placement.left}px;max-height:${placement.maxHeight}px;${placement.placement === 'above' ? 'transform:translateY(-100%)' : ''}`
    : 'visibility:hidden';
  return html`<div ref=${panelRef} class="chat-news ui-popover" role="dialog" aria-label=${`New in the chat of ${fleetOwnName(group)}`} style=${style}>
    ${news.phase !== 'ready' && html`<${AsyncLoadState} label="New posts" retry=${load} request=${{ phase: news.phase, hasLoaded: false, error: news.error?.message || null }} />`}
    ${news.phase === 'ready' && html`<ul class="chat-news-list">${news.rows.map((row) => html`<${NewsRow} key=${row.post.id} row=${row} onOpen=${close} />`)}</ul>`}
    ${news.phase === 'ready' && !news.rows.length && html`<p class="ui-empty chat-news-none">Everything is read.</p>`}
    ${news.phase === 'ready' && news.error && html`<p class="ui-error" role="alert">${news.error.message}</p>`}
    <div class="chat-news-foot">
      <${ChatLink} class=${uiButtonClass({ variant: 'primary', size: 'sm' })} to=${chatLocation(news.main || '')} onOpen=${close}>Open # ${fleetOwnName(group)}<//>
      <${Button} size="sm" disabled=${marking || !news.channels.length} onClick=${markAll}>Mark all read<//>
    </div>
  </div>`;
}

export function GroupChatMark({ group, snapshot, source = api }) {
  const [open, setOpen] = useState(false);
  const root = useRef(null);
  const panel = useRef(null);
  const { placement } = usePanelPlacement(root, panel, open);
  // The focus goes back to the mark, or to the group when all is read and the
  // mark goes with it.
  const close = (why) => {
    // The pressed button is disabled while it works, which drops its focus.
    const { activeElement, body } = globalThis.document;
    if (root.current?.contains(activeElement) || (why === 'read' && activeElement === body)) {
      const box = root.current.closest('.group-summary');
      (why === 'read' && box ? box.querySelector('.group-toggle') : root.current.querySelector('button'))?.focus();
    }
    setOpen(false);
  };
  useDismissablePopover(root, open, close);
  const unread = groupNews(snapshot, group);
  const mark = chatMark(unread);
  // An open window stays while its last post is read somewhere else.
  if (!mark && !(open && snapshot?.chat)) return null;
  const label = `Chat of ${fleetOwnName(group)}: ${mark?.label || 'everything is read'}`;
  return html`<span ref=${root} class="chat-mark-root" onClick=${(event) => event.stopPropagation()}>
    <button data-ui-exempt type="button" class=${chipClass(mark)} title=${label} aria-label=${label} aria-haspopup="dialog" aria-expanded=${open}
      onClick=${() => setOpen(!open)}>💬 ${mark?.text || 'read'}</button>
    ${open && html`<${NewsWindow} group=${group} unread=${unread || NOTHING} close=${close} panelRef=${panel} placement=${placement} source=${source} />`}
  </span>`;
}

// ChatLine is the way from Messages to the chat.
export function ChatLine({ snapshot }) {
  if (!snapshot?.chat) return null;
  const { isNew, named } = unreadOf(snapshot.chat.unread);
  const mark = chatMark(snapshot.chat.unread);
  const label = ['Chat', mark?.label].filter(Boolean).join(', ');
  return html`<${ChatLink} class="mail-chat-line" to=${chatLocation()} title=${label} aria-label=${label}>
    <span class="mail-chat-name">💬 Chat ↗</span>
    ${named > 0 && html`<span class=${chipClass({ you: true })}>@you ${named}</span>`}
    ${isNew && html`<span class=${chipClass()}>${snapshot.chat.unread.posts}</span>`}
  <//>`;
}
