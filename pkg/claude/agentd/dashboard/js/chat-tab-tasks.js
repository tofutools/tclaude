// chat-tab-tasks.js -- the board tasks of a thread: a line for each under its first post, as
// the board has it now, and the search that links one. They come with the thread's state;
// what changes on a board after that comes by the store of chat-tab-refs.js.

import { h } from 'preact';
import { useContext, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { chatLocation, postTitle } from './chat-tab-model.js';
import { linkingPR, PRLines } from './chat-tab-prs.js';
import { canPropose, proposing, useKeepFocus } from './chat-tab-propose.js';
import { restsOn } from './chat-tab-hover.js';
import { refOf, RefsContext, useFound } from './chat-tab-refs.js';
import { GroupCombobox } from './group-picker.js';
import { toPath } from './nav-history-core.js';
import { Button, Input } from './ui-components.js';
import { Dialog } from './ui-dialog.js';

const html = htm.bind(h);

// linking is the first post of the thread that a task is being linked to, and creating the
// one that a new task is made from.
export const linking = signal(null);
export const creating = signal(null);

const CLOSED_GROUP = (group) => group.archived || group.fleet_node;
// boardsOf are the groups whose board a new task can go to.
export const boardsOf = (snapshot) => (snapshot?.groups || []).filter((group) => group?.name && !CLOSED_GROUP(group));
// A task holds less than a post does, in bytes, and none of these characters (taskboard.go).
const TITLE_BYTES = 200;
const BRIEF_BYTES = 8192;
const plain = (text) => text.replace(/\r\n?/g, '\n').replace(/(?![\n\t])[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, '');
const bytes = (text) => new TextEncoder().encode(text).length;
function cutTo(text, max) {
  if (bytes(text) <= max) return text;
  let out = '';
  let left = max - bytes('…');
  for (const letter of text) {
    left -= bytes(letter);
    if (left < 0) break;
    out += letter;
  }
  return `${out.trimEnd()}…`;
}
// taskFrom is what a new task has from its thread.
export function taskFrom(post, origin = globalThis.location?.origin) {
  const from = `From the chat: ${origin}${toPath(chatLocation(post.channel_id || post.channel, post.id))}`;
  const said = cutTo(plain(post.body || ''), BRIEF_BYTES - bytes(`\n\n${from}`));
  return { title: cutTo(plain(postTitle(post.state?.name || post.title || post.body || '')), TITLE_BYTES), body: [said, from].filter(Boolean).join('\n\n') };
}

// tasksOf are a thread's tasks as they are now. One that is hidden or gone has an id only.
export const tasksOf = (state, things = new Map()) => (state?.tasks || []).map((task) => {
  const now = things.get(task.id);
  return now && !now.hidden ? now : task.hidden || task.gone ? task : { ...task, kind: 'task' };
});
const isOver = (task) => ['done', 'dropped'].includes(task.status) || !!task.gone;
// allOver: nothing is left to do, and something was.
export const allOver = (tasks) => tasks.length > 0 && tasks.every(isOver) && tasks.some((task) => task.status === 'done');
// countText names all that are over, so that one sees how many remain.
export const countText = (tasks) => [`${tasks.length} tasks`, ...['done', 'dropped', 'deleted'].map((end) => {
  const count = tasks.filter((task) => (task.gone ? 'deleted' : task.status) === end).length;
  return count ? `${count} ${end}` : '';
})].filter(Boolean).join(', ');

const toneOf = (task) => (task.status === 'done' ? 'done' : task.blocked || task.status === 'blocked' ? 'blocked' : task.assignee && task.status !== 'dropped' ? 'going' : 'quiet');
const prText = ({ number, state }) => `PR #${number}${state ? `, ${state}` : ''}`;

function useTasks(state) {
  const context = useContext(RefsContext);
  const ids = (state?.tasks || []).filter((task) => !task.hidden && !task.gone).map(({ id }) => id).join(' ');
  useEffect(() => { if (ids) context?.refs.want(ids.split(' ')); }, [context, ids]);
  // A post without tasks is not drawn again for those of others.
  return state?.tasks?.length ? tasksOf(state, context?.refs.things.value) : [];
}

const Facts = ({ task }) => html`<span class="ui-tag chat-task-stage" data-tone=${toneOf(task)}>${task.stage_name || task.status}</span>
  <span class="chat-task-title">${task.title}</span>
  <span class="chat-task-more">${[task.blocked, task.assignee?.name, task.pr && prText(task.pr)].filter(Boolean).join(' · ')}</span>`;

function TaskLine({ task, onUnlink }) {
  const row = useRef(null);
  useKeepFocus(row);
  const context = useContext(RefsContext);
  const off = onUnlink && html`<${Button} size="sm" class="chat-task-off" aria-label=${`Take ${task.title || task.id} off this thread`} title="Take it off this thread. It stays on its board." onClick=${() => onUnlink(task)}>✕<//>`;
  if (task.hidden || task.gone) {
    return html`<li ref=${row} class="chat-task"><span class="chat-task-line chat-task-none" title=${task.id}><span aria-hidden="true">☑</span> ${task.hidden ? 'a task on another board' : html`<s>${task.id}</s> no longer on a board`}</span>${off}</li>`;
  }
  const peek = (event, byKeyboard) => context?.peek?.(task, event.currentTarget, byKeyboard);
  const leave = () => context?.peek?.(null);
  return html`<li ref=${row} class="chat-task"><button data-ui-exempt type="button" class="chat-task-line" data-ref=${task.id} disabled=${!context?.open}
    onPointerMove=${(event) => { if (restsOn(event)) peek(event); }} onMouseLeave=${leave} onBlur=${leave} onFocus=${(event) => { if (event.currentTarget.matches(':focus-visible')) peek(event, true); }}
    onClick=${(event) => { event.stopPropagation(); context.closeCard?.(); context.open(task); }}><span class="chat-task-mark" aria-hidden="true">☑</span> <${Facts} task=${task} /></button>${off}</li>`;
}

// AllOver offers the end of a thread whose tasks are all done.
function AllOver({ post, one, actions }) {
  const root = useRef(null);
  useKeepFocus(root);
  return html`<span ref=${root} class="chat-tasks-over">${one ? 'Its task is done.' : 'All its tasks are done.'} ${canPropose(post)
    ? html`<${Button} size="sm" variant="success" onClick=${() => { proposing.value = post.id; }}>I think it’s done<//>`
    : html`<${Button} size="sm" variant="success" onClick=${() => actions.setDone(post.id, true)}>✓ Mark done<//>`}</span>`;
}

const FEW = 2;

// TaskLines is under a thread's first post. full is in the thread itself: all of them, with
// what can be done about them. In a channel more than two are one line until it is clicked, and prs,
// the marks of the pull requests, stand beside them.
export function TaskLines({ post, actions = null, full = false, prs = null }) {
  const tasks = useTasks(post.state);
  const [open, setOpen] = useState(false);
  const link = full && actions?.linkTask && !post.deleted_at;
  if (!tasks.length && !link && !(full && post.state?.prs?.length)) return null;
  const many = !full && tasks.length > FEW;
  return html`<div class=${`chat-tasks${full ? ' chat-tasks-full' : ''}`}>
    <div class="chat-tasks-list">
      ${many && html`<button data-ui-exempt type="button" class="chat-task-line chat-tasks-count" aria-expanded=${open} onClick=${() => setOpen(!open)}><span class="chat-task-mark" aria-hidden="true">☑</span> ${countText(tasks)} <span aria-hidden="true">${open ? '▴' : '▾'}</span></button>`}
      ${tasks.length > 0 && (!many || open) && html`<ul aria-label="Tasks">${tasks.map((task) => html`<${TaskLine} key=${task.id} task=${task} onUnlink=${link ? () => actions.linkTask(post.id, task, false) : null} />`)}</ul>`}
    </div>
    ${!full && prs}
    ${full && !post.deleted_at && html`<${PRLines} post=${post} onUnlink=${link && actions.linkPR ? (pr) => actions.linkPR(post.id, pr, false) : null} />`}
    ${link && html`<div class="chat-tasks-foot"><${Button} size="sm" class="chat-task-add" onClick=${() => { linking.value = post; }}>＋ Link a task<//><${Button} size="sm" class="chat-task-add" onClick=${() => { creating.value = post; }}>＋ New task<//>${actions.linkPR && html`<${Button} size="sm" class="chat-task-add" onClick=${() => { linkingPR.value = post; }}>＋ Link a PR<//>`}
      ${allOver(tasks) && !post.state.done && !post.state.proposed && html`<${AllOver} post=${post} one=${tasks.length === 1} actions=${actions} />`}</div>`}
  </div>`;
}

// FoldedTasks is what the line of a done thread says of them.
export function FoldedTasks({ state }) {
  const tasks = useTasks(state);
  if (!tasks.length) return null;
  const [one] = tasks;
  const text = tasks.length > 1 ? countText(tasks) : one.stage_name || '';
  return html`<span class="chat-folded-tasks" title=${tasks.map((task) => [task.stage_name, task.title || task.id].filter(Boolean).join(': ')).join('\n')}>☑ ${text}</span>`;
}

// LinkTask finds a task by its words, its id or its address, and links it.
export function LinkTask({ post, refs, find, actions, onDone, phone = false }) {
  const [words, setWords] = useState('');
  const [busy, setBusy] = useState(false);
  const box = useRef(null);
  useEffect(() => { box.current?.focus(); }, []);
  const search = useMemo(() => (text) => find(text, 'task'), [find]);
  const id = refOf(words);
  const { choices, late } = useFound(id ? null : words, search);
  useEffect(() => { if (id) refs.want([id]); }, [id]);
  const known = id && refs.things.value.get(id);
  const rows = id ? [known].filter((thing) => thing?.kind === 'task' && !thing.gone) : choices.map(({ thing }) => thing);
  const has = new Set((post.state?.tasks || []).map((task) => task.id));
  // What Enter takes is the first one, and only when it was looked for.
  const first = !phone && words.trim() && !late && rows[0] && !has.has(rows[0].id) ? rows[0] : null;
  const take = async (task) => {
    if (busy) return;
    setBusy(true);
    if (await actions.linkTask(post.id, task, true)) onDone(); else setBusy(false);
  };
  const onKeyDown = (event) => {
    if (event.key !== 'Enter' || event.isComposing) return;
    event.preventDefault();
    if (first) void take(first); else if (phone) event.currentTarget.blur();
  };
  return html`<div class="chat-link-task">
    <${Input} domRef=${box} type="search" name="chat-link-task" aria-label="Find a task" placeholder="Words of its title, its id or its address" value=${words} disabled=${busy} onInput=${(event) => setWords(event.currentTarget.value)} onKeyDown=${onKeyDown} />
    <ul aria-label="Tasks" aria-busy=${late}>${rows.map((task) => html`<li key=${task.id}><button data-ui-exempt type="button" class="chat-task-line" data-enter=${task === first ? 'on' : null} disabled=${busy || has.has(task.id)} onClick=${() => take(task)}><${Facts} task=${task} /><small>${has.has(task.id) ? 'linked' : task.group}</small></button></li>`)}</ul>
    ${!rows.length && !late && (!id || known) && html`<p class="ui-empty">No task fits.</p>`}
    <${Button} class="chat-task-new" disabled=${busy} onClick=${() => { onDone(); creating.value = post; }}>＋ New task from this thread…<//>
  </div>`;
}

// NewTaskFromThread asks for the board where the channel is in no group, and then is the
// board's own dialog.
export function NewTaskFromThread({ snapshot, channel, actions }) {
  const post = creating.value;
  const [picked, setPicked] = useState('');
  // Its board is that of the channel it was opened in: Back opens another one under it.
  const at = useRef({});
  if (at.current.post !== post) at.current = { post, group: post?.board ?? (channel?.group || '') };
  const [board, setBoard] = useState(null);
  const close = () => { creating.value = null; setPicked(''); };
  useEffect(() => close, []);
  useEffect(() => { if (post && !board) loadBoard().then((it) => setBoard(() => it), (error) => { actions.notify(error.message, true); close(); }); }, [post]);
  if (!post || !board) return null;
  const groups = boardsOf(snapshot);
  const group = groups.find(({ name }) => name === (picked || at.current.group));
  if (!group) {
    return html`<${Dialog} id="chat-new-task" dialogClass="cron-create-modal" title="New task: on which board?" onClose=${close} cancel="Cancel">
      <${GroupCombobox} groups=${groups.map(({ name }) => name)} value="" ariaLabel="Board" onChange=${setPicked} /><//>`;
  }
  return html`<${board} group=${group} post=${post} actions=${actions} onClose=${close} />`;
}
const loadBoard = async () => (await import('./chat-tab-new-task.js')).NewTask;

export function LinkTaskDialog({ refs, find, actions }) {
  const post = linking.value;
  const close = () => { linking.value = null; };
  useEffect(() => close, []);
  if (!post) return null;
  return html`<${Dialog} id="chat-link-task" dialogClass="cron-create-modal chat-link-dialog" title="Link a task" onClose=${close} cancel="Close"><${LinkTask} post=${post} refs=${refs} find=${find} actions=${actions} onDone=${close} /><//>`;
}
