import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const KEY = 'tclaude.dash.usage.seriesSpans';

// A daemon with one shared pref: merges as the real one does, and can hold a
// read or a write until the test lets it go.
async function setup(t) {
  const harness = await createPreactHarness(t);
  const { dashPrefs } = await harness.importDashboardModule('js/prefs.js');
  const original = { fetch: globalThis.fetch, setTimeout: globalThis.setTimeout };
  t.after(() => Object.assign(globalThis, original));
  const server = { stored: {}, posts: [], gate: null };
  let flush = null;
  globalThis.setTimeout = (fn, ms, ...rest) => (ms === 400 ? (flush = fn, 1) : original.setTimeout(fn, ms, ...rest));
  globalThis.fetch = async (url, options = {}) => {
    if (options.method === 'POST') {
      server.posts.push(JSON.parse(options.body));
      await server.gate;
      return { ok: true, json: async () => ({ ok: true }) };
    }
    const body = { [KEY]: JSON.stringify(server.stored) };
    await server.gate;
    return { ok: true, json: async () => body };
  };
  return { dashPrefs, server, flush: () => flush() };
}
const settle = () => new Promise((resolve) => setImmediate(resolve));

test('mergeItem sends only the changed fields, several as one write', async (t) => {
  const { dashPrefs, server, flush } = await setup(t);
  dashPrefs.syncItem(KEY, JSON.stringify({ 'a:b': { hours: 24, algo: 'span' } }));
  dashPrefs.mergeItem(KEY, { 'a:b': { algo: 'fit' } });
  dashPrefs.mergeItem(KEY, { 'c:d': { algo: 'recent' } });
  assert.deepEqual(JSON.parse(dashPrefs.getItem(KEY)), { 'a:b': { hours: 24, algo: 'fit' }, 'c:d': { algo: 'recent' } });
  flush();
  assert.deepEqual(server.posts, [{ key: KEY, merge: { 'a:b': { algo: 'fit' }, 'c:d': { algo: 'recent' } } }]);
});

test('refreshItem takes over a stored change, but never over a local one still on its way', async (t) => {
  const { dashPrefs, server, flush } = await setup(t);
  server.stored = { 'a:b': { algo: 'fit' } };
  assert.equal(await dashPrefs.refreshItem(KEY), true);
  assert.equal(await dashPrefs.refreshItem(KEY), false, 'nothing new');

  let release;
  server.gate = new Promise((resolve) => { release = resolve; });
  server.stored = { 'a:b': { algo: 'span' } };
  const reading = dashPrefs.refreshItem(KEY);
  dashPrefs.mergeItem(KEY, { 'a:b': { algo: 'recent' } });
  assert.equal(await dashPrefs.refreshItem(KEY), false, 'a queued write wins');
  flush();
  assert.equal(await dashPrefs.refreshItem(KEY), false, 'a write in flight wins');
  release();
  assert.equal(await reading, false, 'a read from before the change is dropped');
  assert.deepEqual(JSON.parse(dashPrefs.getItem(KEY)), { 'a:b': { algo: 'recent' } });
  await settle();
  assert.equal(await dashPrefs.refreshItem(KEY), true, 'once stored, reads apply again');
});
