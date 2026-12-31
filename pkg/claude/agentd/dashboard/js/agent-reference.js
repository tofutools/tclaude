import { h } from 'preact';
import { Button } from './ui-components.js';
import { writeClipboard } from './insecure-origin.js';
import { shellToast } from './shell-state.js';
import htm from 'htm';

const html = htm.bind(h);

// Show the field's own group first. Keep other memberships in roster order.
export function agentReferenceGroups(agent, group = '') {
  return [...new Set([group, ...(agent.memberships || []).map((item) => item.group), ...(agent.groups || [])].filter(Boolean))];
}

// The caller owns the control and copies the full saved key. A conversation
// picker must show its conversation key even if a stable agent id also exists.
export function AgentReference({ agent, id, group = '', compact = false, bare = false }) {
  const name = agent.title || agent.name || agent.label || id || '(unnamed)';
  const groups = bare ? '' : agentReferenceGroups(agent, group).join(', ');
  const length = compact ? 4 : 12;
  const short = id && id.length > length + 5 ? id.slice(0, length) + '…' + id.slice(-4) : id;
  return html`<span class="agent-reference">
    ${groups && html`<span class="groups-tag" title=${groups}>${groups}/</span>`}
    <span class="rowname" title=${name}>${name}</span>
    ${!bare && id && name !== id && html`<span class="id" title=${id}>${short}</span>`}
  </span>`;
}

// Keep the real input in the tab order. Focus reveals the exact editable
// value, and the neighbouring copy control never selects a list option.
export function SelectedAgent({ reference, id }) {
  async function copy(event) {
    event.preventDefault();
    event.stopPropagation();
    const copied = await writeClipboard(id);
    shellToast(copied ? 'ID copied' : 'Could not copy ID', !copied);
  }
  return html`<span class="selected-agent">
    ${reference}
    <${Button} variant="ghost" class="agent-copy" title=${'Copy ' + id} aria-label=${'Copy ' + id} onClick=${copy}>
      <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" aria-hidden="true">
        <rect x="5" y="5" width="9" height="9" rx="1.5"/><path d="M3 11H2V2h9v1"/>
      </svg>
    <//>
  </span>`;
}
