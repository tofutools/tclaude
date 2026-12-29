// chat-start-field.js -- where the task of a new agent becomes a thread in the chat: the field
// "Chat thread" of both spawn forms, and the group's setting for it.
//
//   useChatPlaces     what can be chosen for a group, null with the chat off
//   ChatStartField    the choice with a line under it that says what comes of it
//   ChatStartSelect   the choice, by searching: '' (the group's), 'none', a channel's id, or a thread's
//   ChatPlaceSetting  the group's own: '' for its main channel, 'none', or a channel's id

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { chatStartHint, isThreadID, NO_THREAD, OWN, placeItems, placeOptions, PLACES_SHOWN, whoReads } from './chat-start-model.js';
import { postTitle } from './chat-tab-model.js';
import { ChoiceCombobox } from './choice-combobox.js';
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

const NOTHING = { searching: 'Searching the threads…', failed: 'No channel has that in its name, and the threads could not be searched.' };
// The words to search for: a title that Tab filled in is cut in its last word.
const wordsOf = (text) => text.trim().replace(/\S*…$/, '').trim();

export const loadChatThreads = (group, words, fetchImpl) => requestJSON(`/v1/chat/places/threads?${new URLSearchParams({ group, q: words })}`, { fetchImpl });

// useThreads are the group's open threads for what is typed: the newest few first, and the others
// by searching. It asks once the field is used, or when it has to name the thread wanted. names has
// every one seen so far.
function useThreads(group, { on, load, wanted }) {
  const [asked, setAsked] = useState(null); // the words, null before the field is used
  const [threads, setThreads] = useState([]);
  const [phase, setPhase] = useState('');
  const names = useRef(new Map()).current;
  const latest = useRef(0);
  useEffect(() => { setThreads([]); setAsked(null); }, [group]);
  const words = asked ?? (wanted && !names.has(wanted) ? wanted : null);
  useEffect(() => {
    if (!on || words === null) return undefined;
    const mine = ++latest.current;
    setPhase('searching');
    const timer = setTimeout(() => {
      Promise.resolve(load(group, words)).then((answer) => {
        for (const { id, title } of answer?.threads || []) names.set(id, postTitle(title) || title);
        if (mine === latest.current) { setThreads(answer?.threads || []); setPhase(''); }
      }, () => { if (mine === latest.current) setPhase('failed'); }); // The channels can be chosen all the same.
    }, words && asked !== null ? 200 : 0);
    return () => clearTimeout(timer);
  }, [group, on, words]);
  return { threads, names, phase, ask: setAsked };
}

// ChatStartSelect is a field with search. '' has a row of its own, the first or, in a form that was
// opened on a thread, the second.
export function ChatStartSelect({ id, answer, value, thread = null, disabled = false, onChange, className = '', describedBy = null, loadThreads = loadChatThreads }) {
  const [typed, setTyped] = useState('');
  const toName = isThreadID(value) && value !== thread?.id;
  const { threads, names, phase, ask } = useThreads(answer.group, { on: !answer.there, load: loadThreads, wanted: toName ? value : '' });
  const own = answer.default || OWN;
  // What was chosen by its name keeps it, also when a failed start gives the thread another.
  const items = placeItems(answer, { thread: thread && names.has(thread.id) ? { ...thread, title: names.get(thread.id) } : thread, threads, names, value, all: !!typed.trim() });
  // All channels, but of the threads only the chosen one: the others may be on no screen.
  const offers = placeItems(answer, { thread, names, value, all: true });
  const now = value || own;
  const known = isThreadID(value) || items.some((item) => item.key === now);
  // A channel of the group before is not this one's.
  useEffect(() => { if (!known) onChange(''); }, [known]);
  const first = items.find((item) => item.key === own);
  return html`<${ChoiceCombobox} id=${id} className=${className} value=${known ? now : own} items=${items} offers=${offers} disabled=${disabled} ariaLabel="Chat thread"
    noneLabel=${known && now !== own ? first.label : ''} missing="a thread" cap=${PLACES_SHOWN} placeholder="Type to find a channel or a thread…" emptyHint=${NOTHING[phase] || 'No channel or open thread has that in its name.'}
    inputAttrs=${{ 'aria-describedby': describedBy }} attrs=${{ onFocusIn: () => ask((was) => was ?? '') }}
    onQuery=${(text) => { setTyped(text); ask(wordsOf(text)); }} onChange=${(key) => onChange(key === own ? '' : key)} />`;
}

// files is how many are attached, again whether a form that failed has nothing new.
export function ChatStartField({ id, answer, value, thread, hasText, files, again, ...rest }) {
  const readers = whoReads(value, hasText, answer);
  return html`<div class="chat-start-field">
    <${ChatStartSelect} id=${id} answer=${answer} value=${value} thread=${thread} describedBy=${`${id}-hint`} ...${rest} />
    <div id=${`${id}-hint`} class="spawn-field-hint ui-hint" aria-live="polite">${chatStartHint(value, hasText, answer, files, again)}${readers && html` <span class="chat-start-readers">${readers}</span>`}</div>
  </div>`;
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
