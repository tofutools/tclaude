// task-threads.js -- the chat threads that a board task is on, as links, for its form on a
// computer and its page on the phone.

import { h } from 'preact';
import htm from 'htm';
import { chatLocation, postTitle } from './chat-tab-model.js';
import { navigateToPath } from './nav-history.js';
import { toPath } from './nav-history-core.js';

const html = htm.bind(h);

// onOpen closes what the link is in.
export function TaskThreads({ threads, onOpen = null, linkClass = '' }) {
  return html`<ul class="task-threads">${threads.map((thread) => {
    const words = html`<span class="task-thread-title">${thread.gone ? 'a post that was deleted' : postTitle(thread.title || '') || 'a post without words'}</span> <small>${thread.channel_name || ''}${thread.done ? ' · done' : ''}</small>`;
    const path = toPath(chatLocation(thread.channel, thread.id));
    return html`<li key=${thread.id}>${thread.gone ? html`<span class=${linkClass}>${words}</span>` : html`<a class=${linkClass} href=${path} onClick=${(event) => {
      if (event.button || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      if (onOpen && onOpen() === false) return;
      navigateToPath(path);
    }}>${words}</a>`}</li>`;
  })}</ul>`;
}
