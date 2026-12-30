// js/page-whole.js: a remote page's way into its frame. Behind a proxy that
// demands a login the frame's own address answers with that login, so a page
// of files comes in one piece, and a dev server's page says why it cannot.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const T = 'a'.repeat(32);
const ID = 'pg_0000000000000001';
const page = (over = {}) => ({ id: ID, name: 'site', title: 'Site', owner: 'agt_1', target: 'site', kind: 'static', origin: '', url: `/p/${T}/`, rev: 1, ...over });
const json = (status, body) => ({ ok: status < 300, status, type: 'basic', headers: new Headers(), json: async () => body });
const login = { ok: false, status: 0, type: 'opaqueredirect', headers: new Headers(), json: async () => { throw new Error('no body'); } };
const marked = { ok: true, status: 200, type: 'basic', headers: new Headers({ 'X-Tclaude-Page': '1' }) };

// setup mounts the page's view; answer(url, init) plays the network.
async function setup(t, answer, over) {
  const harness = await createPreactHarness(t);
  const view = await harness.importDashboardModule('js/page-view.js');
  const { signal } = harness.signals;
  const hadLocation = Object.getOwnPropertyDescriptor(harness.window, 'location');
  Object.defineProperty(harness.window, 'location', { configurable: true, value: { protocol: 'https:', host: 'dash.test' } });
  t.after(() => { if (hadLocation) Object.defineProperty(harness.window, 'location', hadLocation); else delete harness.window.location; });
  const calls = [];
  const sockets = [];
  function WebSocketCtor() { sockets.push(this); this.readyState = 1; this.sent = []; this.send = (m) => this.sent.push(JSON.parse(m)); this.close = () => {}; }
  const fetchImpl = async (url, init) => { calls.push({ url, ...init }); return answer(url, init); };
  const { container: root } = await harness.mount(harness.html`<${view.PageView} pageId=${ID} snapshot=${signal({ groups: [], live_pages: [page(over)] })}
    fetchImpl=${fetchImpl} win=${harness.window} WebSocketCtor=${WebSocketCtor} />`);
  const until = async (what, fn) => {
    for (let i = 0; i < 200; i++) {
      const got = fn();
      if (got) return got;
      await harness.act(() => new Promise((r) => { setTimeout(r, 5); }));
    }
    assert.fail(`timed out waiting for ${what}: ${root.textContent}`);
  };
  // say posts a message as the frame's window (or another) would.
  const say = (source, data) => harness.act(() => {
    const event = new harness.window.Event('message');
    Object.assign(event, { source, data: { type: 'tclaude-probe', v: 1, ...data } });
    harness.window.dispatchEvent(event);
  });
  return { harness, root, calls, sockets, until, say };
}

test('where the daemon answers, the frame loads its address as ever, and is asked for without a cookie', async (t) => {
  const { root, calls, until } = await setup(t, () => marked);
  const frame = await until('the frame', () => root.querySelector('iframe'));
  assert.equal(frame.getAttribute('src'), `/p/${T}/`);
  assert.equal(frame.hasAttribute('srcdoc'), false);
  assert.deepEqual(calls.map((c) => [c.url, c.method, c.credentials, c.redirect]), [[`/p/${T}/`, 'HEAD', 'omit', 'manual']]);
  assert.equal(new Headers(calls[0].headers).get('X-Tclaude-Page'), '1', 'the daemon answers this one itself');
});

test('nothing answering at all is not a login: the frame loads its address', async (t) => {
  const { root, until } = await setup(t, () => { throw new TypeError('failed to fetch'); });
  const frame = await until('the frame', () => root.querySelector('iframe'));
  assert.equal(frame.getAttribute('src'), `/p/${T}/`);
});

test('behind a login a page of files comes in one piece, into the same sandbox, and names what it lacks', async (t) => {
  const { root, calls, until } = await setup(t, (url) => (url.startsWith('/p/') ? login
    : json(200, { html: '<!doctype html><p>hello', path: '/', left: [{ path: '/film.mp4', why: 'too_big' }] })));
  const frame = await until('the frame', () => root.querySelector('iframe'));
  assert.equal(frame.getAttribute('srcdoc') ?? frame.srcdoc, '<!doctype html><p>hello');
  assert.equal(frame.hasAttribute('src'), false);
  assert.equal(frame.getAttribute('sandbox'), 'allow-scripts allow-forms allow-modals');
  assert.equal(frame.getAttribute('referrerpolicy'), 'no-referrer');
  assert.equal(calls[1].url, `/api/pages/${ID}/whole`);
  assert.equal(calls[1].credentials, 'same-origin');
  assert.match(root.querySelector('.page-left-note').textContent, /\/film\.mp4 \(over 8 MB\)/);
});

test('its links go to another file of the page only, told by the window they come from', async (t) => {
  const { harness, root, calls, sockets, until, say } = await setup(t, (url) => (url.startsWith('/p/') ? login
    : json(200, { html: `<p>${url}`, path: url.includes('two') ? '/guide/two.html' : '/guide/', left: [] })));
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [];
  const own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  const { nonce } = posted.at(-1);
  await say(own, { kind: 'hello', nonce });
  await say(own, { kind: 'scroll', nonce, x: 0, y: 0, vw: 800, vh: 600, docW: 800, docH: 600, path: 'srcdoc' });
  const report = await until('the view report', () => sockets[0].sent.find((m) => m.type === 'view') || (sockets[0].onopen?.(), null));
  assert.equal(report.path, '/guide/', 'the page is where it was fetched, whatever the frame says');
  const whole = () => calls.filter((c) => c.url.includes('/whole')).map((c) => c.url);
  // Another window with the same words, and another host, go nowhere.
  await say({ postMessage() {} }, { kind: 'go', nonce, href: 'two.html' });
  await say(own, { kind: 'go', nonce, href: 'https://evil.example/x' });
  await say(own, { kind: 'go', nonce, href: '//evil.example/x' });
  await harness.act(() => new Promise((r) => { setTimeout(r, 20); }));
  assert.equal(whole().length, 1);
  await say(own, { kind: 'blocked', nonce, url: 'https://page.invalid/guide/data.json', fetched: true });
  await say(own, { kind: 'blocked', nonce, url: 'https://cdn.example/x.js' });
  await say(own, { kind: 'blocked', nonce, url: 'wss://page.invalid/live', fetched: true });
  await say(own, { kind: 'blocked', nonce, url: 'https://api.example.com/v1', fetched: true });
  assert.match(root.querySelector('.page-left-note').textContent, /tried to load \/guide\/data\.json, \/live and to reach api\.example\.com\/v1, and that was blocked\. Behind a login.*Ask the agent.*Not in it: cdn\.example\/x\.js \(asked for by its address\)/);
  await say(own, { kind: 'go', nonce, href: '../guide/two.html?x=1#y' });
  await until('the other file', () => /two/.test(root.querySelector('iframe').srcdoc ?? root.querySelector('iframe').getAttribute('srcdoc')));
  assert.equal(whole()[1], `/api/pages/${ID}/whole?path=${encodeURIComponent('/guide/two.html')}`);
  // The new load is told where to scroll.
  const next = root.querySelector('iframe');
  Object.defineProperty(next, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  assert.equal(posted.at(-1).hash, '#y');
});

test('a page in one piece that has left its frame is told of in place of the browser\'s error, until it answers', async (t) => {
  // The view's patience, held here: the other timers run.
  const PATIENCE = 2000;
  const waits = [];
  const real = globalThis.setTimeout;
  globalThis.setTimeout = (fn, ms, ...rest) => {
    if (ms !== PATIENCE) return real(fn, ms, ...rest);
    waits.push(fn);
    return real(() => {}, 0);
  };
  t.after(() => { globalThis.setTimeout = real; });
  const { harness, root, until, say } = await setup(t, (url) => (url.startsWith('/p/') ? login
    : json(200, { html: '<p>x', path: '/', hash: '#team', left: [] })));
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [];
  const own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  const load = () => harness.act(() => { frame.dispatchEvent(new harness.window.Event('load')); });
  const silent = () => harness.act(() => { waits.at(-1)(); });
  await say(own, { kind: 'ready' });
  const { nonce, hash } = posted.at(-1);
  assert.equal(hash, '#team', 'the place that the page\'s own way on named');
  await say(own, { kind: 'hello', nonce });
  await load();
  const asked = posted.at(-1);
  assert.equal(asked.kind, 'elementsAt', 'each load is asked whether it is the page');
  await say(own, { kind: 'result', nonce, id: asked.id, elements: [] });
  assert.equal(root.querySelector('.page-blocked'), null);
  // A load, and nothing answers.
  await load();
  await silent();
  assert.match(root.querySelector('.page-blocked[role=alert]').textContent, /no longer answers.*sent itself on to another address.*Ask the agent to show the page that it leads to/);
  assert.equal(root.querySelector('iframe'), frame, 'the same frame, behind it');
  assert.equal(frame.hidden || frame.hasAttribute('hidden'), true);
  // One can look all the same.
  await harness.act(() => root.querySelector('.page-blocked button').click());
  assert.equal(root.querySelector('.page-blocked'), null);
  assert.equal(frame.hidden || frame.hasAttribute('hidden'), false);
});

test('a page in one piece that was only slow comes back by itself', async (t) => {
  const patience = [], real = globalThis.setTimeout;
  globalThis.setTimeout = (fn, ms, ...rest) => (ms === 2000 ? (patience.push(fn), real(() => {}, 0)) : real(fn, ms, ...rest));
  t.after(() => { globalThis.setTimeout = real; });
  const { harness, root, until, say } = await setup(t, (url) => (url.startsWith('/p/') ? login : json(200, { html: '<p>x', path: '/', left: [] })));
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [], own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  const { nonce } = posted.at(-1);
  await say(own, { kind: 'hello', nonce });
  await harness.act(() => { frame.dispatchEvent(new harness.window.Event('load')); });
  await harness.act(() => { patience.at(-1)(); });
  assert.ok(root.querySelector('.page-blocked'));
  await say(own, { kind: 'scroll', nonce, x: 0, y: 0, vw: 800, vh: 600, docW: 800, docH: 600 });
  assert.equal(root.querySelector('.page-blocked'), null);
  assert.equal(root.querySelector('iframe'), frame);
  assert.equal(frame.hidden || frame.hasAttribute('hidden'), false);
});

test('a link that fails leaves the page as it is and says why, and Reload starts from the start', async (t) => {
  const { harness, root, calls, sockets, until, say } = await setup(t, (url) => {
    if (url.startsWith('/p/')) return login;
    return url.includes('gone') ? json(404, { error: 'this page has no such file', code: 'no_file' }) : json(200, { html: '<p>start', path: '/', left: [] });
  });
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [];
  const own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  const { nonce } = posted.at(-1);
  await say(own, { kind: 'hello', nonce });
  await say(own, { kind: 'go', nonce, href: 'gone.html' });
  await until('the sentence', () => /\/gone\.html: this page has no such file/.test(root.querySelector('.page-left-note')?.textContent || ''));
  assert.equal(root.querySelector('iframe'), frame, 'the same document, not loaded again');
  await harness.act(() => sockets[0].onmessage({ data: JSON.stringify({ type: 'reload' }) }));
  await until('a fresh load', () => root.querySelector('iframe') !== frame && !root.querySelector('.page-left-note'));
  assert.equal(calls.at(-1).url, `/api/pages/${ID}/whole`);
});

test('a link does not end a reload that is under way', async (t) => {
  let version = 1;
  let release = () => {};
  const { harness, root, calls, sockets, until, say } = await setup(t, async (url) => {
    if (url.startsWith('/p/')) return login;
    if (url.includes('gone')) return json(404, { error: 'this page has no such file' });
    if (version === 2) await new Promise((r) => { release = r; });
    return json(200, { html: `<p>v${version}`, path: '/', left: [] });
  });
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [];
  const own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  const { nonce } = posted.at(-1);
  await say(own, { kind: 'hello', nonce });
  version = 2;
  const before = calls.length;
  await harness.act(() => sockets[0].onmessage({ data: JSON.stringify({ type: 'reload' }) }));
  await until('the reload to be under way', () => calls.length > before + 1);
  await say(own, { kind: 'go', nonce, href: 'gone.html' });
  await harness.act(() => release());
  await until('the new version', () => /v2/.test(root.querySelector('iframe').srcdoc ?? root.querySelector('iframe').getAttribute('srcdoc')));
});

test('a dev server page behind a login says why it cannot show and what helps', async (t) => {
  const { root, calls, until } = await setup(t, () => login, { kind: 'dev', target: ':5173' });
  await until('the sentence', () => /asks for a login/.test(root.textContent));
  assert.match(root.textContent, /build the page and show the folder/);
  assert.equal(root.querySelector('iframe'), null);
  assert.equal(calls.length, 1);
});

test('a login that has ended says so in the frame\'s place', async (t) => {
  const ended = await setup(t, () => login);
  await ended.until('the sentence', () => /Your login has ended\. Reload the dashboard/.test(ended.root.textContent));
  assert.equal(ended.root.querySelector('iframe'), null);
});

test('the daemon\'s own refusal is shown in its words', async (t) => {
  const { root, until } = await setup(t, (url) => (url.startsWith('/p/') ? login : json(413, { error: 'this page is larger than the 4 MB that can be sent in one piece', code: 'too_big' })));
  await until('the sentence', () => /larger than the 4 MB/.test(root.textContent));
});

test('the advice to use a VPN is given only where it helps', async (t) => {
  const harness = await createPreactHarness(t);
  const { wholePageNote } = await harness.importDashboardModule('js/page-whole.js');
  const own = { path: '/sales.json', why: 'fetched' };
  const other = { path: 'api.example.com/v1', why: 'fetched' };
  assert.match(wholePageNote([own]), /tried to load \/sales\.json, and that was blocked.*into the page, or open the dashboard over a VPN/);
  assert.match(wholePageNote([other]), /tried to reach api\.example\.com\/v1, and that was blocked.*into the page\.$/);
  assert.equal(wholePageNote([]), '');
});

for (const [where, over, answer] of [
  ['on the machine itself', { origin: `http://f-${T}.ui.localhost:7777`, url: `http://f-${T}.ui.localhost:7777/` }, () => assert.fail('nothing to ask')],
  ['on its remote path', {}, () => marked],
]) {
  test(`a page at its own address says what was blocked and what helps, ${where}`, async (t) => {
    const { root, until, say } = await setup(t, answer, over);
    const frame = await until('the frame', () => root.querySelector('iframe'));
    const posted = [];
    const own = { postMessage: (m) => posted.push(m) };
    Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
    await say(own, { kind: 'ready' });
    const { nonce } = posted.at(-1);
    await say(own, { kind: 'hello', nonce });
    assert.equal(root.querySelector('.page-left-note'), null);
    await say(own, { kind: 'blocked', nonce, url: 'https://api.example.com/v1', fetched: true });
    await say(own, { kind: 'blocked', nonce, url: 'https://api.example.com/v1', fetched: true });
    await say(own, { kind: 'blocked', nonce, url: 'https://cdn.example/f.woff2', fetched: false });
    await say({}, { kind: 'blocked', nonce, url: 'https://other.example/' });
    assert.match(root.querySelector('.page-left-note').textContent, /^The page tried to load api\.example\.com\/v1, cdn\.example\/f\.woff2, and that was blocked\..*Ask the agent to serve that along with the page\.$/);
    // A new document in the frame begins anew.
    await say(own, { kind: 'ready' });
    assert.equal(root.querySelector('.page-left-note'), null);
  });
}

test('a file left out of a page in one piece is named once, with the reason it was left out', async (t) => {
  const { root, until, say } = await setup(t, (url) => (url.startsWith('/p/') ? login : json(200, { html: '<p>x', path: '/', left: [{ path: '/img/x.png', why: 'missing' }] })));
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [];
  const own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  const { nonce } = posted.at(-1);
  await say(own, { kind: 'hello', nonce });
  await say(own, { kind: 'blocked', nonce, url: 'https://page.invalid/img/x.png', fetched: false });
  await say(own, { kind: 'blocked', nonce, url: 'https://page.invalid/img/y.png', fetched: false });
  const text = root.querySelector('.page-left-note').textContent;
  assert.equal(text.split('/img/x.png').length, 2, text);
  assert.match(text, /\/img\/y\.png \(asked for by its address\)/);
});

test('on its remote path a page that asks at the top of the address is told what helps there', async (t) => {
  const { root, until, say } = await setup(t, () => marked);
  const frame = await until('the frame', () => root.querySelector('iframe'));
  const posted = [];
  const own = { postMessage: (m) => posted.push(m) };
  Object.defineProperty(frame, 'contentWindow', { configurable: true, value: own });
  await say(own, { kind: 'ready' });
  const { nonce } = posted.at(-1);
  await say(own, { kind: 'hello', nonce });
  await say(own, { kind: 'blocked', nonce, url: 'https://dash.test/app.js', fetched: false });
  assert.match(root.querySelector('.page-left-note').textContent, /^The page asked for \/app\.js at the top.*relative to the page.*--base that tclaude printed\.$/);
});
