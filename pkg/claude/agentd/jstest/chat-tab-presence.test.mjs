// js/chat-tab-presence.js: whether the operator is at the page, with a clock and a window of
// the test's own.
import test from 'node:test';
import assert from 'node:assert/strict';
import { AWAY_MS, createPresence } from '../dashboard/js/chat-tab-presence.js';

function setup(t, { type = 'navigate' } = {}) {
  const win = Object.assign(new EventTarget(), { performance: { getEntriesByType: () => [{ type }] } });
  const doc = Object.assign(new EventTarget(), { visibilityState: 'visible', focus: true, hasFocus: () => doc.focus });
  const at = { time: 0, back: 0 };
  const presence = createPresence({ doc, win, now: () => at.time, onBack: () => { at.back += 1; } });
  t.after(presence.stop);
  const send = (name, extra = {}) => win.dispatchEvent(Object.assign(new Event(name), extra));
  let x = 0;
  const move = () => send('pointermove', { screenX: x += 1, screenY: 1 });
  return { doc, at, presence, send, move, focus: (on) => { doc.focus = on; send(on ? 'focus' : 'blur'); },
    show: (on) => { doc.visibilityState = on ? 'visible' : 'hidden'; doc.dispatchEvent(new Event('visibilitychange')); } };
}

test('a page is left a minute after the last sign of somebody, and any sign brings them back once', (t) => {
  const { at, presence, send, move } = setup(t);
  assert.ok(presence.here(), 'it was just opened');
  at.time += AWAY_MS - 1;
  send('keydown');
  at.time += AWAY_MS - 1;
  assert.deepEqual([presence.here(), at.back], [true, 0]);
  for (const sign of [() => send('wheel'), () => send('touchstart'), () => send('keydown'), () => send('pointerdown'), () => { move(); move(); }]) {
    at.time += AWAY_MS;
    at.back = 0;
    assert.ok(!presence.here());
    sign();
    assert.deepEqual([presence.here(), at.back], [true, 1]);
  }
});

test('a mouse that lies still says nothing, whatever moves under it', (t) => {
  const { at, presence, send } = setup(t);
  at.time += AWAY_MS;
  for (let i = 0; i < 3; i += 1) send('pointermove', { screenX: 5, screenY: 5 });
  assert.ok(!presence.here());
  send('pointermove', { screenX: 6, screenY: 5 });
  assert.ok(presence.here());
});

test('a window without the focus is not read, though the mouse moves over it', (t) => {
  const { at, presence, focus, move } = setup(t);
  focus(false);
  assert.ok(!presence.here());
  move(); move();
  assert.deepEqual([presence.here(), at.back], [false, 0]);
  focus(true);
  assert.deepEqual([presence.here(), at.back], [true, 1], 'back within the minute');
  focus(false);
  at.time += AWAY_MS;
  focus(true);
  assert.ok(!presence.here(), 'the focus alone can come by itself');
  move();
  assert.deepEqual([presence.here(), at.back], [true, 2]);
});

test('whoever shows a hidden page again is there, and a page that loaded itself again has nobody', (t) => {
  const { at, presence, show } = setup(t);
  show(false);
  assert.ok(!presence.here());
  at.time += AWAY_MS * 9;
  show(true);
  assert.deepEqual([presence.here(), at.back], [true, 1]);
  assert.ok(!setup(t, { type: 'reload' }).presence.here());
});
