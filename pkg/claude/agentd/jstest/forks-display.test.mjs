// A running agent's Claude Code forks (background sessions /fork copied its
// conversation into): the desktop ⑂ badge and its tooltip, the phone row's
// ⑂ count, the hold sheet's fork line, and the terminal tab's busy state.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const forks = [
  { name: 'proj ⑂ write the tests', status: 'idle' },
  { name: 'proj ⑂ fix the lint', status: 'working' },
];

test('the ⑂ tooltip counts the forks and lists each with its state', async (t) => {
  const harness = await createPreactHarness(t);
  const { forkBadgeTitle } = await harness.importDashboardModule('js/groups-member-table.js');
  assert.equal(forkBadgeTitle(forks),
    '2 forked sessions of this agent, 1 working\n• proj ⑂ write the tests: idle\n• proj ⑂ fix the lint: working');
  assert.equal(forkBadgeTitle([{ status: 'input' }]),
    '1 forked session of this agent\n• unnamed fork: needs input');
});

test('the phone row and its label say how many forks, after the harness', async (t) => {
  const harness = await createPreactHarness(t);
  const { forkSummary, metaParts } = await harness.importDashboardModule('js/phone-agents-model.js');
  assert.equal(forkSummary({}), null);
  assert.deepEqual(forkSummary({ forks }), { count: 2, working: 1 });
  const row = { online: true, role: 'dev', harness: 'Claude Code', branch: 'b', member: { state: { forks } } };
  assert.deepEqual(metaParts(row), ['dev', 'Claude Code', { forks: { count: 2, working: 1 } }, 'b']);
  assert.deepEqual(metaParts({ ...row, online: false }), ['dev', 'Claude Code', 'resume ›'],
    'an offline agent lists none');
});

test('the hold sheet has a fork line while forks exist', async (t) => {
  const harness = await createPreactHarness(t);
  const { agentFacts, factText } = await harness.importDashboardModule('js/phone-agent-menu.js');
  const snapshot = { harnesses: [{ name: 'claude', can_remote_control: true }] };
  const facts = (list) => agentFacts({
    online: true, harness: 'claude', member: { online: true, state: { harness: 'claude', forks: list } },
  }, snapshot).map(factText).filter((line) => line.startsWith('⑂'));
  assert.deepEqual(facts([forks[1]]), ['⑂ 1 fork working']);
  assert.deepEqual(facts([forks[0]]), ['⑂ 1 fork idle']);
  assert.deepEqual(facts(forks), ['⑂ 2 forks · 1 working']);
  assert.deepEqual(facts([]), []);
});
