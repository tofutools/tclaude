import { AutomationRow } from './automation-trash.js';
import { useRulePage } from './jobs-filters.js';
// wheels-ui.js -- wheels of context in the dashboard: the Automations tab's
// Wheels view (WheelsWorkspace), the wheel editor (WheelDialogRoot) and the
// small distribution bar (WheelBar) the Groups tab, the cron editor and the
// trigger editor show beside a wheel's name.
//
// A wheel is a named set of reminder messages with uneven weights; a cron
// job or a trigger's message action sends one message drawn from it instead
// of fixed text (wheels-model.js has the draw rules). It is a group resource:
// linked to a group, its members read and write it under the resource
// system, and the lock chip makes it read-only for agents. An agent may own a
// wheel, as its own memory; the operator always reaches every wheel.

import { Fragment, h } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { usePageMark } from './page-marks.js';
import htm from 'htm';
import { Button, Check, Input, Seg, Switch, Textarea } from './ui-components.js';
import { useGuardedOverlayClose } from './management-overlay.js';
import { Dialog, DialogClose } from './ui-dialog.js';
import { GroupCombobox } from './group-picker.js';
import { groupsForPicker } from './message-access-dialog-model.js';
import { LockChip } from './resource-lock.js';
import { tableState } from './table-kit.js';
import { localStamp } from './cell-format.js';
import { shortAgentId } from './helpers.js';
import { AUTOMATIONS_CHANGED, announceAutomationsChanged } from './jobs-controller.js';
import {
  MAX_WEIGHT, WHEEL_MODE_LABELS, WHEEL_MODES, clampWeight, emptyEntry, entryListLabel, piePoint, pieSlices, previewDraws,
  shareLabel, shares, spinRotation, validateWheelDraft, weightTotal, wheelColor, wheelDraft, wheelDraftDirty,
} from './wheels-model.js';

const html = htm.bind(h);

// ownerLabel names who owns a wheel: the operator, or the agent whose memory
// it is.
export function ownerLabel(wheel) {
  if (!wheel?.owner) return 'operator';
  return wheel.owner.title || shortAgentId(wheel.owner.agent, '');
}

// scopeLabel is where a wheel lives: its group, or nowhere in particular.
export function scopeLabel(wheel) {
  return wheel?.group?.name ? `group:${wheel.group.name}` : 'global';
}

export function modeLabel(wheel) {
  const base = WHEEL_MODE_LABELS[wheel?.mode] || WHEEL_MODE_LABELS.weighted;
  return wheel?.no_repeat ? `${base} · no repeat` : base;
}

// usedByLabel counts the cron jobs and triggers that draw from a wheel.
export function usedByLabel(wheel) {
  const users = wheel?.used_by || [];
  if (!users.length) return '';
  const crons = users.filter((u) => u.kind !== 'trigger').length;
  const triggers = users.length - crons;
  return [crons && `${crons} cron`, triggers && `${triggers} trigger${triggers === 1 ? '' : 's'}`].filter(Boolean).join(' · ');
}

// usedByLong is the editor footer's form: "used by 2 cron jobs, 1 trigger".
export function usedByLong(wheel) {
  const users = wheel?.used_by || [];
  if (!users.length) return 'not used yet';
  const crons = users.filter((u) => u.kind !== 'trigger').length;
  const triggers = users.length - crons;
  return `used by ${[crons && `${crons} cron job${crons === 1 ? '' : 's'}`, triggers && `${triggers} trigger${triggers === 1 ? '' : 's'}`].filter(Boolean).join(', ')}`;
}

// WheelBar is a wheel's distribution: one segment per drawn entry, as wide
// as its share, in its colour. Parked entries take no room.
export function WheelBar({ entries = [], class: extra = '' }) {
  const list = shares(entries);
  const title = entries.map((entry, i) => `${shareLabel(list[i])} ${String(entry.text || '').slice(0, 60)}`).join('\n');
  return html`<span class=${`wheel-bar ${extra}`.trim()} role="img" aria-label=${`distribution of ${entries.length} messages`} title=${title}>
    ${entries.map((entry, i) => (clampWeight(entry.weight)
      ? html`<span key=${i} style=${`flex:${clampWeight(entry.weight)};background:${wheelColor(i)}`}></span>` : null))}
  </span>`;
}

// DrawDot is one drawn entry: its number, in its colour.
function DrawDot({ index, entry }) {
  return html`<span class="wheel-draw" style=${`background:${wheelColor(index)}`}
    title=${`${entryTitle(entry)}${entry?.subject ? `\n\n${entry.text || ''}` : ''}`}>${index + 1}</span>`;
}

// useWheelPreview simulates ten draws from the draft as it stands, so the
// operator sees how often each message would come before saving. The
// daemon's real draws keep a bag per recipient agent; this is one of them.
// Both editor views share it: the table's "Preview" and the wheel's "Spin".
function useWheelPreview(draft) {
  const [result, setResult] = useState(null);
  // A change to the draft makes an earlier preview stale.
  useEffect(() => { setResult(null); }, [draft.entries, draft.mode, draft.noRepeat]);
  const roll = () => {
    const next = previewDraws({ entries: draft.entries, mode: draft.mode, noRepeat: draft.noRepeat, n: 10 });
    setResult(next);
    return next;
  };
  return [result, roll];
}

// PreviewDraws is a preview's draws as numbered colour chips, and for a bag
// how much of it they dealt.
function PreviewDraws({ result, draft, class: extra = '' }) {
  return html`<div class=${`wheel-draws ${extra}`.trim()} data-wheel-draws>
    ${result.draws.map((index, k) => html`<${DrawDot} key=${k} index=${index} entry=${draft.entries[index]} />`)}
    ${draft.mode === 'bag' && html`<span class="muted">bag: ${result.bagSize - result.bagLeft} of ${result.bagSize} dealt${result.bagLeftEntries.length
      ? ` · ${entryListLabel(result.bagLeftEntries)} left` : ' · refills next'}</span>`}
  </div>`;
}

function WheelPreview({ draft, result, roll }) {
  const drawable = weightTotal(draft.entries) > 0;
  return html`<div class="wheel-preview">
    <${Button} size="sm" data-wheel-preview onClick=${roll} disabled=${!drawable}>🎲 Preview 10 draws<//>
    <span class="muted">${result ? 're-rolls each click, with the chosen mode' : 'one recipient\'s next ten messages'}</span>
    ${result && html`<${PreviewDraws} result=${result} draft=${draft} />
    <ol class="wheel-draw-list">${result.draws.map((index, k) => html`<li key=${k} title=${draft.entries[index]?.text || ''}>
      <span class="wheel-swatch" style=${`background:${wheelColor(index)}`}></span>${entryTitle(draft.entries[index])}</li>`)}</ol>`}
  </div>`;
}

// entryTitle is how a message is named in lists: its subject, else the
// start of its body.
export function entryTitle(entry) {
  const subject = String(entry?.subject || '').trim();
  if (subject) return subject;
  const body = String(entry?.text || '').replace(/\s+/g, ' ').trim();
  return body.length > 60 ? `${body.slice(0, 60)}…` : body || '(empty)';
}

// EntryRow is one message: folded, its subject and the first lines of its
// body; open (✎, or a new row), a short subject field and a resizable body.
// Weight and share stay in their columns either way.
function EntryRow({ entry, index, share, update, remove, only, open, onToggle }) {
  const label = `message ${index + 1}`;
  return html`<tr class=${`wheel-entry${open ? ' open' : ''}`} data-wheel-entry=${index}>
    <td><span class="wheel-swatch" style=${`background:${wheelColor(index)}`}></span></td>
    <td class="wheel-entry-text">${open
      ? html`<${Input} size="sm" class="wheel-entry-subject" aria-label=${`Subject of ${label}`}
          placeholder="subject: a few words (else the job's)" value=${entry.subject}
          onInput=${(event) => update({ subject: event.currentTarget.value })} />
        <${Textarea} rows="4" class="wheel-entry-body" aria-label=${`Body of ${label}`} placeholder="the reminder itself; it can be long"
          value=${entry.text} onInput=${(event) => update({ text: event.currentTarget.value })} />`
      : html`<button data-ui-exempt type="button" class="wheel-entry-fold" aria-expanded="false" title="Edit this message" onClick=${onToggle}>
          <span class="wheel-entry-subj">${entry.subject || html`<span class="muted">no subject</span>`}</span>
          <span class="wheel-entry-clamp">${entry.text || html`<span class="muted">(empty)</span>`}</span></button>`}</td>
    <td class="wheel-entry-weight">
      <${Input} size="sm" type="number" min="0" max=${MAX_WEIGHT} step="1" class="wheel-weight" aria-label=${`Weight of ${label}`}
        value=${entry.weight} onInput=${(event) => update({ weight: clampWeight(event.currentTarget.value) })} />
      <input type="range" name=${`wheel-weight-slider-${index + 1}`} min="0" max=${MAX_WEIGHT} step="1" class="wheel-slider" aria-hidden="true" tabindex="-1"
        style=${`--wheel-color:${wheelColor(index)}`} value=${entry.weight}
        onInput=${(event) => update({ weight: clampWeight(event.currentTarget.value) })} />
    </td>
    <td class="wheel-share">${entry.weight ? shareLabel(share) : html`<span class="muted" title="weight 0: kept, never drawn">parked</span>`}</td>
    <td class="wheel-entry-acts">
      <${Button} size="sm" variant="ghost" icon aria-label=${open ? `Fold ${label}` : `Edit ${label}`} title=${open ? 'Fold' : 'Edit'}
        aria-expanded=${open ? 'true' : 'false'} onClick=${onToggle}>${open ? '▴' : '✎'}<//>
      <${Button} size="sm" variant="ghost" icon aria-label=${`Remove ${label}`} title="Remove this message"
        disabled=${only} onClick=${remove}>🗑<//></td>
  </tr>`;
}

// The editor's two views of the messages: a table (every body in full, best
// for writing) and the wheel itself (the shares at a glance). The choice is
// the viewer's, remembered in this browser.
export const WHEEL_VIEWS = Object.freeze(['table', 'wheel']);
const WHEEL_VIEW_PREF = 'tclaude.dash.wheelEditorView';

export function readWheelView(storage = globalThis.localStorage) {
  try {
    const stored = storage?.getItem(WHEEL_VIEW_PREF);
    return WHEEL_VIEWS.includes(stored) ? stored : 'table';
  } catch { return 'table'; }
}

function writeWheelView(view, storage = globalThis.localStorage) {
  try { storage?.setItem(WHEEL_VIEW_PREF, view); } catch { /* a convenience only */ }
}

// WheelPie draws the wheel: a slice per drawable message in its colour, its
// number on it when it fits (kept upright as the wheel turns), the total
// weight in the hub and the pointer at the top. Turning it by rotation
// (degrees) is the spin; the selected
// message's slice stands out. Clicking a slice selects its message; the
// list beside it does the same from the keyboard.
export function WheelPie({ entries, selected = -1, rotation = 0, onSelect }) {
  const slices = useMemo(() => pieSlices(entries), [entries]);
  const total = weightTotal(entries);
  return html`<svg class="wheel-pie" viewBox="-112 -124 224 236" role="img"
      aria-label=${`wheel of ${slices.length} drawable message${slices.length === 1 ? '' : 's'}, ${total} weight points`}>
    <g class="wheel-pie-turn" style=${`transform: rotate(${rotation}deg)`}>
      ${slices.length ? slices.map((slice) => {
        const nudge = slice.index === selected && !slice.full ? piePoint(6, slice.mid) : { x: 0, y: 0 };
        return html`<g key=${slice.index} class=${`wheel-slice${slice.index === selected ? ' selected' : ''}`} data-wheel-slice=${slice.index}
            transform=${`translate(${nudge.x} ${nudge.y})`} onClick=${() => onSelect?.(slice.index)}>
          <title>${`#${slice.index + 1} ${entryTitle(entries[slice.index])} · ${shareLabel(slice.share)}`}</title>
          <path d=${slice.path} fill=${wheelColor(slice.index)} />
          ${slice.label && html`<text class="wheel-slice-num" x=${slice.label.x} y=${slice.label.y} dy="0.35em" text-anchor="middle"
            style=${`transform: rotate(${-rotation}deg)`}>${slice.index + 1}</text>`}
        </g>`;
      }) : html`<circle r="100" class="wheel-pie-empty" />`}
    </g>
    <circle r="38" class="wheel-pie-hub" />
    <text class="wheel-pie-total" y="-3" text-anchor="middle">${total}</text>
    <text class="wheel-pie-unit" y="13" text-anchor="middle">${slices.length ? 'weight pts' : 'all parked'}</text>
    <path class="wheel-pie-pointer" d="M-8 -122 L8 -122 L0 -102 Z" />
  </svg>`;
}

// WheelListRow is one message beside the wheel: its colour, number and
// title (a button selecting it), a weight stepper and its share. The
// selected row opens its subject and body under it.
function WheelListRow({ entry, index, share, selected, onSelect, update, remove, only }) {
  const label = `message ${index + 1}`;
  const weight = clampWeight(entry.weight);
  return html`<li class=${`wheel-list-row${selected ? ' selected' : ''}`} data-wheel-list=${index}>
    <div class="wheel-list-head">
      <span class="wheel-swatch" style=${`background:${wheelColor(index)}`}></span>
      <button data-ui-exempt type="button" class="wheel-list-pick" aria-expanded=${selected ? 'true' : 'false'}
        title=${selected ? 'Fold this message' : 'Edit this message'} onClick=${onSelect}>
        <span class="wheel-list-num">#${index + 1}</span> <span class="wheel-list-title">${entryTitle(entry)}</span></button>
      <span class="wheel-step">
        <${Button} size="sm" variant="ghost" icon aria-label=${`Lower the weight of ${label}`} disabled=${weight <= 0}
          onClick=${() => update({ weight: clampWeight(weight - 1) })}>−<//>
        <${Input} size="sm" type="number" min="0" max=${MAX_WEIGHT} step="1" class="wheel-weight" aria-label=${`Weight of ${label}`}
          value=${entry.weight} onInput=${(event) => update({ weight: clampWeight(event.currentTarget.value) })} />
        <${Button} size="sm" variant="ghost" icon aria-label=${`Raise the weight of ${label}`} disabled=${weight >= MAX_WEIGHT}
          onClick=${() => update({ weight: clampWeight(weight + 1) })}>＋<//>
      </span>
      <span class="wheel-share">${weight ? shareLabel(share) : html`<span class="muted" title="weight 0: kept, never drawn">parked</span>`}</span>
    </div>
    ${selected && html`<div class="wheel-list-edit">
      <${Input} size="sm" class="wheel-entry-subject" aria-label=${`Subject of ${label}`}
        placeholder="subject: a few words (else the job's)" value=${entry.subject}
        onInput=${(event) => update({ subject: event.currentTarget.value })} />
      <${Textarea} rows="4" class="wheel-entry-body" aria-label=${`Body of ${label}`} placeholder="the reminder itself; it can be long"
        value=${entry.text} onInput=${(event) => update({ text: event.currentTarget.value })} />
      <div><${Button} size="sm" variant="ghost danger" disabled=${only} onClick=${remove}>🗑 remove message<//></div>
    </div>`}
  </li>`;
}

// WheelView is the editor's wheel: the pie with Spin and its draws on one
// side, the messages with their steppers on the other (stacked when narrow).
function WheelView({ draft, list, selected, setSelected, updateEntry, removeEntry, addEntry, result, roll, rotation }) {
  const drawable = weightTotal(draft.entries) > 0;
  // Spin draws ten as the preview does and turns the wheel to land on the
  // first of them; the turn's animation is CSS, off for reduced motion.
  const spin = () => roll();
  const select = (index) => setSelected(selected === index ? -1 : index);
  return html`<div class="wheel-view">
    <div class="wheel-view-pie">
      <${WheelPie} entries=${draft.entries} selected=${selected} rotation=${rotation} onSelect=${select} />
      <div class="wheel-view-spin"><${Button} size="sm" data-wheel-spin onClick=${spin} disabled=${!drawable}>🎲 Spin 10<//></div>
      ${result ? html`<${PreviewDraws} result=${result} draft=${draft} class="wheel-view-draws" />`
        : html`<div class="ui-hint wheel-view-hint">Spin deals one recipient's next ten messages; the wheel lands on the first.</div>`}
    </div>
    <div class="wheel-view-list">
      <ol class="wheel-list">${draft.entries.map((entry, index) => html`<${WheelListRow} key=${index} entry=${entry} index=${index}
        share=${list[index]} selected=${selected === index} onSelect=${() => select(index)} only=${draft.entries.length === 1}
        update=${(patch) => updateEntry(index, patch)} remove=${() => removeEntry(index)} />`)}</ol>
      <div class="wheel-add-row"><${Button} size="sm" data-wheel-add onClick=${addEntry}>＋ add message<//></div>
      <div class="ui-hint wheel-view-hint">Click a slice or a message to edit its subject and body. Hover a slice for its share.</div>
    </div>
  </div>`;
}

// buildWheelPayload is what the editor sends: the whole wheel, with the
// revision as the CAS token on an edit. Entries keep their ids, so the draw
// history still names them.
export function buildWheelPayload(descriptor, draft, group) {
  const entries = draft.entries.map((entry) => ({
    ...(entry.id ? { id: entry.id } : {}), text: entry.text.trim(), subject: entry.subject.trim(), weight: clampWeight(entry.weight),
  }));
  const payload = {
    name: draft.name.trim(), mode: draft.mode, no_repeat: !!draft.noRepeat, enabled: !!draft.enabled, entries, group: group || '',
  };
  if (descriptor.kind === 'edit') payload.revision = descriptor.wheel.revision;
  return payload;
}

function WheelDialog({ descriptor, snapshot, actions, confirmDiscard }) {
  const editing = descriptor.kind === 'edit';
  const original = descriptor.wheel || {};
  const [draft, setDraft] = useState(() => wheelDraft(original));
  const [group, setGroup] = useState(original.group?.name || '');
  const [scoped, setScoped] = useState(!!original.group?.name);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const nameRef = useRef(null);
  useEffect(() => { if (!editing) nameRef.current?.focus?.(); }, []);
  const groups = useMemo(() => groupsForPicker(snapshot), [snapshot]);
  const list = shares(draft.entries);
  const dirty = wheelDraftDirty(original, draft) || group !== (original.group?.name || '');
  const update = (patch) => setDraft((prev) => ({ ...prev, ...patch }));
  const updateEntry = (index, patch) => setDraft((prev) => ({
    ...prev, entries: prev.entries.map((entry, i) => (i === index ? { ...entry, ...patch } : entry)),
  }));
  // Which rows are open for editing, by position: a new wheel's first row and
  // every added one start open; a saved wheel's rows start folded.
  const [openRows, setOpenRows] = useState(() => new Set(editing ? [] : [0]));
  const [view, setViewState] = useState(() => readWheelView());
  const setView = (next) => { setViewState(next); writeWheelView(next); };
  // The wheel view's selected message: a new wheel's first, else none.
  const [selected, setSelected] = useState(editing ? -1 : 0);
  const [result, roll] = useWheelPreview(draft);
  // The wheel's turn lives with the draws, so switching views keeps the
  // pointer on the first draw; a preview rolled in the table turns it too.
  const [rotation, setRotation] = useState(0);
  const rollAndTurn = () => {
    const next = roll();
    if (next?.draws?.length) setRotation((from) => spinRotation(pieSlices(draft.entries), next.draws[0], from));
    return next;
  };
  const toggleRow = (index) => setOpenRows((prev) => {
    const next = new Set(prev);
    if (next.has(index)) next.delete(index); else next.add(index);
    return next;
  });
  const removeEntry = (index) => {
    setDraft((prev) => ({ ...prev, entries: prev.entries.filter((_, i) => i !== index) }));
    setOpenRows((prev) => new Set([...prev].filter((i) => i !== index).map((i) => (i > index ? i - 1 : i))));
    setSelected((prev) => (prev === index ? -1 : prev > index ? prev - 1 : prev));
  };
  const addEntry = () => {
    setOpenRows((prev) => new Set([...prev, draft.entries.length]));
    setSelected(draft.entries.length);
    setDraft((prev) => ({ ...prev, entries: [...prev.entries, emptyEntry()] }));
  };
  const close = () => actions.closeWheelDialog();
  const submit = async () => {
    if (busyRef.current) return;
    const problem = validateWheelDraft(draft);
    if (problem) { setError(problem); return; }
    if (scoped && !group) { setError('Pick the group, or make the wheel global.'); return; }
    setError('');
    busyRef.current = true;
    setBusy(true);
    try {
      await actions.saveWheel({ id: editing ? descriptor.id : '', payload: buildWheelPayload(descriptor, draft, group) });
      close();
    } catch (saveError) {
      setError(saveError?.message || String(saveError));
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  };
  usePageMark('jobs-drawer', descriptor.drawer);
  const total = weightTotal(draft.entries);
  const agentOwned = !!original.owner;
  return html`<${Dialog} id="wheel-modal" overlayClass=${descriptor.drawer ? 'jobs-drawer' : ''} onClose=${close}
    onSubmitHotkey=${busy ? null : submit} dirty=${dirty} blocked=${busy} busy=${busy}
    confirmDiscard=${confirmDiscard} guard=${{ requestClose, registerClose }}
    resizeKey=${descriptor.drawer ? '' : 'tclaude.dash.modalSize.wheel'}
    title=${editing ? `Edit wheel · ${original.name}` : 'New wheel of context'} error=${error}
    footerStart=${html`<${Check} checked=${draft.enabled} onChange=${(event) => update({ enabled: event.currentTarget.checked })}>Enabled<//>
      ${editing && html`<span class="muted wheel-used-by">${usedByLong(original)}</span>`}`}
    footer=${html`<${DialogClose} id="wheel-cancel" disabled=${busy}>Cancel<//> <${Button} variant="primary" id="wheel-save" busy=${busy} disabled=${busy} onClick=${submit}>${editing ? 'Save' : 'Create'}<//>`}>
    ${editing && html`<div class="modal-meta">${original.id} · revision ${original.revision}${original.locked ? ' · 🔒 read-only for agents' : ''}</div>`}
    <label class="cron-create-row"><span class="cron-create-label">Name</span>
      <${Input} domRef=${nameRef} id="wheel-name" value=${draft.name} placeholder="short stable label, e.g. dev-nudges"
        autocomplete="off" spellcheck=${false} onInput=${(event) => update({ name: event.currentTarget.value })} /></label>
    <div class="cron-create-row"><span class="cron-create-label">Scope</span>
      <div class="wheel-scope"><${Seg} aria-label="Scope">
          <${Button} size="sm" pressed=${!scoped} data-wheel-scope="global" onClick=${() => { setScoped(false); setGroup(''); }}>Global<//>
          <${Button} size="sm" pressed=${scoped} data-wheel-scope="group" onClick=${() => setScoped(true)}>Group<//>
        <//>
        ${scoped && html`<${GroupCombobox} id="wheel-group" value=${group} groups=${group && !groups.includes(group) ? [group, ...groups] : groups}
          noneLabel="(pick a group)" onChange=${(name) => setGroup(name || '')} />`}
        <div class="muted cron-create-hint">${scoped
          ? 'Its group\'s members can read and edit it (unless locked), and the group\'s Automations section lists it.'
          : 'Not tied to a group: the Automations tab lists it, and any cron job or trigger may draw from it.'}</div></div></div>
    <div class="cron-create-row"><span class="cron-create-label">Owner</span>
      <div class="wheel-owner">${agentOwned
        ? html`<span class="ui-tag wheel-kind" title=${original.owner.agent}>🤖 ${ownerLabel(original)}</span><span class="muted">agent memory: it reads and writes this wheel without a grant</span>`
        : html`<span class="ui-tag">operator</span><span class="muted">${editing ? 'agents need the group\'s resource access, or wheels.write' : 'you; agents make their own wheels from the CLI'}</span>`}</div></div>
    <div class="cron-create-row"><span class="cron-create-label">Draw</span>
      <div><${Seg} aria-label="Draw mode">${WHEEL_MODES.map((mode) => html`<${Button} key=${mode} size="sm"
          pressed=${draft.mode === mode} data-wheel-mode=${mode} onClick=${() => update({ mode })}>${WHEEL_MODE_LABELS[mode]}<//>`)}<//>
        <${Check} labelClass="wheel-norepeat" checked=${draft.noRepeat} onChange=${(event) => update({ noRepeat: event.currentTarget.checked })}>no immediate repeat<//>
        <div class="muted cron-create-hint">${draft.mode === 'bag'
          ? `Shuffle bag: a bag of ${total} slip${total === 1 ? '' : 's'} (one per weight point), dealt in shuffled order and refilled when empty. Each recipient agent has its own bag.`
          : 'Weighted random: each send draws on its own, in proportion to the weights.'}</div></div></div>
    <div class="wheel-view-switch"><span class="cron-create-label">Messages</span>
      <${Seg} aria-label="Show the messages as">${WHEEL_VIEWS.map((v) => html`<${Button} key=${v} size="sm" pressed=${view === v}
        data-wheel-view=${v} onClick=${() => setView(v)}>${v === 'table' ? 'Table' : '🎡 Wheel'}<//>`)}<//></div>
    ${view === 'wheel' ? html`<${WheelView} draft=${draft} list=${list} selected=${selected} setSelected=${setSelected}
        updateEntry=${updateEntry} removeEntry=${removeEntry} addEntry=${addEntry} result=${result} roll=${rollAndTurn}
        rotation=${rotation} />`
      : html`<${Fragment}>
    <table class="wheel-entries ui-compact"><thead><tr><th></th><th>Message</th><th>Weight</th><th class="wheel-share">Share</th><th></th></tr></thead>
      <tbody>${draft.entries.map((entry, index) => html`<${EntryRow} key=${index} entry=${entry} index=${index} share=${list[index]}
        only=${draft.entries.length === 1} open=${openRows.has(index)} onToggle=${() => toggleRow(index)}
        update=${(patch) => updateEntry(index, patch)} remove=${() => removeEntry(index)} />`)}</tbody></table>
    <div class="wheel-add-row"><${Button} size="sm" data-wheel-add onClick=${addEntry}>＋ add message<//>
      <span class="muted">weights are whole numbers 0–${MAX_WEIGHT}; 0 parks a message</span></div>
    <${WheelBar} entries=${draft.entries} class="wheel-bar-big" />
    <//>`}
    <div class="wheel-legend muted"><span>${draft.entries.length} message${draft.entries.length === 1 ? '' : 's'} · ${total} weight point${total === 1 ? '' : 's'}</span>
      ${draft.mode === 'bag' && html`<span>one full bag = ${total} send${total === 1 ? '' : 's'}</span>`}</div>
    ${view === 'table' && html`<${WheelPreview} draft=${draft} result=${result} roll=${rollAndTurn} />`}
  <//>`;
}

export function WheelDialogRoot({ state, actions, confirmDiscard }) {
  const current = state.view.value;
  const descriptor = current.wheelDialog;
  if (!descriptor) return null;
  return html`<${WheelDialog} key=${descriptor.launchID} descriptor=${descriptor} snapshot=${current.dashboard}
    actions=${actions} confirmDiscard=${confirmDiscard} />`;
}

// WheelDraws is a wheel's recent draws: when, for whom, which message, and
// whether a cron job, a trigger or a manual draw made it.
// agentName is an agent's title from the dashboard's roster, else its short id.
export function agentName(snapshot, agent) {
  const match = (snapshot?.agents || []).find((row) => row?.agent_id === agent || row?.conv_id === agent);
  return (match?.title || '').trim() || shortAgentId(agent, '');
}

function WheelDraws({ wheel, actions, snapshot }) {
  const [draws, setDraws] = useState(null);
  const [error, setError] = useState('');
  useEffect(() => {
    let live = true;
    actions.loadWheelDraws(wheel.id).then((rows) => { if (live) setDraws(rows); })
      .catch((err) => { if (live) setError(err?.message || String(err)); });
    return () => { live = false; };
  }, [wheel.id, wheel.revision]);
  const index = new Map((wheel.entries || []).map((entry, i) => [entry.id, i]));
  const byId = new Map((wheel.entries || []).map((entry) => [entry.id, entry]));
  if (error) return html`<div class="jobs-error ui-error-box" role="alert">${error}</div>`;
  if (!draws) return html`<div class="muted">Loading draws…</div>`;
  if (!draws.length) return html`<div class="muted">Nothing drawn yet.</div>`;
  return html`<table class="wheel-draw-log ui-compact"><thead><tr><th>When</th><th>Agent</th><th>Drawn</th><th>By</th></tr></thead><tbody>
    ${draws.map((draw) => html`<tr key=${draw.id}>
      <td>${localStamp(draw.drawn_at, { empty: '—' })}</td>
      <td>${draw.recipient ? html`<span title=${draw.recipient}>${agentName(snapshot, draw.recipient)}</span>` : html`<span class="muted">—</span>`}</td>
      <td><${DrawnEntry} draw=${draw} index=${index.get(draw.entry_id)} entry=${byId.get(draw.entry_id)} /></td>
      <td class="muted">${drawSource(draw, wheel)}</td></tr>`)}
  </tbody></table>`;
}

// drawSource names what made a draw: the cron job or trigger by name when
// the wheel still lists it, else its kind and id; or a manual draw.
function drawSource(draw, wheel) {
  if (draw.source === 'manual') return 'manual';
  const user = (wheel?.used_by || []).find((u) => u.kind === draw.source && String(u.id) === String(draw.source_id));
  const kind = draw.source === 'trigger' ? 'trigger' : 'cron';
  return user?.name ? `${kind} ${user.name}` : `${kind}${draw.source_id ? ` #${draw.source_id}` : ''}`;
}

// DrawnEntry is the message a draw picked: its colour and number on the
// wheel when it is still there, and its subject (else the start of its
// body); the body as sent shows on hover. entry is the wheel's current entry,
// when the caller has the wheel.
export function DrawnEntry({ draw, index, entry = null }) {
  const subject = draw?.entry_subject ?? entry?.subject ?? '';
  const title = entryTitle({ subject, text: draw?.entry_text });
  return html`<span class="wheel-drawn" title=${draw?.entry_text || ''} data-wheel-drawn=${draw?.entry_id}>
    ${index != null ? html`<span class="wheel-swatch" style=${`background:${wheelColor(index)}`}></span>#${index + 1} ` : '🎡 '}
    ${title}${draw?.wheel_name && index == null ? html` <span class="muted">(${draw.wheel_name})</span>` : null}</span>`;
}

function WheelRow({ wheel, actions, onChanged, notify, selected, onSelect, snapshot }) {
  const entries = wheel.entries || [];
  const removeRow = async () => { if (await actions.deleteWheel(wheel)) onChanged(); };
  return html`<${Fragment}>
  <${AutomationRow} remove=${removeRow} class=${`wheel-row${selected ? ' selected' : ''}`} data-key=${`wheel-${wheel.id}`} data-wheel=${wheel.id}
    tabindex="0" aria-expanded=${selected ? 'true' : 'false'} onClick=${onSelect}
    onKeyDown=${(event) => {
      // Only the row's own Enter/Space opens it: those bubbling from its
      // buttons and switch are theirs.
      if (event.target !== event.currentTarget) return;
      if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); onSelect(); }
    }}>
    <td class="trigger-disclosure">${selected ? '▾' : '▸'}</td>
    <td><span class="ui-tag wheel-kind">🎡 wheel</span></td>
    <td><div class="rowname">${wheel.name}</div><div class="muted">${entries.length} message${entries.length === 1 ? '' : 's'}${wheel.description ? ` · ${wheel.description}` : ''}</div></td>
    <td>${wheel.owner
      ? html`<span class="rowname" title=${wheel.owner.agent}>${ownerLabel(wheel)}</span><div class="muted">agent memory</div>`
      : html`<span class="muted">operator</span>`}</td>
    <td><span class="ui-tag">${scopeLabel(wheel)}</span></td>
    <td>${modeLabel(wheel)}<div><${WheelBar} entries=${entries} /></div></td>
    <td>${usedByLabel(wheel) || html`<span class="muted">—</span>`}</td>
    <td onClick=${(event) => event.stopPropagation()}><${LockChip} kind="wheel" id=${wheel.id} name=${wheel.name} locked=${!!wheel.locked}
      notify=${notify} onChanged=${onChanged} /></td>
    <td onClick=${(event) => event.stopPropagation()}><${Switch} checked=${!!wheel.enabled} aria-label=${`${wheel.enabled ? 'Disable' : 'Enable'} ${wheel.name}`}
      onChange=${async (event) => { const input = event.currentTarget; if (!(await actions.toggleWheel(wheel))) input.checked = !!wheel.enabled; }} /></td>
    <td><div class="row-actions" onClick=${(event) => event.stopPropagation()}>
      <${Button} size="sm" onClick=${() => actions.openWheelEdit(wheel)}>edit<//>
      <${Button} size="sm" variant="ghost danger" title=${wheel.used_by?.length ? `In use by ${usedByLabel(wheel)}: change those first` : 'Delete this wheel'}
        onClick=${removeRow}>delete<//>
    </div></td>
  <//>
  ${selected && html`<tr class="wheel-inspector-row"><td colspan="10"><div class="wheel-inspector">
    <ol class="wheel-inspector-entries">${entries.map((entry, i) => html`<li key=${entry.id || i}>
      <details class="wheel-inspector-text"><summary><span class="wheel-swatch" style=${`background:${wheelColor(i)}`}></span><strong>${entryTitle(entry)}</strong>
        <span class="muted"> · ${entry.weight ? shareLabel(shares(entries)[i]) : 'parked'}</span></summary>
        <div class="wheel-inspector-body">${entry.text}</div></details></li>`)}</ol>
    ${wheel.used_by?.length ? html`<div class="muted">Drawn from by: ${wheel.used_by.map((u) => `${u.kind} ${u.name || u.id}`).join(', ')}</div>` : null}
    <div><strong>Recent draws</strong></div>
    <${WheelDraws} wheel=${wheel} actions=${actions} snapshot=${snapshot} />
  </div></td></tr>`}
  <//>`;
}

// WheelsWorkspace is the Automations tab's Wheels view.
export function WheelsWorkspace({ state, actions, notify = () => {} }) {
  const [wheels, setWheels] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState(null);
  const revision = state.wheelRevision.value;
  const load = async () => {
    if (wheels.length === 0) setLoading(true);
    setError('');
    try { setWheels(await actions.loadWheels()); }
    catch (err) { setError(err.message || String(err)); }
    finally { setLoading(false); }
  };
  useEffect(() => { void load(); }, [revision]);
  const shown = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return wheels;
    return wheels.filter((wheel) => [wheel.name, wheel.description, ownerLabel(wheel), scopeLabel(wheel),
      ...(wheel.entries || []).map((entry) => entry.text)].some((value) => String(value || '').toLowerCase().includes(needle)));
  }, [wheels, query]);
  const { controls, total, page } = useRulePage(shown, (state.view.value.dashboard?.groups || []).filter(g => !g.virtual),
    query, wheel => wheel.group?.name);
  return html`<div class="wheels-workspace">
    ${controls}
    <div class="filter-bar">
      <${Input} type="search" aria-label="Filter wheels" placeholder="Filter wheels (name + owner + group + message)"
        value=${query} onInput=${(event) => setQuery(event.currentTarget.value)} />
      <span class="filter-count">${total}${query || total !== wheels.length ? ` / ${wheels.length}` : ` wheel${wheels.length === 1 ? '' : 's'}`}</span>
      <button data-ui-exempt class="clear-filter" title="Clear wheel filter" onClick=${() => setQuery('')}>×</button>
      <span class="spacer"></span>
      <${Button} id="wheel-create-open" variant="primary" onClick=${() => actions.openWheelCreate()}>🎡 new wheel<//>
    </div>
    <p class="muted wheels-intro">A wheel of context is a set of reminder messages with weights. A cron job or a trigger sends one message drawn from it instead of fixed text. Agents can keep their own wheels, as a memory.</p>
    ${error && html`<div class="jobs-error ui-error-box" role="alert">${error}<${Button} size="sm" onClick=${() => void load()}>retry<//></div>`}
    ${tableState({
      loading: loading && 'Loading wheels…',
      empty: total === 0 && (wheels.length ? 'No wheels match this filter.' : 'No wheels yet. Make one, then pick it in a cron job or trigger as “From wheel”.'),
    }) || html`<table class="wheels-table"><thead><tr><th></th><th>Kind</th><th>Name</th><th>Owner</th><th>Scope</th><th>Draw</th><th>Used by</th><th>Agents</th><th>Enabled</th><th></th></tr></thead>
      <tbody>${page.map((wheel) => html`<${WheelRow} key=${wheel.id} wheel=${wheel} actions=${actions} notify=${notify} snapshot=${state.view.value.dashboard}
        selected=${selected === wheel.id} onSelect=${() => setSelected(selected === wheel.id ? null : wheel.id)}
        onChanged=${() => { void load(); announceAutomationsChanged(); }} />`)}</tbody></table>`}
  </div>`;
}

// useWheels reads the wheels a message source may draw from, once, while
// active (an editor open with "From wheel" picked or a wheel already set).
// A wheel saved meanwhile (its "✎ edit wheel", or another tab's) announces
// itself, and the list is read again.
export function useWheels(load, active, doc = globalThis.document) {
  const [state, setState] = useState({ wheels: null, error: '' });
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const bump = () => setRevision((n) => n + 1);
    doc?.addEventListener?.(AUTOMATIONS_CHANGED, bump);
    return () => doc?.removeEventListener?.(AUTOMATIONS_CHANGED, bump);
  }, []);
  useEffect(() => {
    if (!active || typeof load !== 'function') return undefined;
    let live = true;
    Promise.resolve(load()).then((wheels) => { if (live) setState({ wheels: wheels || [], error: '' }); })
      .catch((err) => { if (live) setState({ wheels: state.wheels || [], error: err?.message || String(err) }); });
    return () => { live = false; };
  }, [active, load, revision]);
  return state;
}

// wheelOptionLabel is a wheel as the picker lists it.
export function wheelOptionLabel(wheel) {
  const n = (wheel.entries || []).length;
  return `${wheel.name} · ${scopeLabel(wheel)} · ${n} message${n === 1 ? '' : 's'} · ${modeLabel(wheel).toLowerCase()}${wheel.enabled ? '' : ' (disabled)'}`;
}

// MessageSource is the "Fixed text | 🎡 From wheel" choice of a message, and
// with a wheel picked, the wheel's picker, its distribution and a note on
// who gets which draw. The fixed text field (or, from a wheel, the prefix)
// stays the caller's.
// recipients is how many agents one send reaches (a group's members), and
// onEditWheel opens the picked wheel's editor over this one.
export function MessageSource({ id, source, wheelId, wheelName = '', onChange, loadWheels, recipients = 1, onEditWheel = null, disabledWhy = '' }) {
  const fromWheel = source === 'wheel';
  const { wheels, error } = useWheels(loadWheels, fromWheel);
  const picked = (wheels || []).find((wheel) => wheel.id === wheelId);
  const missing = wheelId && wheels && !picked;
  return html`<${Fragment}>
    <div class="cron-create-row"><span class="cron-create-label">Message</span>
      <${Seg} aria-label="Message source" class="wheel-source" data-message-source=${source}>
        <${Button} size="sm" pressed=${!fromWheel} data-source="text" onClick=${() => onChange({ source: 'text', wheelId })}>Fixed text<//>
        <${Button} size="sm" pressed=${fromWheel} data-source="wheel" disabled=${!!disabledWhy && !fromWheel} title=${disabledWhy || 'Send one message drawn from a wheel of context'}
          onClick=${() => onChange({ source: 'wheel', wheelId })}>🎡 From wheel<//>
      <//></div>
    ${fromWheel && html`<div class="cron-create-row"><span class="cron-create-label">Wheel</span><div class="wheel-pick">
      <select id=${id} class="ui-select" value=${wheelId} aria-label="Wheel to draw from"
        onChange=${(event) => onChange({ source: 'wheel', wheelId: event.currentTarget.value })}>
        <option value="">${wheels ? (wheels.length ? '(pick a wheel)' : '(no wheels yet: make one in Automations → Wheels)') : 'Loading wheels…'}</option>
        ${missing && html`<option value=${wheelId}>${wheelName || wheelId} (not found)</option>`}
        ${(wheels || []).map((wheel) => html`<option key=${wheel.id} value=${wheel.id}>${wheelOptionLabel(wheel)}</option>`)}
      </select>
      ${error && html`<div class="jobs-error ui-error-box" role="alert">${error}</div>`}
      ${picked && html`<div class="wheel-pick-line"><${WheelBar} entries=${picked.entries || []} />
        <span class="muted" data-wheel-fanout>${recipients > 1
          ? (picked.mode === 'bag' ? `each of the ${recipients} agents gets its own bag` : `each of the ${recipients} agents gets its own draw`)
          : (picked.mode === 'bag' ? 'dealt from a shuffled bag' : 'drawn by weight')}</span>
        ${onEditWheel && html`<${Button} size="sm" data-wheel-edit onClick=${() => onEditWheel(picked)} title=${`Edit ${picked.name} (its messages and weights)`}>✎ edit wheel<//>`}</div>`}
    </div></div>`}
  <//>`;
}
