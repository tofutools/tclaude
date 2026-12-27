// animation-clock.js -- one clock for the small animations that never end: the activity bots,
// the pulse of a working tab, a CI check that runs. A browser draws a new picture at every
// refresh of the monitor while any animation runs, and with it all that lies in the way, for as
// long as the page can be seen: that kept Chrome's graphics process busy, and videos in other
// windows stuttered. So these stand still by themselves, `paused` in the stylesheet, and the
// clock puts all of them on to the same moment, TICK_MS apart.
//
// An animation that is `infinite paused` in the CSS is moved here, and needs nothing else. It is
// in step with all others that take as long. animation-clock.test.mjs has the few that may run
// by themselves.
// dashboard-imperative-boundary: browser-io

// The dancing pixel robot has nine pictures in 0.9 s: each shows once.
export const TICK_MS = 100;

const isClocked = (animation) => animation.playState === 'paused' && animation.effect?.getComputedTiming?.().iterations === Infinity;

// startAnimationClock runs while there is something to move and somebody can see it. It answers
// what stops it.
export function startAnimationClock({ doc = globalThis.document, win = globalThis } = {}) {
  if (typeof doc?.getAnimations !== 'function') return () => {};
  const still = win.matchMedia?.('(prefers-reduced-motion: reduce)');
  let timer = 0;
  const tick = () => {
    win.clearTimeout(timer);
    timer = 0;
    if (doc.hidden || still?.matches) return;
    const those = doc.getAnimations().filter(isClocked);
    if (!those.length) return;
    const now = win.performance.now();
    const at = now - (now % TICK_MS);
    for (const animation of those) animation.currentTime = at;
    timer = win.setTimeout(tick, at + TICK_MS - now);
  };
  // One that begins, also paused, says so: it joins the others at once.
  doc.addEventListener('animationstart', tick, true);
  doc.addEventListener('visibilitychange', tick);
  still?.addEventListener?.('change', tick);
  tick();
  return () => {
    win.clearTimeout(timer);
    doc.removeEventListener('animationstart', tick, true);
    doc.removeEventListener('visibilitychange', tick);
    still?.removeEventListener?.('change', tick);
  };
}
