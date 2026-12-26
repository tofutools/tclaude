// chat-tab-presence.js -- whether the operator is at this page: it is in view, its window
// has the focus, and something was done in it lately. A page that is only open somewhere
// must not mark as read what the operator has not seen, for their phone too.

// So long after the last sign of the operator a page counts as left.
export const AWAY_MS = 60000;

// Any of them says that somebody is there. Not scroll: new posts scroll by themselves.
const SIGNS = ['pointerdown', 'pointermove', 'keydown', 'wheel', 'touchstart', 'touchmove'];
// These reach only the window that has the focus, or gets it by them.
const PRESSES = new Set(['pointerdown', 'keydown', 'touchstart']);

// openedByHand: the page was just gone to. One that loaded itself again was not.
const openedByHand = (win) => win.performance?.getEntriesByType?.('navigation')?.[0]?.type !== 'reload';

// createPresence calls onBack when the operator comes to the page. here() says whether
// they are there now.
export function createPresence({ doc = globalThis.document, win = doc.defaultView || globalThis, now = Date.now, onBack = () => {} } = {}) {
  let last = openedByHand(win) ? now() : -Infinity;
  let focused = doc.hasFocus?.() ?? true;
  let mouse = '';
  const here = () => focused && doc.visibilityState !== 'hidden' && now() - last < AWAY_MS;
  let was = here(); // at the last sign or change
  const check = () => {
    const is = here();
    if (is && !was) onBack();
    was = is;
  };
  const onSign = (event) => {
    if (event.type === 'pointermove') {
      // The browser tells of a mouse that lies still too, when something moves under it.
      const at = `${event.screenX} ${event.screenY}`;
      const still = !mouse || at === mouse;
      mouse = at;
      if (still) return;
    }
    // A mouse also moves over a window that is not the one in use.
    const has = PRESSES.has(event.type) || (doc.hasFocus?.() ?? true);
    if (!has) return;
    was = here(); // a minute can have gone by
    last = now();
    focused = true;
    check();
  };
  const onFocus = () => { was = here(); focused = doc.hasFocus?.() ?? true; check(); };
  // Whoever brings a hidden page back is there: they changed the tab, or took the phone.
  const onVisible = () => {
    if (doc.visibilityState === 'hidden') { was = false; return; }
    focused = doc.hasFocus?.() ?? true;
    last = now();
    check();
  };
  const passive = { capture: true, passive: true };
  for (const type of SIGNS) win.addEventListener(type, onSign, passive);
  win.addEventListener('focus', onFocus);
  win.addEventListener('blur', onFocus);
  doc.addEventListener('visibilitychange', onVisible);
  return {
    here,
    stop() {
      for (const type of SIGNS) win.removeEventListener(type, onSign, passive);
      win.removeEventListener('focus', onFocus);
      win.removeEventListener('blur', onFocus);
      doc.removeEventListener('visibilitychange', onVisible);
    },
  };
}
