import { h } from 'preact';
import { hasStewardNamesake } from './steward-name.js';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { stewardCall } from './steward-roster.js';
import { useStewardRoster } from './steward-switch-model.js';
import { SessionDialog } from './steward-session.js';
import { stewardLimit } from './steward-limit.js';
import { SwitchReview, SaveAlternative, RemoveSteward } from './steward-switch-dialogs.js';

export { useStewardRoster };
const html = htm.bind(h);

function Created({ agent }) {
  const at = new Date(agent.created_at);
  const label = agent.agent_id ? 'Created' : 'Saved';
  if (!Number.isFinite(at.getTime())) return html`<small class="st-switch-created">${label} · unknown</small>`;
  return html`<small class="st-switch-created">${label} · <time datetime=${at.toISOString()} title=${at.toUTCString()}>${at.toLocaleString(undefined, {
    year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit',
  })}</time></small>`;
}

function Person({ agent, status, children }) {
  const limit = stewardLimit(agent);
  return html`<div class="st-switch-person">
    <div><strong>${agent.name}</strong> <span class="st-switch-tag">${agent.harness || agent.profile}</span>
      <small>${[agent.profile !== agent.harness && agent.profile, agent.agent_id].filter(Boolean).join(' · ')}</small>
      <${Created} agent=${agent}/>
      ${agent.fullName && html`<details class="st-switch-full-name"><summary>Full name</summary><code>${agent.fullName}</code></details>`}
    </div>
    <span class="st-switch-status">${status}</span>
    ${agent.dir && html`<small class="st-switch-dir" title=${agent.dir}>${agent.agent_id ? 'Working directory' : 'Start directory'} · ${agent.dir}</small>`}
    ${limit && html`<p class="st-switch-warn">${limit.hint || limit.label}</p>`}
    ${children}
  </div>`;
}

// A start can outlive its HTTP connection. Never retry a mutation from
// here. Reload the server's view even when the response is lost.
async function request(model, path, body) {
  try {
    return await stewardCall(model.fetchImpl, path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body), signal: AbortSignal.timeout(30000),
    });
  } catch (cause) {
    if (cause.name === 'TimeoutError') throw new Error('No response yet. Refresh to check the session before retrying.');
    throw cause;
  }
}

function launch(model, agent) {
  return request(model, '/api/steward/start', agent.agent_id ? { agent_id: agent.agent_id } : { id: agent.id });
}

function useSessionAction(model) {
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const run = async (action, label = 'Checking…') => {
    if (busy) return;
    setBusy(label);
    setError('');
    try { await action(); } catch (cause) { setError(cause.message); }
    finally {
      try { await model.reload(); } finally { setBusy(''); }
    }
  };
  return { busy, run, error };
}

function SessionActions({ agent, model, manage, operation }) {
  const { busy, run } = operation;
  const blocked = agent.online ? agent.stop_error : agent.error;
  const start = () => run(async () => {
    const started = await launch(model, agent);
    if (!started?.online) throw new Error(started?.error || 'Session is starting. Refresh to see when it is online.');
  }, 'Starting…');
  return html`
    ${blocked && html`<span class="st-switch-warn">${blocked}</span>`}
    <${Button} size="sm" disabled=${!!busy || !!blocked} title=${blocked} onClick=${agent.online ? () => manage({ agent, action: 'stop' }) : start}>${busy === 'Starting…' ? busy : agent.online ? 'Stop' : 'Start'}<//>
    <${Button} size="sm" disabled=${!!busy} onClick=${() => manage({ agent, action: 'edit' })}>Edit<//>
  `;
}

function Waiting({ expires }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  const seconds = Math.ceil((Date.parse(expires) - now) / 1000);
  return html`<span>Session online. Waiting for the agent to reply${seconds > 0 ? ' (up to ' + seconds + 's)' : ''}. The current Steward keeps the role.</span>`;
}

function Alternative({ agent, model, review, remove, compact, manage }) {
  const operation = useSessionAction(model);
  const { busy, run, error } = operation;
  const check = model.checks[agent.agent_id]?.state;
  const verified = agent.online && check === 'ready';
  const waiting = agent.online && check === 'waiting';
  const start = () => run(async () => {
    const started = await launch(model, agent);
    if (!started?.agent_id || !started.online) throw new Error(started?.error || 'Session is starting. Refresh and check readiness once it is online.');
    await verify(started.agent_id);
  }, 'Starting…');
  const verify = (id) => request(model, '/api/steward/check', { agent_id: id });
  const status = !agent.agent_id ? 'Saved profile' : !agent.online ? 'Offline' : verified ? 'Ready' : waiting ? 'Checking…' : 'On standby';
  const offline = agent.online === false && !!agent.agent_id;
  const locked = !!busy || !model.active || !!model.retained.length;
  const label = !agent.online ? 'Start and check' : verified ? 'Review switch to' : waiting ? 'Waiting for reply…' : 'Check readiness';
  const action = !agent.online ? start : verified ? () => review(false) : () => run(() => verify(agent.agent_id));
  return html`<${Person} agent=${agent} status=${status}>
    <p>${offline ? 'Make current moves the role and leaves the agent offline. Start only resumes its conversation.'
      : !agent.online && !compact ? 'Start once to create an agent. Then you can make it current.'
      : !agent.online ? 'No session yet. Start an ordinary agent without Steward access. The check sends a short request that may use tokens.'
      : verified ? 'Replied to a check. Future requests may still hit a limit.'
      : waiting ? html`<${Waiting} expires=${model.checks[agent.agent_id].expires_at}/>`
      : check === 'expired' ? (compact ? 'The last check expired. Check again before switching.' : 'The last check expired. You can make this agent current now or check again.')
      : compact ? 'Send a short request to check for a reply. This can use tokens.' : 'Make current keeps this session running. Check readiness first if you want to test a reply. The check can use tokens.'}</p>
    ${error && html`<p role="alert" class="st-switch-warn">${error}</p>`}
    ${agent.error && (compact || agent.online) && html`<p class="st-switch-warn">${agent.error}</p>`}
    <div class="st-switch-actions">
      ${(offline || (!compact && agent.online)) && model.active && html`<${Button} size="sm" variant="primary" disabled=${locked || !!agent.error} onClick=${() => review(!offline && !verified)}>Make current<//>`}
      ${!compact && html`<${SessionActions} agent=${agent} model=${model} operation=${operation} manage=${manage}/>`}
      ${(compact || (agent.online && !verified)) && html`<${Button} size="sm" variant=${compact && !offline ? 'primary' : ''} disabled=${locked || !!agent.error || waiting} onClick=${action}>${busy || label} ${!busy && compact && agent.name}<//>`}
      ${!compact && !agent.removal_error && agent.removal_token && html`<${Button} size="sm" variant="ghost" disabled=${!!busy} onClick=${remove}>Remove from roster<//>`}
      ${!compact && agent.removal_error && html`<span class="st-switch-warn">${agent.removal_error}</span>`}
    </div>
  <//>`;
}

function CurrentSteward({ model, compact, review }) {
  const current = useSessionAction(model);
  return html`<${Person} agent=${model.active} status=${model.active.online ? 'Current' : 'Current · offline'}>

      <p>Messages to <code>steward</code>${model.active.alias && html` and <code>${model.active.alias}</code>`} reach ${model.active.name}. Start fresh uses this Steward’s settings.</p>
      ${current.error && html`<p role="alert" class="st-switch-warn">${current.error}</p>`}
      ${!compact && html`<div class="st-switch-actions">
        <${SessionActions} agent=${model.active} model=${model} operation=${current} manage=${review} />
      </div>`}
    <//>`;
}

export function StewardRosterPanel({ model, compact = false, onDialogChange }) {
  const [dialog, setDialog] = useState(null);
  const [receipt, setReceipt] = useState(null);
  useEffect(() => {
    onDialogChange?.(!!dialog);
    return () => onDialogChange?.(false);
  }, [!!dialog, onDialogChange]);
  if (model.error && !model.active && !model.alternatives.length) return html`<div role="alert">${model.error} <${Button} onClick=${model.reload}>Retry<//></div>`;
  if (model.loading) return html`<p role="status">Loading Stewards…</p>`;
  const close = () => setDialog(null);
  const review = (context) => {
    setReceipt(null);
    setDialog(context);
  };
  return html`<div class=${'st-switch' + (compact ? ' compact' : '')}>
    ${model.error && html`<p role="alert">Could not refresh the roster. ${model.error}</p>`}
    <div class="st-switch-actions">
      <${Button} size="sm" variant="ghost" onClick=${model.reload}>${model.error ? 'Retry' : 'Refresh'}<//>
      ${!model.error && (!compact || !model.alternatives.length) && html`<${Button} size="sm" onClick=${() => setDialog({ setup: true })}>Add Steward<//>`}
    </div>
    ${model.active ? html`<${CurrentSteward} key=${model.active.agent_id} model=${model} compact=${compact} review=${review} />` : html`<p>Summon a Steward first to activate the role.</p>`}
    ${!model.active && html`<p>Starting an alternative leaves it without role access.</p>`}
    ${model.retained.map((agent) => html`<${Person} key=${agent.agent_id} agent=${agent} status="Access retained">
      <p class="st-switch-warn">Still has role access. Review before another switch.</p>
      <${Button} disabled=${!model.active} onClick=${() => review({ cleanup: agent })}>Review access<//>
    <//>`)}
    ${model.alternatives.map((agent) => html`<${Alternative} key=${agent.id || agent.agent_id} agent=${agent} model=${model}
      compact=${compact} manage=${review} review=${manual => review({ target: agent, manual })} remove=${() => review({ remove: agent })} />`)}
    ${!model.alternatives.length && html`<p>Save a profile or choose a running agent for when the current Steward reaches a limit.</p>`}
    ${receipt && receipt.agent_id === model.active?.agent_id && html`<div role="status"><strong>${model.active.name} is the Steward.</strong> ${receipt.paused || 0} paused · ${receipt.resumed || 0} resumed.
      ${(receipt.namesake || hasStewardNamesake(model.active, model.alternatives)) && html`<p class="st-switch-dir">Current agent · ${receipt.agent_id}</p>`}
      ${receipt.offline && !model.active.online && html`<p>Offline. Start ${model.active.name} when you want a reply.</p>`}
      ${receipt.note_sent && !receipt.offline && html`<p>Handoff note sent.</p>`}
      ${(receipt.warnings || []).map((warning) => html`<p class="st-switch-warn">${warning}</p>`)}
    </div>`}
    ${dialog && (dialog.target || dialog.cleanup
      ? html`<${SwitchReview} ...${dialog} model=${model} close=${close} onResult=${setReceipt} />`
      : dialog.action ? html`<${SessionDialog} ...${dialog} model=${model} close=${close} setup=${() => setDialog({ setup: true })} />`
      : dialog.remove ? html`<${RemoveSteward} agent=${dialog.remove} model=${model} close=${close} />`
      : html`<${SaveAlternative} model=${model} close=${close} />`)}
  </div>`;
}

export function StewardConfigRoster({ open }) {
  const model = useStewardRoster(open);
  return open && html`<${StewardRosterPanel} model=${model}/>`;
}
