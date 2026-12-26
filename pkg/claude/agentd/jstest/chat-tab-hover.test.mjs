import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

// The timers are the test's: tick(ms) lets the time go on.
async function setup(t) {
  const harness = await createPreactHarness(t);
  const { useHoverCard, restsOn } = await harness.importDashboardModule('js/chat-tab-hover.js');
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let cards;
  const Probe = () => { cards = useHoverCard(600); return harness.html`<i class="a"></i><i class="b"></i><p>${cards.card?.name || ''}</p>`; };
  const view = await harness.mount(harness.html`<${Probe} />`);
  const [a, b] = ['.a', '.b'].map((one) => view.container.querySelector(one));
  const act = (run) => harness.act(run);
  return { harness, restsOn, a, b, act, tick: (ms) => act(() => t.mock.timers.tick(ms)), shown: () => view.container.querySelector('p').textContent, get cards() { return cards; } };
}

test('a card comes when the pointer has rested, and goes when it has left both', async (t) => {
  const s = await setup(t);
  const rest = (from, name) => s.act(() => s.cards.rest(from, name, () => ({ name })));
  await rest(s.a, 'ann'); await s.tick(599);
  await rest(s.a, 'ann'); // moving on it does not begin anew
  assert.equal(s.shown(), '');
  await s.tick(1);
  assert.equal(s.shown(), 'ann');
  await s.act(() => s.cards.leave());
  await s.act(() => s.cards.hold.onMouseEnter()); await s.tick(5000);
  assert.equal(s.shown(), 'ann', 'the pointer is on the card');
  await s.act(() => s.cards.hold.onMouseLeave()); await s.tick(5000);
  assert.equal(s.shown(), '');
  await rest(s.a, 'ann'); await s.act(() => s.cards.leave()); await s.tick(5000);
  assert.equal(s.shown(), '', 'it left before the time');
});

test('the same one’s name keeps the card; another’s takes its place', async (t) => {
  const s = await setup(t);
  const rest = (from, name) => s.act(() => s.cards.rest(from, name, () => ({ name })));
  await rest(s.a, 'ann'); await s.tick(600);
  const { n } = s.cards.card;
  await s.act(() => s.cards.leave()); await rest(s.b, 'ann'); await s.tick(5000);
  assert.equal(s.cards.card.n, n);
  await s.act(() => s.cards.leave()); await rest(s.a, 'bob'); await s.tick(600);
  assert.equal(s.shown(), 'bob');
});

test('a press, a page that scrolls and a key end the wait', async (t) => {
  const s = await setup(t);
  for (const what of ['pointerdown', 'scroll', 'keydown']) {
    await s.act(() => s.cards.rest(s.a, 'ann', () => ({ name: 'ann' })));
    await s.act(() => globalThis.document.dispatchEvent(new s.harness.window.Event(what)));
    await s.tick(5000);
    assert.equal(s.shown(), '', what);
  }
  assert.equal(s.restsOn({ pointerType: 'mouse', buttons: 0 }), true);
  assert.equal(s.restsOn({ pointerType: 'mouse', buttons: 1 }), false, 'text is being marked');
  assert.equal(s.restsOn({ pointerType: 'touch', buttons: 0 }), false);
});

test('one that was closed or pressed does not come back until the pointer has left', async (t) => {
  const s = await setup(t);
  s.a.matches = (what) => what === ':hover'; // the pointer stays on it
  const rest = () => s.act(() => s.cards.rest(s.a, 'ann', () => ({ name: 'ann' })));
  await rest(); await s.tick(600);
  await s.act(() => s.cards.close()); await rest(); await s.tick(5000);
  assert.equal(s.shown(), '');
  await s.act(() => s.cards.leave()); await rest();
  await s.act(() => s.harness.document.dispatchEvent(new s.harness.window.Event('pointerdown')));
  await s.act(() => s.cards.close()); // the click after the press
  await rest(); await s.tick(5000);
  assert.equal(s.shown(), '');
  await s.act(() => s.cards.leave()); await rest(); await s.tick(600);
  assert.equal(s.shown(), 'ann');
});

test('by keyboard it comes though the page scrolls to it', async (t) => {
  const s = await setup(t);
  await s.act(() => s.cards.focus(s.a, 'ann', () => ({ name: 'ann' })));
  await s.act(() => s.harness.document.dispatchEvent(new s.harness.window.Event('scroll')));
  await s.tick(600);
  assert.equal(s.shown(), 'ann');
});

test('one that was opened or pressed stays, whatever the pointer does', async (t) => {
  const s = await setup(t);
  await s.act(() => s.cards.open(s.a, 'ann', { name: 'ann' }));
  await s.act(() => s.cards.leave());
  await s.act(() => s.cards.rest(s.b, 'bob', () => ({ name: 'bob' }))); await s.tick(5000);
  assert.equal(s.shown(), 'ann');
  await s.act(() => s.cards.close());
  await s.act(() => s.cards.rest(s.b, 'bob', () => ({ name: 'bob' }))); await s.tick(600);
  await s.act(() => s.cards.pin()); await s.act(() => s.cards.leave()); await s.tick(5000);
  assert.equal(s.shown(), 'bob');
});
