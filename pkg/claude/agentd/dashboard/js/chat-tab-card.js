// chat-tab-card.js -- the card of an agent, a channel or the operator: what it is on top, what one can
// do below. A right-click (Shift+F10 on a keyboard) on whatever has data-card opens it, and
// a click where data-card-click is too; an agent's also comes when the pointer rests on
// its picture or its name (hoverEvents). On the phone it is a sheet (phone-chat-card.js).
// It is all in the page already: nothing is asked for.

import { h } from 'preact';
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { agentsById } from './chat-tab-agents.js';
import { channelItems } from './chat-tab-manage.js';
import { mailboxText } from './chat-tab-mailboxes.js';
import { adminItem, agentItems } from './chat-tab-members.js';
import { cardForChannel, chatLocation, directWith, GROUP_CARD, isAgent, isDirect, OPERATOR, shownChannels } from './chat-tab-model.js';
import { ProfileHead } from './chat-tab-card-head.js';
import { closeItems } from './chat-tab-direct.js';
import { mutedBy, muteItems } from './chat-tab-mute.js';
import { Signs } from './chat-tab-owner.js';
import { restsOn } from './chat-tab-hover.js';
import { runsOn } from './chat-tab-runs.js';
import { EDGE, placeFor } from './chat-tab-place.js';
import { postRowOf } from './chat-tab-post-menu.js';
import { threadsItem } from './chat-tab-threads.js';
import { contextFigure, ContextMeter } from './context-meter.js';
import { GroupsInteractionProvider, useGroupsInteractions } from './groups-interactions.js';
import { ActivityBadges, AgentGearMenu, sandboxIndicator, sandboxProfileLabel, StatePill } from './groups-member-table.js';
import { relTime, shortAgentId, shortCwd } from './helpers.js';
import { operatorItems, OperatorDetails } from './chat-tab-you.js';
import { useDismissablePopover } from './hover-popover.js';
import { agentPR } from './phone-agents-model.js';
import { Button, Menu, MenuItem, MenuSep } from './ui-components.js';

const html = htm.bind(h);

// cardOf is whose card an element opens: { agent: { id, name }, direct } with the operator's
// direct message with it, { channel }, { you: true }, or { group } for a row that has only a
// group; or null.
export function cardOf(element, channels) {
  const { card: id, cardName: name } = element?.dataset || {};
  if (!id) return null;
  if (isAgent(id)) return { agent: { id, name }, direct: channels.find((entry) => directWith(entry.address) === id && !entry.along) };
  if (id === OPERATOR) return { you: true };
  if (id.startsWith(GROUP_CARD)) return { group: id.slice(GROUP_CARD.length) };
  const channel = channels.find((entry) => entry.id === id) || shownChannels.get(id);
  return channel ? { channel } : null;
}

export const cardLabel = (of) => `About ${of.you ? 'you' : of.group || (of.agent || of.channel).name}`;

export function cardOfChannel(channel) {
  const id = cardForChannel(channel)['data-card'];
  return isAgent(id) ? { agent: { id, name: channel.name }, direct: channel } : { channel };
}

const marked = () => !!globalThis.getSelection?.()?.toString();
const markedAt = (element) => {
  if (!marked()) return false;
  const selection = globalThis.getSelection();
  return !selection.rangeCount || selection.getRangeAt(0).intersectsNode(element);
};

// under is the place below an element, for placeFor.
export const under = (element) => { const box = element.getBoundingClientRect(); return { x: box.left, y: box.bottom + 4, above: box.top - 4 }; };

// cardEvents are the handlers for what holds all of the chat. open(element, { x, y }) says
// whether there is a card. Text that was marked before the press keeps the browser's own
// menu; a Mac marks the word under the pointer with the right-click itself.
// menu(row, { x, y }) does the same for a post or a thread, where no card is. again(element)
// says that a click is for the card that is open already.
export function cardEvents(open, menu = () => false, again = () => false) {
  const clicked = (event) => event.target.closest?.('[data-card-click]');
  let before = null;
  return {
    onPointerDown: (event) => { before = markedAt(event.target); },
    onContextMenu: (event) => {
      const kept = before ?? markedAt(event.target);
      before = null;
      const element = event.target.closest?.('[data-card]');
      const row = element ? null : postRowOf(event.target);
      if ((!element && !row) || event.shiftKey || kept) return;
      // The keyboard's has no place of its own.
      const at = event.clientX || event.clientY ? { x: event.clientX, y: event.clientY, above: event.clientY } : under(element || event.target);
      if (element ? open(element, at) : menu(row, at)) event.preventDefault();
    },
    onClick: (event) => {
      const element = clicked(event);
      // A name in a text can be what was marked. A member's row is a button, and always one.
      if (!element || event.defaultPrevented || (marked() && !element.matches('.chat-member-row'))) return;
      if (again(element) || open(element, under(element))) event.preventDefault();
    },
    onKeyDown: (event) => {
      if ((event.key !== 'Enter' && event.key !== ' ') || !event.target.matches?.('[data-card-click]')) return;
      if (again(event.target) || open(event.target, under(event.target))) event.preventDefault();
    },
  };
}

// hoverEvents are those for the pointer that rests on an agent's picture or its name, not on
// the rest of a row. rest(element, id, place) has the element whose card it is.
const RESTS = '.chat-avatar[data-card], [data-card-click]:not(.chat-member-row), .chat-member-name strong';
export function hoverEvents(rest, leave) {
  const agentAt = (event) => {
    const on = event.target.closest?.(RESTS);
    const element = on?.closest('[data-card]');
    return element && isAgent(element.dataset.card) ? { on, element } : null;
  };
  return {
    onPointerMove: (event) => {
      if (!restsOn(event)) return;
      const at = agentAt(event);
      if (at) rest(at.element, at.element.dataset.card, () => under(at.on));
      else if (!event.target.closest?.('.chat-card')) leave();
    },
    // A page that scrolls takes what was under the pointer away.
    onPointerOut: (event) => {
      const at = agentAt(event);
      if (at && !at.on.contains(event.relatedTarget)) leave();
    },
  };
}

const groupsOf = (snapshot, id) => (snapshot?.groups || []).flatMap((group) => {
  const member = (group.members || []).find((entry) => entry.agent_id === id);
  return member ? [{ name: group.name, as: [member.role, member.owner && 'owner'].filter(Boolean).join(', ') || 'member' }] : [];
});

// descriptionOf is what the group's list says of an agent: that of the first group which says something.
const descriptionOf = (snapshot, id) => (snapshot?.groups || []).flatMap((group) => group.members || []).find((entry) => entry.agent_id === id && entry.descr)?.descr || '';

const link = (url, text) => html`<a href=${url} target="_blank" rel="noopener noreferrer">${text}</a>`;

function sandboxText(agent) {
  const badge = sandboxIndicator(agent);
  return badge ? [badge.status.toLowerCase(), sandboxProfileLabel(agent)].filter(Boolean).join(' · ') : '';
}

// AgentDetails: every line is always there, so that a change moves nothing below it.
export function AgentDetails({ agent: { id, name }, snapshot, boxes, onGroup, main = null }) {
  const [more, setMore] = useState(false);
  const agents = agentsById(snapshot);
  const agent = agents.get(id);
  const state = agent?.state || {};
  const pr = agent && agentPR(agent);
  const starter = agent?.spawned_by_external_steward || agents.get(agent?.spawned_by)?.title || agent?.spawned_by;
  const rows = agent ? [
    ['Runs on', runsOn(agent)?.text],
    ['PR', pr && link(pr.url, `#${pr.number} ${pr.title || ''}`)],
    ['Task', agent.task_ref_url && link(agent.task_ref_url, agent.task_ref_label || agent.task_ref_url)],
    ['Mail', mailboxText(boxes.by[id], boxes.limit) || 'nothing waiting'],
  ] : [];
  const rest = agent ? [
    ['Context', contextFigure(state)],
    ['Folder', shortCwd(agent.current_dir || state.cwd || agent.startup_dir || '')],
    ['Branch', agent.branch],
    ['Sandbox', sandboxText(agent)],
    ['Started by', starter],
  ] : [];
  const line = ([key, value]) => html`<dt key=${`${key}?`}>${key}</dt><dd key=${key} title=${typeof value === 'string' ? value : null}>${value || '–'}</dd>`;
  return html`<${ProfileHead} id=${id} name=${agent?.title || name} title=${html`${agent?.title || name} <${Signs} id=${id} /> <small title=${id}>${shortAgentId(id)}</small>`} about=${agent && descriptionOf(snapshot, id)} under=${html`<p class="chat-card-groups">${groupsOf(snapshot, id).map((group) => html`<span key=${group.name}><button data-ui-exempt type="button" class="chat-card-link" title=${`Show it in ${group.name}`} onClick=${() => onGroup(group.name)}>${group.name}</button> <small>${group.as}</small></span>`)}
      ${agent && !groupsOf(snapshot, id).length && html`<small>in no group</small>`}</p>`} />
    ${agent ? html`<p class="chat-card-now"><${StatePill} state=${state} online=${agent.online} conv=${agent.conv_id} waking=${agent.waking} /><${ActivityBadges} state=${state} /><${ContextMeter} state=${state} /><span title="the last sign of life">${relTime(state.last_hook)}</span></p>
      ${main}
      <dl class="chat-card-rows">${rows.map(line)}</dl>
      <button data-ui-exempt type="button" class="chat-card-more" aria-expanded=${more} onClick=${() => setMore(!more)}>${more ? '▾' : '▸'} More details</button>
      ${more && html`<dl class="chat-card-rows">${rest.map(line)}</dl>`}`
      : html`<p class="chat-card-what">retired or deleted</p>`}`;
}

export function ChannelDetails({ channel, actions, onGroup }) {
  const mark = isDirect(channel) ? '⇄' : channel.private ? '🔒' : '#';
  return html`<h2 class="chat-card-name">${mark} ${channel.name} <button data-ui-exempt type="button" class="chat-card-link" title="Copy the id" onClick=${() => actions.copyId(channel.id)}><small>${channel.id} ⧉</small></button></h2>
    <p class="chat-card-groups">${isDirect(channel) ? html`<small>direct message, in no group</small>`
      : channel.no_group ? html`<small>in no group</small>`
      : channel.group_deleted || !channel.group ? html`<small>its group is deleted</small>`
      : html`<span><small>in</small> <button data-ui-exempt type="button" class="chat-card-link" title="Show the group" onClick=${() => onGroup(channel.group)}>${channel.group}</button>${channel.kind === 'main' && html` <small>· its main channel</small>`}</span>`}</p>
    ${channel.description && html`<p class="chat-card-what">${channel.description}</p>`}`;
}

// channelCardItems are what its card offers: the ways to it, and then what the ⋯ menu has.
// groupCardItems are those of a group's row that has no channel to open. node is the row's.
export function groupCardItems({ group, node, actions, moves = [], onMute }) {
  return [[{ key: 'groups', label: 'Show in Groups', run: () => actions.showGroup(group) }, ...moves],
    muteItems({ channel: { group, name: group, mute: node?.mute }, actions, onMute: () => onMute(node ? mutedBy(node) : group) })];
}

export function channelCardItems({ channel, open, snapshot, actions, moves = [], onOpen, onThreads, onManage }) {
  const has = !isDirect(channel) && !!channel.group && !channel.group_deleted;
  const news = channel.unread?.posts || channel.unread?.named || Object.keys({ ...channel.unread?.threads, ...channel.unread?.quiet }).length;
  return [[
    !open && { key: 'open', label: 'Open', run: () => onOpen(channel.id) },
    has && { key: 'groups', label: 'Show in Groups', run: () => actions.showGroup(channel.group) },
    channel.version > 0 && { key: 'threads', label: 'Threads', run: () => onThreads(threadsItem({ in: channel.id })) },
    !!news && { key: 'read', label: 'Mark all read', run: () => actions.readAll(channel) },
    { key: 'link', label: 'Copy link', run: () => actions.copyLink(chatLocation(channel.id)) },
    ...moves,
  ].filter(Boolean), isDirect(channel) ? [] : channelItems({ channel, snapshot, actions, onManage })];
}

// gearOf is what Groups' ⚙ menu is told of an agent: the row of the channel's group when it
// is in that, else of its only group. In several, it can be made an owner of each.
export function gearOf(snapshot, id, channelGroup = '') {
  const all = (snapshot?.groups || []).flatMap((group) => {
    const member = (group.members || []).find((entry) => entry.agent_id === id);
    return member ? [{ member, group }] : [];
  });
  const own = all.filter(({ group }) => group.name === channelGroup);
  const owners = own.length ? own : all;
  const one = owners.length === 1 ? owners[0] : null;
  return { member: one?.member || agentsById(snapshot).get(id), group: one?.group || null, owners };
}

const GEAR = 'chat-card';

// Gear is that menu at the card's top. The card may scroll, so the menu is placed in the
// window. onPicked comes before what was picked is done.
function Gear({ gear, snapshot, onPicked }) {
  const root = useRef(null);
  const open = useGroupsInteractions().openMenuKey === GEAR;
  useLayoutEffect(() => {
    const menu = root.current.querySelector('.action-menu');
    if (!open) return;
    const button = root.current.querySelector('.cog-btn').getBoundingClientRect();
    menu.style.maxHeight = `${globalThis.innerHeight - 2 * EDGE}px`;
    menu.style.left = `${Math.max(EDGE, Math.min(button.left, globalThis.innerWidth - EDGE - menu.offsetWidth))}px`;
    menu.style.top = `${Math.max(EDGE, Math.min(button.bottom + 4, globalThis.innerHeight - EDGE - menu.offsetHeight))}px`;
  }, [open]);
  return html`<span ref=${root} class="chat-card-gear row-actions" onClickCapture=${(event) => { if (event.target.closest('.ui-menu-item')) onPicked(); }}>
    <${AgentGearMenu} member=${gear.member} group=${gear.group} owners=${gear.owners} snapshot=${snapshot} menuKey=${GEAR} />
  </span>`;
}

// Card is it on the desktop. It stays where it opened while what it shows changes, and
// what does not fit into the window scrolls in it. One that came by itself (not pinned) takes
// no focus and goes with the pointer (hold); a press in it makes it stay.
export function Card(props) {
  return html`<${GroupsInteractionProvider}><${CardBody} ...${props} /><//>`;
}

function CardBody({ of, at, from, pinned = true, hold, onPin, snapshot, boxes, actions, current, onClose, onOpen, onThreads, onManage, onMute, onProfile = null, you, folds = null, members = [], onTakeOut }) {
  const moved = folds?.changes.value;
  const moves = !of.agent && !of.you && folds ? folds.moves(of) : [];
  const root = useRef(null);
  const [place, setPlace] = useState(null);
  const [quiet] = useState(!pinned);
  const [had] = useState(() => globalThis.document.activeElement);
  useLayoutEffect(() => { setPlace(placeFor(root.current, at)); }, []);
  // Not before it is placed: what is hidden takes no focus.
  useEffect(() => { if (place && !quiet) root.current.focus({ preventScroll: true }); }, [!!place]);
  const interactions = useGroupsInteractions();
  const giveBack = () => {
    // A picture takes no focus: then to where it was.
    const back = from?.closest?.('a[href], button, [tabindex]') || had;
    back?.focus?.({ preventScroll: true });
  };
  const close = (why) => {
    if (why === 'away') return;
    if (why === 'escape' && interactions.openMenuKey) { interactions.closeMenu(true); return; }
    if (why !== 'outside' && root.current?.contains(globalThis.document.activeElement)) giveBack();
    onClose();
  };
  // The row of a member closes it itself, with a second click.
  useDismissablePopover(() => [root.current, from?.matches?.('.chat-member-row') && from].filter(Boolean), true, close);
  const act = (item) => () => { if (!item.stays) close(); void item.run(); };
  // The entry that was used can be at the end of its way now, and a disabled one has no focus.
  useEffect(() => {
    if (quiet) return;
    const { activeElement, body } = globalThis.document;
    if (activeElement === body || activeElement?.disabled) (root.current?.querySelector('[data-stays]:not(:disabled)') || root.current)?.focus({ preventScroll: true });
  }, [moved]);
  const onGroup = (group) => { close(); void (of.agent ? actions.showInGroups({ agent_id: of.agent.id, groups: [group] }, group) : actions.showGroup(group)); };
  const items = of.agent ? agentItems({ ...of.agent, agent: agentsById(snapshot).get(of.agent.id), group: current?.group, actions, onOpen, onProfile, admin: adminItem({ ...of.agent, channel: current, members, actions }), onTakeOut: onTakeOut && (() => onTakeOut(members.find(({ id }) => id === of.agent.id) || of.agent)) }) : [];
  if (of.agent) items.push(...muteItems({ channel: of.direct, actions, what: 'your messages', onMute: () => onManage('mute') }), ...closeItems({ channel: of.direct, actions, what: 'your messages' }));
  const gear = of.agent && gearOf(snapshot, of.agent.id, current?.group);
  const main = items.find((item) => item.main);
  const parts = of.agent ? [items.filter((item) => item !== main)] : of.you ? [operatorItems({ chat: snapshot?.chat, onProfile, ...you })] : of.group ? groupCardItems({ group: of.group, node: folds.nodeOf(of.group), actions, moves, onMute }) : channelCardItems({ channel: of.channel, moves, open: current?.id === of.channel.id, snapshot, actions, onOpen, onThreads, onManage });
  const style = place ? `left:${place.left}px;top:${place.top}px;max-height:${globalThis.innerHeight - EDGE - place.top}px` : 'visibility:hidden';
  return html`<div ref=${root} class="chat-card ui-popover" role="dialog" tabindex="-1" aria-label=${cardLabel(of)} style=${style} ...${pinned ? {} : hold} onPointerDown=${onPin}>
    ${gear?.member && html`<${Gear} gear=${gear} snapshot=${snapshot} onPicked=${() => { giveBack(); setTimeout(onClose); }} />`}
    ${of.agent ? html`<${AgentDetails} agent=${of.agent} snapshot=${snapshot} boxes=${boxes} onGroup=${onGroup}
        main=${main && html`<${Button} variant="primary" class="chat-card-main" disabled=${main.disabled} onClick=${act(main)}>${main.icon ? `${main.icon} ` : ''}${main.label}<//>`} />`
      : of.you ? html`<${OperatorDetails} />` : of.group ? html`<h2 class="chat-card-name">${of.group}</h2>` : html`<${ChannelDetails} channel=${of.channel} actions=${actions} onGroup=${onGroup} />`}
    <${Menu} size="sm" class="chat-card-menu">${parts.filter((part) => part.length).map((part, index) => html`${index > 0 && html`<${MenuSep} />`}
      ${part.map((item) => html`<${MenuItem} key=${item.key || item.label} data-stays=${item.stays ? '' : null} danger=${item.danger} disabled=${item.disabled} title=${item.title} onClick=${act(item)}>${item.label}${item.count > 0 && html` <span class="ui-badge ui-badge-warn">${item.count}</span>`}<//>`)}`)}<//>
  </div>`;
}
