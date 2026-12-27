// prefs.js — DB-backed store for the dashboard's "sticky" view/config
// preferences (group expand/collapse, per-tab filters and toggles, the
// sort state, the spawn-modal auto-focus checkbox, the per-model spawn
// effort memory).
//
// Why not localStorage? The dashboard is served on a RANDOM loopback
// port each daemon start, and localStorage is partitioned by origin
// (scheme + host + port) — so a value written on one run is invisible to
// the next, and every "sticky" dashboard setting silently reset on
// restart. This module persists those prefs server-side in SQLite
// (dashboard_prefs) over /api/dashboard/prefs, so they survive restarts,
// browser profiles and multiple tabs — the same reasoning slop-volume.js
// already used for the volume sliders.
//
// `dashPrefs` mirrors the three localStorage methods the call sites used
// (getItem / setItem / removeItem) so migrating a call site is a
// one-word swap. Reads are synchronous off an in-memory cache; writes go
// through to the daemon, debounced per key. `initDashPrefs()` loads the
// cache and MUST be awaited before the first render reads any pref.
//
// The slop master-mute (tclaude.slop.sound, slop-audio.js) deliberately
// stays in localStorage — on/off is a per-browser whim, not shared
// config (its own comment makes that call); everything under the
// tclaude.dash.* namespace lives here.

const API = '/api/dashboard/prefs';

// The authoritative session copy of every pref. Object.create(null) so a
// pref literally named "toString"/"constructor" can't collide with
// Object.prototype. Replaced wholesale by initDashPrefs once loaded.
let cache = Object.create(null);

// initDashPrefs loads the whole pref map from the daemon into the cache.
// Best-effort: on any failure the cache stays empty and every getItem
// falls back to its caller's default, so the dashboard still renders — it
// just won't persist this session. Awaited once at boot before any bind
// or render runs.
async function initDashPrefs() {
  // Cap the load so a wedged daemon can't leave the dashboard blank
  // forever (boot awaits this before binding anything). 5s is generous
  // for a same-host loopback call that just served the page.
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), 5000);
  try {
    const r = await fetch(API, { credentials: 'same-origin', signal: ctrl.signal });
    if (!r.ok) return;
    const obj = await r.json();
    if (obj && typeof obj === 'object') {
      cache = Object.assign(Object.create(null), obj);
    }
  } catch (_) {
    // Timeout, network error, bad JSON — leave the cache empty and let
    // the UI degrade to defaults rather than hang.
  } finally {
    clearTimeout(timer);
  }
}

// ---- write-through, debounced per key ----------------------------------
//
// The cache updates synchronously (reads stay correct immediately); only
// the network write is debounced, so a flurry of setItem calls — e.g. a
// filter box firing on every keystroke — collapses into one POST per key.
const WRITE_DEBOUNCE_MS = 400;

// key → { value: string | null } (null = delete) or { merge: object }. Holds
// the latest desired state per key until the next flush.
const pending = new Map();
// Local changes per key, and writes still on their way: refreshItem must not
// put an older stored value over either.
const revisions = new Map();
const inFlight = new Map();
const touch = (key) => revisions.set(key, (revisions.get(key) || 0) + 1);
const track = (key, by) => inFlight.set(key, (inFlight.get(key) || 0) + by);

const isObject = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
// keepNull is for a change that is still to be sent: null takes a field away.
function mergeObjects(base, patch, keepNull = false) {
  const out = { ...base };
  for (const [key, value] of Object.entries(patch)) {
    if (value === null && !keepNull) delete out[key];
    else out[key] = isObject(value) ? mergeObjects(isObject(out[key]) ? out[key] : {}, value, keepNull) : value;
  }
  return out;
}
function parseObject(raw) {
  try {
    const parsed = JSON.parse(raw);
    return isObject(parsed) ? parsed : {};
  } catch (_) {
    return {};
  }
}
let flushTimer = null;

function scheduleFlush() {
  if (flushTimer) return;
  flushTimer = setTimeout(flush, WRITE_DEBOUNCE_MS);
}

function flush() {
  flushTimer = null;
  const batch = [...pending.entries()];
  pending.clear();
  // Dispatch every queued write SYNCHRONOUSLY — fire-and-forget, no
  // inter-request await. The writes are independent and best-effort, so
  // serialising them buys nothing; worse, awaiting between them breaks
  // the page-unload path: flushNow() calls this from pagehide /
  // visibilitychange→hidden, where the event loop won't resume past an
  // await, so an `await fetch` loop would dispatch only the FIRST request
  // of a multi-key batch and silently drop the rest. Calling fetch() up
  // front commits each keepalive request before the page tears down.
  for (const [key, write] of batch) {
    track(key, 1);
    try {
      // value:null tells the daemon to delete (mirrors removeItem).
      fetch(API, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ key, ...write }),
        // keepalive lets the write survive a tab close / navigation that
        // races the debounce (also how flushNow's unload writes land).
        keepalive: true,
      }).catch(() => {
        // Best-effort persistence; the cache already reflects the value.
      }).finally(() => track(key, -1));
    } catch (_) {
      // fetch() itself can throw synchronously (e.g. the keepalive total
      // body-size quota is exceeded). Best-effort — swallow and move on.
      track(key, -1);
    }
  }
}

// flushNow fires every pending write immediately — wired to page-hide so
// a value set right before navigating away isn't lost to the debounce.
function flushNow() {
  if (flushTimer) {
    clearTimeout(flushTimer);
    flushTimer = null;
  }
  if (pending.size) flush();
}

// Whoever wants to know of each change made on this page: fn(key, value), null for one
// that was removed.
const watchers = new Set();
const tell = (key, value) => { for (const fn of watchers) fn(key, value); };

const dashPrefs = {
  // watch calls fn(key, value) after a change made here, and returns what ends it.
  watch(fn) {
    watchers.add(fn);
    return () => watchers.delete(fn);
  },
  // getItem returns the cached string or null — the same contract as
  // localStorage.getItem, so callers' `=== '1'` / `?? default` checks
  // are unchanged.
  getItem(key) {
    const v = cache[key];
    return v === undefined ? null : v;
  },
  // keysWithPrefix lists the cached keys that start with prefix.
  keysWithPrefix(prefix) {
    return Object.keys(cache).filter(k => k.startsWith(prefix));
  },
  // setItem stringifies (localStorage does too), updates the cache, and
  // queues a debounced write-through.
  setItem(key, value) {
    const s = String(value);
    // No-op when the value is unchanged: the cache already reflects it,
    // so there is nothing to persist. This is load-bearing, not just an
    // optimisation. Groups now retain keyed <details> across ordinary polls,
    // but disclosure restoration, conditional remounts, and programmatic open
    // assignments can still report the value already in the cache. Without
    // this guard those no-op toggle paths queue redundant preference writes.
    // Genuine user toggles still write because the cache sees a real diff.
    if (cache[key] === s) return;
    cache[key] = s;
    touch(key);
    pending.set(key, { value: s });
    scheduleFlush();
    tell(key, s);
  },
  // mergeItem changes only the named fields of a pref that holds a JSON
  // object. The daemon merges them into what is stored, so a page with an old
  // copy cannot undo what another device saved meanwhile. A field that is
  // null is taken away, here and there.
  mergeItem(key, patch) {
    cache[key] = JSON.stringify(mergeObjects(parseObject(cache[key]), patch));
    touch(key);
    const queued = pending.get(key);
    pending.set(key, queued && 'value' in queued
      ? { value: cache[key] }
      : { merge: mergeObjects(queued?.merge || {}, patch, true) });
    scheduleFlush();
    tell(key, cache[key]);
  },
  // refreshItem re-reads one pref another device may have changed. It
  // resolves true when the cached value changed. A local change that is not
  // stored yet wins, and a failed read keeps the cache.
  async refreshItem(key) {
    if (pending.has(key) || inFlight.get(key) > 0) return false;
    const revision = revisions.get(key);
    try {
      const r = await fetch(`${API}?key=${encodeURIComponent(key)}`, { credentials: 'same-origin' });
      if (!r.ok) return false;
      const value = (await r.json())?.[key];
      if (revisions.get(key) !== revision || cache[key] === value) return false;
      if (value === undefined) delete cache[key];
      else cache[key] = value;
      return true;
    } catch (_) {
      return false;
    }
  },
  // refreshAll does so for every pref whose key matches, with one request.
  async refreshAll(matches) {
    const before = new Map(revisions);
    const writing = new Set([...pending.keys(), ...[...inFlight].filter(([, count]) => count > 0).map(([key]) => key)]);
    try {
      const r = await fetch(API, { credentials: 'same-origin' });
      if (!r.ok) return false;
      const stored = await r.json();
      let changed = false;
      for (const key of new Set([...Object.keys(cache), ...Object.keys(stored)])) {
        if (!matches(key) || writing.has(key) || revisions.get(key) !== before.get(key) || cache[key] === stored[key]) continue;
        if (stored[key] === undefined) delete cache[key];
        else cache[key] = stored[key];
        changed = true;
      }
      return changed;
    } catch (_) {
      return false;
    }
  },
  // removeItem drops the cached value and queues a delete. Symmetric
  // no-op: an already-absent key has nothing to delete, so don't queue a
  // DELETE the server would just process as a miss (a closed <details>
  // re-renders and re-fires `toggle` the same way an open one does).
  removeItem(key) {
    if (cache[key] === undefined) return;
    delete cache[key];
    touch(key);
    pending.set(key, { value: null });
    scheduleFlush();
    tell(key, null);
  },
  // syncItem updates only the in-memory mirror after another validated API
  // already persisted the value (or a poll observed an external CLI change).
  // It also cancels any older debounced write for this key so stale UI state
  // cannot race and overwrite the authoritative operation.
  syncItem(key, value) {
    pending.delete(key);
    touch(key);
    if (value == null || value === '') delete cache[key];
    else cache[key] = String(value);
  },
};

// pagehide covers tab close / navigation / bfcache; visibilitychange→
// hidden is the more reliable signal on mobile and some desktops. Guarded
// on `window` so importing this module outside a browser — e.g. the
// `node --test` jstest suite that imports sort.js (which pulls in dashPrefs)
// — doesn't throw at module eval; the unload flush is a browser-only concern.
if (typeof window !== 'undefined') {
  window.addEventListener('pagehide', flushNow);
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') flushNow();
  });
}

export { dashPrefs, initDashPrefs };
