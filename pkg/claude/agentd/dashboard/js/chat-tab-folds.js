// chat-tab-folds.js -- a post whose thread is done is one line in its channel. Which of
// them the operator unfolded is kept here, until the page is loaded again.

import { h } from 'preact';
import { useContext, useLayoutEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { QuietNews } from './chat-tab-list.js';
import { authorName, clockTime, shownLine } from './chat-tab-model.js';
import { ChannelNames } from './chat-tab-names.js';
import { PRMarks } from './chat-tab-prs.js';
import { ShortContext } from './chat-tab-short.js';
import { FoldedTasks } from './chat-tab-tasks.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const unfolded = signal(new Set());
const within = (what) => globalThis.document.querySelector(`.chat-channel-pane ${what}`);
const runOf = (id) => within(`[data-posts~=${JSON.stringify(id)}]`);
// rowOf is a post's own row, or the line of the run that it is in.
export const rowOf = (id) => within(`.chat-post[data-post=${JSON.stringify(id)}]`) || runOf(id);

export function unfold(id, on = true) {
  if (!id || unfolded.peek().has(id) === on) return;
  const next = new Set(unfolded.peek());
  if (on) next.add(id); else next.delete(id);
  unfolded.value = next;
}

// useFold says whether a post is folded. canFold: it stands in a channel. shown: something
// led to it. One that is marked done while it is looked at folds, whatever it was before.
export function useFold({ post, canFold, shown }) {
  const done = canFold && !!post.state?.done;
  const was = useRef(done);
  useLayoutEffect(() => {
    if (done && !was.current) unfold(post.id, false);
    was.current = done;
  }, [done]);
  useLayoutEffect(() => { if (shown) unfold(post.id); }, [shown]);
  const folded = done && !unfolded.value.has(post.id);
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
  // The row goes when the post becomes part of a run: its line gets the focus then. Or a
  // filter hides it now that it is done: the list gets it.
  useLayoutEffect(() => () => {
    const row = canFold && rowOf(post.id);
    if (!row || !row.contains(globalThis.document.activeElement)) return;
    const list = row.closest('.chat-scroll');
    queueMicrotask(() => {
      const { activeElement, body } = globalThis.document;
      if (activeElement && activeElement !== body) return;
      const next = runOf(post.id)?.querySelector('button') || (list?.isConnected ? list : null);
      next?.focus({ preventScroll: true });
    });
  }, []);
  return folded;
}

// The posts of the runs that were opened.
const opened = signal(new Set());
// The posts that are being changed: their field is not to go.
export const changing = signal(new Set());
export function useChanging(id, on) {
  useLayoutEffect(() => {
    if (!on) return undefined;
    changing.value = new Set([...changing.peek(), id]);
    return () => { changing.value = new Set([...changing.peek()].filter((one) => one !== id)); };
  }, [id, on]);
}
// isLine says whether a post in a channel is drawn as a line now, by itself or in a run.
export const isLine = (post) => !!post.state?.done && !post.found && !unfolded.value.has(post.id) && !changing.value.has(post.id);
// So many in a row are one line together.
const RUN = 3;

// foldRuns puts one line, { kind: 'done', posts, open }, over posts that are done and follow
// each other. The posts are behind it until it is opened. One that is unfolded, that is being
// changed, or that is gone to (found), is in no run; nor one that shows an answer that a
// filter found.
export function foldRuns(items, { found = '', runs = opened.value, shown = unfolded.value, kept = changing.value } = {}) {
  const out = [];
  let run = [];
  const end = () => {
    if (run.length >= RUN) {
      const posts = run.map((item) => item.post);
      const open = posts.some((post) => runs.has(post.id));
      out.push({ kind: 'done', key: `done-${posts[0].id}`, posts, open });
      if (open) out.push(...run);
    } else out.push(...run);
    run = [];
  };
  for (const item of items) {
    if (item.kind === 'post' && item.post.state?.done && !item.post.found && item.post.id !== found && !shown.has(item.post.id) && !kept.has(item.post.id)) run.push(item);
    else { end(); out.push(item); }
  }
  end();
  return out;
}

const openRun = (posts, on) => {
  const next = new Set(opened.peek());
  for (const post of posts) { if (on) next.add(post.id); else next.delete(post.id); }
  opened.value = next;
};

// openRunFor opens the run that a post is in, if any, and answers what folds it again.
export function openRunFor(id) {
  if (!id || opened.peek().has(id)) return undefined;
  const set = (on) => { const next = new Set(opened.peek()); if (on) next.add(id); else next.delete(id); opened.value = next; };
  set(true);
  return () => set(false);
}

// DoneRun is the line of a run. New answers in it are not hidden.
export function DoneRun({ posts, open, news }) {
  const quiet = posts.reduce((all, post) => all + (news?.[post.id]?.quiet || 0), 0);
  return html`<div class="chat-post-folded chat-done-run" data-post=${posts[0].id} data-posts=${posts.map((post) => post.id).join(' ')}>
    <button data-ui-exempt type="button" class="chat-folded-line" aria-expanded=${open} title=${open ? 'Make them one line' : 'Show them, a line each'} onClick=${() => openRun(posts, !open)}>
      <span class="chat-folded-mark">✓ ${posts.length} DONE</span><span class="chat-folded-text">${open ? '▾' : '▸'} ${open ? 'Fold' : posts.map(shownLine).join(' · ')}</span></button>
    ${!open && html`<${QuietNews} count=${quiet} />`}
  </div>`;
}

// FoldedPost is the line. A click on it unfolds the post, one on the replies opens the thread.
// muted is instead of done, { mark, words, onOpen } (chat-tab-muted.js).
export function FoldedPost({ post, news, threadOpen, onThread, muted = null }) {
  const replies = post.state?.replies || 0;
  const short = useContext(ShortContext); // whoever unfolds it wants to read all of it
  return html`<article class=${`chat-post chat-post-folded${muted ? ' chat-post-mutedline' : ''}${threadOpen ? ' chat-post-open' : ''}`} data-post=${post.id} aria-label=${`${authorName(post)}, ${clockTime(post.created_at)}, ${muted ? muted.words : 'done'}`}>
    <button data-ui-exempt type="button" class="chat-folded-line" aria-expanded="false" title="Show the post" onClick=${muted ? muted.onOpen : () => { short?.show(post.id); unfold(post.id); }}>
      ${muted ? muted.mark : html`<span class="chat-folded-mark">✓ DONE</span>`}<span class="chat-folded-author">${authorName(post)}</span>
      <span class="chat-folded-text"><${ChannelNames} text=${shownLine(post)} channels=${post.channels} row /></span></button>
    ${post.state && html`<${FoldedTasks} state=${post.state} />`}
    <${PRMarks} post=${post} onMore=${() => onThread(post.id)} />
    <${QuietNews} count=${news?.quiet} />
    ${replies > 0 && html`<button data-ui-exempt type="button" class="chat-folded-replies" aria-expanded=${threadOpen} title="Open the thread" onClick=${() => onThread(post.id)}>${replies} ${replies === 1 ? 'reply' : 'replies'}</button>`}
    <time class="chat-time" datetime=${post.created_at} title=${new Date(post.created_at).toLocaleString()}>${clockTime(post.created_at)}</time>
  </article>`;
}

// FoldButton is on a post that is done and that was unfolded.
export const FoldButton = ({ post }) => html`<${Button} size="sm" class="chat-fold" aria-expanded="true" title="Make this one line again" onClick=${() => unfold(post.id, false)}>▴ Fold<//>`;
