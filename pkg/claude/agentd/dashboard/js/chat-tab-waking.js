// chat-tab-waking.js -- @silent and @only at the start of a post: words that choose whom it
// wakes (agentwire/chat_waking.go), and nobody's name. They say what they do when the pointer
// rests on them, and with a click, a tap or Enter.

import { h } from 'preact';
import { useContext, useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { restsOn } from './chat-tab-hover.js';
import { calledHere, OPERATOR, wakingWord } from './chat-tab-model.js';
import { placeFor } from './chat-tab-place.js';
import { PlaceContext } from './chat-tab-short.js';
import { useDismissablePopover, useExclusivePopover, useLeaveGrace } from './hover-popover.js';

const html = htm.bind(h);

const REST_MS = 250;
// meansOf is what the word does on that post, in a direct message for its one agent.
export function meansOf(word, post, direct) {
  if (/silent/i.test(word)) return direct ? 'For the next turn: it wakes nobody now.' : 'Wakes nobody. Agents find this post when they next look.';
  const names = new Map([...(post.mentions || []), post.question?.to].filter((one) => one && one.id !== OPERATOR).map(({ id, name }) => [id, calledHere(id, name)]));
  return names.size ? `Wakes only those named here: ${[...names.values()].join(', ')}.` : 'Wakes no agent, as it names none.';
}

// wakingIn splits a piece of a post's text that begins with the word: [word, rest], or null.
// Only at the very start of the post does it mean something.
export function wakingIn(body, text) {
  const length = wakingWord(body) && wakingWord(text);
  return length && body.trimStart().startsWith(text.trimStart().slice(0, length)) ? [text.slice(0, length).trim(), text.slice(length)] : null;
}

export function WakingWord({ word, post }) {
  const { direct } = useContext(PlaceContext);
  // open is '', 'rest' while the pointer is there, or 'click'.
  const [open, setOpen] = useState('');
  const [place, setPlace] = useState(null);
  const root = useRef(null);
  const note = useRef(null);
  const waits = useRef(0);
  const forget = () => { globalThis.clearTimeout(waits.current); waits.current = 0; };
  const close = () => { forget(); setOpen(''); setPlace(null); };
  const grace = useLeaveGrace(close);
  useEffect(() => forget, []);
  useLayoutEffect(() => {
    if (!open) return;
    const { left, top, bottom } = root.current.getBoundingClientRect();
    setPlace(placeFor(note.current, { x: left, y: bottom + 4, above: top - 4 }));
  }, [!!open]);
  useExclusivePopover(root, !!open, close, open === 'click');
  useDismissablePopover(root, open === 'click', close);
  const toggle = (event) => {
    event.preventDefault();
    event.stopPropagation(); // a row that leads somewhere stays where it is
    forget();
    if (open === 'click') close(); else setOpen('click');
  };
  const rest = (event) => {
    grace.cancel();
    if (!restsOn(event) || open || waits.current) return;
    waits.current = globalThis.setTimeout(() => { waits.current = 0; setOpen((now) => now || 'rest'); }, REST_MS);
  };
  const leave = () => { forget(); if (open === 'rest') grace.schedule(); };
  const means = meansOf(word, post, direct);
  return html`<span ref=${root} class="chat-waking" role="button" tabindex="0" aria-expanded=${open ? 'true' : 'false'} aria-label=${`${word}: ${means}`}
    onPointerMove=${rest} onPointerLeave=${leave} onClick=${toggle} onKeyDown=${(event) => { if (event.key === 'Enter' || event.key === ' ') toggle(event); }}>${word}${open && html`<span ref=${note} class="chat-waking-note" role="tooltip" style=${place ? { left: `${place.left}px`, top: `${place.top}px` } : { visibility: 'hidden' }}>${means}</span>`}</span>`;
}
