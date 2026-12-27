import { h } from 'preact';
import { ProfileEditor } from './fleet-admin-profile-editor.js';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { changeText, grantText, peerLabelFor, POOL_NAME_RE, profileSummary, UNRESTRICTED_CONSEQUENCE } from './fleet-admin-model.js';
import { PeerCombobox, namedItems } from './registry-picker.js';
import { errText } from './cell-format.js';
import { FaTable } from './fa-table.js';
import { HasStopped, WillStop } from './fleet-admin-stops.js';

const html = htm.bind(h);

// ApplyDialog applies a node profile to one trusted peer: it previews the
// plan (every change, how many are security-relevant, conflicts) and commits
// exactly that plan. Making a restricted peer unrestricted repeats the
// consequence and confirms its fingerprint.
export function ApplyDialog({ profile, peers, actions, poolNames = new Map(), onClose, onDone }) {
  const [peer, setPeer] = useState(peers[0]?.id || '');
  const [plan, setPlan] = useState(null);
  const [checked, setChecked] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [stopped, setStopped] = useState(null);
  const row = peers.find((p) => p.id === peer) || null;
  const widens = profile.level === 'unrestricted' && row?.level !== 'unrestricted';
  useEffect(() => {
    if (!peer) return undefined;
    let off = false;
    setPlan(null); setChecked(false); setError('');
    actions.applyProfile(profile.name, { peer })
      .then((p) => { if (!off) setPlan(p); })
      .catch((e) => { if (off) return; setError(errText(e)); if (e?.body?.plan) setPlan({ ...e.body.plan, unread: errText(e) }); });
    return () => { off = true; };
  }, [peer]);
  const changes = plan?.changes || [];
  const conflicts = plan?.conflicts || [];
  const ends = profile.level !== 'unrestricted' && row?.level === 'unrestricted';
  const ready = plan?.preview_token && !conflicts.length && (!widens || checked);
  const apply = async () => {
    if (!ready || busy) return;
    setBusy(true); setError('');
    try {
      const done = await actions.applyProfile(profile.name, { peer, apply: true, previewToken: plan.preview_token, confirmFingerprint: widens ? row.fingerprint : '' });
      if (ends && done?.stops?.length) setStopped(done.stops);
      else onDone(`Applied ${profile.name} to ${row.label}`);
    } catch (e) { setError(errText(e)); } finally { setBusy(false); }
  };
  const finish = () => onDone(`Applied ${profile.name} to ${row.label}`);
  if (stopped) return html`<${Dialog} id="fleet-apply-modal" onClose=${finish} title=${`${row.label} is now restricted`}>
    <${HasStopped} stopped=${stopped} label=${row.label} />
    <div class="modal-buttons"><span class="spacer"></span><${Button} variant="primary" id="fleet-apply-close" onClick=${finish}>Close</${Button}></div>
  </${Dialog}>`;
  return html`<${Dialog} id="fleet-apply-modal" onClose=${onClose} blocked=${busy} title=${html`Apply profile ${profile.name}`}>
    <label class="cron-create-row"><span class="cron-create-label">To peer</span>
      <${PeerCombobox} id="fleet-apply-peer" value=${peer} ariaLabel="To peer"
        items=${namedItems(peers.map((p) => ({ name: p.id, label: p.label, descr: p.level })))}
        onChange=${setPeer} /></label>
    ${!plan && !error ? html`<div class="empty">Previewing…</div>` : plan && html`<div class="fa-plan">
      <div>${changes.length ? `${changes.length} change(s), ${plan.security_changes || 0} security-relevant${plan.future_workers_only ? ' (worker defaults apply to future workers only)' : ''}:` : 'No changes: the peer already matches this profile.'}</div>
      ${changes.length > 0 && html`<ul id="fleet-apply-changes">${changes.map((c, i) => html`<li key=${i} class=${c.security ? 'fa-sensitive' : ''}>${changeText(c, poolNames)}</li>`)}</ul>`}
      ${(plan.pools || []).filter((p) => (p.live_grants || []).length).map((p) => html`<div key=${p.id} class="fa-pool-grants">Via pool <b>${p.name}</b> it gets: ${p.live_grants.map((g, i) => html`${i ? ', ' : ''}<span class=${!g.scope && !g.group_name ? 'fa-warn' : ''}>${grantText(g)}</span>`)}</div>`)}
      ${conflicts.length > 0 && html`<div class="cron-create-error ui-error-box">Conflicts — resolve before applying: ${conflicts.join('; ')}</div>`}
    </div>`}
    ${ends && plan && html`<${WillStop} stops=${{ items: plan.stops, older: plan.stops_older }} label=${row.label} unread=${plan.unread} />`}
    ${widens && html`<div class="fa-consequence" role="note"><b>${row.label} becomes unrestricted.</b> ${UNRESTRICTED_CONSEQUENCE}</div>
      <div class="fa-dl"><span class="fa-k">Fingerprint</span><code class="fa-wrap fa-fp-full">${row.fingerprint || '—'}</code></div>
      <label class="fa-ack"><input id="fleet-apply-ack" type="checkbox" checked=${checked} onChange=${(e) => setChecked(e.currentTarget.checked)} />
        <span>I understand, and this is ${row.label}'s fingerprint</span></label>`}
    <div class="cron-create-error ui-error-box" role="alert">${error}</div>
    <div class="modal-buttons">
      <${Button} disabled=${busy} onClick=${onClose}>Cancel</${Button}>
      <span class="spacer"></span>
      <${Button} id="fleet-apply-submit" variant=${widens ? 'danger' : 'primary'} disabled=${busy || !ready || !changes.length} onClick=${apply}>${busy ? 'Applying…' : 'Apply'}</${Button}>
    </div>
  </${Dialog}>`;
}

// ProfilesPage manages node pools (membership carries the pool's grants) and
// node profiles (the default for newly trusted peers, applying one to a peer,
// deleting, creating and editing definitions).
export function ProfilesPage({ view, pools, groups = [], actions, confirm, toast, onOpenGrants, reload }) {
  const [profiles, setProfiles] = useState(null);
  const [defaultID, setDefaultID] = useState('');
  const [error, setError] = useState('');
  const [tick, setTick] = useState(0);
  const [newPool, setNewPool] = useState('');
  const [adding, setAdding] = useState({});
  const [applying, setApplying] = useState(null);
  const [editing, setEditing] = useState(null);
  const refresh = () => { setTick((n) => n + 1); reload(); };

  useEffect(() => {
    let off = false;
    actions.profiles().then((r) => {
      if (off) return;
      setProfiles(r?.profiles || []);
      setDefaultID(r?.default?.id || '');
      setError('');
    }).catch((e) => { if (!off) setError(errText(e)); });
    return () => { off = true; };
  }, [tick]);

  const done = (msg) => { toast(msg, false); refresh(); };
  const summaries = profiles ? profiles.map((p) => profileSummary(p, new Map(pools.map((x) => [x.id, x.name])))) : null;
  const fail = (what) => (e) => toast(`${what} failed: ${errText(e)}`, true);
  const label = (id) => peerLabelFor(view.trusted, id);
  const cellLabel = (id) => peerLabelFor(view.trusted, id, { short: true });
  const poolGrants = async (name) => {
    try { return await actions.grants(`group:${name}`); } catch (_) { return null; }
  };
  const grantList = (gs) => (gs == null ? 'its grants' : gs.length ? `its ${gs.length} grant(s): ${gs.map(grantText).join(', ')}` : 'no grants yet');
  const poolNames = new Map(pools.map((p) => [p.id, p.name]));

  const createPool = () => {
    const name = newPool.trim();
    if (!POOL_NAME_RE.test(name)) { toast('Pool names are lowercase letters, digits, . _ - (start with a letter or digit, max 64)', true); return; }
    actions.createPool(name).then(() => { setNewPool(''); done(`Created pool ${name}`); }).catch(fail('Create pool'));
  };
  const deletePool = async (pool) => {
    const gs = await poolGrants(pool.name);
    const users = (summaries || []).filter((p) => p.poolIDs.includes(pool.id));
    confirm({
      title: `Delete pool ${pool.name}?`,
      body: `Its ${pool.members.length} member(s) lose ${grantList(gs)}, and the pool's grants are deleted with it. The members stay trusted with their own direct grants.`
        + (users.length ? ` Profiles ${users.map((p) => p.name).join(', ')} include this pool: applying them${users.some((p) => p.id === defaultID) ? ', trusting new peers with the default profile' : ''} and enrolling with their invites fail until their definitions drop it.` : ''),
      okLabel: 'Delete pool', busyLabel: 'Deleting…',
      action: () => actions.deletePool(pool.name),
    }).then((ok) => { if (ok) done(`Deleted pool ${pool.name}`); }).catch(fail('Delete pool'));
  };
  const addMember = async (pool) => {
    const peer = adding[pool.name] || '';
    if (!peer) return;
    const gs = await poolGrants(pool.name);
    confirm({
      title: `Add ${label(peer)} to pool ${pool.name}?`,
      body: `${label(peer)} gains ${grantList(gs)} — and any grant added to the pool later.`,
      okLabel: 'Add to pool', busyLabel: 'Adding…',
      action: () => actions.addPoolMember(pool.name, peer),
    }).then((ok) => { if (ok) { setAdding({ ...adding, [pool.name]: '' }); done(`Added ${label(peer)} to ${pool.name}`); } }).catch(fail('Add member'));
  };
  const removeMember = (pool, peer) => confirm({
    title: `Remove ${label(peer)} from pool ${pool.name}?`,
    body: `${label(peer)} loses the pool's grants (its own direct grants stay).`,
    okLabel: 'Remove', busyLabel: 'Removing…',
    action: () => actions.removePoolMember(pool.name, peer),
  }).then((ok) => { if (ok) done(`Removed ${label(peer)} from ${pool.name}`); }).catch(fail('Remove member'));

  const setDefault = async (p) => {
    const via = [];
    for (const name of p ? p.pools : []) {
      const gs = await poolGrants(name);
      via.push(`pool ${name} (${grantList(gs)})`);
    }
    return confirm({
    title: p ? `Make ${p.name} the default peer profile?` : 'Clear the default peer profile?',
    body: p
      ? `Every peer trusted from now on (unless the operator opts out) gets ${p.name}: ${p.level} trust, ${p.grants} direct peer grant(s)${via.length ? `, and membership of ${via.join('; ')}` : ''}.${p.level === 'unrestricted' ? ` ${UNRESTRICTED_CONSEQUENCE}` : ''} Peers already trusted are not changed.`
      : 'Peers trusted from now on start restricted with no grants unless a profile is chosen. Peers already trusted are not changed.',
    okLabel: p ? 'Make default' : 'Clear default', busyLabel: 'Saving…',
    action: () => actions.setDefaultProfile(p ? p.name : ''),
  }).then((ok) => { if (ok) done(p ? `${p.name} is the default peer profile` : 'Cleared the default peer profile'); }).catch(fail('Default profile'));
  };
  const deleteProfile = (p) => confirm({
    title: `Delete profile ${p.name}?`,
    body: 'Only an unused profile can be deleted: one applied to a peer or set as the default is refused. Unused invite tokens for it stop working.',
    okLabel: 'Delete', busyLabel: 'Deleting…',
    action: () => actions.deleteProfile(p.name),
  }).then((ok) => { if (ok) done(`Deleted profile ${p.name}`); }).catch(fail('Delete profile'));

  return html`<div class="fa-profiles">
    ${error && html`<div class="cron-create-error ui-error-box" role="alert">${error}</div>`}
    <h4>Node pools <span class="muted">${pools.length}</span></h4>
    <div class="muted">A pool's grants apply to every member node — peer grants for a pool are edited on the Peer grants page.</div>
    ${pools.length > 0 && html`<${FaTable} id="fleet-pools" head=${['Pool', 'Members', 'Add member', '']}>${pools.map((pool) => {
        const ids = (pool.members || []).map((m) => m.instance_id);
        const candidates = view.trusted.filter((r) => !ids.includes(r.id));
        return html`<tr key=${pool.name} data-pool=${pool.name}>
          <td><b>${pool.name}</b></td>
          <td>${ids.length ? ids.map((id) => html`<span key=${id} class="fa-member">${cellLabel(id)} <${Button} size="sm" variant="link" class="fa-link" data-fa="remove-member" title="Remove from the pool" onClick=${() => removeMember(pool, id)}>×<//></span>`) : html`<span class="muted">none</span>`}</td>
          <td>${candidates.length ? html`<${PeerCombobox} attrs=${{ 'data-fa': 'member-pick' }} value=${adding[pool.name] || ''} noneLabel="trusted peer…" floating=${false}
              ariaLabel=${`Add a peer to ${pool.name}`} items=${namedItems(candidates.map((r) => ({ name: r.id, label: r.label })))}
              onChange=${(next) => setAdding({ ...adding, [pool.name]: next })} /> <${Button} size="sm" data-fa="add-member" disabled=${!adding[pool.name]} onClick=${() => addMember(pool)}>Add…<//>` : html`<span class="muted">—</span>`}</td>
          <td class="fa-acts"><${Button} size="sm" data-fa="pool-grants" onClick=${() => onOpenGrants(`group:${pool.name}`)}>Grants…<//>
            <${Button} size="sm" variant="ghost danger" data-fa="delete-pool" onClick=${() => deletePool(pool)}>Delete…<//></td>
        </tr>`;
      })}<//>`}
    <div class="fa-grant-form">
      <input id="fleet-pool-name" type="text" placeholder="new pool name" value=${newPool} autocomplete="off" spellcheck="false" onInput=${(e) => setNewPool(e.currentTarget.value)} />
      <${Button} size="sm" id="fleet-pool-create" disabled=${!newPool.trim()} onClick=${createPool}>Create pool<//>
    </div>
    <h4>Node profiles <span class="muted">${summaries ? summaries.length : ''}</span></h4>
    <div class="muted">A profile bundles a trust level, pools, peer grants and worker defaults for a peer. <${Button} size="sm" variant="link" id="fleet-profile-new" class="fa-link" onClick=${() => setEditing({ profile: null })}>New profile…<//> CLI: <code>tclaude federation profile</code>.</div>
    ${summaries && summaries.length === 0 && html`<div class="empty">No profiles yet.</div>`}
    ${summaries && summaries.length > 0 && html`<${FaTable} id="fleet-profiles" head=${['Profile', 'Level', 'Pools', 'Grants', 'Labels', '']}>${summaries.map((p) => html`<tr key=${p.id} data-profile=${p.name}>
        <td><b>${p.name}</b> <span class="muted">rev ${p.revision}</span>${p.id === defaultID ? html` <span class="ui-tag ui-tag-accent fa-badge">default</span>` : ''}</td>
        <td><span class=${`fa-level ${p.level}`}>${p.level}</span></td>
        <td>${p.pools.join(', ') || html`<span class="muted">—</span>`}</td>
        <td>${p.grants}</td>
        <td>${p.labels.join(', ') || html`<span class="muted">—</span>`}</td>
        <td class="fa-acts">
          <${Button} size="sm" data-fa="edit-profile" onClick=${() => setEditing({ profile: (profiles || []).find((x) => x.id === p.id) })}>Edit…<//>
          <${Button} size="sm" data-fa="apply-profile" disabled=${!view.trusted.length} onClick=${() => setApplying(p)}>Apply to peer…<//>
          ${p.id === defaultID
            ? html`<${Button} size="sm" data-fa="clear-default" onClick=${() => setDefault(null)}>Clear default…<//>`
            : html`<${Button} size="sm" data-fa="make-default" onClick=${() => setDefault(p)}>Make default…<//>`}
          <${Button} size="sm" variant="ghost danger" data-fa="delete-profile" onClick=${() => deleteProfile(p)}>Delete…<//>
        </td>
      </tr>`)}<//>`}
    ${editing && html`<${ProfileEditor} profile=${editing.profile} pools=${pools} groups=${groups} actions=${actions} confirm=${confirm} toast=${toast}
      onClose=${() => setEditing(null)} onDone=${(msg) => { setEditing(null); done(msg); }} />`}
    ${applying && html`<${ApplyDialog} profile=${applying} peers=${view.trusted} actions=${actions} poolNames=${poolNames} onClose=${() => setApplying(null)}
      onDone=${(msg) => { setApplying(null); done(msg); }} />`}
  </div>`;
}
