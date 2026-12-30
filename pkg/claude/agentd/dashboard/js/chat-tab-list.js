// chat-tab-list.js -- the Chat tab's list on the left: every group's main
// channel with the group's other channels and its subgroups under it
// (chat-tab-tree.js), and on request what the operator is not in.

import { h } from 'preact';
import { useContext, useMemo, useState } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { Button, Switch } from './ui-components.js';
import { AgentsContext, agentStatus, StatusDot, StuckContext } from './chat-tab-agents.js';
import { StuckCount, stuckIn, stuckText } from './chat-tab-stuck.js';
import { HarnessLogo } from './chat-tab-runs.js';
import { JumpField, SearchRow, useJump } from './chat-tab-jump.js';
import { ArchivedBlock } from './chat-tab-manage.js';
import { machineMute, MuteBell, muteText } from './chat-tab-mute.js';
import { MailboxCount, mailboxText } from './chat-tab-mailboxes.js';
import { canDrag, useListDrag } from './chat-tab-order.js';
import { listedMachines, machineRows, MachinesButton, offText, SilentLine, useMachineFolds } from './chat-tab-machines.js';
import { AwayLine, OnlineButton, foldable, freeRows, NO_CHANNELS, SyncButton, treeKey, useGroupTree } from './chat-tab-tree.js';
import { TabName } from './agent-group-prefix-view.js';
import { Closable, DirectRows, fullName, StewardMark } from './chat-tab-direct.js';
import { MoreButton, SomeRows } from './chat-tab-more.js';
import { DisclosureTri } from './disclosure.js';
import { dashPrefs } from './prefs.js';
import { alongChannels, cardFor, cardForChannel, CHAT_STUCK, CHAT_THREADS, CHAT_WAITING, directWith, GROUP_CARD, isDirect, ownChannels, pathOf, quietText, unreadOf, waitingText } from './chat-tab-model.js';

const html = htm.bind(h);

// ForYouCount is the amber number: what waits for the operator, or names them.
export const ForYouCount = ({ count, text, inTab = false }) => (count > 0 ? html`<span class=${`${inTab ? 'tab-badge ' : ''}ui-badge ui-badge-warn`} title=${text} aria-label=${text}>${count > 99 ? '99+' : count}</span>` : null);

// QuietNews is the small sign at a done thread, instead of the number.
export const QuietNews = ({ count }) => (count > 0 ? html`<span class="chat-quiet" role="img" title=${quietText(count)} aria-label=${quietText(count)}></span>` : null);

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

function ChannelRow({ channel, current, online, boxes, hrefOf, onOpen, hint = '', tree = null, hidden = null, stuck = 0 }) {
  const its = useContext(StuckContext)?.by.get(directWith(channel.address));
  const status = agentStatus(useContext(AgentsContext).get(directWith(channel.address)));
  const { isNew, hasPosts, named, text } = newsOf(channel, hidden);
  const box = channel.along ? null : boxes.by[directWith(channel.address)];
  const label = [fullName(channel), channel.steward && 'the Steward', hint, its ? `stuck in its terminal: ${its.says}` : status?.text, stuckText(stuck), channel.mute && muteText(channel.mute), hasPosts && 'new posts', text, mailboxText(box, boxes.limit)].filter(Boolean).join(', ');
  return html`<a class=${`chat-channel${isNew ? ' chat-channel-new' : ''}${channel.mute ? ' chat-channel-muted' : ''}`} href=${hrefOf(channel.id)} ...${cardForChannel(channel)} onClick=${opens(() => onOpen(channel.id))}
    ...${tree} aria-current=${current ? 'page' : null} aria-label=${label} title=${[hint ? `${channel.name}: ${hint}` : (channel.prefix || channel.full) && fullName(channel), channel.description].filter(Boolean).join(' · ') || null}>
    <${ChannelMark} channel=${channel} online=${online} />
    <span class="chat-channel-name"><${TabName} name=${channel.name} prefix=${channel.prefix} />${hint && html` <small>${hint}</small>`}</span>
    ${isDirect(channel) && !channel.along && html`<${HarnessLogo} id=${directWith(channel.address)} />`}
    <${StewardMark} channel=${channel} />
    <${MuteBell} mute=${channel.mute} />
    <${MailboxCount} box=${box} limit=${boxes.limit} />
    <${StuckCount} count=${stuck} word=${its?.word} text=${its ? `Stuck in its terminal: ${its.says}` : undefined} />
    <${ForYouCount} count=${named} text=${text} />
  </a>`;
}

// newsOf is what a row says is new: the channel's own, and what is folded under it. isNew
// makes its name bright: new posts, or a number for the operator, from a thread too.
export function newsOf(channel, hidden = null) {
  const { posts = 0, named = 0 } = channel?.unread || {};
  const all = unreadOf({ posts: posts + (hidden?.posts || 0), named: named + (hidden?.named || 0) });
  const news = { ...all, isNew: all.isNew || all.named > 0, hasPosts: all.isNew };
  return hidden?.named > 0 ? { ...news, text: `${all.text}, ${hidden.named === all.named ? 'all' : hidden.named} in what is folded here` } : news;
}

// GroupRow is a row of the tree: the arrow of one with something under it, and the channel,
// or the group's name where the operator sees no main channel.
function GroupRow({ row, look, folds, arrows, ...rest }) {
  const { depth, node, channel, open, hidden } = row;
  const hasMore = !!node && foldable(node);
  const tree = { role: 'treeitem', 'aria-level': depth + 1, 'aria-expanded': hasMore ? String(open) : null, draggable: canDrag(row) ? 'true' : null };
  const shown = channel || node.main;
  const toggle = () => folds.setOpen(node, !open);
  const { isNew, named, text } = newsOf(null, hidden);
  const name = node?.group || 'Deleted groups';
  const stuck = stuckIn(node, open, useContext(StuckContext)?.by);
  return html`<div ...${look(row)} role="none" style=${depth ? `--depth: ${depth}` : null}>
    ${arrows && (hasMore ? html`<button data-ui-exempt type="button" class="chat-tree-fold" tabindex="-1" aria-hidden="true" title=${`${open ? 'Fold' : 'Show what is in'} ${name}`} onClick=${toggle}><${DisclosureTri} open=${open} /></button>` : html`<span class="chat-tree-fold"></span>`)}
    ${shown ? html`<${ChannelRow} channel=${shown} tree=${tree} hidden=${hidden} stuck=${stuck} ...${rest} current=${shown.id === rest.current} />`
      : html`<div class=${`chat-channel chat-group-name${isNew ? ' chat-channel-new' : ''}${node.mute ? ' chat-channel-muted' : ''}`} ...${node.of && cardFor(`${GROUP_CARD}${node.group}`, name)} ...${tree} tabindex="0" aria-label=${[name, node.mute && muteText(node.mute), isNew && 'new posts', text, stuckText(stuck)].filter(Boolean).join(', ')} onClick=${toggle}
        onKeyDown=${(event) => { if (event.key !== 'Enter' && event.key !== ' ') return; event.preventDefault(); toggle(); }}><span class="chat-channel-name">${name}</span><${MuteBell} mute=${node.mute} /><${StuckCount} count=${stuck} /><${ForYouCount} count=${named} text=${text} /></div>`}
  </div>`;
}

// moveInList steps through the rows with the arrow keys, Home and End.
function moveInList(event) {
  const rows = [...event.currentTarget.querySelectorAll('.chat-channel')];
  const at = rows.indexOf(event.target);
  if (at >= 0 && (event.key === 'ArrowLeft' || event.key === 'ArrowRight')) { treeKey(event, rows, event.target); return; }
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: rows.length - 1 }[event.key];
  if (at < 0 || to === undefined) return;
  event.preventDefault();
  rows[Math.max(0, Math.min(rows.length - 1, to))].focus();
}

const asIs = () => ({ class: 'chat-tree-row' });

// MachineRows are a linked machine and under it its groups with their open channels.
function MachineRows({ machine, mute, onMute, folds, current, ...rest }) {
  const { name, problem } = machine;
  const { rows, hidden } = machineRows(machine, { folds, current });
  const open = folds.isOpen(name);
  const { isNew, hasPosts, named, text } = newsOf(null, open ? null : hidden);
  const off = offText(machine);
  const toggle = () => { if (rows.length) folds.setOpen(name, undefined, !open); };
  const ofGroups = { setOpen: (node, now) => folds.setOpen(name, node.group, now) };
  return html`<div class="chat-group" role="none">
    <div class="chat-tree-row" role="none">
      ${rows.length > 0 ? html`<button data-ui-exempt type="button" class="chat-tree-fold" tabindex="-1" aria-hidden="true" title=${`${open ? 'Fold' : 'Show what is on'} ${name}`} onClick=${toggle}><${DisclosureTri} open=${open} /></button>` : html`<span class="chat-tree-fold"></span>`}
      <div class=${`chat-channel chat-machine${isNew ? ' chat-channel-new' : ''}${mute ? ' chat-channel-muted' : ''}`} role="treeitem" aria-level="1" aria-expanded=${rows.length ? String(open) : null} tabindex="0" title=${problem || null}
        aria-label=${[name, off, mute && muteText(mute), hasPosts && 'new posts', text].filter(Boolean).join(', ')} onClick=${toggle} onKeyDown=${(event) => { if (event.key !== 'Enter' && event.key !== ' ') return; event.preventDefault(); toggle(); }}
        onContextMenu=${onMute && ((event) => { event.preventDefault(); event.stopPropagation(); onMute(name); })}>
        <span class="chat-channel-mark" aria-hidden="true">⇄</span><span class="chat-channel-name">${name}${off && html` <small>${off}</small>`}</span><${MuteBell} mute=${mute} /><${ForYouCount} count=${named} text=${text} /></div>
    </div>
    ${open && rows.map((row) => html`<${GroupRow} key=${row.key} row=${row} look=${asIs} folds=${ofGroups} arrows current=${current} ...${rest} />`)}
  </div>`;
}

// AlongBlock is what the operator is not in, by itself at the end. Nothing in it is
// bold or has a number.
// total is how many direct messages between agents there are, and onMore gets more of them.
export function AlongBlock({ channels, total = 0, row, onJoin, onMore = null }) {
  const [busy, setBusy] = useState(false);
  const { direct, private: closed, left } = alongChannels(channels);
  // Two groups can have a channel of the same name.
  const named = (channel) => ([...closed, ...left].filter((one) => one.name === channel.name).length > 1 ? { ...channel, name: pathOf(channel) } : channel);
  const joinable = (channel) => html`<div class="chat-along-row" key=${channel.id}>${row(named(channel))}
    ${!channel.read_only && html`<${Button} size="sm" aria-label=${`Join ${named(channel).name}`} onClick=${() => onJoin(channel)}>Join<//>`}</div>`;
  const more = async () => { setBusy(true); try { await onMore(); } catch { /* the button is there still */ } finally { setBusy(false); } };
  const part = (text, rows, draw) => rows.length > 0 && html`<h2 class="ui-eyebrow">${text}</h2><${SomeRows} rows=${rows} draw=${draw} />`;
  return html`<div class="chat-along" role="group" aria-label="Reading along">
    ${direct.length > 0 && html`<h2 class="ui-eyebrow">Between agents</h2>${direct.map((channel) => row(channel))}
      ${onMore && html`<${MoreButton} left=${total - direct.length} busy=${busy} onMore=${more} />`}`}
    ${part('Private channels', closed, joinable)}
    ${part('You left', left, joinable)}
    ${!direct.length && !closed.length && !left.length && html`<p class="ui-empty">There is nothing here that you are not in.</p>`}
  </div>`;
}

export function ChannelList({ list, current, waiting, online, boxes = { limit: 0, by: {} }, hrefOf, onOpen, onWaiting, onThreads, onRetry, onNewDirect, onNewChannel, onNewFree, along, onAlong, onMorePairs = null, onMoreDirect = null, onJoin, onClose = null, finder = null, snapshot = null, lately = [], onSearch = null, archived = null, archivedAt = 0, machines = [], openThere = '', onMuteMachine = null, folds, prefs = dashPrefs }) {
  const machineFolds = useMachineFolds(prefs);
  const there = listedMachines(machines, { answeringOnly: machineFolds.answeringOnly(), current: openThere });
  const own = useMemo(() => ownChannels(list.channels), [list.channels]);
  const jump = useJump({ finder, own, snapshot, lately, there: useMemo(() => machines.flatMap(({ channels }) => channels), [machines]) });
  const { roots, listed, away, free, some, trees } = useGroupTree({ channels: own, mutes: list.mutes, snapshot, folds, prefs, current });
  const { on, look } = useListDrag({ rows: [...trees.flatMap(({ rows }) => rows), ...freeRows(free)], roots: [...listed, free], folds });
  const open = (id) => { jump.setQuery(''); onOpen(id); };
  const stuck = useContext(StuckContext);
  const row = (channel) => html`<${ChannelRow} key=${channel.id} channel=${channel}
    current=${channel.id === current} online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} />`;
  const heading = (text, what, onNew, more = null) => html`<div class="chat-list-heading"><h2 class="ui-eyebrow">${text}</h2>
    ${more}<${Button} size="sm" aria-label=${what} title=${what} onClick=${onNew}>＋<//></div>`;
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
    ${stuck && (stuck.all.length > 0 || current === CHAT_STUCK) && html`<a class="chat-channel chat-channel-stuck" href=${hrefOf(CHAT_STUCK)} onClick=${opens(stuck.toPage)} aria-current=${current === CHAT_STUCK ? 'page' : null}>
      <span class="chat-stuck-sign" aria-hidden="true">!</span>
      <span class="chat-channel-name">Stuck in a terminal</span>
      ${stuck.all.length > 0 && html`<span class="ui-badge chat-stuck-count" title=${stuckText(stuck.all.length)} aria-label=${stuckText(stuck.all.length)}>${stuck.all.length}</span>`}
    </a>`}
    <a class="chat-channel chat-channel-threads" href=${hrefOf(CHAT_THREADS)} onClick=${opens(onThreads)} aria-current=${current === CHAT_THREADS ? 'page' : null}>
      <span class="chat-channel-mark" aria-hidden="true">☰</span>
      <span class="chat-channel-name">Threads</span>
    </a>
    ${heading('Group channels', 'New channel', onNewChannel, html`<span class="chat-list-tools">${roots.length > 0 && html`<${OnlineButton} folds=${folds} />`}${some && html`<${SyncButton} folds=${folds} roots=${roots} />`}</span>`)}
    ${list.phase !== 'ready' && html`<${AsyncLoadState} label="Channels" retry=${onRetry}
      request=${{ phase: list.phase, hasLoaded: false, error: list.error?.message || null }} />`}
    ${list.phase === 'ready' && !own.length && html`<p class="ui-empty chat-none">No channel here. Every group gets one, and “Reading along” shows those you left.</p>`}
    <div class="chat-tree" role="tree" aria-label="Group channels" ...${on}>${trees.map(({ key, rows }) => html`<div class="chat-group" role="none" key=${key}>
      ${rows.map((entry) => html`<${GroupRow} key=${entry.key} row=${entry} look=${look} folds=${folds} arrows=${some} current=${current} online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} />`)}
    </div>`)}</div>
    <${AwayLine} folds=${folds} away=${away} />
    ${heading('Other channels', 'New channel in no group', onNewFree)}
    ${list.phase === 'ready' && !freeRows(free).length && html`<p class="chat-free-none">${NO_CHANNELS}</p>`}
    <div class="chat-free" ...${on}>${freeRows(free).map((entry) => html`<div ...${look(entry)} key=${entry.key}><${ChannelRow} channel=${entry.channel} tree=${{ draggable: 'true' }}
      current=${entry.key === current} online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} /></div>`)}</div>
    ${heading('Direct messages', 'New direct message', onNewDirect)}
    <div class="chat-direct"><${DirectRows} total=${list.totals?.direct} onMore=${onMoreDirect} channels=${own} snapshot=${snapshot} current=${current} row=${(channel) => (onClose ? html`<${Closable} key=${channel.id} channel=${channel} onClose=${onClose}>${row(channel)}<//>` : row(channel))} /></div>
    ${machines.length > 0 && html`<div class="chat-list-heading"><h2 class="ui-eyebrow">On other machines</h2><span class="chat-list-tools"><${MachinesButton} folds=${machineFolds} /></span></div>
      <div class="chat-tree chat-machines" role="tree" aria-label="On other machines">${there.listed.map((machine) => html`<${MachineRows} key=${machine.name} machine=${machine} mute=${machineMute(list.mutes, machine.name)} onMute=${onMuteMachine} folds=${machineFolds} current=${current} online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} />`)}</div>
      <${SilentLine} folds=${machineFolds} silent=${there.silent} />`}
    ${along && list.along && html`<${AlongBlock} total=${list.totals?.pairs} onMore=${onMorePairs} channels=${list.channels} row=${row} onJoin=${onJoin} />`}
    ${archived && html`<${ArchivedBlock} load=${archived} at=${archivedAt} channels=${own} row=${(channel, hint) => html`<${ChannelRow} key=${channel.id} channel=${channel} hint=${hint} current=${channel.id === current}
      online=${online} boxes=${boxes} hrefOf=${hrefOf} onOpen=${onOpen} />`} />`}
    <label class="chat-along-switch" title="Show what you are not in: direct messages between agents, private channels, and channels you left">
      <span>👁 Reading along</span><${Switch} name="chat-along" checked=${along} onChange=${(event) => onAlong(event.target.checked)} /></label>`}
  </nav>`;
}
