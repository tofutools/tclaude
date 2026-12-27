// chat-tab-new.js -- the dialog that makes a channel, in a group or in none.

import { h } from 'preact';
import { useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { stewardNow, STEWARD, whoAsked, WhoField } from './chat-tab-who.js';
import { groupsForPicker } from './message-access-dialog-model.js';
import { GroupCombobox } from './group-picker.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Dialog } from './ui-dialog.js';
import { Button, Check, Input } from './ui-components.js';

const html = htm.bind(h);

// What stands for no group in the choice of one: a group's name has no slash at its start.
export const NO_GROUP = '/';

// whoNote says who can read the channel.
function whoNote({ where, private: closed }) {
  if (where === NO_GROUP) return 'Only you and those in it can read it. You can add more at any time.';
  if (!where) return '';
  return closed ? 'Only you and those in it can read it. Those from outside the group see nothing else of it.'
    : `Everyone in ${where} is in it anyway. Add others here: they can read and write in this channel, and nowhere else in ${where}.`;
}

// where is a group, or NO_GROUP. The Steward is in it unless taken off.
export function NewChannelDialog({ snapshot, where: suggested = '', onCreate, onClose }) {
  const archived = new Set((snapshot?.groups || []).filter((entry) => entry.archived).map((entry) => entry.name));
  const groups = groupsForPicker(snapshot).filter((name) => !archived.has(name));
  const places = useMemo(() => [{ value: NO_GROUP, label: 'In no group', keywords: 'none without' }, ...groups], [groups.join('\n')]);
  const [first] = useState(() => (stewardNow(snapshot) ? [STEWARD] : []));
  const [form, setForm] = useState({ where: suggested === NO_GROUP || groups.includes(suggested) ? suggested : (groups.length === 1 ? groups[0] : ''), name: '', description: '', private: false });
  const [who, setWho] = useState(first);
  const typed = useRef('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const nameRef = useRef(null);
  const set = (patch) => setForm((old) => ({ ...old, ...patch }));
  const alone = form.where === NO_GROUP;
  const ready = !!form.where && !!form.name.trim();
  const submit = async () => {
    if (busy || !ready) return;
    if (typed.current) { setError(`“${typed.current}” is not chosen yet: pick it in the list, or clear it.`); return; }
    setBusy(true);
    setError('');
    try {
      await onCreate({ name: form.name.trim(), description: form.description.trim(), ...(alone ? { no_group: true } : { group: form.where, private: form.private }), ...whoAsked(who) });
      onClose();
    } catch (cause) {
      setError(cause.message);
      setBusy(false);
    }
  };
  const onEnter = (event) => {
    if (event.key !== 'Enter' || event.isComposing || event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    void submit();
  };
  return html`<${Dialog} id="chat-new-channel" dialogClass="cron-create-modal" title=${`New channel in ${alone ? 'no group' : form.where || 'a group'}`} onClose=${onClose} onSubmitHotkey=${submit}
    busy=${busy} dirty=${!!(form.name || form.description || who.join() !== first.join())} confirmDiscard=${shellConfirmDiscard} initialFocusRef=${nameRef} error=${error} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${busy || !ready} busy=${busy} onClick=${submit}>${busy ? 'Creating…' : 'Create'}<//>`}>
    <div class="cron-create-row"><span class="cron-create-label">Where</span>
      <${GroupCombobox} groups=${places} value=${form.where} onChange=${(where) => set({ where })} disabled=${busy} ariaLabel="Where: a group, or in no group" /></div>
    <label class="cron-create-row"><span class="cron-create-label">Name</span>
      <${Input} domRef=${nameRef} name="chat-channel-name" value=${form.name} disabled=${busy} placeholder="for example checkout-bug" onInput=${(event) => set({ name: event.target.value })} onKeyDown=${onEnter} /></label>
    <label class="cron-create-row"><span class="cron-create-label">What for</span>
      <${Input} name="chat-channel-description" value=${form.description} disabled=${busy} placeholder="optional" onInput=${(event) => set({ description: event.target.value })} onKeyDown=${onEnter} /></label>
    ${!alone && html`<${Check} name="chat-channel-private" checked=${form.private} disabled=${busy} onChange=${(event) => set({ private: event.target.checked })}>Private: only you and those you add can read it<//>`}
    <div class="cron-create-row chat-who-row"><span class="cron-create-label">Who is in it</span>
      <div class="chat-who-side"><${WhoField} snapshot=${snapshot} value=${who} onChange=${setWho} onTyped=${(text) => { typed.current = text; }} disabled=${busy} />
        <p class="chat-manage-note">${whoNote(form)}</p></div></div>
  <//>`;
}
