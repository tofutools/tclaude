// chat-tab-actions.js -- what the operator does in the chat: writing, changing
// and deleting posts, marking a thread done. Each fetches
// what it changed right after. One that fails throws for the form that asked,
// or says so in a toast where there is no form.

import { uploadAttachments } from './message-access-dialog-actions.js';
import { shellConfirm, shellToast } from './shell-state.js';

const quoted = (names) => names.map((name) => (name.startsWith('@') ? name : `@${name}`)).join(', ');

export function createChatActions({ api, state, notify = shellToast, confirm = shellConfirm, upload = uploadAttachments, takesFiles = false }) {
  const said = (answer) => {
    if (answer?.unresolved?.length) notify(`Sent, but nobody was reached as ${quoted(answer.unresolved)}: no such name here, or several have it.`, true);
  };
  const orToast = async (run) => {
    try {
      await run();
      await state.refresh();
    } catch (error) {
      notify(error.message, true);
    }
  };
  return {
    takesFiles,
    notify,
    async send({ files = [], ...draft }) {
      // A pasted file has its name in the list only.
      const token = files.length ? await upload(files.map(({ file, name }) => (file.name === name ? file : new File([file], name, { type: file.type })))) : '';
      if (files.length && !token) throw new Error('The files could not be uploaded.');
      const answer = await api.post({ ...draft, token }).catch((error) => {
        // Without an answer of the daemon's own nobody knows whether it has it.
        throw Object.assign(error, { unsure: !error.status || error.status >= 500 });
      });
      said(answer);
      void state.refresh();
      return answer;
    },
    async edit(post, body) {
      said(await api.edit(post.id, body));
      void state.refresh();
    },
    async remove(post) {
      const ok = await confirm({ title: 'Delete this post?', body: 'Its text and files are removed for good. Answers to it stay.', okLabel: 'Delete' });
      if (ok) await orToast(() => api.remove(post.id));
    },
    setDone: (thread, done) => orToast(() => api.setDone(thread, done)),
  };
}
