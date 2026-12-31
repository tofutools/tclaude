import { h } from 'preact';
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
