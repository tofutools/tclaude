// groups-run-focus.js -- the Groups › Processes single-run focus (mock G5):
// the group's runs on the left, the selected run's live graph in the middle,
// the selected node in a docked inspector on the right (approve / request
// changes on a human gate, history), and the group's agents as a performer
// dock along the bottom.
//
// The graph is the shared kit graph the G3 cards draw (process-kit.js); the
// run's durable detail (awaited verdicts, blocked branches, evidence events)
// comes from the run API beside the context read model, refreshed on each
// snapshot poll while the focus is open.

import { Face } from './faces.js';
import { choiceWords, ruleWords } from './process-rules.js';
import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Seg, Select } from './ui-components.js';
import {
  ProcessFailure, ProcessMiniGraph, ProcessNodeGlyph, ProcessPauseControl, ProcessPausedChip, ProcessScopeChip, ProcessStateChip,
  ProcessStepStrip, ProcessTemplateVersion,
  kindLabel, miniGraphLayout, programBounds, performerColor, reassignableNode, runGraphNodes, runName, runState, runStateLabel, stateLabel,
} from './process-kit.js';
import {
  formatRunDuration, groupContextEntry, groupRunsFor, runDetailApi, runNeedsYou, withPerformerNames,
} from './process-context.js';
import { AgentCombobox } from './agent-picker.js';
import {
  PersonStepOutputs, PersonStepText, filledOutputs, isPersonStep, missingOutputs, personChoiceLabel, personChoicePasses,
} from './process-person-step.js';
import { RunLog, RunOversight, eventSentence, openConcerns } from './process-oversight.js';
import { messageRecipientWords } from './process-step-list.js';

const html = htm.bind(h);

// Events kept per open run: the inspector shows a node's latest few, and a
// run that has been open for hours must not grow without bound.
const MAX_EVENTS = 1000;
const HISTORY_ROWS = 8;
// The opened graph shrinks to fit its pane, but not below this: past it the
// labels stop being readable and the pane scrolls instead.
const MIN_GRAPH_SCALE = 0.8;
const GRAPH_PAD = { x: 48, y: 36 };

// graphFitScale is the zoom that fits a run's whole graph in the pane.
export function graphFitScale(size, pane) {
  if (!size?.width || !size?.height || !pane?.width || !pane?.height) return 1;
  const fit = Math.min((pane.width - GRAPH_PAD.x) / size.width, (pane.height - GRAPH_PAD.y) / size.height, 1);
  return Math.max(MIN_GRAPH_SCALE, Math.round(fit * 100) / 100);
}

export function memberName(member) {
  return member?.title || member?.agent_id || member?.conv_id || '';
}

function memberKey(member) {
  return member?.agent_id || member?.conv_id || '';
}

// useRunDetail reads the run's durable view and its events, then follows
// both on every snapshot poll: the view in full, the events from the last
// sequence seen. One read is in flight at a time: a poll that lands mid-read
// queues exactly one follow-up instead of discarding the read, so a slow
// daemon still converges. A long run's history catches up read after read
// (`catchingUp`) without waiting for polls.
export function useRunDetail(api, runId) {
  const empty = (id) => ({ runId: id, view: null, events: [], error: '', catchingUp: false });
  const [detail, setDetail] = useState(() => empty(runId));
  const [revision, setRevision] = useState(0);
  const latest = useRef(detail);
  latest.current = detail;
  const inflight = useRef(null);
  const again = useRef(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    const poll = () => setRevision((value) => value + 1);
    document.addEventListener('tclaude:snapshot', poll);
    return () => {
      mounted.current = false;
      document.removeEventListener('tclaude:snapshot', poll);
    };
  }, []);
  useEffect(() => {
    if (inflight.current?.runId === runId) {
      again.current = true;
      return;
    }
    const token = { runId };
    inflight.current = token;
    again.current = false;
    const prior = latest.current.runId === runId ? latest.current : empty(runId);
    if (prior !== latest.current) setDetail(prior);
    const after = prior.events.length ? prior.events[prior.events.length - 1].sequence : 0;
    const settle = (next) => {
      if (inflight.current !== token || !mounted.current) return;
      inflight.current = null;
      setDetail(next);
      if (again.current || next.catchingUp) {
        again.current = false;
        setRevision((value) => value + 1);
      }
    };
    Promise.all([
      api.getRun(runId),
      api.listEvents(runId, after).catch(() => ({ events: [], more: false })),
    ]).then(([view, page]) => {
      const events = [...prior.events, ...(page.events || [])].slice(-MAX_EVENTS);
      settle({ runId, view, events, error: '', catchingUp: page.more === true });
    }).catch((cause) => {
      settle({ ...prior, error: cause?.message || String(cause), catchingUp: false });
    });
  }, [api, runId, revision]);
  const current = detail.runId === runId ? detail : empty(runId);
  return [current, () => setRevision((value) => value + 1)];
}

// defaultNode picks what the inspector opens on: the step that failed the
// run, else the gate waiting on you, else the run's current node.
function defaultNode(run, view) {
  const ids = new Set(runGraphNodes(run).map((node) => node.id));
  if (run?.failure && ids.has(run.failure.nodeId)) return run.failure.nodeId;
  const awaited = (view?.awaitingDecisions || []).map((decision) => gateNodeOf(decision.nodeId)).find((id) => ids.has(id));
  if (awaited) return awaited;
  return [].concat(run?.current || []).map(String).find((id) => ids.has(id)) || '';
}

// gateNodeOf maps a vote of an agreement gate (<gate>.vote.<k>) to the gate,
// which is the node the graph draws; any other node id is its own.
export function gateNodeOf(nodeId) {
  return String(nodeId).replace(/\.vote\.\d+$/, '');
}

// nodeDecision is the decision waiting on you at a node: its own, or your vote
// at an agreement gate.
export function nodeDecision(view, nodeId) {
  return (view?.awaitingDecisions || []).find((item) => String(item.nodeId) === nodeId)
    || (view?.awaitingDecisions || []).find((item) => gateNodeOf(item.nodeId) === nodeId);
}

const VERDICT_PRESENTATION = [
  [/^(approved?|accept(ed)?|yes|ok|pass(ed)?|lgtm)$/i, '✓ approve', 'primary'],
  [/^(changes?|changes?[_-]requested|request[_-]changes|reject(ed)?|rework|no|fail(ed)?)$/i, '↺ request changes', ''],
];

export function verdictPresentation(verdict) {
  for (const [pattern, label, cls] of VERDICT_PRESENTATION) {
    if (pattern.test(String(verdict))) return { label, cls };
  }
  return { label: String(verdict), cls: '' };
}

function performerText(node, nameOf, wizard) {
  const performer = node.performer || {};
  const kind = String(performer.kind || '').toLowerCase();
  if (kind === 'human' && node.person) return wizard ? 'you, the keeper' : 'you (the operator)';
  if (kind === 'human') return wizard ? 'any keeper' : 'any operator';
  if (kind === 'program' || kind === 'command') return wizard ? 'an incantation' : 'program';
  if (kind === 'rule') return wizard ? 'its own law' : 'its rule, nobody is asked';
  if (kind === 'message') {
    // A run's projection names no recipients; a draft's node does.
    const to = (performer.to || []).map(messageRecipientWords).join(', ');
    return `${wizard ? 'a sending' : 'a message'}${to ? ` to ${to}` : ''}`;
  }
  const ref = performer.ref && performer.ref !== 'unassigned' ? performer.ref : '';
  if (!ref) return kind === 'agent' ? 'unassigned' : '—';
  return nameOf(ref) || performer.name || performer.label || ref;
}

function eventTime(iso) {
  const when = new Date(iso || '');
  return Number.isNaN(when.getTime()) ? '' : when.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

function eventText(event, nameOf) {
  return eventSentence(event, nameOf, { withStep: false }).text;
}

export function DecisionForm({ decision, node, onDecide, wizard }) {
  const [busy, setBusy] = useState('');
  const [decided, setDecided] = useState('');
  const [note, setNote] = useState('');
  const [outputs, setOutputs] = useState({});
  const [error, setError] = useState('');
  const person = isPersonStep(decision);
  const decide = async (verdict) => {
    if (busy || decided) return;
    setBusy(verdict);
    setError('');
    try {
      const filled = person ? filledOutputs(decision, verdict, outputs) : undefined;
      await onDecide({ nodeId: node.id, verdict, evidence: note.trim(), attempt: decision.attempt || 0,
        ...(filled ? { outputs: filled } : {}) });
      // The gate stays shut until the refreshed view drops this decision
      // (the form is keyed by node and attempt), so a second click cannot
      // race the first into a refused duplicate.
      setDecided(verdict);
      setNote('');
    } catch (cause) {
      setError(cause?.message || String(cause));
    } finally {
      setBusy('');
    }
  };
  const verdicts = decision.verdicts || [];
  const missing = person ? missingOutputs(decision, outputs) : [];
  const present = (verdict) => {
    if (!person) return verdictPresentation(verdict);
    const passes = personChoicePasses(decision, verdict);
    return { label: `${passes ? '✓ ' : ''}${personChoiceLabel(verdict)}`, cls: passes ? 'primary' : '' };
  };
  return html`<div class="grf-decide" data-run-decision=${node.id} data-person-step=${person ? '' : undefined}>
    ${person && html`<${PersonStepText} decision=${decision} />`}
    ${person && html`<${PersonStepOutputs} decision=${decision} values=${outputs} onChange=${setOutputs}
      disabled=${!!busy || !!decided} idPrefix="grf-output" />`}
    <textarea name="groups-run-focus-textarea" aria-label=${wizard ? 'Words for the record (optional)' : 'Note for the record (optional)'} rows="2" maxlength="4096"
      placeholder=${wizard ? 'words for the record (optional)' : 'note (optional)'} value=${note} disabled=${!!busy || !!decided}
      onInput=${(event) => setNote(event.currentTarget.value)}></textarea>
    <div class="grf-verdicts">${verdicts.map((verdict) => {
      const { label, cls } = present(verdict);
      // A passing choice waits until every output it fills in has a value.
      const needs = person && personChoicePasses(decision, verdict) && missing.length > 0;
      return html`<${Button} size="sm" variant=${cls === 'primary' ? 'success' : undefined} key=${verdict} data-run-verdict=${verdict}
        disabled=${!!busy || !!decided || needs} title=${needs ? `Fill in ${missing.join(', ')} first` : undefined}
        onClick=${() => decide(verdict)}>${busy === verdict ? '…' : label}<//>`;
    })}</div>
    ${!verdicts.length && html`<div class="grf-muted">This gate offers no verdicts.</div>`}
    ${decided && html`<div class="grf-muted" role="status">${wizard ? 'Your word is sealed:' : 'Recorded:'} ${present(decided).label}</div>`}
    ${error && html`<div class="grf-error ui-error" role="alert">${error}</div>`}
  </div>`;
}

export function RunNodeInspector({ run, node, detail, nameOf, wizard = false, onDecide, members = [], onAssign = null }) {
  if (!node) {
    return html`<aside class="grf-inspector" aria-label=${wizard ? 'Rite step' : 'Node inspector'}>
      <div class="grf-muted">${wizard ? 'Choose a step to read it.' : 'Select a node to inspect it.'}</div>
    </aside>`;
  }
  const nodes = runGraphNodes(run);
  const byId = new Map(nodes.map((item) => [item.id, item]));
  const edges = (run.edges || []).filter((edge) => !edge.back);
  const upstream = edges.filter((edge) => String(edge.to) === node.id).map((edge) => byId.get(String(edge.from))).filter(Boolean);
  const downstream = edges.filter((edge) => String(edge.from) === node.id).map((edge) => byId.get(String(edge.to))).filter(Boolean);
  const view = detail.view;
  const stepName = (id) => byId.get(id)?.label || id;
  const chose = node.rule ? choiceWords(node.rule, stepName) : null;
  const bounds = programBounds(node);
  const decision = nodeDecision(view, node.id);
  // A vote is decided under its own id, shown on its gate.
  const decisionNode = decision && String(decision.nodeId) !== node.id ? { ...node, id: String(decision.nodeId) } : node;
  const gate = (view?.gates || []).find((item) => String(item.nodeId) === node.id);
  const blocked = (view?.blocked || []).find((item) => String(item.nodeId) === node.id);
  // A gate's history includes its votes' and its tally's rows.
  const history = detail.events.filter((event) => {
    const id = String(event.nodeId || '');
    return id === node.id || gateNodeOf(id) === node.id || id === `${node.id}.tally`;
  }).slice(-HISTORY_ROWS);
  const neighbours = (list) => (list.length
    ? list.map((item, i) => html`${i > 0 && ', '}<span class=${`grf-neighbour pk-state-${item.state}`}>${item.label}${item.state === 'done' ? ' ✓' : ''}</span>`)
    : '—');
  return html`<aside class="grf-inspector" aria-label=${wizard ? 'Rite step' : 'Node inspector'} data-run-inspector=${node.id}>
    <div class="grf-kicker">${wizard ? 'STEP' : 'NODE'} · ${kindLabel(node.kind, wizard).toLowerCase()}</div>
    <h3 class="grf-node-title"><${ProcessNodeGlyph} kind=${node.kind} wizard=${wizard} /> ${node.label}</h3>
    <${ProcessStateChip} state=${node.state} label=${decision ? (wizard ? 'awaits your word' : 'waiting on you') : stateLabel(node.state)} />
    <dl class="grf-facts">
      <dt>${wizard ? 'bearer' : 'performer'}</dt><dd>${performerText(node, nameOf, wizard)}</dd>
      ${bounds && html`<dt>runs</dt><dd class=${bounds.warning ? 'grf-blocked' : ''} title=${bounds.cwd || undefined} data-run-bounds>${bounds.warning || bounds.text}</dd>`}
      <dt>upstream</dt><dd>${neighbours(upstream)}</dd>
      <dt>downstream</dt><dd>${neighbours(downstream)}</dd>
      ${node.rule && html`<dt>rule</dt><dd data-run-rule>${ruleWords(node.rule, stepName)}</dd>`}
      ${chose && html`<dt>chose</dt><dd data-run-rule-choice>${chose.said}${chose.read && html`<br /><span class="grf-muted">read: ${chose.read}</span>`}</dd>`}
      ${gate && html`<dt>${wizard ? 'accord' : 'tally'}</dt><dd data-run-gate=${node.id}>${gate.summary}</dd>`}
      ${blocked && html`<dt>blocked</dt><dd class="grf-blocked">${blocked.reason || 'parked on an operator'}</dd>`}
    </dl>
    ${decision && html`<${DecisionForm} key=${`${decisionNode.id}:${decision.attempt || 0}`} decision=${decision} node=${decisionNode} onDecide=${onDecide} wizard=${wizard} />`}
    ${onAssign && html`<${ReassignForm} key=${`${node.id}:${node.dispatch?.nodeId || ''}:${node.dispatch?.attempt || 0}`}
      run=${run} node=${node} members=${members} onAssign=${onAssign} wizard=${wizard} />`}
    <div class="ui-eyebrow grf-section">${wizard ? 'CHRONICLE' : 'HISTORY'}</div>
    ${history.length
    ? html`<ol class="grf-history">${history.map((event) => html`<li key=${event.sequence}><time>${eventTime(event.occurredAt)}</time> ${eventText(event, nameOf)}</li>`)}</ol>`
    : html`<div class="grf-muted">${view ? 'No events for this node yet.' : 'Loading…'}</div>`}
    ${detail.catchingUp && html`<div class="grf-muted" role="status">Reading the rest of this run's history…</div>`}
  </aside>`;
}

function RunListItem({ run, entry, selected, onSelect, nameOf, wizard }) {
  const state = runState(run);
  const terminal = state === 'done' || state === 'failed';
  const duration = formatRunDuration(run.startedAt, terminal && run.updatedAt ? Date.parse(run.updatedAt) : Date.now());
  const agentScope = run.scope?.kind === 'agent' ? nameOf(run.scope.agentId) || run.scope.agentId : '';
  return html`<li><button data-ui-exempt type="button" class=${`grf-run${selected ? ' selected' : ''}`} data-run-list-item=${run.runId}
      aria-current=${selected ? 'true' : undefined} onClick=${() => onSelect(run.runId)}>
    <span class="grf-run-name">${runName(run)}${agentScope && html` <${ProcessScopeChip} scope=${{ kind: 'agent', name: agentScope }} wizard=${wizard} />`}</span>
    <span class="grf-run-meta"><span class=${`pk-dot-inline pk-state-${state}`} aria-hidden="true">●</span> ${runNeedsYou(run, entry) ? (wizard ? 'awaits you' : 'needs you') : runStateLabel(run).toLowerCase()}${duration && ` · ${duration}`} <${ProcessStepStrip} run=${run} /></span>
  </button></li>`;
}

function RunList({ group, entry, runs, planned, selectedRunId, onSelect, nameOf, wizard }) {
  const live = runs.filter((run) => !['done', 'failed'].includes(runState(run)));
  const recent = runs.filter((run) => ['done', 'failed'].includes(runState(run)));
  const item = (run) => html`<${RunListItem} key=${run.runId} run=${run} entry=${entry} selected=${run.runId === selectedRunId}
    onSelect=${onSelect} nameOf=${nameOf} wizard=${wizard} />`;
  return html`<nav class="grf-runs" aria-label=${`${group.name} ${wizard ? 'rites' : 'runs'}`}>
    <div class="ui-eyebrow grf-section">${group.name} · ${wizard ? 'RITES' : 'RUNS'}</div>
    ${live.length ? html`<ul>${live.map(item)}</ul>` : html`<div class="grf-muted">${wizard ? 'No rites unfolding.' : 'Nothing running.'}</div>`}
    ${planned.length > 0 && html`<div class="ui-eyebrow grf-section">${wizard ? 'FORETOLD' : 'PLANNED'}</div>
      <ul>${planned.map((p) => html`<li key=${p.id} class="grf-planned" data-run-planned=${p.id}>
        <span class="grf-run-name">${p.name || p.templateId || p.id}</span>
        <span class="grf-run-meta">◷ ${p.nextAt ? new Date(p.nextAt).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' }) : ''} · ${p.source || 'scheduled'}</span>
      </li>`)}</ul>`}
    ${recent.length > 0 && html`<div class="ui-eyebrow grf-section">${wizard ? 'FULFILLED' : 'RECENT'}</div><ul>${recent.map(item)}</ul>`}
  </nav>`;
}

// DOCK_AGENT_TYPE carries a dragged dock agent's id onto a graph node.
export const DOCK_AGENT_TYPE = 'application/x-tclaude-agent';

// PerformerDock lists the group's agents along the canvas foot. Each one can
// be dragged onto an agent node whose current attempt is still outstanding
// to hand that attempt over (the inspector's reassign picker does the same
// without a pointer).
// TODO(tcl-amd5lb): "+ spawn for node" once a run can spawn into its group.
function PerformerDock({ members, busy, wizard }) {
  return html`<div class="grf-dock" role="group" aria-label=${wizard ? 'Heroes' : 'Performers'} data-run-dock>
    <span class="grf-dock-label">${wizard ? 'heroes' : 'performers'}</span>
    ${members.map((member) => html`<span key=${memberKey(member)} class=${`grf-dock-agent${busy.has(memberKey(member)) ? ' busy' : ''}`}
      draggable="true" data-run-dock-agent=${memberKey(member)}
      title=${`Drag ${memberName(member)} onto an agent node to hand it over`}
      onDragStart=${(event) => {
        event.dataTransfer?.setData(DOCK_AGENT_TYPE, memberKey(member));
        event.dataTransfer?.setData('text/plain', memberName(member));
        if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
      }}>
      <${Face} id=${member.agent_id} class="pk-avatar" plain=${performerColor(memberKey(member))} aria-hidden="true">${[...String(memberName(member) || '?')][0].toUpperCase()}<//>${memberName(member)}
    </span>`)}
    <span class="grf-dock-note">${wizard ? 'drag a hero onto its step' : 'drag onto an agent node to reassign'}</span>
  </div>`;
}

// dropTargetNode resolves the graph node under a drag event, if it is one
// whose attempt can be reassigned.
function dropTargetNode(event, run) {
  const id = event.target?.closest?.('[data-process-node]')?.dataset?.processNode;
  if (!id || !run) return null;
  const node = runGraphNodes(run).find((item) => item.id === id) || null;
  return node && reassignableNode(run, node).ok ? node : null;
}

// ReassignForm is the inspector's keyboard path to the dock's drag-assign.
function ReassignForm({ run, node, members, onAssign, wizard }) {
  const check = reassignableNode(run, node);
  const current = String(node.dispatch?.agentId || '');
  const candidates = members.filter((member) => member.agent_id && member.agent_id !== current);
  const [target, setTarget] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  if (!check.ok) return null;
  const chosen = candidates.some((member) => member.agent_id === target) ? target : candidates[0]?.agent_id || '';
  const submit = async () => {
    setBusy(true);
    setError('');
    try {
      await onAssign(node, chosen);
    } catch (err) {
      setError(String(err?.message || err || 'reassign failed'));
    } finally {
      setBusy(false);
    }
  };
  return html`<div class="grf-reassign" data-run-reassign=${node.id}>
    <div class="ui-eyebrow grf-section">${wizard ? 'REBIND' : 'REASSIGN'}</div>
    ${candidates.length ? html`<${AgentCombobox} ariaLabel=${`New performer for ${node.label}`} value=${chosen} agents=${candidates}
        onChange=${setTarget} />
      <${Button} size="sm" disabled=${busy || !chosen} onClick=${() => void submit()}>↻ reassign<//>`
    : html`<div class="grf-muted">Nobody else in the group can take it.</div>`}
    ${error && html`<div class="grf-error ui-error" role="alert">${error}</div>`}
  </div>`;
}

export function GroupsRunFocus({
  group, roster = null, context, runId, wizard = false, source, api = runDetailApi, onSelectRun = () => {}, onClose = () => {},
}) {
  const entry = groupContextEntry(context, group);
  const { runs, planned } = groupRunsFor(context, entry, 'all');
  const members = ((roster || group).members || []).filter((member) => memberKey(member));
  const names = new Map(members.map((member) => [memberKey(member), memberName(member)]));
  const nameOf = (ref) => names.get(ref) || '';
  const raw = context?.runs?.[runId] ? { ...context.runs[runId], runId: context.runs[runId].runId ?? runId } : null;
  const run = raw ? withPerformerNames(raw, nameOf) : null;
  const [detail, refresh] = useRunDetail(api, runId);
  const [picked, setPicked] = useState({ runId, nodeId: '' });
  // The side pane shows the selected step, or the whole run's log.
  const [pane, setPane] = useState('step');
  const nodeId = picked.runId === runId && picked.nodeId ? picked.nodeId : defaultNode(run, detail.view);
  const node = run ? runGraphNodes(run).find((item) => item.id === nodeId) || null : null;
  // Opening a run shows the whole graph: it scales down to fit the pane
  // (to a readable floor) and refits when the pane resizes.
  const graphRef = useRef(null);
  const [graphScale, setGraphScale] = useState(1);
  const layoutSize = run ? miniGraphLayout(run) : null;
  const sizeKey = layoutSize ? `${layoutSize.width}x${layoutSize.height}` : '';
  useEffect(() => {
    const pane = graphRef.current;
    if (!pane || !layoutSize) return undefined;
    const refit = () => setGraphScale(graphFitScale(layoutSize, { width: pane.clientWidth, height: pane.clientHeight }));
    refit();
    // A run opens at the graph's start; the reveal below scrolls only as
    // far as the selected node needs, keeping as much upstream as fits.
    pane.scrollLeft = 0;
    pane.scrollTop = 0;
    if (typeof ResizeObserver !== 'function') return undefined;
    const observer = new ResizeObserver(refit);
    observer.observe(pane);
    return () => observer.disconnect();
  }, [runId, sizeKey]);
  // A graph still too wide at the floor scrolls; bring the selected node into
  // view when a run opens or the selection moves, without scrolling the page.
  useEffect(() => {
    const pane = graphRef.current;
    const target = node && [...(pane?.querySelectorAll('[data-process-node]') || [])].find((el) => el.dataset.processNode === node.id);
    if (!pane || !target?.getBoundingClientRect) return;
    const paneBox = pane.getBoundingClientRect();
    const box = target.getBoundingClientRect();
    // Scroll only as far as needed (with a margin), so as much of the graph
    // as fits stays in view around the node.
    const margin = 24;
    if (box.left < paneBox.left) pane.scrollLeft -= paneBox.left - box.left + margin;
    else if (box.right > paneBox.right) pane.scrollLeft += box.right - paneBox.right + margin;
    if (box.top < paneBox.top) pane.scrollTop -= paneBox.top - box.top + margin;
    else if (box.bottom > paneBox.bottom) pane.scrollTop += box.bottom - paneBox.bottom + margin;
  }, [runId, node?.id, !!run, graphScale]);
  const busy = new Set();
  for (const item of runs) {
    for (const n of item.nodes || []) {
      if (['running', 'awaiting', 'blocked', 'ready'].includes(n.state) && n.performer?.kind === 'agent' && n.performer.ref) busy.add(n.performer.ref);
    }
  }
  const onDecide = async (request) => {
    await api.decide(runId, request);
    refresh();
    void source?.refresh?.();
  };
  // onAssign hands the node's outstanding attempt to another member,
  // addressed by the executable id it runs under.
  const onAssign = api.assign ? async (target, agent) => {
    await api.assign(runId, { nodeId: target.dispatch?.nodeId || target.id, agent });
    setDropError('');
    refresh();
    void source?.refresh?.();
  } : null;
  // Pause / Resume holds or releases the whole run from the focus header.
  const runActions = {
    pause: api.pause ? async () => { await api.pause(runId); refresh(); await source?.refresh?.(); } : null,
    resume: api.resume ? async () => { await api.resume(runId); refresh(); await source?.refresh?.(); } : null,
  };
  const [dropError, setDropError] = useState('');
  const [dropTarget, setDropTarget] = useState('');
  // A refused drop's message belongs to the run it was made on.
  useEffect(() => { setDropError(''); }, [runId]);
  const onDragOver = (event) => {
    if (!onAssign || ![...(event.dataTransfer?.types || [])].includes(DOCK_AGENT_TYPE)) return;
    const target = dropTargetNode(event, run);
    if (!target) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    if (dropTarget !== target.id) setDropTarget(target.id);
  };
  const onDrop = async (event) => {
    const agent = event.dataTransfer?.getData(DOCK_AGENT_TYPE) || '';
    const target = dropTargetNode(event, run);
    setDropTarget('');
    if (!onAssign || !agent || !target) return;
    event.preventDefault();
    setPicked({ runId, nodeId: target.id });
    setDropError('');
    if (agent === String(target.dispatch?.agentId || '')) return;
    try {
      await onAssign(target, agent);
    } catch (err) {
      setDropError(String(err?.message || err || 'reassign failed'));
    }
  };
  // Opening a run moves focus onto its back button (the clicked card button
  // is gone), and Esc closes the focus from anywhere but a text field.
  const backRef = useRef(null);
  useEffect(() => { backRef.current?.focus?.(); }, []);
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    const onKeyDown = (event) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      if (event.target?.closest?.('textarea, input, select, [role="dialog"]')) return;
      event.preventDefault();
      close.current();
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, []);
  const template = run?.templateRef || run?.templateId || '';
  return html`<div class="grf" data-run-focus=${runId}>
    <${RunList} group=${group} entry=${entry} runs=${runs} planned=${planned} selectedRunId=${runId}
      onSelect=${onSelectRun} nameOf=${nameOf} wizard=${wizard} />
    <section class="grf-canvas" aria-label=${run ? `${runName(run)} ${wizard ? 'rite' : 'run'}` : 'run'}>
      <div class="grf-crumbs">
        <button data-ui-exempt type="button" class="grf-back" ref=${backRef} data-run-focus-close onClick=${onClose}
          title=${wizard ? 'Back to every rite' : 'Back to every run (Esc)'}>← ${wizard ? 'all rites' : 'all runs'}</button>
        <span>${group.name} › <b>${run ? runName(run) : runId}</b>${template && html` · <${ProcessTemplateVersion} run=${run} wizard=${wizard} />`}</span>
        ${run && runNeedsYou(run, entry) && html`<span class="pk-chip ui-tag pk-state-waiting">👤 ${wizard ? 'awaits your word' : 'waiting on you'}</span>`}
        ${run && html`<${ProcessPausedChip} run=${run} />`}
        ${run && html`<span class="grf-run-actions"><${ProcessPauseControl} run=${run} actions=${runActions} /></span>`}
        ${detail.error && html`<span class="grf-error ui-error" role="status">${detail.error}</span>`}
        ${dropError && html`<span class="grf-error ui-error" role="alert">${dropError}</span>`}
      </div>
      ${run && html`<${ProcessFailure} run=${run} />`}
      ${run && detail.view && html`<${RunOversight} view=${detail.view} runId=${runId} api=${api} wizard=${wizard}
        nodeId=${node?.id || ''} nodeLabel=${node?.label || ''}
        labelOf=${(id) => runGraphNodes(run).find((item) => item.id === id)?.label || id}
        nodeDone=${node?.state === 'done' && node?.kind !== 'start' && node?.kind !== 'end'}
        onChanged=${() => { refresh(); void source?.refresh?.(); }} />`}
      ${run
    ? html`<div class=${`grf-graph${dropTarget ? ' grf-drop-armed' : ''}`} ref=${graphRef} data-drop-target=${dropTarget}
        onDragOver=${onDragOver} onDragLeave=${(event) => { if (!event.currentTarget?.contains?.(event.relatedTarget)) setDropTarget(''); }} onDrop=${(event) => void onDrop(event)}><div class="grf-graph-fit" style=${`zoom:${graphScale}`} data-graph-scale=${graphScale}><${ProcessMiniGraph} run=${run} wizard=${wizard} selectedId=${node?.id || ''}
        onNodeClick=${(clicked) => setPicked({ runId, nodeId: clicked.id })} /></div></div>`
    : html`<div class="grf-muted grf-gone">${wizard ? 'This rite is no longer in view.' : 'This run is no longer in the process context.'}</div>`}
      <${PerformerDock} members=${members} busy=${busy} wizard=${wizard} />
    </section>
    ${run
    ? html`<div class="grf-side">
        <${Seg} class="grf-side-tabs" aria-label="Side pane">
          <${Button} size="sm" pressed=${pane === 'step'} data-run-pane="step" onClick=${() => setPane('step')}>Step<//>
          <${Button} size="sm" pressed=${pane === 'log'} data-run-pane="log" onClick=${() => setPane('log')}>Run log${openConcerns(detail.view).length ? ' ⚑' : ''}<//>
        <//>
        ${pane === 'log'
    ? html`<aside class="grf-inspector" aria-label="Run log"><${RunLog} events=${detail.events} nameOf=${nameOf} catchingUp=${detail.catchingUp} /></aside>`
    : html`<${RunNodeInspector} run=${run} node=${node} detail=${detail} nameOf=${nameOf} wizard=${wizard} onDecide=${onDecide}
        members=${members} onAssign=${onAssign} />`}
      </div>`
    : html`<aside class="grf-inspector"></aside>`}
  </div>`;
}
