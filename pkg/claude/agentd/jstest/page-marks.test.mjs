// js/page-marks.js and the style sheets that ask its marks.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readdir, readFile } from 'node:fs/promises';
import { createPreactHarness } from './preact-harness.mjs';

const dashboard = new URL('../dashboard/', import.meta.url);

// asksWholePage is whether a selector has :has(…) on an element that all others are in, so
// that whatever is put in or taken out anywhere makes the browser style the page again. A
// child that is named by its tag (> body.wizard) does not: only the body itself is one.
function asksWholePage(selector) {
  const plain = selector.replace(/\/\*[\s\S]*?\*\//g, '');
  return [...plain.matchAll(/(^|[\s,>+~(])((?:html|body|main|:root|\*)[^\s,>+~]*?|\[data-(?:open-tab|layout)[^\]]*\][^\s,>+~]*?)?:has\(\s*(>\s*body)?/g)]
    .some(([, , of, child]) => of && !child);
}

test('no rule makes a small change style the whole page', async () => {
  assert.ok(asksWholePage('body:has(#tab-chat.active) main'));
  assert.ok(asksWholePage('.x, html:has(.y)'));
  assert.ok(asksWholePage(':root[data-layout="phone"]:has(.sheet) nav'));
  assert.ok(!asksWholePage(':root:has(> body.wizard)'));
  assert.ok(!asksWholePage('.companion-body.has-cards:has(> .companion-input)'));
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
