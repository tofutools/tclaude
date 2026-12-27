// js/page-marks.js and the style sheets that ask its marks.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readdir, readFile } from 'node:fs/promises';
import { createPreactHarness } from './preact-harness.mjs';

const dashboard = new URL('../dashboard/', import.meta.url);

const WHOLE = /^(html|body|main|\*)(?![\w-])|:root|\[data-(open-tab|layout|process-editor|jobs-drawer|sheet-open|prs-open|access-banner)\b/;

// asksWholePage is whether a selector has :has(…) on an element that all others are in, or on
// any element, so that whatever is put in or taken out anywhere makes the browser style the
// page again. What it asks of the body itself (> body.wizard) does not.
function asksWholePage(selector) {
  return [...selector.matchAll(/:has\(/g)].some(({ index }) => {
    let from = index;
    for (let depth = 0; from > 0; from--) {
      const c = selector[from - 1];
      if (c === ')') depth++;
      else if (c === '(') { if (depth) depth--; else if (from < index) break; } // x:not(:has(…)) asks x
      else if (!depth && /[\s,>+~]/.test(c)) break;
    }
    const of = selector.slice(from, index);
    return (!of || WHOLE.test(of)) && !/^:has\(\s*>\s*body[.\w-]*\s*\)/.test(selector.slice(index));
  });
}

test('no rule makes a small change style the whole page', async () => {
  for (const bad of ['body:has(#tab-chat.active) main', '.x, html:has(.y)', ':root[data-layout="phone"]:has(.sheet) nav', ':root:has(> body .x) y',
    ':root:has(> body:has(.x)) y', 'body:not(.a, .b):has(.x) y', '[data-prs-open]:has(.x) y', '.x :has(.y)', '*:has(.x)', 'body:not(:has(.x)) y']) assert.ok(asksWholePage(bad), bad);
  for (const good of [':root:has(> body.wizard)', '.companion-body.has-cards:has(> .companion-input)', 'body .x:has(.y)', 'main-card:has(.x)', '.x:not(:has(.y)) z']) assert.ok(!asksWholePage(good), good);
  const found = [];
  for (const name of (await readdir(dashboard)).filter((file) => file.endsWith('.css'))) {
    const css = (await readFile(new URL(name, dashboard), 'utf8')).replace(/\/\*[\s\S]*?\*\//g, '');
    for (const [, selector] of css.matchAll(/([^{}]+)\{/g)) if (asksWholePage(selector)) found.push(`${name}: ${selector.trim()}`);
  }
  assert.deepEqual(found, [], 'set a mark on <html> with js/page-marks.js, and ask that');
});

test('the open tab is on the page, and a mark stays for as long as somebody holds it', async (t) => {
  const harness = await createPreactHarness(t);
  const { markPage, showTab, usePageMark } = await harness.importDashboardModule('js/page-marks.js');
  const page = harness.document.documentElement;
  harness.document.body.innerHTML = '<nav><button data-tab="groups" class="active"></button><button data-tab="chat"></button></nav><main><section id="tab-groups" class="active"></section><section id="tab-chat"></section></main>';
  await harness.act(() => showTab('chat', harness.document));
  assert.equal(page.getAttribute('data-open-tab'), 'chat');
  assert.deepEqual([...harness.document.querySelectorAll('.active')].map((one) => one.id || one.dataset.tab), ['chat', 'tab-chat']);
  const [one, two] = [markPage('x', page), markPage('x', page)];
  one();
  assert.ok(page.hasAttribute('data-x'));
  two();
  assert.ok(!page.hasAttribute('data-x'));
  const Holds = ({ on }) => { usePageMark('y', on); return null; };
  const at = harness.document.body.appendChild(harness.document.createElement('div'));
  const mounted = await harness.mount(harness.html`<${Holds} on=${true} />`, at);
  assert.ok(page.hasAttribute('data-y'));
  await harness.mount(harness.html`<${Holds} on=${false} />`, at);
  assert.ok(!page.hasAttribute('data-y'));
  await harness.mount(harness.html`<${Holds} on=${true} />`, at);
  await mounted.unmount();
  assert.ok(!page.hasAttribute('data-y'), 'it goes with who held it');
});
