// chat-tab-runs.js -- what an agent runs on, at its picture and its name: the logo of its
// harness and a short name of its model. It is the agent as it runs now, from the snapshot;
// what is not known shows nothing.

import { h } from 'preact';
import { useContext } from 'preact/hooks';
import htm from 'htm';
import { AgentsContext } from './chat-tab-agents.js';
import { harnessLabels } from './groups-member-table.js';
import { HarnessMark, hasProductMark } from './harness-mark.js';
import { displayModel } from './helpers.js';

const html = htm.bind(h);

// Whose models a harness runs, when they are of one maker: its logo says that already.
const MAKER = { claude: 'claude', codex: 'gpt', gemini: 'gemini' };
const capital = (word) => word[0].toUpperCase() + word.slice(1);

// shortModel is a model as one says it: claude-opus-5-6 is "Opus 5.6", and gpt-5.6-sol in
// Codex "5.6 sol". A name of another kind stays as it is.
export function shortModel(model, harness = '') {
  const name = displayModel(model, harness).replace(/^.*\//, '').replace(/-20\d{6}$/, '');
  const claude = /^claude-([a-z]+)-(\d+)(?:-(\d+))?$/.exec(name) || /^claude-(\d+)(?:-(\d+))?-([a-z]+)$/.exec(name);
  if (claude) {
    const [family, ...version] = /^\d/.test(claude[1]) ? [claude[3], claude[1], claude[2]] : claude.slice(1);
    return `${capital(family)} ${version.filter(Boolean).join('.')}`;
  }
  const other = /^(gpt|gemini)-(\d[\w.]*)(?:-(.+))?$/.exec(name);
  if (!other) return name;
  const [, maker, version, kind = ''] = other;
  const own = maker === (MAKER[harness || 'claude']);
  const words = kind.replaceAll('-', ' ');
  return [own ? version : `${maker}-${version}`, maker === 'gemini' && words ? capital(words) : words].filter(Boolean).join(' ');
}

// runsOn is { harness, short, model, text }, or null when neither is known. An agent of an
// old version has a model and no harness: that is Claude Code.
export function runsOn(agent) {
  const state = agent?.state || {};
  const harness = state.harness || (state.model ? 'claude' : '');
  if (!harness) return null;
  const labels = harnessLabels(harness);
  const model = displayModel(state.model, harness);
  return { harness, labels, model: shortModel(state.model, harness), text: [labels.long, model, model && state.effort_level].filter(Boolean).join(' · ') };
}

export const useRunsOn = (id) => runsOn(useContext(AgentsContext).get(id));

// HarnessLogo is the logo behind a name.
export function HarnessLogo({ id }) {
  const runs = useRunsOn(id);
  return runs && html`<span class="chat-harness"><${HarnessMark} name=${runs.harness} shortLabel=${runs.labels.short} longLabel=${runs.labels.long} tooltip=${runs.text} /></span>`;
}

// HarnessCorner is it on the corner of a picture. A harness without a logo is said with its
// model (ModelName): a word has no room here.
export function HarnessCorner({ id }) {
  const runs = useRunsOn(id);
  return runs && hasProductMark(runs.harness) ? html`<span class="chat-harness-corner"><${HarnessMark} name=${runs.harness} shortLabel=${runs.labels.short} longLabel=${runs.labels.long} /></span>` : null;
}

export function ModelName({ id }) {
  const runs = useRunsOn(id);
  const text = runs && [!hasProductMark(runs.harness) && runs.labels.short, runs.model].filter(Boolean).join(' ');
  return text ? html`<span class="chat-model" title=${runs.text}>${text}</span>` : null;
}
