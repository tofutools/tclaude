// Session controls never move the role. A saved profile is addressed by
// its choice key until its first start binds an agent.
import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { pickDirectory } from './helpers.js';
import { stewardCall, stewardPost } from './steward-roster.js';
import { alternativesPath } from './steward-switch-model.js';

const html = htm.bind(h);

export function StartDirectory({ value, setValue, fallback, busy, setBusy, setError, required = false }) {
  const browse = async () => {
    setBusy(true);
    setError('');
    try {
      const result = await pickDirectory({ startDir: value.trim() || fallback, title: 'Choose a start directory' });
      if (result.error) setError(result.error);
      else if (result.path) setValue(result.path);
    } catch (cause) { setError(cause.message); }
    finally { setBusy(false); }
  };
  return html`<div class="st-directory">
    <label for="steward-alternative-dir">Start directory</label>
    <div class="st-switch-actions">
      <input id="steward-alternative-dir" type="text" spellcheck="false" autocomplete="off" disabled=${busy}
        value=${value} placeholder=${fallback || '/home/me/project'} onInput=${(event) => setValue(event.currentTarget.value)} />
      <${Button} disabled=${busy} onClick=${browse}>Browse…<//>
    </div>
    <p>Choose an existing folder on this machine. Use an absolute path or <code>~/</code>.
      ${!required && html` Leave blank to use the Steward default${fallback && html` · <code>${fallback}</code>`} on first start.`}</p>
  </div>`;
}

export function SessionDialog({ model, agent, action, close, setup }) {
  const bound = !!agent.agent_id;
  const initial = bound || agent.custom_dir ? agent.dir || '' : '';
  const [dir, setDir] = useState(initial);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const stop = action === 'stop';
  const refused = agent.directory_error;
  const disabled = busy || (!stop && (!!refused || agent.online || (bound && !dir.trim()) || dir.trim() === initial));
  const submit = async () => {
    if (disabled) return;
    setBusy(true);
    try {
      if (stop) {
        await stewardPost(model.fetchImpl, '/api/steward/stop', { agent_id: agent.agent_id });
      } else if (bound) {
        await stewardPost(model.fetchImpl, '/api/steward/directory', { agent_id: agent.agent_id, dir: dir.trim() });
      } else {
        await stewardCall(model.fetchImpl, alternativesPath + '/' + encodeURIComponent(agent.id), {
          method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dir: dir.trim() }),
        });
      }
      await model.reload();
      close();
    } catch (cause) { setError(cause.message); }
    finally { setBusy(false); }
  };
  const active = bound && model.active?.agent_id === agent.agent_id;
  return html`<${Dialog} id="steward-session" title=${stop ? 'Stop ' + agent.name + '?' : 'Edit ' + agent.name}
    onClose=${close} busy=${busy} error=${error} cancel="Cancel"
    footer=${refused && !stop ? html`<${Button} variant="primary" onClick=${setup}>Add alternative<//>`
      : html`<${Button} variant=${stop ? 'danger' : 'primary'} disabled=${!!disabled} onClick=${submit}>${stop ? 'Stop session' : 'Save directory'}<//>`}>
    <div class="st-switch-review">
      <strong>${agent.name} · ${agent.harness || agent.profile}</strong>
      ${agent.dir && html`<p>${bound ? 'Current directory' : 'Start directory'} · <code>${agent.dir}</code></p>`}
      ${stop ? html`<div>
          <p>Stopping interrupts the current terminal. The agent keeps its ID, files and conversation.</p>
          <p>${active ? 'It stays the active Steward and cannot reply until restarted. Switch first if you need continuous coverage.' : 'The active Steward stays the same.'}</p>
          ${refused && html`<p class="st-switch-warn">${refused}</p>`}
        </div>`
        : refused ? html`<p class="st-switch-warn">${refused} You can keep ${agent.name} and add a separate agent with a new conversation.</p>`
        : agent.online ? html`<p>Stop this session before changing its start directory. The agent will keep its ID and conversation.</p>`
        : html`<${StartDirectory} value=${dir} setValue=${setDir} fallback=${model.defaultDir} busy=${busy}
          setBusy=${setBusy} setError=${setError} required=${bound}/>
          <p>Saving leaves files in place. ${bound ? 'The next start uses this directory with the same agent ID and conversation.' : 'The agent gets a new conversation only when you start it.'}</p>`}
    </div>
  <//>`;
}
