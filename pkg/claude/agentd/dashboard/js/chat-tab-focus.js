// chat-tab-focus.js -- on a computer a channel that is opened has the focus in its message
// field, unless somebody is at something else by then. And what closes gives it back to the field.

import { useLayoutEffect, useRef } from 'preact/hooks';

const fields = new WeakMap(); // what gives a pane's field the focus, by the element around it

export function useField(root, focus) {
  useLayoutEffect(() => { fields.set(root.current, focus); }, []);
}

// toField gives the focus to the field of the pane that an element is in, where the cursor was,
// and says whether there is one. Where one touches the screen the field would bring up its
// keyboard: there only a key (byKey) leads to it.
export function toField(from, byKey = false) {
  const root = from?.closest?.('.chat-pane')?.querySelector('.chat-composer:not(.chat-edit)');
  if (!fields.has(root) || (!byKey && globalThis.matchMedia?.('(pointer: coarse)').matches)) return false;
  fields.get(root)();
  return root.contains(globalThis.document.activeElement);
}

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
