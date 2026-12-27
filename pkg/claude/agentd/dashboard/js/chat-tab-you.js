// chat-tab-you.js -- the operator's own card: which node this is, and the ways to what is
// theirs in the chat. It is the card of chat-tab-card.js, and the phone's sheet.

import { h } from 'preact';
import htm from 'htm';
import { CHAT_SEARCH, CHAT_THREADS, CHAT_WAITING, newsInThreads, OPERATOR, ownChannels, waitingCount } from './chat-tab-model.js';
import { ProfileHead } from './chat-tab-card-head.js';
import { aboutOf, operatorName, OperatorMark } from './faces.js';
import { searchItem } from './chat-tab-search.js';
import { remoteNodeID } from './fleet-model.js';
import { fleetState } from './fleet-state.js';
import { nodeChipView } from './phone-node-picker.js';

const html = htm.bind(h);

export function OperatorDetails({ fleet = fleetState }) {
  const node = nodeChipView(fleet?.view.value);
  const name = operatorName();
  return html`<${ProfileHead} id=${OPERATOR} title=${name ? html`${name} <${OperatorMark} /> <small>operator (you)</small>` : 'operator (you)'}
    under=${node && html`<p class="chat-card-groups"><small>${node.local ? 'on this node, ' : 'on '}${node.name}</small></p>`} />`;
}

// newsOf is where a channel has what is new for the operator: in a thread, or in the
// channel itself.
function newsOf(channel) {
  const inThreads = Object.values(channel.unread.threads || {}).reduce((sum, { named }) => sum + named, 0);
  return { channel: channel.id, thread: channel.unread.named > inThreads ? '' : newsInThreads(channel.unread)?.next || '' };
}

// operatorItems are the ways from the card. What there is none of is left out. onPush
// opens where it is set what is pushed, onProfile the form of chat-tab-profile.js: only on the
// node's own page.
export function operatorItems({ chat, channels, open = {}, show, onPush, onProfile = null, onClearStatus = null, remote = !!remoteNodeID() }) {
  // What is open already is no place to go to: a post there can be marked unread.
  const isOpen = (channel) => [channel.id, channel.address].includes(open.channel) && newsOf(channel).thread === (open.thread || '');
  const news = ownChannels(channels).filter((channel) => channel.unread?.named > 0 && !isOpen(channel));
  return [
    !remote && onProfile && { key: 'profile', label: 'Edit your profile…', title: 'Your picture, name, a few words about you, and your status', opens: true, run: () => onProfile({ id: OPERATOR }) },
    !remote && onClearStatus && aboutOf(OPERATOR).status && { key: 'status', label: 'Clear the status', run: onClearStatus },
    waitingCount(chat) > 0 && { key: 'waiting', label: 'Waiting for you', count: waitingCount(chat), run: () => show({ page: CHAT_WAITING }) },
    news.length > 0 && { key: 'news', label: 'New for you', count: news.reduce((sum, { unread }) => sum + unread.named, 0), title: 'Go to the first of them', run: () => show(newsOf(news[0])) },
    { key: 'threads', label: 'Threads', run: () => show({ page: CHAT_THREADS, item: '', again: true }) },
    { key: 'posts', label: 'Your posts', run: () => show({ page: CHAT_SEARCH, item: searchItem({ messages: true, from: OPERATOR }), again: true }) },
    !remote && { key: 'push', label: 'Notifications…', title: 'What is pushed to your devices, posts in the chat too', opens: true, run: onPush },
  ].filter(Boolean);
}
