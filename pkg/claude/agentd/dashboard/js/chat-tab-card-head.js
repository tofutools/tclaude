// chat-tab-card-head.js -- the top of the card of an agent and of the operator: the picture,
// the name, the status whole, and a few words about them (faces.js).

import { h } from 'preact';
import htm from 'htm';
import { authorLook } from './chat-tab-model.js';
import { untilText } from './chat-tab-mute.js';
import { aboutOf, Face } from './faces.js';

const html = htm.bind(h);

// ProfileHead: name is for the initials, and about stands where they say nothing themselves.
export function ProfileHead({ id, name = '', title, under = null, about = '' }) {
  const own = aboutOf(id);
  const { initials, look } = authorLook(id, name);
  return html`<div class="chat-card-top"><${Face} id=${id} large class="chat-avatar chat-avatar-large" plain=${`chat-avatar-${look}`} aria-hidden="true">${initials}<//>
      <div><h2 class="chat-card-name">${title}</h2>${under}</div></div>
    ${own.status && html`<p class="chat-card-status">${own.status.emoji && html`<span>${own.status.emoji}</span>`}<span>${own.status.text} ${own.status.until && html`<small>${own.status.text ? '· ' : ''}${untilText(own.status)}</small>`}</span></p>`}
    ${(own.about || about) && html`<p class="chat-card-about">${own.about || about}</p>`}`;
}
