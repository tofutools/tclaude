// chat-tab-folds.js -- a post whose thread is closed is one line in its channel. Which of
// them the operator unfolded is kept here, until the page is loaded again.

import { h } from 'preact';
import { useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { ForYouCount } from './chat-tab-list.js';
import { authorName, clockTime, postLine, unreadOf } from './chat-tab-model.js';
import { ChannelNames } from './chat-tab-names.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const unfolded = signal(new Set());
const rowOf = (id) => globalThis.document.querySelector(`.chat-channel-pane [data-post=${JSON.stringify(id)}]`);

export function unfold(id, on = true) {
  if (!id || unfolded.peek().has(id) === on) return;
  const next = new Set(unfolded.peek());
  if (on) next.add(id); else next.delete(id);
  unfolded.value = next;
}

// useFold says whether a post is folded. canFold: it stands in a channel. shown: something
// led to it. One that is closed while it is looked at folds, whatever it was before.
export function useFold({ post, canFold, shown }) {
  const closed = canFold && !!post.state?.done;
  const was = useRef(closed);
  useLayoutEffect(() => {
    if (closed && !was.current) unfold(post.id, false);
    was.current = closed;
  }, [closed]);
  useLayoutEffect(() => { if (shown) unfold(post.id); }, [shown]);
  const folded = closed && !unfolded.value.has(post.id);
  // What had the focus in it is drawn anew: the focus stays with the post.
  const drawn = useRef(folded);
  const held = useRef(false);
  if (drawn.current !== folded) held.current = !!rowOf(post.id)?.contains(globalThis.document.activeElement);
  drawn.current = folded;
  useLayoutEffect(() => {
    if (!held.current) return;
    held.current = false;
    const row = rowOf(post.id);
    (row?.querySelector(folded ? '.chat-folded-line' : '.chat-fold') || row?.querySelector('.chat-thread-chip'))?.focus({ preventScroll: true });
  }, [folded]);
  return folded;
}

// FoldedPost is the line. A click on it unfolds the post, one on the replies opens the thread.
export function FoldedPost({ post, news, threadOpen, onThread }) {
  const replies = post.state.replies || 0;
  const { named, text } = unreadOf(news);
  return html`<article class=${`chat-post chat-post-folded${threadOpen ? ' chat-post-open' : ''}`} data-post=${post.id} aria-label=${`${authorName(post)}, ${clockTime(post.created_at)}, closed thread`}>
    <button data-ui-exempt type="button" class="chat-folded-line" aria-expanded="false" title="Show the post" onClick=${() => unfold(post.id)}>
      <span class="chat-folded-mark" aria-hidden="true">✓</span><span class="chat-folded-author">${authorName(post)}</span>
      <span class="chat-folded-text"><${ChannelNames} text=${postLine(post)} channels=${post.channels} row /></span></button>
    <${ForYouCount} count=${named} text=${text} />
    ${replies > 0 && html`<button data-ui-exempt type="button" class="chat-folded-replies" aria-expanded=${threadOpen} title="Open the thread" onClick=${() => onThread(post.id)}>${replies} ${replies === 1 ? 'reply' : 'replies'}</button>`}
    <time class="chat-time" datetime=${post.created_at} title=${new Date(post.created_at).toLocaleString()}>${clockTime(post.created_at)}</time>
  </article>`;
}

// FoldButton is on a closed post that was unfolded.
export const FoldButton = ({ post }) => html`<${Button} size="sm" class="chat-fold" aria-expanded="true" title="Make this one line again" onClick=${() => unfold(post.id, false)}>▴ Fold<//>`;
