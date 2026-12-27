// js/animation-clock.js, and the rule that no small animation keeps the page drawing by itself.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { startAnimationClock, TICK_MS } from '../dashboard/js/animation-clock.js';

const css = new URL('../dashboard/', import.meta.url);

// What may run by itself, by the name of its keyframes: at every refresh of the monitor Chrome
// then draws the page anew. Only what is there for moments, or what somebody chose to look at.
// All else that never ends is `infinite paused` in the CSS, and the clock moves it.
const RUN_BY_THEMSELVES = {
  'companion-guide-pulse': 'the ring of a guide that is being followed',
  'companion-mark-blink': 'a mark that somebody just asked to be shown',
  'export-spin': 'a spinner while an export is made or a button is busy',
  'drop-transit-march': 'files on their way after a drop',
  'drop-transit-breathe': 'files on their way after a drop',
  'transfer-wait': 'the end of a transfer',
  'mux-terminal-waiting-spin': 'a terminal that is being opened',
  'phone-steward-pulse': 'the Steward is starting',
  'phone-update-spin': 'an update is running',
};
const MICROPHONE = '.companion-floating .companion-mic.on'; // while one speaks
const A_LOOK = /^(slop|wizard)-/; // the decorations of the wizard and slop looks

test('nothing in the normal look runs for ever by itself', () => {
  const found = new Set();
  for (const file of readdirSync(css).filter((name) => name.endsWith('.css'))) {
    const text = readFileSync(new URL(file, css), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
    for (const [, selector, body] of text.matchAll(/([^{}]*)\{([^{}]*)\}/g)) {
      for (const [, value] of body.matchAll(/(?:^|[;\s])animation(?:-iteration-count)?\s*:\s*([^;]*)/g)) {
        for (const one of value.split(/,(?![^(]*\))/)) {
          if (!/\binfinite\b/.test(one) || /\bpaused\b/.test(one)) continue;
          const name = one.trim().split(/\s+/)[0];
          if (A_LOOK.test(name) || selector.trim() === MICROPHONE) continue;
          assert.ok(RUN_BY_THEMSELVES[name], `${file}: ${selector.trim()} runs "${one.trim()}". Write "infinite paused", then the clock moves it (js/animation-clock.js)`);
          found.add(name);
        }
      }
    }
  }
  assert.deepEqual([...found].sort(), Object.keys(RUN_BY_THEMSELVES).sort(), 'the list has only what there is');
});

test('no script starts an endless animation', () => {
  const js = new URL('js/', css);
  for (const file of readdirSync(js).filter((name) => name.endsWith('.js'))) {
    assert.doesNotMatch(readFileSync(new URL(file, js), 'utf8'), /iterations:\s*(Infinity|Number\.POSITIVE_INFINITY)|repeatCount\s*[=:]\s*["']?indefinite/, file);
  }
});

function setup({ still = false, animations = [] } = {}) {
  const on = { doc: new Map(), still: new Map() };
  const target = (map) => ({ addEventListener: (type, run) => map.set(type, run), removeEventListener: (type) => map.delete(type) });
  const page = { now: 1234, timers: new Map(), frames: [], asked: 0, animations };
  let id = 0;
  const doc = { hidden: false, getAnimations: () => { page.asked += 1; return page.animations; }, ...target(on.doc) };
  const media = { matches: still, ...target(on.still) };
  const win = {
    performance: { now: () => page.now }, matchMedia: () => media,
    setTimeout: (run, ms) => { id += 1; page.timers.set(id, { run, at: page.now + ms }); return id; }, clearTimeout: (which) => page.timers.delete(which),
    requestAnimationFrame: (run) => { page.frames.push(run); return page.frames.length; }, cancelAnimationFrame: () => { page.frames = []; },
  };
  const next = () => { const [[which, { run, at }]] = page.timers; page.timers.delete(which); page.now = at; run(); };
  // The browser says that some began, then calls what waits for the frame.
  const begin = (count = 1) => {
    for (let i = 0; i < count; i += 1) on.doc.get('animationstart')();
    for (const run of page.frames.splice(0)) run();
  };
  return { page, doc, media, on, next, begin, stop: startAnimationClock({ doc, win }) };
}
const animation = (playState = 'paused', iterations = Infinity) => ({ playState, currentTime: 0, effect: { getComputedTiming: () => ({ iterations }) } });

test('all are put on to the same moment, ten times a second', () => {
  const [a, b, running, once] = [animation(), animation(), animation('running'), animation('paused', 1)];
  const { page, next, stop, on, begin } = setup({ animations: [a, b, running, once] });
  assert.deepEqual([a, b, running, once].map((one) => one.currentTime), [1200, 1200, 0, 0]);
  next();
  assert.deepEqual([page.now, a.currentTime, b.currentTime, page.timers.size], [1300, 1300, 1300, 1]);
  // One that comes between two ticks is at once where the others are.
  page.now = 1350;
  const late = animation();
  page.animations.push(late);
  begin();
  assert.deepEqual([late.currentTime, a.currentTime, page.timers.size], [1300, 1300, 1]);
  next();
  assert.deepEqual([page.now, late.currentTime, a.currentTime], [1400, 1400, 1400]);
  assert.equal(1000 / TICK_MS, 10);
  stop();
  assert.deepEqual([page.timers.size, on.doc.size, on.still.size], [0, 0, 0]);
});

test('the emoji bots are put on three times as often, and the others not more for it', () => {
  const [bot, tab] = [{ ...animation(), animationName: 'actbot-dance' }, animation()];
  let sets = 0;
  Object.defineProperty(tab, 'currentTime', { get: () => sets * 0 + tab.at, set: (at) => { sets += 1; tab.at = at; } });
  const { page, next } = setup({ animations: [bot, tab] });
  const seen = [];
  for (let i = 0; i < 6; i += 1) { seen.push([Math.round(bot.currentTime), tab.at]); next(); }
  assert.deepEqual(seen, [[1233, 1200], [1267, 1200], [1300, 1300], [1333, 1300], [1367, 1300], [1400, 1400]]);
  assert.equal(sets, 3);
  // One that went is left alone: to set its time would bring it back.
  bot.playState = 'idle';
  const last = bot.currentTime;
  page.animations = [tab];
  next();
  assert.equal(bot.currentTime, last);
  next();
  const before = page.now;
  next();
  assert.equal(Math.round(page.now - before), TICK_MS, 'without a bot the slow rate is enough');
});

test('many that begin in one frame are looked up once, and not again at each tick', () => {
  const { page, next, begin } = setup({ animations: [animation()] });
  page.animations = Array.from({ length: 300 }, () => animation());
  page.asked = 0;
  begin(300);
  next();
  next();
  assert.equal(page.asked, 1);
  assert.ok(page.animations.every((one) => one.currentTime === 1400));
});

test('a timer that comes a little early still does its tick', () => {
  const one = animation();
  const { page } = setup({ animations: [one] });
  const [[which, { run, at }]] = page.timers;
  page.timers.delete(which);
  page.now = at - 0.8;
  run();
  assert.equal(one.currentTime, 1300);
  assert.ok([...page.timers.values()][0].at > 1399);
});

test('the clock rests while nothing moves, nobody sees it, or less motion is asked for', () => {
  const { page, doc, media, on, next, begin } = setup();
  assert.equal(page.timers.size, 0, 'nothing to move');
  const one = animation();
  page.animations = [one];
  begin();
  assert.equal(page.timers.size, 1);
  doc.hidden = true;
  next();
  assert.equal(page.timers.size, 0, 'hidden');
  doc.hidden = false;
  on.doc.get('visibilitychange')();
  assert.equal(page.timers.size, 1);
  media.matches = true;
  on.still.get('change')();
  assert.equal(page.timers.size, 0, 'less motion');
  media.matches = false;
  on.still.get('change')();
  one.playState = 'idle';
  page.animations = [];
  next();
  assert.equal(page.timers.size, 0, 'the last one went');
  assert.equal(setup({ still: true, animations: [animation()] }).page.timers.size, 0);
});

test('a page without the browser’s part for it stays as it is', () => {
  assert.doesNotThrow(() => startAnimationClock({ doc: {}, win: {} })());
});
