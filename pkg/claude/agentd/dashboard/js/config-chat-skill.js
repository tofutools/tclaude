// config-chat-skill.js — Config › Chat › Agents' skill: whether the agents have the chat's
// skill, and the button that installs it. Not config.json: it acts at once through
// /api/chat/skill, so that the skill can be there before the chat is on. A peer's page does
// not ask: each node's operator installs it there.

import { h } from 'preact';
import { useEffect } from 'preact/hooks';
import { signal } from '@preact/signals';
import htm from 'htm';
import { Button } from './ui-components.js';
import { requestJSON } from './request-json.js';
import { configAccess, configPeerTarget, remoteAccess } from './config-access.js';
import { dashboardState } from './snapshot-store.js';

const html = htm.bind(h);

export const CHAT_SKILL_URL = '/api/chat/skill';
export const CHAT_SKILL_COMMAND = 'tclaude setup --install-chat-skills';

const STATES = {
  installed: { tag: 'ok', label: 'Installed', button: 'Install again', text: 'Agents learn the chat from it.' },
  missing: { tag: 'warn', label: 'Missing', button: 'Install the agents’ skill', text: 'Without it, agents do not know how to use the chat.' },
  outdated: { tag: 'warn', label: 'Out of date', button: 'Update the agents’ skill', text: 'It is from another version of tclaude, or some of the harnesses lack it.' },
};

// chatSkill is what was last read or done: state (a key of STATES, '' before the first
// answer), paths of the last install, error, and busy while it installs.
export const chatSkill = signal({ state: '', paths: [], error: '', busy: false });

// elsewhere: the form is another node's, on its own page (known before its config is read)
// or in a fused view. Nothing that is known of this node is shown there.
const elsewhere = () => !!globalThis.__tclaudeRemoteNode?.id || remoteAccess(configAccess.value) || !!configPeerTarget();

// Each read and install takes a number, and only the newest may say what is so.
let newest = 0;

export async function readChatSkill(fetchImpl) {
  if (chatSkill.value.busy) return;
  const mine = ++newest;
  try {
    const { state } = await requestJSON(CHAT_SKILL_URL, { fetchImpl });
    if (mine !== newest) return;
    chatSkill.value = { state, paths: state === 'installed' ? chatSkill.value.paths : [], error: '', busy: false };
  } catch (error) {
    if (mine === newest) chatSkill.value = { ...chatSkill.value, error: error.message };
  }
}

export async function installChatSkill(fetchImpl) {
  if (chatSkill.value.busy) return;
  newest += 1;
  chatSkill.value = { ...chatSkill.value, paths: [], error: '', busy: true };
  try {
    const { state, paths } = await requestJSON(CHAT_SKILL_URL, { method: 'POST', fetchImpl });
    chatSkill.value = { state, paths: paths || [], error: '', busy: false };
  } catch (error) {
    chatSkill.value = { ...chatSkill.value, error: error.message, busy: false };
  }
}

// ChatSkillTitle is the row's title, with the state beside it.
export function ChatSkillTitle() {
  const now = elsewhere() ? null : STATES[chatSkill.value.state];
  return html`Agents’ skill ${!!now && html`<span class="ui-tag cfg-inst-state" data-state=${now.tag} id="cfg-chat-skill-state">${now.label}</span>`}`;
}

// ChatSkillStatus is the row's text: what the state means, and after an install where the
// skill is, or why not. The state is read when the section comes into view (open, on the
// Config tab) and when the form is loaded again (loads), since a terminal can change it.
export function ChatSkillStatus({ open, loads = null, fetchImpl }) {
  const away = elsewhere();
  const inView = open && dashboardState.activeTab.value === 'config';
  const generation = loads?.value;
  useEffect(() => { if (inView && !away) readChatSkill(fetchImpl); }, [inView, away, generation]);
  if (away) return html`<div>Agents learn the chat from a skill of theirs. It is installed on the node itself.</div>`;
  const { state, paths, error, busy } = chatSkill.value;
  return html`<div id="cfg-chat-skill-status">
    ${STATES[state]?.text || 'Agents learn the chat from a skill of theirs.'}${' '}
    ${state !== 'installed' && 'It can be installed before the chat is on. '}In a terminal: <code class="cfg-chat-skill-command">${CHAT_SKILL_COMMAND}</code>
    <div role="status">
      ${busy && 'Installing…'}
      ${paths.length > 0 && html`Installed in ${paths.map((path, i) => html`${i > 0 && ', '}<code key=${path}>${path}</code>`)}.`}
    </div>
    ${!!error && html`<div class="cfg-chat-skill-error" role="alert">${error}</div>`}
  </div>`;
}

export function ChatSkillButton({ fetchImpl }) {
  const { state, busy } = chatSkill.value;
  const now = (!elsewhere() && STATES[state]) || STATES.missing;
  return html`<${Button} id="cfg-chat-skill-install" variant=${state === 'installed' ? undefined : 'primary'} busy=${busy} disabled=${busy}
    onClick=${() => installChatSkill(fetchImpl)}>${now.button}<//>`;
}
