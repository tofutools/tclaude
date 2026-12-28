// chat-tab-waking.js -- @silent and @only at the start of a post: words that choose whom it
// wakes (agentwire/chat_waking.go), and nobody's name. They say what they do when the pointer
// rests on them, and with a click, a tap or Enter.
//
//   WakingWord   the word in a post
//   WakingNote   its note, once on the page: in the post it would be a part of the text

import { h } from 'preact';
import { useContext, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { restsOn, useHoverCard } from './chat-tab-hover.js';
import { calledHere, OPERATOR, wakingWord } from './chat-tab-model.js';
import { placeFor } from './chat-tab-place.js';
import { CONTROLS } from './chat-tab-post-click.js';
import { PlaceContext } from './chat-tab-short.js';
import { useDismissablePopover } from './hover-popover.js';

const html = htm.bind(h);

const REST_MS = 250;
const ENDS = ['pointerup', 'pointercancel'];
let note = null; // of the WakingNote on the page

// meansOf is what the word does on that post, in a direct message for its one agent.
export function meansOf(word, post, direct) {
  if (/silent/i.test(word)) return direct ? 'For the next turn: it wakes nobody now.' : 'Wakes nobody. Agents find this post when they next look.';
  const names = new Map([...(post.mentions || []), post.question?.to].filter((one) => one && one.id !== OPERATOR && one.id !== post.author).map(({ id, name }) => [id, calledHere(id, name)]));
  return names.size ? `Wakes only those named here: ${[...names.values()].join(', ')}.` : 'Wakes no agent, as it names none.';
}

// wakingIn splits the text that a post begins with: [word, rest], or null without the word.
export function wakingIn(body, text) {
  const length = wakingWord(body) && wakingWord(text);
  return length ? [text.slice(0, length).trim(), text.slice(length)] : null;
}

export function WakingWord({ word, post }) {
  const { direct } = useContext(PlaceContext);
  const means = meansOf(word, post, direct);
  const root = useRef(null);
  const toggle = (event) => {
    event.preventDefault();
    event.stopPropagation(); // a row that leads somewhere stays where it is
    note?.toggle(root.current, post.id, { means });
  };
  return html`<span ref=${root} class="chat-waking" role="button" tabindex="0" aria-label=${`${word}: ${means}`} onClick=${toggle}
    onPointerMove=${(event) => { if (restsOn(event)) note?.rest(root.current, post.id, () => ({ means })); }} onPointerLeave=${() => note?.leave()}
    onKeyDown=${(event) => { if (event.key === 'Enter' || event.key === ' ') toggle(event); }}>${word}</span>`;
}

export function WakingNote() {
  const { card, hold, ...hover } = useHoverCard(REST_MS);
  const root = useRef(null);
  const [place, setPlace] = useState(null);
  const shown = useRef(null);
  shown.current = card;
  useLayoutEffect(() => {
    const mine = { rest: hover.rest, leave: hover.leave, toggle: (from, key, what) => { if (shown.current?.pinned && shown.current.from === from) hover.close(); else hover.open(from, key, what); } };
    note = mine;
    return () => { if (note === mine) note = null; };
  }, []);
  useLayoutEffect(() => {
    if (!card) { setPlace(null); return; }
    const { left, top, bottom } = card.from.getBoundingClientRect();
    setPlace(placeFor(root.current, { x: left, y: bottom + 4, above: top - 4 }));
  }, [card?.n]);
  useDismissablePopover(() => [root.current, card?.from].filter(Boolean), !!card, (why) => {
    if (why === 'away' && !card.pinned) return; // the pointer's own rule is useHoverCard's
    hover.close();
    if (why === 'outside') pressOnlyCloses();
  });
  return card && html`<div ref=${root} class="chat-waking-note" role="tooltip" style=${place ? `left:${place.left}px;top:${place.top}px` : 'visibility:hidden'} ...${hold}>${card.means}</div>`;
}

// The press that closes the note does not open a thread as well. A button that it hits works.
const CLICK_MS = 400; // from the end of a press to its click, if it is one
function pressOnlyCloses() {
  const { window } = globalThis;
  const done = () => { window.removeEventListener('click', click, true); for (const type of ENDS) window.removeEventListener(type, over, true); };
  const over = () => globalThis.setTimeout(done, CLICK_MS);
  const click = (event) => { done(); if (!event.target.closest?.(CONTROLS)) event.preventDefault(); };
  window.addEventListener('click', click, true);
  for (const type of ENDS) window.addEventListener(type, over, true);
}
