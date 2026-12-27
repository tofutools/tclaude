import { h, render } from 'preact';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { Tabs } from './ui-tabs.js';
import { Dialog } from './ui-dialog.js';
import { GrantsPage } from './fleet-admin-grants.js';
import { InvitesPage } from './fleet-admin-invites.js';
import { ProfilesPage } from './fleet-admin-profiles.js';
import { AuditPage } from './fleet-admin-audit.js';
import { OffersPage } from './fleet-admin-offers.js';
import { HubPage } from './fleet-admin-hub.js';
import { BoardsPage } from './fleet-admin-boards.js';
import { JobsPage } from './fleet-admin-jobs.js';
import { HarnessesPage } from './fleet-admin-harnesses.js';
import { createHarnessActions } from './fleet-harness-actions.js';
import { NodeUpdateDialog } from './node-update.js';
import { AwayControl } from './peer-mail.js';
import { NodeSettingsDialog } from './fleet-admin-node-settings.js';
import { SetupGuide, setupProgress } from './fleet-admin-setup.js';
import { KeyTransitionDialog, keyBadge } from './fleet-admin-identity.js';
import { RunPage } from './fleet-admin-run.js';
import { viewersFocus, viewersOpened } from './remote-viewers.js';
import { ViewersPanel } from './fleet-admin-viewers.js';
import { ModelsPage } from './fleet-admin-models.js';
import { SharingPage } from './fleet-admin-sharing.js';
import { SpawnRequestsPage } from './fleet-admin-spawns.js';
import { FLEET_PAGE_EVENT } from './fleet-move-drop.js';
import { fleetAdminLocation, fleetAdminPage, fleetGrantTarget, setFleetAdminPage, setFleetGrantTarget } from './fleet-admin-page.js';
import { toPath } from './nav-history-core.js';
import { MovesPage } from './fleet-admin-moves.js';
import { createRunActions } from './fleet-run-actions.js';
import { dashboardState } from './snapshot-store.js';
import { openProposalComposer } from './links-controller.js';
import { shellConfirm, shellToast } from './shell-state.js';
import { fmtAge, nodeHref, pollDelay, remoteNodeID } from './fleet-model.js';
import { LABEL_RE, UNRESTRICTED_CONSEQUENCE, adminView, shortFingerprint, shortID } from './fleet-admin-model.js';
import { writeClipboard } from './insecure-origin.js';
import { errText } from './cell-format.js';
import { CopyCode, FaTable } from './fa-table.js';
import { HasStopped, UntrustDialog, WillStop } from './fleet-admin-stops.js';
import { LinksAgainDialog, linkWay, withLinksAgain } from './fleet-links-again.js';

const html = htm.bind(h);

// ADMIN_POLL_MS paces the status re-read while the admin view is on screen,
// so a peer coming online or a CLI-side change shows without a reload.
const ADMIN_POLL_MS = 5000;

// SUB_PAGES are the admin sections. The setup guide comes first: it is where
// the view opens until this node is joined, trusts a peer and shares a group.
// Their ids are the /fleet-admin/<section> routes: keep KNOWN_SUBTABS in
// nav-history-core.js in step.
export const SUB_PAGES = Object.freeze([
  { id: 'setup', label: 'Setup guide' },
  { id: 'peers', label: 'Peers' },
  { id: 'harnesses', label: 'Harnesses' },
  { id: 'run', label: 'Run scripts' },
  { id: 'spawns', label: 'Spawn requests' },
  { id: 'invites', label: 'Invites & joining' },
  { id: 'grants', label: 'Peer grants' },
  { id: 'models', label: 'Model gateways' },
  { id: 'sharing', label: 'Usage sharing' },
  { id: 'profiles', label: 'Profiles & pools' },
  { id: 'offers', label: 'Offers' },
  { id: 'jobs', label: 'Jobs & repos' },
  { id: 'moves', label: 'Moves' },
  { id: 'boards', label: 'Boards' },
  { id: 'audit', label: 'Audit' },
  { id: 'hub', label: 'Hub' },
]);

// pendingSpawnCount counts the spawn requests still open for a decision.
export function pendingSpawnCount(rows, now = Date.now()) {
  return Array.isArray(rows) ? rows.filter((r) => r?.status === 'pending' && !(Date.parse(r.expires_at) < now)).length : 0;
}

function defaultSwitchHome() {
  globalThis.location.assign(nodeHref('', { pathname: toPath(fleetAdminLocation()), search: globalThis.location.search }));
}

async function defaultCopy(text) {
  if (!await writeClipboard(text)) throw new Error('clipboard unavailable');
}

let runActionsSingleton = null;
function defaultRunActions() {
  runActionsSingleton ||= createRunActions();
  return runActionsSingleton;
}
let harnessActionsSingleton = null;
function defaultHarnessActions() {
  harnessActionsSingleton ||= createHarnessActions();
  return harnessActionsSingleton;
}

// localGroups names this node's active groups, the scopes a grant can take.
function localGroups(snap) {
  return (snap?.groups || []).filter((g) => g?.name && !g.archived).map((g) => g.name).sort();
}

// localAgents are this node's agents with a stable ID, the sources an agent
// offer can share.
function localAgents(snap) {
  const seen = new Map();
  for (const a of (snap?.agents || []).concat(snap?.ungrouped || [])) {
    if (a?.agent_id && !seen.has(a.agent_id)) seen.set(a.agent_id, { id: a.agent_id, name: a.title || a.agent_id, label: a.title ? `${a.title} (${a.agent_id})` : a.agent_id });
  }
  return [...seen.values()].sort((x, y) => x.label.localeCompare(y.label));
}

// openHolderPermissions opens the permission editor of a peer-reach holder
// (a local group or agent), where the setup guide sends the operator to add
// more peer-scoped grants than its messaging default.
async function openHolderPermissions(holder, snap) {
  const m = await import('./message-access-dialog-controller.js');
  if (holder.kind !== 'group') return m.openPermEditModal(holder.conv || holder.agent, holder.label);
  const g = (snap?.groups || []).find((x) => x.name === holder.group);
  return m.openGroupPermEditor(holder.group, g?.permissions || [], g?.permission_scopes || {}, g?.unreadable_permission_scopes || [], g?.owner_scopes || {});
}

// setLevel changes a trusted peer's level. peers/trust by instance ID would
// also re-trust a peer untrusted elsewhere since the last poll, so the level
// change re-reads the status first and refuses for a peer no longer trusted.
async function setLevel(actions, opts) {
  const st = await actions.status();
  if (!(st?.peers || []).some((p) => p?.trusted && p.instance_id === opts.instance)) {
    throw new Error('this peer is no longer trusted (untrusted elsewhere) — trust it again from the waiting list');
  }
  return actions.trust(opts);
}

// suggestLabel turns a peer's self-reported name into a valid local label.
export function suggestLabel(row) {
  const s = String(row?.name || '').toLowerCase().replace(/[^a-z0-9_.-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32);
  return LABEL_RE.test(s) ? s : '';
}

function ago(iso, now) {
  const t = Date.parse(iso || '');
  return Number.isFinite(t) ? `${fmtAge(Math.max(0, now - t))} ago` : '—';
}

function Fingerprint({ value, copy, toast }) {
  if (!value) return html`<span class="muted">—</span>`;
  return html`<${CopyCode} class="fa-fp" value=${value} what="Fingerprint" copy=${copy} toast=${toast} />`;
}

function Identity({ self, actions, confirm, toast, copy, reload, onUpdate, onSettings }) {
  const disconnect = () => confirm({
    title: 'Disconnect from the hub?',
    body: `${self.name} stops talking to the hub at ${self.hubURL || 'its configured URL'}. Until you reconnect, `
      + 'no peer can reach this node and this node cannot reach any peer: remote views, mail, attach and '
      + 'remote jobs stop in both directions. Trusted peers and their grants are kept.',
    okLabel: 'Disconnect',
    busyLabel: 'Disconnecting…',
    action: () => actions.setHubEnabled(false),
  }).then((ok) => { if (ok) { toast('Disconnected from the hub', false); reload(); } })
    .catch((error) => toast(`Disconnect failed: ${errText(error)}`, true));
  const reconnect = () => actions.setHubEnabled(true)
    .then(() => { toast('Reconnecting to the hub…', false); reload(); })
    .catch((error) => toast(`Reconnect failed: ${errText(error)}`, true));
  const hubClass = self.hubState === 'connected' ? 'ok' : self.enabled ? 'warn' : 'off';
  return html`<div class="fa-identity ui-card ui-inset">
    <span><span class="fa-k">This node</span> <b>${self.name}</b></span>
    <span><span class="fa-k">Instance</span> <code>${self.id}</code></span>
    <span><span class="fa-k">Fingerprint</span> <${Fingerprint} value=${self.fingerprint} copy=${copy} toast=${toast} /></span>
    <span><span class="fa-k">tclaude</span> <${Button} size="sm" variant="link" id="fleet-node-update-open" class="fa-link" onClick=${onUpdate}>installation…<//></span>
    <span><${AwayControl} confirm=${confirm} toast=${toast} /></span>
    <span><span class="fa-k">Hub</span> ${self.hubURL ? html`<code>${self.hubURL}</code> ` : ''}<span class=${`fa-hub ${hubClass}`} title=${self.hubError || ''}>${self.hubState}</span>${' '}<${Button} size="sm" variant="link" id="fleet-node-settings-open" class="fa-link" title="Hub connection and node labels" onClick=${onSettings}>${self.hubURL ? 'settings…' : 'connect…'}<//></span>
    ${self.enabled
      ? html`<${Button} size="sm" variant="danger" onClick=${disconnect}>Disconnect<//>`
      : self.hubURL ? html`<${Button} size="sm" onClick=${reconnect}>Reconnect<//>` : ''}
  </div>`;
}

// ConsequenceNote spells out what unrestricted trust implies; every dialog
// that grants it repeats it.
function ConsequenceNote() {
  return html`<div class="fa-consequence" role="note"><b>Unrestricted.</b> ${UNRESTRICTED_CONSEQUENCE}</div>`;
}

// TrustDialog trusts a hub-visible instance. It previews first, so the
// operator sees the exact fingerprint the daemon will pin and any default
// profile that would apply, and must confirm the fingerprint was compared out
// of band. Unrestricted trust also sends that fingerprint as the daemon's
// confirmation.
export function TrustDialog({ row, actions, onClose, onDone }) {
  const [label, setLabel] = useState(suggestLabel(row));
  const [noDefault, setNoDefault] = useState(false);
  const [level, setLevel] = useState('restricted');
  const [preview, setPreview] = useState(null);
  const [checked, setChecked] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // seq drops a slower, superseded preview (the profile opt-out toggled).
  const seq = useRef(0);
  const loadPreview = useCallback(() => {
    const n = ++seq.current;
    setPreview(null); setError('');
    return actions.previewTrust({ instance: row.id, noDefaultProfile: noDefault })
      .then((p) => { if (n === seq.current) setPreview(p); })
      .catch((e) => { if (n === seq.current) setError(errText(e)); });
  }, [row.id, noDefault]);
  useEffect(() => { loadPreview(); }, [loadPreview]);
  const profile = preview?.profile || null;
  const effective = profile ? preview.level : level;
  const labelOK = !label || LABEL_RE.test(label);
  const submit = async () => {
    if (!preview || !checked || !labelOK || busy) return;
    setBusy(true); setError('');
    try {
      await actions.trust({
        instance: row.id, label,
        level: profile ? '' : level,
        noDefaultProfile: noDefault,
        previewToken: preview.plan?.preview_token || '',
        confirmFingerprint: effective === 'unrestricted' ? preview.fingerprint : '',
      });
      onDone(`Trusted ${label || row.label} (${effective})`);
    } catch (e) {
      setError(errText(e));
      if (['stale_preview', 'profile', 'preview_required'].includes(e?.code)) loadPreview();
    } finally { setBusy(false); }
  };
  const plan = preview?.plan;
  return html`<${Dialog} id="fleet-trust-modal" onClose=${onClose} blocked=${busy} title=${html`Trust ${row.label}?`}>
    <div class="fa-dl">
      <span class="fa-k">Instance</span><code class="fa-wrap">${row.id}</code>
      <span class="fa-k">Fingerprint</span><code class="fa-wrap fa-fp-full">${preview?.fingerprint || row.fingerprint || '…'}</code>
      ${row.name && html`<span class="fa-k">Reports name</span><span>${row.name}</span>`}
    </div>
    <label class="cron-create-row"><span class="cron-create-label">Local label</span>
      <input id="fleet-trust-label" type="text" value=${label} placeholder="optional, a-z 0-9 - _ ." autocomplete="off" spellcheck="false"
        onInput=${(e) => setLabel(e.currentTarget.value)} onKeyDown=${(e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); if (!busy && preview && checked && labelOK) submit(); } }} />
    </label>
    ${!labelOK && html`<div class="cron-create-error ui-error-box">Labels are 1–32 characters of a-z, 0-9, - _ .</div>`}
    ${profile
      ? html`<div class="fa-profile">Default profile <b>${profile.name}</b> applies: level <b>${preview.level}</b>${plan ? `, ${plan.changes?.length || 0} change(s), ${plan.security_changes || 0} security-relevant` : ''}.
          <label><input name="fleet-admin-island-input" type="checkbox" checked=${noDefault} onChange=${(e) => setNoDefault(e.currentTarget.checked)} /> Don't apply the default profile</label></div>`
      : html`<div class="fa-levels" role="radiogroup" aria-label="Trust level">
          ${noDefault && html`<label><input name="fleet-admin-island-input" type="checkbox" checked=${noDefault} onChange=${(e) => setNoDefault(e.currentTarget.checked)} /> Don't apply the default profile</label>`}
          <label><input type="radio" name="fa-level" checked=${level === 'restricted'} onChange=${() => setLevel('restricted')} /> <b>Restricted</b> — the peer gets only the grants you give it</label>
          <label><input type="radio" name="fa-level" checked=${level === 'unrestricted'} onChange=${() => setLevel('unrestricted')} /> <b>Unrestricted</b></label>
        </div>`}
    ${plan?.conflicts?.length > 0 && html`<div class="cron-create-error ui-error-box">Profile conflicts: ${plan.conflicts.join('; ')}</div>`}
    <${LinksAgain} links=${preview?.was ? [] : preview?.links} label=${label && labelOK ? label : row.label} level=${effective} />
    ${effective === 'unrestricted' && html`<${ConsequenceNote} />`}
    <label class="fa-ack"><input id="fleet-trust-ack" type="checkbox" checked=${checked} onChange=${(e) => setChecked(e.currentTarget.checked)} />
      <span>I compared this fingerprint with ${row.label}'s operator over another channel (e.g. <code>tclaude federation identity</code> on their node)</span></label>
    <div class="cron-create-error ui-error-box" role="alert">${error}</div>
    <div class="modal-buttons">
      <${Button} disabled=${busy} onClick=${onClose}>Cancel</${Button}>
      <span class="spacer"></span>
      <${Button} id="fleet-trust-submit" variant=${effective === 'unrestricted' ? 'danger' : 'primary'} disabled=${busy || !preview || !checked || !labelOK} onClick=${submit}>
        ${busy ? 'Trusting…' : effective === 'unrestricted' ? 'Trust unrestricted' : 'Trust'}
      </${Button}>
    </div>
  </${Dialog}>`;
}

// UnrestrictDialog widens a trusted peer to unrestricted: the consequence and
// the full fingerprint are shown, and the fingerprint is sent as confirmation.
export function UnrestrictDialog({ row, actions, onClose, onDone }) {
  const [checked, setChecked] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submit = async () => {
    if (!checked || busy) return;
    setBusy(true); setError('');
    try {
      await setLevel(actions, { instance: row.id, level: 'unrestricted', confirmFingerprint: row.fingerprint });
      onDone(`${row.label} is now unrestricted`);
    } catch (e) { setError(errText(e)); } finally { setBusy(false); }
  };
  return html`<${Dialog} id="fleet-level-modal" onClose=${onClose} blocked=${busy} title=${html`Make ${row.label} unrestricted?`}>
    <div class="fa-dl">
      <span class="fa-k">Instance</span><code class="fa-wrap">${row.id}</code>
      <span class="fa-k">Fingerprint</span><code class="fa-wrap fa-fp-full">${row.fingerprint || '—'}</code>
    </div>
    <${ConsequenceNote} />
    <label class="fa-ack"><input id="fleet-level-ack" type="checkbox" checked=${checked} onChange=${(e) => setChecked(e.currentTarget.checked)} />
      <span>I understand, and this is ${row.label}'s fingerprint</span></label>
    <div class="cron-create-error ui-error-box" role="alert">${error}</div>
    <div class="modal-buttons">
      <${Button} disabled=${busy} onClick=${onClose}>Cancel</${Button}>
      <span class="spacer"></span>
      <${Button} variant="danger" id="fleet-level-submit" disabled=${busy || !checked || !row.fingerprint} onClick=${submit}>${busy ? 'Saving…' : 'Make unrestricted'}</${Button}>
    </div>
  </${Dialog}>`;
}

// linkCarries says what a link of the trust preview's carries at a level.
const linkCarries = (l, level) => {
  const { messages, channels, why } = l[level] || {};
  if (channels) return 'messages and open chat channels';
  if (messages) return 'messages only';
  // The link itself is as it is for a peer that sees every group.
  if (why === 'unshared') return `nothing until you share ${l.group} with it, then ${linkCarries(l, 'unrestricted')}`;
  return { unconfirmed: 'nothing until it confirms the link', off: 'nothing, its messages are turned off here' }[why] || 'nothing';
};

// RestrictDialog lowers a peer to its explicit grants. Its links between groups stay as they were
// set, so those that still open chat channels here are named, each with a way to have it carry
// messages only, and so are those that stop: only unrestricted trust let them in. Nothing is changed before the operator restricts.
export function RestrictDialog({ row, actions, onClose, onDone }) {
  const [links, setLinks] = useState(null);
  const [ending, setEnding] = useState([]);
  const [only, setOnly] = useState(() => new Set());
  const [restricted, setRestricted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [unread, setUnread] = useState('');
  const [stops, setStops] = useState(null);
  const [stopped, setStopped] = useState([]);
  const [over, setOver] = useState(false); // all is done, and what stopped is listed
  useEffect(() => {
    let gone = false;
    actions.previewTrust({ instance: row.id })
      .then((p) => {
        if (gone) return;
        setStops(p?.stops || { items: [] });
        const into = (p?.links || []).filter((l) => l.direction === 'in');
        setEnding(into.filter((l) => l.unrestricted.messages && !l.restricted.messages));
        setLinks(into.filter((l) => l.restricted.channels));
      })
      .catch((e) => { if (!gone) { setLinks([]); setUnread(errText(e)); } });
    return () => { gone = true; };
  }, [row.id]);
  const mark = (id, on) => setOnly((was) => { const next = new Set(was); if (on) next.add(id); else next.delete(id); return next; });
  const submit = async () => {
    if (busy || !links) return;
    setBusy(true); setError('');
    let list = stopped;
    try {
      if (!restricted) { list = (await setLevel(actions, { instance: row.id, level: 'restricted' }))?.stopped || []; setStopped(list); setRestricted(true); }
    } catch (e) { setError(errText(e)); setBusy(false); return; }
    const failed = [];
    for (const link of links.filter((l) => only.has(l.id))) {
      try {
        await actions.messagesOnly(link).catch((e) => { if (e?.status !== 404) throw e; }); // 404: the link is gone
        mark(link.id, false);
        setLinks((all) => all.filter((l) => l.id !== link.id));
      } catch (e) { failed.push(errText(e)); }
    }
    setBusy(false);
    if (failed.length) setError(`${row.label} is restricted, but ${failed.length === 1 ? 'a link still opens' : `${failed.length} links still open`} chat channels: ${failed[0]}`);
    else if (list.length) setOver(true);
    else {
      onDone(`${row.label} is now restricted${only.size ? `, ${only.size} link${only.size === 1 ? '' : 's'} set to messages only` : ''}`);
    }
  };
  const restrictedNow = () => onDone(`${row.label} is now restricted${only.size ? `, ${only.size} link${only.size === 1 ? '' : 's'} set to messages only` : ''}`);
  if (over) return html`<${Dialog} id="fleet-restrict-modal" onClose=${restrictedNow} title=${`${row.label} is now restricted`}>
    <${HasStopped} stopped=${stopped} label=${row.label} />
    <div class="modal-buttons"><span class="spacer"></span><${Button} variant="primary" id="fleet-restrict-close" onClick=${restrictedNow}>Close<//></div>
  <//>`;
  return html`<${Dialog} id="fleet-restrict-modal" onClose=${restricted ? () => onDone(`${row.label} is now restricted`) : onClose} blocked=${busy} title=${html`Restrict ${row.label}?`}>
    <p class="fa-para">${row.label} loses the implicit access unrestricted trust gave it: from now on it can do only what its explicit peer grants (${row.grants.total}) and its links between groups allow.</p>
    ${links === null && html`<p class="fa-para muted">Reading its links…</p>`}
    ${unread && html`<div class="cron-create-error ui-error-box">Its links could not be read (${unread}). They stay as they are: see the links in the Groups tab.</div>`}
    ${links?.length > 0 && html`<div class="fa-links">
      <p class="fa-para">These links stay as they were set, and still open chat channels here to it:</p>
      <ul>${links.map((l) => html`<li key=${l.id} data-link=${l.id}><span>${linkWay(l, row.label)}</span>
        <label><input name="fleet-restrict-link" type="checkbox" checked=${only.has(l.id)} disabled=${busy} onChange=${(e) => mark(l.id, e.currentTarget.checked)} /> messages only</label></li>`)}</ul>
    </div>`}
    ${ending.length > 0 && html`<div class="fa-links fa-links-ending">
      <p class="fa-para">These carry nothing from now on, messages neither, until you share the group with it:</p>
      <ul>${ending.map((l) => html`<li key=${l.id} data-link=${l.id}><span>${linkWay(l, row.label)}</span></li>`)}</ul>
    </div>`}
    ${restricted ? stopped.length > 0 && html`<${HasStopped} stopped=${stopped} label=${row.label} />` : html`<${WillStop} stops=${stops} label=${row.label} unread=${unread} />`}
    <div class="cron-create-error ui-error-box" role="alert">${error}</div>
    <div class="modal-buttons">
      <${Button} disabled=${busy} onClick=${restricted ? () => onDone(`${row.label} is now restricted`) : onClose}>${restricted ? 'Close' : 'Cancel'}</${Button}>
      <span class="spacer"></span>
      <${Button} variant="danger" id="fleet-restrict-submit" disabled=${busy || !links} onClick=${submit}>${busy ? 'Saving…' : restricted ? 'Try again' : 'Restrict'}</${Button}>
    </div>
  </${Dialog}>`;
}

// LinksAgain names the links that a machine had before it was untrusted, and what they carry
// when it is trusted again.
function LinksAgain({ links, label, level }) {
  if (!links?.length) return null;
  return html`<div class="fa-links fa-links-again" role="note">
    <p class="fa-para"><b>It was trusted before.</b> ${links.length === 1 ? 'This link between groups is still there. When you trust it, it carries:' : 'These links between groups are still there. When you trust it, they carry:'}</p>
    <ul>${links.map((l) => html`<li key=${l.id} data-link=${l.id}><span>${linkWay(l, label)}</span><span class=${l[level]?.channels ? 'fa-links-open' : 'muted'}>${linkCarries(l, level)}</span></li>`)}</ul>
    <p class="fa-para muted">To change or remove one, open the links in the Groups tab, before or after.</p>
  </div>`;
}

function grantsCell(g) {
  if (!g.total) return html`<span class="muted">none</span>`;
  const parts = [g.nodeWide && `${g.nodeWide} node-wide`, g.scoped && `${g.scoped} group`].filter(Boolean).join(' · ');
  return html`<span title=${parts}>${g.total} <span class="muted">(${parts})</span></span>`;
}

function PeersPage({ view, now, onTrust, onUnrestrict, onRestrict, onUntrust, onGrants, onKey, onPropose, proposable }) {
  return html`<div class="fa-peers">
    <h4>This node</h4>
    <${FaTable} id="fleet-self" head=${['Node', 'Instance', 'Fingerprint', 'Level', 'Seen']}><tr data-self=${view.self.id}>
        <td><span class="fa-dot on" title="online"></span> <b>${view.self.name}</b> <span class="muted">(this node)</span></td>
        <td><code title=${view.self.id}>${shortID(view.self.id)}</code></td>
        <td><code title=${view.self.fingerprint}>${shortFingerprint(view.self.fingerprint)}</code></td>
        <td>self</td><td>online</td>
      </tr><//>
    <h4>Trusted peers <span class="muted">${view.trusted.length}</span></h4>
    ${view.trusted.length === 0
      ? html`<div class="empty">No trusted peers yet. Trust an instance below once its operator has read you its fingerprint.</div>`
      : html`<${FaTable} id="fleet-trusted" head=${['Peer', 'Instance', 'Fingerprint', 'Level', 'Seen', 'Grants', 'Pools', '']}>${view.trusted.map((r) => html`<tr key=${r.id} data-peer=${r.id}>
          <td><span class=${`fa-dot${r.online ? ' on' : ''}`} title=${r.online ? 'online' : 'offline'}></span> <b>${r.label}</b>${r.name && r.name !== r.label ? html` <span class="muted">${r.name}</span>` : ''}</td>
          <td><code title=${r.id}>${shortID(r.id)}</code></td>
          <td><code title=${r.fingerprint}>${shortFingerprint(r.fingerprint)}</code>${keyBadge(r.keyTransition) && html` <${Button} size="sm" variant="link" class="fa-link" data-fa="key" title=${keyBadge(r.keyTransition).title} onClick=${() => onKey(r)}><span class=${keyBadge(r.keyTransition).cls}>${keyBadge(r.keyTransition).text}</span><//>`}</td>
          <td><span class=${`fa-level ${r.level}`}>${r.level}</span></td>
          <td>${r.online ? 'online' : ago(r.lastSeen, now)}</td>
          <td>${grantsCell(r.grants)}</td>
          <td>${r.pools.length ? r.pools.join(', ') : html`<span class="muted">—</span>`}</td>
          <td class="fa-acts">
            <${Button} size="sm" data-fa="grants" onClick=${() => onGrants(r)}>Grants…<//>
            ${onPropose && proposable?.has(r.id) && html`<${Button} size="sm" data-fa="propose" title=${`Offer ${r.label} groups to see and cross-node links; nothing changes until their operator accepts`} onClick=${() => onPropose(r)}>Propose…<//>`}
            ${r.level === 'unrestricted'
              ? html`<${Button} size="sm" data-fa="restrict" onClick=${() => onRestrict(r)}>Restrict…<//>`
              : html`<${Button} size="sm" data-fa="unrestrict" onClick=${() => onUnrestrict(r)}>Make unrestricted…<//>`}
            <${Button} size="sm" variant="ghost danger" data-fa="untrust" onClick=${() => onUntrust(r)}>Untrust…<//>
          </td>
        </tr>`)}<//>`}
    <h4>Waiting to be trusted <span class="muted">${view.waiting.length}</span></h4>
    ${view.waiting.length === 0
      ? html`<div class="empty">No other instances visible on the hub.</div>`
      : html`<${FaTable} id="fleet-waiting" head=${['Reports name', 'Instance', 'Fingerprint', 'Seen', '']}>${view.waiting.map((r) => html`<tr key=${r.id} data-peer=${r.id}>
          <td><span class=${`fa-dot${r.online ? ' on' : ''}`} title=${r.online ? 'online' : 'offline'}></span> ${r.name || html`<span class="muted">unnamed</span>`}${r.asks && html` <span class="fa-asks" title="This instance asked to be trusted; its note is on the map">🤝 asks to be trusted</span>`}</td>
          <td><code title=${r.id}>${shortID(r.id)}</code></td>
          <td><code title=${r.fingerprint}>${shortFingerprint(r.fingerprint)}</code></td>
          <td>${r.online ? 'online' : ago(r.lastSeen, now)}</td>
          <td class="fa-acts"><${Button} size="sm" variant="primary" data-fa="trust" onClick=${() => onTrust(r)}>Trust…<//></td>
        </tr>`)}<//>`}
  </div>`;
}

async function loadProposable() {
  const response = await fetch('/api/federation/link-targets', { credentials: 'same-origin' });
  if (!response.ok) return null;
  const body = await response.json();
  return new Set((body?.peers || []).filter((peer) => peer?.link_capable).map((peer) => peer.peer));
}

// FleetAdmin is the top-level "Fleet" view: this node's federation identity,
// hub connection and the peers it trusts. Its data is this node's own (never
// a peer's), so a peer view hands the page back to this node.
export function FleetAdmin({
  state, actions: fleetActions, harnessActions = defaultHarnessActions(), runActions = defaultRunActions(), confirm = shellConfirm, toast = shellToast, copy = defaultCopy, snapshot = dashboardState.snapshot,
  timers = globalThis, now = () => Date.now(), remote = remoteNodeID(), switchHome = defaultSwitchHome, updateActions,
}) {
  const active = state.view.value.adminActive;
  // The links that a change on any of the pages brought back, until the operator has read them.
  const [linksAgain, setLinksAgain] = useState([]);
  const actions = useMemo(() => withLinksAgain(fleetActions, (links) => setLinksAgain((was) => [...was.filter((l) => !links.some((n) => n.id === l.id)), ...links])), [fleetActions]);
  const [status, setStatus] = useState(null);
  const [pools, setPools] = useState([]);
  const [failure, setFailure] = useState('');
  // With no page asked for, Fleet lands on the guide until setup is done,
  // else on Peers. The landing is decided once, from the first status read,
  // so finishing a step (or a hub blip) never swaps the page under the
  // operator. The section lives in fleetAdminPage so the history router can
  // read and restore it (/fleet-admin/<section>).
  const page = fleetAdminPage.value;
  // setPage is the operator choosing a section: on screen it also becomes a
  // history entry. Off screen (a section asked for before the tab is shown)
  // the nav click that follows records it.
  const setPage = (id) => {
    if (!setFleetAdminPage(id) || !state.view.peek().adminActive) return;
    document.dispatchEvent(new CustomEvent('tclaude:navigated', { detail: { location: fleetAdminLocation(id) } }));
  };
  const landing = useRef('');
  const [dialog, setDialog] = useState(null);
  // The peer or pool Peer grants shows: picking one there is a history step
  // (/fleet-admin/grants/<id>); set from another section, it rides on the
  // section's own step.
  const grantTarget = fleetGrantTarget.value;
  const setGrantTarget = (target) => {
    if (!setFleetGrantTarget(target) || fleetAdminPage.peek() !== 'grants' || !state.view.peek().adminActive) return;
    document.dispatchEvent(new CustomEvent('tclaude:navigated', { detail: { location: fleetAdminLocation() } }));
  };
  const openGrants = (target) => { setFleetGrantTarget(target); setPage('grants'); };
  // runPreselect is the Run target another page sent the operator to (the hub).
  const [runPreselect, setRunPreselect] = useState('');
  const [tick, setTick] = useState(0);
  const reload = () => setTick((n) => n + 1);
  // Peers' spawn requests waiting for this operator: the Spawn requests badge.
  const [pendingSpawns, setPendingSpawns] = useState(0);
  // Board items this node keeps that have a newer version: the Boards badge.
  const [boardUpdates, setBoardUpdates] = useState(null);
  const loadBoardUpdates = (refresh = false) => (actions.boardUpdates ? actions.boardUpdates(refresh) : Promise.resolve(null))
    .then((u) => { setBoardUpdates(u); return u; }, (e) => { setBoardUpdates({ error: errText(e) }); throw e; });

  useEffect(() => { if (active && remote) switchHome(); }, [active, remote]);
  useEffect(() => { if (active && !remote) loadBoardUpdates().catch(() => {}); }, [active, remote, tick]);
  // Propose… shows only for peers that can receive proposals. A daemon
  // without them answers 404 and the button never appears.
  const [proposable, setProposable] = useState(null);
  useEffect(() => {
    if (!active || remote) return undefined;
    let live = true;
    loadProposable().then((value) => { if (live) setProposable(value); }, () => { if (live) setProposable(null); });
    return () => { live = false; };
  }, [active, remote, tick]);

  useEffect(() => {
    if (!active || remote) return undefined;
    let disposed = false; let timer = null;
    const loop = async () => {
      if (disposed) return;
      if (!globalThis.document?.hidden) {
        try {
          const [st, pl, sr] = await Promise.all([actions.status(), actions.pools().catch(() => []),
            actions.spawnRequests ? actions.spawnRequests().catch(() => null) : null]);
          if (!disposed) { setStatus(st); setPools(pl); setPendingSpawns(pendingSpawnCount(sr)); setFailure(''); }
        } catch (error) {
          if (!disposed) setFailure(error?.status === 404 || error?.status === 403 ? 'unavailable' : errText(error));
        }
      }
      if (!disposed) timer = timers.setTimeout(loop, pollDelay({ base: ADMIN_POLL_MS }));
    };
    loop();
    return () => { disposed = true; timers.clearTimeout(timer); };
  }, [active, remote, tick]);

  // A viewer badge elsewhere asks for the viewers panel, which lives on Peers.
  const focus = viewersFocus.value;
  const opened = viewersOpened.value;
  useEffect(() => { if (focus) setPage('peers'); }, [focus, opened]);
  // Other views (a dropped move's progress) can ask for a section.
  useEffect(() => {
    const on = (e) => {
      if (SUB_PAGES.some((p) => p.id === e.detail)) setPage(e.detail);
    };
    document.addEventListener(FLEET_PAGE_EVENT, on);
    return () => document.removeEventListener(FLEET_PAGE_EVENT, on);
  }, []);
  // Back/Forward onto a /fleet-admin location shows its section; the bare
  // path is the landing.
  useEffect(() => {
    const restore = (e) => {
      const loc = e.detail?.location;
      if (loc?.tab !== 'fleet-admin') return;
      setRunPreselect('');
      setFleetAdminPage(loc.subtab || '');
      if (loc.subtab === 'grants') setFleetGrantTarget(loc.selection || '');
    };
    document.addEventListener('tclaude:restore-location', restore);
    return () => document.removeEventListener('tclaude:restore-location', restore);
  }, []);
  if (remote) return html`<div class="empty">Opening fleet administration on this node…</div>`;
  if (failure === 'unavailable') return html`<div class="empty">Federation is not available on this daemon. Link nodes with <code>tclaude federation connect</code> (see docs/federation.md).</div>`;
  const view = adminView(status, { pools });
  if (!view) return html`<div class="empty">${failure ? `Could not read federation status: ${failure}` : 'Loading…'}</div>`;

  const done = (msg) => { setDialog(null); toast(msg, false); reload(); };
  const untrust = (r) => setDialog({ kind: 'untrust', row: r });

  const progress = setupProgress(view);
  if (!landing.current) landing.current = progress.complete ? 'peers' : 'setup';
  const sub = SUB_PAGES.find((p) => p.id === (page || landing.current)) || SUB_PAGES[1];
  return html`<div class="fleet-admin">
    <${Identity} self=${view.self} actions=${actions} confirm=${confirm} toast=${toast} copy=${copy} reload=${reload} onUpdate=${() => setDialog({ kind: 'update' })} onSettings=${() => setDialog({ kind: 'settings' })} />
    <${Tabs} class="fa-subnav" label="Fleet administration views" value=${sub.id}
      onSelect=${(id) => { if (id !== sub.id) { setRunPreselect(''); setPage(id); } }}
      items=${SUB_PAGES.map((p) => ({ key: p.id, class: 'fa-subtab', label: html`${p.label}${p.id === 'setup' && !progress.complete
        ? html` <span class="ui-tag ui-tag-accent fa-badge fa-badge-setup" id="fleet-setup-progress" title="Setup steps done">${progress.done}/${progress.total}</span>` : ''}${p.id === 'spawns' && pendingSpawns > 0
        ? html` <span class="ui-tag ui-tag-accent fa-badge" id="fleet-spawns-pending-count" title="Spawn requests from peers waiting for your decision">${pendingSpawns}</span>` : ''}${p.id === 'boards' && boardUpdates?.updates?.length > 0
        ? html` <span class="ui-tag ui-tag-accent fa-badge" id="fleet-boards-update-count" title="Items you keep have a newer version">${boardUpdates.updates.length}</span>` : ''}` }))} />
    ${sub.id === 'setup'
      ? html`<${SetupGuide} onSeen=${state.markSetupSeen} onHub=${() => setPage('hub')} view=${view} groups=${localGroups(snapshot.value)} agents=${localAgents(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast} copy=${copy} reload=${reload}
          onTrust=${(r) => setDialog({ kind: 'trust', row: r })} onSettings=${() => setDialog({ kind: 'settings' })} onPeers=${() => setPage('peers')}
          onOpenGrants=${openGrants} onPermissions=${(holder) => openHolderPermissions(holder, snapshot.value).catch((e) => toast(`Permissions: ${errText(e)}`, true))} />`
      : sub.id === 'peers'
      ? html`${active && html`<${ViewersPanel} view=${view} actions=${actions} confirm=${confirm} toast=${toast} timers=${timers} />`}<${PeersPage} view=${view} now=${now()} proposable=${proposable} onPropose=${remote ? null : (r) => { try { openProposalComposer(r.id); } catch (e) { toast(`Propose: ${e?.message || e}`, true); } }} onKey=${(r) => setDialog({ kind: 'key', row: r })} onTrust=${(r) => setDialog({ kind: 'trust', row: r })}
          onUnrestrict=${(r) => setDialog({ kind: 'unrestrict', row: r })} onRestrict=${(r) => setDialog({ kind: 'restrict', row: r })} onUntrust=${untrust}
          onGrants=${(r) => openGrants(r.id)} />`
      : sub.id === 'harnesses'
      ? html`<${HarnessesPage} view=${view} actions=${harnessActions} confirm=${confirm} toast=${toast} copy=${copy} timers=${timers} />`
      : sub.id === 'run'
      ? html`<${RunPage} key=${runPreselect} view=${view} actions=${runActions} confirm=${confirm} toast=${toast} timers=${timers} preselect=${runPreselect} />`
      : sub.id === 'spawns'
      ? html`<${SpawnRequestsPage} view=${view} pools=${pools} actions=${actions} confirm=${confirm} toast=${toast} now=${now()} />`
      : sub.id === 'moves'
      ? html`<${MovesPage} view=${view} agents=${localAgents(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast} now=${now()} />`
      : sub.id === 'invites'
      ? html`<${InvitesPage} view=${view} groups=${localGroups(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast} copy=${copy} now=${now()} />`
      : sub.id === 'profiles'
      ? html`<${ProfilesPage} view=${view} pools=${pools} groups=${localGroups(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast} reload=${reload}
          onOpenGrants=${openGrants} />`
      : sub.id === 'offers'
      ? html`<${OffersPage} view=${view} agents=${localAgents(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast} />`
      : sub.id === 'jobs'
      ? html`<${JobsPage} view=${view} pools=${(pools || []).map((p) => p.name)} groups=${localGroups(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast} timers=${timers} active=${active} />`
      : sub.id === 'models'
      ? html`<${ModelsPage} view=${view} actions=${actions} confirm=${confirm} toast=${toast} now=${now()} />`
      : sub.id === 'sharing'
      ? html`<${SharingPage} actions=${actions} confirm=${confirm} toast=${toast} now=${now()} />`
      : sub.id === 'boards'
      ? html`<${BoardsPage} view=${view} actions=${actions} confirm=${confirm} toast=${toast} copy=${copy} updates=${boardUpdates} loadUpdates=${loadBoardUpdates} />`
      : sub.id === 'hub'
      ? html`<${HubPage} view=${view} actions=${actions} updateActions=${updateActions} confirm=${confirm} toast=${toast} copy=${copy} timers=${timers} onRunHub=${() => { setRunPreselect('hub'); setPage('run'); }} />`
      : sub.id === 'grants'
      ? html`<${GrantsPage} view=${view} pools=${pools} groups=${localGroups(snapshot.value)} actions=${actions} confirm=${confirm} toast=${toast}
          target=${grantTarget} setTarget=${setGrantTarget} />`
      : html`<${AuditPage} view=${view} actions=${actions} now=${now()} />`}
    ${dialog?.kind === 'trust' && html`<${TrustDialog} row=${dialog.row} actions=${actions} onClose=${() => setDialog(null)} onDone=${done} />`}
    ${dialog?.kind === 'key' && html`<${KeyTransitionDialog} row=${view.trusted.find((r) => r.id === dialog.row.id && r.keyTransition) || dialog.row} resolved=${!view.trusted.some((r) => r.id === dialog.row.id && r.keyTransition)} copy=${copy} toast=${toast} onClose=${() => setDialog(null)} />`}
    ${dialog?.kind === 'settings' && html`<${NodeSettingsDialog} self=${view.self} peers=${view.trusted} actions=${actions} confirm=${confirm} toast=${toast} onClose=${() => setDialog(null)} onDone=${done} />`}
    ${dialog?.kind === 'update' && html`<${NodeUpdateDialog} node=${{ id: view.self.id, label: view.self.name, local: true }} actions=${updateActions} confirm=${confirm} toast=${toast} timers=${timers} onClose=${() => setDialog(null)} />`}
    ${dialog?.kind === 'unrestrict' && html`<${UnrestrictDialog} row=${dialog.row} actions=${actions} onClose=${() => setDialog(null)} onDone=${done} />`}
    ${dialog?.kind === 'untrust' && html`<${UntrustDialog} row=${dialog.row} actions=${actions} onClose=${() => setDialog(null)} onDone=${done} />`}
    ${dialog?.kind === 'restrict' && html`<${RestrictDialog} row=${dialog.row} actions=${actions} onClose=${() => setDialog(null)} onDone=${done} />`}
    ${linksAgain.length > 0 && html`<${LinksAgainDialog} links=${linksAgain} actions=${actions} onClose=${() => setLinksAgain([])} />`}
  </div>`;
}

export function mountFleetAdminIsland({ host, state, actions, registerCleanup }) {
  render(html`<${FleetAdmin} state=${state} actions=${actions} />`, host);
  registerCleanup(() => render(null, host));
}
