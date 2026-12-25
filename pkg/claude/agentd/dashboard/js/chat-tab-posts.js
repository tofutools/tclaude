// chat-tab-posts.js -- posts as they read in a channel and in a thread:
//
//   PostRow    one post, with its author, text and the chip of its thread
//   PostList   a scrolling run of them, which keeps its place

import { h } from 'preact';
import { useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { authorLook, authorName, clockTime, mentionParts, noticeSources, OPERATOR, threadStatus, timeline } from './chat-tab-model.js';
import { MarkdownDocument } from './markdown-document.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

export function ThreadStatus({ thread }) {
  const { kind, text } = threadStatus(thread);
  const mark = { you: '◆ ', done: '✓ ' }[kind] || '';
  const tag = { you: 'ui-tag-warn', other: 'ui-tag-accent' }[kind] || '';
  return html`<span class=${`ui-tag ${tag} chat-status-${kind}`}>${mark}${text}</span>`;
}

function PostText({ post }) {
  // The same post is the same text: a new snapshot redraws none of them.
  return useMemo(() => {
    const mark = (text) => mentionParts(text, post.mentions).map((part, index) => (typeof part === 'string' ? part
      : html`<span key=${index} class=${`chat-mention${part.mention.id === OPERATOR ? ' chat-mention-you' : ''}`}>${part.text}</span>`));
    return html`<${MarkdownDocument} source=${post.body} className="markdown-document chat-text" decorate=${mark} />`;
  }, [post]);
}

function Avatar({ post }) {
  const { initials, look } = authorLook(post.author, post.author_name);
  return html`<span class=${`chat-avatar chat-avatar-${look}`} aria-hidden="true">${initials}</span>`;
}

export function PostRow({ post, follows = false, onThread = null, threadOpen = false }) {
  const time = html`<time class="chat-time" datetime=${post.created_at} title=${new Date(post.created_at).toLocaleString()}>${clockTime(post.created_at)}</time>`;
  const replies = post.state?.replies || 0;
  return html`<article class=${`chat-post${follows ? ' chat-post-follows' : ''}${threadOpen ? ' chat-post-open' : ''}`} data-post=${post.id}
    aria-label=${`${authorName(post)}, ${clockTime(post.created_at)}`}>
    ${follows ? time : html`<${Avatar} post=${post} />`}
    <div class="chat-post-main">
      ${!follows && html`<div class="chat-post-head"><strong class="chat-author">${authorName(post)}</strong> ${time}</div>`}
      ${post.deleted_at ? html`<p class="chat-deleted">This post was deleted.</p>` : html`<${PostText} post=${post} />`}
      ${post.edited_at && !post.deleted_at && html`<span class="chat-edited" title=${new Date(post.edited_at).toLocaleString()}>edited</span>`}
      ${onThread && post.state && html`<button data-ui-exempt type="button" class="chat-thread-chip" aria-expanded=${threadOpen}
        data-waits=${threadStatus(post.state).kind === 'you' ? 'you' : null} onClick=${() => onThread(post.id)}>
        <span class="chat-thread-count">${replies} ${replies === 1 ? 'reply' : 'replies'}</span> <${ThreadStatus} thread=${post.state} />
      </button>`}
    </div>
    ${onThread && !post.state && !post.deleted_at && html`<${Button} size="sm" class="chat-post-reply" onClick=${() => onThread(post.id)}
      title="Open the thread of this post">Thread<//>`}
  </article>`;
}

function Notices({ posts, onThread }) {
  const [open, setOpen] = useState(false);
  return html`<div class="chat-notices" data-post=${posts[0].id}>
    <button data-ui-exempt type="button" class="chat-notices-toggle" aria-expanded=${open} onClick=${() => setOpen(!open)}>
      ⏱ ${posts.length} automatic ${posts.length === 1 ? 'notice' : 'notices'} · ${noticeSources(posts)}</button>
    ${open && posts.map((post) => html`<${PostRow} key=${post.id} post=${post} onThread=${onThread} />`)}
  </div>`;
}

// Within this many pixels of the end counts as reading along.
const AT_END = 40;
// How near the top older posts are fetched.
const NEAR_TOP = 300;
// How many pages are fetched to fill the view. Folded notices take little room,
// and there can be many: the button gets the rest.
const FILL_PAGES = 5;

// PostList scrolls, and keeps its place: reading along, it follows new posts;
// anywhere else the post at the top of the view stays where it is, whatever is
// added above or below it or changes height. `since` is the day that is said
// already, by the first post above the replies.
export function PostList({ feed, label, since = '', before = null, empty = null, onThread = null, openThread = '' }) {
  const { posts, older, loadingOlder, phase } = feed.view.value;
  const boxRef = useRef(null);
  const place = useRef({ atEnd: true, id: '', top: 0 });
  const [newer, setNewer] = useState(false);
  const lastSeq = posts.at(-1)?.seq || 0;
  const seen = useRef(0);
  const filled = useRef(0);

  const note = () => {
    const box = boxRef.current;
    if (!box) return;
    const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight <= AT_END;
    const edge = box.getBoundingClientRect().top;
    const first = [...box.querySelectorAll('[data-post]')].find((row) => row.getBoundingClientRect().bottom > edge);
    place.current = { atEnd, id: first?.dataset.post || '', top: first ? first.getBoundingClientRect().top - edge : 0 };
    if (atEnd) setNewer(false);
  };
  const keep = () => {
    const box = boxRef.current;
    if (!box) return;
    const { atEnd, id, top } = place.current;
    if (atEnd) { box.scrollTop = box.scrollHeight; return; }
    const row = id && [...box.querySelectorAll('[data-post]')].find((entry) => entry.dataset.post === id);
    if (row) box.scrollTop += row.getBoundingClientRect().top - box.getBoundingClientRect().top - top;
  };
  const toEnd = () => {
    place.current = { atEnd: true, id: '', top: 0 };
    setNewer(false);
    keep();
  };
  const onScroll = () => {
    note();
    if (boxRef.current.scrollTop < NEAR_TOP) void feed.loadOlder();
  };

  useLayoutEffect(() => {
    keep();
    if (lastSeq > seen.current && seen.current && !place.current.atEnd) setNewer(true);
    seen.current = lastSeq;
  }, [posts]);
  // Text is laid out and pictures arrive after the row is there.
  useLayoutEffect(() => {
    const box = boxRef.current;
    if (!box || !globalThis.ResizeObserver) return undefined;
    const observer = new globalThis.ResizeObserver(keep);
    observer.observe(box);
    observer.observe(box.firstElementChild);
    return () => observer.disconnect();
  }, []);
  // A page that does not fill the view cannot be scrolled for more.
  useLayoutEffect(() => {
    const box = boxRef.current;
    if (!older || loadingOlder || filled.current >= FILL_PAGES || !box?.clientHeight || box.scrollHeight > box.clientHeight) return;
    filled.current += 1;
    void feed.loadOlder();
  }, [posts, phase]);

  return html`<div class="chat-scroll-wrap">
    <div class="chat-scroll" ref=${boxRef} onScroll=${onScroll} tabindex="0" role="log" aria-label=${label}>
      <div class="chat-scroll-content">
        ${before}
        ${older && html`<div class="chat-older">${loadingOlder ? 'Loading older posts…'
          : html`<${Button} size="sm" onClick=${() => feed.loadOlder()}>Older posts<//>`}</div>`}
        ${phase === 'ready' && !posts.length && empty}
        ${timeline(posts, { since }).map((item) => {
          if (item.kind === 'day') return html`<div class="chat-day" key=${item.key} role="separator"><span>${item.label}</span></div>`;
          if (item.kind === 'notices') return html`<${Notices} key=${item.key} posts=${item.posts} onThread=${onThread} />`;
          return html`<${PostRow} key=${item.key} post=${item.post} follows=${item.follows} onThread=${onThread} threadOpen=${item.post.id === openThread} />`;
        })}
      </div>
    </div>
    ${newer && html`<${Button} variant="primary" size="sm" class="chat-newer" onClick=${toEnd}>↓ New posts<//>`}
  </div>`;
}
