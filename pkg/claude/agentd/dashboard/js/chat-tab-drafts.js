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
export const FILE_LIMITS = { maxFiles: 8, maxBytes: 25 * MB };
const ALL_FILES = 100 * MB;

// tried has the key of every post that was sent from here and not confirmed, by
// what it says.
const EMPTY = { text: '', asking: false, ask: '', files: [], tried: {}, busy: false, error: '' };

// postText drops empty lines around a text, not the indent of its first line,
// which can be code, and an empty item of a list at its end.
export const postText = (text) => withoutLastItems(text).replace(/^(?:[^\S\n]*\n)+/, '').trimEnd();

const isEmpty = (draft) => !postText(draft.text) && !draft.files.length;

export function createDrafts({ uuid = randomUUID } = {}) {
  const drafts = new Map();
  // A number for every file that was ever attached. The ids in a list start
  // again when it was emptied.
  const numbers = new WeakMap();
  let files = 0;
  const numberOf = (entry) => {
    const file = entry.file || entry;
    if (!numbers.has(file)) numbers.set(file, ++files);
    return numbers.get(file);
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
    change: (at, patch) => edit(at, { error: '', ...patch }),
    refuse: (at, error) => set(at, { error }),
    addFiles: (at, update) => edit(at, { files: update(of(at).peek().files) }),
    // swap puts another file in the place of an attached one when getting, a promise of
    // that file or of null, has it. what says so meanwhile, and lost(error) for good when it
    // failed; '' says nothing. A post that is sent waits for it.
    swap(at, { file: old }, getting, { what, lost }) {
      const patch = (change) => set(at, { files: of(at).peek().files.map((entry) => (entry.file === old ? { ...entry, ...change(entry) } : entry)) });
      const waits = getting.then((file) => {
        patch((entry) => {
          if (!file || file.size > FILE_LIMITS.maxBytes) return { note: '', waits: null };
          if (entry.url) URL.revokeObjectURL(entry.url);
          return { file, name: file.name, size: file.size, url: URL.createObjectURL(file), note: '', waits: null };
        });
      }, (error) => patch(() => ({ note: lost(error), waits: null })));
      patch(() => ({ note: what, waits }));
    },
    // send sends it with post({ channel, thread, body, ask, files, key }), which
    // answers the post.
    // The same post sent again after a failure has the same key, so that it is
    // not there twice when only the answer was lost. It answers whether the post
    // is in, or was not sent at all.
    async send(at, { channel, thread }, post) {
      let draft = of(at).peek();
      if (draft.busy || isEmpty(draft)) return true;
      if (draft.asking && !draft.ask) { set(at, { error: 'Pick who should answer, or turn Ask off.' }); return true; }
      if (draft.files.some((file) => file.waits)) {
        set(at, { busy: true, error: '' });
        await Promise.all(draft.files.map((file) => file.waits));
        set(at, { busy: false });
        draft = of(at).peek();
      }
      const size = draft.files.reduce((sum, file) => sum + file.size, 0);
      if (size > ALL_FILES) {
        set(at, { error: `The files are ${formatAttachmentSize(size)} together; ${formatAttachmentSize(ALL_FILES)} is the most for one post.` });
        return true;
      }
      const body = postText(draft.text);
      const what = JSON.stringify([body, draft.ask, draft.files.map(numberOf)]);
      const key = draft.tried[what] || uuid();
      set(at, { busy: true, error: '', tried: { ...draft.tried, [what]: key } });
      try {
        const send = (its) => post({ channel, thread, body, ask: draft.ask, files: draft.files, key: its });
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
        set(at, { busy: false, error: error.unsure
          ? `No answer came (${error.message}), so the post may be there already: look before you change it. Sending it again as it is posts it once.` : error.message });
        return false;
      }
    },
  };
}
