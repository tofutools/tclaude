// chat-tab-mute.js -- the operator's own mutes: a channel, a direct message, a thread, a
// group with all in it or all of a linked machine, for a while or until it is taken off. The
// daemon keeps them and
// counts nothing in what is muted (docs/chat-reference.md); here they are shown, set and taken off.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { clockTime, isDirect } from './chat-tab-model.js';
import { Button, Input } from './ui-components.js';
import { Dialog } from './ui-dialog.js';

const html = htm.bind(h);

export const NO_MUTES = { groups: [], threads: [], machines: [] };

// untilText: "until 15:30", "until tomorrow 08:00", "until Fri 2 Jan 08:00".
export function untilText({ until } = {}, now = Date.now()) {
  if (!until) return 'until you unmute it';
  const at = new Date(until);
  const day = new Date(now);
  if (at.toDateString() === day.toDateString()) return `until ${clockTime(until)}`;
  day.setDate(day.getDate() + 1);
  if (at.toDateString() === day.toDateString()) return `until tomorrow ${clockTime(until)}`;
  return `until ${at.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', ...(at.getFullYear() === new Date(now).getFullYear() ? {} : { year: 'numeric' }) })} ${clockTime(until)}`;
}

// withOf is the group or the linked machine that a mute is of as a whole, or ''.
export const withOf = (mute) => (mute?.from === 'group' ? mute.group : mute?.from === 'machine' ? mute.machine : '');

export const muteText = (mute) => `Muted ${withOf(mute) ? `with ${withOf(mute)} ` : ''}${untilText(mute)}`;

// mutedBy is the group whose mute a group's row shows: its own, or one above it. The
// row opens the form for that one, which has Unmute.
export const mutedBy = (node) => node.mute?.group || node.group;

// longer is the one of two mutes that lasts longest. Either can be missing.
export function longer(a, b) {
  if (!a || !b) return a || b || null;
  return !a.until || (b.until && new Date(a.until) >= new Date(b.until)) ? a : b;
}

export const MuteBell = ({ mute }) => (mute ? html`<span class="chat-muted-bell" role="img" aria-label=${muteText(mute)} title=${muteText(mute)}><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 9.5a6 6 0 0 1 10-4.4M18 10c0 5 2 6.5 2 6.5H8M10 20a2.2 2.2 0 0 0 4 0M3.5 3.5l17 17M6 10c0 3.6-1 5.4-1.7 6.2" /></svg></span>` : null);

const targetOf = (mute, channel) => (withOf(mute) ? { kind: mute.from, id: withOf(mute), name: `All of ${withOf(mute)}` } : { kind: 'channel', id: channel.id, name: channel.name });

// muteItems are the entries of a channel's menus. onMute opens the form. A direct message
// has a channel to mute only with its first post.
export function muteItems({ channel, actions, onMute, what = '' }) {
  if (!channel || !actions.mute || !onMute || channel.along || channel.read_only || (isDirect(channel) && !channel.version)) return [];
  const { mute } = channel;
  if (!mute) return [{ key: 'mute', label: `Mute${what && ` ${what}`}…`, run: onMute }];
  return [
    { key: 'unmute', label: withOf(mute) ? `Unmute ${withOf(mute)}` : `Unmute${what && ` ${what}`}`, run: () => actions.unmute(targetOf(mute, channel)) },
    { key: 'mute', label: `${muteText(mute)}…`, run: onMute },
  ];
}

// mutesThere: the target is on a linked machine. A group's id is its name, which can have an "@".
export const mutesThere = ({ kind, id }) => kind === 'machine' || (kind !== 'group' && id.includes('@'));

// machineMute is the mute of a linked machine as a whole.
export const machineMute = (mutes, machine) => mutes?.machines?.find((mute) => mute.machine === machine) || null;

// targetsOf are what the form can mute, with the mute of each: { kind, id, label, name, mute }.
// what is { channel }, { thread, channel }, { group } or { machine }.
export function targetsOf({ channel = null, thread = '', group = '', machine = channel?.machine || '' }, mutes = NO_MUTES) {
  if (thread) return [{ kind: 'thread', id: thread, label: 'This thread', name: 'The thread', mute: mutes.threads.find((one) => one.thread === thread) }];
  if (machine) {
    return [
      channel && { kind: 'channel', id: channel.id, label: 'This channel', name: channel.name, mute: channel.mute?.from === 'channel' ? channel.mute : null },
      { kind: 'machine', id: machine, label: `All of ${machine}`, name: `All of ${machine}`, mute: machineMute(mutes, machine) },
    ].filter(Boolean);
  }
  const all = group || channel?.mute?.group || (channel && !isDirect(channel) && !channel.group_deleted && channel.group) || '';
  return [
    channel && { kind: 'channel', id: channel.id, label: isDirect(channel) ? 'This conversation' : 'This channel', name: channel.name, mute: channel.mute?.from === 'channel' ? channel.mute : null },
    all && { kind: 'group', id: all, label: `All of ${all}`, name: `All of ${all}`, mute: mutes.groups.find((one) => one.group === all) },
  ].filter(Boolean);
}

export function tomorrowAt8(now = Date.now()) {
  const at = new Date(now);
  at.setDate(at.getDate() + 1);
  at.setHours(8, 0, 0, 0);
  return at.toISOString();
}

const TIMES = [
  { label: '30 minutes', when: () => ({ for: '30m' }) },
  { label: '1 hour', when: () => ({ for: '1h' }) },
  { label: '4 hours', when: () => ({ for: '4h' }) },
  { label: 'Until tomorrow 08:00', when: () => ({ until: tomorrowAt8() }) },
  { label: '1 week', when: () => ({ for: '1w' }) },
  { label: 'Until I unmute it', when: () => ({}) },
];

// MuteFields is the form: each time is a button that mutes and is done.
export function MuteFields({ of, mutes, actions, onDone }) {
  const targets = targetsOf(of, mutes);
  const [chosen, setChosen] = useState(withOf(of.channel?.mute) ? of.channel.mute.from : targets[0].kind);
  const [own, setOwn] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const target = targets.find(({ kind }) => kind === chosen) || targets[0];
  const isThere = mutesThere(target);
  const act = async (run) => {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      await run();
      onDone();
    } catch (cause) {
      setError(cause.message);
      setBusy(false);
    }
  };
  const until = own && !Number.isNaN(new Date(own).getTime()) ? new Date(own) : null;
  return html`<div class="chat-mute">
    ${targets.length > 1 && html`<div class="ui-seg" role="group" aria-label="What to mute">${targets.map(({ kind, label }) => html`<${Button} key=${kind} size="sm" class=${kind === target.kind ? 'active' : ''} pressed=${kind === target.kind} disabled=${busy} onClick=${() => setChosen(kind)}>${label}<//>`)}</div>`}
    ${target.kind === 'group' && html`<p class="chat-manage-note">With all its channels, later ones too, and its subgroups.</p>`}
    ${target.kind === 'machine' && html`<p class="chat-manage-note">With all its groups and channels, later ones too.</p>`}
    ${target.mute && html`<p class="chat-mute-now"><span>Muted ${untilText(target.mute)}.</span> <${Button} size="sm" variant="primary" disabled=${busy} onClick=${() => act(() => actions.setMute(target, null))}>Unmute<//></p>`}
    <div class="chat-mute-times" role="group" aria-label="For how long">${TIMES.map(({ label, when }) => html`<${Button} key=${label} disabled=${busy} onClick=${() => act(() => actions.setMute(target, when()))}>${label}<//>`)}</div>
    <label class="chat-mute-own"><span>Until</span><${Input} type="datetime-local" name="chat-mute-until" value=${own} disabled=${busy} onInput=${(event) => setOwn(event.currentTarget.value)} />
      <${Button} disabled=${busy || !until || until <= Date.now()} onClick=${() => act(() => actions.setMute(target, { until: until.toISOString() }))}>Mute<//></label>
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    <p class="chat-manage-note">${isThere ? 'No sound and nothing on your phone, and no number but for a question to you. What is for you still stands in Waiting for you. The other machine isn’t told.' : html`No number, no sound and nothing on your phone. A post that names you or asks you still gets its number here. After it, what came meanwhile is new.`}</p>
  </div>`;
}

export const muteTitle = (of) => `Mute ${of.thread ? 'the thread' : of.group || of.machine || of.channel.name}`;

// MuteButton stands at the top of a thread, or of what is open on another machine.
export const MuteButton = ({ mute, what, onMute }) => html`<${Button} size="sm" class="chat-thread-mute" pressed=${!!mute} title=${mute ? muteText(mute) : `Mute this ${what}…`} aria-label=${mute ? `${muteText(mute)}: change it` : `Mute this ${what}`} onClick=${onMute}>${mute ? html`<${MuteBell} mute=${mute} />` : 'Mute'}<//>`;

export function MuteDialog({ of, mutes, actions, onClose }) {
  return html`<${Dialog} id="chat-mute" dialogClass="cron-create-modal chat-mute-dialog" title=${muteTitle(of)} onClose=${onClose} cancel="Close">
    <${MuteFields} of=${of} mutes=${mutes} actions=${actions} onDone=${onClose} /><//>`;
}
