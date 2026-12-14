// The phone hold sheet's facts block (phone-agent-menu.js agentFacts): what
// the desktop Groups tab says about an agent's harness, Remote Access and
// sandbox, as up to three short lines, for every kind of agent a phone lists.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const snapshot = { harnesses: [
  { name: 'claude', can_remote_control: true },
  { name: 'codex', can_remote_control: false },
] };

const row = (state, { online = true, ...member } = {}) => ({
  online, harness: state.harness || '', member: { online, ...member, state },
});

async function load(t) {
  const harness = await createPreactHarness(t);
  return harness.importDashboardModule('js/phone-agent-menu.js');
}

test('a running Claude Code agent: model, effort, Remote Access and its sandbox profiles', async (t) => {
  const { agentFacts, factText } = await load(t);
  const facts = agentFacts(row({
    harness: 'claude', model: 'Opus 5.5 (1M context)', effort_level: 'high', remote_control: true,
    os_sandbox_state: 'on', sandbox_implementation: 'tclaude-layer',
    os_sandbox_source: 'tclaude-layer (bubblewrap; isolated network; host loopback/IDE bridge unavailable; isolated PIDs; constructed root; agentd socket allowlisted)',
    sandbox_profiles: [{ scope: 'group', name: 'tclaude-dev' }, { scope: 'explicit', name: 'gh-net' }],
    sandbox_profiles_recorded: true,
  }), snapshot);
  assert.deepEqual(facts.map(factText), [
    'Claude Code · Opus 5.5 · high',
    'Remote Access on',
    'Sandbox on · tclaude · isolated network · tclaude-dev + gh-net',
  ]);
  assert.equal(facts[1].parts[0].tone, 'on');
  assert.equal(facts[2].parts[0].tone, 'on');
});

test('a Codex agent without a sandbox: no Remote Access, and the unconfined mode says so', async (t) => {
  const { agentFacts, factText } = await load(t);
  const facts = agentFacts(row({
    harness: 'codex', model: 'gpt-5.5-codex', effort_level: 'medium', sandbox_mode: 'danger-full-access',
    sandbox_profiles_recorded: true,
  }), snapshot);
  assert.deepEqual(facts.map(factText), [
    'Codex CLI · gpt-5.5-codex · medium',
    'Remote Access n/a for Codex CLI',
    'Sandbox off · danger-full-access',
  ]);
  assert.equal(facts[2].parts[0].tone, 'warn');
});

test('an offline agent: what it last ran, no Remote Access line', async (t) => {
  const { agentFacts, factText } = await load(t);
  const facts = agentFacts(row({
    harness: 'claude', model: 'Sonnet 5.5', effort_level: 'low', remote_control: true,
    os_sandbox_state: 'on', sandbox_implementation: 'harness-builtin',
  }, { online: false }), snapshot);
  assert.deepEqual(facts.map(factText), [
    'Claude Code · Sonnet 5.5 · low · last run',
    'Sandbox on · Claude Code\'s own',
  ]);
  assert.equal(facts[1].parts[0].tone, undefined, 'what it last ran under is not lit');
});

test('nothing recorded yet, a temporary unlock, a partial sandbox, a peer row and a steward', async (t) => {
  const { agentFacts, factText } = await load(t);
  // Before the first status line, and a launch that recorded no sandbox.
  assert.deepEqual(agentFacts(row({}), snapshot).map(factText),
    ['Claude Code', 'Remote Access off', 'Sandbox not recorded']);
  // No effort without a model, and an unknown harness keeps its own name.
  assert.deepEqual(agentFacts(row({ harness: 'newcli', effort_level: 'high' }), { harnesses: [] }).map(factText),
    ['newcli', 'Remote Access off', 'Sandbox not recorded']);
  assert.equal(factText(agentFacts(row({
    harness: 'claude', os_sandbox_state: 'off', sandbox_mode: 'off', temporary_sandbox_mode: 'off',
    sandbox_profiles: [{ scope: 'group', name: 'tclaude-dev' }], sandbox_profiles_recorded: true,
  }), snapshot)[2]), 'Sandbox temporarily off', 'no profile is named while none is in force');
  const partial = agentFacts(row({
    harness: 'claude', os_sandbox_state: 'on', sandbox_implementation: 'tclaude-layer',
    sandbox_access_notices: [{ class: 'degradation', axis: 'network', effect: 'enforced_wider' }],
  }), snapshot)[2];
  assert.equal(factText(partial), 'Sandbox partly enforced · tclaude');
  assert.equal(partial.parts[0].tone, 'warn');
  // A peer's agent: no state beyond its harness on the row.
  const peer = { online: true, harness: 'codex', member: { online: true, node: 'peer-1' } };
  assert.deepEqual(agentFacts(peer, snapshot).map(factText),
    ['Codex CLI', 'Remote Access n/a for Codex CLI', 'Sandbox not recorded']);
  assert.deepEqual(agentFacts(row({}, { external_steward: true }), snapshot), []);
});

test('the sheet shows the facts under the head, above the quick tiles', async (t) => {
  const harness = await createPreactHarness(t);
  const { AgentMenu } = await harness.importDashboardModule('js/phone-agent-menu.js');
  const member = { conv_id: 'c1', agent_id: 'a1', title: 'sudomobile', online: true,
    state: { harness: 'codex', model: 'gpt-5.5-codex', sandbox_mode: 'danger-full-access' } };
  const snap = { ...snapshot, groups: [], ungrouped: [member] };
  const state = { snapshot: { value: snap } };
  const mounted = await harness.mount(harness.html`<${AgentMenu} state=${state} order=${(g) => g}
    actions=${{}} agentKey="a1" close=${() => {}} />`);
  const sheet = mounted.container.querySelector('.phone-agent-sheet');
  const facts = [...sheet.querySelectorAll('.phone-agent-fact')];
  assert.deepEqual(facts.map((p) => p.textContent),
    ['Codex CLI · gpt-5.5-codex', 'Remote Access n/a for Codex CLI', 'Sandbox off · danger-full-access']);
  assert.equal(facts[2].getAttribute('title'), 'Sandbox off · danger-full-access');
  assert.ok(facts[2].querySelector('.phone-agent-fact-warn'));
  const order = [...sheet.children].map((el) => el.className);
  assert.ok(order.indexOf('phone-agent-facts') < order.indexOf('phone-agent-quick'), order.join(' | '));
  await mounted.unmount();
});
