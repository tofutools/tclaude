// chat-tab-list.js -- the Chat tab's list on the left: every group's main
// channel, and the group's other channels under it.

import { h } from 'preact';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { channelTree } from './chat-tab-model.js';

const html = htm.bind(h);

export const channelMark = (channel) => (channel.private ? '🔒' : '#');

function ChannelRow({ channel, current, hrefOf, onOpen, topic = false }) {
  const onClick = (event) => {
    // A modified click is the browser's: the channel in a tab of its own.
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
    event.preventDefault();
    onOpen(channel.id);
  };
  return html`<a class=${`chat-channel${topic ? ' chat-channel-topic' : ''}`} href=${hrefOf(channel.id)} onClick=${onClick}
    aria-current=${current ? 'page' : null} title=${channel.description || null}>
    <span class="chat-channel-mark" aria-hidden="true">${channelMark(channel)}</span>
    <span class="chat-channel-name">${channel.name}</span>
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

export function ChannelList({ list, current, hrefOf, onOpen, onRetry }) {
  const row = (channel, topic) => html`<${ChannelRow} key=${channel.id} channel=${channel} topic=${topic}
    current=${channel.id === current} hrefOf=${hrefOf} onOpen=${onOpen} />`;
  return html`<nav class="chat-list" aria-label="Channels" onKeyDown=${moveInList}>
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
