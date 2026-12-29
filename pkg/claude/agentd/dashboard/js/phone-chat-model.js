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
const TRIED = 'tclaude.phone.chat.tried';
const TEXTS_KEPT = 50;
const FILES = 'tclaude.phone.chat.files';
const REPLIES = 'tclaude.phone.chat.replies'; // which post each text answers

// keptDrafts are the drafts of chat-tab-drafts.js whose texts and files outlive the
// page: a phone drops an app that is out of sight. The key of a post that was not confirmed is kept
// too: sent again it is still posted once. Whom it asks is kept only with that.
export function keptDrafts(store, drafts = createDrafts(), files = createFileStore(), { wait = 3000 } = {}) {
  files.prune?.().catch(() => {});
  const names = {
    // The first version kept names alone: those files are named as gone.
    get: (at) => (new Map(read(store, FILES, [])).get(at) || []).map((one) => (one.name ? one : { id: one, name: one })),
    set: (at, list) => {
      const all = new Map(read(store, FILES, []));
      all.delete(at);
      if (list.length) all.set(at, list);
      write(store, FILES, [...all].slice(-TEXTS_KEPT));
    },
  };
  const watched = new Set();
  const loading = new Map();
  const of = (at) => {
    const draft = drafts.of(at);
    if (!watched.has(at)) {
      watched.add(at);
      const kept = new Map(read(store, TEXTS, [])).get(at);
      const keptTried = new Map(read(store, TRIED, [])).get(at) || {};
      const keptReply = new Map(read(store, REPLIES, [])).get(at) || null;
      if (kept || keptReply) drafts.change(at, { text: kept || '', tried: keptTried, replyTo: keptReply });
      let last = kept || '';
      let lastTried = draft.peek().tried;
      let lastReply = draft.peek().replyTo;
      effect(() => {
        const { text, tried, replyTo } = draft.value;
        if (replyTo !== lastReply) {
          lastReply = replyTo;
          const all = new Map(read(store, REPLIES, []));
          all.delete(at);
          if (replyTo) all.set(at, replyTo);
          write(store, REPLIES, [...all].slice(-TEXTS_KEPT));
        }
        if (tried !== lastTried) {
          lastTried = tried;
          const all = new Map(read(store, TRIED, []));
          all.delete(at);
          if (Object.keys(tried).length) all.set(at, tried);
          write(store, TRIED, [...all].slice(-TEXTS_KEPT));
        }
        if (text === last) return;
        last = text;
        const texts = new Map(read(store, TEXTS, []));
        texts.delete(at);
        if (text.trim()) texts.set(at, text);
        write(store, TEXTS, [...texts].slice(-TEXTS_KEPT));
      });
      const reading = keepFiles({ at, draft, drafts, store: files, names, effect });
      if (reading) {
        loading.set(at, reading);
        void reading.back.then((all) => {
          loading.delete(at);
          // It can have been on its way to another machine when the page went.
          if (all && !draft.peek().busy) {
            drafts.change(at, { tried: { ...keptTried, ...draft.peek().tried } });
            const before = drafts.sentBefore(at);
            if (before) {
              drafts.change(at, { asking: !!before.ask, ask: before.ask });
              drafts.refuse(at, "It is not known whether this post has arrived. It's safe to send it again: it is posted only once.");
            }
          }
          if (all && reading.late) drafts.refuse(at, '');
        });
      }
    }
    return draft;
  };
  // A post waits for its files that are still being read. It does not go when one is missing, or
  // when the text was changed meanwhile. When the browser takes too long, the next one goes
  // without them, and they stay for the one after.
  const send = async (at, ...rest) => {
    const reading = loading.get(at);
    if (reading && !reading.late) {
      const { text } = of(at).peek();
      drafts.refuse(at, 'Reading the attached files…');
      let timer;
      const back = await Promise.race([reading.back, new Promise((resolve) => { timer = setTimeout(resolve, wait, 'late'); })]);
      clearTimeout(timer);
      if (back === 'late') {
        reading.late = true;
        drafts.refuse(at, `Not sent: still reading ${reading.names.join(', ')}. The next Send goes without ${reading.names.length > 1 ? 'them; they stay' : 'it; it stays'} in the field.`);
        return false;
      }
      if (!back) return false;
      if (of(at).peek().text !== text) {
        drafts.refuse(at, 'Not sent: the text was changed while the files were read.');
        return false;
      }
    }
    return drafts.send(at, ...rest);
  };
  return { ...drafts, of, send };
}
