// phone-chat-files.js -- the files of a draft outlive the page as its text does
// (phone-chat-model.js): a phone drops an app that is out of sight, also behind its camera.
// They lie in the browser's IndexedDB until the post is sent, for a week at most.

import { randomUUID } from './insecure-origin.js';

const DAYS = 7 * 24 * 3600 * 1000;
const STORE = 'files';

const done = (request) => new Promise((resolve, reject) => {
  request.onsuccess = () => resolve(request.result);
  request.onerror = () => reject(request.error);
});

// createFileStore has load(at), the files that were kept there as [{ id, file, name }],
// save(at, files), and prune(), which removes the old ones. Each fails where the browser keeps
// nothing.
export function createFileStore({ idb = globalThis.indexedDB, now = Date.now } = {}) {
  let opened = null;
  const connect = async () => {
    if (!idb) throw new Error('no IndexedDB');
    const request = idb.open('tclaude.phone.chat', 1);
    request.onupgradeneeded = () => request.result.createObjectStore(STORE);
    const db = await done(request);
    db.onclose = () => { opened = null; };
    const files = db.transaction(STORE, 'readwrite').objectStore(STORE);
    const [keys, all] = await Promise.all([done(files.getAllKeys()), done(files.getAll())]);
    keys.forEach((key, index) => { if (now() - all[index].at > DAYS) files.delete(key); });
    return db;
  };
  const open = () => {
    if (!opened) {
      const mine = connect();
      opened = mine;
      mine.catch(() => { if (opened === mine) opened = null; });
    }
    return opened;
  };
  const run = async (mode, what) => {
    const begin = async () => (await open()).transaction(STORE, mode).objectStore(STORE);
    // A browser can close the database of a page that is out of sight.
    const files = await begin().catch(() => { opened = null; return begin(); });
    return done(what(files));
  };
  return {
    prune: async () => { await open(); },
    load: async (at) => (await run('readonly', (files) => files.get(at)))?.files || [],
    save: (at, files) => run('readwrite', (all) => (files.length ? all.put({ at: now(), files }, at) : all.delete(at))),
  };
}

// keepFiles brings back the files of the draft at, and keeps what changes. Their names are kept
// apart, so that it can say which files did not come back, each with an id: a camera can name
// all its photos the same, and what the browser could not write must not bring back an old one.
// While they are being read it answers { back, names }, back a promise of whether all are back.
// Else null.
export function keepFiles({ at, draft, drafts, store, names, effect, urlOf = (file) => URL.createObjectURL(file) }) {
  const ids = new WeakMap();
  const idOf = (file) => {
    if (!ids.has(file)) ids.set(file, randomUUID());
    return ids.get(file);
  };
  const before = names.get(at);
  let last = draft.peek().files;
  let ready = !before.length;
  const save = () => {
    last = draft.peek().files;
    names.set(at, last.map(({ file, name }) => ({ id: idOf(file), name })));
    store.save(at, last.map(({ file, name }) => ({ id: idOf(file), file, name }))).catch(() => {});
  };
  // A draft on its way takes no files: they come into the field after it.
  const free = () => new Promise((resolve) => {
    effect(() => { if (!draft.value.busy) resolve(); });
  });
  let loading = null;
  if (!ready) {
    const back = store.load(at).catch(() => []).then(async (kept) => {
      if (draft.peek().busy) await free();
      const files = kept.filter(({ id }) => before.some((one) => one.id === id));
      for (const { id, file } of files) ids.set(file, id);
      const lost = before.filter(({ id }) => !files.some((one) => one.id === id)).map(({ name }) => name);
      ready = true;
      drafts.addFiles(at, (now) => [...files.map(({ id, file, name }) => ({ id: `kept-${id}`, file, name, size: file.size, url: (file.type || '').startsWith('image/') ? urlOf(file) : '' })), ...now]);
      if (lost.length) drafts.refuse(at, `Not attached any more: ${lost.join(', ')}. Please attach ${lost.length > 1 ? 'them' : 'it'} again.`);
      if (draft.peek().files !== last || lost.length) save();
      return !lost.length;
    });
    loading = { back, names: before.map(({ name }) => name) };
  }
  effect(() => {
    const { files } = draft.value;
    if (ready && files !== last) save();
  });
  return loading;
}
