import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const FELL_BACK = "the agent's sandbox profiles could not be applied (gone); relaunched under the sandbox policy stored at its last launch";
const STANDING = 'this agent may use the network';
const json = (body) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });

test('every restart in the row menu says when the agent goes on under its old rules', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `
    export const lastSnapshot = { groups: [], ungrouped: [], agents: [], paging: {} };
    export function sudoBadge() { return ''; }
    export function setLastSnapshot() {}
    export function webTerminalDefault() { return false; }
  `);
  const [{ shellState }, { handleRowAction }] = await Promise.all([
    harness.importDashboardModule('js/shell-state.js'),
    harness.importDashboardModule('js/row-action-handler.js'),
  ]);
  let answer = {};
  const fetchBefore = globalThis.fetch;
  globalThis.fetch = async (url) => json(String(url).includes('restart') ? answer : {});
  t.after(() => { globalThis.fetch = fetchBefore; });
  const click = async (action) => {
    const done = handleRowAction({ data: { label: 'ben', agent: 'agt_ben', conv: 'c-ben', ...action } });
    for (let i = 0; i < 200 && !shellState.confirmation.value; i += 1) await new Promise((r) => setTimeout(r, 5));
    assert.ok(shellState.confirmation.value, 'the restart asks first');
    shellState.resolveConfirmation(true);
    await done;
    return shellState.toast.value;
  };
  answer = { restart: 'resumed', warnings: ["the agent's sandbox profiles could not be applied (gone); its sandbox is off for now, so no sandbox rules apply"] };
  const off = await click({ act: 'sandbox-restart', action: 'unlock' });
  assert.match(off.message, /restarted with sandbox OFF ⚠$/, 'no word of rules that do not apply');
  assert.equal(!!off.error, false);
  for (const action of [
    { act: 'restart' },
    { act: 'sandbox-restart', action: 'restore' },
  ]) {
    answer = { restart: 'resumed', warnings: [STANDING, FELL_BACK] };
    const told = await click(action);
    assert.match(told.message, /could not be applied/, JSON.stringify(action));
    assert.doesNotMatch(told.message, /may use the network/, 'standing notices stay out');
    assert.equal(told.error, true);

    answer = { restart: 'resumed', changes: ['filesystem rules: 1 added, 0 removed'] };
    const changed = await click(action);
    assert.match(changed.message, /changed: filesystem rules: 1 added/);
    assert.equal(!!changed.error, false);
  }
});

test('an assignment with a restart says it too, and so does a re-applied profile', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createActionDialogState }, { createActionDialogActions }, { reapplyOutcomeText }] = await Promise.all([
    harness.importDashboardModule('js/action-dialog-state.js'),
    harness.importDashboardModule('js/action-dialog-actions.js'),
    harness.importDashboardModule('js/profile-reapply.js'),
  ]);
  const said = [];
  const actions = createActionDialogActions({
    state: createActionDialogState(),
    getSnapshot: () => ({ harnesses: [], sandbox_impl: {} }),
    fetchImpl: async () => json({ sandbox_implementation: 'tclaude-layer', restart: 'resumed', warnings: [FELL_BACK] }),
    notify: (...args) => said.push(args),
    refresh: async () => {},
  });
  await actions.assignSandboxImpl({ conv: 'c1', label: 'ben', implementation: 'tclaude-layer', restart: true });
  assert.match(said[0][0], /\(restarted\).*could not be applied/);
  assert.equal(said[0][1], true);
  assert.match(reapplyOutcomeText({ outcome: 'applied_restarted', warnings: [FELL_BACK] }), /could not be applied/);
  assert.equal(reapplyOutcomeText({ outcome: 'applied_restarted' }), 'applied; restarted');
  assert.match(reapplyOutcomeText({ outcome: 'restarted_unapplied', detail: 'refused', warnings: [FELL_BACK] }), /^refused.*could not be applied/);
});
