// chat-tab-new.js -- the dialog that makes a channel in a group.

import { h } from 'preact';
import { useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { peopleOf } from './chat-tab-model.js';
import { groupMembers, groupsForPicker } from './message-access-dialog-model.js';
import { GroupCombobox } from './group-picker.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Dialog } from './ui-dialog.js';
import { Button, Check, Input } from './ui-components.js';

const html = htm.bind(h);

export function NewChannelDialog({ snapshot, group: suggested = '', onCreate, onClose }) {
  const archived = new Set((snapshot?.groups || []).filter((entry) => entry.archived).map((entry) => entry.name));
  const groups = groupsForPicker(snapshot).filter((name) => !archived.has(name));
  const [form, setForm] = useState({ group: groups.includes(suggested) ? suggested : (groups.length === 1 ? groups[0] : ''), name: '', description: '', private: false });
  const [invited, setInvited] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const nameRef = useRef(null);
  const set = (patch) => setForm((old) => ({ ...old, ...patch }));
  const people = peopleOf(groupMembers(snapshot, form.group));
  const ready = !!form.group && !!form.name.trim();
  const submit = async () => {
    if (busy || !ready) return;
    setBusy(true);
    setError('');
    try {
      await onCreate({ ...form, name: form.name.trim(), description: form.description.trim(),
        agents: form.private ? people.filter(({ id }) => invited.includes(id)).map(({ id, name }) => ({ id, title: name })) : [] });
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
  return html`<${Dialog} id="chat-new-channel" dialogClass="cron-create-modal" title="New channel" onClose=${onClose} onSubmitHotkey=${submit}
    busy=${busy} dirty=${!!(form.name || form.description || invited.length)} confirmDiscard=${shellConfirmDiscard} initialFocusRef=${nameRef} error=${error} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${busy || !ready} busy=${busy} onClick=${submit}>${busy ? 'Creating…' : 'Create'}<//>`}>
    <div class="cron-create-row"><span class="cron-create-label">Group</span>
      <${GroupCombobox} groups=${groups} value=${form.group} onChange=${(group) => { set({ group }); setInvited([]); }} disabled=${busy} ariaLabel="Group of the new channel" /></div>
    <label class="cron-create-row"><span class="cron-create-label">Name</span>
      <${Input} domRef=${nameRef} name="chat-channel-name" value=${form.name} disabled=${busy} placeholder="for example checkout-bug" onInput=${(event) => set({ name: event.target.value })} onKeyDown=${onEnter} /></label>
    <label class="cron-create-row"><span class="cron-create-label">What for</span>
      <${Input} name="chat-channel-description" value=${form.description} disabled=${busy} placeholder="optional" onInput=${(event) => set({ description: event.target.value })} onKeyDown=${onEnter} /></label>
    <${Check} name="chat-channel-private" checked=${form.private} disabled=${busy} onChange=${(event) => set({ private: event.target.checked })}>Private: only you and the agents you invite can read it<//>
    ${form.private && html`<div class="chat-new-people" role="group" aria-label="Invite">
      ${people.map(({ id, name }) => html`<${Check} key=${id} name="chat-channel-invite" checked=${invited.includes(id)} disabled=${busy}
        onChange=${() => setInvited((ids) => (ids.includes(id) ? ids.filter((one) => one !== id) : [...ids, id]))}>${name}<//>`)}
      ${!people.length && html`<p class="ui-empty">${form.group ? 'This group has no agents to invite.' : 'Pick a group first.'}</p>`}
    </div>`}
  <//>`;
}
