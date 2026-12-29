// chat-tab-copies.js -- what is said about posts that were copied into a new thread: there, who
// copied them and where they end, and in the old thread, where it goes on.

import { h } from 'preact';
import htm from 'htm';
import { clockTime, copiedBy, dayLabel } from './chat-tab-model.js';
import { FoldHere } from './chat-tab-copy-folds.js';
import { RefById } from './chat-tab-refs.js';

const html = htm.bind(h);

export const copiedText = (post) => `Copied here by ${copiedBy(post)}, ${dayLabel(post.created_at)}, ${clockTime(post.created_at)}`;

// CopyHead stands once, above the first of the copies.
export function CopyHead({ post }) {
  const { copied } = post;
  if (!copied || copied.n !== 1) return null;
  return html`<p class="chat-copied chat-copied-head">${copiedText(post)}${copied.post ? html` · <${RefById} id=${copied.post} words="to the original" />` : copied.gone ? ' · the original is deleted' : ''}</p>`;
}

export const CopyEnd = ({ post }) => (post.copied && post.copied.n === post.copied.of ? html`<div class="chat-copied-end" role="separator"><span>End of the copy</span></div>` : null);

// Continued is under a post that a new thread began with.
// actions are there in the thread, where the posts can be folded.
export const Continued = ({ post, actions }) => (post.continued || []).map((to) => html`<div key=${to.thread} class="chat-continued">Continued in <${RefById} id=${to.thread} words=${to.name || `a new thread, ${to.address}`} /><${FoldHere} post=${post} to=${to} actions=${actions} /></div>`);
