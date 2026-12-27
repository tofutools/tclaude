// phone-chat-card.js -- the card of an agent, a channel or the operator (chat-tab-card.js) as the
// phone's sheet, with buttons.

import { h } from 'preact';
import htm from 'htm';
import { agentsById } from './chat-tab-agents.js';
import { AgentDetails, cardLabel, channelCardItems, ChannelDetails, groupCardItems } from './chat-tab-card.js';
import { operatorItems, OperatorDetails } from './chat-tab-you.js';
import { adminItem, agentItems } from './chat-tab-members.js';
import { closeItems } from './chat-tab-direct.js';
import { muteItems } from './chat-tab-mute.js';
import { Owners } from './chat-tab-owner.js';
import { clearStatus } from './chat-tab-profile.js';
import { remoteNodeID } from './fleet-model.js';
import { FoldRow, openChannelForm, openMuteSheet, openProfileSheet } from './phone-chat-sheets.js';
import { openPhoneSheet } from './phone-sheet.js';
import { ButtonRow } from './phone-ui.js';
import { PushSettings } from './push-settings.js';
import { shellToast } from './shell-state.js';

const html = htm.bind(h);

// What a button says where the menu's words are too long for one.
const SHORT = { edit: '✎ Edit', invite: '＋ Add', spawn: 'Start an agent…', archive: 'Archive', threads: '☰ Threads' };
const pairs = (items) => items.flatMap((item, at) => (at % 2 ? [] : [items.slice(at, at + 2)]));
// These come last, each alone: most have too many words for half a row.
const ALONE = ['admin', 'unmute', 'mute', 'close', 'leave'];
const MOVES = ['up', 'down'];
const rows = (items) => [...pairs(items.filter(({ key }) => ![...ALONE, ...MOVES].includes(key))), ...pairs(items.filter(({ key }) => MOVES.includes(key))), ...items.filter(({ key }) => ALONE.includes(key)).map((item) => [item])];

function CardSheet({ of, snapshot, boxes, actions, current, members = [], onTakeOut = null, onOpen, onThreads, you, folds, folding = [], close }) {
  // What opens a sheet of its own takes this one's place, for Back's sake.
  const button = (item, first) => ({ key: item.key || item.label, label: item.count > 0 ? `${item.label} · ${item.count}` : SHORT[item.key] || item.label, tone: first ? 'pri' : item.danger || item.key === 'leave' ? 'no' : undefined, disabled: item.disabled,
    onClick: () => { if (!item.opens && !item.stays) close(); void item.run(); } });
  const { agent, channel } = of;
  void folds?.changes.value; // the moves in it
  const leave = (run) => { close(); void run(); };
  let items;
  if (agent) {
    items = agentItems({ ...agent, agent: agentsById(snapshot.value).get(agent.id), group: current?.group, actions, onOpen, onProfile: remoteNodeID() ? null : openProfileSheet, admin: adminItem({ ...agent, channel: current, members, actions }), onTakeOut: onTakeOut && (() => onTakeOut(agent)) });
    items.push(...muteItems({ channel: of.direct, actions, what: 'your messages', onMute: () => openChannelForm('mute', { channel: of.direct, actions }) }).map((item) => (item.key === 'mute' ? { ...item, opens: true } : item)), ...closeItems({ channel: of.direct, actions, what: 'your messages' }));
    items.sort((a, b) => Number(!!b.main) - Number(!!a.main));
  } else if (of.you) {
    items = operatorItems({ chat: snapshot.value?.chat, ...you, onProfile: openProfileSheet, onClearStatus: () => clearStatus(actions), onPush: () => openPhoneSheet({ label: 'Phone push', Body: PushSettings, props: { notify: shellToast } }) });
  } else if (of.group) {
    items = groupCardItems({ group: of.group, node: folds.nodeOf(of.group), actions, moves: folds.moves(of), onMute: (group) => openMuteSheet({ group }, actions) }).flat().map((item) => (item.key === 'mute' ? { ...item, opens: true } : item));
  } else {
    items = channelCardItems({ channel, moves: folds.moves(of), open: current?.id === channel.id, snapshot: snapshot.value, actions, onOpen, onThreads,
      onManage: (what) => openChannelForm(what, { channel, snapshot, actions }) }).flat()
      .map((item) => (['edit', 'invite', 'spawn', 'mute'].includes(item.key) ? { ...item, opens: true } : item));
  }
  return html`<div class="phone-chat-card">
    ${agent ? html`<${Owners} snapshot=${snapshot.value} channel=${current}><${AgentDetails} agent=${agent} snapshot=${snapshot.value} boxes=${boxes} onGroup=${(group) => leave(() => actions.showInGroups({ agent_id: agent.id, groups: [group] }, group))} /><//>`
      : of.you ? html`<${OperatorDetails} />` : of.group ? html`<h2 class="chat-card-name">${of.group}</h2>` : html`<${ChannelDetails} channel=${channel} actions=${actions} onGroup=${(group) => leave(() => actions.showGroup(group))} />`}
    ${rows(items).map((row, at) => html`<${ButtonRow} key=${row[0].key} buttons=${row.map((item, index) => button(item, !at && !index && (item.main || item.key === 'open')))} />`)}
    <${FoldRow} items=${folding} close=${close} />
  </div>`;
}

export function openCardSheet(props) {
  openPhoneSheet({ label: cardLabel(props.of), Body: CardSheet, props });
}
