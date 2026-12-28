// chat-tab-news.js -- the threads with news for the operator, at their places in the channel:
//
//   threadPlaces  which they are, and whether their posts are loaded
//   Arrows        ↑ 2 of 3 ↓ beside the button that opens them: scroll to the next one
//   Marks         one on the scroll bar for each of them, and a blue one for the open thread
//
// The list of posts does the scrolling (PostList), and jump tells it. Nothing is opened or read by it.

import { h } from 'preact';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'preact/hooks';
import { signal } from '@preact/signals';
import htm from 'htm';
import { postShort } from './chat-tab-model.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// The daemon says no more of them (chatUnreadThreadsMax): the newest.
const MOST = 50;
const NONE = Object.freeze([]);

// threadPlaces are the threads of `unread` but for the open one, from the top of the channel to
// its end: { id, seq, at }. at is 'here' for one whose post is loaded, and else 'older' or
// 'newer'. With a filter only those that it shows are there.
export function threadPlaces(unread, openThread, view = {}) {
  const placeOf = placesIn(view);
  return Object.entries(unread?.threads || {}).filter(([id]) => id !== openThread).map(([id, { seq = 0 }]) => placeOf(id, seq)).filter(Boolean).sort((a, b) => a.seq - b.seq);
}

function placesIn({ posts = NONE, older = false, newer = false, filter = null }) {
  const loaded = new Map(posts.map((post) => [post.id, post.seq]));
  return (id, seq) => {
    if (loaded.has(id)) return { id, seq: loaded.get(id), at: 'here' };
    if (filter || !seq || !posts.length) return null;
    if (older && seq < posts[0].seq) return { id, seq, at: 'older' };
    return newer && seq > posts.at(-1).seq ? { id, seq, at: 'newer' } : null;
  };
}

// openPlace is where the post of the open thread is, or null.
export const openPlace = (post, view) => {
  const place = post && placesIn(view)(post.id, post.seq);
  return place && { ...place, open: true };
};

// createJump: at is the thread that was gone to last, and list is set by the list of posts:
// go(way) goes to the next one, way is 1 for down and -1 for up. show(post) goes to a post, and
// answers false when it can't yet. wanted is the post to show as soon as it can. showAll
// takes a filter off that hides it.
export const createJump = (showAll = null) => ({ at: signal(''), list: { go: null, show: null }, wanted: null, showAll });
export const useJump = (showAll = null) => useMemo(() => createJump(showAll), []);

// showInChannel goes to the open thread's post in its channel. leave closes the thread, and is
// given where that lies over the channel.
export function showInChannel(jump, post, leave = null) {
  if (jump.list.show?.(post)) return;
  jump.wanted = post;
  leave?.();
}
// useWanted is for the pane of the channel: it goes to what was wanted before the posts were
// there. Whoever leaves the channel, or opens another thread, wants it no more.
export function useWanted(jump, channel, openThread) {
  useEffect(() => () => { jump.wanted = null; }, [jump]);
  useEffect(() => {
    const post = jump.wanted;
    if (post && channel && (post.channel_id !== channel || (openThread && openThread !== post.id) || jump.list.show?.(post))) jump.wanted = null;
  });
}

// nextPlace is where an arrow leads: from the one that was gone to (at) while it is in view, and
// else to the next one out of view, that way. After the last one comes the first. sideOf says
// where a place is: -1 above what is seen, 1 below, 0 in view.
export function nextPlace(places, way, { at, sideOf }) {
  const now = places.findIndex(({ id }) => id === at);
  if (now >= 0 && sideOf(places[now]) === 0) return places[(now + way + places.length) % places.length];
  return way > 0 ? places.find((place) => sideOf(place) > 0) || places[0] : places.findLast((place) => sideOf(place) < 0) || places.at(-1);
}

export function Arrows({ places, jump, unread }) {
  if (!places.length) return null;
  const now = places.findIndex(({ id }) => id === jump.at.value) + 1;
  const all = `${places.length}${Object.keys(unread?.threads || {}).length >= MOST ? '+' : ''}`;
  const arrow = (way, sign, where) => html`<${Button} size="sm" class="chat-news-way" aria-label=${`Scroll ${where} to a thread with news`} title=${`Scroll ${where} to the next thread with news. It isn't opened.`} onClick=${() => jump.list.go?.(way)}>${sign}<//>`;
  return html`${arrow(-1, '↑', 'up')}<span class="chat-news-count" role="status">${now > 0 && `${now} of ${all}`}</span>${arrow(1, '↓', 'down')}`;
}

// Marks closer than this are one, and none is nearer to an end of the bar.
const APART = 10;
const END = 7;
// A pointer that moves this far on a mark drags.
const DRAGS = 4;

// marksOf puts places, each with y in a bar of `height`, together to { y, places }.
export function marksOf(all, height) {
  const marks = [];
  const open = all.find((place) => place.open);
  for (const { y, ...place } of all.filter((place) => place !== open)) {
    const at = Math.max(END, Math.min(height - END, y));
    const last = marks.at(-1);
    if (last && last.kind === place.at && at - last.y < APART) last.places.push(place);
    else marks.push({ y: at, kind: place.at, places: [place] });
  }
  if (!open) return marks;
  // The open thread's is one of its own, at the nearest place where it takes no other one's clicks.
  const wish = Math.max(END, Math.min(height - END, open.y));
  const free = (at) => at >= END && at <= height - END && marks.every((mark) => Math.abs(mark.y - at) >= APART);
  const y = [wish, ...marks.flatMap((mark) => [mark.y - APART, mark.y + APART])].filter(free).sort((a, b) => Math.abs(a - wish) - Math.abs(b - wish))[0] ?? wish;
  return [...marks, { y, kind: open.at, open: true, places: [open] }];
}

const begin = (post) => {
  const { name, text } = post ? postShort(post) : {};
  const line = (name || text || '').split('\n')[0];
  return line.length > 80 ? `${line.slice(0, 79).trimEnd()}…` : line;
};
function markText({ kind, places, open }, posts) {
  if (open) return 'The open thread';
  if (kind !== 'here') return `${places.length} in ${kind} posts`;
  const first = begin(posts.find(({ id }) => id === places[0].id)) || 'A thread with news';
  return places.length > 1 ? `${places.length} threads with news: ${first}` : first;
}

// Marks are over the scroll bar of box, which goes on working between them. They are measured
// when something is laid out anew, and not while it is scrolled. rowsOf finds a post's rows,
// and onScroll hears of the wheel over a mark, and of a drag. A mark can lie on the bar's
// handle: dragged, it scrolls as that does.
export function Marks({ boxRef, places, posts, rowsOf, onGo, onScroll }) {
  const [marks, setMarks] = useState(NONE);
  const drag = useRef(null);
  const measure = () => {
    const box = boxRef.current;
    if (!box) return;
    const { clientHeight: height, scrollHeight: all, scrollTop } = box;
    const top = box.getBoundingClientRect().top;
    const next = !height || all <= height ? NONE : marksOf(places.map((place) => {
      const row = place.at === 'here' && rowsOf(box, place.id)[0];
      return { ...place, y: place.at === 'older' ? 0 : place.at === 'newer' ? height : row ? ((row.getBoundingClientRect().top - top + scrollTop) / all) * height : NaN };
    }).filter(({ y }) => !Number.isNaN(y)), height);
    setMarks((now) => (JSON.stringify(now) === JSON.stringify(next) ? now : next));
  };
  useLayoutEffect(() => {
    measure();
    const box = boxRef.current;
    if (!box || !places.length || !globalThis.ResizeObserver) return undefined;
    const observer = new globalThis.ResizeObserver(measure);
    observer.observe(box);
    observer.observe(box.querySelector('.chat-scroll-content'));
    return () => observer.disconnect();
  }, [places, posts]);
  useLayoutEffect(() => () => drag.current?.stop(), []);
  if (!marks.length) return null;
  const onWheel = (event) => { onScroll(); boxRef.current.scrollTop += event.deltaY; };
  // A quick hand is off the mark before its first move, so the page listens until it lets go.
  const onPointerDown = (event) => {
    drag.current?.stop();
    drag.current = null;
    if (event.button) return;
    const { currentTarget: bar, clientY: from, pointerId } = event;
    const doc = bar.ownerDocument;
    const its = { on: false, y: from };
    const move = (now) => {
      if (now.pointerId !== pointerId || (!its.on && Math.abs(now.clientY - from) <= DRAGS)) return;
      if (!its.on) { its.on = true; bar.setPointerCapture?.(pointerId); onScroll(); }
      const box = boxRef.current;
      if (box) box.scrollTop += (now.clientY - its.y) * (box.scrollHeight / box.clientHeight);
      its.y = now.clientY;
    };
    its.stop = () => {
      doc.removeEventListener('pointermove', move);
      for (const end of ['pointerup', 'pointercancel']) doc.removeEventListener(end, its.stop);
    };
    doc.addEventListener('pointermove', move);
    for (const end of ['pointerup', 'pointercancel']) doc.addEventListener(end, its.stop);
    drag.current = its;
  };
  const go = (place) => { if (!drag.current?.on) onGo(place); drag.current = null; };
  // The arrows do the same for the keyboard.
  return html`<div class="chat-marks" aria-hidden="true" onWheel=${onWheel} onMouseDown=${(event) => event.preventDefault()} onPointerDown=${onPointerDown}>${marks.map((mark) => html`<button data-ui-exempt type="button" tabindex="-1" class=${mark.open ? 'chat-marks-open' : null} key=${`${mark.kind} ${mark.places[0].id}`} style=${`top:${mark.y}px`}
    title=${markText(mark, posts)} onClick=${() => go(mark.kind === 'older' ? mark.places.at(-1) : mark.places[0])}></button>`)}</div>`;
}
