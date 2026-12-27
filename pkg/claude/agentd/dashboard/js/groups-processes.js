// groups-processes.js -- the Groups tab's Processes perspective (mocks G3,
// P2/P3): the very same groups tree as the Agents perspective (groups-list.js
// renders it), with each group's member details swapped for its runs as graph
// cards, agents shown as avatars on the nodes they perform and a busy/idle
// avatar strip. GroupsProcessesFocus frames the tree (filter toolbar, load
// states, the single-run focus) and hands the tree what it needs through
// ProcessesPerspective; the tree asks for it with useProcessesPerspective and
// renders GroupProcessBody / UngroupedProcessBody / GroupRunCounts. Data comes
// from the process context read model (process-context.js) and renders
// through the shared process UI kit (process-kit.js).

import { createContext, h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Face } from './faces.js';
import {
  ProcessFailure, ProcessMiniGraph, ProcessRunBadge, ProcessScopeChip, ProcessStateChip, ProcessTemplateVersion, runName, runState, runStateLabel,
} from './process-kit.js';
import {
  DEFAULT_RUN_FILTER, RUN_KINDS, RUN_KIND_LABELS, busyPerformers, formatRunDuration, groupContextEntry, groupRunsFor,
  normalizeRunFilter, processContext, processRunApi, runDetailApi, runFilterHas, runFilterKinds, runNeedsYou,
  tellRunWarnings, unauthorizedProfiles, withPerformerNames,
} from './process-context.js';
import { TemplateCombobox, namedItems } from './registry-picker.js';
import { GroupsProcessesPlaceholder } from './groups-focus.js';
import { GroupsRunFocus, memberName } from './groups-run-focus.js';
import { WorkflowImportButton } from './process-workflow-share.js';
import {
  ProcessGraphRow, agentRunIndex, enabled, groupProcessCounts,
} from './groups-process-indicators.js';
import { StepListEditor, UNTITLED_PROCESS, createdEditView, defaultNotify } from './groups-quickstart.js';
import { DraftStartWarning, ScribeDraft, draftWithScribe, leaveScribeDraft, noteDraftOpened, restorableScribeDraft, scribeStartWarning } from './groups-scribe-draft.js';
import { processScribeSessions } from './process-scribe.js';
import { blankStepList, stepListToView, viewToStepList } from './process-step-list.js';
import { shellConfirm } from './shell-state.js';
import { SavedProcesses } from './groups-saved-processes.js';
import { AddResource, GroupResources, PeerGroupResources, groupShellsOf } from './groups-resources.js';
import { dashboardState } from './snapshot-store.js';
import { MiniGraphEditor } from './groups-mini-editor.js';
import { groupRoster } from './process-quickstart.js';
import { takeProcessStart } from './process-start-handoff.js';
import { taskLink } from './cross-links.js';
import { Disclosure } from './disclosure.js';
import { fusedSectionOpen, fusedSectionsRevision, setFusedSectionOpen } from './groups-fused-sections.js';
import { FusedLinks } from './groups-fused-links.js';
import { useProcessScope } from './groups-process-scope.js';
import { Button } from './ui-components.js';
import { AgentCombobox } from './agent-picker.js';

const html = htm.bind(h);

// filterLabel names the ticked kinds for the empty notes ("running or
// planned"); '' when every kind is ticked.
function filterLabel(filter, wizard) {
  const kinds = runFilterKinds(filter);
  if (kinds.length === RUN_KINDS.length) return '';
  return kinds.map((kind) => RUN_KIND_LABELS[kind][wizard ? 1 : 0].toLowerCase()).join(' or ');
}

function memberKey(member) {
  return member?.agent_id || member?.conv_id || '';
}

function memberInitial(member) {
  return [...String(memberName(member) || '?')][0].toUpperCase();
}

// StartRunForm starts a run in the group, or for one of its agents (the
// switch at its head, `initialScope` first): pick a template, fill its params,
// and explicitly authorize the program profiles it runs under (never
// pre-ticked: authorizing host program execution is the human's call), then
// POST it with the group pre-filled. Refusals show inline; a refusal naming
// unauthorized profiles (a referenced template's) adds them to the list. The
// created run appears on the next context refresh. While a scribe is at work on
// the template it asks first, as the ▶ strip does.
// `own` are the group's own processes ({id, name}), which the library lists
// only once published: a new one is run from here too.
function StartRunForm({ group, api, source, onClose, wizard, initialTemplateId = '', initialScope = 'group', members = [], own = [], scribes = [], onOpenTemplate = null, task = null }) {
  // An agent-scoped run: the operator picks which member the run is bound
  // to, and its steps run as that agent's work.
  const [scope, setScope] = useState(initialScope === 'agent' ? 'agent' : 'group');
  // A run for a board task (tk_8aa88514): the server fills its task and
  // task_ref params, so the form does not ask for them.
  const agentScoped = scope === 'agent';
  const [agent, setAgent] = useState(() => memberKey(members.find((member) => member.agent_id)));
  const [templates, setTemplates] = useState(null);
  const [templateId, setTemplateId] = useState('');
  const [needs, setNeeds] = useState({ params: [], programProfiles: [] });
  const [values, setValues] = useState({});
  const [authorized, setAuthorized] = useState(() => new Set());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // Set while Start asks about a scribe's unreviewed work; see scribeStartWarning.
  const [draftWarning, setDraftWarning] = useState(null);
  useEffect(() => {
    let live = true;
    api.listTemplates().then((library) => {
      if (!live) return;
      const listed = new Set(library.map((row) => row.id));
      const rows = [...own.filter((row) => row.id && !listed.has(row.id)), ...library];
      setTemplates(rows);
      setTemplateId(rows.some((row) => row.id === initialTemplateId) ? initialTemplateId : rows[0]?.id || '');
    }).catch((cause) => { if (live) { setTemplates([]); setError(cause.message); } });
    return () => { live = false; };
  }, [api]);
  useEffect(() => {
    let live = true;
    setNeeds({ params: [], programProfiles: [] });
    setValues({});
    setAuthorized(new Set());
    setError('');
    setDraftWarning(null);
    if (!templateId || typeof api.templateRequirements !== 'function') return () => { live = false; };
    api.templateRequirements(templateId).then((found) => {
      if (!live) return;
      const params = (found.params || []).filter((param) => !task || (param.name !== 'task' && param.name !== 'task_ref'));
      // The server binds only what is sent (root params get no default
      // fill), so a default starts out as the field's value.
      setValues((current) => ({
        ...Object.fromEntries(params.filter((param) => param.hasDefault).map((param) => [param.name, param.default])),
        ...current,
      }));
      // Merge, so profiles a refusal already named survive a slow fetch.
      setNeeds((current) => ({
        params,
        programProfiles: [...new Set([...current.programProfiles, ...(found.programProfiles || [])])].sort(),
      }));
    }).catch(() => { /* the start refusal will say what is missing */ });
    return () => { live = false; };
  }, [api, templateId]);
  const missing = needs.params.filter((param) => param.required && !String(values[param.name] ?? '').trim());
  const act = async (work) => {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      await work();
    } catch (cause) {
      const named = unauthorizedProfiles(cause.message);
      if (named.length) {
        setNeeds((current) => ({ ...current, programProfiles: [...new Set([...current.programProfiles, ...named])].sort() }));
      }
      setError(cause.message);
    } finally {
      setBusy(false);
    }
  };
  const begin = async (expectedRef = '') => {
    const scope = agentScoped ? { agent } : { group: group.name };
    const run = await api.startGroupRun({
      templateId, ...scope, params: values, authorizeProgramProfiles: [...authorized], ...(expectedRef ? { expectedRef } : {}),
      ...(task ? { task: task.id } : {}),
    });
    tellRunWarnings(run, defaultNotify);
    onClose();
    void source.refresh();
  };
  const start = (event) => {
    event.preventDefault();
    if (!templateId || busy || draftWarning || missing.length || (agentScoped && !agent)) return;
    void act(async () => {
      const warning = await scribeStartWarning(api, scribes, templateId);
      if (warning) setDraftWarning(warning);
      else await begin();
    });
  };
  // Pinned to the version the question was about: a save since then asks again
  // instead of running what nobody was asked about.
  const startAnyway = () => act(async () => {
    try {
      await begin(draftWarning.ref);
    } catch (cause) {
      if (cause.body?.code !== 'process_run_template_moved') throw cause;
      const warning = await scribeStartWarning(api, scribes, templateId);
      setDraftWarning(warning);
      if (!warning) setError('It changed since you were asked. Press start to run the current version.');
    }
  });
  const openDraft = () => act(async () => {
    const chosen = templates.find((template) => template.id === templateId);
    // An agent-scoped start stays one from the editor it opens.
    const bound = agentScoped ? agents.find((member) => member.agent_id === agent) : null;
    await onOpenTemplate({
      templateId, name: chosen?.name || templateId,
      ...(bound ? { runAgent: { id: bound.agent_id, name: memberName(bound) } } : {}),
    });
  });
  const toggleProfile = (profile, on) => setAuthorized((current) => {
    const next = new Set(current);
    if (on) next.add(profile);
    else next.delete(profile);
    return next;
  });
  const label = agentScoped
    ? (wizard ? `Begin a rite for one hero of ${group.name}` : `Start a process for one agent in ${group.name}`)
    : (wizard ? `Begin a rite for ${group.name}` : `Start a process in ${group.name}`);
  const agents = members.filter((member) => member.agent_id);
  const scopeButton = (value, text, title) => html`<button data-ui-exempt type="button" class=${scope === value ? 'on' : ''} aria-pressed=${scope === value ? 'true' : 'false'}
    data-start-scope-pick=${value} disabled=${busy} title=${title} onClick=${() => setScope(value)}>${text}</button>`;
  return html`<form class="gp-start-form" aria-label=${label} data-start-scope=${scope} onSubmit=${start}
    onKeyDown=${(event) => { if (event.key === 'Escape' && !busy) { event.stopPropagation(); onClose(); } }}>
    ${task && html`<span class="gp-start-note gp-start-task" data-start-task=${task.id} title=${task.id}>◈ for task: <b>${task.title || task.id}</b></span>`}
    <span class="gm-toggle gp-start-scope" role="group" aria-label=${wizard ? 'Who it is for' : 'Run it for'}>
      ${scopeButton('group', `⌂ ${wizard ? 'the party' : group.name}`, wizard ? `Begin it for ${group.name}` : `Run it in ${group.name}: each step picks who does it`)}
      ${scopeButton('agent', `◉ ${wizard ? 'one hero' : 'one agent'}`, wizard ? 'Every step is one hero\'s labour' : 'Every agent step runs as the one agent you pick')}
    </span>
    ${agentScoped
    ? html`${agents.length
        ? html`<${AgentCombobox} attrs=${{ 'data-start-agent': '' }} ariaLabel="Agent" value=${agent} disabled=${busy} agents=${agents} group=${group.name}
          placeholder=${wizard ? 'Type to find a hero…' : 'Type to find an agent…'} onChange=${setAgent} />`
        : html`<span class="gp-start-note">${wizard ? 'No hero here can bear a rite.' : 'No agent in this group to run it.'}</span>`}`
    : null}
    ${templates === null
    ? html`<span class="gp-start-note">Loading templates…</span>`
    : templates.length === 0 && !error
      ? html`<span class="gp-start-note">${wizard ? 'No rites written yet.' : 'No saved processes yet.'}</span>`
      : html`<${TemplateCombobox} className="gp-start-template" ariaLabel="Template" value=${templateId} disabled=${busy}
        placeholder=${wizard ? 'Type to find a rite…' : 'Type to find a process…'} emptyHint=${wizard ? 'No rites.' : 'No processes.'}
        items=${namedItems(templates.map((template) => ({ name: template.id, label: template.name, descr: template.description })))}
        onChange=${setTemplateId} />`}
    <${Button} size="sm" variant="primary" type="submit" disabled=${busy || !!draftWarning || !templateId || missing.length > 0 || (agentScoped && !agent)}
      title=${missing.length ? `Fill ${missing.map((param) => param.name).join(', ')} first` : ''}>${busy ? 'starting…' : 'start'}<//>
    <${Button} size="sm" disabled=${busy} onClick=${onClose}>cancel<//>
    ${draftWarning && html`<${DraftStartWarning} warning=${draftWarning} busy=${busy} openDisabled=${!onOpenTemplate} onOpen=${openDraft} onStartAnyway=${startAnyway} />`}
    ${needs.params.length > 0 && html`<div class="gp-start-params" role="group" aria-label="Parameters">
      ${needs.params.map((param) => html`<label key=${param.name} class="gp-start-param" title=${param.description}>
        <span>${param.name}${param.required ? html`<b aria-label="required"> *</b>` : ''}</span>
        <input name="groups-processes-input" type=${param.type === 'number' ? 'number' : 'text'} data-start-param=${param.name} disabled=${busy}
          placeholder=${param.default || param.type} value=${values[param.name] ?? ''}
          onInput=${(event) => { const value = event.currentTarget.value; setValues((current) => ({ ...current, [param.name]: value })); }} />
      </label>`)}
    </div>`}
    ${needs.programProfiles.length > 0 && html`<div class="gp-start-profiles" role="group" aria-label="Program authorization">
      <span class="gp-start-note">${wizard ? 'This rite runs host programs as:' : 'This process runs host programs under:'}</span>
      ${needs.programProfiles.map((profile) => html`<label key=${profile || '(default)'} class="gp-start-profile">
        <input name="groups-processes-input" type="checkbox" data-start-profile=${profile} disabled=${busy} checked=${authorized.has(profile)}
          onChange=${(event) => toggleProfile(profile, event.currentTarget.checked)} />
        authorize <code>${profile || '(default profile)'}</code>
      </label>`)}
    </div>`}
    ${error && html`<span class="gp-start-error ui-error" role="alert">${error}</span>`}
  </form>`;
}

// memberAvailability says what a member could do with a process step right
// now: performing one already ('process'), busy on other work ('working'),
// waiting on the human ('waiting'), free to start at once ('idle'), or
// powered off ('offline'). Process work comes first: it is what this
// perspective is about. Other states read the same agent status the Agents
// perspective's state pill shows.
// processRan says whether a group's process has run: a saved one as the
// context says, a draft not listed yet (just made) never has.
function processRan(saved, process) {
  return !!saved.find((entry) => entry.templateId === process?.templateId)?.ran;
}

export function memberAvailability(member, busy) {
  if (busy.has(memberKey(member))) return 'process';
  if (!member?.online) return 'offline';
  const state = member.state || {};
  if (state.recovery_status && state.recovery_status !== 'recovered') return 'working';
  const status = state.status || '';
  if (status === 'awaiting_input' || status === 'awaiting_permission') return 'waiting';
  return status === '' || status === 'idle' ? 'idle' : 'working';
}

const AVAILABILITY = [
  // [state, strip text, wizard strip text, avatar tooltip]
  ['process', 'in processes', 'bound to rites', 'performing a process step'],
  ['working', 'working', 'at other labours', 'working on other tasks (not in a process)'],
  ['waiting', 'waiting on you', 'awaiting your word', 'waiting on you: a question or permission prompt'],
  ['idle', 'idle', 'at rest', 'idle: can take a step now'],
  ['offline', 'offline', 'slumbering', 'offline'],
];

function GroupAvatarStrip({ members, busy, wizard }) {
  if (!members.length) return null;
  const states = members.map((member) => memberAvailability(member, busy));
  const count = (state) => states.filter((value) => value === state).length;
  // Idle is the number that matters (who can start a step now), so it always
  // shows; the other states only when some member is in them.
  const parts = AVAILABILITY.filter(([state]) => state === 'idle' || count(state) > 0)
    .map(([state, plain, rite]) => `${count(state)} ${wizard ? rite : plain}`);
  // One icon per state in use, not one per member: a big group's row of
  // overlapping ringed avatars was unreadable. The count sits bottom-right
  // like the UI's other counters; the tooltip names the members.
  return html`<span class="gp-avatar-strip">
    <span class="gp-avatar-states">${AVAILABILITY.filter(([state]) => count(state) > 0).map(([state, , , tip]) => {
      const names = members.filter((_, i) => states[i] === state).map(memberName);
      return html`<span key=${state} class=${`gp-member is-${state}${state === 'process' ? ' busy' : ''}`}
        data-availability=${state} title=${`${names.length} ${tip} — ${names.join(', ')}`}>
        <svg class="gp-member-glyph" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="5.2" r="3" /><path d="M2.4 14.6c0-3.4 2.5-5.6 5.6-5.6s5.6 2.2 5.6 5.6z" /></svg>
        ${names.length > 1 && html`<span class="gp-member-count ui-badge-corner">${names.length}</span>`}
      </span>`;
    })}</span>
    <span class="gp-strip-text">${parts.join(' · ')}</span>
  </span>`;
}

function RunCard({ run, entry, nameOf, wizard, onOpen, group = null }) {
  const named = withPerformerNames(run, nameOf);
  const state = runState(named);
  const terminal = state === 'done' || state === 'failed';
  const duration = formatRunDuration(named.startedAt, terminal && named.updatedAt ? Date.parse(named.updatedAt) : Date.now());
  const template = named.templateRef || named.templateId || '';
  const owner = named.scope?.owner ? nameOf(named.scope.owner) || named.scope.owner : '';
  return html`<article class="gp-card ui-card" data-process-run-card=${named.runId}>
    <div class="gp-card-head">
      <span class="gp-card-name">${runName(named)}</span>
      <${ProcessStateChip} state=${state} label=${`${runStateLabel(named)}${duration ? ` · ${duration}` : ''}`} />
      <${ProcessScopeChip} scope=${named.scope?.kind === 'agent' && nameOf(named.scope.agentId) ? { kind: 'agent', name: nameOf(named.scope.agentId) } : named.scope} wizard=${wizard} />
      ${named.scope?.task && html`<span class="pk-chip ui-tag gp-card-task" data-process-run-task=${named.scope.task}>◈ for task:${' '}<a class="tk-link" href="#" ...${taskLink({ shown: group?.name || named.scope?.group || '', group: named.scope?.group || group?.name || '', node: group?.fleet_node?.id || '', taskId: named.scope.task, title: named.scope.taskTitle })}>${named.scope.taskTitle || named.scope.task}</a></span>`}
      ${(template || owner) && html`<span class="gp-card-meta">${template && html`<${ProcessTemplateVersion} run=${named} wizard=${wizard} />`}${template && owner && ' · '}${owner && html`owner <b>${owner}</b>`}</span>`}
      <span class="gp-spacer"></span>
      ${named.concerns > 0 && html`<span class="pk-chip ui-tag pov-count" data-run-concerns=${named.concerns}
        title=${named.concernsForYou ? 'A concern about this run waits on your decision: open the run' : 'A concern about this run is with its overseer'}>⚑ ${named.concerns}${named.concernsForYou ? ' for you' : ''}</span>`}
      ${runNeedsYou(named, entry) && html`<span class="pk-chip ui-tag pk-state-waiting gp-needs-you">👤 ${wizard ? 'awaits your word' : 'waiting on you'}</span>`}
      <button data-ui-exempt type="button" class="gp-open" data-process-open=${named.runId} onClick=${() => onOpen(named.runId)}
        title=${wizard ? `Gaze into ${runName(named)}` : `Open ${runName(named)}: live graph, node inspector and performers`}>${wizard ? 'gaze ›' : 'open ›'}</button>
    </div>
    <${ProcessFailure} run=${named} />
    <div class="gp-card-body"><${ProcessMiniGraph} run=${named} wizard=${wizard} /></div>
    ${named.truncated && html`<div class="gp-card-note">Graph truncated: open the run for every node.</div>`}
  </article>`;
}

function PlannedRow({ item, wizard }) {
  const when = item.nextAt ? new Date(item.nextAt) : null;
  const at = when && !Number.isNaN(when.getTime())
    ? when.toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '';
  return html`<span class="pk-chip ui-tag gp-planned" data-process-planned=${item.id}>
    ${item.source === 'trigger' ? '⚡' : '⏲'} ${item.name || item.templateRef || item.templateId || item.id}${at && ` · ${at}`}
    <span class="gp-planned-source">${wizard ? (item.source === 'trigger' ? 'omen' : 'drumbeat') : (item.source || 'scheduled')}</span>
  </span>`;
}

// memberRunEntries lists the agent-scoped runs of the given members, one
// entry per run (the first member it lists wins), skipping runs already shown
// as cards. The context indexes only live agent-scoped runs, so only the
// filters that show live runs list them.
function memberRunEntries(context, members, filter, shown = new Set()) {
  if (!runFilterHas(filter, 'running')) return [];
  const index = agentRunIndex(context);
  const seen = new Set(shown);
  const out = [];
  for (const member of members) {
    for (const entry of index.get(member?.agent_id) || []) {
      if (seen.has(entry.runId)) continue;
      seen.add(entry.runId);
      out.push({ ...entry, member });
    }
  }
  return out;
}

// MemberRuns is the slim line of agent-scoped runs under a group's cards
// (and the whole body of Ungrouped): the performer's avatar and a run badge
// that opens the single-run focus.
function MemberRuns({ entries, label, onOpen }) {
  if (!entries.length) return null;
  return html`<div class="gp-member-runs" data-process-member-runs>
    <span class="gp-member-runs-label">${label}</span>
    ${entries.map((entry) => html`<span key=${entry.runId} class="gp-member-run" data-process-member-run=${entry.runId}>
      <${Face} id=${entry.member?.agent_id} class="pk-avatar" title=${memberName(entry.member)}>${memberInitial(entry.member)}<//>
      <${ProcessRunBadge} run=${entry.run} nodeId=${entry.nodeId} onOpen=${() => onOpen(entry.runId)} />
    </span>`)}
  </div>`;
}

// liveGroupRuns are the runs pause all / resume all act on: the group's own
// live runs and its members' agent-scoped runs, whatever the run filter
// shows, so the result never depends on what happens to be visible.
export function liveGroupRuns(context, entry, members) {
  const own = groupRunsFor(context, entry, 'running').runs;
  const seen = new Set(own.map((run) => run.runId));
  const agentRuns = memberRunEntries(context, members, 'running', seen).map((item) => item.run);
  return [...own, ...agentRuns].filter((run) => !['done', 'failed'].includes(runState(run)));
}

function plural(n, word) {
  return `${n} ${word}${n === 1 ? '' : 'es'}`;
}

// RunControls is the Processes perspective's version of the Agents row
// (spawn agent, power on, shutdown), in the same places: ＋ (`add`, a
// process for the group or one agent, and in Both a drawing board, page or shell),
// resume every paused run, pause every running one. Pause stands in for shutdown because
// it is reversible: work in flight finishes, nothing new is dispatched until
// resume. Ending runs (cancel) is deliberately not one click away. Pause and
// resume wear ⏸/⏵ rather than the agent row's 🛑/🟢, so in Both, where the
// two rows sit side by side, "pause every run" never reads as "shut down
// every agent".
// RunGlyph draws pause and resume as SVG: the ⏸/⏵ characters render at
// very different sizes across fonts.
function RunGlyph({ kind }) {
  return html`<svg class="gp-run-glyph" viewBox="0 0 12 12" aria-hidden="true" data-run-glyph=${kind}>${kind === 'pause'
    ? html`<rect x="2.5" y="2" width="2.6" height="8" rx=".6" /><rect x="6.9" y="2" width="2.6" height="8" rx=".6" />`
    : html`<path d="M3.2 1.8v8.4c0 .5.5.8.9.5l6.2-4.2c.4-.3.4-.8 0-1L4.1 1.3c-.4-.3-.9 0-.9.5z" />`}</svg>`;
}

function RunControls({ group, runs, agentIds, runApi, source, notify, add, inline = false }) {
  const [busy, setBusy] = useState('');
  const pausable = runs.filter((run) => !run.paused);
  const resumable = runs.filter((run) => run.paused);
  const bulk = async (kind, shown) => {
    if (busy || !shown.length) return;
    setBusy(kind);
    try {
      // The cards show a capped list; act on every live run the group and
      // its members have, read fresh.
      let targets = shown;
      if (typeof runApi.listLiveRuns === 'function') {
        const all = await runApi.listLiveRuns([{ group: group.name }, ...agentIds.map((agent) => ({ agent }))]);
        targets = all.filter((run) => (kind === 'pause' ? !run.paused : !!run.paused));
      }
      const results = await Promise.allSettled(targets.map((run) => Promise.resolve().then(() => runApi[kind](run.runId))));
      const failed = results.map((result, i) => [result, targets[i]]).filter(([result]) => result.status === 'rejected');
      if (failed.length) {
        const [result, run] = failed[0];
        (notify || defaultNotify)(`Could not ${kind} ${failed.length} of ${plural(targets.length, 'process')}: ${runName(run) || run.runId}: ${result.reason?.message || result.reason}`, true);
      }
    } catch (cause) {
      (notify || defaultNotify)(`Could not ${kind} the group's processes: ${cause?.message || cause}`, true);
    } finally {
      setBusy('');
      void source.refresh();
    }
  };
  const shared = { 'data-group': group.name };
  // Inline is Both's half-row beside the agent controls; otherwise the row.
  return html`<${inline ? 'span' : 'div'} class=${inline ? 'gp-run-controls gf-run-controls' : 'group-header-actions gp-run-controls'}>
    ${add}
    <span class="group-actions">
      <${Button} size="sm" ...${shared} data-process-resume-all=${group.name} disabled=${!!busy || !resumable.length}
        onClick=${() => bulk('resume', resumable)} aria-label="Resume every paused process in this group"
        title=${resumable.length ? `Resume ${plural(resumable.length, 'paused process')}: what waited is planned again` : 'No paused processes in this group'}><${RunGlyph} kind="resume" /><//>
      <${Button} size="sm" class="warn" ...${shared} data-process-pause-all=${group.name} disabled=${!!busy || !pausable.length}
        onClick=${() => bulk('pause', pausable)} aria-label="Pause every running process in this group"
        title=${pausable.length ? `Pause ${plural(pausable.length, 'running process')}: steps in flight finish, nothing new starts until you resume. Nothing is cancelled.` : 'No running processes to pause in this group'}><${RunGlyph} kind="pause" /><//>
    </span>
  <//>`;
}

// GroupRuns is a group's runs. In Both (`fused`) it also lays out the rest of
// the group body around them, since its start and edit state drive both the
// process controls and the sections they show in: the Agents and Resources
// sections, each with its own controls on its header line, then `fused.after`
// (the Task board), then the Automations section (`fused.automations`), which
// holds the processes beside the group's cron jobs, standing orders and
// triggers, and whose ＋ makes any of them.
function GroupRuns({ group, roster, context, filter, wizard, api, runApi = runDetailApi, source, onFocusRun, notify, fused = null, confirm = shellConfirm, scribes = [] }) {
  const [starting, setStarting] = useState(false);
  // quick is the inline editor open in the group: null, {list, saved} (the
  // step list of one of the group's saved processes), {mode: 'graph', view,
  // process} (the inline graph of one), or {mode: 'scribe', draft} (a
  // scribe's draft in the works). Both editors carry `process` and `stored`
  // (the view it was opened at), so ☰ Steps / ◈ Graph switch over the same
  // draft, and `draft` when it is a new process that autosaves (New process).
  const [quick, setQuick] = useState(null);
  // The ＋ menu, held here: a click on a folded section line opens the
  // section, which moves the button to the title row (a new instance).
  const [adding, setAdding] = useState(false);
  // The importer sits beside the body: importing pins a process to the group,
  // which re-renders it, and a review in progress stays open.
  const importerRef = useRef(null);
  const [droppedPwf, setDroppedPwf] = useState(null);
  const [pwfOver, setPwfOver] = useState(false);
  const pickPwf = () => importerRef.current?.querySelector('[data-pwf-file]')?.click();
  const fileDrag = (event) => [...(event.dataTransfer?.types || [])].includes('Files');
  // Only a .pwf is taken: any other file falls through to the page's own drop
  // (a .paf), and one dropped on the importer's own dialog changes nothing.
  const pwfDrop = {
    onDragOver: (event) => { if (!fileDrag(event)) return; event.preventDefault(); setPwfOver(true); },
    onDragLeave: (event) => { if (!event.currentTarget.contains(event.relatedTarget)) setPwfOver(false); },
    onDrop: (event) => {
      setPwfOver(false);
      if (!fileDrag(event) || event.target.closest?.('.modal-overlay, [role="dialog"]')) return;
      const file = [...(event.dataTransfer.files || [])].find((f) => /\.pwf$/i.test(f.name));
      if (!file) return;
      event.preventDefault();
      setDroppedPwf(file);
    },
  };
  // A request from elsewhere: "Start in <group>" (the dock's library) opens
  // the start form on its template, New process (the palette) makes a draft
  // here, and ← Back inline (the full editor) opens a template here.
  useEffect(() => {
    const take = () => {
      const request = takeProcessStart(group.name);
      if (!request) return;
      if (request.create) { void newProcess(); return; }
      if (request.edit) { void editInline(request.templateId); return; }
      setQuick(null);
      const task = request.task || null;
      setStarting(request.templateId ? { templateId: request.templateId, scope: 'group', task } : { scope: 'group', task });
    };
    take();
    document.addEventListener('tclaude:process-start', take);
    return () => document.removeEventListener('tclaude:process-start', take);
  }, [group.name]);
  const entry = groupContextEntry(context, group);
  const { runs, planned } = groupRunsFor(context, entry, filter);
  // The roster is the group's full membership: the Groups search narrows
  // which groups show, never who is busy or how performers are named.
  const members = ((roster || group).members || []).filter((member) => memberKey(member));
  const names = new Map(members.map((member) => [memberKey(member), memberName(member)]));
  const nameOf = (ref) => names.get(ref) || '';
  const busy = busyPerformers(groupRunsFor(context, entry, 'running').runs);
  const memberRuns = memberRunEntries(context, members, filter, new Set(runs.map((run) => run.runId)));
  const label = filterLabel(filter, wizard);
  const open = (runId) => onFocusRun({ group: group.name, runId });
  const savedProcesses = entry?.processes || [];
  // A group with no runs at all, in any state, and no saved processes offers
  // New process where they would be.
  const everything = groupRunsFor(context, entry, 'all');
  const fresh = !everything.runs.length && !everything.planned.length && !savedProcesses.length
    && !memberRunEntries(context, members, 'all').length;
  const editing = !!quick;
  const people = groupRoster({ members }, busy);
  const say = notify || defaultNotify;
  // Closing what is open on a process that is gone (tk_1396c48d):
  //  - the operator removes it here (the bin, Remove): close at once;
  //  - it leaves the group's live list otherwise (another tab, node, the
  //    CLI): read its head, and close only when it was deleted (404). One
  //    unpinned or moved elsewhere still exists and stays open with its
  //    edits, and a read that briefly lost the list does not close anything;
  //  - the inline editor's own read or save finds it deleted (onGone).
  // A deleted one is never discarded as an untouched draft on its way out.
  const openId = quick?.process?.templateId || quick?.saved?.templateId || '';
  const startId = starting?.templateId || '';
  const goneIds = useRef(new Set());
  const closeOn = (templateId) => {
    setQuick((current) => ((current?.process?.templateId || current?.saved?.templateId) === templateId ? null : current));
    setStarting((current) => (current && current.templateId === templateId ? false : current));
  };
  const templateGone = (templateId, name) => {
    goneIds.current.add(templateId);
    closeOn(templateId);
    say(`${name || templateId} was deleted; its editor closed`);
  };
  const seenListed = useRef(new Map());
  const listedKey = entry ? savedProcesses.map((saved) => `${saved.templateId}\t${saved.name}`).join('\n') : null;
  useEffect(() => {
    if (listedKey === null) return;
    const listed = new Map(savedProcesses.map((saved) => [saved.templateId, saved.name || saved.templateId]));
    for (const id of new Set([openId, startId])) {
      if (!id || listed.has(id) || !seenListed.current.has(id)) continue;
      const name = seenListed.current.get(id);
      if (typeof api.getTemplateHead !== 'function') continue;
      api.getTemplateHead(id).then(() => {}, (cause) => { if (cause?.status === 404) templateGone(id, name); });
    }
    seenListed.current = new Map([openId, startId].filter((id) => id && listed.has(id)).map((id) => [id, listed.get(id)]));
  }, [listedKey, openId, startId]);

  // New process stores an untitled draft of the group's (pinned, not in the
  // library) and opens it here as a graph: one click from ＋, no name asked.
  // A second click while it is stored makes nothing more.
  const creating = useRef(false);
  async function newProcess() {
    if (creating.current) return;
    creating.current = true;
    try {
      // start → end, with the first step to go between them.
      const view = stepListToView(blankStepList(UNTITLED_PROCESS));
      const body = await api.createTemplate(view, { listed: false, pinGroup: group.name });
      const templateId = String(body?.id || '');
      if (!templateId) throw new Error('the template was not created');
      const stored = createdEditView(view, templateId, body);
      setStarting(false);
      setQuick({ mode: 'graph', key: Date.now(), process: { templateId, name: UNTITLED_PROCESS, listed: false }, view: stored, stored, draft: true, untouched: true });
      void source?.refresh?.();
    } catch (cause) {
      say(`Could not make a new process: ${cause.message}`, true);
    } finally {
      creating.current = false;
    }
  }
  // editInline opens a stored template here (← Back inline): one the library
  // does not list is the group's draft and saves itself; a listed one keeps
  // the explicit save, so no half-made version goes live.
  async function editInline(templateId) {
    try {
      const view = await api.getTemplate(templateId);
      setStarting(false);
      const name = view?.template?.name || templateId;
      setQuick({ mode: 'graph', key: Date.now(), process: { templateId, name, listed: !!view?.listed }, view, stored: view, draft: !view?.listed });
    } catch (cause) {
      say(`Could not open the process here: ${cause.message}`, true);
    }
  }
  // A draft with no steps that is closed or left (or set aside for an
  // import) is deleted, so a stray click leaves nothing behind.
  // A refused delete unpins instead, unless it was refused because the
  // draft has a newer version (409: an agent saved steps to it): that stays.
  const discardDraft = (templateId, options = undefined) => api.deleteTemplate(templateId, options)
    .catch((cause) => (cause?.status === 409 ? undefined : api.unpinProcess(group.name, templateId).catch(() => {})))
    .finally(() => void source?.refresh?.());
  const runSaved = (templateId, name = templateId) => {
    setQuick(null);
    setStarting({ templateId, scope: 'group', own: { id: templateId, name } });
  };
  // The step list may have saved a version (a refused start keeps it open):
  // the graph continues from that one, so its CAS base is the newest.
  const toGraph = ({ view, changed, sourceHash, ref }) => {
    const resaved = !!sourceHash && sourceHash !== quick.saved?.sourceHash;
    setQuick({
      mode: 'graph', key: Date.now(), process: quick.process, changed, draft: !!quick.draft,
      stored: resaved && !changed ? view : quick.stored,
      view: { ...view, sourceHash: sourceHash || quick.saved?.sourceHash || '', currentRef: ref || quick.saved?.ref || '' },
    });
  };
  const toSteps = ({ list, changed, sourceHash, ref }) => setQuick({
    list, origin: '', key: Date.now(), process: quick.process, stored: quick.stored, draft: !!quick.draft,
    saved: { templateId: quick.process.templateId, sourceHash: sourceHash || quick.view.sourceHash || '', ref: ref || quick.view.currentRef || '', listed: !!quick.process.listed, changed },
  });
  // A stored version opens as any saved process does: the step list, or the
  // inline graph when the list cannot show it.
  const openStored = (process, view) => {
    noteDraftOpened(scribes, process.templateId, view);
    const converted = viewToStepList(view);
    if (!converted.ok) {
      setQuick({ mode: 'graph', key: Date.now(), process, view, stored: view });
      return;
    }
    setQuick({
      list: converted.list, origin: '', key: Date.now(), process, stored: view,
      saved: { templateId: process.templateId, sourceHash: String(view.sourceHash || ''), ref: String(view.currentRef || ''), listed: !!process.listed },
    });
  };
  const reviewDraft = ({ draft }, view) => {
    leaveScribeDraft(draft.templateId);
    openStored(savedProcesses.find((saved) => saved.templateId === draft.templateId)
      || { templateId: draft.templateId, name: draft.name, listed: false }, view);
  };
  const closeDraft = ({ draft }) => {
    leaveScribeDraft(draft.templateId);
    setQuick(null);
  };
  // A scribe outlives its panel: after a reload or a tab change, its draft
  // comes back on its own unless the operator already left it. Only with
  // nothing else open, so it never replaces what they are doing.
  const restoring = !quick && !starting ? restorableScribeDraft(scribes, savedProcesses) : null;
  useEffect(() => {
    if (restoring) setQuick({ mode: 'scribe', key: Date.now(), draft: restoring });
  }, [restoring?.templateId]);
  const quickStart = editing && quick.mode === 'scribe'
    ? html`<${ScribeDraft} key=${quick.key} group=${group} draft=${quick.draft} api=${api} scribes=${scribes} wizard=${wizard} notify=${notify || defaultNotify}
        onReview=${(view) => reviewDraft(quick, view)} onClose=${() => closeDraft(quick)} />`
    : editing && quick.mode === 'graph'
    ? html`<${MiniGraphEditor} key=${quick.key} group=${group} roster=${people} groupInfo=${entry} process=${{ ...quick.process, ran: processRan(savedProcesses, quick.process) }}
        view=${quick.view} stored=${quick.stored || quick.view} changed=${!!quick.changed} api=${api} source=${source} wizard=${wizard}
        draft=${!!quick.draft} untouched=${!!quick.untouched} scribes=${scribes}
        otherNames=${savedProcesses.filter((saved) => saved.templateId !== quick.process?.templateId).map((saved) => saved.name)}
        notify=${say} onClose=${() => setQuick(null)} onSteps=${toSteps} onRun=${runSaved} onGone=${templateGone}
        onDiscard=${(templateId, options) => { setQuick(null); void discardDraft(templateId, options); }}
        onAbandon=${(templateId, options) => { if (!goneIds.current.has(templateId)) void discardDraft(templateId, options); }}
        onImport=${pickPwf}
        onDescribe=${(text, view) => draftWithScribe(api, { group, text, roster: people, confirm, template: view })
          .then((draft) => { if (draft) { setQuick({ mode: 'scribe', key: Date.now(), draft }); void source?.refresh?.(); } })
          .catch((cause) => say(`Could not describe the process: ${cause.message}`, true))} />`
    : editing
    ? html`<${StepListEditor} key=${quick.key} group=${group} roster=${people} list=${quick.list} origin=${quick.origin} saved=${quick.saved || null} groupInfo=${entry}
        runAgent=${quick.process?.runAgent || null} draft=${!!quick.draft}
        api=${api} source=${source} wizard=${wizard} notify=${notify} onClose=${() => setQuick(null)}
        onGraph=${quick.saved && quick.process ? toGraph : null}
        onNewer=${quick.saved && quick.process ? (view) => openStored(quick.process, view) : null} />`
    : null;
  const addProcess = (kind) => (kind === 'new' ? void newProcess() : (setQuick(null), setStarting({ scope: 'group' })));
  // In Both, ＋ makes the drawing boards, pages and shell Resources lists; the
  // processes are made from the Automations ＋ there.
  const add = html`<${AddResource} group=${group} pages=${entry?.pages || []} api=${api} source=${source} wizard=${wizard}
    notify=${say} processesOnly=${!fused} processes=${!fused} open=${adding} onOpen=${setAdding} onAddProcess=${addProcess} />`;
  const controls = (inline) => html`<${RunControls} group=${group} runs=${liveGroupRuns(context, entry, members)}
    agentIds=${members.map((member) => member.agent_id).filter(Boolean)} runApi=${runApi}
    source=${source} notify=${notify} add=${fused ? null : add} inline=${inline} />`;
  // Beside the body, not in it: Both's section unmounts its body when folded,
  // which would lose an open review and replay a dropped file on unfolding.
  // It draws nothing (its button is hidden; its dialog is an overlay), so it
  // takes no line either (gp-pwf-importer: display: contents), or it would
  // open a gap between the sections around it.
  const importer = html`<span class="gp-pwf-importer" ref=${importerRef}><${WorkflowImportButton} group=${group.name} id="" className="dock-process-import-hidden"
    dropped=${droppedPwf} onImported=${() => void source.refresh()} /></span>`;
  const processBody = html`${savedProcesses.length > 0 && html`<${SavedProcesses} group=${group} processes=${savedProcesses} api=${api} source=${source}
      wizard=${wizard} notify=${notify || defaultNotify}
      editing=${editing ? quick.process?.templateId || quick.saved?.templateId || quick.draft?.templateId || '' : ''} scribes=${scribes} onRemoved=${closeOn}
      onEdit=${(edit) => {
        setStarting(false);
        setQuick(edit.mode === 'graph' ? { ...edit, stored: edit.view, key: Date.now() } : { ...edit, key: Date.now() });
      }} />`}
    ${starting && html`<${StartRunForm} key=${`${starting.scope || 'group'}:${starting.templateId || ''}:${starting.task?.id || ''}`} group=${group} api=${api} source=${source} wizard=${wizard}
      members=${members} initialScope=${starting.scope || 'group'}
      own=${[...(starting.own ? [starting.own] : []), ...savedProcesses.map((saved) => ({ id: saved.templateId, name: saved.name || saved.templateId }))]}
      initialTemplateId=${starting?.templateId || ''} task=${starting.task || null} scribes=${scribes} onClose=${() => setStarting(false)}
      onOpenTemplate=${async (process) => {
        const view = await api.getTemplate(process.templateId);
        setStarting(false);
        openStored({ ...process, listed: view.listed }, view);
      }} />`}
    ${quickStart}
    ${runs.map((run) => html`<${RunCard} key=${run.runId} run=${run} group=${group} entry=${entry} nameOf=${nameOf} wizard=${wizard} onOpen=${open} />`)}
    <${MemberRuns} entries=${memberRuns} label=${wizard ? 'Hero rites' : 'Member runs'} onOpen=${open} />
    ${planned.length > 0 && html`<div class="gp-planned-list">${planned.map((item) => html`<${PlannedRow} key=${item.id} item=${item} wizard=${wizard} />`)}</div>`}
    ${!fused && fresh && !starting && !quick && html`<div class="gp-empty ui-empty" data-process-empty=${group.name}>${wizard ? 'No rites yet. The ＋ menu shapes one.' : 'No processes yet. The ＋ menu makes one.'}</div>`}
    ${!fused && !runs.length && !planned.length && !memberRuns.length && !fresh && html`<div class="gp-empty ui-empty">${!label
      ? (wizard ? 'No rites in this party yet.' : 'No processes in this group yet.')
      : `No ${label} ${wizard ? 'rites' : 'processes'}.`}</div>`}`;
  if (fused) {
    const shell = groupShellsOf(dashboardState.snapshot.value, group).length;
    const listed = (entry?.drawingBoards || []).length + (entry?.pages || []).length + shell;
    // One line only when the section holds nothing at all: the count is
    // what it lists, and the ＋ menu is the one way to add (no "Get started ▸").
    const empty = !listed && html`<div class="gp-empty ui-empty" data-resources-empty=${group.name}>${wizard
      ? 'Nothing here yet. The ＋ menu adds a drawing board, page or shell.'
      : 'No resources yet. The ＋ menu adds a drawing board, page or shell.'}</div>`;
    const processesShown = runs.length > 0 || planned.length > 0 || memberRuns.length > 0 || savedProcesses.length > 0;
    // The processes, in Automations: a .pwf dropped on them imports one.
    const automations = fused.automations?.({
      body: html`<div class="gp-group ga-processes" data-process-group=${group.name}>${processBody}</div>`,
      // The whole open section takes a dropped .pwf, as Resources did: the
      // processes may be empty (no drop target of their own).
      drop: pwfDrop, dropOver: pwfOver,
      count: savedProcesses.length, shown: processesShown || !!starting || !!quick, force: !!starting || !!quick,
      controls: controls(true), onNew: () => addProcess('new'), onRun: () => addProcess('run'),
    });
    // Resources' ＋ heads the open section's content on its own title row,
    // where the Agents half has its table header; folded, it rides the
    // section line.
    return html`<${FusedSection} group=${group.name} section="agents" label=${wizard ? 'Heroes' : 'Agents'} count=${fused.count}
        actions=${fused.actions} closedActions=${fused.closedActions}>${fused.agents}<//>
      <${FusedSection} group=${group.name} section="processes" label="Resources"
        count=${listed}
        actions=${null}
        closedActions=${add}
        auto=${listed > 0} attrs=${{ 'data-fused-processes': group.name }}>
        <div class="gp-group" data-resource-group=${group.name}><div class="group-header-actions gf-title-row">${add}</div>
          <${GroupResources} group=${group} drawingBoards=${entry?.drawingBoards || []} pages=${entry?.pages || []} api=${api} source=${source}
            notify=${notify || defaultNotify} nameOf=${nameOf} head=${true} />${empty}</div>
      <//>
      ${fused.after}
      ${automations}
      ${importer}`;
  }
  return html`<div class=${`gp-group${pwfOver ? ' gp-pwf-over' : ''}`} data-process-group=${group.name} ...${pwfDrop}>
    ${importer}
    ${controls(false)}
    <div class="gp-group-head">
      <${GroupAvatarStrip} members=${members} busy=${busy} wizard=${wizard} />
    </div>
    ${processBody}
  </div>`;
}

// FusedSection is one of Both's two sections in a group: a thin labelled
// divider row, not a box, so the content keeps the exact left edge it has
// in Agents and Processes -- Both adds a line, never a nesting level. The
// line carries the section's own controls (`actions`, plus `closedActions`
// while folded, which the open content otherwise heads), so they stay in
// reach while the section is folded. A dim `count` beside the label says
// whether a folded section has anything in it. The label, and the empty
// rest of the line, fold the section; the choice is remembered per group
// (see groups-fused-sections.js), and `force` holds it open while a start
// or edit form inside needs it. `onToggle(el)` runs after a fold changes,
// with the clicked element, for a section whose state matters outside it
// (Subgroups moves activity bots). `summary`, when given, takes the count's
// place inside the toggle: a richer one-line digest of a folded section.
// A button on a folded line unfolds the section too, so what it spawns or
// starts shows up rather than landing out of sight. That re-render waits for
// a task, not a microtask: a microtask runs between listeners, and opening
// drops `closedActions`, which would detach the button before the
// document's row-action handler sees the click.
export function FusedSection({ group, section, label, count = null, summary = null, auto = true, force = false, attrs = {}, actions = null, closedActions = null, onToggle = null, children }) {
  const [, bump] = useState(0);
  // Subscribes this section to a reveal set from outside it.
  void fusedSectionsRevision.value;
  const open = force || fusedSectionOpen(group, section, auto);
  const toggle = (event) => {
    if (force) return;
    setFusedSectionOpen(group, section, !open);
    bump((n) => n + 1);
    onToggle?.(event.currentTarget);
  };
  const unfold = (event) => {
    if (open || !event.target.closest?.('button')) return;
    setFusedSectionOpen(group, section, true);
    const el = event.currentTarget;
    setTimeout(() => { bump((n) => n + 1); onToggle?.(el); }, 0);
  };
  const title = force ? 'Open while a form inside is in use' : open ? `Fold ${label}` : `Show ${label}`;
  return html`<${Disclosure} open=${open} onToggle=${toggle} disabled=${force} title=${title} id=${`gf-${section}-${encodeURIComponent(group)}`}
    class=${`gf-section gf-section-${section}${force ? ' forced' : ''}`} attrs=${{ 'data-fused-section': section, ...attrs }}
    headClass="gf-section-head" toggleClass="gf-section-toggle" bodyClass="gf-section-body" fill="gf-section-fill"
    toggle=${html`<span class="gf-tri" aria-hidden="true">${open ? '▾' : '▸'}</span>
      <span class="gf-label">${label}</span>
      ${summary || (count !== null && html`<span class=${`gf-count${count ? '' : ' zero'}`}>${count}</span>`)}`}
    actions=${(actions || (!open && closedActions)) && html`<span class="group-header-actions gf-section-actions" onClickCapture=${unfold}>${!open && closedActions}${actions}</span>`}
  >${children}<//>`;
}

const ProcessesPerspective = createContext(null);

// useProcessesPerspective is what the groups tree reads: null where runs do
// not show (processes unavailable, the Route map), else the run context and
// handlers, with `fused` set on the Groups tab.
export function useProcessesPerspective() {
  return useContext(ProcessesPerspective);
}

// GroupProcessBody replaces a real group's member details in the Processes
// perspective: its own scope's runs only (subgroups render theirs nested).
// In Both it is the whole group body instead; `fused` carries the agent half
// (see GroupRuns).
// A group the run context does not cover (see groups-process-scope.js) gets
// UnsharedRuns instead; the runs body otherwise sees the group as the context
// names it, so its starts, edits and pauses reach that group.
export function GroupProcessBody({ group, fused = null }) {
  const perspective = useProcessesPerspective();
  const own = useProcessScope()(group);
  if (!perspective) return null;
  if (!own) return html`<${UnsharedRuns} group=${group} wizard=${perspective.wizard} fused=${fused} notify=${perspective.notify} />`;
  return html`<${GroupRuns} group=${own} roster=${perspective.rosters.get(own.name)} context=${perspective.context}
    filter=${perspective.filter} wizard=${perspective.wizard} api=${perspective.api} source=${perspective.source}
    onFocusRun=${perspective.onFocusRun} notify=${perspective.notify} runApi=${perspective.runApi} fused=${fused} confirm=${perspective.confirm} scribes=${perspective.scribes} />`;
}

// UnsharedRuns stands in for the runs of a group on a node whose run context
// is not read here (a peer's group in the fused view). In Both the Agents
// section stays as it is.
function UnsharedRuns({ group, wizard, fused, notify }) {
  const node = group.fleet_node?.name || 'this node';
  // This node's own groups on a peer's page: their runs show on its own page.
  const text = group.fleet_node?.local
    ? (wizard ? 'The rites of this realm show on its own page.' : "This node's process runs show on its own page.")
    : (wizard ? `The rites of ${node} are not shared across realms.` : `Process runs on ${node} are not shared across nodes.`);
  const note = html`<div class="gp-empty gp-unshared ui-empty" data-process-unshared=${group.name}>${text}</div>`;
  if (!fused) return html`<div class="gp-group" data-process-group=${group.name}>${note}</div>`;
  // A peer's group lists its resources from that node (tcl-i9elme): their
  // locks change only under that node's grants to this one.
  return html`<${FusedSection} group=${group.name} section="agents" label=${wizard ? 'Heroes' : 'Agents'} count=${fused.count}
      actions=${fused.actions} closedActions=${fused.closedActions}>${fused.agents}<//>
    ${note}
    ${!group.fleet_node?.local && html`<${PeerGroupResources} group=${group} notify=${notify || defaultNotify} />`}
    ${fused.after}
    ${fused.automations?.(null)}`;
}

// ungroupedRuns are the agent-scoped runs of Ungrouped's agents, the only
// runs the virtual group has.
function ungroupedRuns(perspective, group) {
  return memberRunEntries(perspective.context, group.members || [], perspective.filter);
}

// ungroupedDrawingBoards are the drawing boards in no group, as the snapshot lists them
// (group_id 0), in the shape GroupResources' drawing board rows read.
export function ungroupedDrawingBoards(snapshotValue) {
  return (snapshotValue?.group_resources || [])
    .filter((r) => r && r.kind === 'drawing_board' && !r.group_id)
    .map((r) => ({ id: r.id, title: r.title || r.id, editing: Number.parseInt(r.detail, 10) || 0, agentsLocked: !!r.locked }));
}

// UngroupedProcessBody is Ungrouped's body in Processes and Both. In Both it
// is laid out as a real group's: an Agents section (`agents`, the member
// table, and `count`), then Resources: the drawing boards in no group, with the
// same rows and ⋯ menu (Move to group links one), then its agents' runs.
// There is no ＋: what is made here belongs in a group.
export function UngroupedProcessBody({ group, agents = null, count = 0, snapshot = dashboardState.snapshot }) {
  const perspective = useProcessesPerspective();
  if (!perspective) return null;
  const { wizard, filter } = perspective;
  const entries = ungroupedRuns(perspective, group);
  const label = filterLabel(filter, wizard);
  const key = group.key || group.name;
  if (perspective.fused) {
    // The snapshot is this node's: another node's Ungrouped (the fused
    // fleet view) lists none of its drawing boards.
    const own = !group.fleet_node || group.fleet_node.local;
    const drawingBoards = own ? ungroupedDrawingBoards(snapshot?.value) : [];
    const shown = drawingBoards.length > 0 || entries.length > 0;
    const agentsSection = html`<${FusedSection} group=${key} section="agents" label=${wizard ? 'Heroes' : 'Agents'} count=${count}>${agents}<//>`;
    // Another node's drawing boards are not read here, so its Ungrouped claims none:
    // Resources shows only for its agents' runs.
    if (!own && !entries.length) return agentsSection;
    return html`${agentsSection}
      <${FusedSection} group=${key} section="processes" label="Resources" count=${drawingBoards.length} auto=${shown}
        attrs=${{ 'data-fused-processes': key }}>
        <div class="gp-group" data-process-group=${key}>
          <${GroupResources} group=${{ id: 0, name: key }} drawingBoards=${drawingBoards} api=${perspective.api} source=${perspective.source}
            notify=${perspective.notify || defaultNotify} snapshot=${snapshot} />
          <${MemberRuns} entries=${entries} label=${wizard ? 'Hero rites' : 'Agent runs'}
            onOpen=${(runId) => perspective.onFocusRun({ group: key, runId })} />
          ${!shown && own && html`<div class="gp-empty ui-empty" data-resources-empty=${key}>${wizard
            ? 'Nothing here. A drawing board made outside a party lands here; ⋯ binds it to one.'
            : 'No resources outside groups. A drawing board made outside a group lands here; its ⋯ moves it into one.'}</div>`}
        </div>
      <//>`;
  }
  return html`<div class="gp-group" data-process-group=${group.key || group.name}>
    <${MemberRuns} entries=${entries} label=${wizard ? 'Hero rites' : 'Agent runs'}
      onOpen=${(runId) => perspective.onFocusRun({ group: group.key || group.name, runId })} />
    ${!entries.length && html`<div class="gp-empty ui-empty">${runFilterHas(filter, 'running')
      ? (wizard ? 'No unbound hero walks a rite.' : 'No ungrouped agent runs a process.')
      : `No ${label} ${wizard ? 'rites' : 'processes'} outside groups.`}</div>`}
  </div>`;
}

function countText(counts, wizard) {
  const parts = [];
  if (counts.running) parts.push(`${counts.running} ${wizard ? 'unfolding' : 'running'}`);
  if (counts.needsYou) parts.push(`${counts.needsYou} ${wizard ? 'awaits you' : 'needs you'}`);
  if (counts.planned) parts.push(`${counts.planned} ${wizard ? 'foretold' : 'planned'}`);
  return parts.join(' · ');
}

// SubgroupRunTotal is the dim "↳ in subgroups" line on a summary row: the
// runs of every nested group, so collapsing a parent never hides work. It
// is not a roll-up: the group's own counts stay its own, and the line hides
// while the group is open (its subgroups then show their own rows).
export function SubgroupRunTotal({ node }) {
  const perspective = useProcessesPerspective();
  const scope = useProcessScope();
  if (!perspective || !node.children?.length) return null;
  const total = { running: 0, needsYou: 0, planned: 0 };
  const add = (child) => {
    const own = scope(child.group);
    const counts = groupProcessCounts(own ? groupContextEntry(perspective.context, own) : null);
    total.running += counts.running;
    total.needsYou += counts.needsYou;
    total.planned += counts.planned;
    for (const grandchild of child.children || []) add(grandchild);
  };
  for (const child of node.children) add(child);
  const text = countText(total, perspective.wizard);
  if (!text) return null;
  return html`<span class="gp-subtree-total" title="Runs in this group's subgroups, shown while it is collapsed">↳ ${perspective.wizard ? 'in sub-parties' : 'in subgroups'}: ${text}</span>`;
}

// UngroupedRunCount is Ungrouped's summary-row process graphs, beside its
// member bots in both perspectives; nothing when no agent runs a process.
export function UngroupedRunCount({ group, snapshot, source = processContext }) {
  const perspective = useProcessesPerspective();
  const context = perspective ? perspective.context : (enabled(snapshot, source) ? source.context.value : null);
  if (!context) return null;
  const entries = memberRunEntries(context, group.members || [], 'running');
  const needsYou = entries.filter((entry) => entry.run.needsYou === true).length;
  const counts = { running: entries.length - needsYou, needsYou, planned: 0 };
  const wizard = perspective ? perspective.wizard : document.body.classList.contains('wizard');
  return html`<${ProcessGraphRow} counts=${counts} wizard=${wizard} />`;
}

// findFocusGroup resolves the open run's group: a real group from the full
// roster (so a Groups search cannot strand it), else a shown group by key,
// which is how Ungrouped's agent runs open.
function findFocusGroup(focusedRun, rosters, groups) {
  if (!focusedRun) return null;
  return rosters.get(focusedRun.group)
    || (groups || []).find((group) => (group.virtual ? group.key || group.name : group.name) === focusedRun.group)
    || null;
}

// GroupsProcessesFocus frames the Processes perspective: the load states, and
// either the single-run focus or `children` -- the shared groups tree --
// under the ProcessesPerspective it reads. The run filter itself is the
// checklist in the toolbar's ▾ view menu (groups-focus.js RunKindFilter).
//
// `fused` is how the Groups tab frames it: each group card shows its
// sections, and the tree never waits on the run context (until it is ready
// it shows the member tables). Unfused, the run graphs replace each group's
// member details; the Groups tab no longer offers that lens.
export function GroupsProcessesFocus({
  groups, allGroups = null, filter = DEFAULT_RUN_FILTER, wizard = false, source = processContext, api = processRunApi,
  focusedRun = null, onFocusRun = () => {}, runApi = undefined, children = null, notify = undefined, fused = false, confirm = undefined,
}) {
  const rosters = new Map((allGroups || []).map((group) => [group.name, group]));
  const current = normalizeRunFilter(filter);
  const fusedFrame = useRef(null);
  useEffect(() => {
    void source.refresh();
    const poll = () => { void source.refresh(); };
    document.addEventListener('tclaude:snapshot', poll);
    return () => document.removeEventListener('tclaude:snapshot', poll);
  }, [source]);
  const status = source.status.value;
  const context = source.context.value;
  const focusGroup = findFocusGroup(focusedRun, rosters, groups);
  // A run whose group is gone closes rather than hiding and popping back.
  const strandedRun = status === 'ready' && focusedRun && !focusGroup;
  useEffect(() => { if (strandedRun) onFocusRun(null, { correction: true }); }, [strandedRun]);
  // Closing the focus hands keyboard focus back to the card that opened it.
  const lastRun = useRef(null);
  useEffect(() => {
    const previous = lastRun.current;
    lastRun.current = focusedRun?.runId || null;
    if (previous && !focusedRun) {
      const opener = [...document.querySelectorAll('[data-process-open], [data-process-member-run] [data-process-run]')]
        .find((el) => (el.dataset.processOpen || el.dataset.processRun) === previous);
      opener?.focus?.();
    }
  }, [focusedRun?.runId]);
  if (status === 'ready' && focusGroup) {
    return html`<div class="gp-focus" data-groups-processes=${fused ? undefined : ''} data-groups-fused=${fused ? '' : undefined}>
      ${source.error.value && html`<span class="gp-stale" role="status">Showing the last update: ${source.error.value}</span>`}
      <${GroupsRunFocus} group=${focusGroup} roster=${rosters.get(focusGroup.name)} context=${context} runId=${focusedRun.runId}
        wizard=${wizard} source=${source} api=${runApi} onClose=${() => onFocusRun(null)}
        onSelectRun=${(runId) => onFocusRun({ group: focusedRun.group, runId })} />
    </div>`;
  }
  const scribes = processScribeSessions({ groups: allGroups || [] });
  const perspective = { context, filter: current, wizard, api, runApi: runApi || runDetailApi, source, onFocusRun, rosters, notify, fused, confirm, scribes };
  if (fused) {
    return html`<div class="gp-focus gf-focus" data-groups-fused ref=${fusedFrame}>
      ${source.error.value && status === 'ready' && html`<div class="gp-toolbar"><span class="gp-stale" role="status">Showing the last update: ${source.error.value}</span></div>`}
      ${status === 'error' && html`<div class="gp-toolbar"><span class="gp-stale gp-error ui-error" role="alert">Could not load process runs: ${source.error.value}</span></div>`}
      ${status === 'ready'
        ? html`<${ProcessesPerspective.Provider} value=${perspective}><div class="gp-tree">${children}</div><//>`
        : html`<div class="gp-tree">${children}</div>`}
      ${status === 'ready' && context?.truncated && html`<div class="gp-card-note">Some runs are not shown: the run context was truncated.</div>`}
      ${status === 'ready' && html`<${FusedLinks} frame=${fusedFrame} />`}
    </div>`;
  }
  return html`<div class="gp-focus" data-groups-processes>
    ${source.error.value && status === 'ready' && html`<div class="gp-toolbar"><span class="gp-stale" role="status">Showing the last update: ${source.error.value}</span></div>`}
    ${status === 'idle' && html`<div class="gp-empty ui-empty" role="status">Loading process runs…</div>`}
    ${status === 'error' && html`<div class="gp-empty gp-error ui-error" role="alert">Could not load process runs: ${source.error.value}</div>`}
    ${status === 'unavailable' && html`<${GroupsProcessesPlaceholder} wizard=${wizard} />`}
    ${status === 'ready' && html`<${ProcessesPerspective.Provider} value=${perspective}><div class="gp-tree">${children}</div><//>`}
    ${status === 'ready' && context?.truncated && html`<div class="gp-card-note">Some runs are not shown: the run context was truncated.</div>`}
  </div>`;
}
