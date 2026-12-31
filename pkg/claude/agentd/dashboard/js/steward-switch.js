import { h } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { stewardPost } from './steward-roster.js';
import { useStewardRoster } from './steward-switch-model.js';
import { SessionDialog } from './steward-session.js';
import { stewardLimit } from './steward-limit.js';
import { SwitchReview, SaveAlternative } from './steward-switch-dialogs.js';

export { useStewardRoster };
const html = htm.bind(h);

function Person({ agent, status, children }) {
  const limit = stewardLimit(agent);
  return html`<div class="st-switch-person">
    <div><strong>${agent.name}</strong> <span class="st-switch-tag">${agent.harness || agent.profile}</span>
      <small>${[agent.profile !== agent.harness && agent.profile, agent.agent_id].filter(Boolean).join(' · ')}</small>
    </div>
    <span class="st-switch-status">${status}</span>
    ${agent.dir && html`<small class="st-switch-dir" title=${agent.dir}>${agent.agent_id ? 'Working directory' : 'Start directory'} · ${agent.dir}</small>`}
    ${limit && html`<p class="st-switch-warn">${limit.hint || limit.label}</p>`}
    ${children}
  </div>`;
}

function launch(model, agent) {
  return stewardPost(model.fetchImpl, '/api/steward/start', agent.agent_id ? { agent_id: agent.agent_id } : { id: agent.id });
}

function SessionActions({ agent, model, busy, run, manage }) {
  const blocked = agent.online ? agent.stop_error : agent.error;
  const start = () => run(async () => {
    const started = await launch(model, agent);
    if (!started?.online) throw new Error(started?.error || 'Session is starting. Refresh to see when it is online.');
  }, 'Starting…');
  return html`
    ${blocked && html`<span class="st-switch-warn">${blocked}</span>`}
    ${!blocked && agent.online && agent.directory_error && html`<span class="st-switch-warn">${agent.directory_error}</span>`}
    <${Button} size="sm" disabled=${!!busy || !!blocked} title=${blocked} onClick=${agent.online ? () => manage({ agent, action: 'stop' }) : start}>${agent.online ? 'Stop' : 'Start'}<//>
    <${Button} size="sm" disabled=${!!busy} onClick=${() => manage({ agent, action: 'edit' })}>Edit<//>
  `;
}

function Alternative({ agent, model, busy, run, review, forget, compact, manage }) {
  const check = model.checks[agent.agent_id]?.state;
  const verified = agent.online && check === 'ready';
  const waiting = agent.online && check === 'waiting';
  const start = () => run(async () => {
    const started = await launch(model, agent);
    if (!started?.agent_id || !started.online) throw new Error(started?.error || 'Session is starting. Refresh and check readiness once it is online.');
    await verify(started.agent_id);
  });
  const verify = (id) => stewardPost(model.fetchImpl, '/api/steward/check', { agent_id: id });
  const status = !agent.agent_id ? 'Saved profile' : !agent.online ? 'Offline' : verified ? 'Ready' : waiting ? 'Checking…' : 'On standby';
  const label = !agent.online ? 'Start and check' : verified ? 'Review switch to' : waiting ? 'Waiting for reply…' : 'Check readiness';
  const action = !agent.online ? start : verified ? review : () => run(() => verify(agent.agent_id));
  return html`<${Person} agent=${agent} status=${status}>
    <p>${!agent.online && !compact ? 'Start a session, then check for a reply when you want to switch. Starting alone does not move the role.'
      : !agent.online ? agent.agent_id ? 'Resume the saved conversation before switching.' : 'No session yet. Start an ordinary agent without Steward access. The check sends a short request that may use tokens.'
      : verified ? 'Replied to a check. Future requests may still hit a limit.'
      : waiting ? 'Waiting for a reply. The current Steward keeps the role.'
      : check === 'expired' ? 'The last check expired. Check again before switching.' : 'Send a short request to check for a reply. This can use tokens.'}</p>
    ${agent.error && (compact || agent.online) && html`<p class="st-switch-warn">${agent.error}</p>`}
    <div class="st-switch-actions">
      ${!compact && html`<${SessionActions} agent=${agent} model=${model} busy=${busy} run=${run} manage=${manage}/>`}
      ${(compact || agent.online) && html`<${Button} size="sm" variant="primary" disabled=${!!busy || !!agent.error || waiting || !model.active || !!model.retained.length} onClick=${action}>${busy || label} ${!busy && agent.name}<//>`}
      ${!compact && agent.id && html`<${Button} size="sm" disabled=${!!busy} onClick=${forget}>Forget<//>`}
    </div>
  <//>`;
}

export function StewardRosterPanel({ model, compact = false, onDialogChange }) {
  const [dialog, setDialog] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const [receipt, setReceipt] = useState(null);
  useEffect(() => {
    onDialogChange?.(!!dialog);
    return () => onDialogChange?.(false);
  }, [!!dialog, onDialogChange]);
  const run = async (action, label = 'Checking…') => {
    setBusy(label);
    setError('');
    try { await action(); } catch (cause) { setError(cause.message); }
    finally { await model.reload(); setBusy(''); }
  };
  if (model.error) return html`<div role="alert">${model.error} <${Button} onClick=${model.reload}>Retry<//></div>`;
  if (model.loading) return html`<p role="status">Loading Stewards…</p>`;
  const close = () => setDialog(null);
  const review = (context) => {
    setReceipt(null);
    setError('');
    setDialog(context);
  };
  return html`<div class=${'st-switch' + (compact ? ' compact' : '')}>
    ${model.active ? html`<${Person} agent=${model.active} status=${model.active.online ? 'Active' : 'Active · offline'}>

      <p>Messages to <code>steward</code>${model.active.alias && html` and <code>${model.active.alias}</code>`} reach ${model.active.name}.</p>
      ${!compact && html`<div class="st-switch-actions">
        <${SessionActions} agent=${model.active} model=${model} busy=${busy} run=${run} manage=${review} />
      </div>`}
    <//>` : html`<p>Summon a Steward first to activate the role.</p>`}
    ${!model.active && html`<p>Starting an alternative leaves it without role access.</p>`}
    ${model.retained.map((agent) => html`<${Person} key=${agent.agent_id} agent=${agent} status="Access retained">
      <p class="st-switch-warn">Still has role access. Review before another switch.</p>
      <${Button} disabled=${!model.active || !!busy} onClick=${() => review({ cleanup: agent })}>Review access<//>
    <//>`)}
    ${model.alternatives.map((agent) => html`<${Alternative} key=${agent.id || agent.agent_id} agent=${agent} model=${model}
      compact=${compact} busy=${busy} run=${run} manage=${review} review=${() => review({ target: agent })} forget=${() => setDialog({ forget: agent })} />`)}
    ${!model.alternatives.length && html`<p>Save a profile or choose a running agent for when the current Steward reaches a limit.</p>`}
    ${error && html`<p role="alert" class="st-switch-warn">${error}</p>`}
    ${receipt && receipt.agent_id === model.active?.agent_id && html`<div role="status"><strong>${receipt.name} is the Steward.</strong> ${receipt.paused || 0} paused · ${receipt.resumed || 0} resumed.
      ${receipt.note_sent && html`<p>Handoff note sent.</p>`}
      ${(receipt.warnings || []).map((warning) => html`<p class="st-switch-warn">${warning}</p>`)}
    </div>`}
    <div class="st-switch-actions">
      <${Button} size="sm" variant="ghost" disabled=${!!busy} onClick=${model.reload}>Refresh<//>
      ${(!compact || !model.alternatives.length) && html`<${Button} size="sm" disabled=${!!busy} onClick=${() => setDialog({ setup: true })}>Add alternative<//>`}
    </div>
    ${dialog && (dialog.target || dialog.cleanup
      ? html`<${SwitchReview} ...${dialog} model=${model} close=${close} onResult=${setReceipt} />`
      : dialog.action ? html`<${SessionDialog} ...${dialog} model=${model} close=${close} setup=${() => setDialog({ setup: true })} />`
      : html`<${SaveAlternative} ...${dialog} model=${model} close=${close} />`)}
  </div>`;
}

export function StewardConfigRoster({ open }) {
  const model = useStewardRoster(open);
  return open && html`<${StewardRosterPanel} model=${model}/>`;
}
