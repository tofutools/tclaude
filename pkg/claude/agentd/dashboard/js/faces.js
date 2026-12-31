// faces.js -- what agents and the operator say of themselves (docs/about.md), for all that
// draws them: the picture, the operator's name and the status. It is in the snapshot, and
// the daemon leaves out a status that has ended, so that one goes everywhere by itself.

import { computed } from '@preact/signals';
import { h } from 'preact';
import htm from 'htm';
import { nameAgentsBy, nameOperatorBy, nameAliasesBy, OPERATOR, chatAliases } from './chat-tab-model.js';
import { remoteNodeID } from './fleet-model.js';
import { dashboardState } from './snapshot-store.js';

const html = htm.bind(h);
const NOTHING = Object.freeze({});

// A snapshot comes every two seconds. While it says the same this stays the same object,
// and nothing is drawn again.
let kept = { text: '{}', about: NOTHING };
const said = computed(() => {
  const about = dashboardState.snapshot.value?.about || NOTHING;
  const text = JSON.stringify(about);
  if (text !== kept.text) kept = { text, about };
  return kept.about;
});

export const aboutOf = (id) => said.value[id] || NOTHING;

// operatorName is what the operator calls themselves, '' while they have not said.
export const operatorName = () => aboutOf(OPERATOR).name || '';
nameOperatorBy(operatorName);

// Hold the map stable while only statuses change. In particular a standby
// gaining a display name must refresh old posts even if nobody changed seats.
let previousAliases = { key: '[]', value: new Map() };
const aliases = computed(() => {
  const value = chatAliases(dashboardState.snapshot.value);
  const key = JSON.stringify([...value]);
  if (key !== previousAliases.key) previousAliases = { key, value };
  return previousAliases.value;
});
export const chatNames = () => aliases.value;
nameAliasesBy(chatNames);

// Keep the same map across status ticks so old posts redraw only on a name change.
let titles = new Map();
const names = computed(() => {
  const agents = dashboardState.snapshot.value?.agents || [];
  const next = new Map();
  for (const { agent_id, title } of agents) if (agent_id && title) next.set(agent_id, title);
  if (next.size !== titles.size || agents.some(({ agent_id, title }) => agent_id && title && titles.get(agent_id) !== title)) titles = next;
  return titles;
});
export const agentNames = () => names.value;
nameAgentsBy(agentNames);

export const FACE_COLORS = ['red', 'blue', 'green', 'purple', 'teal', 'brown', 'amber', 'grey'];

// faceOf is somebody's picture, { src } or { emoji, color }, or null for their initials. An
// image of another machine cannot be asked for. The address has the version: a browser keeps
// the image until there is another one.
export function faceOf(id, large = false) {
  const { picture, emoji, color } = aboutOf(id);
  if (emoji) return { emoji, color };
  return picture && !remoteNodeID() ? { src: `/v1/about/${encodeURIComponent(id)}/picture?size=${large ? 'large' : 'small'}&v=${picture}` } : null;
}

// facePart is how a face stands in the square or circle of a place: { look, style, inside }.
export const facePart = (face) => (face.src ? { look: 'face face-image', style: 'background:none', inside: html`<img src=${face.src} alt="" draggable=${false} />` }
  : { look: 'face face-emoji', style: `background:var(--face-${face.color})`, inside: face.emoji });

// Face is a square or a circle with somebody's picture, or with its children, their initials.
// plain is the class that only those have, and after what stands beside either.
export function Face({ id, large = false, class: own = '', plain = '', after = null, children, ...rest }) {
  const face = faceOf(id, large);
  if (!face) return html`<span ...${rest} class=${`${own} ${plain}`.trim()}>${children}${after}</span>`;
  const { look, style, inside } = facePart(face);
  return html`<span ...${rest} class=${`${own} ${look}`} style=${style}>${inside}${after}</span>`;
}

// OperatorMark is behind the operator's own name: no agent gets it.
export const OperatorMark = ({ id = OPERATOR }) => (id === OPERATOR && operatorName() ? html`<span class="face-operator" role="img" title="The operator" aria-label="The operator">✓</span>` : null);

export const statusWords = ({ emoji, text } = {}) => [emoji, text].filter(Boolean).join(' ');

// These would read as the operator's mark beside a name.
const CHECKS = /^[☑✔]/u;

// StatusSign is a status beside a name in a post: its emoji, and the words when one points at it.
export function StatusSign({ id }) {
  const { status } = aboutOf(id);
  return status ? html`<span class="face-status" role="img" title=${statusWords(status)} aria-label=${`Status: ${statusWords(status)}`}>${!status.emoji || (id !== OPERATOR && CHECKS.test(status.emoji)) ? '💬' : status.emoji}</span>` : null;
}
