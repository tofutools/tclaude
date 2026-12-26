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

const elsewhere = () => remoteAccess(configAccess.value) || !!configPeerTarget();

export async function readChatSkill(fetchImpl) {
  try {
    const { state } = await requestJSON(CHAT_SKILL_URL, { fetchImpl });
    if (!chatSkill.value.busy) chatSkill.value = { ...chatSkill.value, state, error: '' };
  } catch (error) {
    if (!chatSkill.value.busy) chatSkill.value = { ...chatSkill.value, error: error.message };
  }
}

export async function installChatSkill(fetchImpl) {
  if (chatSkill.value.busy) return;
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

// ChatSkillStatus is the row's text: what the state means, and after an install where
// the skill is, or why not. open says that the section is in view, which reads the state.
export function ChatSkillStatus({ open, fetchImpl }) {
  const away = elsewhere();
  useEffect(() => { if (open && !away) readChatSkill(fetchImpl); }, [open, away]);
  const { state, paths, error, busy } = chatSkill.value;
  const now = STATES[state];
  return html`<div id="cfg-chat-skill-status">
    ${now && !away ? now.text : 'Agents learn the chat from a skill of theirs.'}${' '}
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
  const now = STATES[state] || STATES.missing;
  return html`<${Button} id="cfg-chat-skill-install" variant=${state === 'installed' ? undefined : 'primary'} busy=${busy} disabled=${busy}
    onClick=${() => installChatSkill(fetchImpl)}>${now.button}<//>`;
}
