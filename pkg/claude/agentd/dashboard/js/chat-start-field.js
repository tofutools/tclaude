// chat-start-field.js -- where the task of a new agent becomes a thread in the chat: the field
// "Chat thread" of both spawn forms, and the group's setting for it.
//
//   useChatPlaces     what can be chosen for a group, null with the chat off
//   ChatStartSelect   the choice: '' (the group's), 'none', a channel's id, or a thread's
//   ChatPlaceSetting  the group's own: '' for its main channel, 'none', or a channel's id

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { NO_THREAD, placeOptions } from './chat-start-model.js';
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

export function ChatStartSelect({ id, answer, value, thread = null, hasText, disabled = false, onChange, className = '' }) {
  const options = placeOptions(answer, { thread });
  const own = value === answer.default; // the group's, which is the choice ''
  const known = own || options.flatMap((entry) => entry.options || [entry]).some((entry) => entry.value === value);
  // A channel of the group before is not this one's.
  useEffect(() => { if (!known) onChange(''); }, [known]);
  const now = known && !own ? value : '';
  const draw = (entry) => html`<option key=${entry.value} value=${entry.value} selected=${entry.value === now}>${entry.label}</option>`;
  return html`<${Select} id=${id} class=${className} value=${now} disabled=${disabled || (!hasText && !thread)} onChange=${(event) => onChange(event.currentTarget.value)}>
    ${options.map((entry) => (entry.options ? html`<optgroup key=${entry.label} label=${entry.label}>${entry.options.map(draw)}</optgroup>` : draw(entry)))}
  <//>`;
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
