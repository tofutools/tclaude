// animation-clock.js -- one clock for the small animations that never end: the activity bots,
// the pulse of a working tab, a CI check that runs. While any animation runs, a browser draws at
// every refresh of the monitor, and each time the one rectangle that has all that moves in it:
// two dots in opposite corners are the whole window. That kept Chrome's graphics process busy,
// and videos in other windows stuttered. So these stand still by themselves, `paused` in the
// stylesheet, and the clock puts them on, all to the same moment: ten times a second, and the
// emoji bots 30 times, which looks smooth.
//
// An animation that is `infinite paused` in the CSS is moved here, and needs nothing else. It is
// in step with all others that take as long. animation-clock.test.mjs has the few that may run
// by themselves.
// dashboard-imperative-boundary: browser-io

// The dancing pixel robot has nine pictures in 0.9 s: each shows once.
export const TICK_MS = 100;
export const SMOOTH_MS = TICK_MS / 3;

const isClocked = (animation) => animation.playState === 'paused' && animation.effect?.getComputedTiming?.().iterations === Infinity;
const isSmooth = (animation) => animation.animationName?.startsWith('actbot-');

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
    // Every third step is one of both. A hair is added, as a timer can be that much early.
    const step = Math.floor(win.performance.now() / SMOOTH_MS + 0.01);
    const smooth = step * SMOOTH_MS;
    const steady = Math.floor(step / 3) * TICK_MS;
    let next = steady + TICK_MS;
    for (const animation of those) {
      const at = isSmooth(animation) ? smooth : steady;
      if (isSmooth(animation)) next = smooth + SMOOTH_MS;
      if (animation.currentTime !== at) animation.currentTime = at; // setting it draws it
    }
    timer = win.setTimeout(tick, next - win.performance.now());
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
