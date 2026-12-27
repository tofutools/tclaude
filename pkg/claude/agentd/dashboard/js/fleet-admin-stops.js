// fleet-admin-stops.js -- what a linked machine set up here and stops with the trust in it:
// named before the trust is lowered or ends, and listed afterwards.

import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { errText } from './cell-format.js';
import { Button } from './ui-components.js';
import { Dialog } from './ui-dialog.js';

const html = htm.bind(h);

const KINDS = [
  ['schedule', 'schedule', 'schedules'], ['trigger', 'trigger', 'triggers'], ['standing_order', 'standing order', 'standing orders'], ['run', 'run', 'runs'],
  ['spawn', 'agent waiting to start', 'agents waiting to start'], ['waves', 'group whose later agents don’t start', 'groups whose later agents don’t start'],
];
const ENDS = new Set(['spawn', 'waves']);
const word = (kind) => KINDS.find(([key]) => key === kind)?.[1] || kind;

// countOf says how many of each kind: "2 schedules, 1 run".
export function countOf(items) {
  const known = KINDS.map(([kind, one, many]) => [items.filter((item) => item.kind === kind).length, one, many]);
  const other = items.filter((item) => !KINDS.some(([kind]) => kind === item.kind)).length;
  return [...known, [other, 'other thing', 'other things']].filter(([n]) => n).map(([n, one, many]) => `${n} ${n === 1 ? one : many}`).join(', ');
}

// What the machine did to it, where it didn't make it.
const actText = ({ act }, label) => ({ changed: `changed by ${label}`, enabled: `switched on by ${label}` })[act] || '';

// A run's name is its template's reference, of which the hash says nothing here: its id tells
// it from the template's other runs, as on the command line.
const nameText = ({ kind, id, name }) => (kind === 'run' ? name?.split('@sha256')[0] : name) || id;

function StopRows({ items, label }) {
  return html`<ul class="fa-stop-rows" tabindex="0">${items.map((item) => html`<li key=${`${item.kind} ${item.id}`} data-stop=${item.kind}><span>${word(item.kind)} <b>${nameText(item)}</b>${item.kind === 'run' && nameText(item) !== item.id && ` (${item.id})`}</span>
    <span class="muted">${[actText(item, label), item.off && '(off already)'].filter(Boolean).join(' ')}</span></li>`)}</ul>`;
}

// WillStop is the part of a dialog that asks. stops is the preview's, null while it is read;
// unread is why it could not be, which keeps nobody from going on.
export function WillStop({ stops, label, unread = '' }) {
  if (unread) return html`<div class="cron-create-error ui-error-box fa-stops-unread">What ${label} set up here could not be read (${unread}). It is paused all the same, and a message lists it.</div>`;
  if (!stops) return html`<p class="fa-para muted">Reading what it set up here…</p>`;
  const items = stops.items || [];
  const lasting = items.some((item) => !ENDS.has(item.kind));
  return html`<div class="fa-links fa-stops">
    <p class="fa-para">${items.length ? `This stops what ${label} set up here: ${countOf(items)}.` : `Nothing here is known to be set up by ${label}.`}</p>
    ${items.length > 0 && html`<${StopRows} items=${items} label=${label} />`}
    <p class="fa-para muted">${lasting && 'They are paused, not deleted. '}Agents that it started stay.${stops.older && ' Some of what goes on here is from before it was kept who set it up: look through Automations for it.'}</p>
  </div>`;
}

// HasStopped lists afterwards what the answer says was paused.
export function HasStopped({ stopped, label }) {
  const paused = stopped.filter((item) => !ENDS.has(item.kind));
  const over = stopped.filter((item) => ENDS.has(item.kind));
  return html`<div class="fa-links fa-stopped" role="status">
    ${paused.length > 0 && html`<p class="fa-para">Off now: what ${label} set up here.</p><${StopRows} items=${paused} label=${label} />
      <p class="fa-para muted">Switch on in Automations what should go on. It is yours from then on.</p>`}
    ${over.length > 0 && html`<p class="fa-para">Not started any more:</p><${StopRows} items=${over} label=${label} />`}
  </div>`;
}

// UntrustDialog asks before a machine is no longer trusted, and says what stops.
export function UntrustDialog({ row, actions, onClose, onDone }) {
  const [stops, setStops] = useState(null);
  const [unread, setUnread] = useState('');
  const [stopped, setStopped] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => {
    let gone = false;
    actions.previewUntrust(row.id).then((p) => { if (!gone) setStops(p?.stops || { items: [] }); }).catch((e) => { if (!gone) setUnread(errText(e)); });
    return () => { gone = true; };
  }, [row.id]);
  const finish = () => onDone(`Untrusted ${row.label}`);
  const submit = async () => {
    if (busy) return;
    setBusy(true); setError('');
    try {
      const answer = await actions.untrust(row.id);
      if (answer?.stopped?.length) setStopped(answer.stopped); else finish();
    } catch (e) { setError(`Untrust failed: ${errText(e)}`); }
    setBusy(false);
  };
  if (stopped) return html`<${Dialog} id="fleet-untrust-modal" onClose=${finish} title=${`${row.label} is no longer trusted`}>
    <${HasStopped} stopped=${stopped} label=${row.label} />
    <div class="modal-buttons"><span class="spacer"></span><${Button} variant="primary" id="fleet-untrust-close" onClick=${finish}>Close<//></div>
  <//>`;
  return html`<${Dialog} id="fleet-untrust-modal" onClose=${onClose} blocked=${busy} title=${`Untrust ${row.label}?`}>
    <p class="fa-para">${row.label} (${row.id}) stops being a trusted peer. Every peer grant you gave it (${row.grants.total}) and its cached catalog are deleted, its node pools’ grants stop applying to it, and it can no longer read, message, attach to or spawn on this node.</p>
    <p class="fa-para">Its links between groups carry nothing from now on, but they stay: trust it again, and those into its groups are live again, and those into groups here as soon as you share the group with it. Trusting it again takes a fresh fingerprint check, and new grants.</p>
    <${WillStop} stops=${stops} label=${row.label} unread=${unread} />
    <div class="cron-create-error ui-error-box" role="alert">${error}</div>
    <div class="modal-buttons">
      <${Button} disabled=${busy} onClick=${onClose}>Cancel<//><span class="spacer"></span>
      <${Button} variant="danger" id="fleet-untrust-submit" disabled=${busy || (!stops && !unread)} onClick=${submit}>${busy ? 'Untrusting…' : 'Untrust'}<//>
    </div>
  <//>`;
}
