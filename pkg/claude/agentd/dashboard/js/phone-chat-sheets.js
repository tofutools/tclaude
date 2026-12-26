// phone-chat-sheets.js -- the phone chat's sheets: what a post offers when it is
// touched and held, a post's text while it is changed, and who is in a channel.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AgentsContext, agentsById } from './chat-tab-agents.js';
import { allowedIn, EditFields, InviteFields, inviteText, inviteTitle, useEdit, useInvite } from './chat-tab-manage.js';
import { adminItem, MembersList, useChannelMembers, withWriters } from './chat-tab-members.js';
import { threadsItem } from './chat-tab-threads.js';
import { authorName, canDelete, canEdit, chatLocation, clockTime, isDirect, OPERATOR, postTitle, wordsOf } from './chat-tab-model.js';
import { NamesContext } from './chat-tab-names.js';
import { Owners } from './chat-tab-owner.js';
import { postText } from './chat-tab-drafts.js';
import { EmojiPicker } from './chat-tab-emoji.js';
import { ReactIcon, whoReacted } from './chat-tab-reactions.js';
import { channelFacts } from './chat-tab-panes.js';
import { ChatTextarea } from './chat-tab-textarea.js';
import { writeClipboard } from './insecure-origin.js';
import { toPath } from './nav-history-core.js';
import { DiscardAsk, useDraftGuard } from './phone-draft-guard.js';
import { canPropose, proposing } from './chat-tab-propose.js';
import { MuteFields, muteItems, muteTitle } from './chat-tab-mute.js';
import { RefDetails } from './chat-tab-refs.js';
import { boardsOf, isThread, LinkTask, linking, taskFrom } from './chat-tab-tasks.js';
import { openPhoneSheet, requestClosePhoneSheet } from './phone-sheet.js';
import { PROSE } from './phone-prose.js';
import { ButtonRow, SheetTitle } from './phone-ui.js';
import { Select, Textarea } from './ui-components.js';

const html = htm.bind(h);

const link = (channel, post) => new URL(toPath(chatLocation(channel, post)), globalThis.location.href).href;

async function copy(text, what, notify) {
  try {
    await writeClipboard(text);
    notify(`${what} copied`, false);
  } catch (error) {
    notify(`Not copied: ${error.message}`, true);
  }
}

// postEntries are what a post offers. onThread is there in a channel, writing
// where the operator can write.
export function postEntries({ post, channel, onThread, writing, actions, edit }) {
  const { notify } = actions;
  const done = !!post.state?.done;
  return [
    onThread && { key: 'thread', icon: '💬', label: isThread(post.state) ? 'Open the thread' : 'Answer in thread', run: () => onThread(post.id) },
    post.body && { key: 'copy', icon: '⧉', label: 'Copy text', run: () => copy(post.body, 'Text', notify) },
    { key: 'link', icon: '🔗', label: 'Copy link', run: () => copy(link(channel.id, post.thread || post.id), 'Link', notify) },
    !channel.along && { key: 'unread', icon: '●', label: 'Mark unread', run: () => actions.markUnread(post) },
    writing && onThread && canPropose(post) && { key: 'propose', icon: '✓', label: 'I think it’s done', run: () => { proposing.value = post.id; onThread(post.id); } },
    writing && (post.state || onThread) && { key: 'done', icon: done ? '↺' : '✓', label: done ? 'Reopen thread' : 'Mark done', run: () => actions.setDone(post.id, !done) },
    writing && !post.thread && { key: 'task', icon: '☑', label: 'Link a task', run: () => { linking.value = post; } },
    writing && canEdit(post) && { key: 'edit', icon: '✎', label: 'Edit', run: () => edit(post) },
    writing && canDelete(post) && { key: 'delete', icon: '🗑', label: 'Delete…', danger: true, run: () => actions.remove(post) },
  ].filter(Boolean);
}

// EmojiSheet picks a reaction to a post.
function EmojiSheet({ post, reactions, close }) {
  return html`<div class="phone-chat-emoji"><${SheetTitle}>Add a reaction<//>
    <${EmojiPicker} phone lately=${reactions.lately()} onPick=${(emoji) => { close(); void reactions.add(post, emoji); }} /></div>`;
}
export const openEmojiSheet = (post, reactions) => openPhoneSheet({ label: 'Add a reaction', Body: EmojiSheet, props: { post, reactions } });

// How many of those used lately fit beside the one that leads to all.
const QUICK = 5;

// React is on top of a post's menu: a few emojis, one's own marked, and who has reacted.
function React({ post, reactions, close }) {
  const shown = reactions ? reactions.of(post) : post.reactions || [];
  const mine = new Set(shown.filter(({ who }) => who.some(({ id }) => id === OPERATOR)).map(({ emoji }) => emoji));
  return html`${reactions && html`<div class="phone-chat-react" role="group" aria-label="React">${reactions.lately().slice(0, QUICK).map((emoji) => html`<button data-ui-exempt key=${emoji} type="button" aria-pressed=${mine.has(emoji)} aria-label=${`React with ${emoji}`}
      onClick=${() => { close(); void reactions.toggle(post, emoji); }}>${emoji}</button>`)}
      <button data-ui-exempt type="button" aria-label="Another reaction" onClick=${() => openEmojiSheet(post, reactions)}><${ReactIcon} /></button></div>`}
    ${shown.length > 0 && html`<ul class="phone-chat-reacted" aria-label="Reactions">${shown.map(({ emoji, who }) => html`<li key=${emoji}><span>${emoji}</span> ${whoReacted(who)}</li>`)}</ul>`}`;
}

function PostMenu({ post, entries, reactions, close }) {
  return html`<div class="phone-chat-menu">
    <p class="phone-chat-quote"><strong>${authorName(post)}</strong> ${clockTime(post.created_at)}<br />${postTitle(post.body) || post.files?.map((file) => file.filename).join(', ')}</p>
    <${React} post=${post} reactions=${reactions} close=${close} />
    <ul class="phone-menu">${entries.map((entry) => html`<li key=${entry.key}><button data-ui-exempt type="button" class=${`phone-menu-item${entry.danger ? ' phone-menu-danger' : ''}`}
      onClick=${() => { close(); entry.run(); }}><span class="phone-menu-icon" aria-hidden="true">${entry.icon}</span><span class="phone-menu-label">${entry.label}</span></button></li>`)}</ul>
  </div>`;
}

function EditSheet({ post, channel, snapshot, people, names, absent, actions, close }) {
  const [text, setText] = useState(wordsOf(post));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const box = useRef(null);
  // After the sheet has given the focus to its first button.
  useEffect(() => { box.current?.focus(); }, []);
  const guard = useDraftGuard(postText(text) !== wordsOf(post), busy, () => box.current);
  const save = async () => {
    if (postText(text) === wordsOf(post)) { close(); return; }
    setBusy(true);
    setError('');
    try {
      const answer = await actions.edit(post, postText(text));
      absent?.sent(post.id, answer);
      close();
    } catch (cause) {
      setError(cause.message);
      setBusy(false);
    }
  };
  const empty = !postText(text) && !post.files?.length && !post.pick;
  return html`<div class="phone-chat-edit">
    <${SheetTitle}>Edit your post<//>
    <${NamesContext.Provider} value=${names}><${AgentsContext.Provider} value=${agentsById(snapshot?.value)}><${Owners} snapshot=${snapshot?.value} channel=${channel}><${ChatTextarea} id="phone-chat-edit" boxRef=${box} value=${text} onInput=${setText} readOnly=${busy} people=${people} label="The post's text" enterSends=${false} /><//><//><//>
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    ${guard.asking ? html`<${DiscardAsk} what="this change" guard=${guard} close=${close} />`
      : html`<${ButtonRow} buttons=${[
        { key: 'cancel', label: 'Cancel', disabled: busy, onClick: () => requestClosePhoneSheet() },
        { key: 'save', label: busy ? 'Saving…' : 'Save', tone: 'pri', disabled: busy || empty, onClick: save },
      ]} />`}
  </div>`;
}

export function openPostMenu({ post, channel, onThread, writing, actions }) {
  const edit = (one) => openPhoneSheet({ label: 'Edit your post', Body: EditSheet, props: { post: one, channel, snapshot: writing.snapshot, people: writing.people, names: writing.names, absent: writing.absent, actions } });
  openPhoneSheet({ label: 'Post', Body: PostMenu, props: { post, reactions: writing?.reactions, entries: postEntries({ post, channel, onThread, writing, actions, edit }) } });
}

// FormSheet is a form of chat-tab-manage.js in a sheet, with its buttons.
function FormSheet({ title, form, dirty, what, save, focusRef, close, children }) {
  useEffect(() => { focusRef?.current?.focus(); }, []);
  const guard = useDraftGuard(dirty, form.busy, () => focusRef?.current);
  return html`<div class="phone-chat-form">
    <${SheetTitle}>${title}<//>
    ${children}
    ${form.error && html`<div class="ui-error" role="alert">${form.error}</div>`}
    ${guard.asking ? html`<${DiscardAsk} what=${what} guard=${guard} close=${close} />`
      : html`<${ButtonRow} buttons=${[
        { key: 'cancel', label: 'Cancel', disabled: form.busy, onClick: () => requestClosePhoneSheet() },
        { key: 'save', label: save, tone: 'pri', disabled: form.busy || !form.ready, onClick: form.submit },
      ]} />`}
  </div>`;
}

function EditChannelSheet({ channel, snapshot, actions, close }) {
  const can = allowedIn(channel, snapshot.value);
  const first = useRef(null);
  const edit = useEdit({ channel, can, actions, onDone: close });
  return html`<${FormSheet} title=${`Edit ${channel.name}`} form=${edit} dirty=${edit.dirty} what="this change" save=${edit.busy ? 'Saving…' : 'Save'} focusRef=${first} close=${close}>
    <${EditFields} edit=${edit} can=${can} nameRef=${first} /><//>`;
}

// Nothing takes the focus here: the keyboard would cover the agents.
function InviteSheet({ channel, snapshot, actions, close }) {
  const invite = useInvite({ channel, actions, onDone: close });
  return html`<${FormSheet} title=${inviteTitle(invite, channel)} form=${invite} dirty=${invite.ready} what="this choice" save=${inviteText(invite)} close=${close}>
    <${InviteFields} invite=${invite} channel=${channel} snapshot=${snapshot.value} actions=${actions} howFirst /><//>`;
}

function MuteSheet({ of, actions, close }) {
  return html`<div class="phone-chat-form"><${SheetTitle}>${muteTitle(of)}<//>
    <${MuteFields} of=${of} mutes=${actions.mutes()} actions=${actions} onDone=${close} /></div>`;
}

// openMuteSheet takes { channel }, { thread } or { group }.
export const openMuteSheet = (of, actions) => openPhoneSheet({ label: muteTitle(of), Body: MuteSheet, props: { of, actions } });

function RefSheet({ thing, open, actions, close }) {
  return html`<div class="phone-chat-card"><${RefDetails} thing=${thing} />
    <${ButtonRow} buttons=${[{ key: 'open', label: 'Open', tone: 'pri', onClick: () => { close(); open(thing); } }, { key: 'copy', label: 'Copy id', onClick: () => { close(); void actions.copyId(thing.id); } }]} /></div>`;
}

export const openRefSheet = (thing, open, actions) => openPhoneSheet({ label: 'About this link', Body: RefSheet, props: { thing, open, actions } });

function LinkTaskSheet({ close, ...rest }) {
  return html`<div><${SheetTitle}>Link a task<//><${LinkTask} phone ...${rest} onDone=${close} /></div>`;
}
export const openLinkSheet = (props) => openPhoneSheet({ label: 'Link a task', Body: LinkTaskSheet, props });

// NewTaskSheet makes a task of a thread: its title, and the board where it is not clear.
function NewTaskSheet({ post, snapshot, group: suggested, actions, close }) {
  const groups = boardsOf(snapshot).map(({ name }) => name);
  const { title: first, body } = taskFrom(post);
  const [title, setTitle] = useState(first);
  const [group, setGroup] = useState(groups.includes(suggested) ? suggested : '');
  const [busy, setBusy] = useState(false);
  const field = useRef(null);
  const guard = useDraftGuard(title !== first, busy, () => field.current);
  const add = async (event) => {
    event?.preventDefault();
    if (busy || !title.trim() || !group) return;
    setBusy(true);
    if (await actions.newTask(group, { title: title.trim(), body, thread: post.id })) close(); else setBusy(false);
  };
  return html`<form class="phone-chat-new-task" onSubmit=${add}><${SheetTitle}>New task from this thread<//>
    ${groups.includes(suggested) ? null : html`<label>Board<${Select} name="chat-task-board" value=${group} disabled=${busy} onChange=${(event) => setGroup(event.currentTarget.value)}>
      <option value="">Pick a board</option>${groups.map((name) => html`<option key=${name} value=${name}>${name}</option>`)}<//></label>`}
    <label>Title<${Textarea} domRef=${field} name="chat-task-title" rows="3" maxLength=${200} ...${PROSE} value=${title} disabled=${busy} onInput=${(event) => setTitle(event.currentTarget.value.replace(/\n/g, ' '))} /></label>
    <p class="chat-manage-note">It goes to the ideas${group ? ` of ${group}` : ''}, with the post and a link to it as its brief.</p>
    ${guard.asking ? html`<${DiscardAsk} what="this task" guard=${guard} close=${close} />` : html`<${ButtonRow} buttons=${[{ key: 'add', label: busy ? 'Adding…' : 'Add', tone: 'pri', disabled: busy || !title.trim() || !group, onClick: add }, { key: 'cancel', label: 'Cancel', disabled: busy, onClick: () => requestClosePhoneSheet() }]} />`}</form>`;
}
export const openNewTaskSheet = (props) => openPhoneSheet({ label: 'New task', Body: NewTaskSheet, props });

// openChannelForm opens one of the forms in the open sheet's place.
export function openChannelForm(what, props) {
  if (what === 'mute') { openMuteSheet({ channel: props.channel }, props.actions); return; }
  const [label, Body] = what === 'invite' ? ['Invite agents', InviteSheet] : ['Edit the channel', EditChannelSheet];
  openPhoneSheet({ label, Body, props });
}

// ChannelSheet is what a channel is, and who is in it with what they do. posts are the
// loaded ones, for those who wrote and are gone. inThread are those of the open thread. now is the
// open channel as it changes: its admins do while the sheet is open.
function ChannelSheet({ channel: opened, now = null, snapshot, boxes, posts, inThread = null, actions, onOpen, onThreads, close }) {
  const agents = agentsById(snapshot.value);
  const channel = now?.value?.id === opened.id ? now.value : opened;
  const { members: here, pending, vacant } = useChannelMembers({ channel, snapshot: snapshot.value, load: actions.members, at: actions.membersAt?.value });
  const members = withWriters(here, posts, agents);
  const [query, setQuery] = useState('');
  const can = allowedIn(channel, snapshot.value);
  // A form takes this sheet's place, for Back's sake as the agent's menu does.
  const form = (what) => () => openChannelForm(what, { channel, snapshot, actions });
  const act = (run) => () => { close(); void run(channel); };
  // The terminal and the permissions are no sheets, so this one closes. The agent's menu is one, and takes this
  // one's place with its history step: closing first would break Back (phone-agent-menu.js).
  const leaving = (run) => (...what) => { close(); return run(...what); };
  const inSheet = { ...actions, terminal: leaving(actions.terminal), permissions: leaving(actions.permissions) };
  // Taking the last admin away asks first, and that dialog would lie behind the sheet.
  const setAdmin = (of, one, on) => (!on && of.admins?.length === 1 ? leaving(actions.setAdmin) : actions.setAdmin)(of, one, on);
  const parts = [...(inThread ? [{ key: 'thread', title: 'In this thread', members: inThread }] : []), { key: 'channel', title: 'In the channel', members }];
  return html`<${Owners} snapshot=${snapshot.value} channel=${channel}><${AgentsContext.Provider} value=${agents}><div class="phone-chat-about">
    <${SheetTitle}>${channel.name}<//>
    <p class="phone-sheet-meta">${channelFacts(channel, snapshot.value, members.map(({ id }) => id))}</p>
    ${channel.description && html`<p>${channel.description}</p>`}
    <${ButtonRow} buttons=${[
      { key: 'threads', label: '☰ Threads', onClick: () => { close(); onThreads(threadsItem({ in: channel.id })); } },
      can.invite && { key: 'invite', label: '＋ Add', onClick: form('invite') },
      can.edit && { key: 'edit', label: '✎ Edit', onClick: form('edit') },
    ].filter(Boolean)} />
    ${can.spawn && actions.spawn && html`<${ButtonRow} buttons=${[{ key: 'spawn', label: 'Spawn agent…', onClick: () => actions.spawn(channel) }]} />`}
    <${MembersList} parts=${parts} group=${channel.group || ''} boxes=${boxes} query=${query} setQuery=${setQuery} pending=${pending} vacant=${vacant} adminOf=${(member) => adminItem({ ...member, channel, members: here, actions: { setAdmin }, short: true })}
      onTakeOut=${can.invite ? (member) => actions.takeOut(channel, member) : null} onTakeBack=${can.invite ? (one) => actions.takeBack(channel, one) : null} actions=${inSheet} onOpen=${(id) => { close(); onOpen(id); }} />
    ${muteItems({ channel, actions, onMute: form('mute') }).map((item) => html`<${ButtonRow} key=${item.key} buttons=${[{ key: item.key, label: item.label, onClick: item.key === 'mute' ? item.run : act(item.run) }]} />`)}
    ${(can.archive || can.reopen || can.leave) && html`<${ButtonRow} buttons=${[
      can.archive && { key: 'archive', label: 'Archive', onClick: act(actions.archive) },
      can.reopen && { key: 'reopen', label: 'Open it again', tone: 'pri', onClick: act(actions.reopen) },
      can.leave && { key: 'leave', label: 'Leave', tone: 'no', onClick: act(actions.leave) },
    ].filter(Boolean)} />`}
    ${channel.along && !channel.read_only && channel.along !== 'direct' && html`<${ButtonRow} buttons=${[{ key: 'join', label: 'Join', tone: 'pri', onClick: act(actions.join) }]} />`}
  </div><//><//>`;
}

export function openChannelSheet(props) {
  if (isDirect(props.channel)) return;
  openPhoneSheet({ label: `About ${props.channel.name}`, Body: ChannelSheet, props });
}
