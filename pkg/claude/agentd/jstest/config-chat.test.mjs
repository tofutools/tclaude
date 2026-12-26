// Tests for the chat's switch and limits on Config > Chat, through the real form:
// what it shows of the config, and what a save sends.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

async function mountConfig(t, config) {
  const harness = await createPreactHarness(t);
  const [{ createConfigState }, { ConfigApp }, adapter] = await Promise.all([
    harness.importDashboardModule('js/config-state.js'),
    harness.importDashboardModule('js/config-island.js'),
    harness.importDashboardModule('js/config-form-adapter.js'),
  ]);
  const state = createConfigState({ activeTab: harness.signals.signal('config') });
  const mounted = await harness.mount(harness.html`<${ConfigApp} state=${state} dependencies=${{
    fetchImpl: async () => ({ ok: true, json: async () => ({ raw: JSON.stringify(config) }) }),
    toast: () => {},
  }} />`);
  t.after(() => mounted.unmount());
  await adapter.loadConfigTab();
  await harness.act(() => {});
  const el = (id) => mounted.container.querySelector(`#cfg-${id}`);
  return { el, saved: () => { const { features, chat } = adapter.assembleConfig(); return { features, chat }; } };
}

test('the chat is off without its key, and turning it off again takes the key away', async (t) => {
  const { el, saved } = await mountConfig(t, {});
  assert.equal(el('feature-chat').checked, false);
  assert.deepEqual(saved(), { features: undefined, chat: undefined });
  el('feature-chat').checked = true;
  assert.deepEqual(saved(), { features: { chat: true }, chat: undefined });
  el('feature-chat').checked = false;
  assert.deepEqual(saved(), { features: undefined, chat: undefined });
});

test('the limits: empty is the default, none for an agent is a number, and no other key is lost', async (t) => {
  const config = { features: { chat: true, taskboard: false }, chat: { max_channels: 30, max_channels_per_agent: 0, later: 1 } };
  const { el, saved } = await mountConfig(t, config);
  assert.equal(el('feature-chat').checked, true);
  assert.deepEqual([el('chat-max-channels').value, el('chat-max-channels-per-agent').value], ['30', '0']);
  assert.deepEqual(saved(), config);
  el('chat-max-channels').value = '';
  el('chat-max-channels-per-agent').value = '';
  assert.deepEqual(saved().chat, { later: 1 });
  for (const [id, wrong, says] of [['chat-max-channels', '0', /Chat: Channels per group must be a whole number from 1/], ['chat-max-channels-per-agent', '2.5', /Chat: Channels per agent must be a whole number from 0/]]) {
    el(id).value = wrong;
    assert.throws(saved, says);
    el(id).value = '';
  }
});

test('a number that the daemon takes for the default is an empty field', async (t) => {
  const { el, saved } = await mountConfig(t, { chat: { max_channels: 0, max_channels_per_agent: -1 } });
  assert.deepEqual([el('chat-max-channels').value, el('chat-max-channels-per-agent').value], ['', '']);
  assert.equal(saved().chat, undefined);
});

test('the agents’ skill: its state, and the button that installs it', async (t) => {
  const harness = await createPreactHarness(t);
  const { ChatSkillTitle, ChatSkillStatus, ChatSkillButton, chatSkill } = await harness.importDashboardModule('js/config-chat-skill.js');
  const calls = [];
  let answer = { state: 'missing' };
  let ok = true;
  const fetchImpl = async (url, init) => { calls.push(`${init.method} ${url}`); return { ok, status: ok ? 200 : 500, json: async () => answer }; };
  const mounted = await harness.mount(harness.html`<div><${ChatSkillTitle} /><${ChatSkillStatus} open=${true} fetchImpl=${fetchImpl} /><${ChatSkillButton} fetchImpl=${fetchImpl} /></div>`);
  t.after(() => mounted.unmount());
  const settle = () => harness.act(async () => { for (let i = 0; i < 5; i += 1) await Promise.resolve(); });
  const text = () => mounted.container.textContent;
  const button = () => mounted.container.querySelector('#cfg-chat-skill-install');
  const press = async () => { await harness.act(() => { button().click(); }); await settle(); };
  await settle();
  assert.match(text(), /Missing/);
  assert.match(text(), /tclaude setup --install-chat-skills/);
  assert.equal(button().textContent, 'Install the agents’ skill');

  ok = false;
  answer = { error: 'no space left', code: 'io' };
  await press();
  assert.equal(mounted.container.querySelector('[role=alert]').textContent, 'no space left');
  assert.match(text(), /Missing/);
  assert.equal(button().disabled, false);

  ok = true;
  answer = { state: 'installed', paths: ['/h/.claude/skills/agent-chat', '/h/.agents/skills/agent-chat'] };
  await press();
  assert.equal(mounted.container.querySelector('[role=alert]'), null);
  assert.match(text(), /Installed in \/h\/.claude\/skills\/agent-chat, \/h\/.agents\/skills\/agent-chat\./);
  assert.equal(button().textContent, 'Install again');
  assert.deepEqual(calls, ['GET /api/chat/skill', 'POST /api/chat/skill', 'POST /api/chat/skill']);

  await harness.act(() => { chatSkill.value = { state: 'outdated', paths: [], error: '', busy: false }; });
  assert.match(text(), /Out of date/);
  assert.equal(button().textContent, 'Update the agents’ skill');
});
