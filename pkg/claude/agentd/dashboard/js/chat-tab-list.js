// chat-tab-list.js -- the Chat tab's list on the left: every group's main
// channel, and the group's other channels under it.

import { h } from 'preact';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { CHAT_WAITING, channelTree, unreadOf, waitingText } from './chat-tab-model.js';

const html = htm.bind(h);

// ForYouCount is the amber number: what waits for the operator, or names them.
export const ForYouCount = ({ count, text, inTab = false }) => (count > 0 ? html`<span class=${`${inTab ? 'tab-badge ' : ''}ui-badge ui-badge-warn`} title=${text} aria-label=${text}>${count > 99 ? '99+' : count}</span>` : null);

export const channelMark = (channel) => (channel.private ? '🔒' : '#');

// A modified click is the browser's: what it opens in a tab of its own.
const opens = (open) => (event) => {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
  event.preventDefault();
  open();
};

function ChannelRow({ channel, current, hrefOf, onOpen, topic = false }) {
  const { isNew, named, text } = unreadOf(channel.unread);
  const news = isNew && !current;
  const label = [channel.name, news && 'new posts', text].filter(Boolean).join(', ');
  return html`<a class=${`chat-channel${topic ? ' chat-channel-topic' : ''}${news ? ' chat-channel-new' : ''}`} href=${hrefOf(channel.id)} onClick=${opens(() => onOpen(channel.id))}
    aria-current=${current ? 'page' : null} aria-label=${label} title=${channel.description || null}>
    <span class="chat-channel-mark" aria-hidden="true">${channelMark(channel)}</span>
    <span class="chat-channel-name">${channel.name}</span>
    <${ForYouCount} count=${named} text=${text} />
  </a>`;
}

// moveInList steps through the rows with the arrow keys, Home and End.
function moveInList(event) {
  const rows = [...event.currentTarget.querySelectorAll('.chat-channel')];
  const at = rows.indexOf(event.target);
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: rows.length - 1 }[event.key];
  if (at < 0 || to === undefined) return;
  event.preventDefault();
  rows[Math.max(0, Math.min(rows.length - 1, to))].focus();
}

export function ChannelList({ list, current, waiting, hrefOf, onOpen, onWaiting, onRetry }) {
  const row = (channel, topic) => html`<${ChannelRow} key=${channel.id} channel=${channel} topic=${topic}
    current=${channel.id === current} hrefOf=${hrefOf} onOpen=${onOpen} />`;
  return html`<nav class="chat-list" aria-label="Channels" onKeyDown=${moveInList}>
    <a class="chat-channel chat-channel-waiting" href=${hrefOf(CHAT_WAITING)} onClick=${opens(onWaiting)} aria-current=${current === CHAT_WAITING ? 'page' : null}>
      <span class="chat-channel-mark" aria-hidden="true">◆</span>
      <span class="chat-channel-name">Waiting for you</span>
      <${ForYouCount} count=${waiting} text=${waitingText(waiting)} />
    </a>
    <h2 class="chat-list-heading ui-eyebrow">Groups</h2>
    ${list.phase !== 'ready' && html`<${AsyncLoadState} label="Channels" retry=${onRetry}
      request=${{ phase: list.phase, hasLoaded: false, error: list.error?.message || null }} />`}
    ${list.phase === 'ready' && !list.channels.length && html`<p class="ui-empty chat-none">No group yet. Every group gets a channel here.</p>`}
    ${channelTree(list.channels).map((entry) => html`<div class="chat-group" key=${entry.group}>
      ${entry.main && row(entry.main, false)}
      ${entry.topics.map((channel) => row(channel, true))}
    </div>`)}
  </nav>`;
}
