// js/chat-tab-nothing.js: what says nothing. The daemon's test (chat_nothing_test.go) reads
// the same cases.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

test('blanks and names alone say nothing', async (t) => {
  const harness = await createPreactHarness(t);
  const { nothingIn } = await harness.importDashboardModule('js/chat-tab-nothing.js');
  const cases = JSON.parse(await readFile(new URL('../testdata/chat-nothing.json', import.meta.url), 'utf8'));
  assert.ok(cases.length);
  for (const { text, names, nothing, named } of cases) assert.deepEqual(nothingIn(text, names), nothing ? named : null, JSON.stringify(text));
});
