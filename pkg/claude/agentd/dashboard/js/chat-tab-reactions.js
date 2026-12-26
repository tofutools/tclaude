// chat-tab-reactions.js -- reactions: an emoji of somebody's on a post, in a row of
// pills under it. A click adds the operator's or takes it back. It shows at once, and
// goes again with a message when the daemon refuses. The picker is in chat-tab-emoji.js.

import { h } from 'preact';
import htm from 'htm';
import { signal } from '@preact/signals';
import { OPERATOR } from './chat-tab-model.js';
import { dashPrefs } from './prefs.js';

const html = htm.bind(h);

// The emojis used last, the newest first, and what is offered before there are any.
const LATELY = 'tclaude.dash.chat.emojis';
export const FIRST = ['👍', '✅', '👀', '🎉', '❤️', '😄'];
const LATELY_MAX = 9;

const kept = new WeakMap(); // prefs → signal
// latelyIn are the emojis used last, in a reaction or in a text.
export function latelyIn(prefs = dashPrefs) {
  if (!kept.has(prefs)) kept.set(prefs, signal((prefs.getItem(LATELY) || '').split(' ').filter(Boolean)));
  const lately = kept.get(prefs);
  return {
    // all is filled up with the first ones.
    all: () => [...new Set([...lately.value, ...FIRST])].slice(0, LATELY_MAX),
    note(emoji) {
      lately.value = [emoji, ...lately.peek().filter((one) => one !== emoji)].slice(0, LATELY_MAX);
      prefs.setItem(LATELY, lately.peek().join(' '));
    },
  };
}

const mineIn = (who) => who.some(({ id }) => id === OPERATOR);

// withWishes is a post's reactions as the operator wants them: wishes, { emoji: on },
// are those that the daemon has not answered yet.
export function withWishes(reactions = [], wishes = {}) {
  const out = reactions.map((one) => {
    const on = wishes[one.emoji];
    if (on === undefined || on === mineIn(one.who)) return one;
    return { ...one, who: on ? [...one.who, { id: OPERATOR }] : one.who.filter(({ id }) => id !== OPERATOR) };
  }).filter(({ who }) => who.length);
  for (const [emoji, on] of Object.entries(wishes)) {
    if (on && !reactions.some((one) => one.emoji === emoji)) out.push({ emoji, who: [{ id: OPERATOR }] });
  }
  return out;
}

const NAMES_MAX = 20;
// whoReacted: "You, lead and checkout-ui".
export function whoReacted(who) {
  const names = [...(mineIn(who) ? ['You'] : []), ...who.filter(({ id }) => id !== OPERATOR).map(({ id, name }) => name || id)];
  const more = names.length - NAMES_MAX;
  const said = more > 0 ? [...names.slice(0, NAMES_MAX), `${more} more`] : names;
  return said.length > 1 ? `${said.slice(0, -1).join(', ')} and ${said.at(-1)}` : said[0] || '';
}

// createReactions keeps what the operator clicked until the daemon has it.
// react(post id, emoji, on) tells it, and throws when it refuses. picking is the post
// that the picker is open for, { post, from }.
export function createReactions({ react, notify = () => {}, prefs = dashPrefs }) {
  const wishes = signal({}); // post id → { emoji: on }
  const lately = latelyIn(prefs);
  const picking = signal(null);
  const running = new Set();
  const wish = (id, emoji, on) => {
    const { [emoji]: before, ...rest } = wishes.peek()[id] || {};
    const its = on === null ? rest : { ...rest, [emoji]: on };
    const { [id]: old, ...others } = wishes.peek();
    wishes.value = Object.keys(its).length ? { ...others, [id]: its } : others;
  };
  // One request at a time for an emoji on a post. Who clicks again meanwhile is asked for after it.
  const set = async (id, emoji, on) => {
    wish(id, emoji, on);
    const key = `${id} ${emoji}`;
    if (running.has(key)) return;
    running.add(key);
    let sent = null;
    try {
      while (sent !== wishes.peek()[id][emoji]) {
        sent = wishes.peek()[id][emoji];
        await react(id, emoji, sent);
      }
    } catch (error) {
      notify(`${emoji} was not ${sent ? 'added' : 'taken back'}: ${error.message}`, true);
    }
    running.delete(key);
    wish(id, emoji, null);
  };
  const of = (post) => withWishes(post.reactions, wishes.value[post.id]);
  return {
    of,
    picking,
    open: (post, from) => { picking.value = { post, from }; },
    close: () => { picking.value = null; },
    lately: lately.all,
    toggle: (post, emoji) => set(post.id, emoji, !of(post).some((one) => one.emoji === emoji && mineIn(one.who))),
    // add is what the picker does: one that is there already stays.
    add(post, emoji) {
      lately.note(emoji);
      return of(post).some((one) => one.emoji === emoji && mineIn(one.who)) ? undefined : set(post.id, emoji, true);
    },
  };
}

export const ReactIcon = () => html`<svg class="chat-react-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M20.5 11.5a9 9 0 1 1-8-8.4M8 14.5c1 1.6 2.4 2.4 4 2.4s3-.8 4-2.4M9 9.6v.3M15 9.6v.3M19 2v6M16 5h6" /></svg>`;

// Reactions is the row under a post. Without reactions (createReactions), where the
// operator cannot write, it only says who.
export function Reactions({ post, reactions = null }) {
  const shown = reactions ? reactions.of(post) : post.reactions || [];
  if (!shown.length) return null;
  // The focus stays in the pane when the pill goes.
  const click = (event, { emoji, who }) => {
    if (who.length === 1 && mineIn(who)) event.currentTarget.closest('.chat-scroll')?.focus({ preventScroll: true });
    void reactions.toggle(post, emoji);
  };
  return html`<div class="chat-reactions" role="group" aria-label="Reactions">
    ${shown.map((one) => {
      const text = `${whoReacted(one.who)} reacted with ${one.emoji}`;
      const inside = html`<span class="chat-reaction-emoji">${one.emoji}</span> <span class="chat-reaction-count">${one.who.length}</span>`;
      return reactions ? html`<button data-ui-exempt key=${one.emoji} type="button" class="chat-reaction" aria-pressed=${mineIn(one.who)} aria-label=${text} title=${text} onClick=${(event) => click(event, one)}>${inside}</button>`
        : html`<span key=${one.emoji} class="chat-reaction" role="img" aria-label=${text} title=${text}>${inside}</span>`;
    })}
    ${reactions && html`<button data-ui-exempt key="add" type="button" class="chat-reaction chat-reaction-add" aria-label="Add a reaction" title="Add a reaction" onClick=${(event) => reactions.open(post, event.currentTarget)}><${ReactIcon} /></button>`}
  </div>`;
}
