// The snapshot describes a specific launch. Saved settings come from the
// assignment route and may already differ, even on an offline agent.
import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Dialog } from './ui-dialog.js';
import { Button } from './ui-components.js';
import { loadSandboxProfiles, sandboxProfileSummary } from './sandbox-profiles-data.js';
import { nodeSnapshot, onPeerPage } from './node-api.js';
import { agentGrantHeld } from './peer-view-limits.js';
import {
  resourceLimits, sandboxImplementationLabel, sandboxIndicator, sandboxNetwork,
  sandboxProfileLabel, sandboxRecordedDetails, sandboxRestart,
} from './groups-member-table.js';

const html = htm.bind(h);

function setting(name, value) {
  return html`<div class="sandbox-setting"><dt>${name}</dt><dd>${value}</dd></div>`;
}

function profiles(list, empty) {
  return list?.length ? html`<dl>${list.map(({ scope, name }) => setting(scope || 'Profile', name))}</dl>` : empty;
}

// The dashboard stores profile references at launch, not the rule text.
// Fetch the local library only on demand. Never send environment values or
// pre-launch commands into the markup, or look up a peer's names locally.
function ProfileRules({ refs }) {
  const [library, setLibrary] = useState(null);
  const read = async (event) => {
    if (!event.currentTarget.open || library) return;
    try {
      const current = await loadSandboxProfiles();
      setLibrary(new Map(current.map((profile) => [profile.name, profile])));
    } catch {
      setLibrary(false);
    }
  };
  return html`<details class="sandbox-expand" onToggle=${read}>
    <summary>Current profile rules</summary>
    <p class="ui-hint">Local definitions may have changed since launch. These rules describe the library, not what the running process enforces.</p>
    ${library === false ? html`<p>Profile definitions unavailable.</p>`
      : !library ? html`<p class="ui-hint">Loading rules…</p>`
      : refs.map(({ name, scope }) => {
        const profile = library.get(name);
        return html`<div class="sandbox-profile"><strong>${name}</strong> · ${scope}
          ${profile ? html`<div class="ui-hint">${sandboxProfileSummary(profile)}</div>
            <dl>
              ${profile.includes?.length > 0 && setting('Includes', profile.includes.join(', '))}
              ${profile.filesystem?.map((rule) => setting(rule.access, rule.mount_path ? `${rule.path} → ${rule.mount_path}` : rule.path))}
              ${profile.tmpfs?.map((mount) => setting('tmpfs', mount.path))}
              ${profile.environment?.length > 0 && setting('Environment keys', profile.environment.map((item) => item.name).join(', '))}
              ${['allow', 'deny'].map((mode) => {
                const selectors = profile.network?.[mode] || [];
                const packs = profile.network?.[mode === 'allow' ? 'packs' : 'deny_packs'] || [];
                return [...packs, ...selectors.map((entry) => {
                  const target = entry.host || entry.domain || entry.cidr || (entry.loopback ? 'loopback' : '');
                  return [target, entry.ports?.join(', ')].filter(Boolean).join(':');
                })].map((target) => setting('Network ' + mode, target));
              })}
            </dl>` : html`<p class="ui-hint">This profile is no longer in the library.</p>`}
        </div>`;
      })}
  </details>`;
}

function SavedSandbox({ agent, node, actions }) {
  const [saved, setSaved] = useState(null);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    actions.loadSandboxImpl(agent, { signal, node }).then(
      (value) => { if (!signal.aborted) setSaved(value); },
      () => { if (!signal.aborted) setSaved({ failed: true }); },
    );
    return () => controller.abort();
  }, [agent, node]);
  if (!saved) return html`<p class="ui-hint">Loading saved settings…</p>`;
  if (saved.failed) return html`<p class="ui-hint">Saved settings unavailable.</p>`;
  const options = actions.sandboxImplOptions(saved.harness, saved.catalog);
  const option = options.find((item) => item.value === saved.sandbox_implementation);
  return html`<details class="sandbox-expand">
    <summary>Saved settings for next launch${saved.sandbox_profile_pending ? ' · profile changed' : ''}</summary>
    <dl>
      ${setting('Implementation', option?.label || saved.sandbox_implementation || 'Not recorded')}
      ${saved.sandbox && setting('Harness mode', saved.sandbox)}
      ${setting('Agent profile', saved.sandbox_profiles_omitted ? 'Omitted' : saved.sandbox_profile || 'Inherit')}
    </dl>
    ${!saved.sandbox_profiles_omitted && profiles(saved.sandbox_profile_tiers?.filter((tier) => tier.scope !== 'explicit'))}
    ${saved.temporary_sandbox_active && html`<p class="ui-hint">The temporary override stays in effect until you restore the sandbox.</p>`}
  </details>`;
}

function Launch({ member, badge, showDetails, local }) {
  const s = member.state || {};
  const limits = resourceLimits(member);
  const network = sandboxNetwork(member);
  const profile = sandboxProfileLabel(member);
  return html`
    ${badge.status === 'PARTLY ENFORCED' && html`<p class="sandbox-notice">Some rules were enforced more loosely than configured.</p>`}
    ${(s.sandbox_access_notices || []).map((notice) => notice?.detail && html`<p class="sandbox-notice">${notice.detail}</p>`)}
    <h4>Recorded launch</h4>
    <dl>
      ${setting('Implementation', sandboxImplementationLabel(member, badge))}
      ${setting('Profile', s.sandbox_profiles_omitted ? 'Omitted' : profile)}
      ${network && setting('Network', network === 'isolated' ? 'Isolated' : 'Host network')}
    </dl>
    ${s.sandbox_profiles?.length > 0 && html`<details class="sandbox-expand">
      <summary>Applied profiles</summary>${profiles(s.sandbox_profiles)}
    </details>`}
    ${local && s.sandbox_profiles?.length > 0 && html`<${ProfileRules} refs=${s.sandbox_profiles} />`}
    ${limits.length > 0 && html`<h4>Resource limits</h4>
      <dl class="sandbox-limits">${limits.map(([key, value]) => setting(key, value))}</dl>`}
    ${showDetails && html`<details class="sandbox-expand"><summary>Recorded launch details</summary>
      <pre>${sandboxRecordedDetails(member)}</pre></details>`}`;
}

export function SandboxStatusDialog({ descriptor, snapshot, actions }) {
  const { agent, node } = descriptor;
  // A missing remote snapshot must never fall back to a namesake on this page.
  const snap = node ? nodeSnapshot(node) : snapshot?.value;
  const members = [...(snap?.groups || []).flatMap((g) => g.members || []), ...(snap?.ungrouped || [])];
  const member = members.find((m) => m && (m.agent_id || m.conv_id) === agent);
  const badge = member && sandboxIndicator(member);
  const close = () => actions.close(descriptor);
  if (!badge) return html`<${Dialog} id="sandbox-status-modal" dialogClass="modal" title="Sandbox" onClose=${close} cancel="Close">
    <p>The agent’s launch status is no longer available.</p><//>`;

  const state = member.state || {};
  const label = member.title || member.name || member.conv_id;
  const { unlocked, reason, action } = sandboxRestart(member);
  const peer = snap.peer_view;
  const local = !node && !onPeerPage() && !peer;
  const may = (act) => !member.external_steward && (local
    || agentGrantHeld(act, agent, peer, { action }));
  const change = may('sandbox-impl') && !unlocked;
  const restart = may('sandbox-restart') && member.online && !reason && (unlocked || badge.confined);
  const status = unlocked && badge.status === 'OFF' ? 'TEMP OFF' : badge.status;
  const edit = () => {
    if (!actions.close(descriptor)) return;
    actions.openSandboxImpl({ conv: agent, label, harness: state.harness || '', node });
  };
  const again = () => {
    if (actions.close(descriptor)) void descriptor.restart(action);
  };
  return html`<${Dialog} id="sandbox-status-modal" dialogClass="modal" onClose=${close}
    title=${html`<span class="sandbox-heading"><span>Sandbox · ${label}</span>
      <span class=${'ui-badge sandbox-verdict' + (badge.danger ? ' warning' : badge.offline ? '' : ' active')}>${badge.danger ? '⚠' : '🔒'} ${status}</span></span>`}
    footer=${html`<${Button} onClick=${close}>Close<//>
      ${restart && unlocked && html`<${Button} variant="primary" onClick=${again}>Restore sandbox…<//>`}`}>
    <div class="sandbox-meta">${member.online ? 'Online' : 'Offline · last launch'}${state.harness && ' · ' + state.harness}</div>
    ${unlocked && html`<p class="sandbox-notice">Temporary override active. ${badge.status === 'OFF' ? 'The sandbox is off. ' : ''}Restore the saved configuration to end the override.</p>`}
    <${Launch} member=${member} badge=${badge} local=${local} showDetails=${!!snap.recorded_sandbox_details_enabled} />
    ${may('sandbox-impl') && html`<${SavedSandbox} agent=${agent} node=${node} actions=${actions} />`}
    ${change && html`<${Button} class="sandbox-change" variant="link" onClick=${edit}>Change implementation or profile…<//>`}
    ${reason && html`<p class="ui-hint">${reason}</p>`}
    ${restart && !unlocked && html`<div class="sandbox-temporary">
      <div><strong>Temporary access</strong><div class="ui-hint">Restarts ${label} with full machine access until you restore the sandbox.</div></div>
      <${Button} class="sandbox-disable" onClick=${again}>Turn off temporarily…<//>
    </div>`}
  <//>`;
}
