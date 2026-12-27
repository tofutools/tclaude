// chat-tab-agents.js -- what the agents are doing, in the chat: a dot at a name, and
// the line under a field. The rules and colours are those of Groups
// (agent-status.js), and it all comes from the snapshot: nothing is asked for.

import { createContext, h } from 'preact';
import { useContext, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { calledHere } from './chat-tab-model.js';
import { statusClass, statusInfo } from './agent-status.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// How long a change waits before the line under a field shows it. Between two tools
// an agent is idle for a moment, and that is not worth a word.
const CALM_MS = 1000;
// From this many on they are counted, not named.
const COUNTED = 4;

// AgentsContext has the snapshot's agents by id, for whatever shows a name. Without
// it there are no dots.
export const AgentsContext = createContext(new Map());
export const agentsById = (snapshot) => new Map((snapshot?.agents || []).filter((agent) => agent.agent_id).map((agent) => [agent.agent_id, agent]));

const KINDS = {
  'state-awaiting': 'waits', 'state-error': 'error', 'state-crashed': 'offline', 'state-working': 'working',
  'state-idle': 'idle', 'state-exited': 'offline', 'state-offline': 'offline', 'state-waking': 'idle',
};
// KIND_ORDER is how a list of agents is sorted: who needs the operator is first.
export const KIND_ORDER = ['waits', 'error', 'working', 'idle', 'offline'];

const WORDS = { awaiting_permission: 'waits for a permission', awaiting_input: 'waits for input', main_agent_idle: 'idle, background work goes on' };

// agentStatus is what an agent is doing: its kind, the words, and the class that
// colours it in Groups. null for somebody who is no agent here.
export function agentStatus(agent) {
  if (!agent) return null;
  if (!agent.online && agent.waking) return { kind: 'idle', text: 'starting', className: 'state-waking' };
  const { status, detail, title } = statusInfo(agent.state, agent.online);
  const className = statusClass(status, agent.online);
  const text = WORDS[status] || (detail ? `${status}: ${detail}` : status);
  return { kind: KINDS[className] || 'idle', text, title, detail: status === 'working' ? detail : '', className };
}

// StuckContext has who is stuck in a terminal, and opens it: { all, by, open, message, toPage }
// (useStuck in chat-tab-stuck-page.js). Without it nothing in the chat leads there.
export const StuckContext = createContext(null);

const A_TOOL = /^(?:.* permission to use )?([\w.:-]{1,80}?)\.?$/;

// stuckOf is on what an agent waits in its own terminal: { word, short, says, tool }, or null. A harness
// says the tool, or a sentence that ends with it or has none.
export function stuckOf(agent) {
  if (agentStatus(agent)?.kind !== 'waits') return null;
  const { status, detail } = statusInfo(agent.state, agent.online);
  const its = A_TOOL.exec(detail)?.[1] || '';
  if (status === 'awaiting_input' || its === 'AskUserQuestion') return { word: 'question', short: 'asks you a question', says: 'asks you a question' };
  if (its === 'ExitPlanMode') return { word: 'plan', short: 'plan to approve', says: 'asks you to approve its plan' };
  const tool = its && its !== 'permission' ? `: ${its}` : '';
  return { word: 'permission', short: `permission${tool}`, says: `asks for a permission${tool}`, tool: tool.slice(2) };
}

// stuckAgents are all of them: [{ id, name, groups, since, … }], who has been stuck the longest first.
// since is when the wait began, 0 when that isn't known; those come last.
export const stuckAgents = (snapshot) => [...agentsById(snapshot).values()].flatMap((agent) => {
  const its = stuckOf(agent);
  return its ? [{ id: agent.agent_id, name: calledHere(agent.agent_id, agent.title) || agent.agent_id, groups: agent.groups || [], since: Date.parse(agent.state?.awaiting_since) || 0, ...its }] : [];
}).sort((a, b) => (a.since || Infinity) - (b.since || Infinity) || a.name.localeCompare(b.name));

// StuckOpen is the button beside words that say who is stuck: to the terminal of the one, or to all.
export function StuckOpen({ who }) {
  const stuck = useContext(StuckContext);
  if (!stuck || !who.length) return null;
  return html`<${Button} size="sm" class="chat-stuck-open" onClick=${() => (who.length === 1 ? stuck.open(who[0]) : stuck.toPage())}>${who.length === 1 ? 'Open terminal' : 'Show them'}<//>`;
}

// StatusDot is the sign at an agent's name. Every kind has a shape of its own
// (chat-tab.css), so that the colour is not the only sign. The words are on hover, and for a screen
// reader unless they are said beside it (said).
export function StatusDot({ id, agent = null, said = false }) {
  const agents = useContext(AgentsContext);
  const status = agentStatus(agent || agents.get(id));
  if (!status) return null;
  return html`<span class=${`chat-dot chat-dot-${status.kind} ${status.className}`} title=${status.text} ...${said ? { 'aria-hidden': 'true' } : { role: 'img', 'aria-label': status.text }}></span>`;
}

const listed = (names) => (names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`);

// activityOf is what the line under a field says about those whom a post there is
// for: who waits for the operator first, then who works. "" when nobody does.
export function activityOf(agents) {
  const by = (kind) => agents.filter((entry) => entry.status?.kind === kind);
  const waits = by('waits');
  const works = by('working');
  const names = (those) => listed(those.map(({ name }) => name));
  return {
    who: waits.flatMap(({ id }) => id || []),
    waits: waits.length === 1 ? `${names(waits)} ${waits[0].stuck?.says || waits[0].status.text}`
      : waits.length >= COUNTED ? `${waits.length} agents wait for you in their terminals` : waits.length ? `${names(waits)} wait for you in their terminals` : '',
    works: works.length === 1 ? `${names(works)} ${works[0].status.detail ? `is working: ${works[0].status.detail}` : 'is working'}`
      : works.length >= COUNTED ? `${works.length} agents are working` : works.length ? `${names(works)} are working` : '',
  };
}

// useCalm gives a text a second after it changed, as it is by then.
export function useCalm(value) {
  const [shown, setShown] = useState(value);
  const now = useRef(value);
  now.current = value;
  const key = JSON.stringify(value);
  const waiting = useRef(null);
  useEffect(() => {
    if (key === JSON.stringify(shown) || waiting.current) return;
    waiting.current = setTimeout(() => { waiting.current = null; setShown(now.current); }, CALM_MS);
  }, [key, shown]);
  useEffect(() => () => clearTimeout(waiting.current), []);
  return shown;
}

// Activity is the line under a field, for the agents with these ids. A click opens
// the members (onMembers). With bar who waits is said over the field (StuckBar).
export function Activity({ about, onMembers = null, bar = false }) {
  const agents = useContext(AgentsContext);
  const { waits: said, works, who } = useCalm(activityOf(about.map((id) => agents.get(id)).filter(Boolean).map((agent) => ({ id: agent.agent_id, name: calledHere(agent.agent_id, agent.title), status: agentStatus(agent), stuck: stuckOf(agent) }))));
  const leads = !!useContext(StuckContext);
  const waits = bar && leads ? '' : said;
  if (!waits && !works) return null;
  const first = waits && html`<span class="chat-activity-waits state-awaiting">${leads ? html`<span class="chat-stuck-sign" aria-hidden="true">!</span>` : '◆'} ${waits}</span>`;
  const then = works && html`<span>${works}</span>`;
  const line = (text) => (onMembers ? html`<button data-ui-exempt type="button" class="chat-activity" title="Show the members" onClick=${onMembers}>${text}</button>` : html`<span class="chat-activity">${text}</span>`);
  if (!waits || !leads) return line(html`${first}${first && then && ' · '}${then}`);
  return html`<div class="chat-activity-stuck">${line(first)}<${StuckOpen} who=${who} />${then && line(html`· ${then}`)}</div>`;
}
