// js/chat-tab-widths.js: a grip is dragged, and what the panel became is kept.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const KEPT = 'tclaude.dash.chat.widths';

async function setup(t, kept = null, size = [2560, 1440]) {
  const harness = await createPreactHarness(t);
  const before = globalThis.screen;
  globalThis.screen = { width: size[0], height: size[1] };
  t.after(() => { globalThis.screen = before; });
  const { Grip, useWidths } = await harness.importDashboardModule('js/chat-tab-widths.js');
  const items = new Map(kept === null ? [] : [[KEPT, kept]]);
  const store = { getItem: (key) => items.get(key) ?? null, setItem: (key, value) => items.set(key, value) };
  function Tab() {
    const widths = useWidths(store);
    return harness.html`<div class="chat-tab" style=${widths.style}><aside class="chat-members"></aside><${Grip} panel="members" onWidth=${widths.set} /></div>`;
  }
  const mounted = await harness.mount(harness.html`<${Tab} />`);
  const tab = mounted.container.querySelector('.chat-tab');
  const width = () => tab.style.getPropertyValue('--chat-members-width') || '';
  // It is as wide as it is told, in the limits of the page: at most 400 here.
  mounted.container.querySelector('.chat-members').getBoundingClientRect = () => ({ width: Math.min(400, parseInt(width(), 10) || 290) });
  const grip = mounted.container.querySelector('.chat-grip');
  const press = (kind, clientX) => harness.act(() => grip.dispatchEvent(Object.assign(new harness.window.Event(kind, { bubbles: true }), { button: 0, pointerId: 1, clientX })));
  return { mounted, press, width, items, saved: () => JSON.parse(items.get(KEPT) || '[]').find(([screen]) => screen === size.join('x'))?.[1], all: () => JSON.parse(items.get(KEPT)) };
}

test('a drag to the left makes the members wider, and is kept', async (t) => {
  const { mounted, press, width, saved, all } = await setup(t, '[["1440x900",{"members":250}],["2560x1440",{"list":200}]]');
  await press('pointerdown', 500);
  await press('pointermove', 460);
  assert.equal(width(), '330px');
  assert.deepEqual(saved(), { list: 200 }, 'only at the end');
  await press('pointerup', 460);
  assert.deepEqual(saved(), { list: 200, members: 330 });
  await press('pointerdown', 460);
  await press('pointermove', 100);
  await press('pointerup', 100);
  assert.equal(saved().members, 400, 'what it became, not where the pointer was');
  await press('pointerdown', 100);
  await press('pointerup', 100);
  assert.equal(saved().members, 400, 'a click changes nothing');
  await press('pointerdown', 100);
  await press('pointermove', 40);
  await press('pointerup', 40);
  assert.equal(width(), '400px', 'also when it ends as it was');
  assert.deepEqual(all(), [['2560x1440', { list: 200, members: 400 }], ['1440x900', { members: 250 }]], 'the other screen keeps its own');
  await mounted.unmount();
});

test('a drag that is broken off goes back, and nonsense that was kept is left out', async (t) => {
  const { mounted, press, width, saved } = await setup(t, '[["2560x1440",{"members":300,"list":"wide","x":1}]]');
  assert.equal(width(), '300px');
  await press('pointerdown', 500);
  await press('pointermove', 450);
  await press('pointercancel', 450);
  assert.equal(width(), '300px');
  assert.equal(saved().members, 300);
  await mounted.unmount();
  const broken = await setup(t, '{');
  assert.equal(broken.width(), '');
  await broken.mounted.unmount();
});

test('of the screens only the last few are kept', async (t) => {
  const { mounted, press, all } = await setup(t, JSON.stringify(Array.from({ length: 8 }, (_, at) => [`${at}x1`, { list: 200 }])));
  await press('pointerdown', 500);
  await press('pointermove', 490);
  await press('pointerup', 490);
  assert.deepEqual(all().map(([screen]) => screen), ['2560x1440', '0x1', '1x1', '2x1', '3x1', '4x1', '5x1', '6x1']);
  await mounted.unmount();
});
