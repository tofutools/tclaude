// chat-tab-stuck.js -- the signs of an agent that is stuck in its terminal: it waits there for
// the operator, for a permission or an answer, and nothing in the chat gets it going again. Red
// is for this alone; amber is what is asked in the chat itself. Who is stuck comes with
// StuckContext (useStuck in chat-tab-stuck-page.js).
//
//   StuckMark    the ring and the ! over a picture: a button that opens the terminal
//   StuckCount   the badge in a list
//   StuckBar     over the field on the phone, which has no hover

import { createContext, h } from 'preact';
import { useContext, useRef } from 'preact/hooks';
import htm from 'htm';
import { StuckContext, StuckOpen } from './chat-tab-agents.js';

const html = htm.bind(h);

// What stands over a picture has its agent's card on a right-click, as the picture (chat-tab-card.js).
export function StuckMark({ id }) {
  const stuck = useContext(StuckContext);
  const its = stuck?.by.get(id);
  if (!its) return null;
  return html`<button data-ui-exempt type="button" class="chat-stuck" data-card=${id} data-card-name=${its.name} aria-label=${`${its.name} is stuck in its terminal and ${its.says}. Open the terminal`} onClick=${() => stuck.open(id)}><span aria-hidden="true">!</span></button>`;
}

// NewestContext says under which post's picture an agent's newest post stands: agent → post.
export const NewestContext = createContext(null);

// useNewest gives that for the stuck ones among those who wrote in items (timeline), after first.
// A post that hidden(post) is drawn without a picture. It stays the same object while it says the
// same, so that a new post redraws none of the others.
export function useNewest(items, first, hidden) {
  const by = useContext(StuckContext)?.by;
  const kept = useRef(new Map());
  const now = new Map();
  if (by?.size) {
    if (first && by.has(first.author)) now.set(first.author, first.id);
    for (const { kind, post, follows } of items) if (kind === 'post' && !follows && by.has(post.author) && !hidden(post)) now.set(post.author, post.id);
  }
  if (now.size !== kept.current.size || [...now].some(([author, id]) => kept.current.get(author) !== id)) kept.current = now;
  return kept.current;
}

export function NewestMark({ post }) {
  return useContext(NewestContext)?.get(post.author) === post.id ? html`<${StuckMark} id=${post.author} />` : null;
}

// stuckIn is how many are stuck in a group of the list's tree (groupNodes), and, while it is
// folded, in those under it.
export function stuckIn(node, open, by) {
  const ids = new Set();
  const walk = (at) => {
    for (const { agent_id: id } of at.of?.members || []) if (by.has(id)) ids.add(id);
    if (!open) at.children?.forEach(walk);
  };
  if (node && by?.size) walk(node);
  return ids.size;
}

export const stuckText = (count) => (count ? `${count} ${count === 1 ? 'agent is' : 'agents are'} stuck in a terminal` : '');
export const StuckCount = ({ count = 0, word = '', text = stuckText(count) }) => (count || word ? html`<span class=${`ui-badge chat-stuck-count${word ? ' chat-stuck-word' : ''}`} title=${text} aria-label=${text}>! ${word || count}</span>` : null);

export function StuckBar({ about }) {
  const stuck = useContext(StuckContext);
  const here = about.map((id) => stuck?.by.get(id)).filter(Boolean);
  if (!here.length) return null;
  const [{ name, says }] = here;
  return html`<div class="chat-stuck-bar" role="status"><span class="chat-stuck-sign" aria-hidden="true">!</span>
    <span class="chat-stuck-says">${here.length === 1 ? html`<strong>${name}</strong> ${says}` : `${here.length} agents here are stuck in their terminals`}</span><${StuckOpen} who=${here.map(({ id }) => id)} /></div>`;
}
