// phone-chat-model.js -- the phone chat's own rules, without a page: the
// texts that are kept. What waits, what is new, how
// channels are listed and what the field on Home finds is chat-tab-model.js's.

import { effect } from '@preact/signals';
import { createDrafts } from './chat-tab-drafts.js';
import { createFileStore, keepFiles } from './phone-chat-files.js';

const read = (store, key, fallback) => {
  try { return JSON.parse(store.getItem(key) || '') ?? fallback; } catch { return fallback; }
};
const write = (store, key, value) => {
  try { store.setItem(key, JSON.stringify(value)); } catch { /* not kept */ }
};

const TEXTS = 'tclaude.phone.chat.drafts';
const TEXTS_KEPT = 50;
const FILES = 'tclaude.phone.chat.files';

// keptDrafts are the drafts of chat-tab-drafts.js whose texts and files outlive the
// page: a phone drops an app that is out of sight. Whom it asks is not kept.
export function keptDrafts(store, drafts = createDrafts(), files = createFileStore()) {
  const names = {
    get: (at) => new Map(read(store, FILES, [])).get(at) || [],
    set: (at, list) => {
      const all = new Map(read(store, FILES, []));
      all.delete(at);
      if (list.length) all.set(at, list);
      write(store, FILES, [...all]);
    },
  };
  const watched = new Set();
  const loading = new Map();
  const of = (at) => {
    const draft = drafts.of(at);
    if (!watched.has(at)) {
      watched.add(at);
      const kept = new Map(read(store, TEXTS, [])).get(at);
      if (kept) drafts.change(at, { text: kept });
      let last = kept || '';
      effect(() => {
        const { text } = draft.value;
        if (text === last) return;
        last = text;
        const texts = new Map(read(store, TEXTS, []));
        texts.delete(at);
        if (text.trim()) texts.set(at, text);
        write(store, TEXTS, [...texts].slice(-TEXTS_KEPT));
      });
      const back = keepFiles({ at, draft, drafts, store: files, names, effect });
      if (back) loading.set(at, back.finally(() => loading.delete(at)));
    }
    return draft;
  };
  // A post waits for its files that are still being read. When one is missing it says so, and
  // is not sent without it.
  const send = async (at, ...rest) => {
    if (loading.has(at) && !await loading.get(at)) return false;
    return drafts.send(at, ...rest);
  };
  return { ...drafts, of, send };
}
