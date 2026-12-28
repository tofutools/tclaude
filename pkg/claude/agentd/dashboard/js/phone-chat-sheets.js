// phone-chat-sheets.js -- the phone chat's sheets: what a post offers when it is
// touched and held, a post's text while it is changed, and who is in a channel.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { AgentsContext, agentsById, StuckContext } from './chat-tab-agents.js';
import { useStuck } from './chat-tab-stuck-page.js';
import { allowedIn, EditFields, InviteFields, inviteText, inviteTitle, useEdit, useInvite } from './chat-tab-manage.js';
import { MembersList, useChannelMembers, withWriters } from './chat-tab-members.js';
import { threadsItem } from './chat-tab-threads.js';
import { asYou, authorName, clockTime, isDirect, OPERATOR, postTitle, wordsOf, bothNames, peopleInEdit } from './chat-tab-model.js';
import { ProfileFields, profileTitle, useProfile } from './chat-tab-profile.js';
import { NamesContext } from './chat-tab-names.js';
import { Owners } from './chat-tab-owner.js';
import { nothingIn, useRefusal } from './chat-tab-nothing.js';
import { postText } from './chat-tab-drafts.js';
import { EmojiPicker } from './chat-tab-emoji.js';
import { PostSign } from './chat-tab-post-signs.js';
import { ReactIcon, whoReacted } from './chat-tab-reactions.js';
import { channelFacts } from './chat-tab-panes.js';
import { ChatTextarea } from './chat-tab-textarea.js';
import { DiscardAsk, useDraftGuard } from './phone-draft-guard.js';
import { MuteFields, muteItems, muteTitle } from './chat-tab-mute.js';
import { RenameFields, useRename } from './chat-tab-rename.js';
import { RefDetails } from './chat-tab-refs.js';
import { LinkPR } from './chat-tab-prs.js';
import { boardsOf, LinkTask, taskFrom } from './chat-tab-tasks.js';
import { openPhoneSheet, requestClosePhoneSheet } from './phone-sheet.js';
import { PROSE } from './phone-prose.js';
import { ButtonRow, SheetTitle } from './phone-ui.js';
import { Select, Textarea } from './ui-components.js';

const html = htm.bind(h);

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

function PostMenu({ post, parts, reactions, close }) {
  return html`<div class="phone-chat-menu">
    <p class="phone-chat-quote"><strong>${authorName(post)}</strong> ${clockTime(post.created_at)}<br />${asYou(postTitle(post.body), post.mentions) || post.files?.map((file) => file.filename).join(', ')}</p>
    <${React} post=${post} reactions=${reactions} close=${close} />
    ${parts.map(({ title, items }) => html`${title && html`<h3 class="ui-eyebrow phone-chat-menu-title">${title}</h3>`}<ul class="phone-menu" aria-label=${title || null}>${items.map((entry) => html`<li key=${entry.key}><button data-ui-exempt type="button" class=${`phone-menu-item${entry.danger ? ' phone-menu-danger' : ''}`}
      onClick=${() => { close(); entry.run(); }}><span class="phone-menu-icon" aria-hidden="true">${entry.sign ? html`<${PostSign} name=${entry.sign} />` : entry.icon}</span><span class="phone-menu-label">${entry.label}</span></button></li>`)}</ul>`)}
  </div>`;
}

function EditSheet({ post, channel, snapshot, people, names, absent, actions, close }) {
  const [text, setText] = useState(wordsOf(post));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const box = useRef(null);
  const root = useRef(null);
  const refusal = useRefusal(root);
  // After the sheet has given the focus to its first button.
  useEffect(() => { box.current?.focusEnd(); }, []);
  const guard = useDraftGuard(postText(text) !== wordsOf(post), busy, () => box.current);
  const save = async () => {
    const final = box.current?.final(text) ?? text;
    if (postText(final) === wordsOf(post)) { close(); return; }
    const nothing = !post.files?.length && !post.pick && nothingIn(final, bothNames(people).map(({ name }) => name));
    if (nothing) { refusal.refuse(nothing); box.current?.focus(); return; }
    setBusy(true);
    setError('');
    try {
      const answer = await actions.edit(post, postText(final));
      absent?.sent(post.id, answer);
      close();
    } catch (cause) {
      setError(cause.message);
      setBusy(false);
    }
  };
  return html`<div ref=${root} class="phone-chat-edit">
    <${SheetTitle}>Edit your post<//>
    <${NamesContext.Provider} value=${names}><${AgentsContext.Provider} value=${agentsById(snapshot?.value)}><${Owners} snapshot=${snapshot?.value} channel=${channel}><${ChatTextarea} id="phone-chat-edit" boxRef=${box} value=${text} onInput=${(next) => { refusal.clear(); setText(next); }} readOnly=${busy} people=${peopleInEdit(people, post.mentions)} label="The post's text" enterSends=${false} /><//><//><//>
    ${refusal.hint}
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    ${guard.asking ? html`<${DiscardAsk} what="this change" guard=${guard} close=${close} />`
      : html`<${ButtonRow} buttons=${[
        { key: 'cancel', label: 'Cancel', disabled: busy, onClick: () => requestClosePhoneSheet() },
        { key: 'save', label: busy ? 'Saving…' : 'Save', tone: 'pri', disabled: busy, onClick: save },
      ]} />`}
  </div>`;
}

// openPostMenu shows the parts (postMenu) of a post. editPost is what Edit there opens.
export function openPostMenu({ post, parts, reactions }) {
  openPhoneSheet({ label: 'Post', Body: PostMenu, props: { post, reactions, parts: parts.map(({ title, items }) => ({ title, items: items.filter(({ key }) => key !== 'react') })).filter(({ items }) => items.length) } });
}
export function editPost({ post, channel, writing, actions }) {
  openPhoneSheet({ label: 'Edit your post', Body: EditSheet, props: { post, channel, snapshot: writing.snapshot, people: writing.people, names: writing.names, absent: writing.absent, actions } });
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

function RenameSheet({ post, actions, close }) {
  const input = useRef(null);
  const rename = useRename({ post, actions, onDone: close });
  return html`<${FormSheet} title="Rename the thread" form=${rename} dirty=${rename.dirty} what="this name" save=${rename.busy ? 'Saving…' : 'Save'} focusRef=${input} close=${close}>
    <${RenameFields} post=${post} rename=${rename} inputRef=${input} /><//>`;
}
export const openRenameSheet = (props) => openPhoneSheet({ label: 'Rename the thread', Body: RenameSheet, props });

// Nothing takes the focus here: the keyboard would cover the agents.
function InviteSheet({ channel, snapshot, actions, close }) {
  const invite = useInvite({ channel, actions, onDone: close });
  return html`<${FormSheet} title=${inviteTitle(invite, channel)} form=${invite} dirty=${invite.ready} what="this choice" save=${inviteText(invite)} close=${close}>
    <${InviteFields} invite=${invite} channel=${channel} snapshot=${snapshot.value} actions=${actions} howFirst /><//>`;
}

function ProfileSheet({ of, close }) {
  const form = useProfile({ of, onDone: close });
  return html`<${FormSheet} title=${profileTitle(of)} form=${form} dirty=${form.dirty} what="this change" save=${form.busy ? 'Saving…' : 'Save'} close=${close}>
    <${ProfileFields} of=${of} form=${form} phone /><//>`;
}
export const openProfileSheet = (of) => openPhoneSheet({ label: profileTitle(of), Body: ProfileSheet, props: { of } });

function MuteSheet({ of, actions, close }) {
  return html`<div class="phone-chat-form"><${SheetTitle}>${muteTitle(of)}<//>
    <${MuteFields} of=${of} mutes=${actions.mutes()} actions=${actions} onDone=${close} /></div>`;
}

// openMuteSheet takes { channel }, { thread }, { group } or { machine }.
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

function LinkPRSheet({ close, ...rest }) {
  return html`<div><${SheetTitle}>Link a pull request<//><${LinkPR} phone ...${rest} onDone=${close} /></div>`;
}
export const openLinkPRSheet = (props) => openPhoneSheet({ label: 'Link a pull request', Body: LinkPRSheet, props });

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
    <p class="chat-manage-note">It goes to ${group ? `${group}’s` : 'the'} board, with the post and a link to it as its brief.</p>
    ${guard.asking ? html`<${DiscardAsk} what="this task" guard=${guard} close=${close} />` : html`<${ButtonRow} buttons=${[{ key: 'add', label: busy ? 'Adding…' : 'Add', tone: 'pri', disabled: busy || !title.trim() || !group, onClick: add }, { key: 'cancel', label: 'Cancel', disabled: busy, onClick: () => requestClosePhoneSheet() }]} />`}</form>`;
}
export const openNewTaskSheet = (props) => openPhoneSheet({ label: 'New task', Body: NewTaskSheet, props });

// FoldRow folds and unfolds all posts of what is open (allItems).
export const FoldRow = ({ items, close }) => items.length > 0 && html`<${ButtonRow} buttons=${items.map(({ key, label, run }) => ({ key, label, onClick: () => { close(); run(); } }))} />`;

function ThreadSheet({ items, close }) {
  return html`<div class="phone-chat-card"><${SheetTitle}>This thread<//><${FoldRow} items=${items} close=${close} /></div>`;
}
export const openThreadSheet = (props) => openPhoneSheet({ label: 'More about this thread', Body: ThreadSheet, props });

// openChannelForm opens one of the forms in the open sheet's place.
export function openChannelForm(what, props) {
  if (what === 'mute') { openMuteSheet({ channel: props.channel }, props.actions); return; }
  const [label, Body] = what === 'invite' ? ['Invite agents', InviteSheet] : ['Edit the channel', EditChannelSheet];
  openPhoneSheet({ label, Body, props });
}

// ChannelSheet is what a channel is, and who is in it with what they do. posts are the
// loaded ones, for those who wrote and are gone. inThread are those of the open thread. now is the
// open channel as it changes: its admins do while the sheet is open. onCard opens an agent's
// sheet in this one's place. folding (allItems) is of what is open.
function ChannelSheet({ channel: opened, now = null, snapshot, boxes, posts, inThread = null, folding = [], actions, onCard, onThreads, close }) {
  const agents = agentsById(snapshot.value);
  const channel = now?.value?.id === opened.id ? now.value : opened;
  const { members: here, pending, vacant } = useChannelMembers({ channel, snapshot: snapshot.value, load: actions.members, at: actions.membersAt?.value });
  const members = withWriters(here, posts, agents);
  const [query, setQuery] = useState('');
  const stuck = useStuck({ snapshot, actions, group: channel.group, leave: close });
  const can = allowedIn(channel, snapshot.value);
  // A form takes this sheet's place, for Back's sake as the agent's menu does.
  const form = (what) => () => openChannelForm(what, { channel, snapshot, actions });
  const act = (run) => () => { close(); void run(channel); };
  const takeOut = can.invite ? (member) => actions.takeOut(channel, member) : null;
  const parts = [...(inThread ? [{ key: 'thread', title: 'In this thread', members: inThread }] : []), { key: 'channel', title: 'In the channel', members }];
  return html`<${Owners} snapshot=${snapshot.value} channel=${channel}><${AgentsContext.Provider} value=${agents}><${StuckContext.Provider} value=${stuck}><div class="phone-chat-about">
    <${SheetTitle}>${channel.name}<//>
    <p class="phone-sheet-meta">${channelFacts(channel, snapshot.value, members.map(({ id }) => id))}</p>
    ${channel.description && html`<p>${channel.description}</p>`}
    <${ButtonRow} buttons=${[
      { key: 'threads', label: '☰ Threads', onClick: () => { close(); onThreads(threadsItem({ in: channel.id })); } },
      can.invite && { key: 'invite', label: '＋ Add', onClick: form('invite') },
      can.edit && { key: 'edit', label: '✎ Edit', onClick: form('edit') },
    ].filter(Boolean)} />
    ${can.spawn && actions.spawn && html`<${ButtonRow} buttons=${[{ key: 'spawn', label: 'Start an agent…', onClick: () => actions.spawn(channel) }]} />`}
    <${FoldRow} items=${folding} close=${close} />
    <${MembersList} parts=${parts} boxes=${boxes} query=${query} setQuery=${setQuery} pending=${pending} vacant=${vacant}
      onTakeOut=${takeOut} onTakeBack=${can.invite ? (one) => actions.takeBack(channel, one) : null} onCard=${(agent) => onCard(agent, { current: channel, members: here, onTakeOut: here.some(({ id, invited, steward }) => id === agent.id && (invited || steward)) && takeOut ? () => takeOut(here.find(({ id }) => id === agent.id)) : null })} />
    ${muteItems({ channel, actions, onMute: form('mute') }).map((item) => html`<${ButtonRow} key=${item.key} buttons=${[{ key: item.key, label: item.label, onClick: item.key === 'mute' ? item.run : act(item.run) }]} />`)}
    ${(can.archive || can.reopen || can.leave) && html`<${ButtonRow} buttons=${[
      can.archive && { key: 'archive', label: 'Archive', onClick: act(actions.archive) },
      can.reopen && { key: 'reopen', label: 'Open it again', tone: 'pri', onClick: act(actions.reopen) },
      can.leave && { key: 'leave', label: 'Leave', tone: 'no', onClick: act(actions.leave) },
    ].filter(Boolean)} />`}
    ${channel.along && !channel.read_only && channel.along !== 'direct' && html`<${ButtonRow} buttons=${[{ key: 'join', label: 'Join', tone: 'pri', onClick: act(actions.join) }]} />`}
  </div><//><//><//>`;
}

export function openChannelSheet(props) {
  if (isDirect(props.channel)) return;
  openPhoneSheet({ label: `About ${props.channel.name}`, Body: ChannelSheet, props });
}
