// chat-tab-you.js -- the operator's own card: which node this is, and the ways to what is
// theirs in the chat. It is the card of chat-tab-card.js, and the phone's sheet.

import { h } from 'preact';
import htm from 'htm';
import { authorLook, CHAT_SEARCH, CHAT_THREADS, CHAT_WAITING, newsInThreads, OPERATOR, ownChannels } from './chat-tab-model.js';
import { searchItem } from './chat-tab-search.js';
import { remoteNodeID } from './fleet-model.js';
import { fleetState } from './fleet-state.js';
import { nodeChipView } from './phone-node-picker.js';

const html = htm.bind(h);

export function OperatorDetails({ fleet = fleetState }) {
  const node = nodeChipView(fleet?.view.value);
  const { initials, look } = authorLook(OPERATOR);
  return html`<div class="chat-card-you"><span class=${`chat-avatar chat-avatar-${look}`} aria-hidden="true">${initials}</span>
    <div><h2 class="chat-card-name">operator (you)</h2>
      ${node && html`<p class="chat-card-groups"><small>${node.local ? 'on this node, ' : 'on '}${node.name}</small></p>`}</div></div>`;
}

// firstNews is where the first channel with something new for the operator has it: in a
// thread, or in the channel itself.
function firstNews(channels) {
  const channel = channels.find((entry) => entry.unread?.named > 0);
  if (!channel) return null;
  const inThreads = Object.values(channel.unread.threads || {}).reduce((sum, { named }) => sum + named, 0);
  return { channel: channel.id, thread: channel.unread.named > inThreads ? '' : newsInThreads(channel.unread)?.next || '' };
}

// operatorItems are the ways from the card. What there is none of is left out. onPush
// opens where it is set what is pushed: only on the node's own page.
export function operatorItems({ chat, channels, show, onPush, remote = !!remoteNodeID() }) {
  const own = ownChannels(channels);
  const named = own.reduce((sum, { unread }) => sum + (unread?.named || 0), 0);
  const news = firstNews(own);
  return [
    chat?.waiting > 0 && { key: 'waiting', label: 'Waiting for you', count: chat.waiting, run: () => show({ page: CHAT_WAITING }) },
    news && { key: 'news', label: 'New for you', count: named, title: 'Go to the first of them', run: () => show(news) },
    { key: 'threads', label: 'Threads', run: () => show({ page: CHAT_THREADS, item: '', again: true }) },
    { key: 'posts', label: 'Your posts', run: () => show({ page: CHAT_SEARCH, item: searchItem({ messages: true, from: OPERATOR }), again: true }) },
    !remote && { key: 'push', label: 'Notifications…', title: 'What is pushed to your devices, posts in the chat too', opens: true, run: onPush },
  ].filter(Boolean);
}
