// chat-tab-muted.js -- a thread that is muted itself, in its channel: dimmer, with until when in
// its name line, or by hand one line, as a done one is. That is kept for the operator on every
// device (chat-tab-short.js).

import { h } from 'preact';
import { useContext, useLayoutEffect } from 'preact/hooks';
import htm from 'htm';
import { rowOf } from './chat-tab-folds.js';
import { BellSign, untilText } from './chat-tab-mute.js';
import { ShortContext } from './chat-tab-short.js';

const html = htm.bind(h);

// mutedText is what a post says of it, '' for one that is not muted.
export const mutedText = (mute, now) => (!mute ? '' : mute.until ? untilText(mute, now) : 'muted');
export const mutedWhole = (text) => (text === 'muted' ? 'Muted for good' : `Muted ${text}`);

// withMutes gives each post of a channel that is muted its text, and a head of its own; so has the
// one after it, which can stand under a line.
export function withMutes(items, mutes, now) {
  const texts = new Map(mutes.map((mute) => [mute.thread, mutedText(mute, now)]));
  if (!texts.size) return items;
  return items.map((item, at) => {
    const muted = item.kind === 'post' ? texts.get(item.post.id) || '' : '';
    const after = item.follows && texts.has(items[at - 1]?.post?.id);
    return muted || after ? { ...item, follows: false, muted } : item;
  });
}

const keyOf = (id) => `muted:${id}`;
let turned = { id: '', at: 0 }; // what was made a line, or not, by hand just now
const turn = (short, id, to) => { turned = { id, at: Date.now() }; short.set(keyOf(id), to); };

// lineOf is for the menu of a post's row in its channel, null where it is not one to fold: { on, turn }.
export function lineOf(short, row, post) {
  const on = row.classList.contains('chat-post-mutedline');
  return short && !post?.found && (on || row.querySelector('button.chat-post-mute')) ? { on, turn: (to) => turn(short, post.id, to) } : null;
}

// useMutedLine says whether such a post is one line, and turn(on) makes it one or not. shown:
// something led to it.
export function useMutedLine({ post, muted, shown }) {
  const short = useContext(ShortContext);
  // Only a muted one reads what is folded: each fold would draw all posts anew.
  const on = !!muted && !shown && short?.stateOf(keyOf(post.id)) === true;
  // What was pressed is gone then: the focus goes to what takes it back.
  useLayoutEffect(() => { if (shown && muted) short?.show(keyOf(post.id)); }, [shown, !!muted]);
  useLayoutEffect(() => {
    if (turned.id !== post.id || Date.now() - turned.at > 1000) return;
    turned = { id: '', at: 0 };
    rowOf(post.id)?.querySelector(on ? '.chat-folded-line' : '.chat-post-mute')?.focus({ preventScroll: true });
  }, [on]);
  return { on, turn: short && ((to) => turn(short, post.id, to)) };
}

// MutedState stands after the replies. A click makes the post one line.
export const MutedState = ({ text, onFold }) => (onFold
  ? html`<button data-ui-exempt type="button" class="chat-post-mute" title=${`${mutedWhole(text)}. Click: one line`} aria-label=${`${mutedWhole(text)}: make the post one line`} onClick=${onFold}><${BellSign} />${text}<span class="chat-mute-arrow" aria-hidden="true">▾</span></button>`
  : html`<span class="chat-post-mute" title=${mutedWhole(text)}><${BellSign} />${text}</span>`);

// mutedLine is what the line of such a post is headed with (FoldedPost). The phone has no room for "until".
export const mutedLine = (text) => {
  const until = text.startsWith('until ') ? 'until ' : '';
  return html`<span class="chat-folded-mark chat-folded-muted"><${BellSign} /><span>${until && html`<span class="chat-muted-until">${until}</span>`}${text.slice(until.length)}</span><span class="chat-mute-arrow" aria-hidden="true">▸</span></span>`;
};
