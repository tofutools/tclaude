import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

test('Copy takes the code of its block, without the last line end', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/insecure-origin.js', `
    export const written = [];
    export async function writeClipboard(text) { written.push(text); return written.length === 1; }`);
  await harness.replaceDashboardModule('js/shell-state.js', 'export const said = []; export function shellToast(text) { said.push(text); }');
  const { CodeBlock } = await harness.importDashboardModule('js/chat-tab-code.js');
  const { written } = await harness.importDashboardModule('js/insecure-origin.js');
  const { said } = await harness.importDashboardModule('js/shell-state.js');
  const mounted = await harness.mount(harness.html`<${CodeBlock} text=${'let a;\n  let b;\n'}><pre>…</pre><//>`);
  const button = mounted.container.querySelector('.chat-code-copy');
  await harness.act(async () => { button.click(); });
  assert.deepEqual(written, ['let a;\n  let b;']);
  assert.match(button.textContent, /Copied/);
  assert.deepEqual(said, []);
  await harness.act(async () => { button.click(); });
  assert.match(said[0], /Not copied/);
  await mounted.unmount();
});
