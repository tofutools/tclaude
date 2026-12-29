// chat-tab-back.js -- what was muted until a time that is over: one message for all of it, at the
// top of Waiting for you, until it was looked at. And what waits in threads that are still muted
// so, folded in one line under the questions.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { itemThere } from './chat-tab-elsewhere.js';
import { CHAT_ELSEWHERE, shownLine } from './chat-tab-model.js';
import { BellSign, untilText } from './chat-tab-mute.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

export const NOTHING_BACK = { rows: [], more: 0, last: 0 };

// cameText: "3 new · 1 question to you", or "nothing new", and '' when that is not known here.
export function cameText({ new: posts, questions = 0 }) {
  const parts = [posts > 0 && `${posts} new`, questions > 0 && `${questions} ${questions === 1 ? 'question' : 'questions'} to you`].filter(Boolean);
  return parts.length ? parts.join(' · ') : posts === 0 ? 'nothing new' : '';
}

const placeText = (channel = '') => channel.replace(/^ch:/, '# ').replace(/\/main(?=@|$)/, '');

// backOf is what the row is of: its words, what the form mutes again, and where it opens.
export function backOf(row) {
  const { thread, channel_id: id, channel, group, machine, first, name } = row;
  if (group || machine) return { title: `All of ${group || machine}`, place: '', of: group ? { group } : { machine }, open: null };
  const open = id.includes('@') ? { page: CHAT_ELSEWHERE, item: itemThere({ channel: id, thread }) } : { channel: id, ...(thread ? { thread } : {}) };
  if (thread) return { title: name || (first ? shownLine(first) : 'A thread'), place: placeText(channel), of: { thread }, open };
  return { title: placeText(channel), place: '', of: { channel: id }, open };
}

function BackRow({ row, onOpen, onMute }) {
  const { title, place, of, open } = backOf(row);
  const facts = [cameText(row), place].filter(Boolean).join(' · ');
  return html`<li data-back=${row.id}><div class="chat-return-text"><div class="chat-waiting-title">${title}</div>${facts && html`<div class="chat-waiting-facts">${facts}</div>`}</div>
    ${onMute && html`<${Button} size="sm" aria-label=${`Mute again: ${title}`} onClick=${() => onMute(of)}>Mute again…<//>`}
    ${open && html`<${Button} size="sm" aria-label=${`Open: ${title}`} onClick=${() => onOpen(row, open)}>Open<//>`}</li>`;
}

export function BackMessage({ back = NOTHING_BACK, onOpen, onMute = null, onSeen }) {
  const [busy, setBusy] = useState(false);
  const { rows, more, last } = back;
  if (!rows.length) return null;
  const count = rows.length + more;
  const all = async () => { setBusy(true); try { await onSeen({ up_to: last }); } finally { setBusy(false); } };
  // It is seen before it opens, as the page is left with that.
  const open = (row, where) => { void onSeen({ id: row.id }); onOpen(where); };
  return html`<section class="chat-return" aria-label="Back from being muted">
    <div class="chat-return-head"><strong>${count === 1 ? 'Back: the time you muted it for is over' : `Back: ${count} that you had muted`}</strong><${Button} size="sm" busy=${busy} disabled=${busy} onClick=${all}>Got it<//></div>
    <ul>${rows.map((row) => html`<${BackRow} key=${row.id} row=${row} onOpen=${open} onMute=${onMute} />`)}</ul>
    ${more > 0 && html`<p class="chat-waiting-more">and ${more} more</p>`}
  </section>`;
}

// LaterLine folds what waits in threads that are muted until later. untils are the times.
export function LaterLine({ untils, children }) {
  const [open, setOpen] = useState(false);
  if (!untils.length) return null;
  const next = untils.reduce((a, b) => (Date.parse(b) < Date.parse(a) ? b : a));
  return html`<div class="chat-waiting-muted"><button data-ui-exempt type="button" class="chat-folded-line" aria-expanded=${open} onClick=${() => setOpen(!open)}><${BellSign} /><span>${untils.length} in threads muted until later · next: ${untilText({ until: next }).replace(/^until /, '')}</span><span aria-hidden="true">${open ? '▾' : '▸'}</span></button>
    ${open && children}</div>`;
}
