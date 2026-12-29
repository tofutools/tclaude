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

test('the chat is off without its key, and nothing is written that nobody changed', async (t) => {
  const { el, saved } = await mountConfig(t, {});
  assert.equal(el('feature-chat').checked, false);
  assert.equal(el('chat-click-opens-thread').checked, true, 'on by default');
  assert.deepEqual(saved(), { features: undefined, chat: undefined });
  el('feature-chat').checked = true;
  assert.deepEqual(saved(), { features: { chat: true }, chat: undefined });
  el('feature-chat').checked = false;
  assert.deepEqual(saved(), { features: undefined, chat: undefined });
});

test('switching the chat off is written down, so that it is not switched on by default again', async (t) => {
  const { el, saved } = await mountConfig(t, { features: { chat: true } });
  assert.equal(el('feature-chat').checked, true);
  el('feature-chat').checked = false;
  assert.deepEqual(saved(), { features: { chat: false }, chat: undefined });
  el('feature-chat').checked = true;
  assert.deepEqual(saved(), { features: { chat: true }, chat: undefined });
});

test('the limits: empty is the default, none for an agent is a number, and no other key is lost', async (t) => {
  const config = { features: { chat: true, taskboard: false }, chat: { max_channels: 30, max_channels_per_agent: 0, click_opens_thread: false, click_opens_task: true, fold_long: true, format_on_phone: true, undo_seconds: 0, direct_shown: 0, smileys: false, later: 1 } };
  const { el, saved } = await mountConfig(t, config);
  assert.equal(el('feature-chat').checked, true);
  assert.deepEqual([el('chat-max-channels').value, el('chat-max-channels-per-agent').value], ['30', '0']);
  assert.deepEqual(saved(), config);
  assert.equal(el('chat-click-opens-thread').checked, false);
  el('chat-click-opens-thread').checked = true;
  assert.equal(el('chat-click-opens-task').checked, true);
  el('chat-click-opens-task').checked = false;
  assert.equal(el('chat-fold-long').checked, true);
  el('chat-fold-long').checked = false;
  assert.equal(el('chat-smileys').checked, false);
  el('chat-smileys').checked = true;
  el('chat-format-on-phone').checked = false;
  assert.equal(el('chat-undo-seconds').value, '0');
  el('chat-undo-seconds').value = '';
  assert.equal(el('chat-direct-shown').value, '0');
  el('chat-direct-shown').value = '';
  el('chat-max-channels').value = '';
  el('chat-max-channels-per-agent').value = '';
  assert.deepEqual(saved().chat, { later: 1 });
  for (const [id, wrong, says] of [['chat-undo-seconds', '31', /Chat: Time to undo must be a whole number from 0 to 30, or empty/], ['chat-direct-shown', '-1', /Chat: Direct messages in the list must be a whole number from 0/], ['chat-max-channels', '0', /Chat: Channels per group must be a whole number from 1/], ['chat-max-channels-per-agent', '2.5', /Chat: Channels per agent must be a whole number from 0/]]) {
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

// mountSkill mounts the skill's row alone; answer and ok are what the daemon says next.
async function mountSkill(t) {
  const harness = await createPreactHarness(t);
  const module = await harness.importDashboardModule('js/config-chat-skill.js');
  const access = await harness.importDashboardModule('js/config-access.js');
  const { dashboardState } = await harness.importDashboardModule('js/snapshot-store.js');
  dashboardState.activeTab.value = 'config';
  const loads = harness.signals.signal(null);
  const daemon = { calls: [], ok: true, answer: { state: 'missing' }, held: null };
  const fetchImpl = async (url, init) => {
    daemon.calls.push(init.method);
    const { ok, answer, held } = daemon;
    if (held) await held;
    return { ok, status: ok ? 200 : 500, json: async () => answer };
  };
  const mount = () => harness.mount(harness.html`<div><${module.ChatSkillTitle} /><${module.ChatSkillStatus} open=${true} loads=${loads} fetchImpl=${fetchImpl} /><${module.ChatSkillButton} fetchImpl=${fetchImpl} /></div>`);
  const settle = () => harness.act(async () => { for (let i = 0; i < 10; i += 1) await Promise.resolve(); });
  return { harness, daemon, access, loads, dashboardState, mount, settle, chatSkill: module.chatSkill };
}

test('the agents’ skill: its state, and the button that installs it', async (t) => {
  const { harness, daemon, mount, settle, chatSkill } = await mountSkill(t);
  const mounted = await mount();
  t.after(() => mounted.unmount());
  const text = () => mounted.container.textContent;
  const button = () => mounted.container.querySelector('#cfg-chat-skill-install');
  const press = async () => { await harness.act(() => { button().click(); }); await settle(); };
  await settle();
  assert.match(text(), /Missing/);
  assert.match(text(), /tclaude setup --install-chat-skills/);
  assert.equal(button().textContent, 'Install the agents’ skill');

  daemon.ok = false;
  daemon.answer = { error: 'no space left', code: 'io' };
  await press();
  assert.equal(mounted.container.querySelector('[role=alert]').textContent, 'no space left');
  assert.match(text(), /Missing/);
  assert.equal(button().disabled, false);

  daemon.ok = true;
  daemon.answer = { state: 'installed', paths: ['/h/.claude/skills/agent-chat', '/h/.agents/skills/agent-chat'] };
  await press();
  assert.equal(mounted.container.querySelector('[role=alert]'), null);
  assert.match(text(), /Installed in \/h\/.claude\/skills\/agent-chat, \/h\/.agents\/skills\/agent-chat\./);
  assert.equal(button().textContent, 'Install again');
  assert.deepEqual(daemon.calls, ['GET', 'POST', 'POST']);

  await harness.act(() => { chatSkill.value = { state: 'outdated', paths: [], error: '', busy: false }; });
  assert.match(text(), /Out of date/);
  assert.equal(button().textContent, 'Update the agents’ skill');
});

test('the state is read again with the form and the tab, and a late answer does not undo an install', async (t) => {
  const { harness, daemon, loads, dashboardState, mount, settle } = await mountSkill(t);
  let release;
  daemon.held = new Promise((resolve) => { release = resolve; });
  const mounted = await mount();
  t.after(() => mounted.unmount());
  const text = () => mounted.container.textContent;
  await settle();
  daemon.held = null;
  daemon.answer = { state: 'installed', paths: ['/p'] };
  await harness.act(() => { mounted.container.querySelector('#cfg-chat-skill-install').click(); });
  await settle();
  release();
  await settle();
  assert.match(text(), /Installed in \/p/);
  assert.doesNotMatch(text(), /Missing/);

  daemon.answer = { state: 'outdated' };
  await harness.act(() => { loads.value = {}; });
  await settle();
  assert.match(text(), /Out of date/);
  assert.doesNotMatch(text(), /Installed in/);

  await harness.act(() => { dashboardState.activeTab.value = 'chat'; });
  daemon.answer = { state: 'installed' };
  await harness.act(() => { dashboardState.activeTab.value = 'config'; });
  await settle();
  assert.match(text(), /Installed/);
  assert.deepEqual(daemon.calls, ['GET', 'POST', 'GET', 'GET']);
});

test('a peer’s form neither asks nor shows what is known of this node', async (t) => {
  const { harness, daemon, access, mount, settle, chatSkill } = await mountSkill(t);
  chatSkill.value = { state: 'installed', paths: ['/here'], error: 'an error here', busy: false };
  globalThis.__tclaudeRemoteNode = { id: 'inst_x' };
  t.after(() => { delete globalThis.__tclaudeRemoteNode; });
  const mounted = await mount();
  t.after(() => mounted.unmount());
  const nothing = () => {
    assert.deepEqual(daemon.calls, []);
    assert.doesNotMatch(mounted.container.textContent, /Installed|here\b/);
  };
  await settle();
  nothing();
  await harness.act(() => { access.setConfigAccess({ access: { level: 'unrestricted' } }); });
  delete globalThis.__tclaudeRemoteNode;
  await settle();
  nothing();
});
