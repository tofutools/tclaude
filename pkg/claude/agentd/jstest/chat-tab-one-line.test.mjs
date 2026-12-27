// js/chat-tab-one-line.js: when a field for a post is one line, and when its buttons are under
// the text. The test DOM has no layout: a letter is 10 wide here.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

test('a field is one line while its text fits beside the buttons', async (t) => {
  let unmount = null;
  t.after(() => unmount?.());
  const harness = await createPreactHarness(t);
  const { html, document } = harness;
  const { useOneLine } = await harness.importDashboardModule('js/chat-tab-one-line.js');
  const { useRef } = harness.hooks;
  const make = document.createElement.bind(document);
  document.createElement = (name, ...rest) => (name === 'canvas' ? { getContext: () => ({ measureText: (text) => ({ width: text.length * 10 }) }) } : make(name, ...rest));
  const styles = globalThis.getComputedStyle;
  globalThis.getComputedStyle = () => ({ font: '14px x', lineHeight: '20px' });
  let resized = null;
  const observers = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class { constructor(run) { resized = run; } observe() {} disconnect() {} };
  t.after(() => { globalThis.getComputedStyle = styles; globalThis.ResizeObserver = observers; });
  let width = 406;
  const sized = (element, of) => { if (element) Object.defineProperty(element, 'clientWidth', { configurable: true, get: of }); };
  const now = harness.signals.signal({ text: '' });
  const Field = () => {
    const root = useRef(null);
    const oneLine = useOneLine({ root, under: false, busy: false, ...now.value });
    // Beside the text the buttons take 100.
    return html`<div ref=${(element) => { root.current = element; sized(element, () => width); }} class=${oneLine ? 'chat-one-line' : ''}>
      <div class="chat-textarea" ref=${(element) => sized(element, () => (element.parentNode.classList.contains('chat-one-line') ? width - 100 : width))}><textarea /></div></div>`;
  };
  const mounted = await harness.mount(html`<${Field} />`);
  unmount = mounted.unmount;
  const box = mounted.container.firstElementChild;
  const is = async (more) => { await harness.act(() => { now.value = { ...now.value, ...more }; }); return box.classList.contains('chat-one-line'); };
  const letters = (many) => ({ text: 'a'.repeat(many) });
  assert.equal(box.classList.contains('chat-one-line'), true, 'empty');
  assert.equal(await is(letters(30)), true, 'it fits to the last letter');
  assert.equal(await is(letters(31)), false);
  assert.equal(await is(letters(30)), false, 'not back at the border');
  assert.equal(await is(letters(27)), false);
  assert.equal(await is(letters(26)), true, 'with room to spare it is');
  assert.equal(await is({ text: 'a\nb' }), false);
  assert.equal(await is({ text: 'ab' }), true);
  assert.equal(await is({ under: true }), false, 'a file, a question or an error');
  assert.equal(await is({ under: false }), true);
  await is(letters(40));
  assert.equal(await is(letters(0)), true, 'empty again');
  // While it is sent it stays as it is, whatever comes or goes with that.
  assert.equal(await is({ ...letters(40), busy: true }), true);
  assert.equal(await is({ busy: false }), false);
  assert.equal(await is({ ...letters(5), under: true }), false);
  assert.equal(await is({ under: false, busy: true }), false, 'an error goes as it is sent again');
  assert.equal(await is({ busy: false }), true);
  await is(letters(28));
  const narrower = async (to) => { width = to; await harness.act(() => resized()); return box.classList.contains('chat-one-line'); };
  assert.equal(await narrower(380), false, 'the window got narrower');
  assert.equal(await narrower(390), false);
  assert.equal(await narrower(430), true);
  assert.equal(await is({ ...letters(5), off: true }), false, 'not on a phone');
});
