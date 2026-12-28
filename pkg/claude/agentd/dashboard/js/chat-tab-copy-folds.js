// chat-tab-copy-folds.js -- posts that went on in a new thread and were folded for everybody in
// the old one: those that follow each other are one line, which leads there. Which of the lines
// the operator opened is kept here, until the page is loaded again.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { changing } from './chat-tab-folds.js';
import { clockTime, dayLabel, foldedBy } from './chat-tab-model.js';
import { RefById } from './chat-tab-refs.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// The posts of the lines that were opened.
const opened = signal(new Set());
export function openFold(posts, on = true) {
  const next = new Set(opened.peek());
  for (const { id } of posts) if (on) next.add(id); else next.delete(id);
  opened.value = next;
}
export const isFolded = (post) => !!post.folded && !opened.value.has(post.id) && !changing.value.has(post.id);

// foldCopied puts one line, { kind: 'fold', posts, open, fresh }, over the posts of a thread that
// follow each other and are folded for the same one. The posts are behind it until it is opened,
// with the days between them, and have ofFold: true then. fresh: they are below the line "New", which is never behind it.
export function foldCopied(items, { runs = opened.value, kept = changing.value } = {}) {
  const out = [];
  let run = [];
  let days = [];
  let fresh = false;
  let headless = false;
  // The first post after a line, or behind it, has nobody's name above it. Nor has the one after
  // those that are shown: it isn't one of them.
  const put = (item) => { out.push(headless && item.follows ? { ...item, follows: false } : item); headless = false; };
  const end = () => {
    if (run.length) {
      const posts = run.filter(({ kind }) => kind === 'post').map(({ post }) => post);
      const open = posts.some(({ id }) => runs.has(id));
      out.push({ kind: 'fold', key: `fold-${posts[0].id}`, posts, open, fresh });
      headless = true;
      if (open) { run.forEach((item) => put({ ...item, ofFold: true })); headless = true; }
    }
    days.forEach(put);
    run = [];
    days = [];
  };
  for (const item of items) {
    const fold = item.kind === 'post' && !kept.has(item.post.id) ? item.post.folded?.fold : 0;
    if (item.kind === 'day' && run.length) days.push(item);
    else if (fold) {
      if (run.length && run[0].post.folded.fold !== fold) end();
      run.push(...days, item);
      days = [];
    } else {
      end();
      if (item.kind === 'new') fresh = true;
      put(item);
    }
  }
  end();
  return out;
}

const count = (posts) => `${posts} ${posts === 1 ? 'post' : 'posts'}`;

function FoldAll({ thread, folded, actions, children }) {
  const [busy, setBusy] = useState(false);
  // The button goes when it has done its work: the list gets the focus then.
  const list = useRef(null);
  useEffect(() => () => queueMicrotask(() => {
    const { activeElement, body } = globalThis.document;
    if (list.current?.isConnected && (!activeElement || activeElement === body)) list.current.focus({ preventScroll: true });
  }), []);
  const run = async (event) => {
    list.current = event.currentTarget.closest('.chat-scroll');
    setBusy(true);
    try { await actions.setFold(thread, folded); } finally { setBusy(false); }
  };
  return html`<${Button} size="sm" class="chat-fold-all" disabled=${busy} busy=${busy} onClick=${run}>${children}<//>`;
}

// CopyFold is the line.
export function CopyFold({ posts, open, fresh, actions }) {
  const { thread, name, address, at } = posts[0].folded;
  const day = dayLabel(at);
  return html`<div class="chat-post-folded chat-copy-fold" data-post=${posts[0].id} data-posts=${posts.map(({ id }) => id).join(' ')}>
    <button data-ui-exempt type="button" class="chat-folded-line" aria-expanded=${open} title=${open ? 'Make them one line' : 'Show them, only for you'} onClick=${() => openFold(posts, !open)}>${open ? '▾' : '▸'} ${fresh ? count(posts.length).replace(' ', ' new ') : count(posts.length)}</button>
    <span class="chat-copy-fold-text">continued in <${RefById} id=${thread} words=${name || `a new thread, ${address}`} /> · folded by ${foldedBy(posts[0].folded)}, ${day === 'Today' ? '' : `${day}, `}${clockTime(at)}</span>
    ${open && actions?.setFold && html`<${FoldAll} thread=${thread} folded=${false} actions=${actions}>Unfold for everybody<//>`}
  </div>`;
}

// FoldHere is beside "Continued in", for posts that are not folded. A thread's first one never is.
export const FoldHere = ({ post, to, actions }) => (actions?.setFold && !to.folded && (post.thread || to.posts > 1)
  ? html` · <${FoldAll} thread=${to.thread} folded actions=${actions}>Fold ${to.posts === 1 ? 'the post' : `the ${to.posts} posts`} here<//>` : null);
