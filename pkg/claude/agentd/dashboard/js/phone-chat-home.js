// phone-chat-home.js -- the phone chat's first screen: a field that finds a
// channel or an agent, what waits for the operator, the direct messages, and the
// groups with their channels.

import { h } from 'preact';
import { useContext, useMemo } from 'preact/hooks';
import htm from 'htm';
import { AsyncLoadState } from './async-load-state.js';
import { AlongBlock, ChannelMark, ForYouCount, newsOf } from './chat-tab-list.js';
import { StuckContext } from './chat-tab-agents.js';
import { StuckCount, stuckIn, stuckText } from './chat-tab-stuck.js';
import { ArchivedBlock } from './chat-tab-manage.js';
import { TabName } from './agent-group-prefix-view.js';
import { DirectRows, fullName, StewardMark } from './chat-tab-direct.js';
import { MailboxCount, mailboxText } from './chat-tab-mailboxes.js';
import { CHAT_ELSEWHERE, CHAT_STUCK, CHAT_THREADS, CHAT_WAITING, chatLocation, directWith, locationOf, ownChannels, waitingCount, waitingText } from './chat-tab-model.js';
import { machineMute, MuteBell, muteText } from './chat-tab-mute.js';
import { listedMachines, machineRows, MachinesButton, offText, SilentLine, useMachineFolds } from './chat-tab-machines.js';
import { AwayLine, foldable, NO_CHANNELS, OnlineButton, useGroupTree } from './chat-tab-tree.js';
import { Chevron } from './chevron-icon.js';
import { countThere } from './chat-tab-waiting-merged.js';
import { toPath } from './nav-history-core.js';
import { useJump } from './chat-tab-jump.js';
import { useHold } from './phone-hold.js';
import { Empty, IconButton } from './phone-ui.js';
import { Check, Input, Switch } from './ui-components.js';

const html = htm.bind(h);

// Held, a row opens the card of its channel or agent (onCard).
function Row({ channel, online, boxes, onOpen, onCard, hint = '', hidden: folded = null, stuck = 0 }) {
  const its = useContext(StuckContext)?.by.get(directWith(channel.address));
  const { holding, handlers } = useHold(onCard && (() => onCard(channel)));
  const { isNew, hasPosts, named, text } = newsOf(channel, folded);
  const box = channel.along ? null : boxes.by[directWith(channel.address)];
  const label = [fullName(channel), channel.steward && 'the Steward', hint, its && `stuck in its terminal: ${its.says}`, stuckText(stuck), channel.mute && muteText(channel.mute), hasPosts && 'new posts', text, mailboxText(box, boxes.limit)].filter(Boolean).join(', ');
  return html`<a ...${handlers} class=${`phone-chat-row phone-holdable${holding ? ' phone-holding' : ''}${isNew ? ' phone-chat-new' : ''}${channel.mute ? ' phone-chat-muted' : ''}`} href=${toPath(locationOf(channel.id))} aria-label=${label}
    onClick=${(event) => { event.preventDefault(); onOpen(channel.id); }}>
    <${ChannelMark} channel=${channel} online=${online} />
    <span class="phone-chat-name"><${TabName} name=${channel.name} prefix=${channel.prefix} />${hint && html` <small>${hint}</small>`}</span>
    <${StewardMark} channel=${channel} />
    <${MuteBell} mute=${channel.mute} />
    <${MailboxCount} box=${box} limit=${boxes.limit} />
    <${StuckCount} count=${stuck} word=${its?.word} text=${its ? `Stuck in its terminal: ${its.says}` : undefined} />
    ${named ? html`<${ForYouCount} count=${named} text=${text} />` : isNew && html`<span class="phone-chat-dot" aria-hidden="true"></span>`}
  </a>`;
}

// GroupRow is a row of the groups' tree, with the arrow of one that has something under it.
// Held, one without a channel opens the group's sheet (onGroup).
function GroupRow({ row: { depth, node, channel, open, hidden }, folds, onGroup, ...rest }) {
  const { holding, handlers } = useHold(onGroup && node?.of && !channel && !node.main ? () => onGroup(node.group) : null);
  const shown = channel || node.main;
  const { isNew, named, text } = newsOf(null, hidden);
  const name = node?.group || 'Deleted groups';
  const toggle = () => folds.setOpen(node, !open);
  const stuck = stuckIn(node, open, useContext(StuckContext)?.by);
  return html`<div class="phone-chat-main" style=${depth ? `--depth: ${depth}` : null}>
    ${shown ? html`<${Row} channel=${shown} hidden=${hidden} stuck=${stuck} ...${rest} />`
      : html`<div ...${handlers} class=${`phone-chat-row phone-holdable${holding ? ' phone-holding' : ''}${isNew ? ' phone-chat-new' : ''}${node.mute ? ' phone-chat-muted' : ''}`} onClick=${toggle}><span class="phone-chat-name">${name}</span><${MuteBell} mute=${node.mute} /><${StuckCount} count=${stuck} />${named ? html`<${ForYouCount} count=${named} text=${text} />` : isNew && html`<span class="phone-chat-dot" aria-hidden="true"></span>`}</div>`}
    ${node && foldable(node) && html`<button data-ui-exempt type="button" class="phone-chat-fold" aria-expanded=${open} aria-label=${`What is in ${name}`} onClick=${toggle}><${Chevron} size=${18} /></button>`}
  </div>`;
}

// MachineRows are a linked machine and under it its groups with their open channels.
function MachineRows({ machine, mute, onMute, folds, onOpen }) {
  const { name } = machine;
  const { rows, hidden } = machineRows(machine, { folds });
  const open = folds.isOpen(name);
  const { isNew, named, text } = newsOf(null, open ? null : hidden);
  const off = offText(machine);
  const { holding, handlers } = useHold(onMute ? () => onMute(name) : null);
  const toggle = () => { if (rows.length) folds.setOpen(name, undefined, !open); };
  return html`<div class="phone-chat-group">
    <div class="phone-chat-main"><div ...${handlers} class=${`phone-chat-row phone-chat-machine phone-holdable${holding ? ' phone-holding' : ''}${isNew ? ' phone-chat-new' : ''}${mute ? ' phone-chat-muted' : ''}`} onClick=${toggle}><span class="chat-channel-mark" aria-hidden="true">⇄</span>
      <span class="phone-chat-name">${name}${off && html`<small>${off}</small>`}</span><${MuteBell} mute=${mute} />${named ? html`<${ForYouCount} count=${named} text=${text} />` : isNew && html`<span class="phone-chat-dot" aria-hidden="true"></span>`}</div>
      ${rows.length > 0 && html`<button data-ui-exempt type="button" class="phone-chat-fold" aria-expanded=${open} aria-label=${`What is on ${name}`} onClick=${toggle}><${Chevron} size=${18} /></button>`}</div>
    ${open && rows.map((row) => html`<${GroupRow} key=${row.key} row=${row} folds=${{ setOpen: (node, now) => folds.setOpen(name, node.group, now) }} online=${NOBODY} boxes=${NO_BOXES} onOpen=${onOpen} />`)}
  </div>`;
}
const NOBODY = new Set();
const NO_BOXES = { limit: 0, by: {} };

function Heading({ text, what, onNew = null, children }) {
  return html`<div class="phone-chat-heading"><h2 class="ui-eyebrow">${text}</h2>${children}${onNew && html`<${IconButton} icon="＋" label=${what} onClick=${onNew} />`}</div>`;
}

// ChatHome stays under what is open over it (hidden), and keeps its place.
export function ChatHome({ state, snapshot, online, boxes = { limit: 0, by: {} }, prefs, folds, hidden = false, onOpen: go, onNewDirect, onNewChannel, onNewFree, onJoin, finder = null, onSearch, archived = null, archivedAt = 0, onCard, onGroup, onMuteMachine = null }) {
  const list = state.list.value;
  const along = state.along.value;
  const stuck = useContext(StuckContext);
  const waiting = waitingCount(snapshot?.chat) + countThere.value;
  const own = useMemo(() => ownChannels(list.channels), [list.channels]);
  const { roots, away, free, trees } = useGroupTree({ channels: own, mutes: list.mutes, snapshot, folds, prefs, opened: state.open.value.channel });
  const machines = state.machines?.list.value || [];
  const machineFolds = useMachineFolds(prefs);
  const there = listedMachines(machines, { answeringOnly: machineFolds.answeringOnly(), current: state.page.value === CHAT_ELSEWHERE ? state.elsewhere.item.value : '' });
  const jump = useJump({ finder, own, snapshot, there: useMemo(() => machines.flatMap(({ channels }) => channels), [machines]) });
  const { query, setQuery, text, found, messages, setMessages } = jump;
  const search = () => jump.search(onSearch);
  const onOpen = (id) => { setQuery(''); go(id); };
  const row = (channel) => html`<${Row} key=${channel.id} channel=${channel} online=${online} boxes=${boxes} onOpen=${onOpen} onCard=${onCard} />`;
  return html`<div class=${`phone-chat-home${hidden ? ' phone-chat-under' : ''}`} aria-hidden=${hidden ? 'true' : null}>
    <${Input} type="search" class="phone-chat-jump" name="chat-jump" value=${query} placeholder="Jump to a channel or an agent" aria-label="Jump to a channel or an agent"
      autocomplete="off" enterkeyhint="go" onFocus=${() => void finder?.load()} onInput=${(event) => setQuery(event.currentTarget.value)}
      onKeyDown=${(event) => { if (event.key !== 'Enter' || event.isComposing || !text) return; if (found.length && !messages) onOpen(found[0].channel.id); else search(); }} />
    ${text ? html`<${Check} labelClass="phone-chat-messages" name="chat-jump-messages" checked=${messages} onChange=${(event) => setMessages(event.currentTarget.checked)}>Also search in messages<//><div role="navigation" class="phone-chat-list" aria-label="Found">
        ${found.map((entry) => html`<${Row} key=${entry.channel.id} channel=${{ ...entry.channel, name: entry.name }} hint=${entry.hint} online=${online} boxes=${boxes} onOpen=${onOpen} onCard=${entry.channel.machine ? null : onCard} />`)}
        ${!found.length && html`<${Empty}>Nothing goes by that name.<//>`}
        <button data-ui-exempt type="button" class="phone-chat-row phone-chat-search" onClick=${search}><span class="chat-channel-mark" aria-hidden="true">🔍</span><span class="phone-chat-name">Search for “${text}”</span></button></div>`
      : html`<div role="navigation" class="phone-chat-list" aria-label="Channels">
        <a class=${`phone-chat-row${waiting ? ' phone-chat-new' : ''}`} href=${toPath(chatLocation(CHAT_WAITING))} onClick=${(event) => { event.preventDefault(); state.show({ page: CHAT_WAITING }); }}>
          <span class="chat-channel-mark" aria-hidden="true">◆</span><span class="phone-chat-name">Waiting for you</span>
          <${ForYouCount} count=${waiting} text=${waitingText(waiting)} /></a>
        ${stuck?.all.length > 0 && html`<a class="phone-chat-row phone-chat-new phone-chat-stuck" href=${toPath(chatLocation(CHAT_STUCK))} onClick=${(event) => { event.preventDefault(); stuck.toPage(); }}>
          <span class="chat-stuck-sign" aria-hidden="true">!</span><span class="phone-chat-name">Stuck in a terminal</span><span class="ui-badge chat-stuck-count" aria-label=${stuckText(stuck.all.length)}>${stuck.all.length}</span></a>`}
        <a class="phone-chat-row" href=${toPath(chatLocation(CHAT_THREADS))} onClick=${(event) => { event.preventDefault(); state.show({ page: CHAT_THREADS, again: true }); }}>
          <span class="chat-channel-mark" aria-hidden="true">☰</span><span class="phone-chat-name">Threads</span></a>
        ${list.phase !== 'ready' && html`<${AsyncLoadState} label="Channels" retry=${state.retry} request=${{ phase: list.phase, hasLoaded: false, error: list.error?.message || null }} />`}
        ${list.phase === 'ready' && list.error && html`<p class="chat-stale" role="status">No news at the moment: ${list.error.message}. Trying again.</p>`}
        <${Heading} text="Direct messages" what="New direct message" onNew=${onNewDirect} />
        <${DirectRows} total=${list.totals?.direct} onMore=${state.moreDirect} channels=${own} snapshot=${snapshot} current=${state.open.value.channel} row=${row} />
        <${Heading} text="Channels" what="New channel in no group" onNew=${onNewFree} />
        ${list.phase === 'ready' && !free.topics.length && html`<p class="chat-free-none">${NO_CHANNELS}</p>`}
        ${free.topics.map((channel) => row(channel))}
        <${Heading} text="Groups" what="New channel" onNew=${onNewChannel}>${roots.length > 0 && html`<${OnlineButton} folds=${folds} />`}<//>
        ${trees.map(({ key, rows }) => html`<div class="phone-chat-group" key=${key}>
          ${rows.map((entry) => html`<${GroupRow} key=${entry.key} row=${entry} folds=${folds} onGroup=${onGroup} online=${online} boxes=${boxes} onOpen=${onOpen} onCard=${onCard} />`)}
        </div>`)}
        <${AwayLine} folds=${folds} away=${away} />
        ${machines.length > 0 && html`<${Heading} text="On other machines"><${MachinesButton} folds=${machineFolds} /><//>
          ${there.listed.map((machine) => html`<${MachineRows} key=${machine.name} machine=${machine} mute=${machineMute(list.mutes, machine.name)} onMute=${onMuteMachine} folds=${machineFolds} onOpen=${onOpen} />`)}
          <${SilentLine} folds=${machineFolds} silent=${there.silent} />`}
        ${along && list.along && html`<${AlongBlock} total=${list.totals?.pairs} onMore=${state.morePairs} channels=${list.channels} row=${row} onJoin=${onJoin} />`}
        <label class="phone-chat-along"><span>👁 Reading along<small>What you are not in: private channels, direct messages between agents, and what you left</small></span>
          <${Switch} name="chat-along" checked=${along} onChange=${(event) => state.setAlong(event.target.checked)} /></label>
        ${archived && html`<${ArchivedBlock} load=${archived} at=${archivedAt} channels=${own} row=${(channel, hint) => html`<${Row} key=${channel.id} channel=${channel} hint=${hint} online=${online} boxes=${boxes} onOpen=${onOpen} onCard=${onCard} />`} />`}
      </div>`}
  </div>`;
}
