// Access's line about the grants that hold an agent back since the update: from
// then on grants add up, and a grant with a scope from before it still counts in
// place of what the groups and the defaults give. It leads to the list, where each
// can be let add, and is put away for good with one click.
import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { dashPrefs } from './prefs.js';
import { shellToast } from './shell-state.js';
import { readJSON } from './message-access-dialog-actions.js';
import { openPermEditModal } from './message-access-dialog-controller.js';
import { names, scopeText, scopeWords } from './agent-permission-model.js';

const html = htm.bind(h);
const PUT_AWAY_KEY = 'tclaude.dash.access.held-back.put-away';
const ROWS_SHOWN = 20;

const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

// heldBackLine is the sentence for the rows of GET /api/permissions/held-back.
export function heldBackLine(rows) {
  const agents = new Set(rows.filter((row) => !row.group).map((row) => row.conv)).size;
  const groups = new Set(rows.filter((row) => row.group).map((row) => row.group)).size;
  const who = [agents && plural(agents, 'agent'), groups && plural(groups, 'group')].filter(Boolean).join(' and ');
  return `${who} ${agents + groups === 1 ? 'has' : 'have'} a permission that holds ${agents + groups === 1 ? 'it' : 'them'} back`;
}

// letAdd saves that one grant adds; its scope stays. A group's grants are saved
// as a whole, and a name alone keeps what is stored for it.
export async function letAdd(row, snapshot, fetchImpl = fetch) {
  const send = (url, method, body) => fetchImpl(url, {
    method, credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  }).then(readJSON);
  if (!row.group) {
    return send('/api/permissions', 'POST', { conv: row.conv, overrides: { [row.slug]: 'grant' }, rules: { [row.slug]: 'adds' } });
  }
  const group = (snapshot?.groups || []).find((item) => item.name === row.group);
  const slugs = (group?.permissions || []).map((grant) => (typeof grant === 'string' ? grant : grant.slug));
  // The scope is sent with the rule, so it must be the one that the group has now.
  if (!slugs.includes(row.slug) || scopeText(group.permission_scopes?.[row.slug]) !== scopeText(row.scope)) {
    throw new Error(`the group's ${row.slug} was changed meanwhile; look at it again`);
  }
  return send(`/api/groups/${encodeURIComponent(row.group)}`, 'PATCH', {
    permissions: slugs.map((slug) => (slug === row.slug ? { slug, scope: row.scope, rule: 'adds' } : slug)),
  });
}

export function HeldBackNotice({ snapshot, prefs = dashPrefs, fetchImpl = (...args) => fetch(...args), notify = shellToast, openAgent = openPermEditModal }) {
  const [rows, setRows] = useState([]);
  const [putAway, setPutAway] = useState(() => !!prefs.getItem(PUT_AWAY_KEY));
  const [open, setOpen] = useState(false);
  const [all, setAll] = useState(false);
  const [busy, setBusy] = useState('');
  // Asked again when a grant changed, here or elsewhere.
  const { rules, scopes, overrides, defaults } = snapshot?.permissions || {};
  const changes = JSON.stringify([rules, scopes, overrides, defaults,
    (snapshot?.groups || []).map((group) => [group.name, group.permissions, group.permission_scopes, group.permission_rules])]);
  useEffect(() => {
    if (putAway) return undefined;
    let live = true;
    fetchImpl('/api/permissions/held-back', { credentials: 'same-origin' }).then(readJSON)
      .then((answer) => { if (live && Array.isArray(answer.rows)) setRows(answer.rows); }).catch(() => { /* an older daemon, or later */ });
    return () => { live = false; };
  }, [putAway, changes]);
  if (putAway || !rows.length) return null;
  const keyOf = (row) => `${row.group || row.conv} ${row.slug}`;
  const add = async (row) => {
    setBusy(keyOf(row));
    try {
      await letAdd(row, snapshot, fetchImpl);
      setRows((current) => current.filter((item) => keyOf(item) !== keyOf(row)));
      notify(`${row.slug} now adds for ${row.group ? `the group ${row.group}` : row.title || 'the agent'}`);
    } catch (cause) { notify(`Not saved: ${cause?.message || cause}`, true); }
    finally { setBusy(''); }
  };
  const shown = all ? rows : rows.slice(0, ROWS_SHOWN);
  return html`<div class="grants-held" role="region" aria-label="Permissions that hold back">
    <div class="grants-held-line"><span>${heldBackLine(rows)}</span>
      <${Button} size="sm" aria-expanded=${open ? 'true' : 'false'} onClick=${() => setOpen(!open)}>${open ? 'Hide' : 'Show'}<//>
      <${Button} size="sm" variant="ghost" title="They stay as they are; each agent's Permissions… still shows them"
        onClick=${() => { prefs.setItem(PUT_AWAY_KEY, '1'); setPutAway(true); }}>Don’t show again<//></div>
    ${open && html`<p class="ui-hint">Grants add up since the update. These are from before it, and still count in place of what is named beside them. Let one add, and the agent gets that too.</p>
      <ul class="grants-held-list">${shown.map((row) => html`<li key=${keyOf(row)}>
        <span class="grants-held-who">${row.group ? `Group ${row.group}` : html`<button data-ui-exempt type="button" onClick=${() => openAgent(row.conv, row.title || '')}>${row.title || row.agent_id || row.conv.slice(0, 8)}</button>`}</span>
        <span class="grants-held-what"><code>${row.slug}</code> <span class="ui-tag perm-may-scope" title=${scopeText(row.scope)}>${scopeWords(row.scope)}</span>${' '}
          in place of ${names(row.holds_back)}</span>
        <${Button} size="sm" disabled=${!!busy} aria-label=${`Let ${row.slug} add for ${row.group || row.title || row.conv}`} onClick=${() => add(row)}>${busy === keyOf(row) ? 'Saving…' : 'Let it add'}<//></li>`)}</ul>
      ${shown.length < rows.length && html`<${Button} size="sm" onClick=${() => setAll(true)}>Show ${rows.length - shown.length} more<//>`}`}
  </div>`;
}
