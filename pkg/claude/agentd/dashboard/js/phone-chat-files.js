// phone-chat-files.js -- the files of a draft outlive the page as its text does
// (phone-chat-model.js): a phone drops an app that is out of sight, also behind its camera.
// They lie in the browser's IndexedDB until the post is sent, for a week at most.

const DAYS = 7 * 24 * 3600 * 1000;
const STORE = 'files';

const done = (request) => new Promise((resolve, reject) => {
  request.onsuccess = () => resolve(request.result);
  request.onerror = () => reject(request.error);
});

// createFileStore has load(at), the files that were kept there as [{ file, name }], and
// save(at, files). Either fails where the browser keeps nothing.
export function createFileStore({ idb = globalThis.indexedDB, now = Date.now } = {}) {
  let opened = null;
  const open = () => {
    opened ||= (async () => {
      if (!idb) throw new Error('no IndexedDB');
      const request = idb.open('tclaude.phone.chat', 1);
      request.onupgradeneeded = () => request.result.createObjectStore(STORE);
      const db = await done(request);
      const files = db.transaction(STORE, 'readwrite').objectStore(STORE);
      const [keys, all] = await Promise.all([done(files.getAllKeys()), done(files.getAll())]);
      keys.forEach((key, index) => { if (now() - all[index].at > DAYS) files.delete(key); });
      return db;
    })();
    return opened;
  };
  const run = async (mode, what) => done(what((await open()).transaction(STORE, mode).objectStore(STORE)));
  return {
    load: async (at) => (await run('readonly', (files) => files.get(at)))?.files || [],
    save: (at, files) => run('readwrite', (all) => (files.length ? all.put({ at: now(), files: files.map(({ file, name }) => ({ file, name })) }, at) : all.delete(at))),
  };
}

// keepFiles brings back the files of the draft at, and keeps what changes. The names are kept
// apart, so that it can say which files did not come back.
export function keepFiles({ at, draft, drafts, store, names, effect, urlOf = (file) => URL.createObjectURL(file) }) {
  const before = names.get(at);
  let last = draft.peek().files;
  let ready = !before.length;
  const save = (files) => {
    names.set(at, files.map(({ name }) => name));
    store.save(at, files).catch(() => {});
  };
  if (before.length) {
    void store.load(at).catch(() => []).then((kept) => {
      const files = kept.map(({ file, name }, index) => ({ id: `kept-${index}`, file, name, size: file.size, url: (file.type || '').startsWith('image/') ? urlOf(file) : '' }));
      ready = true;
      drafts.addFiles(at, (now) => [...files, ...now]);
      const lost = before.filter((name) => !files.some((file) => file.name === name));
      if (lost.length) drafts.refuse(at, `Not attached any more: ${lost.join(', ')}. Please attach ${lost.length > 1 ? 'them' : 'it'} again.`);
      if (draft.peek().files !== last || lost.length) { last = draft.peek().files; save(last); }
    });
  }
  effect(() => {
    const { files } = draft.value;
    if (!ready || files === last) return;
    last = files;
    save(files);
  });
}
