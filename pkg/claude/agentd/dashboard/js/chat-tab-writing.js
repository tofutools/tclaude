// chat-tab-writing.js -- what a view of the chat needs to show the open channel and
// to write in it, the same for the Chat tab and the phone.

import { useEffect, useMemo } from 'preact/hooks';
import { createAbsent, placeOf } from './chat-tab-absent.js';
import { createPicks, UNDO_MS } from './chat-tab-choices.js';
import { createConfirms } from './chat-tab-confirms.js';
import { smileysOn } from './chat-tab-emoji-text.js';
import { createDrafts } from './chat-tab-drafts.js';
import { directWith, isDirect, peopleOf } from './chat-tab-model.js';
import { createMailboxes, mailboxText, useMailboxes } from './chat-tab-mailboxes.js';
import { createReactions } from './chat-tab-reactions.js';
import { createOffline } from './chat-tab-offline.js';
import { agentsById } from './chat-tab-agents.js';
import { terminalOf } from './chat-tab-members.js';
import { groupMembers } from './message-access-dialog-model.js';

// useChatWriting gives the open channel with its name, who is online, how much waits
// for the agents (boxes), and what the panes take as `writing`. A view adds its own
// to that, and can bring its drafts.
export function useChatWriting({ state, snapshot, actions, drafts: own = null, nameOf = () => '' }) {
  const drafts = useMemo(() => own || createDrafts(), []);
  const offline = useMemo(() => (actions.wakes ? createOffline({ wakes: actions.wakes, start: actions.start, terminalOf: ({ id, name }) => (actions.terminal ? terminalOf({ agent: agentsById(snapshot.value).get(id), id, name, group: state.channel.value?.group, actions }) : null) }) : null), []);
  const absent = useMemo(() => (actions.absent ? createAbsent({ run: actions.absent(() => state.channel.peek()), place: () => placeOf(state.channel.peek()) }) : null), []);
  const mailboxes = useMemo(() => (actions.mailboxes ? createMailboxes({ mailboxes: actions.mailboxes }) : null), []);
  const wait = () => { const seconds = snapshot.peek()?.chat?.undo_seconds; return seconds === undefined ? UNDO_MS : seconds * 1000; };
  const called = () => snapshot.peek()?.chat?.operator_name || '';
  const picks = useMemo(() => (actions.pick ? createPicks({ pick: actions.pick, end: actions.endQuestion && ((body) => actions.endQuestion(body)), called, notify: actions.notify, wait }) : null), []);
  const farPicks = useMemo(() => (state.merged ? createPicks({ pick: ({ thread, question, pick, key, keepalive }) => state.merged.answer(thread, question, { pick }, { key, keepalive }),
    end: ({ question, explain, key, keepalive }, thread) => state.merged.answer(thread, question, { dismiss: true, ...(explain ? { explain } : {}) }, { key, keepalive }), called, notify: actions.notify, wait }) : null), []);
  const confirms = useMemo(() => (actions.confirmSeen ? createConfirms({ confirm: actions.confirmSeen, refresh: actions.refresh, notify: actions.notify, wait }) : null), []);
  const reactions = useMemo(() => (actions.react ? createReactions({ react: actions.react, notify: actions.notify }) : null), []);
  // Whoever leaves the page has picked, and confirmed.
  useEffect(() => {
    if (!picks && !confirms && !farPicks) return undefined;
    const flush = () => { picks?.flush(); farPicks?.flush(); confirms?.flush(); };
    const doc = globalThis.document;
    const left = () => { if (doc.visibilityState === 'hidden') flush(); };
    doc.addEventListener('visibilitychange', left);
    globalThis.addEventListener?.('pagehide', flush);
    return () => {
      doc.removeEventListener('visibilitychange', left);
      globalThis.removeEventListener?.('pagehide', flush);
      flush();
    };
  }, []);
  const smileys = snapshot.value?.chat?.smileys !== false;
  useEffect(() => { smileysOn.value = smileys; }, [smileys]);
  const agents = snapshot.value?.agents || [];
  const online = new Set(agents.filter((agent) => agent.online).map((agent) => agent.agent_id));
  const channel = state.channel.value;
  const other = agents.find((agent) => agent.agent_id === directWith(channel?.address));
  // One that has no post yet has no name of its own.
  const opened = channel && isDirect(channel) ? { ...channel, name: channel.name || other?.title || nameOf(directWith(channel.address)) || 'an agent' } : channel;
  const boxes = mailboxes?.all.value || { limit: 0, by: {} };
  const withAgent = opened && !opened.along ? directWith(opened.address) : '';
  useMailboxes(mailboxes, { shown: state.shown.value, agent: withAgent, version: opened?.version });
  const one = mailboxes?.one.value;
  // The numbers of one on another machine (away) say nothing.
  const mailbox = one && one.id === withAgent && !one.away ? one : null;
  const members = (isDirect(opened) ? [other].filter(Boolean) : groupMembers(snapshot.value, opened?.group))
    .map((member) => ({ ...member, note: mailboxText(boxes.by[member.agent_id], boxes.limit) }));
  useEffect(() => { offline?.seen(online); });
  return { opened, online, boxes, writing: { actions, drafts, picks, farPicks, confirms, reactions, absent, offline, online, shown: state.shown.value, mailbox, limit: boxes.limit, last: mailbox?.last, members, people: peopleOf(members) } };
}
