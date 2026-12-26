// chat-tab-absent.js -- under a post that names agents who are not in the channel: that
// they were not told, and what can be done about it. Who that is and what one may do is
// the daemon's to say (`absent` in the answer to a post). It is only on this page, for
// whoever wrote the post, and gone after a reload.

import { h } from 'preact';
import htm from 'htm';
import { signal } from '@preact/signals';
import { isDirect } from './chat-tab-model.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// How long it says what was done.
const DONE_MS = 6000;

// placeOf is what a post is in, by the channel's kind.
export const placeOf = (channel) => (isDirect(channel) ? 'direct message' : 'channel');

const CHOICES = [
  { key: 'add', label: 'Add', busy: 'Adding…', done: (name) => `${name} was added and told.`, failed: 'Not added' },
  { key: 'invite', label: 'Invite', busy: 'Inviting…', done: (name) => `${name} was invited.`, failed: 'Not invited' },
  { key: 'dm', label: 'Send a direct message', busy: 'Sending…', done: (name) => `${name} got it as a direct message.`, failed: 'Not sent' },
];

// createAbsent keeps the offers by post: { post, id, name, may, busy, done, error }. run
// is what each choice does, by its key: (agent, post) => promise. place() is what the post is in, if the answer does not say.
export function createAbsent({ run, place = () => 'channel', later = (what, ms) => setTimeout(what, ms) }) {
  const offers = signal([]);
  const offered = new Set(); // once for a post and a name, also when the post is changed
  const key = (post, id) => `${post} ${id}`;
  const change = (post, id, patch) => {
    offers.value = offers.peek().flatMap((one) => (one.post !== post || one.id !== id ? [one] : patch ? [{ ...one, ...patch }] : []));
  };
  return {
    offers,
    // sent takes the answer to a post, or to a change of it.
    sent(post, answer) {
      const added = (answer?.absent || []).filter(({ id }) => !offered.has(key(post, id)));
      if (!added.length) return;
      for (const { id } of added) offered.add(key(post, id));
      offers.value = [...offers.peek(), ...added.map(({ id, name, may = [] }) => ({ post, id, name, may, place: answer.kind ? placeOf(answer) : place(), busy: '', done: '', error: '' }))];
    },
    dismiss: (post, id) => change(post, id, null),
    async choose({ post, id, name }, what) {
      const offer = offers.peek().find((one) => one.post === post.id && one.id === id);
      const choice = CHOICES.find((one) => one.key === what);
      if (!offer || offer.busy || offer.done) return;
      change(post.id, id, { busy: what, error: '' });
      try {
        await run[what]({ id, name }, post);
        change(post.id, id, { busy: '', done: choice.done(name) });
        later(() => change(post.id, id, null), DONE_MS);
      } catch (error) {
        change(post.id, id, { busy: '', error: `${choice.failed}: ${error.message}` });
      }
    },
  };
}

// The button that is pressed goes, and the focus stays in the pane.
const keepFocus = (run) => (event) => {
  event.currentTarget.closest('.chat-scroll')?.focus({ preventScroll: true });
  run();
};

export function AbsentOffer({ post, absent }) {
  const offers = absent.offers.value.filter((offer) => offer.post === post.id);
  if (!offers.length) return null;
  return html`${offers.map(({ id, name, may, place, busy, done, error }) => html`<div key=${id} class="chat-offer chat-absent">
      <span role="status">${done || html`<b>${name}</b> is not in this ${place} and was not told.`}</span>
      ${!done && CHOICES.filter((choice) => may.includes(choice.key)).map((choice) => html`<${Button} key=${choice.key} size="sm" aria-disabled=${busy ? 'true' : null} aria-label=${`${choice.label}: ${name}`}
        onClick=${keepFocus(() => absent.choose({ post, id, name }, choice.key))}>${busy === choice.key ? choice.busy : choice.label}<//>`)}
      ${!done && !busy && html`<${Button} size="sm" class="chat-offer-close" aria-label="Hide this" title="Hide this" onClick=${keepFocus(() => absent.dismiss(post.id, id))}>✕<//>`}
      ${error && html`<span class="ui-error" role="alert">${error}</span>`}
    </div>`)}
    ${offers.some((offer) => !offer.done) && html`<small class="chat-absent-only">Only you see this.</small>`}`;
}
