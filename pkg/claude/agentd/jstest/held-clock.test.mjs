import test from 'node:test';
import assert from 'node:assert/strict';
import { holdClock, pass } from './held-clock.mjs';

test('long timers run when the test lets the time pass, in order, and what they begin is through', async (t) => {
  const clock = holdClock(t);
  const seen = [];
  const from = Date.now();
  const tick = () => new Promise((done) => { setTimeout(done, 0); });
  setTimeout(async () => { await tick(); await tick(); seen.push(`b ${Date.now() - from >= 300}`); }, 300);
  setTimeout((what) => { seen.push(what); setTimeout(() => seen.push('from a'), 100); }, 100, 'a');
  const gone = setTimeout(() => seen.push('never'), 50);
  clearTimeout(gone);
  await pass(299);
  assert.deepEqual(seen, ['a', 'from a']);
  await pass(1);
  assert.deepEqual(seen, ['a', 'from a', 'b true']);
  assert.equal(clock.waiting(), 0);
});

test('an interval repeats until it is cleared', async (t) => {
  holdClock(t);
  let ticks = 0;
  const every = setInterval(() => { ticks += 1; if (ticks === 3) clearInterval(every); }, 1000);
  await pass(2000);
  assert.equal(ticks, 2);
  await pass(5000);
  assert.equal(ticks, 3);
});

test('time that a timer lets pass itself counts once', async (t) => {
  holdClock(t);
  const from = Date.now();
  setTimeout(() => pass(1000), 100);
  await pass(400);
  assert.ok(Date.now() - from >= 1000);
});

test('after the test the clock is the real one', async () => {
  assert.throws(() => pass(1), /hold the clock/);
  assert.ok(await new Promise((done) => { setTimeout(() => done(true), 45); }));
});
