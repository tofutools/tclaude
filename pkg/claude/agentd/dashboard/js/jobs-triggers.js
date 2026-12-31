import { AutomationRow } from './automation-trash.js';
import { useRulePage } from './jobs-filters.js';
import { Fragment, h } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { usePageMark } from './page-marks.js';
import htm from 'htm';
import { Button, Input, Select } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { GroupCombobox } from './group-picker.js';
import { relTime, shortAgentId } from './helpers.js';
import { SpawnActionFields, TemplatePlaceholderChips } from './spawn-action-fields.js';
import { groupScopeLabel, localStamp } from './cell-format.js';
import { tableState } from './table-kit.js';
import { DrawnEntry, MessageSource } from './wheels-ui.js';
import { MadeBy } from './made-by.js';
import { AgentCombobox } from './agent-picker.js';
import { agentCandidates } from './message-access-dialog-model.js';
import { usageProviderLabel, usageWindowLabel } from './usage-history-model.js';

const html = htm.bind(h);
const TRIGGER_SOURCES = Object.freeze([
  { value: 'pr.opened', label: 'PR opened', summary: 'a PR is opened' },
  { value: 'pr.updated', label: 'PR updated', summary: 'a PR is updated' },
  { value: 'pr.merged', label: 'PR merged', summary: 'a PR is merged' },
  { value: 'ci.failed', label: 'CI failed', summary: 'CI transitions to failing' },
  { value: 'ci.succeeded', label: 'CI succeeded', summary: 'CI transitions to passing' },
  { value: 'agent.idle', label: 'Agent idle', summary: 'an agent stays idle' },
  { value: 'agent.awaiting_input', label: 'Agent awaiting input', summary: 'an agent keeps waiting for human input' },
  { value: 'usage.reset', label: 'Usage limit reset', summary: 'a usage limit has reset' },
]);
const PR_PLACEHOLDERS = [
  '{{pr.url}}', '{{pr.number}}', '{{pr.branch}}', '{{pr.author_agent}}', '{{group}}',
  '{{event.source}}', '{{event.previous_state}}', '{{event.current_state}}',
];
const STATE_PLACEHOLDERS = [
  '{{group}}', '{{event.source}}',
  '{{agent.id}}', '{{agent.harness}}', '{{event.fact_result}}',
  '{{event.fact_observed_at}}', '{{event.dwell_started_at}}',
];

const USAGE_PLACEHOLDERS = [
  '{{usage.provider}}', '{{usage.window}}', '{{usage.percent}}', '{{usage.reset_at}}', '{{group}}', '{{event.source}}',
];
const USAGE_WINDOWS = ['anthropic:five_hour', 'anthropic:seven_day', 'openai:five_hour', 'openai:seven_day'];

const isUsageSource = (source) => source === 'usage.reset';
const placeholdersOf = (source) => (isUsageSource(source) ? USAGE_PLACEHOLDERS : isStateSource(source) ? STATE_PLACEHOLDERS : PR_PLACEHOLDERS);

// limitLabel names a limit as the Usage tab does: "Claude 5 hour".
function limitLabel(spec) {
  const [provider, name = ''] = String(spec || '').split(':');
  return spec ? `${usageProviderLabel(provider)} ${usageWindowLabel(name)}` : 'any limit';
}
const usageSummary = (rule) => `${limitLabel(rule.usage_window)} · ${Number(rule.usage_min_percent) > 0 ? `at least ${rule.usage_min_percent}% used` : 'every reset'}`;

function isStateSource(source) {
  return source === 'agent.idle' || source === 'agent.awaiting_input';
}

function triggerSource(source) {
  return TRIGGER_SOURCES.find((entry) => entry.value === source) ||
    { value: source || 'pr.opened', label: source || 'PR opened', summary: source || 'a PR event occurs' };
}

function secondsLabel(value) {
  const seconds = Number(value || 0);
  if (!seconds) return 'none';
  if (seconds % 86400 === 0) return `${seconds / 86400}d`;
  if (seconds % 3600 === 0) return `${seconds / 3600}h`;
  if (seconds % 60 === 0) return `${seconds / 60}m`;
  return `${seconds}s`;
}

function firingField(row, lower, upper) {
  return row?.[lower] ?? row?.[upper];
}

function evidenceTime(value) {
  if (!value || String(value).startsWith('0001-01-01T00:00:00')) return '';
  return Number.isNaN(new Date(value).getTime()) ? '' : value;
}

function triggerState(rule) {
  if (!rule.enabled) return { key: 'disabled', label: 'disabled' };
  const last = rule.firings?.[0];
  const finished = firingField(last, 'finished_at', 'FinishedAt');
  const cooldown = Number(rule.cooldown_seconds || 0) * 1000;
  if (finished && cooldown > 0) {
    const left = new Date(finished).getTime() + cooldown - Date.now();
    if (left > 0) return { key: 'cooling', label: `cooling down ${secondsLabel(Math.ceil(left / 1000))}` };
  }
  return { key: 'armed', label: 'armed' };
}

function whenSummary(rule) {
  if (isStateSource(rule.source)) {
    return `${rule.source} · for ${secondsLabel(rule.for_seconds)} · debounce ${secondsLabel(rule.debounce_seconds)} · cooldown ${secondsLabel(rule.cooldown_seconds)}`;
  }
  if (isUsageSource(rule.source)) return `${rule.source} · ${usageSummary(rule)}`;
  const author = rule.author_is_agent === true ? 'agent PRs' : rule.author_is_agent === false ? 'human PRs' : 'any author';
  const drafts = rule.draft_filter === 'exclude' ? 'no drafts' : rule.draft_filter === 'only' ? 'drafts only' : 'drafts included';
  return `${rule.source || 'pr.opened'} · ${author} · ${drafts}`;
}

function actionSummary(action) {
  if (action.type === 'spawn') {
    const spawn = action.spawn || {};
    const roles = (spawn.roles || []).join(', ');
    return `spawn ${spawn.profile || 'profile required'}${roles ? ` · ${roles}` : ''}`;
  }
  const message = action.message || {};
  const wheel = message.wheel_id ? ` · 🎡 ${message.wheel_name || 'wheel'}` : '';
  return `message ${message.target === 'group' ? 'group' : message.agent ? message.agent_name || shortAgentId(message.agent, '') : message.target === 'agent' ? 'selected agent' : 'PR author'}${wheel}`;
}

function scopeSummary(rule) {
  return rule.scope === 'group' ? groupScopeLabel(rule.group, rule.group_id) : 'global';
}

function ownerSummary(rule) {
  return rule.operator_authored ? 'operator owned' : `owner ${rule.owner_agent || 'agent'}`;
}

function lastFiring(rule) {
  const firing = rule.firings?.[0];
  if (!firing) return html`<span class="muted">never</span>`;
  const outcome = firingField(firing, 'outcome', 'Outcome') || 'unknown';
  const started = firingField(firing, 'started_at', 'StartedAt');
  return html`<${Fragment}><strong class=${outcome === 'ok' ? 'trigger-ok' : 'trigger-warn'}>${outcome}</strong>
    <span class="muted">${started ? relTime(started) : ''}</span></${Fragment}>`;
}

function TriggerInspector({ rule, actions, onEdit }) {
  const [firings, setFirings] = useState(rule.firings || []);
  const [dwellStates, setDwellStates] = useState(rule.dwell_states || []);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  useEffect(() => {
    let active = true;
    setLoading(true);
    setError('');
    actions.loadTriggerDetail(rule.id).then((detail) => {
      if (active) {
        setFirings(Array.isArray(detail?.firings) ? detail.firings : []);
        setDwellStates(Array.isArray(detail?.dwell_states) ? detail.dwell_states : []);
      }
    }).catch((err) => { if (active) setError(err.message || String(err)); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [rule.id, rule.row_version]);
  const stateSource = isStateSource(rule.source);
  const usageSource = isUsageSource(rule.source);
  const configured = usageSource ? [
    ['source', triggerSource(rule.source).label],
    ['limit', usageSummary(rule)],
    ['acts in', rule.scope === 'group' ? scopeSummary(rule) : 'no group'],
    ['debounce / cooldown', `${secondsLabel(rule.debounce_seconds)} / ${secondsLabel(rule.cooldown_seconds)}`],
  ] : stateSource ? [
    ['source', triggerSource(rule.source).label],
    ['sustained for', secondsLabel(rule.for_seconds)],
    ['scope', scopeSummary(rule)],
    ['debounce after dwell', secondsLabel(rule.debounce_seconds)],
    ['cooldown', secondsLabel(rule.cooldown_seconds)],
  ] : [
    ['source', triggerSource(rule.source).label],
    ['author', rule.author_is_agent === true ? 'agent only' : rule.author_is_agent === false ? 'human only' : 'any author'],
    ['draft policy', rule.draft_filter || 'include'],
    ['scope', scopeSummary(rule)],
    ['debounce / cooldown', `${secondsLabel(rule.debounce_seconds)} / ${secondsLabel(rule.cooldown_seconds)}`],
  ];
  return html`<div class="trigger-inspector" onClick=${(event) => event.stopPropagation()}>
    <div class="trigger-inspector-head">
      <div><strong>Why this rule matches</strong><span class="muted">Configured conditions; fire-time permission checks are recorded below.</span></div>
      <${Button} size="sm" onClick=${onEdit}>edit rule<//>
    </div>
    <div class="trigger-inspector-grid">
      <section>
        <h4 class="ui-eyebrow">Configured match</h4>
        <div class="trigger-verdicts">${configured.map(([label, detail]) => html`
          <div key=${label}><span class="muted">•</span>
            <strong>${label}</strong><span class="muted">— ${detail}</span></div>`)}</div>
        <div class="trigger-fact-note">${usageSource
          ? 'Fires once when the reset time that the harness reported last has passed.'
          : stateSource
          ? 'Live observations are persisted below. Unknown means the fact could not be observed; it is never treated as false and resets the sustained timer.'
          : 'The current API does not expose a live PR fact snapshot. Unknown event facts are evaluated at firing time, never displayed as false.'}</div>
        ${stateSource && html`<div class="trigger-dwell-section"><h4 class="ui-eyebrow">Current agent observations</h4>
          ${dwellStates.length === 0 ? html`<div class="muted">No agent observations recorded yet.</div>`
            : html`<div class="trigger-dwell-states">${dwellStates.map((dwell) => {
                const result = firingField(dwell, 'result', 'Result') || 'unknown';
                const agentID = firingField(dwell, 'agent_id', 'AgentID');
                const harness = firingField(dwell, 'harness', 'Harness');
                const observed = evidenceTime(firingField(dwell, 'fact_observed_at', 'FactObservedAt'));
                const trueSince = evidenceTime(firingField(dwell, 'true_since', 'TrueSince'));
                return html`<div class="trigger-dwell-state" key=${agentID}>
                  <code title=${agentID}>${shortAgentId(agentID, '')}</code>
                  <strong class=${`trigger-fact-result ${result}`}>${result}</strong>
                  <span>${harness || 'unknown harness'}</span>
                  <span class="muted">${observed ? `observed ${relTime(observed)}` : 'observation time unknown'}${trueSince ? ` · true since ${relTime(trueSince)}` : ''}</span>
                  ${firingField(dwell, 'detail', 'Detail') && html`<span class="muted trigger-dwell-detail">${firingField(dwell, 'detail', 'Detail')}</span>`}
                </div>`;
              })}</div>`}
        </div>`}
      </section>
      <section>
        <h4 class="ui-eyebrow">Recent firings</h4>
        ${error && html`<div class="jobs-error ui-error-box" role="alert">${error}</div>`}
        ${loading ? html`<div class="muted">Loading firing history…</div>` : firings.length === 0
          ? html`<div class="muted">No firings recorded.</div>`
          : html`<div class="trigger-firings">${firings.map((firing) => {
              const id = firingField(firing, 'id', 'ID');
              const started = firingField(firing, 'started_at', 'StartedAt');
              const outcome = firingField(firing, 'outcome', 'Outcome');
              const detail = firingField(firing, 'detail', 'Detail');
              const eventRef = firingField(firing, 'event_ref', 'EventRef');
              const source = firingField(firing, 'source', 'Source');
              const previousState = firingField(firing, 'previous_state', 'PreviousState');
              const currentState = firingField(firing, 'current_state', 'CurrentState');
              const agentID = firingField(firing, 'agent_id', 'AgentID');
              const agentHarness = firingField(firing, 'agent_harness', 'AgentHarness');
              const factResult = firingField(firing, 'fact_result', 'FactResult');
              const factObservedAt = evidenceTime(firingField(firing, 'fact_observed_at', 'FactObservedAt'));
              const dwellStartedAt = evidenceTime(firingField(firing, 'dwell_started_at', 'DwellStartedAt'));
              const limit = firingField(firing, 'usage_window', 'UsageWindow');
              const outcomes = firingField(firing, 'actions', 'Actions') || [];
              return html`<div class="trigger-firing" key=${id}>
                <div><strong class=${outcome === 'ok' ? 'trigger-ok' : 'trigger-warn'}>${outcome}</strong>
                  <span>${localStamp(started, { empty: '' })}</span>
                  <span class="muted">${eventRef || ''}</span></div>
                ${(source || previousState || currentState || agentID || factResult || factObservedAt || dwellStartedAt || limit) && html`<div class="trigger-firing-context">
                  ${source && html`<span><span class="muted">source</span> <code>${source}</code></span>`}
                  ${(previousState || currentState) && html`<span><span class="muted">transition</span> ${previousState || 'unknown'} → ${currentState || 'unknown'}</span>`}
                  ${agentID && html`<span><span class="muted">agent</span> <code title=${agentID}>${shortAgentId(agentID, '')}</code>${agentHarness ? ` · ${agentHarness}` : ''}</span>`}
                  ${factResult && html`<span><span class="muted">fact</span> <strong class=${`trigger-fact-result ${factResult}`}>${factResult}</strong></span>`}
                  ${factObservedAt && html`<span><span class="muted">observed</span> ${localStamp(factObservedAt, { empty: '' })}</span>`}
                  ${limit && html`<span><span class="muted">limit</span> ${limitLabel(limit)} · ${Math.round(firing.usage_percent || 0)}% used · reset ${localStamp(firing.usage_resets_at, { empty: '' })}</span>`}
                  ${dwellStartedAt && html`<span><span class="muted">dwell began</span> ${localStamp(dwellStartedAt, { empty: '' })}</span>`}
                </div>`}
                ${detail && html`<div class="muted">${detail}</div>`}
                ${outcomes.map((action) => {
                  const actionOutcome = firingField(action, 'outcome', 'Outcome');
                  const success = ['spawned', 'queued', 'ok'].includes(actionOutcome);
                  const failure = !success && (/denied|invalid|not_found|\bio\b|fail|error/.test(actionOutcome) ||
                    ['max_live_workers', 'rate_limited', 'profile_disabled', 'profile_operator_only'].includes(actionOutcome));
                  return html`<div class="trigger-action-outcome" key=${firingField(action, 'id', 'ID')}>
                    <span class=${success ? 'trigger-pass' : failure ? 'trigger-fail' : 'trigger-warn'}>${success ? '✓' : failure ? '×' : '!'}</span>
                    <code>${firingField(action, 'action_type', 'ActionType')}</code>
                    <strong>${actionOutcome}</strong>
                    <span class="muted">${firingField(action, 'detail', 'Detail') || ''}</span>
                    ${action.draw ? html`<${DrawnEntry} draw=${action.draw} />` : null}
                  </div>`;
                })}
              </div>`;
            })}</div>`}
      </section>
    </div>
  </div>`;
}

function TriggerRow({ rule, selected, actions, onSelect, onEdit, onChanged }) {
  const state = triggerState(rule);
  const removeRow = async () => { if (await actions.deleteTrigger(rule)) onChanged(); };
  return html`<${Fragment}>
    <${AutomationRow} remove=${removeRow} class=${`trigger-row${selected ? ' selected' : ''}`} data-key=${`trigger-${rule.id}`}
      tabindex="0" onClick=${() => onSelect(rule.id)}
      onKeyDown=${(event) => {
        if (event.key !== 'Enter' && event.key !== ' ' && event.key !== 'Spacebar') return;
        event.preventDefault();
        onSelect(rule.id);
      }} aria-expanded=${selected ? 'true' : 'false'}>
      <td class="trigger-disclosure">${selected ? '▾' : '▸'}</td>
      <td><div class="rowname">${rule.name}</div><div class="muted">${ownerSummary(rule)}</div><${MadeBy} item=${rule} /></td>
      <td><strong class="trigger-source">${rule.source}</strong><div class="muted">${whenSummary(rule).replace(`${rule.source} · `, '')}</div></td>
      <td><span class=${`ui-tag trigger-scope ${rule.scope}`}>${scopeSummary(rule)}</span></td>
      <td>${(rule.actions || []).map((action, index) => html`<div key=${index} class="trigger-action-chip">${actionSummary(action)}</div>`)}</td>
      <td><${Fragment}>${lastFiring(rule)}</${Fragment}></td>
      <td><span class=${`ui-tag trigger-state ${state.key}`}>${state.label}</span></td>
      <td><label class="trigger-switch" onClick=${(event) => event.stopPropagation()}>
        <input name="jobs-triggers-input" type="checkbox" checked=${!!rule.enabled} aria-label=${`${rule.enabled ? 'Disable' : 'Enable'} ${rule.name}`}
          onChange=${async (event) => {
            const input = event.currentTarget;
            if (await actions.toggleTrigger(rule)) onChanged();
            else input.checked = !!rule.enabled;
          }} /><span></span></label></td>
      <td><div class="row-actions" onClick=${(event) => event.stopPropagation()}>
        <${Button} size="sm" type="button" onClick=${onEdit}>edit<//>
        <${Button} size="sm" type="button" variant="ghost danger" onClick=${removeRow}>delete<//>
      </div></td>
    <//>
    ${selected && html`<tr class="trigger-inspector-row"><td colspan="9">
      <${TriggerInspector} rule=${rule} actions=${actions} onEdit=${onEdit} />
    </td></tr>`}
  </${Fragment}>`;
}

export function TriggerWorkspace({ state, actions }) {
  const [rules, setRules] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [selected, setSelected] = useState(null);
  const [query, setQuery] = useState('');
  const revision = state.triggerRevision.value;
  const load = async () => {
    // Keep the last authoritative rows visible during a post-mutation reload;
    // only the first load needs to replace the table with a spinner.
    if (rules.length === 0) setLoading(true);
    setError('');
    try { setRules(await actions.loadTriggers()); }
    catch (err) { setError(err.message || String(err)); }
    finally { setLoading(false); }
  };
  useEffect(() => { void load(); }, [revision]);
  const shown = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return rules;
    return rules.filter((rule) => [rule.name, rule.source, rule.group, scopeSummary(rule),
      ...(rule.actions || []).map(actionSummary)].some((value) => String(value || '').toLowerCase().includes(needle)));
  }, [rules, query]);
  const { controls, total, page } = useRulePage(shown, (state.view?.value.dashboard?.groups || []).filter(g => !g.virtual),
    query, rule => rule.scope === 'group' ? rule.group : '');
  return html`<div class="triggers-workspace">
    ${controls}
    <div class="filter-bar trigger-filter-bar">
      <${Input} type="search" aria-label="Filter triggers" placeholder="Filter triggers (name + source + scope + action)"
        value=${query} onInput=${(event) => setQuery(event.currentTarget.value)} />
      <span class="filter-count">${total}${query || total !== rules.length ? ` / ${rules.length}` : ` trigger${rules.length === 1 ? '' : 's'}`}</span>
      <button data-ui-exempt class="clear-filter" title="Clear trigger filter" onClick=${() => setQuery('')}>×</button>
      <span class="spacer"></span>
      <${Button} id="trigger-create-open" variant="primary" onClick=${() => state.openTriggerCreate()}>+ new trigger<//>
    </div>
    ${error && html`<div class="jobs-error ui-error-box" role="alert">${error}<${Button} size="sm" onClick=${() => void load()}>retry<//></div>`}
    ${tableState({
      loading: loading && 'Loading triggers…',
      empty: total === 0 && (rules.length ? 'No triggers match this filter.' : 'No triggers yet. Create an event rule to automate a bounded response.'),
    }) || html`<table class="triggers-table"><thead><tr><th></th><th>Trigger</th><th>When</th><th>Where</th><th>Then</th><th>Last fired</th><th>State</th><th>Enabled</th><th></th></tr></thead>
          <tbody>${page.map((rule) => html`<${TriggerRow} key=${rule.id} rule=${rule} selected=${selected === rule.id}
            actions=${actions} onSelect=${(id) => setSelected(selected === id ? null : id)}
            onEdit=${() => state.openTriggerEdit(rule)} onChanged=${() => void load()} />`)}</tbody></table>`}
  </div>`;
}

function emptyAction(type, source, scope) {
  const target = isUsageSource(source) ? (scope === 'group' ? 'group' : 'agent') : isStateSource(source) ? 'agent' : 'pr.author_agent';
  return type === 'message'
    ? { type: 'message', message: { target, subject_template: '', body_template: '' } }
    : { type: 'spawn', spawn: { profile: '', roles: [], name_template: '', instruction_template: '', max_live_workers: 1, worker_deadline_seconds: 3600 } };
}

function createDraft(rule = {}) {
  return {
    name: rule.name || '', enabled: rule.enabled ?? true, row_version: rule.row_version,
    source: rule.source || 'pr.opened', author_is_agent: rule.author_is_agent === undefined ? true : rule.author_is_agent,
    draft_filter: rule.draft_filter || 'exclude', debounce_seconds: Number(rule.debounce_seconds || 0),
    for_seconds: Number(rule.for_seconds || 0),
    usage_window: rule.usage_window || '', usage_min_percent: Number(rule.usage_min_percent || 0),
    cooldown_seconds: Number(rule.cooldown_seconds || 0), scope: rule.scope || 'global', group: rule.group || '',
    actions: (rule.actions || []).length ? structuredClone(rule.actions) : [emptyAction('spawn')],
  };
}

// messageSource is where a message action's text comes from: 'wheel' (drawn
// from a wheel of context) or 'text'. The editor keeps the choice on the
// draft as _source, so it follows its action, and the saved rule carries only
// wheel_id (savedDraft drops _source).
function messageSource(message) {
  return message?._source || (message?.wheel_id ? 'wheel' : 'text');
}

function savedDraft(draft) {
  return { ...draft, actions: draft.actions.map((action) => {
    if (action.type !== 'message' || !action.message) return action;
    const { _source, ...message } = action.message;
    return { ...action, message: { ...message, wheel_id: _source === 'text' ? '' : (message.wheel_id || '') } };
  }) };
}

// withAgentName is a draft's action with the picked agent's name: the server fills it in only on a saved rule.
function withAgentName(action, agents) {
  const agent = action.message?.agent && agents.find((one) => one.agent_id === action.message.agent);
  return agent ? { ...action, message: { ...action.message, agent_name: agent.title } } : action;
}

// needsGroup: a reset is about no group, so the rule must name the one it acts in.
const needsGroup = (draft) => isUsageSource(draft.source) && draft.scope !== 'group'
  && draft.actions.some((action) => action.type === 'spawn' || action.message?.target === 'group');

function draftValid(draft) {
  if (!draft.name.trim() || (draft.scope === 'group' && !draft.group) || !draft.actions.length) return false;
  if (isStateSource(draft.source) && Number(draft.for_seconds) <= 0) return false;
  if (!isStateSource(draft.source) && Number(draft.for_seconds) !== 0) return false;
  if (isUsageSource(draft.source) && draft.actions.some(({ message }) => message?.target === 'agent' && !message.agent)) return false;
  return draft.actions.every((action) => action.type === 'spawn'
    ? action.spawn?.profile?.trim() && action.spawn?.instruction_template?.trim() && Number(action.spawn?.max_live_workers) > 0
    : (messageSource(action.message) === 'wheel' ? !!action.message?.wheel_id : !!action.message?.body_template?.trim()));
}

function Step({ name, summary, expanded, onToggle, valid, children }) {
  return html`<section class=${`trigger-editor-step${expanded ? ' expanded' : ''}`}>
    <button data-ui-exempt type="button" class="trigger-step-head" onClick=${onToggle} aria-expanded=${expanded ? 'true' : 'false'}>
      <span class=${`trigger-step-label ${name.toLowerCase()}`}>${name}</span>
      <span class="trigger-step-summary">${summary}</span>
      <span class=${valid ? 'trigger-step-valid' : 'trigger-step-required'}>${valid ? '✓' : 'required'}</span>
      <span>${expanded ? '▾' : '▸'}</span>
    </button>
    ${expanded && html`<div class="trigger-step-body">${children}</div>`}
  </section>`;
}

function HarnessCapabilityNotes({ harnesses, source }) {
  if (!isStateSource(source)) return null;
  return html`<div class="trigger-harness-capabilities" role="note">
    <strong>Harness observation</strong>
    <span class="muted">Unsupported or unavailable facts stay unknown; they are never inferred false.</span>
    <div>${(harnesses || []).map((entry) => {
      const supported = source === 'agent.idle' || !!entry.can_observe_awaiting_input;
      const codexCaveat = source === 'agent.awaiting_input' && entry.name === 'codex' && supported;
      return html`<span class=${`trigger-harness-capability ${supported ? 'supported' : 'unknown'}`} key=${entry.name}>
        <strong>${entry.display_name || entry.name}</strong>
        <span>${supported ? 'observable' : 'unknown only'}</span>
        ${codexCaveat && html`<small>requires a ready managed app-server</small>`}
      </span>`;
    })}</div>
  </div>`;
}

function ActionEditor({ action, index, update, remove, profileOptions, ruleSource, scope, agents, loadWheels, onEditWheel }) {
  const stateSource = isStateSource(ruleSource);
  const usageSource = isUsageSource(ruleSource);
  const placeholders = placeholdersOf(ruleSource);
  // A message's text is fixed, or drawn from a wheel of context (then the
  // body template is an optional prefix, rendered with the drawn text).
  const source = messageSource(action.message);
  const fromWheel = action.type === 'message' && source === 'wheel';
  const insert = (field, token) => {
    if (action.type === 'spawn') update({ ...action, spawn: { ...action.spawn, [field]: `${action.spawn?.[field] || ''}${token}` } });
    else update({ ...action, message: { ...action.message, [field]: `${action.message?.[field] || ''}${token}` } });
  };
  return html`<div class="trigger-action-editor">
    <div class="trigger-action-editor-head"><strong>${index + 1} · ${action.type === 'spawn' ? '⚡ Spawn agent' : '✉ Message'}</strong>
      <${Select} size="sm" value=${action.type} onChange=${(event) => update(emptyAction(event.currentTarget.value, ruleSource, scope))}>
        <option value="spawn">spawn agent</option><option value="message">message</option>
      <//><${Button} size="sm" variant="ghost danger" onClick=${remove}>×<//></div>
    ${action.type === 'spawn' ? html`<${Fragment}>
      <${SpawnActionFields} fieldPrefix=${`trigger-action-${index}`} placeholderTokens=${placeholders}
        profileOptions=${profileOptions}
        instructionPlaceholder=${usageSource ? 'Look who stopped at the limit and get them going again.' : 'Review {{pr.url}} and report significant findings.'}
        value=${{
          profile: action.spawn?.profile || '', roles: action.spawn?.roles || [],
          nameTemplate: action.spawn?.name_template || '',
          instructionTemplate: action.spawn?.instruction_template || '',
          workerDeadlineSeconds: action.spawn?.worker_deadline_seconds || 0,
        }} onChange=${(spawn) => update({ ...action, spawn: {
          ...action.spawn, profile: spawn.profile, roles: spawn.roles,
          name_template: spawn.nameTemplate, instruction_template: spawn.instructionTemplate,
          worker_deadline_seconds: spawn.workerDeadlineSeconds,
        } })} />
      <div class="trigger-action-fields">
      <label>Max live workers<input name="jobs-triggers-input" type="number" min="1" value=${action.spawn?.max_live_workers || 1}
        onInput=${(event) => update({ ...action, spawn: { ...action.spawn, max_live_workers: Number(event.currentTarget.value) } })} /></label>
      </div>
    </${Fragment}>` : html`<div class="trigger-action-fields">
      <label>Target<${Select} size="sm" value=${action.message?.target || (stateSource ? 'agent' : 'pr.author_agent')}
        onChange=${(event) => update({ ...action, message: { ...action.message, target: event.currentTarget.value } })}>
        ${usageSource ? html`<option value="agent">one agent</option>` : stateSource
          ? html`<option value="agent">selected fact agent</option>`
          : html`<option value="pr.author_agent">PR author agent</option>`}
        <option value="group">${usageSource ? 'everybody online in the group' : 'event group'}</option><//></label>
      ${usageSource && action.message?.target === 'agent' && html`<label>Agent<${AgentCombobox} id=${`trigger-action-${index}-agent`} short agents=${agents}
        value=${action.message?.agent || ''} ariaLabel="Agent to message" onChange=${(agent) => update({ ...action, message: { ...action.message, agent } })} /></label>`}
      <${MessageSource} id=${`trigger-action-${index}-wheel`} source=${source} wheelId=${action.message?.wheel_id || ''}
        wheelName=${action.message?.wheel_name || ''} loadWheels=${loadWheels} onEditWheel=${onEditWheel}
        onChange=${({ source: next, wheelId }) => update({ ...action, message: { ...action.message, _source: next, wheel_id: next === 'wheel' ? wheelId : '' } })} />
      <label>Subject template<input name="jobs-triggers-input" value=${action.message?.subject_template || ''}
        onInput=${(event) => update({ ...action, message: { ...action.message, subject_template: event.currentTarget.value } })} /></label>
      <label class="trigger-template-field">${fromWheel ? 'Prefix template (optional)' : 'Body template'}<textarea name="jobs-triggers-textarea" rows=${fromWheel ? 2 : 4} required=${!fromWheel} placeholder=${usageSource ? 'The {{usage.window}} limit has reset. Go on where you stopped.' : ''} value=${action.message?.body_template || ''}
        onInput=${(event) => update({ ...action, message: { ...action.message, body_template: event.currentTarget.value } })}></textarea>
        <${TemplatePlaceholderChips} tokens=${placeholders} onInsert=${(token) => insert('body_template', token)} /></label>
    </div>`}
  </div>`;
}

export function TriggerDialogRoot({ state, actions }) {
  const descriptor = state.triggerDialog.value;
  if (!descriptor) return null;
  return html`<${TriggerDialog} key=${descriptor.launchID} descriptor=${descriptor} state=${state} actions=${actions} />`;
}

function TriggerDialog({ descriptor, state, actions }) {
  const editing = descriptor.kind === 'edit';
  const [draft, setDraft] = useState(() => createDraft(descriptor.rule));
  const [step, setStep] = useState('when');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const snapshot = state.view.value.dashboard;
  const groups = (snapshot?.groups || []).filter((group) => !group.virtual).map((group) => group.name);
  const profileOptions = [...new Set((snapshot?.profiles || []).flatMap((profile) => [
    profile.name, ...(profile.aliases || []),
  ]).filter(Boolean))];
  const source = triggerSource(draft.source);
  const stateSource = isStateSource(draft.source);
  const usageSource = isUsageSource(draft.source);
  const agents = useMemo(() => (usageSource ? agentCandidates(snapshot, { includeOffline: true }) : []), [snapshot, usageSource]);
  const [windows, setWindows] = useState([]);
  useEffect(() => {
    if (!usageSource) return undefined;
    let live = true;
    // Without them the usual ones are offered.
    actions.loadUsageWindows?.().then((list) => { if (live) setWindows(list); }).catch(() => {});
    return () => { live = false; };
  }, [usageSource]);
  const harnesses = snapshot?.harnesses || [];
  const updateAction = (index, action) => setDraft((value) => ({ ...value, actions: value.actions.map((item, i) => i === index ? action : item) }));
  const removeAction = (index) => setDraft((value) => ({ ...value, actions: value.actions.filter((_, i) => i !== index) }));
  const whenValid = !!draft.source && (!stateSource || Number(draft.for_seconds) > 0);
  const whereValid = draft.scope === 'global' ? !needsGroup(draft) : !!draft.group;
  const thenValid = draft.actions.length > 0 && draftValid({ ...draft, name: draft.name || 'x', scope: 'global' });
  const save = async (event) => {
    event.preventDefault();
    if (!draftValid(draft) || !whereValid || busy) return;
    setBusy(true); setError('');
    try {
      await actions.saveTrigger({ editing, id: descriptor.rule?.id, payload: savedDraft(draft) });
      state.closeTriggerDialog();
    } catch (err) { setError(err.message || String(err)); }
    finally { setBusy(false); }
  };
  const changeSource = (nextSource) => setDraft((value) => {
    const nextIsState = isStateSource(nextSource);
    const wasState = isStateSource(value.source);
    const actions = value.actions.map((action) => {
      if (action.type !== 'message' || !action.message) return action;
      const { agent, agent_name: _name, ...message } = action.message;
      const { target } = message;
      if (isUsageSource(nextSource)) return target === 'group' ? action : { ...action, message: { ...message, target: 'agent', agent: agent || '' } };
      if (isUsageSource(value.source)) return target === 'group' ? action : { ...action, message: { ...message, target: nextIsState ? 'agent' : 'pr.author_agent' } };
      if (nextIsState && target === 'pr.author_agent') {
        return { ...action, message: { ...action.message, target: 'agent' } };
      }
      if (!nextIsState && target === 'agent') {
        return { ...action, message: { ...action.message, target: 'pr.author_agent' } };
      }
      return action;
    });
    return {
      ...value, source: nextSource, actions,
      ...(isUsageSource(nextSource) ? {} : { usage_window: '', usage_min_percent: 0 }),
      for_seconds: nextIsState ? (wasState ? value.for_seconds : (Number(value.for_seconds) || 300)) : 0,
    };
  });
  usePageMark('jobs-drawer', descriptor.drawer);
  return html`<${Dialog} id="trigger-modal" dialogClass="cron-create-modal trigger-modal" labelledby="trigger-modal-title"
    overlayClass=${descriptor.drawer ? 'jobs-drawer' : ''}
    onClose=${state.closeTriggerDialog} blocked=${busy} resizeKey=${descriptor.drawer ? '' : 'tclaude.dash.modalSize.trigger'}>
    <form onSubmit=${save}>
      <div class="trigger-modal-heading"><div><h3 id="trigger-modal-title">${editing ? `Edit trigger — ${descriptor.rule.name}` : 'New trigger'}</h3>
        <p class="muted">Build a bounded reaction from cause to scope to ordered actions.</p></div>
        <label class="trigger-enabled-label"><input name="jobs-triggers-input" type="checkbox" checked=${draft.enabled}
          onChange=${(event) => setDraft({ ...draft, enabled: event.currentTarget.checked })} /> enabled</label></div>
      <label class="trigger-name-field">Name<input name="jobs-triggers-input" autofocus required maxlength="80" value=${draft.name}
        onInput=${(event) => setDraft({ ...draft, name: event.currentTarget.value })} /></label>
      <${Step} name="WHEN" expanded=${step === 'when'} onToggle=${() => setStep(step === 'when' ? '' : 'when')}
        valid=${whenValid} summary=${usageSource ? `${source.summary} · ${usageSummary(draft)}` : stateSource
          ? `${source.summary} for ${secondsLabel(draft.for_seconds)} · then debounce ${secondsLabel(draft.debounce_seconds)} · cooldown ${secondsLabel(draft.cooldown_seconds)}`
          : `${source.summary} · ${draft.author_is_agent === true ? 'by an agent' : draft.author_is_agent === false ? 'by a human' : 'any author'} · ${draft.draft_filter === 'exclude' ? 'not a draft' : draft.draft_filter === 'only' ? 'draft only' : 'drafts included'} · debounce ${secondsLabel(draft.debounce_seconds)}`}>
        <div class="trigger-fields">
          <label>Source<${Select} size="sm" value=${draft.source} onChange=${(event) => changeSource(event.currentTarget.value)}>
            ${TRIGGER_SOURCES.map((entry) => html`<option key=${entry.value} value=${entry.value}>${entry.label} · ${entry.value}</option>`)}
          <//></label>
          ${usageSource ? html`<${Fragment}>
            <label>Limit<${Select} size="sm" value=${draft.usage_window} onChange=${(event) => setDraft({ ...draft, usage_window: event.currentTarget.value })}>
              <option value="">any limit</option>
              ${[...new Set([...USAGE_WINDOWS, ...windows, draft.usage_window])].filter(Boolean).map((spec) => html`<option key=${spec} value=${spec}>${limitLabel(spec)}</option>`)}<//></label>
            <label>Only if at least this much was used (%)<input name="trigger-usage-min" type="number" min="1" max="100" placeholder="optional" value=${draft.usage_min_percent || ''}
              onInput=${(event) => setDraft({ ...draft, usage_min_percent: Number(event.currentTarget.value) })} /></label>
            <label>Wait after the reset (seconds)<input name="jobs-triggers-input" type="number" min="0" value=${draft.debounce_seconds} onInput=${(event) => setDraft({ ...draft, debounce_seconds: Number(event.currentTarget.value) })} /></label>
          </${Fragment}>` : stateSource ? html`<label>Sustained for (seconds)<input name="jobs-triggers-input" type="number" min="1" required value=${draft.for_seconds}
            onInput=${(event) => setDraft({ ...draft, for_seconds: Number(event.currentTarget.value) })} /></label>` : html`<${Fragment}>
            <label>Author<${Select} size="sm" value=${String(draft.author_is_agent)} onChange=${(event) => setDraft({ ...draft, author_is_agent: event.currentTarget.value === 'null' ? null : event.currentTarget.value === 'true' })}>
              <option value="true">agent only</option><option value="false">human only</option><option value="null">any author</option><//></label>
            <label>Draft PRs<${Select} size="sm" value=${draft.draft_filter} onChange=${(event) => setDraft({ ...draft, draft_filter: event.currentTarget.value })}>
              <option value="exclude">exclude</option><option value="include">include</option><option value="only">only drafts</option><//></label>
            <label>Debounce (seconds)<input name="jobs-triggers-input" type="number" min="0" value=${draft.debounce_seconds} onInput=${(event) => setDraft({ ...draft, debounce_seconds: Number(event.currentTarget.value) })} /></label>
          </${Fragment}>`}
          ${stateSource && html`<label>Debounce after dwell (seconds)<input name="jobs-triggers-input" type="number" min="0" value=${draft.debounce_seconds}
            onInput=${(event) => setDraft({ ...draft, debounce_seconds: Number(event.currentTarget.value) })} /></label>`}
          <label>Cooldown (seconds)<input name="jobs-triggers-input" type="number" min="0" value=${draft.cooldown_seconds} onInput=${(event) => setDraft({ ...draft, cooldown_seconds: Number(event.currentTarget.value) })} /></label>
        </div>
        ${usageSource && html`<div class="trigger-dwell-timing-note">Without a percentage it fires at every reset, and the 5-hour limit resets several times a day. tclaude goes by the reset time that the harness reported last.</div>`}
        ${stateSource && html`<div class="trigger-dwell-timing-note">Sustained-for establishes continuous truth. Debounce then delays firing after the dwell matures; cooldown suppresses later firings.</div>`}
        <${HarnessCapabilityNotes} harnesses=${harnesses} source=${draft.source} />
      </${Step}>
      <${Step} name="WHERE" expanded=${step === 'where'} onToggle=${() => setStep(step === 'where' ? '' : 'where')}
        valid=${whereValid} summary=${draft.scope === 'global' ? (whereValid ? (usageSource ? 'no group' : 'global') : 'a group is required for what it does') : `group ${draft.group || 'required'}`}>
        <div class="trigger-fields trigger-scope-fields">
          <label class="trigger-scope-option"><input type="radio" name="trigger-scope" checked=${draft.scope === 'global'} onChange=${() => setDraft({ ...draft, scope: 'global', group: '' })} /> ${usageSource ? 'no group' : 'global'}</label>
          <label class="trigger-scope-option"><input type="radio" name="trigger-scope" checked=${draft.scope === 'group'} onChange=${() => setDraft({ ...draft, scope: 'group' })} /> group</label>
          ${draft.scope === 'group' && html`<label class="trigger-scope-group">Group<${GroupCombobox} id="trigger-scope-group" groups=${groups}
            value=${draft.group} noneLabel="pick a group…" onChange=${(key) => setDraft({ ...draft, group: key })} /></label>`}
        </div>
        ${usageSource && html`<div class="trigger-dwell-timing-note">A usage limit is the whole account's. Pick the group whose members get the message, or where the new agent starts. A message to one agent needs none.</div>`}
      </${Step}>
      <${Step} name="THEN" expanded=${step === 'then'} onToggle=${() => setStep(step === 'then' ? '' : 'then')}
        valid=${thenValid} summary=${draft.actions.length ? draft.actions.map((action) => actionSummary(withAgentName(action, agents))).join(' → ') : 'action required'}>
        <div class="trigger-actions-editor">${draft.actions.map((action, index) => html`<${ActionEditor} key=${index} action=${action} index=${index}
          update=${(next) => updateAction(index, next)} remove=${() => removeAction(index)} profileOptions=${profileOptions} ruleSource=${draft.source} scope=${draft.scope} agents=${agents} loadWheels=${actions.loadWheels}
          onEditWheel=${actions.openWheelEdit ? (wheel) => actions.openWheelEdit(wheel, { over: true }) : null} />`)}
          <div class="trigger-add-actions"><${Button} size="sm" onClick=${() => setDraft({ ...draft, actions: [...draft.actions, emptyAction('spawn')] })}>+ spawn action<//>
            <${Button} size="sm" onClick=${() => setDraft({ ...draft, actions: [...draft.actions, emptyAction('message', draft.source, draft.scope)] })}>+ message action<//></div>
          ${draft.actions.some((action) => action.type === 'spawn') && html`<div class="trigger-permission-warning" role="note">
            ⚠ This rule spawns agents. Firings are re-authorized as the owning principal; revoked or missing permissions are recorded as denied, not silently dropped.
          </div>`}
        </div>
      </${Step}>
      ${error && html`<div class="jobs-error ui-error-box" role="alert">${error}</div>`}
      <div class="modal-buttons"><${Button} onClick=${state.closeTriggerDialog} disabled=${busy}>Cancel</${Button}>
        <${Button} variant="primary" type="submit" disabled=${busy || !draftValid(draft) || !whereValid}>${busy ? 'Saving…' : editing ? 'Save trigger' : 'Create trigger'}</${Button}></div>
    </form>
  </${Dialog}>`;
}

export { actionSummary, scopeSummary, triggerSource, triggerState, whenSummary };
