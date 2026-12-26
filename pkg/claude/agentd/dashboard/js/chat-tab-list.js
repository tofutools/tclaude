// chat-tab-list.js -- the Chat tab's list on the left: every group's main
// channel, and the group's other channels under it, and on
// request what the operator is not in.

import { h } from 'preact';
import { useContext, useMemo, useState } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { Button, Switch } from './ui-components.js';
import { AgentsContext, agentStatus, StatusDot } from './chat-tab-agents.js';
import { JumpField, SearchRow, useJump } from './chat-tab-jump.js';
import { ArchivedBlock } from './chat-tab-manage.js';
import { MailboxCount, mailboxText } from './chat-tab-mailboxes.js';
import { alongChannels, cardForChannel, CHAT_THREADS, CHAT_WAITING, channelTree, directChannels, directWith, isDirect, ownChannels, unreadOf, waitingText } from './chat-tab-model.js';

const html = htm.bind(h);

// ForYouCount is the amber number: what waits for the operator, or names them.
export const ForYouCount = ({ count, text, inTab = false }) => (count > 0 ? html`<span class=${`${inTab ? 'tab-badge ' : ''}ui-badge ui-badge-warn`} title=${text} aria-label=${text}>${count > 99 ? '99+' : count}</span>` : null);

export const channelMark = (channel) => (channel.private ? '🔒' : '#');

// ChannelMark is what stands before a channel's name: for a direct message,
// what the other one is doing.
export function ChannelMark({ channel, online }) {
  const agents = useContext(AgentsContext);
  if (!isDirect(channel)) return html`<span class="chat-channel-mark" aria-hidden="true">${channelMark(channel)}</span>`;
  if (channel.along) return html`<span class="chat-channel-mark" aria-hidden="true">⇄</span>`;
  if (agents.has(directWith(channel.address))) return html`<span class="chat-channel-mark"><${StatusDot} id=${directWith(channel.address)} said /></span>`;
  const on = online.has(directWith(channel.address));
  return html`<span class=${`chat-channel-mark ${on ? 'online' : 'offline'}`} title=${on ? 'online' : 'offline'} aria-hidden="true">${on ? '●' : '○'}</span>`;
}

// A modified click is the browser's: what it opens in a tab of its own.
const opens = (open) => (event) => {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
  event.preventDefault();
  open();
};

function ChannelRow({ channel, current, online, boxes, hrefOf, onOpen, topic = false, hint = '' }) {
  const status = agentStatus(useContext(AgentsContext).get(directWith(channel.address)));
  const { isNew, named, text } = unreadOf(channel.unread);
  const news = isNew && !current;
  const box = channel.along ? null : boxes.by[directWith(channel.address)];
  const label = [channel.name, hint, status?.text, news && 'new posts', text, mailboxText(box, boxes.limit)].filter(Boolean).join(', ');
  return html`<a class=${`chat-channel${topic ? ' chat-channel-topic' : ''}${news ? ' chat-channel-new' : ''}`} href=${hrefOf(channel.id)} ...${cardForChannel(channel)} onClick=${opens(() => onOpen(channel.id))}
    aria-current=${current ? 'page' : null} aria-label=${label} title=${[hint && `${channel.name}: ${hint}`, channel.description].filter(Boolean).join(' · ') || null}>
    <${ChannelMark} channel=${channel} online=${online} />
    <span class="chat-channel-name">${channel.name}${hint && html` <small>${hint}</small>`}</span>
    <${MailboxCount} box=${box} limit=${boxes.limit} />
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

const ALONG_FIRST = 10;

// AlongBlock is what the operator is not in, by itself at the end. Nothing in it is
// bold or has a number.
export function AlongBlock({ channels, row, onJoin }) {
  const [all, setAll] = useState(false);
  const { direct, private: closed, left } = alongChannels(channels);
  // Two groups can have a channel of the same name.
  const named = (channel) => ([...closed, ...left].filter((one) => one.name === channel.name).length > 1 ? { ...channel, name: `${channel.group}/${channel.name}` } : channel);
  const joinable = (channel) => html`<div class="chat-along-row" key=${channel.id}>${row(named(channel), false)}
    ${!channel.read_only && html`<${Button} size="sm" aria-label=${`Join ${named(channel).name}`} onClick=${() => onJoin(channel)}>Join<//>`}</div>`;
  const part = (text, rows) => rows.length > 0 && html`<h2 class="ui-eyebrow">${text}</h2>${rows}`;
  return html`<div class="chat-along" role="group" aria-label="Reading along">
    ${part('Between agents', direct.slice(0, all ? undefined : ALONG_FIRST).map((channel) => row(channel, false)))}
    ${!all && direct.length > ALONG_FIRST && html`<${Button} size="sm" class="chat-along-all" onClick=${() => setAll(true)}>Show all ${direct.length}<//>`}
    ${part('Private channels', closed.map(joinable))}
    ${part('You left', left.map(joinable))}
    ${!direct.length && !closed.length && !left.length && html`<p class="ui-empty">There is nothing here that you are not in.</p>`}
  </div>`;
}

export function ChannelList({ list, current, waiting, online, boxes = { limit: 0, by: {} }, hrefOf, onOpen, onWaiting, onThreads, onRetry, onNewDirect, onNewChannel, along, onAlong, onJoin, finder = null, snapshot = null, lately = [], onSearch = null, archived = null, archivedAt = 0 }) {
  const own = useMemo(() => ownChannels(list.channels), [list.channels]);
  const jump = useJump({ finder, own, snapshot, lately });
  const open = (id) => { jump.setQuery(''); onOpen(id); };
  const row = (channel, topic) => html`<${ChannelRow} key=${channel.id} channel=${channel} topic=${topic}
    current=${channel.id === current} online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} />`;
  const heading = (text, what, onNew) => html`<div class="chat-list-heading"><h2 class="ui-eyebrow">${text}</h2>
    <${Button} size="sm" aria-label=${what} title=${what} onClick=${onNew}>＋<//></div>`;
  return html`<nav class="chat-list" aria-label="Channels" onKeyDown=${moveInList}>
    <${JumpField} jump=${jump} finder=${finder} onOpen=${open} onSearch=${onSearch} />
    ${jump.text ? html`<div class="chat-found">${jump.found.map(({ channel, name, hint }) => html`<${ChannelRow} key=${channel.id} channel=${{ ...channel, name }} hint=${hint} current=${channel.id === current}
        online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${open} />`)}
      ${!jump.found.length && html`<p class="ui-empty chat-none">Nothing goes by that name.</p>`}
      <${SearchRow} jump=${jump} onSearch=${onSearch} /></div>` : html`<a class=${`chat-channel chat-channel-waiting${waiting > 0 ? ' chat-channel-new' : ''}`} href=${hrefOf(CHAT_WAITING)} onClick=${opens(onWaiting)} aria-current=${current === CHAT_WAITING ? 'page' : null}>
      <span class="chat-channel-mark" aria-hidden="true">◆</span>
      <span class="chat-channel-name">Waiting for you</span>
      <${ForYouCount} count=${waiting} text=${waitingText(waiting)} />
    </a>
    <a class="chat-channel chat-channel-threads" href=${hrefOf(CHAT_THREADS)} onClick=${opens(onThreads)} aria-current=${current === CHAT_THREADS ? 'page' : null}>
      <span class="chat-channel-mark" aria-hidden="true">☰</span>
      <span class="chat-channel-name">Threads</span>
    </a>
    ${heading('Direct messages', 'New direct message', onNewDirect)}
    <div class="chat-direct">${directChannels(own).map((channel) => row(channel, false))}</div>
    ${heading('Groups', 'New channel', onNewChannel)}
    ${list.phase !== 'ready' && html`<${AsyncLoadState} label="Channels" retry=${onRetry}
      request=${{ phase: list.phase, hasLoaded: false, error: list.error?.message || null }} />`}
    ${list.phase === 'ready' && !own.length && html`<p class="ui-empty chat-none">No channel here. Every group gets one, and “Reading along” shows those you left.</p>`}
    ${channelTree(own).map((entry) => html`<div class="chat-group" key=${entry.group}>
      ${entry.main ? row(entry.main, false) : html`<div class="chat-group-name">${entry.group || 'Deleted groups'}</div>`}
      ${entry.topics.map((channel) => row(channel, true))}
    </div>`)}
    ${along && list.along && html`<${AlongBlock} channels=${list.channels} row=${row} onJoin=${onJoin} />`}
    ${archived && html`<${ArchivedBlock} load=${archived} at=${archivedAt} channels=${own} row=${(channel, hint) => html`<${ChannelRow} key=${channel.id} channel=${channel} hint=${hint} current=${channel.id === current}
      online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} />`} />`}
    <label class="chat-along-switch" title="Show what you are not in: direct messages between agents, private channels, and channels you left">
      <span>👁 Reading along</span><${Switch} name="chat-along" checked=${along} onChange=${(event) => onAlong(event.target.checked)} /></label>`}
  </nav>`;
}
