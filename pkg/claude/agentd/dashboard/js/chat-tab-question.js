// chat-tab-question.js -- a question that is settled: picked, answered in words, or ended
// without an answer by who asked it or is asked. In the channel it is two short lines, and
// a click on the post opens the thread, where all of it stands.

import { h } from 'preact';
import { useRef } from 'preact/hooks';
import htm from 'htm';
import { OPERATOR, shownLine } from './chat-tab-model.js';
import { useKeepFocus } from './chat-tab-propose.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// ENDS stands for what is picked when the question is ended instead (createPicks), and EXPLAINS
// when what to do instead follows in words.
export const ENDS = Object.freeze([]);
export const EXPLAINS = Object.freeze([]);
export const ending = (entry) => !!entry && !entry.options.length && entry.state !== 'failed';

const nameOf = ({ id, name }) => (id === OPERATOR ? 'you' : name || id);

const DISMISSED = 'Dismissed';
const EXPLAINED = 'Dismissed, to be explained in the thread';

// endedText is how a question ended: "Dismissed (you)".
export function endedText(post) {
  const { by, why, how } = post.question.ended;
  return `${by.id === post.author ? 'Withdrawn' : how === 'will_explain' ? EXPLAINED : DISMISSED} (${nameOf(by)})${why ? `: ${why}` : ''}`;
}

// settledText is what became of a question, "" for one that is open. One with no options
// that was answered is as any other thread. entry is what was clicked here and is not sent.
export function settledText(post, entry = null, nameById = () => '') {
  if (!post.question || post.deleted_at || ['waits', 'sending'].includes(entry?.state) || (entry?.state === 'failed' && post.version <= entry.version)) return '';
  if (post.question.ended) return endedText(post);
  const { options, picked = [], picked_by: by } = post.choices || {};
  if (picked.length) return `✓ ${picked.map((number) => options[number - 1]?.label).join(', ')} · ${nameOf({ id: by, name: nameById(by) })}`;
  return post.choices && post.question.words ? 'Answered in words' : '';
}

// Settled is the question in the channel.
export function Settled({ post, text }) {
  return html`<p class="chat-text chat-settled">${shownLine({ ...post, state: null })}</p><p class="chat-settled-how" title=${text}>${text}</p>`;
}

// Act is a button that goes with its click: the focus stays in the pane.
function Act({ children, ...rest }) {
  const box = useRef(null);
  useKeepFocus(box);
  return html`<span ref=${box}><${Button} size="sm" ...${rest}>${children}<//></span>`;
}

// Ended is under a question in its thread, and while ending it can be undone everywhere.
// bare is without the button that ends it, which the post's menu has.
export function Ended({ post, picks, bare = false }) {
  const entry = picks?.picks.value[post.id];
  const over = !entry || (['sent', 'failed'].includes(entry.state) && post.version > entry.version);
  const { ended, can_end: canEnd, can_reopen: canReopen } = post.question;
  const failed = !over && entry.state === 'failed' && !entry.options.length;
  if (!over && ending(entry)) return html`<div class="chat-ended"><span role="status">${entry.quiet ? 'Withdrawn' : DISMISSED}${entry.state === 'waits' ? ' in a moment' : ''}</span>
    ${entry.state === 'waits' && html`<${Act} class="chat-ended-undo" onClick=${() => picks.undo(post.id)}>Undo<//>`}</div>`;
  if (ended) return html`<div class="chat-ended"><span>${endedText(post)}</span> ${canReopen && picks && html`<${Act} onClick=${() => picks.reopen(post)}>Reopen<//>`}</div>`;
  if (!failed && (bare || !canEnd || !picks)) return null;
  return html`<div class="chat-ended">${canEnd && picks && html`<${EndButton} post=${post} picks=${picks} />`}${failed && html`<span class="ui-error" role="alert">Not ended: ${entry.error}</span>`}</div>`;
}

export const endWords = (post) => (post.author === OPERATOR ? { words: 'Withdraw', title: 'Withdraw the question: you need no answer any more' }
  : { words: 'Dismiss', title: 'No choice: whoever asked is told that no option was chosen' });

export function EndButton({ post, picks }) {
  const { words, title } = endWords(post);
  return html`<${Act} class="chat-end-question" title=${title} onClick=${() => picks.choose(post, ENDS)}>${words}<//>`;
}
