// chat-tab-spoiler.js -- what a post covers (chat-spoiler-text.js), until somebody opens it.
// Opened is for this page only, and is kept nowhere.
//
//   Cover          words in a sentence
//   SpoilerFold    a part of its own, with the post's files

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';

const html = htm.bind(h);

// What stands in place of the words has their length, but is not them: nothing can be marked,
// found or read out before it is opened.
const FILL_MAX = 200;
const fill = (text) => (text.trim().slice(0, FILL_MAX).replace(/\S/gu, 'n') || 'nnnnnn');

export function Cover({ text, children }) {
  const [open, setOpen] = useState(false);
  if (open) return html`<span class="chat-uncovered">${children}</span>`;
  const show = (event) => { event.preventDefault(); event.stopPropagation(); setOpen(true); };
  return html`<span class="chat-cover" role="button" tabindex="0" aria-label="Spoiler, show" title="Spoiler: click to show" onClick=${show}
    onKeyDown=${(event) => { if (event.key === 'Enter' || event.key === ' ') show(event); }}><span aria-hidden="true">${fill(text)}</span></span>`;
}

const count = (many, what) => many && `${many} ${what}${many > 1 ? 's' : ''}`;

// files are the post's, for the fold that covers them; draw gives what is inside.
export function SpoilerFold({ title, text, files = [], draw }) {
  const [open, setOpen] = useState(false);
  const pictures = files.filter((file) => file.previewable && !file.video && !file.audio).length;
  const holds = [text.trim() && 'text', count(pictures, 'picture'), count(files.length - pictures, 'file')].filter(Boolean).join(', ');
  return html`<div class=${`chat-spoiler${open ? ' chat-spoiler-open' : ''}`}>
    <button data-ui-exempt type="button" class="chat-spoiler-head" aria-expanded=${open ? 'true' : 'false'} aria-label=${`Spoiler${title ? `: ${title}` : ''}, ${open ? 'hide' : 'show'}`} onClick=${(event) => { event.stopPropagation(); setOpen(!open); }}>
      <span aria-hidden="true">${open ? '▾' : '▸'}</span> <strong>Spoiler${title && `: ${title}`}</strong>${!open && holds && html` <small>· ${holds}</small>`}</button>
    ${open && html`<div class="chat-spoiler-in">${draw()}</div>`}
  </div>`;
}
