import test from 'node:test';
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { mkdtemp, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { runInNewContext } from 'node:vm';

const here = fileURLToPath(new URL('.', import.meta.url));
const dashboard = join(here, '../dashboard');

// What a browser has, as far as the dashboard uses it. A name that the browser has and that is
// also a likely slip (name, event, status, open, close, parent, top) stays out: write window.name.
const browser = new Set(`AbortController AbortSignal Blob CSS CustomEvent DOMException Element Event File FormData Headers MutationObserver
  Request ResizeObserver Response TextDecoder TextEncoder URL URLSearchParams atob cancelAnimationFrame clearInterval clearTimeout console
  createImageBitmap document fetch getComputedStyle history localStorage location navigator performance queueMicrotask requestAnimationFrame
  screen self setInterval setTimeout structuredClone window`.split(/\s+/));
const language = new Set(runInNewContext('Object.getOwnPropertyNames(globalThis)'));

async function undeclared(files) {
  const { stdout } = await promisify(execFile)(process.execPath, ['--expose-internals', join(here, 'undeclared-names.cjs'), ...files], { maxBuffer: 1 << 28 });
  return JSON.parse(stdout).filter(({ name }) => !browser.has(name) && !language.has(name));
}

test('the dashboard uses no name that it neither declares nor imports', async () => {
  const files = (await Promise.all(['js', 'pwa'].map(async (dir) => (await readdir(join(dashboard, dir), { recursive: true }))
    .filter((name) => name.endsWith('.js')).map((name) => join(dashboard, dir, name))))).flat();
  assert.ok(files.length > 500, `${files.length} files`);
  assert.deepEqual((await undeclared(files)).map(({ file, line, name }) => `${relative(dashboard, file)}:${line}: ${name}`), [],
    'import or declare them; one that every browser has goes into the list in this test');
});

test('it finds a missing name in a handler inside a template, and knows what is declared', async (t) => {
  const dir = await mkdtemp(join(tmpdir(), 'tclaude-names-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const found = async (source) => {
    const file = join(dir, 'one.js');
    await writeFile(file, source);
    return (await undeclared([file])).map(({ line, name }) => `${line}:${name}`);
  };
  assert.deepEqual(await found(`import { html } from 'x';
export const Row = ({ id }) => html\`<li>\${id && html\`<button onClick=\${() => open2(item({ in: id }))}>x</button>\`}</li>\`;
const { a = later, ...rest } = {}; use(a, rest);
{ const inner = 1; } inner;
({ short, key: 1 }).key;`), ['2:open2', '2:item', '3:later', '3:use', '4:inner', '5:short']);
  assert.deepEqual(await found(`import d, * as all from 'x';
import { a as b } from 'x';
export { a } from 'x';
export default class { static #n = 1; m() { return this.#n + arguments.length; } }
hoisted(); function hoisted() { if (d) { var late = 1; } return late; }
const [one, { two: [three] }] = all; one.two.three = three; b?.one?.[one];
outer: for (const x of [1]) { for (let i = 0; i < x; i += 1) continue outer; }
try { typeof nowhere; } catch ({ message }) { message; } try { one; } catch { one; }
const f = function self1(p, q = p) { return self1(q); }; const C = class D { x = D; }; f(C);
switch (one) { case 1: let s; s = 2; }`), []);
});
