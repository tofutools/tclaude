import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Select } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { remoteLaunchFields } from './agent-spawn-remote.js';
import { PeerCombobox, namedItems } from './registry-picker.js';
import { errText, localStamp } from './cell-format.js';
import { FaTable } from './fa-table.js';

const html = htm.bind(h);

const BRIEF_MAX = 4096;

const when = (t) => localStamp(t, { empty: '' });

// paidBy says whose model account a requested worker uses. Only a request
// that carries a model lease is requester-paid; a proxy selector naming some
// other node passes through to that node's gateway without a lease.
function paidBy(r) {
  if (r.model_lease) return `${r.from}'s model gateway (requester-paid: its usage is charged to them)`;
  if (String(r.credentials || '').startsWith('proxy:')) return `the model gateway ${String(r.credentials).slice(6)} (a third-party gateway, not this node's logins)`;
  return 'this node\'s harness logins (your provider account)';
}

function payTag(r) {
  if (r.model_lease) return 'requester-paid';
  if (String(r.credentials || '').startsWith('proxy:')) return `via ${String(r.credentials).slice(6)}`;
  return '';
}

// PlacementList renders why each candidate node was or was not chosen, like
// the CLI's placement readout.
function PlacementList({ placement }) {
  if (!placement?.candidates?.length) return null;
  return html`<table class="fa-table ui-compact" id="fleet-spawn-placement"><tbody>${placement.candidates.map((c) => html`<tr key=${c.instance}>
    <td>${c.peer || c.instance}</td><td>${c.group || ''}</td>
    <td class=${c.instance === placement.selected ? '' : c.eligible ? 'muted' : 'fa-danger'}>${c.instance === placement.selected ? 'selected' : c.eligible ? 'eligible' : 'skipped'}${c.reason ? ` — ${c.reason}` : ''}${c.attempt ? ` (${c.attempt})` : ''}</td>
  </tr>`)}</tbody></table>`;
}

// [request key, label, grant field when it differs from the key].
const OVERRIDE_LABELS = [['cwd', 'directory'], ['harness', 'harness'], ['model', 'model'], ['effort', 'effort'],
  ['roles', 'roles'], ['sandbox_profile', 'sandbox profile', 'sandbox']];
const shown = (value) => (Array.isArray(value) ? value.join(', ') : value);

const NOT_ALLOWED = 'the peer may no longer choose it';
const OTHER_HARNESS = 'chosen for another harness';

// requestedSettings lists the launch settings a request asked for and what
// an approval does with each, given the operator's own values (typed). It
// mirrors fedSpawnOverridesApplied in federation_spawn_overrides.go: a
// value the operator sets replaces the request's; one the peer may no
// longer choose is dropped; and a requested model and effort go too when
// the launch runs another harness than the one requested. Without the
// server's overrides_allowed (an older daemon) it falls back to would_drop.
export function requestedSettings(r, typed = {}) {
  const asked = r.overrides || {};
  const fields = OVERRIDE_LABELS.filter(([k]) => (Array.isArray(asked[k]) ? asked[k].length : asked[k]));
  if (!Array.isArray(r.overrides_allowed)) {
    const drops = new Set(r.would_drop || []);
    return [...fields.map(([k, label, field = k]) => ({ key: k, label, value: shown(asked[k]), dropped: drops.has(field), reason: drops.has(field) ? NOT_ALLOWED : '' })),
      ...launchSettings(asked, (field) => drops.has(field))];
  }
  const allowed = new Set(r.overrides_allowed);
  const own = (k) => String(typed[k] || '').trim();
  const out = Object.fromEntries(fields.map(([k, label, field = k]) => {
    const value = shown(asked[k]);
    if (own(k)) return [k, { key: k, label, value, replaced: true }];
    if (!allowed.has(field)) return [k, { key: k, label, value, dropped: true, reason: NOT_ALLOWED }];
    return [k, { key: k, label, value }];
  }));
  const otherHarness = own('harness') ? own('harness') !== (asked.harness || '') : !!asked.harness && !!out.harness?.dropped;
  if (otherHarness) {
    for (const k of ['model', 'effort']) {
      if (out[k] && !out[k].replaced && !out[k].dropped) Object.assign(out[k], { dropped: true, reason: OTHER_HARNESS });
    }
  }
  return [...fields.map(([k]) => out[k]), ...launchSettings(asked, (field) => !allowed.has(field), otherHarness)];
}

// HARNESS_LAUNCH_KEYS mirror fedSpawnHarnessLaunchKeys: chosen for the
// requested harness, dropped when the launch runs another.
const HARNESS_LAUNCH_KEYS = new Set(['approval', 'tools', 'auto_review', 'ask_user_question_timeout', 'sandbox',
  'remote_control', 'auto_memory', 'peer_messaging', 'copilot_api', 'codex_app_server', 'fast_mode', 'ssh_workaround',
  'context_features', 'auto_compact_window', 'context_window_max']);
const launchValue = (value) => {
  const shown = JSON.stringify(value);
  return shown && shown.length > 80 ? `${shown.slice(0, 77)}...` : shown;
};

// launchSettings lists a request's further launch settings with their
// values, one row per field that opens them; the operator's approval has no
// values of its own for them, so each applies while the peer may still
// choose it (and, for a harness-specific one, while the requested harness
// launches).
function launchSettings(asked, dropped, otherHarness = false) {
  return remoteLaunchFields(asked.launch).map(({ field, label, keys }) => {
    const value = keys.map((k) => `${k} ${launchValue(asked.launch[k])}${otherHarness && HARNESS_LAUNCH_KEYS.has(k) ? ` (${OTHER_HARNESS}, dropped)` : ''}`).join(', ');
    // The operator reads an environment value to approve it. A capture must not.
    const secret = keys.includes('environment') || undefined;
    if (dropped(field)) return { key: `launch:${field}`, label, value, secret, dropped: true, reason: NOT_ALLOWED };
    if (otherHarness && keys.every((k) => HARNESS_LAUNCH_KEYS.has(k))) return { key: `launch:${field}`, label, value, secret, dropped: true, reason: OTHER_HARNESS };
    return { key: `launch:${field}`, label, value, secret };
  });
}

function droppedNote(list) {
  return list?.length ? ` — requested ${list.join(', ')} not applied (no longer the peer's to choose, or chosen for another harness)` : '';
}

// chatNote says where in the chat a request's brief is going to stand, for whoever decides.
function chatNote({ chat, from }) {
  if (!chat) return '';
  if (!chat.channel) return `The worker gets the brief directly, without a chat thread: ${chat.reason}.`;
  return `The brief ${chat.thread ? `goes into the chat thread ${chat.thread}` : 'starts a chat thread'} in ${chat.channel}, under the name of ${from}. Everybody in that channel can read it.`;
}

// ApproveDialog launches a peer's requested worker here, optionally
// overriding what the peer asked for. The override fields mirror
// `tclaude federation requests approve`.
function ApproveDialog({ req, actions, confirm, toast, onClose, onDone }) {
  const [o, setO] = useState({ name: req.name || '', profile: req.profile || '', cwd: '', harness: '', model: '', effort: '' });
  const requested = requestedSettings(req, o);
  const placeholder = (k) => {
    if (k === 'name' || k === 'profile') return req[k] || 'default';
    const base = k === 'cwd' ? 'group default' : 'profile default';
    const asked = requested.find((x) => x.key === k);
    if (!asked) return base;
    return asked.dropped ? `${base} (requested ${asked.value} is dropped)` : `requested: ${asked.value}`;
  };
  const set = (k) => (e) => setO({ ...o, [k]: e.currentTarget.value });
  const go = () => {
    const overrides = Object.fromEntries(Object.entries(o).map(([k, v]) => [k, v.trim()]).filter(([k, v]) => v && v !== (req[k] || '')));
    confirm({
      title: `Start ${o.name.trim() || 'a worker'} for ${req.from}?`,
      body: `A new agent starts in your group ${req.group} on this node, as you, under that group's spawn rules, and works on ${req.from}'s brief. It runs with ${paidBy(req)}, can use what members of ${req.group} can plus any worker permissions in the node profile assigned to ${req.from}, and stays until you retire it. ${req.from} is told it was approved and can reach it like any member of ${req.group}.${req.chat?.channel ? ` ${chatNote(req)}` : ''}`,
      okLabel: 'Approve and start',
      busyLabel: 'Starting…',
      action: () => actions.approveSpawn(req.id, overrides),
    }).then((r) => { if (r) { toast(`Started ${r.label || r.agent_id} in ${r.group}${droppedNote(r.dropped_overrides)}`, false); onDone(); } })
      .catch((e) => toast(`Approve failed: ${errText(e)}${droppedNote(e?.body?.dropped_overrides)}`, true));
  };
  return html`<${Dialog} id="fleet-spawn-approve" onClose=${onClose} title=${html`Approve spawn request #${req.id}`}>
    <div class="fa-spawn-brief">${req.brief}</div>
    <div class="muted">From ${req.from} into group ${req.group}${req.role ? `, role ${req.role}` : ''}. Leave a field empty to keep what was requested or the group's default.</div>
    ${req.chat && html`<div id="fleet-spawn-chat">${chatNote(req)}</div>`}
    ${requested.length > 0 && html`<div id="fleet-spawn-requested">Requested launch settings:
      <ul>${requested.map((x) => html`<li key=${x.key} data-setting=${x.key} class=${x.dropped || x.replaced ? 'muted' : ''}>${x.label} <code data-capture-mask=${x.secret}>${x.value}</code>${x.dropped ? ` — dropped on approval: ${x.reason}` : x.replaced ? ' — replaced by your value' : ''}</li>`)}</ul>
      ${requested.some((x) => x.key === 'cwd' && !x.dropped && !x.replaced) && html`<div class="muted">The requested directory is a path on this machine; the worker can write there.</div>`}</div>`}
    ${['name', 'profile', 'cwd', 'harness', 'model', 'effort'].map((k) => html`<label class="fa-spawn-opt" key=${k}>${k}
      <input id=${`fleet-spawn-${k}`} value=${o[k]} onInput=${set(k)} onKeyDown=${(e) => { if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); go(); } }} placeholder=${placeholder(k)} /></label>`)}
    <div class="modal-buttons"><span class="spacer"></span>
      <${Button} onClick=${onClose}>Cancel</${Button}>
      <${Button} variant="primary" id="fleet-spawn-approve-go" onClick=${go}>Approve…</${Button}>
    </div>
    <div class="muted fa-cli-note">CLI: <code>tclaude federation requests approve ${req.id} [--name …] [--profile …] [--cwd …] [--harness …] [--model …] [--effort …]</code></div>
  </${Dialog}>`;
}

// DenyDialog declines a request with an optional reason sent back.
function DenyDialog({ req, actions, confirm, toast, onClose, onDone }) {
  const [reason, setReason] = useState('');
  const go = () => confirm({
    title: `Deny spawn request #${req.id} from ${req.from}?`,
    body: `No worker starts. ${req.from} is told it was denied${reason.trim() ? ', with your reason' : ''}.`,
    okLabel: 'Deny', busyLabel: 'Denying…',
    action: () => actions.denySpawn(req.id, reason.trim()),
  }).then((x) => { if (x) { toast(`Denied #${req.id}`, false); onDone(); } }).catch((e) => toast(`Deny failed: ${errText(e)}`, true));
  return html`<${Dialog} id="fleet-spawn-deny" onClose=${onClose} title=${html`Deny spawn request #${req.id}`}>
    <div class="fa-spawn-brief">${req.brief}</div>
    <label class="fa-spawn-opt fa-spawn-top">Reason <textarea id="fleet-spawn-deny-reason" rows="2" maxlength="300" value=${reason} onInput=${(e) => setReason(e.currentTarget.value)} placeholder="optional, sent to the requester"></textarea></label>
    <div class="modal-buttons"><span class="spacer"></span>
      <${Button} onClick=${onClose}>Cancel</${Button}>
      <${Button} class="fa-danger" id="fleet-spawn-deny-go" onClick=${go}>Deny…</${Button}>
    </div>
    <div class="muted fa-cli-note">CLI: <code>tclaude federation requests deny ${req.id} [--reason …]</code></div>
  </${Dialog}>`;
}

// SendDialog asks a peer (or automatic placement) for a worker in one of its
// exported groups; the peer's operator decides. Mirrors
// `tclaude federation spawn-request`.
function SendDialog({ view, pools, actions, confirm, toast, onClose, onDone }) {
  const [result, setResult] = useState(null);
  const peers = view.trusted || [];
  const [target, setTarget] = useState(peers[0] ? `peer:${peers[0].id}` : 'auto');
  const [f, setF] = useState({ group: '', brief: '', name: '', role: '', profile: '', credentials: '', require: '', prefer: '' });
  const set = (k) => (e) => setF({ ...f, [k]: e.currentTarget.value });
  const auto = !target.startsWith('peer:');
  const where = auto ? (target === 'auto' ? 'the best-placed trusted node' : `the best-placed node in pool ${target.slice(6)}`) : (peers.find((p) => `peer:${p.id}` === target)?.label || target.slice(5));
  const go = () => {
    const body = { brief: f.brief.trim(), ...(f.group.trim() ? { group: f.group.trim() } : {}) };
    for (const k of ['name', 'role', 'profile', 'credentials']) if (f[k].trim()) body[k] = f[k].trim();
    if (auto) { body.node = target; for (const k of ['require', 'prefer']) if (f[k].trim()) body[k] = f[k].trim(); } else body.peer = target.slice(5);
    confirm({
      title: `Ask ${where} for a worker?`,
      body: `${where}'s operator gets your brief${body.group ? ` for its group ${body.group}` : ''} and decides whether to start a worker there — unless that node granted you groups.members.spawn on the group, in which case the worker starts right away without its operator deciding. The worker runs on that node under its rules${/^proxy:.*@self$/.test(body.credentials || '') ? ', using your model gateway (requester-paid: its model usage is charged to you)' : body.credentials?.startsWith('proxy:') ? `, through the model gateway ${body.credentials.slice(6)}` : ''}. Requests wait up to 72 hours.`,
      okLabel: 'Send request',
      busyLabel: 'Sending…',
      action: () => actions.sendSpawnRequest(body),
    }).then((r) => {
      if (!r) return;
      const refused = r.state === 'refused';
      toast(refused ? `${r.to || where} refused the spawn request` : `Spawn request sent to ${r.to || where}${r.hub_connected === false ? ' (queued until the hub reconnects)' : ''}`, refused);
      if (r.placement || refused) setResult(r); else onDone();
    }).catch((e) => { toast(`Spawn request failed: ${errText(e)}`, true); if (e?.body?.placement) setResult({ error: errText(e), placement: e.body.placement }); });
  };
  return html`<${Dialog} id="fleet-spawn-send" onClose=${onClose} title="Request a worker on a peer">
    <label class="fa-spawn-opt">Node
      <${PeerCombobox} id="fleet-spawn-target" value=${target} ariaLabel="Node" placeholder="Type to find a node or pool…"
        items=${namedItems([...peers.map((p) => ({ name: `peer:${p.id}`, label: p.label })),
          { name: 'auto', label: 'auto: best-placed trusted node' },
          ...(pools || []).map((p) => ({ name: `group:${p.name}`, label: `auto within pool ${p.name}` }))])}
        onChange=${setTarget} /></label>
    <label class="fa-spawn-opt">Group <input id="fleet-spawn-group" value=${f.group} onInput=${set('group')} placeholder=${auto ? 'optional with one authorized group' : 'a group the peer exports'} /></label>
    <label class="fa-spawn-opt fa-spawn-top">Brief <textarea id="fleet-spawn-brief" rows="4" maxlength=${BRIEF_MAX} value=${f.brief} onInput=${set('brief')}></textarea></label>
    <label class="fa-spawn-opt">Name <input name="fleet-admin-spawns-input" value=${f.name} onInput=${set('name')} /></label>
    <label class="fa-spawn-opt">Role <input name="fleet-admin-spawns-input" value=${f.role} onInput=${set('role')} /></label>
    <label class="fa-spawn-opt">Profile <input name="its-default" value=${f.profile} onInput=${set('profile')} placeholder="its default" /></label>
    <label class="fa-spawn-opt">Credentials <input name="local-or-proxy-gateway-self" value=${f.credentials} onInput=${set('credentials')} placeholder="local, or proxy:<gateway>@self (requester-paid)" /></label>
    ${auto && html`<label class="fa-spawn-opt">Require <input name="os-linux-harness-claude-label" value=${f.require} onInput=${set('require')} placeholder="os=linux,harness=claude,label=gpu" /></label>
      <label class="fa-spawn-opt">Prefer <${Select} size="sm" value=${f.prefer} onChange=${set('prefer')}><option value="">least-loaded</option><option value="most-free-ram">most-free-ram</option><//></label>`}
    ${result && html`<div id="fleet-spawn-result">
      ${result.error ? html`<div class="fa-danger" role="alert">${result.error}</div>`
        : html`<div class=${result.state === 'refused' ? 'fa-danger' : ''}>Sent to ${result.to}: <b>${result.state}</b>${result.state === 'refused' ? ' — placement never retries elsewhere after a refusal' : result.state === 'sent' ? ' — not yet acknowledged; check the outbox' : ''}</div>`}
      <${PlacementList} placement=${result.placement} /></div>`}
    <div class="modal-buttons"><span class="spacer"></span>
      <${Button} onClick=${result && !result.error ? onDone : onClose}>${result ? 'Close' : 'Cancel'}</${Button}>
      <${Button} variant="primary" id="fleet-spawn-send-go" disabled=${!f.brief.trim() || (!auto && !f.group.trim())} onClick=${go}>Send…</${Button}>
    </div>
    <div class="muted fa-cli-note">CLI: <code>tclaude federation spawn-request ${'<group>@<peer>'} --brief …</code> or <code>--node ${'auto|group:<pool>'}</code></div>
  </${Dialog}>`;
}

// SpawnRequestsPage lists the spawn requests peers sent to this node's
// groups (approve, deny, or abandon an unconfirmed launch), asks a peer for
// a worker, and shows the delivery state of what this node sent.
export function SpawnRequestsPage({ view, pools, actions, confirm, toast, now = Date.now() }) {
  const [rows, setRows] = useState(null);
  const [outbox, setOutbox] = useState(null);
  const [error, setError] = useState('');
  const [all, setAll] = useState(false);
  const [tick, setTick] = useState(0);
  const [dialog, setDialog] = useState(null);
  const reload = () => setTick((n) => n + 1);
  useEffect(() => {
    let off = false;
    actions.spawnRequests().then((r) => { if (!off) { setRows(r); setError(''); } }).catch((e) => { if (!off) setError(errText(e)); });
    actions.outbox().then((r) => { if (!off) setOutbox(r); }).catch((e) => { if (!off) setOutbox({ error: errText(e) }); });
    return () => { off = true; };
  }, [tick]);

  const abandon = (r) => confirm({
    title: `Abandon the unconfirmed launch of #${r.id}?`,
    body: `The launch never confirmed its worker started. Abandoning returns the request to pending so it can be approved or denied again — but the original worker may still appear late${r.result_agent ? ` (${r.result_agent})` : ''}. Check for it before approving again, or you may end up with two.`,
    okLabel: 'Abandon launch', busyLabel: 'Abandoning…',
    action: () => actions.abandonSpawn(r.id),
  }).then((x) => { if (x) { toast(x.warning || `#${r.id} is pending again`, false); reload(); } }).catch((e) => toast(`Abandon failed: ${errText(e)}`, true));

  const list = Array.isArray(rows) ? rows.filter((r) => all || r.status === 'pending' || r.status === 'launching') : [];
  const hidden = Array.isArray(rows) ? rows.length - list.length : 0;
  return html`<div class="fa-spawns">
    <div class="fa-run-settings ui-card ui-inset">
      <span class="fa-k">Incoming</span>
      <span class="muted">${Array.isArray(rows) ? `${rows.filter((r) => r.status === 'pending').length} pending` : ''}</span>
      <label class="muted"><input name="fleet-admin-spawns-input" type="checkbox" checked=${all} onChange=${(e) => setAll(e.currentTarget.checked)} /> show decided${hidden && !all ? ` (${hidden})` : ''}</label>
      <${Button} size="sm" variant="link" class="fa-link" onClick=${reload}>refresh<//>
      <span class="grow"></span>
      <${Button} size="sm" id="fleet-spawn-new" onClick=${() => setDialog({ kind: 'send' })}>Request a worker on a peer…<//>
    </div>
    ${error && html`<div class="cron-create-error ui-error-box" role="alert">${error}</div>`}
    ${!rows && !error ? html`<div class="empty">Loading…</div>` : list.length === 0 && !error ? html`<div class="empty">No ${all ? '' : 'open '}spawn requests from peers.</div>` : html`
    <${FaTable} id="fleet-spawn-requests" head=${['#', 'From', 'Group', 'Worker', 'Brief', 'State', 'Expires', '']}>${list.map((r) => html`<tr key=${r.id} data-spawn=${r.id}>
        <td>${r.id}</td>
        <td title=${r.instance}>${r.from}</td>
        <td>${r.group}</td>
        <td>${[r.name, r.role && `role ${r.role}`, r.profile && `profile ${r.profile}`].filter(Boolean).join(' · ') || html`<span class="muted">defaults</span>`}
          ${payTag(r) && html`<div class="muted">${payTag(r)}</div>`}
          ${requestedSettings(r).length > 0 && html`<div class="muted" data-requested data-capture-mask=${requestedSettings(r).some((x) => x.secret) || undefined}>${requestedSettings(r).map((x) => `${x.label} ${x.value}${x.dropped ? ' (dropped)' : ''}`).join(' · ')}</div>`}</td>
        <td class="fa-spawn-brief-cell" title=${r.brief}>${r.brief}</td>
        <td class=${r.status === 'denied' || r.status === 'expired' ? 'fa-danger' : r.status === 'launching' ? 'fa-warn' : ''} title=${r.reason || ''}>${r.status}${r.result_agent ? html` <code title=${r.result_agent}>${r.result_agent.slice(0, 14)}</code>` : ''}${r.reason ? html` <span class="muted">— ${r.reason}</span>` : ''}</td>
        <td class="muted">${r.status === 'pending' ? (Date.parse(r.expires_at) < now ? 'expired' : when(r.expires_at)) : ''}</td>
        <td class="fa-acts">${r.status === 'pending' ? html`<${Button} size="sm" data-fa="approve" onClick=${() => setDialog({ kind: 'approve', req: r })}>Approve…<//> <${Button} size="sm" variant="ghost danger" data-fa="deny" onClick=${() => setDialog({ kind: 'deny', req: r })}>Deny…<//>`
          : r.status === 'launching' ? html`<${Button} size="sm" variant="ghost danger" data-fa="abandon" onClick=${() => abandon(r)}>Abandon launch…<//>` : ''}</td>
      </tr>`)}<//>`}
    <h4 class="fa-h">Outbox <span class="muted">— delivery of spawn requests and operator mail this node sent; decisions arrive in Messages</span></h4>
    ${outbox?.error ? html`<div class="fa-danger">${outbox.error}</div>` : !outbox ? html`<div class="empty">Loading…</div>` : outbox.length === 0 ? html`<div class="empty">Nothing sent yet.</div>` : html`
    <${FaTable} id="fleet-outbox" head=${['To', 'From', 'Subject', 'State', 'Attempts', 'Updated']}>${outbox.map((o) => html`<tr key=${o.envelope_id} data-envelope=${o.envelope_id}>
        <td>${o.to}</td><td>${o.from}</td><td title=${o.preview || ''}>${o.subject || o.preview}</td>
        <td class=${o.last_error ? 'fa-danger' : ''} title=${o.last_error || ''}>${o.state}${o.last_error ? html` <span class="muted">— ${o.last_error}</span>` : ''}</td>
        <td>${o.attempts}</td><td class="muted">${when(o.updated_at)}</td>
      </tr>`)}<//>`}
    <div class="muted fa-cli-note">CLI: <code>tclaude federation requests [--all]</code>, <code>requests approve|deny|abandon ID</code>, <code>tclaude federation outbox</code>.</div>
    ${dialog?.kind === 'approve' && html`<${ApproveDialog} req=${dialog.req} actions=${actions} confirm=${confirm} toast=${toast} onClose=${() => setDialog(null)} onDone=${() => { setDialog(null); reload(); }} />`}
    ${dialog?.kind === 'deny' && html`<${DenyDialog} req=${dialog.req} actions=${actions} confirm=${confirm} toast=${toast} onClose=${() => setDialog(null)} onDone=${() => { setDialog(null); reload(); }} />`}
    ${dialog?.kind === 'send' && html`<${SendDialog} view=${view} pools=${pools} actions=${actions} confirm=${confirm} toast=${toast} onClose=${() => setDialog(null)} onDone=${() => { setDialog(null); reload(); }} />`}
  </div>`;
}
