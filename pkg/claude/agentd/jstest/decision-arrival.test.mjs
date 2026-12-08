// A decision that arrives while the dashboard is open: a toast that never
// takes the keyboard, a ringing chip, the title mark, and /?decide=ID.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';
import { A, S, memoryPrefs, snapshotWith, setup } from './companion-helpers.mjs';

const ask = (id, extra = {}) => ({ id, from_agent: A, subject: `Ship ${id}?`, options: ['Yes', 'No'], ...extra });

async function settle(harness) {
  await harness.act(async () => { await new Promise((r) => setTimeout(r, 0)); });
}

// until polls a condition, as the toast leaves on its own clock.
async function until(harness, check, what, ms = 3000) {
  const end = Date.now() + ms;
  while (!check()) {
    if (Date.now() > end) assert.fail(`timed out waiting for ${what}`);
    await harness.act(async () => { await new Promise((r) => setTimeout(r, 20)); });
  }
}

test('the toast\'s words, the title mark and the address\'s decision', async (t) => {
  const harness = await createPreactHarness(t);
  const { arrivalText, titled } = await harness.importDashboardModule('js/decision-arrival.js');
  const { decideLinkID } = await harness.importDashboardModule('js/decide-link.js');
  const asker = () => 'designer';
  assert.deepEqual(arrivalText([ask(1, { attachments: [{ id: 1, previewable: true }, { id: 2, filename: 'x.diff' }] })], asker),
    { title: 'Ship 1?', sub: 'designer asks · 2 options · 1 image · 1 file' });
  assert.equal(arrivalText([ask(1), ask(2)], asker).title, '2 decisions waiting');
  assert.match(arrivalText([ask(1), ask(2)], asker).sub, /Latest: designer asks “Ship 2\?”/);
  assert.equal(titled('tclaude', 2), '◆ 2 · tclaude');
  assert.equal(titled('◆ 2 · tclaude', 3), '◆ 3 · tclaude', 'the mark is replaced, not stacked');
  assert.equal(titled('◆ 3 · tclaude', 0), 'tclaude');
  assert.equal(decideLinkID({ location: { search: '?decide=42' } }), 42);
  assert.equal(decideLinkID({ location: { search: '?decide=x' } }), 0);
  assert.equal(decideLinkID({ location: { search: '' } }), 0);
});

test('a decision arriving shows a toast without taking the keyboard, rings the chip and marks the title; Answer opens it', async (t) => {
  const prefs = memoryPrefs({ 'tclaude.dash.companion.tabs': JSON.stringify([S]) });
  const { view, harness, snap } = await setup(t, { prefs, snapshot: { ...snapshotWith({ steward: true }), messages: [ask(5)] } });
  const doc = harness.document;
  doc.title = 'tclaude';
  await settle(harness);
  assert.equal(view.container.querySelector('.decision-toast'), null, 'what was waiting when the page opened is no news');
  const chip = () => view.container.querySelector('[data-decide-chip]');
  assert.ok(!chip().classList.contains('ringing'));

  const typing = doc.createElement('textarea');
  doc.body.append(typing);
  typing.focus();
  await harness.act(async () => { snap.value = { ...snap.value, messages: [ask(5), ask(6, { subject: 'Which layout?' })] }; });
  await settle(harness);
  const toast = view.container.querySelector('.decision-toast');
  assert.ok(toast, 'the toast slides in');
  assert.match(toast.textContent, /Which layout\?/);
  assert.match(toast.textContent, /alpha asks · 2 options/);
  assert.equal(toast.getAttribute('role'), 'status');
  assert.equal(doc.activeElement, typing, 'the keyboard stays where the operator was typing');
  assert.ok(chip().classList.contains('ringing'), 'the chip rings');
  assert.equal(doc.title, '◆ 2 · tclaude');

  await harness.act(() => harness.getByRole(toast, 'button', { name: 'Answer' }).click());
  const dialog = doc.querySelector('#decision-form-modal');
  assert.ok(dialog, 'Answer opens its form');
  assert.match(dialog.textContent, /Which layout\?/);
  assert.equal(view.container.querySelector('.decision-toast'), null, 'and the toast is done');
  assert.ok(!chip().classList.contains('ringing'), 'nothing is unseen');
  typing.remove();
});

test('Later sends the toast off and the chip keeps ringing until the queue is opened; several arrivals share one toast', async (t) => {
  const prefs = memoryPrefs({ 'tclaude.dash.companion.tabs': JSON.stringify([S]) });
  const { view, harness, snap } = await setup(t, { prefs, snapshot: snapshotWith({ steward: true }) });
  await settle(harness);
  await harness.act(async () => { snap.value = { ...snap.value, messages: [ask(7)] }; });
  await settle(harness);
  await harness.act(async () => { snap.value = { ...snap.value, messages: [ask(7), ask(8)] }; });
  await settle(harness);
  const toasts = view.container.querySelectorAll('.decision-toast');
  assert.equal(toasts.length, 1, 'one toast');
  assert.match(toasts[0].textContent, /2 decisions waiting/);
  await harness.act(() => harness.getByRole(toasts[0], 'button', { name: 'Later' }).click());
  assert.ok(toasts[0].classList.contains('leaving') || toasts[0].classList.contains('fading'), 'it leaves for the chip');
  await until(harness, () => !view.container.querySelector('.decision-toast'), 'the toast to go');
  const chip = view.container.querySelector('[data-decide-chip]');
  assert.ok(chip.classList.contains('ringing'), 'the chip still rings');
  await harness.act(() => chip.click());
  assert.ok(!view.container.querySelector('[data-decide-chip]')?.classList.contains('ringing'), 'opened: it stops');
});

test('/?decide=ID opens that decision\'s form once, and leaves the address', async (t) => {
  const harness = await createPreactHarness(t);
  // The test DOM has no browsing context: an address and a history to read
  // and replace it, installed for this test.
  let href = 'http://dash.test/?decide=9&tab=groups';
  const location = { get href() { return href; }, get search() { return new URL(href).search; } };
  const history = { state: null, replaceState: (_state, _title, url) => { href = new URL(url, href).href; } };
  for (const [name, value] of [['location', location], ['history', history]]) {
    const previous = Object.getOwnPropertyDescriptor(harness.window, name);
    Object.defineProperty(harness.window, name, { configurable: true, value });
    t.after(() => { if (previous) Object.defineProperty(harness.window, name, previous); else delete harness.window[name]; });
  }
  const prefs = memoryPrefs({ 'tclaude.dash.companion.tabs': JSON.stringify([S]) });
  const notes = [];
  await setup(t, { reloading: { harness, view: { unmount: async () => {} } }, prefs, snapshot: { ...snapshotWith({ steward: true }), messages: [ask(9, { subject: 'Merge now?' })] }, notify: (text) => notes.push(text) });
  const dialog = harness.document.querySelector('#decision-form-modal');
  assert.ok(dialog, 'the form opens');
  assert.match(dialog.textContent, /Merge now\?/);
  assert.equal(harness.window.location.search, '?tab=groups', 'the link is used up');
});

test('the link captured at start-up survives the router\'s rewrite of the address', async (t) => {
  const harness = await createPreactHarness(t);
  const link = await harness.importDashboardModule('js/decide-link.js');
  let href = 'http://dash.test/?decide=12';
  const win = {
    location: { get href() { return href; }, get search() { return new URL(href).search; } },
    history: { state: null, replaceState: (_s, _t, url) => { href = new URL(url, href).href; } },
  };
  link.captureDecideLink(win);
  href = 'http://dash.test/'; // initNavHistory's canonical rewrite drops ?decide
  assert.equal(link.takeDecideLink(win), 12, 'the decision is still known');
  assert.equal(link.takeDecideLink(win), 0, 'once');
});

test('a phone opened on a decision\'s link starts on Now, where its sheet opens', async (t) => {
  const harness = await createPreactHarness(t);
  const { landsOnNow } = await harness.importDashboardModule('js/phone-shell-island.js');
  assert.equal(landsOnNow({ pathname: '/', search: '?decide=12' }), true);
  assert.equal(landsOnNow({ pathname: '/', search: '?decide=12&tab=groups' }), false, 'another deep link still wins');
});

test('the title mark comes back when something else sets the title', async (t) => {
  const prefs = memoryPrefs({ 'tclaude.dash.companion.tabs': JSON.stringify([S]) });
  const { harness } = await setup(t, { prefs, snapshot: { ...snapshotWith({ steward: true }), messages: [ask(5)] } });
  const doc = harness.document;
  if (typeof harness.window.MutationObserver !== 'function' || !doc.querySelector('title')) { t.skip('no MutationObserver or <title> in the test DOM'); return; }
  doc.title = 'tclaude (wizard)';
  await until(harness, () => doc.title === '◆ 1 · tclaude (wizard)', 'the mark to come back');
});
