// chat-tab-reply.js -- answering one post of a thread, its first one too: the button fills in
// the thread's field, and which post it is goes with the draft and is stored with the answer.
//
//   startReply    fills in the field of the post's thread, and has it take the focus
//   ReplyContext  what does that for the posts of a pane, null where one cannot write
//   ReplyBar      above the field: the post that is answered, and × to drop that
//   ReplyLine     above an answer: the post that it is for, which a click goes to

import { h, createContext } from 'preact';
import { useContext } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { asYou, authorName, mentionChoices, mentionParts, OPERATOR, postLine, postTitle } from './chat-tab-model.js';
import { PlaceContext } from './chat-tab-short.js';
import { PostSign } from './chat-tab-post-signs.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

export const ReplyContext = createContext(null);

// The draft whose field takes the focus, once it is there.
export const replying = signal('');

// markedIn is what is marked in the text of a post, '' when the mark reaches out of it.
export function markedIn(id) {
  const chosen = globalThis.getSelection?.();
  if (!chosen?.rangeCount || chosen.isCollapsed) return '';
  const { commonAncestorContainer: around } = chosen.getRangeAt(0);
  const text = (around.closest ? around : around.parentElement)?.closest('.chat-post-main');
  return text?.closest('[data-post]')?.dataset.post === id ? chosen.toString().trim() : '';
}

// quoted names nobody: what somebody else wrote would wake those it names.
const quoted = (text) => (text ? `${text.split('\n').map((line) => `> ${line.replace(/(^|[^\p{L}\p{N}_./@`])@(?=[\p{L}\p{N}])/gu, '$1')}`.trimEnd()).join('\n')}\n\n` : '');

// addressed is how the post's author alone is told, '' where there is nobody to tell so:
// the operator's own post, a notice, somebody who is not here, and a direct message.
export function addressed(post, people, direct = false) {
  if (direct || post.author === OPERATOR || post.source) return '';
  const own = people.filter((person) => !person.away);
  const { name } = own.find(({ id }) => id === post.author) || {};
  const choice = name && mentionChoices(own.filter((one) => one.id === post.author || one.name.toLowerCase() === name.toLowerCase()), '', [], { everybody: false }).find(({ id }) => id === post.author);
  return choice ? `@only ${choice.text}\n` : '';
}

// saidLine is the first line with the post's own words, as chatSaidLine is for the daemon: not one
// that only names people or says whom to tell, nor a quote. A name can have spaces.
function saidLine({ body = '', mentions }) {
  const names = (line) => mentionParts(line, mentions).map((part) => (typeof part === 'string' ? part : '@')).join('').trim().split(/\s+/).every((word) => word.startsWith('@'));
  return postTitle(body.split('\n').filter((line) => !/^\s*>/.test(line) && !names(line)).join('\n')) || postTitle(body);
}

// unaddressed is the text of a draft without what startReply began it with.
const unaddressed = ({ text, replyTo }) => (replyTo?.begin && text.startsWith(replyTo.begin) ? text.slice(replyTo.begin.length) : text);

// stopReply is for the thread again, and so not for one alone.
export const stopReply = (draft) => ({ text: unaddressed(draft), replyTo: null });

// startReply keeps what is written there already, under the name. That of an earlier press goes.
export function startReply({ post, drafts, people, direct = false }) {
  const at = post.thread || post.id;
  const draft = drafts.of(at).peek();
  if (draft.busy) return;
  const begin = addressed(post, people, direct);
  drafts.change(at, {
    text: `${begin}${quoted(markedIn(post.id))}${unaddressed(draft)}`,
    replyTo: { id: post.id, author: post.author, author_name: post.author_name, line: saidLine(post) || postLine(post), mentions: post.mentions, begin },
  });
  replying.value = '';
  replying.value = at;
}

const Words = ({ to }) => html`<strong>${authorName(to)}</strong>${to.deleted ? html` <em>deleted post</em>` : to.line ? html`: <span>${asYou(postTitle(to.line), to.mentions)}</span>` : null}`;

export function ReplyBar({ to, busy, onDrop }) {
  return to && html`<div class="chat-reply-bar"><${PostSign} name="reply" /><span class="chat-reply-words" title="Your answer is for this post"><span class="chat-unseen">In reply to </span><${Words} to=${to} /></span>
    <${Button} size="sm" class="chat-reply-drop" disabled=${busy} title="Not for this post: answer in the thread" aria-label="Not in reply to this post" onClick=${onDrop}>✕<//></div>`;
}

// An answer to the first post, where nobody else has answered, is clear without it.
export function ReplyLine({ post }) {
  const { goTo, root, alone } = useContext(PlaceContext);
  const to = post.in_reply_to;
  if (!to || post.deleted_at || (alone && to.id === root)) return null;
  return html`<button data-ui-exempt type="button" class="chat-reply-line" disabled=${!goTo} title="Go to the post that this answers" onClick=${() => goTo(to)}>
    <${PostSign} name="reply" /><span class="chat-reply-words"><span class="chat-unseen">In reply to </span><${Words} to=${to} /></span></button>`;
}
