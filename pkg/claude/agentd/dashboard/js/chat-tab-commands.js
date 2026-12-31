// chat-tab-commands.js -- the chat's commands in the command palette (Ctrl/Cmd+K): to a
// direct message, a channel or a page of the chat, what makes a channel and lets somebody
// in, and what one does with the channel and the thread that are open. They are listed
// from every tab, and lead the palette in the Chat tab. What the page has already is
// used: opening the palette waits for nothing.

import { useEffect, useRef } from 'preact/hooks';
import { COMMANDS_CHANGED_EVENT, registerCommandProvider } from './command-registry.js';
import { everywhere, searchItem } from './chat-tab-search.js';
import { allowedIn, hasNews } from './chat-tab-manage.js';
import { muteItems } from './chat-tab-mute.js';
import { NO_GROUP } from './chat-tab-new.js';
import { CHAT_SEARCH, CHAT_STUCK, CHAT_THREADS, CHAT_WAITING, chatLocation, shownLine, directAddress, directWith, isDirect, needsYou, canWrite, ownChannels, placeHint, waitingCount } from './chat-tab-model.js';
import { postEntries } from './chat-tab-post-menu.js';
import { allItems, keyOf } from './chat-tab-short.js';
import { doneItems, proposing, settling } from './chat-tab-propose.js';
import { groupsForPicker } from './message-access-dialog-model.js';
import { stuckAgents } from './chat-tab-agents.js';
import { navigateToPath } from './nav-history.js';
import { toPath } from './nav-history-core.js';
import { peopleOrder } from './people-order.js';
import { isWizardActive } from './slop.js';

// So many of the channels opened last lead the list before anything is typed.
const LATELY_SHOWN = 8;
const FIRST_LOOK_MS = 1000;
const LOOK_AGAIN_MS = 15000;
const POST = /^po_[0-9a-f]{12,}$/;

const plain = (regular) => regular;
const command = (more) => ({ peerView: 'tab', tab: 'chat', ...more });
const groupsText = (groups) => groups.join(', ');

// latelyFirst puts the channels that were opened last at the front, in that order.
function latelyFirst(rows, lately) {
  const at = new Map(lately.map((id, index) => [id, index]));
  const place = ({ ids }) => Math.min(...ids.map((id) => at.get(id) ?? Infinity));
  return rows.map((row) => ({ row, at: place(row) })).sort((a, b) => (a.at === b.at ? 0 : a.at - b.at)).map(({ row, at: now }) => ({ ...row, late: now < Infinity }));
}

// placeCommands go to each direct message and channel, and add to or invite to a channel:
// what follows from the snapshot and the list of channels. do.show(where) opens a place, and
// do.manage(what, channel, how) a dialog.
export function placeCommands({ snapshot, channels, lately = [], group = '', does, wiz = plain }) {
  const own = ownChannels(channels);
  const agents = (snapshot?.agents || []).filter((agent) => agent.agent_id && agent.title);
  const by = new Map(agents.map((agent) => [agent.agent_id, agent]));
  const direct = new Map(own.filter((channel) => directWith(channel.address)).map((channel) => [directWith(channel.address), channel]));
  const people = [
    ...agents.map((agent) => ({ id: agent.agent_id, name: agent.title, online: !!agent.online, groups: agent.groups || [] })),
    ...[...direct].filter(([id, channel]) => id && channel.name && !by.has(id)).map(([id, channel]) => ({ id, name: channel.name, online: false, groups: [], gone: true })),
  ].sort(peopleOrder({ group }));
  // Those of one name that stand in the same groups, or in none, have their short id too.
  const inGroups = ({ name, groups, gone }) => `${name}\n${groupsText(groups)}\n${!!gone}`;
  const alike = new Map();
  for (const one of people) alike.set(inGroups(one), (alike.get(inGroups(one)) || 0) + 1);
  const messages = people.map(({ id, name, online, groups, gone }) => command({
    agentTarget: id, id: `chat-dm:${id}`, ids: [id, direct.get(id)?.id, directAddress(id)].filter(Boolean), icon: wiz('💬', '🕊'), label: wiz(`DM ${name}`, `Whisper to ${name}`),
    hint: [groupsText(groups) || (gone ? 'no longer an agent' : 'in no group'), alike.get(inGroups({ name, groups, gone })) > 1 && id.slice(0, 12), online && 'online'].filter(Boolean).join(' · '),
    names: [name, ...groups.map((one) => `${one} ${name}`)], prefix: 'dm',
    keywords: `dm ${name} message ${name} direct chat whisper ${groups.map((one) => `dm ${one} ${name} dm ${name} in group ${one}`).join(' ')} ${id}`,
    run: () => does.show({ channel: directAddress(id) }),
  }));
  const rooms = [...own.filter((channel) => !isDirect(channel)), ...channels.filter((channel) => channel.along && !isDirect(channel))];
  const nameIn = (channel) => (channel.kind === 'main' ? channel.name : `${channel.no_group ? '' : channel.group}/${channel.name}`);
  const where = (channel) => [channel.no_group ? 'in no group' : channel.kind === 'main' ? 'all of the group' : channel.group, placeHint(channel)].filter(Boolean).join(' · ');
  const go = rooms.map((channel) => command({
    channelTarget: channel.id, groupTarget: channel.no_group ? null : channel.group, id: `chat-go:${channel.id}`, ids: [channel.id], icon: channel.private ? '🔒' : wiz('💬', '🗣'), label: wiz(`Go to #${channel.name}`, `Join the parley #${channel.name}`), hint: where(channel),
    names: [channel.name, nameIn(channel)], prefix: 'ch',
    keywords: `ch ${channel.name} channel ${nameIn(channel)} go to ${channel.name} open ${channel.id}`,
    run: () => does.show({ channel: channel.id }),
  }));
  const letIn = rooms.filter((channel) => allowedIn(channel, snapshot).invite).flatMap((channel) => [['add', 'Add', 'Bring'], ['invite', 'Invite', 'Bid']].map(([how, word, arcane]) => command({
    channelTarget: channel.id, groupTarget: channel.no_group ? null : channel.group, id: `chat-${how}:${channel.id}`, icon: wiz('＋', '✨'), label: wiz(`${word} somebody to #${channel.name}…`, `${arcane} a hero to #${channel.name}…`), hint: where(channel),
    keywords: `${how} agent member people to channel ${nameIn(channel)}`, run: () => does.manage('invite', channel, how),
  })));
  const groups = new Set((snapshot?.groups || []).filter((entry) => entry.archived).map((entry) => entry.name));
  const make = [...groupsForPicker(snapshot).filter((name) => !groups.has(name)), NO_GROUP].map((name) => command({
    groupTarget: name, icon: wiz('＋', '✨'), label: name === NO_GROUP ? wiz('Make a channel in no group…', 'Open a parley in no party…') : wiz(`Make a channel in ${name}…`, `Open a parley in ${name}…`),
    hint: wiz('new channel in the chat', 'a new place to parley'), keywords: `make create new channel in ${name === NO_GROUP ? 'no group free' : `group ${name}`} parley`,
    run: () => does.make(name),
  }));
  const [talk, rest] = [[], []];
  for (const row of latelyFirst([...messages, ...go], lately)) (row.late && talk.length < LATELY_SHOWN ? talk : rest).push(row);
  return { lately: talk, places: rest, more: [...make, ...letIn] };
}

// hereCommands are for what is open: the thread, and then its channel. folding ({ short, feed,
// threadFeed }) folds all their posts.
export function hereCommands({ opened, first, snapshot, mutes, writing, actions, does, folding = {}, wiz = plain }) {
  const thread = first && opened ? threadCommands({ opened, first, mutes, writing, actions, does, wiz }) : [];
  if (!opened) return thread;
  const direct = isDirect(opened);
  const what = direct ? 'conversation' : 'channel';
  const its = (id, icon, label, run, keywords = '') => command({ id: `chat-here:${id}`, icon, label, hint: direct ? `with ${opened.name}` : `#${opened.name}`, keywords: `this open ${what} ${keywords}`, run });
  const mute = muteItems({ channel: opened, actions, what: `this ${what}`, onMute: () => does.manage('mute', opened) });
  const fold = (items, hint) => items.map(({ key, on, label: words, run }) => command({ id: `chat-${key}:${hint}`, icon: on ? '▸' : '▾', label: words, hint, keywords: 'fold unfold collapse expand short long posts messages', run }));
  return [...thread, ...fold(allItems(folding.short, opened.id, folding.feed), direct ? `with ${opened.name}` : `#${opened.name}`), ...(first ? fold(allItems(folding.short, first.id, folding.threadFeed, ' in this thread'), shortTitle(shownLine(first))) : []), ...[
    allowedIn(opened, snapshot).invite && its('add', wiz('＋', '✨'), wiz('Add somebody to this channel…', 'Bring a hero to this parley…'), () => does.manage('invite', opened, 'add'), 'agent member people'),
    allowedIn(opened, snapshot).invite && its('invite', wiz('＋', '✨'), wiz('Invite somebody to this channel…', 'Bid a hero to this parley…'), () => does.manage('invite', opened, 'invite'), 'agent member people'),
    opened.version > 0 && its('search', '🔍', `Search in this ${what}`, () => does.show({ page: CHAT_SEARCH, item: searchItem({ messages: true, in: opened.id }), again: true }), 'find messages'),
    ...mute.map(({ key, label, run }) => its(key, key === 'mute' ? '🔕' : '🔔', key === 'mute' && opened.mute ? `Mute this ${what} for another time…` : label, run, 'mute unmute quiet silence')),
    hasNews(opened) && !opened.along && its('read', '✓', `Mark this ${what} as read`, () => actions.readAll(opened), 'all unread'),
    actions.copyLink && its('link', '🔗', `Copy the link to this ${what}`, () => actions.copyLink(chatLocation(opened.id)), 'url address'),
    !direct && its('who', '👥', 'Show who is in this channel', does.members, 'members people list'),
  ].filter(Boolean)];
}

// The title of a thread beside a command: its words need the room.
const shortTitle = (title) => (title.length > 40 ? `${title.slice(0, 39).trimEnd()}…` : title);

function threadCommands({ opened, first, mutes, writing, actions, does, wiz }) {
  const channel = { ...opened, along: needsYou(first.state) && opened.along !== 'direct' ? '' : opened.along };
  const may = canWrite(channel);
  const entries = new Map(postEntries({ post: first, channel: opened, writing: may ? writing : null, actions, react: null, onThread: () => {},
    mute: mutes?.threads.find((one) => one.thread === first.id), onMute: opened.along || !actions.mute ? null : (id) => does.manage('mute', null, '', id) }).flat().map((entry) => [entry.key, entry]));
  // Whether it is done goes by the same rule as in the thread's head.
  const settle = new Map(doneItems(first, settling(first, channel), actions).map((item) => [item.key, { icon: '✓', run: item.run }]));
  entries.delete('done');
  for (const key of ['done', 'confirm']) if (settle.has(key)) entries.set(key, settle.get(key));
  const its = (key, label, keywords, run = entries.get(key)?.run) => entries.has(key) && command({ id: `chat-thread:${key === 'done' && first.state?.done ? 'reopen' : key}`, icon: entries.get(key).icon, label, hint: wiz('the open thread', 'the open tale'), keywords: `this open thread ${keywords}`, run });
  return [
    its('done', first.state?.done ? 'Reopen this thread' : 'Mark this thread done', 'done finish close reopen'),
    its('confirm', 'Confirm that this thread is done', 'done finish close'),
    its('propose', 'Propose this thread as done', 'i think it’s done confirm', () => { proposing.value = first.id; }),
    its('unmute', 'Unmute this thread', 'mute quiet'),
    its('mute', entries.has('unmute') ? 'Mute this thread for another time…' : 'Mute this thread…', 'unmute quiet silence'),
    actions.copyLink && its('link', 'Copy the link to this thread', 'url address', () => actions.copyLink(chatLocation(opened.id, first.id))),
    its('task', 'Link a task to this thread…', 'board'),
  ].filter(Boolean);
}

// pageCommands are the chat's pages, and what is made of the text that is typed.
export function pageCommands({ snapshot, does, wiz = plain }) {
  const count = waitingCount(snapshot?.chat);
  const stuck = stuckAgents(snapshot).length;
  return {
    waiting: command({ id: 'chat-waiting', icon: '◆', label: wiz('Go to Waiting for you', 'Scry who awaits you'), hint: count ? `${count} in the chat` : 'nothing in the chat', keywords: 'chat waiting questions confirm for me', run: () => does.show({ page: CHAT_WAITING }) }),
    rest: [
      ...(stuck ? [command({ id: 'chat-stuck', icon: '❗', label: wiz('Go to Stuck in a terminal', 'Scry who is spellbound'), hint: `${stuck} in the chat`, keywords: 'chat agents permission question blocked terminal', run: () => does.show({ page: CHAT_STUCK }) })] : []),
      command({ id: 'chat-threads', icon: '☰', label: wiz('Go to Threads', 'Scry the tales'), hint: 'in the chat', keywords: 'chat threads open list', run: () => does.show({ page: CHAT_THREADS, again: true }) }),
      command({ id: 'chat-settings', icon: '⚙', label: wiz('Go to Chat settings', 'Scry the parley settings'), hint: 'Config › Chat', keywords: 'config preferences options chat', run: () => does.settings() }),
      command({ forQuery: (query) => (POST.test(query) ? { icon: '💬', label: `Go to ${query}`, hint: 'the post, in its thread', top: true, run: () => does.post(query) } : null) }),
      command({ forQuery: (query, { fits }) => (fits ? null : { icon: '🔍', label: `Search messages for “${query}”`, hint: 'in the chat', run: () => does.show({ page: CHAT_SEARCH, item: searchItem({ q: query, messages: true }), again: true }) }) }),
    ],
  };
}

// useChatCommands registers them while the tab is there. isHere says whether the Chat tab is
// the one that is seen, and load reads the channels that nobody read yet.
export function useChatCommands({ state, snapshot, finder, lately, opened, participants, first, writing, actions, folding, manage, make, members, notify }) {
  const latest = useRef(null); // builds the list
  const calls = useRef(null); // what the kept commands run
  const kept = useRef({ key: [], value: null });
  const isHere = () => !!globalThis.document.querySelector('nav [data-tab="chat"].active');
  const show = (where) => {
    if (!isHere()) {
      // The address says the thread, not the post in it: that is shown once the tab is there,
      // which can be later, as the palette that closes steps back first.
      const doc = globalThis.document;
      const arrived = (event) => { if (event.detail?.location?.tab === 'chat') setTimeout(() => state.show(where)); };
      if (where.at) doc.addEventListener('tclaude:restore-location', arrived, { once: true });
      if (!navigateToPath(toPath(chatLocation(where.channel || where.page, where.thread || where.item || '')))) doc.removeEventListener('tclaude:restore-location', arrived);
      return;
    }
    // The message field of the channel that is left keeps the focus from the next one.
    const { activeElement } = globalThis.document;
    if (activeElement?.closest?.('.chat-tab')) activeElement.blur();
    state.show(where);
  };
  const inChat = (run) => (...args) => { if (!isHere()) void navigateToPath('/chat'); run(...args); };
  const does = {
    show, members, make: inChat(make), manage: inChat(manage),
    settings: () => void navigateToPath('/config/chat'),
    async post(id) {
      try {
        const thing = await state.findThing(id);
        if (!thing?.channel || thing.gone) { notify(`There is no post ${id} here.`, true); return; }
        if (!thing.thread) folding.short?.show(keyOf(thing.id, true));
        show({ channel: thing.channel.id, thread: thing.thread || thing.id, ...(thing.thread && thing.seq ? { at: { post: thing.id, seq: thing.seq } } : {}) });
      } catch (error) { notify(error.message, true); }
    },
  };
  // look reads the channels again when that is a while ago. Nothing waits for it: what is new
  // comes into the open palette a moment later (COMMANDS_CHANGED_EVENT).
  const looked = useRef(-Infinity);
  const look = () => {
    const now = globalThis.performance.now();
    if (now - looked.current < LOOK_AGAIN_MS) return;
    looked.current = now;
    void finder?.load();
    if (!state.shown.peek()) void state.refresh();
  };
  latest.current = () => {
    const now = snapshot.peek();
    if (!now?.chat) return [];
    const here = isHere();
    const wizard = isWizardActive();
    const wiz = (regular, arcane) => (wizard ? arcane : regular);
    const list = state.list.peek();
    const all = finder?.channels.peek();
    look();
    const key = [now, list.channels, all, lately, opened?.group, wizard];
    if (!kept.current.value || key.some((one, at) => one !== kept.current.key[at])) {
      kept.current = { key, value: placeCommands({ snapshot: now, channels: everywhere(list.channels, all), lately, group: opened?.group, wiz, does: { show: (...args) => calls.current.show(...args), manage: (...args) => calls.current.manage(...args), make: (...args) => calls.current.make(...args) } }) };
    }
    const { lately: talk, places, more } = kept.current.value;
    const { waiting, rest } = pageCommands({ snapshot: now, does, wiz });
    const open = here ? hereCommands({ opened, first, snapshot: now, mutes: list.mutes, writing, actions, does, folding, wiz }) : [];
    // Share the visible place with commands built outside Chat. A hidden tab
    // must not lend its last selection to another view.
    if (here && opened && !opened.along) {
      waiting.chatContext = {
        channel: opened.id, group: opened.no_group ? '' : opened.group,
        direct: directWith(opened.address), members: participants?.channel || [],
        writers: first ? participants?.thread || [] : [],
      };
    }
    return [waiting, ...talk, ...open, ...rest, ...places, ...more].map((one) => ({ ...one, lead: here }));
  };
  calls.current = does;
  useEffect(() => registerCommandProvider('chat', () => latest.current()), []);
  const on = !!snapshot.value?.chat;
  useEffect(() => {
    if (!on) return undefined;
    const timer = setTimeout(look, FIRST_LOOK_MS); // the page itself comes first
    return () => clearTimeout(timer);
  }, [on]);
  const listed = state.list.value.channels;
  const found = finder?.channels.value;
  useEffect(() => { globalThis.document.dispatchEvent(new CustomEvent(COMMANDS_CHANGED_EVENT)); }, [listed, found]);
}
