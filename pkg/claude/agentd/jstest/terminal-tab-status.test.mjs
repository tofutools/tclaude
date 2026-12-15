import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';
import {
  findTerminalAgent, isAgentDirShell, shellTabStatus, terminalTabStatus, TERMINAL_TAB_STATUS_KEYS,
} from '../dashboard/js/terminal-tab-status.js';

const pane = (agent = 'agt_one', label = 'one') => ({
  label, seed: { agent },
});
const member = (status, extra = {}) => ({
  agent_id: 'agt_one', conv_id: 'conv-one', online: true,
  state: { status, ...extra },
});

test('terminal status joins pane selectors to either roster identity', () => {
  const byAgent = member('working');
  const byConv = { ...byAgent, agent_id: '', conv_id: 'conv-one' };
  const snapshot = { agents: [byAgent] };
  assert.equal(findTerminalAgent(pane('agt_one'), snapshot), byAgent);
  assert.equal(findTerminalAgent(pane('conv-one'), { agents: [byConv] }), byConv);
  assert.equal(findTerminalAgent({ label: 'legacy', seed: { hideConv: 'conv-one' } }, { agents: [byConv] }), byConv);
  assert.equal(findTerminalAgent(pane('missing'), snapshot), null);
});

test('terminal status maps working, idle, waits, and errors with accessible text', () => {
  const cases = [
    ['working', 'working', '●'],
    ['idle', 'idle', '○'],
    ['awaiting_permission', 'awaiting_permission', '?'],
    ['awaiting_input', 'awaiting_input', '?'],
    ['error', 'error', '!'],
  ];
  for (const [raw, key, symbol] of cases) {
    const status = terminalTabStatus(pane(), { agents: [member(raw)] });
    assert.equal(status.key, key);
    assert.equal(status.symbol, symbol);
    assert.match(status.ariaLabel, new RegExp(key.replace('_', ' ')));
    assert.match(status.title, /one/);
  }
});

test('main-agent-idle and background counts remain visibly working', () => {
  const status = terminalTabStatus(pane(), {
    agents: [member('main_agent_idle', { subagent_count: 1 })],
  });
  assert.equal(status.key, 'working');
  assert.match(status.description, /background activity still running/);
});

test('a working Claude Code fork reads as background activity', () => {
  // The daemon holds the agent at main_agent_idle while a fork works (its
  // reconcile), and the tab says why.
  const status = terminalTabStatus(pane(), {
    agents: [member('working', { fork_working_count: 1, forks: [{ status: 'working' }] })],
  });
  assert.equal(status.key, 'working');
  assert.match(status.description, /background activity still running/);
});

test('status annotations keep recovery vocabulary and avoid stale work details', () => {
  const working = terminalTabStatus(pane(), {
    agents: [member('working', { status_detail: 'old hook detail' })],
  });
  assert.doesNotMatch(working.description, /old hook detail/);

  const waiting = terminalTabStatus(pane(), {
    agents: [member('awaiting_input', { status_detail: 'answer the prompt' })],
  });
  assert.match(waiting.description, /answer the prompt/);

  const backoff = terminalTabStatus(pane(), {
    agents: [{ ...member('idle', { recovery_status: 'backoff', recovery_detail: 'retrying soon' }), online: false }],
  });
  assert.equal(backoff.key, 'error');
  assert.match(backoff.description, /crash loop \/ backoff/);
  assert.match(backoff.description, /retrying soon/);

  const onlineBackoff = terminalTabStatus(pane(), {
    agents: [member('working', { recovery_status: 'backoff', recovery_detail: 'retrying soon' })],
  });
  assert.equal(onlineBackoff.key, 'working');
  assert.match(onlineBackoff.description, /crash loop \/ backoff/);

  const onlineSuppressed = terminalTabStatus(pane(), {
    agents: [member('working', { recovery_status: 'suppressed' })],
  });
  assert.equal(onlineSuppressed.key, 'working');
  assert.match(onlineSuppressed.description, /recovery suppressed/);

  const recovered = terminalTabStatus(pane(), {
    agents: [member('idle', { recovery_status: 'recovered' })],
  });
  assert.match(recovered.description, /recovered/);
});

test('terminal status distinguishes waking, restarting, crash, exit, and offline', () => {
  const states = [
    [{ ...member('idle'), online: false, waking: true }, 'waking'],
    [{ ...member('working'), online: true, waking: true }, 'working'],
    [{ ...member('idle'), online: false, state: { status: 'idle', recovery_status: 'restarting' } }, 'restarting'],
    [{ ...member('working'), online: false, state: { status: 'working', exit_reason: 'unexpected' } }, 'crashed'],
    [{ ...member('working'), online: false, state: { status: 'working', exit_reason: 'clean' } }, 'offline'],
    [{ ...member('exited'), state: { status: 'exited' } }, 'exited'],
  ];
  for (const [agent, key] of states) {
    assert.equal(terminalTabStatus(pane(), { agents: [agent] }).key, key);
  }
  assert.equal(terminalTabStatus(pane(), { agents: [states[0][0]] }).label, 'starting up');
  assert.match(terminalTabStatus(pane(), { agents: [states[0][0]] }).description, /starting up/);
});

test('missing roster data is explicit and never mistaken for idle work', () => {
  const unavailable = terminalTabStatus(pane(), null);
  assert.equal(unavailable.key, 'unknown');
  assert.equal(unavailable.label, 'status unavailable');
  assert.equal(unavailable.symbol, '·');
  assert.match(unavailable.ariaLabel, /status unavailable/);
  assert.ok(TERMINAL_TAB_STATUS_KEYS.includes('awaiting_permission'));
});

test('rendered terminal tabs expose status markers and update from the roster signal', async (t) => {
  const harness = await createPreactHarness(t);
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  const [{ createTerminalShellState }, { createTerminalShellActions }, { TerminalTabs }] =
    await Promise.all([
      harness.importDashboardModule('js/terminal-shell-state.js'),
      harness.importDashboardModule('js/terminal-shell-actions.js'),
      harness.importDashboardModule('js/terminal-shell-island.js'),
    ]);
  const state = createTerminalShellState();
  const actions = createTerminalShellActions({
    state, fetchImpl: async () => ({ ok: true }),
    windowRef: harness.window, documentRef: harness.document,
  });
  const snapshot = harness.signals.signal(null);
  const widgetFactory = (options) => ({
    connect() { options.onStatus('connected'); return Promise.resolve(true); },
    copy() { return Promise.resolve(); },
    fit() {}, focus() {}, setActive() {}, status() { return 'connected'; }, dispose() {},
  });
  const mounted = await harness.mount(harness.html`
    <${TerminalTabs} state=${state} actions=${actions} widgetFactory=${widgetFactory}
      snapshot=${snapshot} />
  `, host);
  await harness.act(async () => {
    actions.openPane({ ws: '/one', key: 'one', label: 'one', agent: 'agt_one' });
    await Promise.resolve();
  });
  let tab = host.querySelector('[role="tab"]');
  assert.equal(tab.dataset.agentStatus, 'unknown');
  assert.match(tab.getAttribute('aria-label'), /status unavailable/);

  await harness.act(() => {
    snapshot.value = {
      agents: [{
        agent_id: 'agt_one', conv_id: 'conv-one', online: true,
        state: { status: 'awaiting_permission', status_detail: 'needs approval' },
      }],
    };
  });
  tab = host.querySelector('[role="tab"]');
  assert.equal(tab.dataset.agentStatus, 'awaiting_permission');
  assert.equal(tab.querySelector('.mux-tab-status').textContent, '?');
  assert.match(tab.querySelector('.mux-tab-status').getAttribute('title'), /awaiting permission/);
  assert.match(tab.getAttribute('aria-label'), /awaiting permission/);
  assert.match(tab.getAttribute('title'), /needs approval/);

  await mounted.unmount();
  actions.dispose();
});

test('a peer\'s pane takes its status from the federation sessions catalog', async (t) => {
  const harness = await createPreactHarness(t);
  const { remoteSessionRoster } = await harness.importDashboardModule('js/remote-session-status.js');
  const roster = remoteSessionRoster([
    { instance: 'inst_forge', agent: 'agt_ada1', name: 'ada', state: 'working' },
    { instance: 'inst_forge', agent: 'agt_old1', name: 'old', state: 'idle', stale: true },
  ]);
  const remotePane = (agent) => ({ label: 'ada', seed: { ws: '/x', remote: { peer: 'inst_forge', peerLabel: 'forge', agent } } });
  assert.equal(terminalTabStatus(remotePane('agt_ada1'), { agents: [] }, roster).key, 'working');
  assert.equal(terminalTabStatus(remotePane('agt_old1'), { agents: [] }, roster).key, 'unknown', 'a stale catalog row is not trusted');
  assert.equal(terminalTabStatus(remotePane('agt_ada1'), { agents: [{ agent_id: 'agt_ada1', online: true, state: { status: 'idle' } }] }, null).key, 'unknown',
    'a peer pane never borrows a same-id row from this node\'s roster');
});

test('a shell in an agent\'s directory never wears the agent\'s state', () => {
  const snapshot = { agents: [member('working')] };
  const dirShell = { label: 'shell · one', seed: { agent: 'agt_one', ws: '/api/term-ws/agt_one?which=worktree' } };
  const groupShell = { label: 'group shell', seed: { ws: '/api/group-term-ws/g' } };
  assert.equal(isAgentDirShell(dirShell), true);
  assert.equal(isAgentDirShell(pane('agt_one')), false, 'the agent\'s own terminal');
  assert.equal(isAgentDirShell(groupShell), false);
  const shown = shellTabStatus(dirShell, snapshot);
  assert.equal(shown.agent, null, 'no agent behind it: no state, cost or agent menu');
  assert.equal(shown.key, shellTabStatus(groupShell, snapshot).key, 'as a group shell');
  assert.equal(shown.title.startsWith('shell · one'), true);
  // The agent's own terminal still does.
  assert.equal(shellTabStatus(pane('agt_one'), snapshot).key, terminalTabStatus(pane('agt_one'), snapshot).key);
  assert.equal(shellTabStatus(pane('agt_one'), snapshot).agent, snapshot.agents[0]);
});
