// chat-tab-you.js -- the operator's own card: which node this is, and the ways to what is
// theirs in the chat. It is the card of chat-tab-card.js, and the phone's sheet.

import { h } from 'preact';
import htm from 'htm';
import { authorLook, CHAT_SEARCH, CHAT_THREADS, CHAT_WAITING, newsInThreads, OPERATOR, ownChannels, waitingCount } from './chat-tab-model.js';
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

// newsOf is where a channel has what is new for the operator: in a thread, or in the
// channel itself.
function newsOf(channel) {
  const inThreads = Object.values(channel.unread.threads || {}).reduce((sum, { named }) => sum + named, 0);
  return { channel: channel.id, thread: channel.unread.named > inThreads ? '' : newsInThreads(channel.unread)?.next || '' };
}

// operatorItems are the ways from the card. What there is none of is left out. onPush
// opens where it is set what is pushed: only on the node's own page.
export function operatorItems({ chat, channels, open = {}, show, onPush, remote = !!remoteNodeID() }) {
  // What is open already is no place to go to: a post there can be marked unread.
  const isOpen = (channel) => [channel.id, channel.address].includes(open.channel) && newsOf(channel).thread === (open.thread || '');
  const news = ownChannels(channels).filter((channel) => channel.unread?.named > 0 && !isOpen(channel));
  return [
    waitingCount(chat) > 0 && { key: 'waiting', label: 'Waiting for you', count: waitingCount(chat), run: () => show({ page: CHAT_WAITING }) },
    news.length > 0 && { key: 'news', label: 'New for you', count: news.reduce((sum, { unread }) => sum + unread.named, 0), title: 'Go to the first of them', run: () => show(newsOf(news[0])) },
    { key: 'threads', label: 'Threads', run: () => show({ page: CHAT_THREADS, item: '', again: true }) },
    { key: 'posts', label: 'Your posts', run: () => show({ page: CHAT_SEARCH, item: searchItem({ messages: true, from: OPERATOR }), again: true }) },
    !remote && { key: 'push', label: 'Notifications…', title: 'What is pushed to your devices, posts in the chat too', opens: true, run: onPush },
  ].filter(Boolean);
}
