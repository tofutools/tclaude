// A clock that a test moves by hand, for production timers such as a debounce, a poll or a fade.
//
// A test that sleeps past such a timer and then looks is red on a loaded machine: what the timer
// began may not be through when the sleep is. And a sleep never proves that something does not
// happen. With holdClock(t) a timer of HELD_FROM_MS and more runs only in pass(ms), at its time
// and in order, and pass returns when what it began has gone through. Date and performance.now()
// move along. Shorter timers stay real: ticks, frames and polls go on as they are.
//
// What a timer begins may take ticks and promises, but no files, sockets or first imports: wait
// for those by what they show (waitForCondition).
//
// In harness.act a render comes when act ends. A timer that such a render begins needs an act of its
// own: let the time pass in steps, with waitUntil or a loop. Mount in act too: else Preact begins the
// first effects 35 real ms later, and a test that nothing happens has looked before that.
//
// It does not mix with t.mock.timers in the same test.

export const HELD_FROM_MS = 40;

let clock = null;

// holdClock holds the clock until the test ends; without t for the whole suite file.
export function holdClock(t) {
  if (clock) throw new Error('the clock is held already');
  const real = {};
  for (const name of ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date']) real[name] = globalThis[name];
  const realNow = performance.now;
  let ahead = 0;
  let at = 0; // what has passed
  let count = 0;
  const timers = new Map(); // id -> { due, run, every }

  const hold = (run, ms, every, args) => {
    count += 1;
    const id = { held: count, ref() { return id; }, unref() { return id; }, hasRef: () => false, refresh() { timers.get(id).due = at + ms; return id; }, [Symbol.toPrimitive]: () => -id.held };
    timers.set(id, { due: at + ms, order: count, run: () => run(...args), every });
    return id;
  };
  const drop = (name) => (id) => {
    if (id?.held) { timers.delete(id); return; }
    const number = Number(id);
    if (number < 0) { for (const one of timers.keys()) if (one.held === -number) timers.delete(one); return; }
    real[name](id);
  };
  globalThis.setTimeout = Object.assign((run, ms, ...args) => (Number(ms) >= HELD_FROM_MS ? hold(run, Number(ms), 0, args) : real.setTimeout(run, ms, ...args)), real.setTimeout);
  globalThis.setInterval = Object.assign((run, ms, ...args) => (Number(ms) >= HELD_FROM_MS ? hold(run, Number(ms), Number(ms), args) : real.setInterval(run, ms, ...args)), real.setInterval);
  globalThis.clearTimeout = drop('clearTimeout');
  globalThis.clearInterval = drop('clearInterval');
  globalThis.Date = class extends real.Date {
    constructor(...args) { if (args.length) super(...args); else super(real.Date.now() + ahead); }

    static now() { return real.Date.now() + ahead; }
  };
  performance.now = () => realNow.call(performance) + ahead;

  const settle = async () => { for (let i = 0; i < 5; i += 1) await new Promise((done) => { real.setTimeout(done, 0); }); };
  const pass = async (ms) => {
    const until = at + ms;
    await settle();
    for (;;) {
      const [id, next] = [...timers].filter(([, one]) => one.due <= until).sort(([, a], [, b]) => a.due - b.due || a.order - b.order)[0] || [];
      if (!next) break;
      ahead += next.due - at;
      at = next.due;
      if (next.every) next.due += next.every; else timers.delete(id);
      next.run();
      await settle();
    }
    // What ran may have let time pass itself.
    if (until > at) { ahead += until - at; at = until; }
  };
  clock = { pass };
  const release = () => { Object.assign(globalThis, real); performance.now = realNow; clock = null; };
  t?.after(release);
  return { pass, release, waiting: () => timers.size };
}

// wait is pass for a length that is held, and a real timer for a tick.
export const wait = (ms = 0) => (clock && ms >= HELD_FROM_MS ? pass(ms) : new Promise((done) => { setTimeout(done, ms); }));

// pass lets ms go by on the held clock.
export const pass = (ms) => {
  if (!clock) throw new Error('hold the clock first: holdClock(t)');
  return clock.pass(ms);
};

const realNow = performance.now.bind(performance);

// waitUntil waits for condition, and fails with message after 5 s of real time. Such a limit only
// catches a hang, and must not run on a held clock: the work that is waited for gets no faster.
// step lets some time pass between two looks, in the harness's act for instance.
export async function waitUntil(condition, message, step) {
  for (const end = realNow() + 5000; !condition();) {
    if (realNow() > end) throw new Error(`waited 5 s: ${message}`);
    await step();
  }
}
