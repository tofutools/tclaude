import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const load = async (t) => { const harness = await createPreactHarness(t); return { harness, ...await harness.importDashboardModule('js/chat-tab-runs.js') }; };
const agent = (harness, model, effort_level) => ({ agent_id: 'agt_1', state: { harness, model, effort_level } });

test('a short model name leaves out the maker where the logo says it', async (t) => {
  const { shortModel } = await load(t);
  for (const [model, harness, short] of [
    ['claude-opus-5-6', 'claude', 'Opus 5.6'], ['claude-sonnet-5[1m]', 'claude', 'Sonnet 5'], ['claude-haiku-4-5-20251001', '', 'Haiku 4.5'],
    ['claude-3-5-sonnet-20241022', 'copilot', 'Sonnet 3.5'], ['Opus 5.6 (1M context)', 'claude', 'Opus 5.6'], ['Opus 4.8 (fast)', 'claude', 'Opus 4.8 (fast)'],
    ['gpt-5.6-sol', 'codex', '5.6 sol'], ['gpt-5.5', 'codex', '5.5'], ['gpt-5.6-sol', 'copilot', 'gpt-5.6 sol'],
    ['gemini-3-pro', 'gemini', '3 Pro'], ['gemini-3-pro', 'pi', 'gemini-3 Pro'], ['openrouter/moonshot/kimi-k3', 'opencode', 'kimi-k3'], ['', 'claude', ''], [undefined, 'claude', ''],
  ]) assert.equal(shortModel(model, harness), short, `${harness}: ${model}`);
});

test('what an agent runs on is said in full, and nothing where nothing is known', async (t) => {
  const { runsOn } = await load(t);
  assert.equal(runsOn(agent('codex', 'gpt-5.6-sol', 'high')).text, 'Codex CLI · gpt-5.6-sol · high');
  assert.equal(runsOn(agent('codex', '', 'high')).text, 'Codex CLI');
  assert.equal(runsOn(agent('', 'claude-opus-5-6')).harness, 'claude');
  assert.equal(runsOn(agent('', '')), null);
  assert.equal(runsOn(undefined), null);
});

test('a harness without a logo is said beside the name, not on the picture', async (t) => {
  const { harness, HarnessCorner, ModelName } = await load(t);
  const { AgentsContext } = await harness.importDashboardModule('js/chat-tab-agents.js');
  const draw = async (one) => {
    const view = await harness.mount(harness.html`<${AgentsContext.Provider} value=${new Map([['agt_1', one]])}><${HarnessCorner} id="agt_1" /><${ModelName} id="agt_1" /><//>`);
    const seen = [view.container.querySelector('.chat-harness-corner [data-harness-mark]')?.dataset.harnessMark, view.container.querySelector('.chat-model')?.textContent];
    await view.unmount();
    return seen;
  };
  assert.deepEqual(await draw(agent('codex', 'gpt-5.6-sol')), ['codex', '5.6 sol']);
  assert.deepEqual(await draw(agent('pi', 'claude-opus-5-6')), [undefined, 'pi Opus 5.6']);
});
