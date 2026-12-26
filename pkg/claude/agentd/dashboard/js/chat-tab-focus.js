// chat-tab-focus.js -- on a computer a channel that is opened has the focus in its message
// field, unless somebody is at something else by then.

import { useRef } from 'preact/hooks';

const BUSY = '[role="dialog"], [role="menu"], [role="listbox"], .modal-overlay, .chat-card';
const FIELD = 'input, textarea, select, [contenteditable="true"], .cm-content';

// mayTake says whether the focus is free to go to the message field. asked: a channel was
// opened just now, and what it was opened with still has the focus: a row, a button, or the
// field of the list, which is empty once something was chosen. Else the Chat tab came into
// view, and whatever has the focus in it keeps it.
export function mayTake(asked, { activeElement: now, body }) {
  if (!now || now === body) return true;
  if (now.closest(BUSY)) return false;
  if (now.matches(FIELD)) return asked && !!now.closest('.chat-list') && !now.value;
  return asked || !now.closest('.chat-tab');
}

// useTakeFocus is { key, may() } for the field of the open channel: with each new key it asks
// once, when it is there. opens counts the times that a channel was opened.
export function useTakeFocus({ opens, shown, thread }) {
  const taken = useRef(0);
  return {
    key: shown && opens ? `${opens}` : '',
    may: () => {
      const asked = taken.current !== opens;
      taken.current = opens;
      return !thread && mayTake(asked, globalThis.document);
    },
  };
}
