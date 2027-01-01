import { h } from 'preact';
import { hasStewardNamesake } from './steward-name.js';
import { useEffect, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Select } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { dashboardState } from './snapshot-store.js';
import { companionAgents } from './companion-model.js';
import { loadProfiles, profileChoices } from './profiles.js';
import { loadStewardHandover, stewardPost, holdsMoreThanSteward } from './steward-roster.js';
import { Folded, Slugs } from './steward-handover-dialog.js';
import { alternativesPath } from './steward-switch-model.js';
import { StartDirectory } from './steward-session.js';
import { stewardLimit } from './steward-limit.js';

const html = htm.bind(h);

function Work({ jobs }) {
  return html`<section><b>Automations</b>
    <p>Jobs stay with their owners. Manually disabled work stays off.</p>
    ${[['pause', 'Pause'], ['resume', 'Resume'], ['held', 'Stay paused']].map(([key, title]) =>
      jobs?.[key]?.length > 0 && html`<details><summary>${title} · ${jobs[key].length}</summary>
        ${jobs[key].map((job) => html`<div>${job.kind} #${job.id} · ${job.name}</div>`)}
      </details>`)}
  </section>`;
}

function Access({ preview }) {
  return html`<section><b>Access</b>
    <p>The outgoing Steward stays on the roster. Both agents keep independent grants and explicit denials.</p>
    <${Folded} label="Offered by the role" slugs=${preview.offered} />
    <${Folded} label="Gains" slugs=${preview.gains} />
    <${Folded} label="Previous Steward loses" slugs=${preview.previous?.loses} />
    <${Folded} label="Previous Steward keeps" slugs=${preview.previous?.keeps} />
    <${Slugs} label="Extra permissions:" slugs=${[...(preview.extra?.standing || []), ...(preview.extra?.inherited || []), ...(preview.extra_sudo || []).map((slug) => slug + ' (sudo)')]} warn />
    <${Slugs} label="Inherited sudo:" slugs=${preview.inherited_sudo} warn />
    <${Slugs} label="Can delegate:" slugs=${preview.grants_power} warn />
    <${Slugs} label="Stays denied:" slugs=${preview.denied} />
    <${Slugs} label="Stays off:" slugs=${preview.withheld} />
    ${(preview.notes || []).map((line) => html`<p>${line}</p>`)}
  </section>`;
}

export function SwitchReview({ model, target, cleanup, manual = false, close, onResult }) {
  const [preview, setPreview] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [include, setInclude] = useState(false);
  const [note, setNote] = useState('');
  const [ack, setAck] = useState(false);
  const [revision, setRevision] = useState(0);
  const offline = target?.online === false;
  const agent = target || model.active;
  const id = agent?.agent_id;
  const namesake = hasStewardNamesake(agent, [model.active, ...model.alternatives]);
  useEffect(() => {
    let live = true;
    setPreview(null);
    setError('');
    setAck(false);
    loadStewardHandover(model.fetchImpl, id, offline, manual)
      .then((result) => { if (live) setPreview(result); })
      .catch((cause) => { if (live) setError(cause.message); });
    return () => { live = false; };
  }, [model.fetchImpl, id, offline, manual, revision]);

  const old = cleanup && preview?.retained_access?.find((item) => item.agent_id === cleanup.agent_id);
  const risk = !cleanup && (holdsMoreThanSteward(preview) || preview?.grants_power?.length);
  const matchingMode = offline ? preview?.offline
    : manual ? preview?.manual && preview?.online
    : !preview?.offline && !preview?.manual && preview?.readiness === 'ready';
  const blocked = cleanup ? !old || !preview?.already_active
    : preview?.blocked_reason || preview?.refused || !matchingMode || preview?.previous?.agent_id !== model.active?.agent_id;
  const disabled = busy || !preview?.review_token || preview.agent_id !== id || blocked || (risk && !ack) || (include && !note.trim());
  const submit = async () => {
    if (disabled) return;
    setBusy(true);
    try {
      const body = cleanup ? { agent: cleanup.agent_id, active_agent: id } : { agent: id, ...(offline && { offline: true }), ...(manual && { manual: true }), ...(risk && { accept_extra: ack }), ...(include && { note: note.trim() }) };
      const result = await stewardPost(model.fetchImpl, cleanup ? '/api/steward/switch/cleanup' : '/api/steward/switch',
        { ...body, review_token: preview.review_token });
      onResult({ ...result, namesake });
      await model.reload();
      close();
    } catch (cause) {
      // The response can be lost after the seat moved. Never replay this token.
      setPreview(null);
      setError(cause.message + ' Check the active Steward and delivery before retrying.');
      await model.reload();
    } finally { setBusy(false); }
  };
  const limit = stewardLimit(agent);
  const label = cleanup ? 'Remove retained access' : offline ? 'Make current' : 'Switch to ' + agent.name;
  return html`<${Dialog} id="steward-switch-review" title=${cleanup ? 'Review access for ' + cleanup.name : offline ? 'Make ' + agent.name + ' current?' : 'Switch Steward to ' + agent.name + '?'}
    onClose=${close} busy=${busy} cancel="Cancel" error=${error}
    footer=${error || (preview && blocked) ? html`<${Button} onClick=${() => setRevision(revision + 1)}>Review again<//>`
      : html`<${Button} variant="primary" disabled=${!!disabled} onClick=${submit}>${busy ? 'Applying…' : label}<//>`}>
    ${!preview && !error && html`<p role="status">Reading current access…</p>`}
    ${preview && html`<div class="st-switch-review">
      ${blocked && html`<p role="alert" class="st-switch-warn">${cleanup ? 'This agent no longer appears alongside the active Steward.' : preview.blocked_reason || preview.refused || 'The agents or readiness changed. Check the roster again.'}</p>`}
      ${cleanup ? old && html`<section><p>${agent.name} keeps the role. ${old.name} stays a normal agent.</p>
        <${Folded} label="Loses" slugs=${old.loses}/><${Folded} label="Keeps" slugs=${old.keeps}/>
        <${Work} jobs=${old.jobs}/></section>` : html`
        <div class="st-switch-route"><strong>${model.active?.name} · ${model.active?.harness}</strong> → <strong>${agent.name} · ${agent.harness}</strong></div>
        ${namesake && html`<p class="st-switch-dir">Incoming agent · ${agent.agent_id}</p>`}
        ${limit && html`<p class="st-switch-warn">${limit.hint}</p>`}
        ${manual && html`<p>${agent.name} is running. You’re assigning the role without a confirmed reply. The session will stay open.</p>`}
        ${offline && html`<p>${agent.name} will stay offline. Start it to receive replies. The role brief and any handoff note will wait in its inbox.</p>`}
        <section><b>Messages and context</b>
          <p><code>steward</code>${preview.alias && html` and <code>${preview.alias}</code>`} will reach ${agent.name}.
          Each agent keeps its own conversation, folder, terminal and pending questions. The incoming Steward can read earlier posts in channels shared with the role.</p>
        </section>
        <${Access} preview=${preview}/><${Work} jobs=${preview.jobs}/>
        ${risk && html`<label class="st-switch-warn"><input name="switch-accept-extra" type="checkbox" checked=${ack} onChange=${(e) => setAck(e.currentTarget.checked)} /> I reviewed the additional access this agent keeps.</label>`}
        <section><label><input name="switch-include-note" type="checkbox" checked=${include} onChange=${(e) => setInclude(e.currentTarget.checked)} /> Include a handoff note for ${agent.name}</label>
          ${include && html`<textarea name="switch-note" aria-label="Handoff note" rows="3" maxLength="800" value=${note} onInput=${(e) => setNote(e.currentTarget.value)} placeholder="What comes next and where to find it" />`}
          <p>Only this note and the role brief go to the other agent. Leave out secrets. The default profile stays the same.</p>
        </section>`}
    </div>`}
  <//>`;
}

export function RemoveSteward({ model, agent, close }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const remove = async () => {
    if (busy || error || !agent.removal_token) return;
    setBusy(true);
    try {
      const { id, agent_id, removal_token } = agent;
      await stewardPost(model.fetchImpl, '/api/steward/remove', { id, agent_id, removal_token });
      close();
    } catch (cause) {
      setError(cause.message + ' Close this dialog and check the roster again.');
    } finally {
      await model.reload();
      setBusy(false);
    }
  };
  return html`<${Dialog} id="steward-remove" title=${'Remove ' + agent.name + ' from the roster?'}
    busy=${busy} error=${error} onClose=${close} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${busy || !!error} onClick=${remove}>${busy ? 'Removing…' : 'Remove from roster'}<//>`}>
    ${agent.agent_id ? html`<p>${agent.name} stays in Agents with its conversation, files and jobs. ${agent.online && 'The session keeps running.'}</p>
      <p class="st-switch-dir">${agent.harness} · ${agent.agent_id}</p>`
      : html`<p>This removes the saved choice. The original profile and its files stay in place.</p>`}
  <//>`;
}

export function SaveAlternative({ model, close }) {
  const [source, setSource] = useState('profile');
  const [profiles, setProfiles] = useState([]);
  const [name, setName] = useState('');
  const [dir, setDir] = useState('');
  const [choice, setChoice] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (source !== 'profile') return;
    let live = true;
    loadProfiles().then((items) => {
      if (live) setProfiles(profileChoices(items).filter(({ alias, profile }) => !alias && !profile.disabled && profile.harness && profile.harness !== 'shell'));
    }).catch((cause) => { if (live) setError(cause.message); });
    return () => { live = false; };
  }, [source]);

  const people = companionAgents(dashboardState.snapshot.value);
  const known = new Set([model.active, ...model.alternatives, ...model.retained].map((item) => item?.agent_id));
  const options = source === 'profile' ? profiles : [...people.values()]
    .filter((entry) => entry.online && !entry.steward && entry.harness !== 'shell' && !known.has(entry.agentId))
    .map((entry) => ({ value: entry.agentId, label: [entry.name, entry.harness, entry.agentId].join(' · ') }));
  const disabled = busy || !options.some((row) => row.value === choice) || (source === 'profile' && !name.trim());
  const submit = async () => {
    if (disabled) return;
    setBusy(true);
    try {
      const body = source === 'profile' ? { profile: choice, name: name.trim(), ...(dir.trim() && { dir: dir.trim() }) } : { agent_id: choice };
      await stewardPost(model.fetchImpl, alternativesPath, body);
      await model.reload();
      close();
    } catch (cause) { setError(cause.message); }
    finally { setBusy(false); }
  };
  return html`<${Dialog} id="steward-save-alternative" title="Add Steward"
    busy=${busy} error=${error} onClose=${close} cancel="Cancel"
    footer=${html`<${Button} variant="primary" disabled=${disabled} onClick=${submit}>Add Steward<//>`}>
    <div class="st-switch-review">
        <p>Saving takes effect immediately. You decide when to start a session, check for a reply and switch.</p>
        <label>Source <${Select} value=${source} onChange=${(event) => { setSource(event.currentTarget.value); setChoice(''); setError(''); }}>
          <option value="profile">Saved profile</option><option value="agent">Running local agent</option>
        <//></label>
        ${source === 'profile' && html`<label>Name <input type="text" name="steward-alternative-name" value=${name} onInput=${(e) => setName(e.currentTarget.value)}/></label>`}
        <label>${source === 'profile' ? 'Profile' : 'Local agent'}
          <${Select} value=${choice} onChange=${(e) => setChoice(e.currentTarget.value)}>
            <option value="">Choose…</option>
            ${options.map((item) => html`<option value=${item.value}>${item.label}</option>`)}
          <//>
        </label>
        ${source === 'profile' && html`<${StartDirectory} value=${dir} setValue=${setDir} fallback=${model.defaultDir}
          busy=${busy} setBusy=${setBusy} setError=${setError}/>`}
        <p>${source === 'profile' ? 'The first start creates a new conversation and appends a short suffix to the name. Saving alone uses no tokens.'
          : 'This agent keeps its existing directory, conversation, groups and access. It can still spend tokens on its own work.'}</p>
    </div>
  <//>`;
}
