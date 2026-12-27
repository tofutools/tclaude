// chat-start-field.js -- where the task of a new agent becomes a thread in the chat: the field
// "Chat thread" of both spawn forms, and the group's setting for it.
//
//   useChatPlaces     what can be chosen for a group, null with the chat off
//   ChatStartField    the choice with a mark beside it that says what comes of it
//   ChatStartSelect   the choice: '' (the group's), 'none', a channel's id, or a thread's
//   ChatPlaceSetting  the group's own: '' for its main channel, 'none', or a channel's id

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { chatStartHint, NO_THREAD, noThread, placeOptions, whoReads } from './chat-start-model.js';
import { HelpDisclosure } from './help-field.js';
import { requestJSON } from './request-json.js';
import { Select } from './ui-components.js';

const html = htm.bind(h);

export const loadChatPlaces = (group, fetchImpl) => requestJSON(`/v1/chat/places?${new URLSearchParams({ group })}`, { fetchImpl });

// useChatPlaces asks for the group's again when that changes. Without an answer there is no
// field, and the daemon does what the group's setting says.
export function useChatPlaces(group, { on = true, load = loadChatPlaces } = {}) {
  const [answer, setAnswer] = useState({ group: '', places: null });
  useEffect(() => {
    if (!on || !group) return undefined;
    let live = true;
    Promise.resolve(load(group)).then((places) => { if (live) setAnswer({ group, places: places?.places ? places : null }); }, () => { if (live) setAnswer({ group, places: null }); });
    return () => { live = false; };
  }, [group, on]);
  return on && answer.group === group ? answer.places : null;
}

export function ChatStartSelect({ id, answer, value, thread = null, disabled = false, onChange, className = '', describedBy = null }) {
  const options = placeOptions(answer, { thread });
  const own = value === answer.default; // the group's, which is the choice ''
  const known = own || options.flatMap((entry) => entry.options || [entry]).some((entry) => entry.value === value);
  // A channel of the group before is not this one's.
  useEffect(() => { if (!known) onChange(''); }, [known]);
  const now = known && !own ? value : '';
  const draw = (entry) => html`<option key=${entry.value} value=${entry.value} selected=${entry.value === now}>${entry.label}</option>`;
  return html`<${Select} id=${id} class=${className} value=${now} disabled=${disabled} aria-describedby=${describedBy} onChange=${(event) => onChange(event.currentTarget.value)}>
    ${options.map((entry) => (entry.options ? html`<optgroup key=${entry.label} label=${entry.label}>${entry.options.map(draw)}</optgroup>` : draw(entry)))}
  <//>`;
}

// files is how many are attached, again whether a form that failed has nothing new. open and
// setOpen say which help of the form shows, by its field's id.
export function ChatStartField({ id, answer, value, thread, hasText, files, again, open, setOpen, ...rest }) {
  const readers = whoReads(value, hasText, answer);
  return html`<div class="chat-start-field"><div class="spawn-field-with-help">
    <${ChatStartSelect} id=${id} answer=${answer} value=${value} thread=${thread} describedBy=${`${id}-hint`} ...${rest} />
    <${HelpDisclosure} id=${id} label="Chat thread" hover help=${chatStartHint(value, hasText, answer, files, again)} warn=${noThread(value, hasText, again)} open=${open === id} setOpen=${setOpen} />
  </div>
  ${readers && html`<div class="spawn-field-hint ui-hint chat-start-readers">${readers}</div>`}</div>`;
}

export function ChatPlaceSetting({ id, answer, value, onChange }) {
  const main = answer.places.find((place) => place.kind === 'main' && !place.linked);
  const parts = placeOptions({ ...answer, places: answer.places.filter((place) => place !== main) }, { standard: false });
  const known = !value || value === NO_THREAD || parts.some((part) => part.options.some((entry) => entry.value === value));
  const draw = (entry) => html`<option key=${entry.value} value=${entry.value} selected=${entry.value === value}>${entry.label}</option>`;
  return html`<${Select} id=${id} value=${value} onChange=${(event) => onChange(event.currentTarget.value)}>
    ${draw({ value: '', label: `The main channel, # ${answer.group}` })}
    ${draw({ value: NO_THREAD, label: 'No thread, give agents their task directly' })}
    ${!known && draw({ value, label: 'A channel that is not there any more' })}
    ${parts.map((part) => html`<optgroup key=${part.label} label=${part.label}>${part.options.map(draw)}</optgroup>`)}
  <//>`;
}
