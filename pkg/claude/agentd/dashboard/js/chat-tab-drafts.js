// chat-tab-drafts.js -- what is written and not sent, by channel or thread:
// the text, whom it asks, its files, and how sending it goes. It is kept apart
// from the field, which goes when another channel is opened, also while a post
// is on its way.

import { signal } from '@preact/signals';
import { formatAttachmentSize } from './attachment-files.js';
import { withoutLastItems } from './chat-tab-lines.js';
import { randomUUID } from './insecure-origin.js';

const MB = 1024 * 1024;
// The upload's own limits (/api/spawn-attachments) and the message dialog's
// number of files.
export const FILE_LIMITS = { maxFiles: 8, maxBytes: 25 * MB, maxAllBytes: 100 * MB };

// tried has the key of every post that was sent from here and not confirmed, by
// what it says. again: the error says that this very post can be sent again. sent is how much of
// its files has gone to another machine, { bytes, of }. replyTo is the post that it answers
// (chat-tab-reply.js), or null.
const EMPTY = { text: '', asking: false, ask: '', files: [], tried: {}, busy: false, sent: null, error: '', again: false, replyTo: null };

// postText drops empty lines around a text, not the indent of its first line,
// which can be code, and an empty item of a list at its end.
export const postText = (text) => withoutLastItems(text).replace(/^(?:[^\S\n]*\n)+/, '').trimEnd();

const isEmpty = (draft) => !postText(draft.text) && !draft.files.length;

export function createDrafts({ uuid = randomUUID } = {}) {
  const drafts = new Map();
  // An id for every file that was ever attached, which no other page gives. The ids in a list
  // start again when it was emptied.
  const ids = new WeakMap();
  const page = randomUUID();
  let files = 0;
  const idOf = (entry) => {
    const file = entry.file || entry;
    if (!ids.has(file)) ids.set(file, `${page}-${++files}`);
    return ids.get(file);
  };
  const of = (at) => {
    if (!drafts.has(at)) drafts.set(at, signal(EMPTY));
    return drafts.get(at);
  };
  const set = (at, patch) => { of(at).value = { ...of(at).peek(), ...patch }; };
  // edit is a change by the operator. A post on its way takes none, or it would
  // go when that post is in. A field that was emptied starts a new post, also
  // when the same is written again.
  const edit = (at, patch) => {
    if (of(at).peek().busy) return;
    set(at, patch);
    if (isEmpty(of(at).peek())) set(at, { tried: {} });
  };
  return {
    of,
    isEmpty,
    idOf,
    // knowFile gives a file that comes back after a reload the id that it had.
    knowFile: (file, id) => { ids.set(file, id); },
    // sentBefore is whether what the field has was sent and not confirmed: { ask }, whom it asked, or null.
    sentBefore(at) {
      const { text, files: its, tried, replyTo } = of(at).peek();
      const now = JSON.stringify([postText(text), its.map(idOf), replyTo?.id]);
      const what = Object.keys(tried).map((one) => JSON.parse(one)).findLast(([body, , of, to]) => JSON.stringify([body, of, to]) === now);
      return what ? { ask: what[1] } : null;
    },
    change: (at, patch) => edit(at, { error: '', ...patch }),
    refuse: (at, error) => set(at, { error, again: false }),
    // With another file it is another post.
    addFiles: (at, update) => edit(at, { files: update(of(at).peek().files), ...(of(at).peek().again ? { error: '', again: false } : {}) }),
    // took empties the field after its text and files went into the form for a new agent, unless
    // something else was written meanwhile.
    took(at, given) {
      const draft = of(at).peek();
      if (draft.busy || draft.text !== given.text || draft.files !== given.files) return;
      of(at).value = EMPTY;
      for (const file of draft.files) if (file.url) URL.revokeObjectURL(file.url);
    },
    // send sends it with post({ channel, thread, body, replyTo, ask, files, key, went }), which
    // answers the post, and calls went with how much of the files has gone.
    // The same post sent again after a failure has the same key, so that it is
    // not there twice when only the answer was lost. It answers whether the post
    // is in, or was not sent at all.
    async send(at, { channel, thread }, post, { maxAllBytes } = FILE_LIMITS) {
      const draft = of(at).peek();
      if (draft.busy || isEmpty(draft)) return true;
      if (draft.asking && !draft.ask) { set(at, { error: 'Pick who should answer, or turn Ask off.' }); return true; }
      const size = draft.files.reduce((sum, file) => sum + file.size, 0);
      if (size > maxAllBytes) {
        set(at, { error: `The files are ${formatAttachmentSize(size)} together; ${formatAttachmentSize(maxAllBytes)} is the most for one post.` });
        return true;
      }
      const body = postText(draft.text);
      const to = draft.replyTo?.id;
      const what = JSON.stringify([body, draft.ask, draft.files.map(idOf), ...(to ? [to] : [])]);
      const key = draft.tried[what] || uuid();
      set(at, { busy: true, error: '', tried: { ...draft.tried, [what]: key } });
      try {
        const send = (its) => post({ channel, thread, body, ...(to ? { replyTo: to } : {}), ask: draft.ask, files: draft.files, key: its, went: (sent) => set(at, { sent }) });
        const answer = await send(key);
        // The first try was stored, and deleted since: this is a new post.
        if (answer?.deleted_at) {
          const again = uuid();
          set(at, { tried: { ...draft.tried, [what]: again } });
          await send(again);
        }
        of(at).value = EMPTY;
        for (const file of draft.files) if (file.url) URL.revokeObjectURL(file.url);
        return true;
      } catch (error) {
        set(at, { busy: false, sent: null, again: !!error.unsure, error: error.unsure
          ? `${error.said || (error.status ? `No proper answer came (${error.message}).` : 'No connection.')} It's safe to send it again: it is posted only once.` : error.message });
        return false;
      }
    },
  };
}
