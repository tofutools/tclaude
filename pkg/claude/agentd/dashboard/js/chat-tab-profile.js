// chat-tab-profile.js -- the form for what an agent or the operator says of themselves
// (docs/about.md): a dialog on the desktop, a sheet on the phone (phone-chat-sheets.js).

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { EmojiPicker } from './chat-tab-emoji.js';
import { useForm } from './chat-tab-manage.js';
import { authorLook, OPERATOR } from './chat-tab-model.js';
import { untilText } from './chat-tab-mute.js';
import { latelyIn } from './chat-tab-reactions.js';
import { aboutOf, FACE_COLORS, faceOf, facePart } from './faces.js';
import { requestJSON } from './request-json.js';
import { shellConfirmDiscard } from './shell-state.js';
import { Button, Input, Select, Textarea } from './ui-components.js';
import { Dialog } from './ui-dialog.js';

const html = htm.bind(h);

// Those of the daemon (db/about.go, aboutpic.go).
export const NAME_MAX = 40;
export const TEXT_MAX = 200;
export const STATUS_MAX = 60;
const FILE_MAX_MB = 10;

const inMinutes = (minutes) => (now) => new Date(now.getTime() + minutes * 60_000);
const midnightIn = (days) => (now) => new Date(now.getFullYear(), now.getMonth(), now.getDate() + days);
// ENDS are when a status can end, from now on. A week ends with its Sunday.
export const ENDS = [
  { key: '', label: 'No end' },
  { key: '30m', label: 'For 30 minutes', at: inMinutes(30) },
  { key: '1h', label: 'For an hour', at: inMinutes(60) },
  { key: '4h', label: 'For 4 hours', at: inMinutes(240) },
  { key: 'day', label: 'Today', at: midnightIn(1) },
  { key: 'week', label: 'This week', at: (now) => midnightIn(((7 - now.getDay()) % 7) + 1)(now) },
];
const KEPT = 'kept';

async function refreshSnapshot() { await (await import('./refresh.js')).refresh(); }

const addressOf = (id, rest = '') => `/v1/about/${encodeURIComponent(id)}${rest}`;
export const profileApi = {
  change: (id, body) => requestJSON(addressOf(id), { method: 'PATCH', body }),
  // The image goes as it is.
  upload: (id, file) => requestJSON(addressOf(id, '/picture'), { method: 'POST',
    fetchImpl: (url, init) => globalThis.fetch(url, { ...init, headers: { 'Content-Type': 'application/octet-stream' }, body: file }) }),
};

export async function clearStatus({ notify, api = profileApi, refresh = refreshSnapshot }) {
  try { await api.change(OPERATOR, { status: {} }); await refresh(); } catch (error) { notify(error.message, true); }
}

export const profileTitle = ({ id, name }) => (id === OPERATOR ? 'Your profile' : `Edit profile of ${name}`);

// useProfile is the form. Only what was changed in it is sent, and a change of others stays.
export function useProfile({ of: { id }, onDone, api = profileApi, refresh = refreshSnapshot }) {
  const [was] = useState(() => aboutOf(id));
  const [name, setName] = useState(was.name || '');
  const [text, setText] = useState(was.about || '');
  const [sign, setSign] = useState(was.status?.emoji || '');
  const [words, setWords] = useState(was.status?.text || '');
  const [end, setEnd] = useState(was.status?.until ? KEPT : '');
  // picked is another picture: { emoji, color }, { file, src }, or { none }.
  const [picked, setPicked] = useState(null);
  const [refused, setRefused] = useState('');
  useEffect(() => () => { if (picked?.src) globalThis.URL.revokeObjectURL?.(picked.src); }, [picked]);
  const status = { emoji: sign, text: words.trim() };
  const statusChanged = sign !== (was.status?.emoji || '') || status.text !== (was.status?.text || '') || end !== (was.status?.until ? KEPT : '');
  const until = () => (end === KEPT ? was.status.until : ENDS.find(({ key }) => key === end).at?.(new Date()).toISOString());
  const change = () => ({
    ...(name.trim() !== (was.name || '') ? { name: name.trim() } : {}),
    ...(text.trim() !== (was.about || '') ? { about: text.trim() } : {}),
    ...(picked?.none ? { emoji: '', picture: '' } : picked?.emoji ? { emoji: picked.emoji, color: picked.color } : {}),
    ...(!statusChanged ? {} : { status: sign || status.text ? { ...status, ...(end ? { until: until() } : {}) } : {} }),
  });
  const dirty = !!picked || Object.keys(change()).length > 0;
  const form = useForm(async () => {
    const body = change();
    // The image first: it is what can be refused, and then nothing is changed yet.
    if (picked?.file) await api.upload(id, picked.file);
    if (Object.keys(body).length) await api.change(id, body);
    await refresh();
  }, onDone);
  const face = picked?.none ? null : picked || faceOf(id, true);
  return {
    ...form, error: form.error || refused, dirty, ready: dirty, own: id === OPERATOR, face,
    name, setName, text, setText, sign, setSign, words, setWords, end, setEnd,
    ends: [...(was.status?.until ? [{ key: KEPT, label: untilText(was.status).replace(/^u/, 'U') }] : []), ...ENDS],
    setEmoji: (emoji) => { setRefused(''); setPicked({ emoji, color: face?.color || 'blue' }); },
    setColor: (color) => setPicked({ emoji: face.emoji, color }),
    setFile: (file) => {
      if (!file) return;
      if (file.size > FILE_MAX_MB * 1024 * 1024) { setRefused(`A picture has at most ${FILE_MAX_MB} MB.`); return; }
      setRefused('');
      setPicked({ file, src: globalThis.URL.createObjectURL(file) });
    },
    clearFace: () => { setRefused(''); setPicked(faceOf(id) ? { none: true } : null); },
  };
}

const Count = ({ text, max }) => html`<small>${[...text].length} / ${max}</small>`;

export function ProfileFields({ of, form, phone = false, nameRef = null }) {
  const file = useRef(null);
  // One choice of emojis at a time is open: that of the picture, or of the status.
  const [picking, setPicking] = useState('');
  const opener = useRef(null);
  const { own, face, busy } = form;
  const lately = latelyIn();
  const shown = face ? facePart(face) : { look: `chat-avatar-${authorLook(of.id, of.name).look}`, inside: authorLook(of.id, of.name).initials };
  const picker = (what, onPick) => picking === what && html`<div class=${`chat-profile-emoji${phone ? ' phone-chat-emoji' : ''}`} onKeyDown=${(event) => { if (event.key === 'Enter') event.stopPropagation(); }}><${EmojiPicker} phone=${phone} lately=${lately.all()} onPick=${(emoji) => { setPicking(''); if (!phone) opener.current?.focus(); lately.note(emoji); onPick(emoji); }} /></div>`;
  const toggle = (what) => (event) => { opener.current = event.currentTarget; setPicking(picking === what ? '' : what); };
  const value = (set) => (event) => set(event.currentTarget.value);
  return html`<div class="chat-profile">
    <div class="chat-profile-face"><span class=${`chat-avatar chat-avatar-large ${shown.look}`} style=${shown.style} aria-hidden="true">${shown.inside}</span>
      <div><div class="chat-profile-buttons">
          <input ref=${file} type="file" name="chat-profile-image" hidden accept="image/png,image/jpeg,image/webp" onChange=${(event) => { form.setFile(event.currentTarget.files?.[0]); event.currentTarget.value = ''; }} />
          <${Button} disabled=${busy} onClick=${() => file.current.click()}>${phone ? 'Image…' : 'Upload an image…'}<//>
          <${Button} disabled=${busy} pressed=${picking === 'face'} onClick=${toggle('face')}>${phone ? 'Emoji…' : 'An emoji…'}<//>
          ${face && html`<${Button} variant="ghost" disabled=${busy} onClick=${form.clearFace}>Remove<//>`}</div>
        ${face?.emoji ? html`<div class="chat-profile-colors" role="group" aria-label="Colour behind the emoji">${FACE_COLORS.map((color) => html`<button key=${color} data-ui-exempt type="button" aria-label=${color} title=${color} aria-pressed=${face.color === color} disabled=${busy} style=${`background:var(--face-${color})`} onClick=${() => form.setColor(color)}></button>`)}</div>`
          : html`<p class="chat-manage-note">PNG, JPEG or WebP. It is cut to a square.</p>`}</div></div>
    ${picker('face', form.setEmoji)}
    ${own && html`<label><span>Name <${Count} text=${form.name} max=${NAME_MAX} /></span><${Input} domRef=${nameRef} name="chat-profile-name" maxLength=${NAME_MAX} value=${form.name} disabled=${busy} placeholder="operator" autocomplete="off" onInput=${value(form.setName)} /></label>
      <p class="chat-manage-note">In place of “operator”. Agents see “${form.name.trim() || 'Kari'} (operator)”; @operator ${form.name.trim() ? `and @${form.name.trim()} both reach` : 'reaches'} you.</p>`}
    <label><span>About ${own ? 'you' : 'it'} <${Count} text=${form.text} max=${TEXT_MAX} /></span><${Textarea} name="chat-profile-about" rows="3" maxLength=${TEXT_MAX} value=${form.text} disabled=${busy} onInput=${value(form.setText)} /></label>
    <div class="chat-profile-label">Status</div>
    <div class="chat-profile-status">
      <${Button} disabled=${busy} pressed=${picking === 'status'} aria-label=${form.sign ? `Emoji of the status: ${form.sign}` : 'Emoji of the status'} onClick=${toggle('status')}>${form.sign || '☺'}<//>
      <${Input} name="chat-profile-status" maxLength=${STATUS_MAX} value=${form.words} disabled=${busy} placeholder="What is going on" aria-label="Status" autocomplete="off" onInput=${value(form.setWords)} />
      <${Select} name="chat-profile-until" aria-label="When the status ends" value=${form.end} disabled=${busy || !(form.sign || form.words.trim())} onChange=${value(form.setEnd)}>${form.ends.map(({ key, label }) => html`<option key=${key} value=${key}>${label}</option>`)}<//>
      ${(form.sign || form.words) && html`<${Button} variant="ghost" disabled=${busy} aria-label="Clear the status" title="Clear the status" onClick=${() => { form.setSign(''); form.setWords(''); }}>✕<//>`}</div>
    ${picker('status', form.setSign)}
    ${own && html`<p class="chat-manage-note">Agents see it with the answer when they ask you something.</p>`}
  </div>`;
}

export function ProfileDialog({ of, onClose, ...rest }) {
  const first = useRef(null);
  const form = useProfile({ of, onDone: onClose, ...rest });
  return html`<${Dialog} id="chat-profile" dialogClass="cron-create-modal" title=${profileTitle(of)} onClose=${onClose} onSubmitHotkey=${() => { if (form.ready) void form.submit(); }}
    busy=${form.busy} dirty=${form.dirty} confirmDiscard=${shellConfirmDiscard} initialFocusRef=${form.own ? first : undefined} error=${form.error} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${form.busy || !form.ready} busy=${form.busy} onClick=${form.submit}>${form.busy ? 'Saving…' : 'Save'}<//>`}>
    <${ProfileFields} of=${of} form=${form} nameRef=${first} />
  <//>`;
}
