// chat-tab-post-signs.js -- the signs for what one can do with a post: on its buttons, in its
// menu, and in the phone's sheet. Line icons, each in its colour.

import { h } from 'preact';
import htm from 'htm';
import { ReactIcon } from './chat-tab-reactions.js';

const html = htm.bind(h);

const BUBBLE = 'M3.4 2.4h9.2a1.4 1.4 0 0 1 1.4 1.4v6a1.4 1.4 0 0 1-1.4 1.4H7.6L4.4 14v-2.8h-1A1.4 1.4 0 0 1 2 9.8v-6a1.4 1.4 0 0 1 1.4-1.4z';
const PATHS = {
  thread: BUBBLE,
  reply: 'M6.4 3.2L2.6 7l3.8 3.8M2.8 7h6.4a4 4 0 0 1 4 4v2',
  done: 'M2.8 8.6l3.4 3.4 7-7.6',
  // Said to somebody, who confirms it.
  propose: `${BUBBLE}M5.4 6.9l1.9 1.9 3.4-3.8`,
  reopen: 'M3.3 9.6a5 5 0 1 0 .9-4.5L2.6 6.7M2.6 3v3.7h3.7',
  task: 'M4.4 2.8h7.2A1.4 1.4 0 0 1 13 4.2v8.6a1.4 1.4 0 0 1-1.4 1.4H4.4A1.4 1.4 0 0 1 3 12.8V4.2a1.4 1.4 0 0 1 1.4-1.4zM6 2.8V1.6h4v1.2M5.6 7h4.8M5.6 10.3h3.2',
  edit: 'M2.6 13.4l.7-3 7.6-7.6a1.4 1.4 0 0 1 2 0l.3.3a1.4 1.4 0 0 1 0 2l-7.6 7.6zM9.6 4.1l2.3 2.3',
  delete: 'M2.6 4.3h10.8M6 4.3V2.6h4v1.7M4 4.3l.6 9.1h6.8l.6-9.1M6.7 7v3.8M9.3 7v3.8',
};

// PostSign is decorative: its button or its line in a menu says what it does.
export const PostSign = ({ name }) => (name === 'react' ? html`<${ReactIcon} />` : html`<svg class="chat-post-sign" data-sign=${name} viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d=${PATHS[name]} /></svg>`);
