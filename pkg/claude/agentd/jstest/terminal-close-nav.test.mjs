// Where the dashboard goes when the last tab under Collab closes (js/terminal-close-nav.js),
// with the router that records it.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

async function page(t, path = '/', { store = new Map(), chat = true } = {}) {
  const harness = await createPreactHarness(t);
  const { document, window } = harness;
  document.body.innerHTML = `<nav>${['groups', ...(chat ? ['chat'] : []), 'terminals', 'usage'].map((name) => `<button data-tab="${name}"></button>`).join('')}</nav>
    <main>${['groups', 'chat', 'terminals', 'usage'].map((name) => `<section id="tab-${name}"></section>`).join('')}</main>`;
  const calls = [];
  let at = path;
  const fakes = {
    location: { origin: 'http://dashboard.test', get pathname() { return at.split('?')[0]; }, get search() { return ''; } },
    history: {
      state: null,
      pushState(state, _title, url) { this.state = state; at = url; calls.push(`push ${url}`); },
      back() { calls.push('back'); },
      replaceState(state, _title, url) { this.state = state; at = url; calls.push(`replace ${url}`); },
    },
    sessionStorage: { getItem: (key) => store.get(key) ?? null, setItem: (key, value) => { store.set(key, value); } },
  };
  for (const [name, value] of Object.entries(fakes)) {
    const before = Object.getOwnPropertyDescriptor(globalThis, name);
    for (const on of [globalThis, window]) Object.defineProperty(on, name, { configurable: true, writable: true, value });
    t.after(() => { if (before) Object.defineProperty(globalThis, name, before); else delete globalThis[name]; });
  }
  const { showTab } = await harness.importDashboardModule('js/page-marks.js');
  for (const button of document.querySelectorAll('nav [data-tab]')) button.addEventListener('click', () => showTab(button.dataset.tab, document));
  const nav = await harness.importDashboardModule('js/terminal-close-nav.js');
  const { initNavHistory } = await harness.importDashboardModule('js/nav-history.js');
  showTab('groups', document);
  initNavHistory();
  nav.setStayOnTerminalsAfterLastClose(false);
  calls.length = 0;
  const { announceOverlay, registerOverlayRoute } = await harness.importDashboardModule('js/overlay-routes.js');
  let overlay = '';
  t.after(registerOverlayRoute('manage', { value: () => overlay, restore: (value) => { overlay = value; } }));
  const setOverlay = (value) => { overlay = value; announceOverlay({ closed: !value, doc: document }); };
  // The browser's step back lands later, when the test says so.
  const land = (url, navIndex) => { at = url; fakes.history.state = { navIndex }; window.dispatchEvent(new window.Event('popstate')); };
  return { calls, store, nav, setOverlay, land, open: (name) => document.querySelector(`nav [data-tab="${name}"]`).click(),
    leave: () => nav.leaveTerminalsAfterLastClose({ documentRef: document }), shown: () => document.querySelector('nav .active').dataset.tab, at: () => at };
}

test('the last close goes to Groups or Chat, whichever was in view last', async (t) => {
  const { open, leave, shown } = await page(t);
  open('terminals');
  assert.equal(leave(), true);
  assert.equal(shown(), 'groups');
  open('chat'); open('usage'); open('terminals');
  leave();
  assert.equal(shown(), 'chat', 'another tab in between does not count');
  open('groups'); open('terminals');
  leave();
  assert.equal(shown(), 'groups');
});

test('it takes the place of the empty tab in the history', async (t) => {
  const { calls, open, leave } = await page(t);
  open('chat'); open('terminals');
  leave();
  assert.deepEqual(calls.filter((call) => call.startsWith('push')), ['push /chat', 'push /terminals']);
  assert.equal(calls.at(-1), 'replace /chat', 'Back leads to where one was before, not to an empty Collab');
  open('usage');
  assert.match(calls.at(-1), /^push \/usage/, 'the next click is an entry again');
});

test('a step back that is under way is waited for', async (t) => {
  const { calls, open, leave, shown, setOverlay, land, at } = await page(t);
  open('chat'); open('terminals');
  setOverlay('profiles');
  setOverlay('');
  assert.equal(calls.at(-1), 'back', 'closing the dialog steps back');
  leave();
  assert.equal(shown(), 'chat');
  land('/terminals', 2);
  assert.equal(at(), '/chat', 'the address is that of the tab in view');
  assert.equal(calls.at(-1), 'push /chat');
});

test('it holds over a reload on a terminal, where the page starts at Groups for a moment', async (t) => {
  const first = await page(t);
  first.open('chat'); first.open('terminals');
  await t.test('after the reload', async (inner) => {
    const { leave, shown } = await page(inner, '/terminals/agt_0123456789abcdef0123456789abcdef', { store: first.store });
    assert.equal(shown(), 'terminals');
    leave();
    assert.equal(shown(), 'chat');
  });
});

test('without the chat it is Groups, and whoever wants to stay stays', async (t) => {
  const { open, leave, shown, nav } = await page(t, '/', { chat: false, store: new Map([['tclaude.dash.last-of-groups-and-chat', 'chat']]) });
  open('terminals');
  leave();
  assert.equal(shown(), 'groups');
  nav.setStayOnTerminalsAfterLastClose(true);
  open('terminals');
  assert.equal(leave(), false);
  assert.equal(shown(), 'terminals');
});
