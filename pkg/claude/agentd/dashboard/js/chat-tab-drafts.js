// chat-tab-drafts.js -- what is written and not sent, by channel or thread:
// the text, whom it asks, its files, and how sending it goes. It is kept apart
// from the field, which goes when another channel is opened, also while a post
// is on its way.

import { signal } from '@preact/signals';
import { formatAttachmentSize } from './attachment-files.js';
import { randomUUID } from './insecure-origin.js';

const MB = 1024 * 1024;
// The upload's own limits (/api/spawn-attachments) and the message dialog's
// number of files.
export const FILE_LIMITS = { maxFiles: 8, maxBytes: 25 * MB };
const ALL_FILES = 100 * MB;

const EMPTY = { text: '', asking: false, ask: '', files: [], key: '', busy: false, error: '' };

// postText drops empty lines around a text, not the indent of its first line,
// which can be code.
export const postText = (text) => text.replace(/^(?:[^\S\n]*\n)+/, '').trimEnd();

const isEmpty = (draft) => !draft.text.trim() && !draft.files.length;

export function createDrafts({ uuid = randomUUID } = {}) {
  const drafts = new Map();
  const of = (at) => {
    if (!drafts.has(at)) drafts.set(at, signal(EMPTY));
    return drafts.get(at);
  };
  const set = (at, patch) => { of(at).value = { ...of(at).peek(), ...patch }; };
  return {
    of,
    isEmpty,
    // change is the operator's: what it changes is another post, with a key of
    // its own.
    change: (at, patch) => set(at, { error: '', ...patch, key: '' }),
    refuse: (at, error) => set(at, { error }),
    addFiles: (at, update) => set(at, { files: update(of(at).peek().files), key: '' }),
    // send sends it with post({ channel, thread, body, ask, files, key }).
    // Sent again after a failure it has the same key, so that it is not posted
    // twice when only the answer was lost.
    async send(at, { channel, thread }, post) {
      const draft = of(at).peek();
      if (draft.busy || isEmpty(draft)) return;
      if (draft.asking && !draft.ask) { set(at, { error: 'Pick who should answer, or turn Ask off.' }); return; }
      const size = draft.files.reduce((sum, file) => sum + file.size, 0);
      if (size > ALL_FILES) {
        set(at, { error: `The files are ${formatAttachmentSize(size)} together; ${formatAttachmentSize(ALL_FILES)} is the most for one post.` });
        return;
      }
      const key = draft.key || uuid();
      set(at, { busy: true, error: '', key });
      try {
        await post({ channel, thread, body: postText(draft.text), ask: draft.ask, files: draft.files, key });
        of(at).value = EMPTY;
        for (const file of draft.files) if (file.url) URL.revokeObjectURL(file.url);
      } catch (error) {
        set(at, { busy: false, error: error.message });
      }
    },
  };
}
