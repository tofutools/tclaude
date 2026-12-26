// phone-chat-model.js -- the phone chat's own rules, without a page: the
// texts that are kept. What waits, what is new, how
// channels are listed and what the field on Home finds is chat-tab-model.js's.

import { effect } from '@preact/signals';
import { createDrafts } from './chat-tab-drafts.js';

const read = (store, key, fallback) => {
  try { return JSON.parse(store.getItem(key) || '') ?? fallback; } catch { return fallback; }
};
const write = (store, key, value) => {
  try { store.setItem(key, JSON.stringify(value)); } catch { /* not kept */ }
};

const TEXTS = 'tclaude.phone.chat.drafts';
const TEXTS_KEPT = 50;

// keptDrafts are the drafts of chat-tab-drafts.js whose texts outlive the page: a
// phone drops an app that is out of sight. Files and whom it asks are not kept.
export function keptDrafts(store, drafts = createDrafts()) {
  const watched = new Set();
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
    }
    return draft;
  };
  return { ...drafts, of };
}
