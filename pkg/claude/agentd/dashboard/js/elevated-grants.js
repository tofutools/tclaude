// What an agent holds beyond its usual access, and what the operator can do
// about each grant: shared by the Elevated access band in an agent's window
// (companion-approval.js ElevatedBand) and the permissions editor
// (message-access-dialog-island.js), so both say and do the same thing.
//
//   sudo      time-bounded: +30m extends it, End ends it now.
//   standing  this agent's own permanent grant: Revoke sets it back to Default.
//             A Steward's grant stored for future Stewards asks first whether
//             to end it for them too.
//   inherited from a group's grants, which other members share: not revoked
//             here, only linked to that group's permissions.
import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { timeLeft } from './companion-model.js';
import { Button, Select } from './ui-components.js';

const html = htm.bind(h);

// SUDO_EXTEND is what one +30m adds, on the band and in the permissions
// editor alike. The daemon still holds it to the agent's sudo maximum.
export const SUDO_EXTEND = '30m';

export function Words({ plain, wizard }) {
  return html`<span class="theme-copy-regular">${plain}</span><span class="theme-copy-wizard">${wizard}</span>`;
}

async function failure(response) {
  const text = (await response.text?.()) || '';
  try {
    const body = JSON.parse(text);
    return body.message || body.error || text;
  } catch (_) { return text || `${response.status}`; }
}

async function send(fetchImpl, url, init) {
  const response = await fetchImpl(url, { credentials: 'same-origin', ...init });
  if (!response.ok) throw new Error(await failure(response));
}

// extendSudoGrant pushes one sudo grant's end out by SUDO_EXTEND.
export function extendSudoGrant(fetchImpl, id, duration = SUDO_EXTEND) {
  return send(fetchImpl, `/api/sudo/${encodeURIComponent(id)}/extend`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ duration }),
  });
}

// endSudoGrant ends one sudo grant now. A grant stored for future Stewards
// ends for them too: sudo is temporary, and the agent can ask again.
export function endSudoGrant(fetchImpl, id) {
  return send(fetchImpl, `/api/sudo/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

// revokeStandingGrant sets one of an agent's own grants back to Default. For a
// grant stored for future Stewards, keepStored leaves what is stored, so only
// this Steward loses it; otherwise it ends for them too.
export function revokeStandingGrant(fetchImpl, conv, slug, { stored = false, keepStored = false } = {}) {
  return send(fetchImpl, '/api/permissions', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ conv, overrides: { [slug]: 'default' }, ...(stored ? { carry: { [slug]: !!keepStored } } : {}) }),
  });
}

// elevatedRows is the band's list, one row per grant: sudo first (it ends by
// itself), then standing, then what comes from a group.
export function elevatedRows(access) {
  if (!access) return [];
  return [
    ...access.sudo.map((grant) => ({ kind: 'sudo', key: `sudo:${grant.id}`, slug: grant.slug, grant })),
    ...access.standing.map((slug) => ({ kind: 'standing', key: `standing:${slug}`, slug, stored: !!access.stored?.has(slug) })),
    ...access.inherited.map((slug) => ({ kind: 'inherited', key: `inherited:${slug}`, slug, groups: access.inheritedFrom?.[slug] || [] })),
  ];
}

// grantNote says where a grant comes from and, for sudo, how long it has.
export function grantNote(row) {
  if (row.kind === 'sudo') {
    return html`<${Words} plain=${`sudo · ${timeLeft(row.grant.remaining_seconds)} left`} wizard=${`boon · ${timeLeft(row.grant.remaining_seconds)} left`} />${row.grant.carried ? ' · also future Stewards' : ''}`;
  }
  if (row.kind === 'standing') {
    return row.stored
      ? html`<${Words} plain="standing · also future Stewards" wizard="bound · all future Stewards" />`
      : html`<${Words} plain="standing" wizard="bound" />`;
  }
  return row.groups.length
    ? html`<${Words} plain=${`from group ${row.groups.join(', ')}`} wizard=${`from party ${row.groups.join(', ')}`} />`
    : html`<${Words} plain="from a group" wizard="from a party" />`;
}

// StoredRevokeChoice asks who a revoked stored grant ends for. Ending it for
// future Stewards too is what Default has always done, so it stays the first
// choice; keeping it ends it for the running Steward only.
export function StoredRevokeChoice({ slug, keep, onChange, disabled = false, className = '' }) {
  return html`<${Select} size="sm" class=${`elevated-revoke-scope ${className}`.trim()} aria-label=${`Who revoking ${slug} ends it for`}
    disabled=${disabled} title="A stored grant is given to each new Steward"
    onChange=${(event) => onChange(event.currentTarget.value === 'this')}>
    <option value="all" selected=${!keep}>Also future Stewards</option>
    <option value="this" selected=${keep}>This Steward only</option>
  <//>`;
}

// GrantActions are one grant's controls. act carries the calls (so a caller
// can run them through its own busy and error handling); openGroup opens a
// group's permissions, and is left out where that editor is not reachable.
export function GrantActions({ row, busy, act, openGroup = null }) {
  const [confirming, setConfirming] = useState(false);
  const [keep, setKeep] = useState(false);
  if (row.kind === 'sudo') {
    return html`<span class="elevated-actions">
      <${Button} size="sm" class="elevated-extend" disabled=${busy} aria-label=${`Add ${SUDO_EXTEND} to ${row.slug}`}
        title=${`Add ${SUDO_EXTEND} to this grant`} onClick=${() => act.extend(row)}>+${SUDO_EXTEND}<//>
      <${Button} size="sm" class="elevated-end" disabled=${busy} aria-label=${`End ${row.slug}`}
        title=${row.grant.carried ? 'Ends it now, for future Stewards too' : 'Ends it now'} onClick=${() => act.end(row)}><${Words} plain="End" wizard="Dispel" /><//>
    </span>`;
  }
  if (row.kind === 'standing') {
    if (!confirming) {
      return html`<span class="elevated-actions">
        <${Button} size="sm" class="elevated-revoke" disabled=${busy} aria-label=${`Revoke ${row.slug}`}
          title="Set it back to Default" onClick=${() => { setKeep(false); setConfirming(true); }}><${Words} plain="Revoke…" wizard="Unbind…" /><//>
      </span>`;
    }
    return html`<span class="elevated-actions elevated-confirm" role="group" aria-label=${`Revoke ${row.slug}?`}>
      ${row.stored ? html`<${StoredRevokeChoice} slug=${row.slug} keep=${keep} onChange=${setKeep} disabled=${busy} />`
    : html`<span class="elevated-confirm-q">Revoke?</span>`}
      <${Button} size="sm" class="elevated-revoke-cancel" disabled=${busy} onClick=${() => setConfirming(false)}>Cancel<//>
      <${Button} size="sm" variant="danger" class="elevated-revoke-confirm" disabled=${busy}
        onClick=${async () => { if (await act.revoke(row, keep)) setConfirming(false); }}><${Words} plain="Revoke" wizard="Unbind" /><//>
    </span>`;
  }
  if (!openGroup || !row.groups.length) return null;
  return html`<span class="elevated-actions">${row.groups.map((group) => html`<${Button} key=${group} size="sm" variant="link"
    class="elevated-group" title=${`Open ${group}'s permissions: other members share them`} onClick=${() => openGroup(group)}>${group} ⚙<//>`)}</span>`;
}
