import test from 'node:test';
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { mkdtemp, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';

const run = promisify(execFile);

test('a test file with the Preact harness leaves nothing in Node’s compile cache', {
  skip: process.execve ? false : 'this Node cannot start its process anew',
}, async (t) => {
  const dir = await mkdtemp(join(tmpdir(), 'tclaude-compile-cache-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = join(dir, 'one.test.mjs');
  await writeFile(file, `import test from 'node:test';
import { createPreactHarness } from ${JSON.stringify(new URL('./preact-harness.mjs', import.meta.url).href)};
test('loads a module', async (t) => { await (await createPreactHarness(t)).importDashboardModule('js/palette-score.js'); });
`);
  const cache = join(dir, 'cache');
  const env = { ...process.env, NODE_COMPILE_CACHE: cache };
  delete env.NODE_DISABLE_COMPILE_CACHE;
  delete env.NODE_TEST_CONTEXT;
  for (const args of [['--test', file], [file]]) {
    const { stdout } = await run(process.execPath, ['--test-reporter=tap', ...args], { env });
    assert.match(stdout, /^# pass 1$/m);
    const kept = (await readdir(cache, { recursive: true, withFileTypes: true }).catch(() => [])).filter((entry) => entry.isFile());
    assert.deepEqual(kept.map((entry) => entry.name), [], `node ${args.join(' ')}`);
  }
});
