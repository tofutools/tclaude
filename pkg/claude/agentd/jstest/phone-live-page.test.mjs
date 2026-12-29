// js/phone-live-page.js and phone-live-pages-model.js: an agent's live page on
// a phone, listed where the agent is and opened full screen in the desktop's
// sandboxed frame, sized to the visual viewport.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const SPELL = 'agt_00000000000000000000000000000001';
const WEB = 'agt_00000000000000000000000000000002';
const T1 = 'a'.repeat(32);
const T2 = 'b'.repeat(32);

// A remote dashboard's snapshot (pages.go livePagesSnapshotFor): no origin,
// a /p/<token>/ path; one page let load other hosts, which has none.
const SNAPSHOT = {
  groups: [
    { name: 'tclaude', members: [{ agent_id: SPELL, conv_id: 'c1', title: 'spellbot', online: true, harness: 'claude' }] },
    { name: 'frontend', members: [{ agent_id: WEB, conv_id: 'c2', title: 'webui', online: true }] },
  ],
  live_pages: [
    { id: 'pg_0000000000000001', name: 'login', title: 'Login form v2', owner: WEB, target: ':5173/login', kind: 'dev', origin: '', url: `/p/${T2}/login`,
      rev: 1, shown_at: '2026-12-10T08:00:00Z', group: 'frontend', group_id: 2 },
    { id: 'pg_0000000000000002', name: 'spell', title: 'Spell-check test', owner: SPELL, target: 'docs/spell', kind: 'static', origin: '', url: `/p/${T1}/`,
      rev: 1, shown_at: '2026-12-10T10:00:00Z' },
    { id: 'pg_0000000000000003', name: 'wide', title: 'Wide page', owner: SPELL, target: ':3000', kind: 'dev', origin: '', url: '',
      rev: 1, shown_at: '2026-12-10T09:00:00Z' },
  ],
};

test('rows: newest first, narrowed to an agent or a group, unseen marked, and a page with no remote address is not openable', async (t) => {
  const harness = await createPreactHarness(t);
  const { phonePageRows, pageRowLine, ago } = await harness.importDashboardModule('js/phone-live-pages-model.js');
  const rows = phonePageRows(SNAPSHOT, { unseen: new Set(['pg_0000000000000002']) });
  assert.deepEqual(rows.map((r) => [r.label, r.sender.name, r.unseen, r.openable]), [
    ['Spell-check test', 'spellbot', true, true],
    ['Wide page', 'spellbot', false, false],
    ['Login form v2', 'webui', false, true],
  ]);
  assert.deepEqual(phonePageRows(SNAPSHOT, { only: { agent: WEB } }).map((r) => r.id), ['pg_0000000000000001']);
  assert.deepEqual(phonePageRows(SNAPSHOT, { only: { group: 'frontend' } }).map((r) => r.id), ['pg_0000000000000001']);
  assert.deepEqual(phonePageRows({ groups: [] }), []);
  assert.deepEqual(phonePageRows(SNAPSHOT, { only: { agent: '' } }), [], 'a row with no agent id lists none, not all');
  const now = Date.parse('2026-12-10T12:00:00Z');
  assert.equal(pageRowLine(rows[2], now), 'webui · frontend · 4h');
  assert.equal(ago(now - 10_000, now), 'just now');
  // A loopback origin a remote dashboard could not load never reaches a frame.
  const loopback = phonePageRows({ live_pages: [{ ...SNAPSHOT.live_pages[1], origin: 'http://evil.example', url: 'http://evil.example/' }] });
  assert.equal(loopback[0].openable, false);
});

test('the viewer box follows the visual viewport, and steps aside while pinch-zoomed', async (t) => {
  const harness = await createPreactHarness(t);
  const { viewerBox } = await harness.importDashboardModule('js/phone-live-pages-model.js');
  assert.equal(viewerBox({}), null);
  assert.deepEqual(viewerBox({ visualViewport: { height: 812.4, offsetTop: 0, scale: 1 } }), { top: 0, height: 812 });
  assert.deepEqual(viewerBox({ visualViewport: { height: 420, offsetTop: 96, scale: 1 } }), { top: 96, height: 420 });
  assert.equal(viewerBox({ visualViewport: { height: 300, offsetTop: 0, scale: 2 } }), null);
});

// fakeViewport is a visual viewport whose size a test sets, firing resize.
function fakeViewport(height) {
  const listeners = new Set();
  return {
    height, offsetTop: 0, scale: 1,
    addEventListener: (type, fn) => { if (type === 'resize') listeners.add(fn); },
    removeEventListener: (type, fn) => { listeners.delete(fn); },
    resize(next) { this.height = next; for (const fn of listeners) fn(); },
  };
}

async function setup(t, snapshot = SNAPSHOT) {
  const harness = await createPreactHarness(t);
  const [live, place, sheet] = await Promise.all([
    harness.importDashboardModule('js/phone-live-page.js'),
    harness.importDashboardModule('js/page-place.js'),
    harness.importDashboardModule('js/phone-sheet.js'),
  ]);
  const { signal } = harness.signals;
  const snap = signal(snapshot);
  const view = fakeViewport(700);
  Object.defineProperty(harness.window, 'visualViewport', { configurable: true, value: view });
  // The live socket dials this window's host.
  const hadLocation = Object.getOwnPropertyDescriptor(harness.window, 'location');
  Object.defineProperty(harness.window, 'location', { configurable: true, value: { protocol: 'https:', host: 'phone.test' } });
  t.after(() => {
    delete harness.window.visualViewport;
    if (hadLocation) Object.defineProperty(harness.window, 'location', hadLocation); else delete harness.window.location;
  });
  const sockets = [];
  function WebSocketCtor(url) { sockets.push(url); this.readyState = 0; this.close = () => {}; }
  const calls = [];
  const fetchImpl = async (url, init) => {
    // The daemon's mark on a page's own address (page-whole.js).
    if (init?.method === 'HEAD') return { ok: true, status: 200, headers: new Headers({ 'X-Tclaude-Page': '1' }) };
    calls.push(['fetch', url, init?.method]);
    return { ok: true, status: 204 };
  };
  const stopOpener = live.installPhonePageOpener();
  t.after(() => { stopOpener(); live.closePhoneLivePage(); sheet.closePhoneSheet(); });
  const mounted = await harness.mount(harness.html`<div>
    <${live.PhonePagesSection} value=${snap.value} />
    <${live.PhoneLivePage} snapshot=${snap} notify=${(...a) => calls.push(['notify', ...a])} fetchImpl=${fetchImpl}
      openTerminal=${(sender) => calls.push(['terminal', sender.agent])} win=${harness.window} WebSocketCtor=${WebSocketCtor} />
    <${sheet.PhoneSheetHost} /></div>`);
  const tap = (element) => harness.act(() => element.click());
  return { harness, live, place, root: mounted.container, snap, view, sockets, calls, tap };
}

test('Pages lists the open pages; a tap opens the page full screen in the sandboxed frame at its remote address', async (t) => {
  const { harness, root, live, sockets, tap } = await setup(t);
  const section = harness.getByRole(root, 'group', { name: 'Pages' });
  assert.match(section.textContent, /Pages · 3/);
  assert.equal(root.querySelector('.phone-live-page'), null, 'no viewer before a tap');
  await tap(harness.getByRole(section, 'button', { name: /^Page Spell-check test, spellbot/ }));
  assert.equal(live.phoneLivePage.value, 'pg_0000000000000002');
  const viewer = harness.getByRole(root, 'dialog', { name: 'Page Spell-check test' });
  for (let i = 0; i < 50 && !viewer.querySelector('iframe'); i++) await harness.act(() => new Promise((r) => { setTimeout(r, 5); }));
  const frame = viewer.querySelector('iframe');
  // The desktop's boundary, unchanged: no same-origin, pop-ups, top
  // navigation or downloads, no permissions, no referrer.
  assert.equal(frame.getAttribute('sandbox'), 'allow-scripts allow-forms allow-modals');
  assert.equal(frame.getAttribute('src'), `/p/${T1}/`);
  assert.equal(frame.getAttribute('allow'), '');
  assert.equal(frame.getAttribute('referrerpolicy'), 'no-referrer');
  assert.match(viewer.textContent, /from\s*spellbot/);
  assert.ok(sockets.includes('wss://phone.test/api/pages/pg_0000000000000002/live'), 'the viewer holds the page\'s live socket for reloads');
  await tap(harness.getByRole(viewer, 'button', { name: 'Back' }));
  assert.equal(live.phoneLivePage.value, null);
  assert.equal(root.querySelector('.phone-live-page'), null);
});

test('the viewer sizes itself to the visual viewport, so the keyboard shrinks the frame instead of covering it', async (t) => {
  const { harness, root, live, view } = await setup(t);
  await harness.act(() => live.openPhoneLivePage('pg_0000000000000002'));
  const viewer = root.querySelector('.phone-live-page');
  assert.match(viewer.getAttribute('style'), /top:\s*0px;\s*height:\s*700px/);
  await harness.act(() => view.resize(380));
  assert.match(root.querySelector('.phone-live-page').getAttribute('style'), /height:\s*380px/);
});

test('a page the remote stage does not serve says so instead of framing anything; a closed one says it closed', async (t) => {
  const { harness, root, live, snap } = await setup(t);
  await harness.act(() => live.openPhoneLivePage('pg_0000000000000003'));
  const viewer = root.querySelector('.phone-live-page');
  assert.equal(viewer.querySelector('iframe'), null);
  assert.match(viewer.textContent, /no address on this connection: open it on the desktop dashboard/);
  await harness.act(() => { snap.value = { ...SNAPSHOT, live_pages: [] }; });
  assert.match(root.querySelector('.phone-live-page').textContent, /This page has closed/);
});

test('the arrival toast\'s Open (revealPage) opens the phone viewer, and marks the page seen', async (t) => {
  const { harness, live, place } = await setup(t);
  place.unseenPages.value = new Set(['pg_0000000000000001']);
  await harness.act(() => place.revealPage('pg_0000000000000001', 'Login form v2'));
  assert.equal(live.phoneLivePage.value, 'pg_0000000000000001');
  assert.equal(place.unseenPages.value.has('pg_0000000000000001'), false);
});

test('the toast\'s Open asks a sheet holding a draft before taking the screen, and leaves a dialog be', async (t) => {
  const { harness, live, place } = await setup(t);
  const [sheet, layers] = await Promise.all([harness.importDashboardModule('js/phone-sheet.js'), harness.importDashboardModule('js/back-layers.js')]);
  let asked = 0;
  let keep = true;
  function Draft() {
    sheet.useSheetGuard(() => { asked += 1; return keep; });
    return harness.html`<textarea>half a message</textarea>`;
  }
  await harness.act(() => sheet.openPhoneSheet({ label: 'Message', Body: Draft }));
  await harness.act(() => place.revealPage('pg_0000000000000001', 'Login form v2'));
  assert.equal(asked, 1, 'the draft was asked about');
  assert.equal(live.phoneLivePage.value, null, 'the page waits while the draft is kept');
  assert.ok(sheet.phoneSheet.value, 'the draft sheet stays');
  keep = false;
  await harness.act(() => place.revealPage('pg_0000000000000001', 'Login form v2'));
  assert.equal(sheet.phoneSheet.value, null);
  assert.equal(live.phoneLivePage.value, 'pg_0000000000000001');
  await harness.act(() => live.closePhoneLivePage());

  const stop = layers.registerBackLayer({ close: () => true });
  t.after(stop);
  await harness.act(() => place.revealPage('pg_0000000000000001', 'Login form v2'));
  assert.equal(live.phoneLivePage.value, null, 'a dialog keeps the screen');
});

test('⋯ opens the page\'s sheet: its sandbox rules, the agent\'s terminal, and Close page, which closes it on the daemon', async (t) => {
  const { harness, root, live, calls, tap } = await setup(t);
  await harness.act(() => live.openPhoneLivePage('pg_0000000000000002'));
  await tap(harness.getByRole(root, 'button', { name: 'More' }));
  const sheet = root.querySelector('.phone-page-info');
  assert.match(sheet.textContent, /No dashboard cookies, storage or API reach it/);
  await tap(sheet.querySelector('[data-act="close"]'));
  await harness.act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
  assert.deepEqual(calls.find((c) => c[0] === 'fetch'), ['fetch', '/api/pages/pg_0000000000000002', 'DELETE']);
  assert.equal(live.phoneLivePage.value, null);

  await harness.act(() => live.openPhoneLivePage('pg_0000000000000002'));
  await tap(harness.getByRole(root, 'button', { name: 'More' }));
  await tap(root.querySelector('.phone-page-info [data-act="terminal"]'));
  assert.deepEqual(calls.at(-1), ['terminal', SPELL]);
  assert.equal(live.phoneLivePage.value, null, 'the terminal takes the viewer\'s place');
});
