// chat-tab-rename.js -- the form that gives a thread a name of its own, or takes it away. In a
// dialog here, and in a sheet on the phone (phone-chat-sheets.js).

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { signal } from '@preact/signals';
import { useForm } from './chat-tab-manage.js';
import { postLine } from './chat-tab-model.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Dialog } from './ui-dialog.js';
import { Button, Input } from './ui-components.js';

const html = htm.bind(h);

// As the daemon has it, in characters.
export const NAME_MAX = 120;

// renaming is the first post of the thread that is given a name.
export const renaming = signal(null);

export function useRename({ post, actions, onDone }) {
  const before = post.state?.name || '';
  const [name, setName] = useState(before);
  const dirty = name.trim() !== before;
  const long = [...name.trim()].length > NAME_MAX;
  const form = useForm(async () => { if (dirty) await actions.renameThread(post.id, name.trim()); }, onDone);
  return { ...form, name, setName, dirty, ready: !long, error: long ? `At most ${NAME_MAX} characters.` : form.error };
}

export function RenameFields({ post, rename, inputRef }) {
  const onKeyDown = (event) => {
    if (event.key !== 'Enter' || event.isComposing || event.ctrlKey || event.metaKey || !rename.ready) return;
    event.preventDefault();
    void rename.submit();
  };
  return html`<label class="cron-create-row"><span class="cron-create-label">Name</span>
      <${Input} domRef=${inputRef} name="chat-thread-name" value=${rename.name} placeholder=${postLine({ ...post, state: null })} disabled=${rename.busy} autocomplete="off"
        onInput=${(event) => rename.setName(event.currentTarget.value)} onKeyDown=${onKeyDown} /></label>
    <p class="chat-manage-note">Without a name the thread goes by the first line of its first post. The post stays as it is.</p>`;
}

function Rename({ post, actions, onClose }) {
  const input = useRef(null);
  const rename = useRename({ post, actions, onDone: onClose });
  return html`<${Dialog} id="chat-rename-thread" dialogClass="cron-create-modal" title="Rename the thread" onClose=${onClose} onSubmitHotkey=${rename.submit}
    busy=${rename.busy} dirty=${rename.dirty} confirmDiscard=${shellConfirmDiscard} initialFocusRef=${input} error=${rename.error} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${rename.busy || !rename.ready} busy=${rename.busy} onClick=${rename.submit}>${rename.busy ? 'Saving…' : 'Save'}<//>`}>
    <${RenameFields} post=${post} rename=${rename} inputRef=${input} />
  <//>`;
}

export function RenameDialog({ actions }) {
  const post = renaming.value;
  const close = () => { renaming.value = null; };
  useEffect(() => close, []);
  return post && html`<${Rename} key=${post.id} post=${post} actions=${actions} onClose=${close} />`;
}
