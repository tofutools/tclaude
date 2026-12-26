// phone-chat-card.js -- the card of an agent or a channel (chat-tab-card.js) as the
// phone's sheet, with buttons.

import { h } from 'preact';
import htm from 'htm';
import { agentsById } from './chat-tab-agents.js';
import { AgentDetails, channelCardItems, ChannelDetails } from './chat-tab-card.js';
import { adminItem, agentItems } from './chat-tab-members.js';
import { Owners } from './chat-tab-owner.js';
import { openChannelForm } from './phone-chat-sheets.js';
import { openPhoneSheet } from './phone-sheet.js';
import { ButtonRow } from './phone-ui.js';

const html = htm.bind(h);

// What a button says where the menu's words are too long for one.
const SHORT = { edit: '✎ Edit', invite: '＋ Add', spawn: 'Spawn agent…', archive: 'Archive', threads: '☰ Threads' };
const pairs = (items) => items.flatMap((item, at) => (at % 2 ? [] : [items.slice(at, at + 2)]));
// Making an admin has too many words for half a row: it comes last, alone.
const rows = (items) => [...pairs(items.filter(({ key }) => key !== 'admin')), ...items.filter(({ key }) => key === 'admin').map((item) => [item])];

function CardSheet({ of, snapshot, boxes, actions, current, members = [], onOpen, onThreads, close }) {
  // What opens a sheet of its own takes this one's place, for Back's sake.
  const button = (item, first) => ({ key: item.key || item.label, label: SHORT[item.key] || item.label, tone: first ? 'pri' : item.danger || item.key === 'leave' ? 'no' : undefined, disabled: item.disabled,
    onClick: () => { if (!item.opens) close(); void item.run(); } });
  const { agent, channel } = of;
  const leave = (run) => { close(); void run(); };
  let items;
  if (agent) {
    items = agentItems({ ...agent, agent: agentsById(snapshot.value).get(agent.id), group: current?.group, actions, onOpen, admin: adminItem({ ...agent, channel: current, members, actions }) });
    items.sort((a, b) => Number(!!b.main) - Number(!!a.main));
  } else {
    items = channelCardItems({ channel, open: current?.id === channel.id, snapshot: snapshot.value, actions, onOpen, onThreads,
      onManage: (what) => openChannelForm(what, { channel, snapshot, actions }) }).flat()
      .map((item) => (['edit', 'invite', 'spawn'].includes(item.key) ? { ...item, opens: true } : item));
  }
  return html`<div class="phone-chat-card">
    ${agent ? html`<${Owners} snapshot=${snapshot.value} channel=${current}><${AgentDetails} agent=${agent} snapshot=${snapshot.value} boxes=${boxes} onGroup=${(group) => leave(() => actions.showInGroups({ agent_id: agent.id, groups: [group] }, group))} /><//>`
      : html`<${ChannelDetails} channel=${channel} actions=${actions} onGroup=${(group) => leave(() => actions.showGroup(group))} />`}
    ${rows(items).map((row, at) => html`<${ButtonRow} key=${row[0].key} buttons=${row.map((item, index) => button(item, !at && !index && (item.main || item.key === 'open')))} />`)}
  </div>`;
}

export function openCardSheet(props) {
  openPhoneSheet({ label: `About ${(props.of.agent || props.of.channel).name}`, Body: CardSheet, props });
}
