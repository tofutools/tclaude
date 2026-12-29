// chat-tab-post-menu.js -- what one can do with a post or its thread. There is one list of
// it: the buttons on a post's bottom line are some of its entries, a right-click opens it as
// a menu, and on the phone it is the sheet of a post that is held (phone-chat-sheets.js).

import { h } from 'preact';
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { placeFor } from './chat-tab-place.js';
import { isThread, canDelete, canEdit, canWrite, chatLocation, needsYou, OPERATOR, postLine } from './chat-tab-model.js';
import { canPropose, proposing } from './chat-tab-propose.js';
import { muteText } from './chat-tab-mute.js';
import { lineOf } from './chat-tab-muted.js';
import { ENDS } from './chat-tab-question.js';
import { renaming } from './chat-tab-rename.js';
import { linkingPR } from './chat-tab-prs.js';
import { creating, linking } from './chat-tab-tasks.js';
import { canCopy, startCopying } from './chat-tab-new-thread.js';
import { PostSign } from './chat-tab-post-signs.js';
import { useDismissablePopover } from './hover-popover.js';
import { writeClipboard } from './insecure-origin.js';
import { toPath } from './nav-history-core.js';
import { Menu, MenuHeading, MenuItem, MenuSep } from './ui-components.js';

const html = htm.bind(h);

async function copy(text, what, notify) {
  try {
    text = await text;
    if (await writeClipboard(text) === false) throw new Error('the clipboard is not available here');
    notify(`${what} copied`, false);
  } catch (error) {
    notify(`Not copied: ${error.message}`, true);
  }
}
const link = (channel, post) => new URL(toPath(chatLocation(channel, post)), globalThis.location.href).href;

// asked is the post that the menu, or the arrow up in the field, says is to be changed: { id, pane },
// as a thread's first post can be in both panes. up: it was the arrow. unfolded: the post was a
// line until then.
export const asked = signal(null);

// postEntries are what a post offers, in their order, with a new part where the menu has a
// line. onThread opens its thread and is there in a channel, writing where the operator can
// write, react and edit where these are possible. onMute opens the form, and mute is the
// thread's now; line is whether such a post is one line (lineOf). unread is the post from which on Mark unread counts. An entry with sign
// has that one of chat-tab-post-signs.js. One with bar is one of the buttons too: words says to a screen reader what it does.
export function postEntries({ post, channel, onThread, writing, actions, edit, react, reply = null, mute = null, onMute = null, line = null, unread = post }) {
  const { notify } = actions || {};
  const done = !!post.state?.done;
  const first = !post.thread;
  const there = !post.deleted_at;
  // A list has only the beginning of a long post.
  const whole = async () => (post.left_out ? { ...post, ...await actions.wholePost(post.id), state: post.state } : post);
  const withWhole = (then) => async () => { try { then(await whole()); } catch (error) { notify(error.message, true); } };
  return [[
    onThread && (there || post.state) && { key: 'thread', icon: '💬', sign: 'thread', label: isThread(post.state) ? 'Open the thread' : 'Answer in thread', run: () => onThread(post.id),
      bar: !isThread(post.state) && { words: 'Thread', title: 'Open the thread of this post', class: 'chat-post-reply' } },
    there && reply && { key: 'reply', icon: '↩', sign: 'reply', label: 'Reply', run: () => reply(post), bar: { words: 'Reply', title: 'Reply to this post: only its author is told, unless you say otherwise', class: 'chat-post-answer' } },
    there && react && { key: 'react', icon: '☺', sign: 'react', label: 'React…', run: (from) => react(post, from), bar: { words: 'Add a reaction', class: 'chat-post-react' } },
  ], [
    first && onMute && mute && { key: 'unmute', icon: '🔔', label: 'Unmute', run: () => actions.unmute({ kind: 'thread', id: post.id, name: 'The thread' }) },
    first && onMute && { key: 'mute', icon: '🔕', label: mute ? `${muteText(mute)}…` : 'Mute…', run: () => onMute(post.id) },
    first && mute && line && !done && { key: 'line', icon: line.on ? '▾' : '▸', label: line.on ? 'Unfold' : 'Fold to one line', run: () => line.turn(!line.on) },
    writing && first && there && { key: 'rename', icon: '✏', label: 'Rename…', run: () => { renaming.value = post; } },
    writing && onThread && canPropose(post) && { key: 'propose', icon: '✓?', sign: 'propose', label: 'I think it’s done', run: () => { proposing.value = post.id; onThread(post.id); },
      bar: { words: 'I think it’s done', title: 'I think it’s done: whoever began it confirms, or says what is missing' } },
    writing && first && (there || post.state) && { key: 'done', icon: done ? '↺' : '✓', sign: done ? 'reopen' : 'done', label: done ? 'Reopen' : 'Mark done', run: () => actions.setDone(post.id, !done),
      bar: onThread && { words: done ? 'Reopen' : 'Mark done', title: done ? 'Open the thread again' : 'Mark done: the post becomes one line here' } },
    writing?.picks && there && post.question?.can_end && { key: 'end', icon: '⊘', label: post.author === OPERATOR ? 'Withdraw the question' : 'Dismiss the question', run: () => writing.picks.choose(post, ENDS) },
    writing?.picks && there && post.question?.can_reopen && { key: 'ask-again', icon: '↺', label: 'Ask again', run: () => writing.picks.reopen(post) },
    channel && !channel.along && there && { key: 'unread', icon: '●', label: 'Mark unread', run: () => actions.markUnread(unread) },
    channel && actions?.newThread && post.seq && canCopy(post) && { key: 'new-thread', icon: '⤷', label: 'New thread from this post…', run: () => { startCopying(post); onThread?.(post.id); } },
  ], [
    writing && first && there && { key: 'task', icon: '☑', sign: 'task', label: 'Link a task', run: withWhole((it) => { linking.value = it; }), bar: onThread && { words: 'Link a task', title: 'Link a task of the board' } },
    writing && first && there && actions.linkPR && { key: 'pr', icon: '⎇', label: 'Link a pull request', run: () => { linkingPR.value = post; } },
    writing && first && there && { key: 'new-task', icon: '＋', label: 'New task', run: withWhole((it) => { creating.value = it; }) },
    writing && channel && channel.kind !== 'direct' && actions.spawn && first && there && { key: 'start-agent', icon: '✦', label: 'Start an agent here…', run: () => actions.spawn(channel, { id: post.id, title: postLine(post) }) },
  ], [
    post.body && there && { key: 'copy', icon: '⧉', label: 'Copy text', run: () => copy(post.left_out ? whole().then(({ body }) => body) : post.body, 'Text', notify) },
    channel && { key: 'link', icon: '🔗', label: 'Copy link', run: () => copy(link(channel.id, post.thread || post.id), 'Link', notify) },
  ], [
    writing && edit && canEdit(post) && { key: 'edit', icon: '✎', sign: 'edit', label: 'Edit', run: () => edit(post), bar: { words: 'Edit' } },
    writing && canDelete(post) && { key: 'delete', icon: '🗑', sign: 'delete', label: 'Delete this post…', danger: true, run: () => actions.remove(post), bar: { words: 'Delete' } },
  ]].map((part) => part.filter(Boolean)).filter((part) => part.length);
}

// What is about the whole thread, in the menu's order. The rest is about the post itself.
const OF_THREAD = ['done', 'propose', 'rename', 'unmute', 'mute', 'line', 'task', 'pr', 'new-task', 'start-agent'];
const OF_POST = ['reply', 'thread', 'react', 'copy', 'link', 'new-thread', 'unread', 'end', 'ask-again', 'edit'];

// menuParts are postEntries for the menu: { title, items }, the post, its thread, and Delete by
// itself at the end. A post without anything of a thread has no titles.
export function menuParts(entries) {
  const all = new Map(entries.flat().map((entry) => [entry.key, entry]));
  const some = (keys) => keys.map((key) => all.get(key)).filter(Boolean);
  const its = some(OF_THREAD);
  return [{ title: its.length ? 'This post' : '', items: some(OF_POST) }, { title: 'Its thread', items: its }, { title: '', items: some(['delete']) }].filter(({ items }) => items.length);
}

// threadPost is a row of the Threads page as the first post of its thread. One that is gone
// has none, and one that went to the other list meanwhile is what it is there.
export const threadPost = (row) => (row && row.moved !== 'gone' ? { ...row.first, id: row.thread, channel_id: row.channel.id, board: row.channel.group || '', state: { ...row, done: row.moved === 'other' ? !row.done : row.done } } : null);

// What has a menu of the browser's own that is wanted, also in a post.
const OWN = 'a[href]:not(.chat-thread-row), img, video, audio, input, textarea, .chat-file, .file-link, .cm-editor, .chat-edit, [role="dialog"]';

// postRowOf is the post, or a thread's first one in short, the done line or the thread's row that an element is in, or null.
export function postRowOf(element) {
  if (!element?.closest || element.closest(OWN)) return null;
  return element.closest('.chat-thread-row, .chat-anchor, .chat-post[data-post]');
}

// postMenu are the entries for a row of the page: a post in the channel or in its thread, a
// done line, or a thread of the Threads page: { post, parts }. open(where) goes to a thread, and edit(post, pane)
// changes a post. reply(post, channel) answers one, in its thread. short is what is folded (chat-tab-short.js). The parts are as menuParts says; without such a post there are none.
export function postMenu({ row, state, opened, threadView, channelPosts, writing, actions, open, onMute, edit, reply = null, short = null }) {
  const { mutes, channels } = state.list.peek();
  const entries = (post, channel, may, more) => {
    if (!post || !channel) return { parts: [] };
    const { along } = channel;
    return { post, parts: menuParts(postEntries({ post, channel, writing: may ? writing : null, actions, react: may ? writing.reactions?.open : null, mute: mutes?.threads.find((one) => one.thread === post.id), onMute: along ? null : onMute, reply: may && reply ? (one) => reply(one, channel) : null, ...more })) };
  };
  if (row.matches('.chat-thread-row')) {
    const listed = state.threads.view.peek().rows.find((one) => one.thread === row.dataset.thread);
    const post = threadPost(listed?.moved === 'gone' && mutes?.threads.some((one) => one.thread === listed.thread) ? { ...listed, moved: '' } : listed);
    const channel = post && channels.find((one) => one.id === post.channel_id);
    // What can be seen only there is done there.
    return entries(post, channel, canWrite(channel), { react: null, reply: null, unread: listed?.last ? { ...listed.last, thread: listed.thread, seq: listed.last_seq } : post, onThread: (thread) => { state.threads.last = thread; open({ channel: post.channel_id, thread }); } });
  }
  const id = row.dataset.post;
  if (row.closest('.chat-thread-pane')) {
    const { first, posts, channel: read } = threadView || {};
    const channel = opened || read;
    // What waits for the operator they can answer, wherever it is.
    const along = opened?.along || '';
    const may = canWrite(channel && { ...channel, along: needsYou(first?.state) && along !== 'direct' ? '' : along });
    return entries(first?.id === id ? first : posts?.find((one) => one.id === id), channel, may, { onThread: null, edit: (post) => edit(post, 'thread') });
  }
  const post = channelPosts?.find((one) => one.id === id);
  return entries(post, opened, canWrite(opened), { line: lineOf(short, row, post), edit: (post) => edit(post, 'channel'), onThread: (thread) => open({ channel: opened.id, thread }) });
}

// PostMenu is the menu, at a place in the window. from is the row it was opened on.
export function PostMenu({ parts, at, from, onClose }) {
  const root = useRef(null);
  const [place, setPlace] = useState(null);
  const [had] = useState(() => globalThis.document.activeElement);
  const items = () => [...root.current.querySelectorAll('[role="menuitem"]')];
  useLayoutEffect(() => { setPlace(placeFor(root.current, at)); }, []);
  // Not before it is placed: what is hidden takes no focus.
  useEffect(() => { if (place) items()[0]?.focus({ preventScroll: true }); }, [!!place]);
  const giveBack = () => {
    const back = had?.isConnected && had !== globalThis.document.body ? had : from.matches('a') ? from : from.closest('.chat-scroll');
    back?.focus?.({ preventScroll: true });
  };
  const close = (why) => {
    if (why === 'away') return;
    if (why !== 'outside') giveBack();
    onClose();
  };
  useDismissablePopover(root, true, close);
  const onKeyDown = (event) => {
    if (event.key === 'Tab') { event.preventDefault(); close(); return; }
    const all = items();
    const now = all.indexOf(globalThis.document.activeElement);
    const next = { ArrowDown: (now + 1) % all.length, ArrowUp: (now < 1 ? all.length : now) - 1, Home: 0, End: all.length - 1 }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    all[next].focus();
  };
  const run = (item) => () => { close(); void item.run(from.querySelector('.chat-post-react, .chat-folded-line') || from); };
  return html`<div ref=${root} class="chat-post-menu ui-popover" style=${place ? `left:${place.left}px;top:${place.top}px` : 'visibility:hidden'} onKeyDown=${onKeyDown}>
    <${Menu} size="sm" aria-label="Post">${parts.map(({ title, items: some }, index) => html`${index > 0 && html`<${MenuSep} />`}
      <div role="group" class="chat-post-menu-part" aria-label=${title || null}>${title && html`<${MenuHeading}>${title}<//>`}
      ${some.map((item) => html`<${MenuItem} key=${item.key} danger=${item.danger} onClick=${run(item)}><span class="chat-post-menu-sign">${item.sign && html`<${PostSign} name=${item.sign} />`}</span>${item.label}<//>`)}</div>`)}<//>
  </div>`;
}
