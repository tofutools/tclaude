// chat-tab-hover.js -- a card that comes when the pointer rests on something, and goes when
// it has left both: the agent's (chat-tab-card.js) and that of a link (chat-tab-refs.js).

import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { useLeaveGrace } from './hover-popover.js';

// What the pointer does when it is there for something else than to look.
const OTHERWISE = ['pointerdown', 'scroll', 'keydown'];

// restsOn says that the pointer moved here itself: a finger does not rest, and a pressed
// button marks text or drags. A page that scrolls under the pointer moves nothing, so this
// is for pointermove, not for mouseenter.
export const restsOn = (event) => event.pointerType === 'mouse' && !event.buttons;

// useHoverCard is one such card: { key, from, n, pinned, ...make() }, or null.
//   rest(from, key, make)  the pointer is on `from`; make() is asked when the card comes.
//                          An open card with the same key stays where it is
//   focus(from, key, make) the keyboard is on it: that may scroll it into view
//   leave()                it is there no more
//   close()                it goes, and does not come back while the pointer stays there
//   open(from, key, what)  at once, and until close(): a click
//   pin()                  the card stays, as one that a click opened
//   hold                   handlers for the card: it stays while the pointer is on it
export function useHoverCard(wait) {
  const [card, setCard] = useState(null);
  const now = useRef({ card: null, waits: null, leaving: false, done: null, n: 0 }).current;
  const grace = useLeaveGrace(() => hover.gone());
  const hover = useMemo(() => {
    const { document } = globalThis;
    const show = (next) => { now.card = next; now.leaving = false; setCard(next); };
    // done is what the pointer is still on and has had its card, or was pressed.
    const finish = (from) => { now.done = from?.matches(':hover') ? from : null; };
    const forget = (event) => {
      if (!now.waits) return;
      if (event && event.type !== 'scroll') finish(now.waits.from);
      globalThis.clearTimeout(now.waits.timer);
      for (const what of OTHERWISE) document.removeEventListener(what, forget, true);
      now.waits = null;
    };
    const stay = () => { grace.cancel(); now.leaving = false; };
    const go = () => {
      if (!now.card || now.card.pinned || now.leaving) return;
      now.leaving = true;
      grace.schedule();
    };
    const open = (from, key, what, pinned = true) => {
      forget();
      grace.cancel();
      now.n += 1;
      show({ ...what, key, from, pinned, n: now.n });
    };
    const begin = (from, key, make, byPointer) => {
      if (now.card?.pinned) return;
      if (now.card?.key === key) { forget(); stay(); return; }
      if (now.waits?.from === from) return;
      forget();
      now.waits = { from, timer: globalThis.setTimeout(() => {
        forget();
        const what = from.isConnected && make();
        if (what) open(from, key, what, false);
      }, wait) };
      if (byPointer) for (const what of OTHERWISE) document.addEventListener(what, forget, true);
    };
    return {
      open,
      forget: () => forget(),
      leave: () => { now.done = null; forget(); go(); },
      // The one that was left goes, not the wait for the next.
      gone: () => show(null),
      // With its n only that one: another may have opened meanwhile.
      close: (n = 0) => { if (n && now.card?.n !== n) return; const from = (now.card || now.waits)?.from; if (from) finish(from); forget(); grace.cancel(); show(null); },
      pin: () => { if (now.card && !now.card.pinned) { grace.cancel(); show({ ...now.card, pinned: true }); } },
      rest: (from, key, make) => {
        if (now.done === from) return;
        now.done = null;
        begin(from, key, make, true);
      },
      focus: (from, key, make) => begin(from, key, make, false),
      hold: { onMouseEnter: stay, onMouseLeave: go },
    };
  }, []);
  useEffect(() => () => hover.forget(), []);
  return { ...hover, card };
}
