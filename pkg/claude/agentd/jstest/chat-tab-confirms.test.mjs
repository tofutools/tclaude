import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const channel = { id: 'ch_1', name: 'webshop', kind: 'group' };
const row = (thread, more = {}) => ({ thread, version: 5, channel, at: '2026-12-26T10:00:00Z', first: { id: thread, version: 3, author: 'operator', author_name: 'operator', body: `Do ${thread}` },
  proposal: { id: `${thread}_p`, version: 4, author: 'agt_a', author_name: 'ann', body: `Did ${thread}` }, proposed: { by: { id: 'agt_a', name: 'ann' }, to: { id: 'operator', name: 'operator' }, at: '2026-12-26T10:00:00Z' }, ...more });

async function setup(t, { fails = {} } = {}) {
  const harness = await createPreactHarness(t);
  const { createConfirms } = await harness.importDashboardModule('js/chat-tab-confirms.js');
  const { WaitingPane } = await harness.importDashboardModule('js/chat-tab-waiting.js');
  const sent = [];
  const told = [];
  const timers = { runs: new Map(), next: 1, setTimeout(run) { this.runs.set(this.next, run); return this.next++; }, clearTimeout(id) { this.runs.delete(id); } };
  const waiting = harness.signals.signal({ phase: 'ready', rows: [], confirm: [row('a'), row('b', { version: 9 }), row('c')] });
  const confirms = createConfirms({
    confirm: async (...what) => { sent.push(what); if (fails[what[0]]) throw new Error(fails[what[0]]); waiting.value = { ...waiting.peek(), confirm: waiting.peek().confirm.filter((one) => one.thread !== what[0]) }; },
    notify: (text) => told.push(text), timers: { setTimeout: timers.setTimeout.bind(timers), clearTimeout: timers.clearTimeout.bind(timers) },
  });
  const settle = () => harness.act(async () => { for (let i = 0; i < 20; i += 1) await Promise.resolve(); });
  const elapse = async () => { await harness.act(() => { for (const [id, run] of [...timers.runs]) { timers.runs.delete(id); run(); } }); await settle(); };
  function View() { return harness.html`<${WaitingPane} waiting=${waiting.value} confirms=${confirms} actions=${{}} onOpen=${() => {}} />`; }
  const mounted = await harness.mount(harness.html`<${View} />`);
  const root = mounted.container;
  const all = () => root.querySelector('.chat-confirm-all');
  const press = async (selector) => { await harness.act(() => root.querySelector(selector).click()); await settle(); };
  const tick = async (thread) => { const box = root.querySelector(`input[name="confirm-${thread}"]`); await harness.act(() => { box.checked = !box.checked; box.dispatchEvent(new harness.window.Event('change', { bubbles: true })); }); };
  return { harness, confirms, waiting, sent, told, timers, elapse, settle, mounted, root, all, press, tick };
}

test('several are confirmed in one go, as they were read, and Undo takes it back in time', async (t) => {
  const { sent, told, elapse, mounted, root, all, press, tick } = await setup(t);
  assert.equal(all().textContent, '✓ Confirm all 3');
  await tick('a'); await tick('b');
  assert.equal(all().textContent, '✓ Confirm 2');
  await press('.chat-confirm-all');
  assert.match(root.querySelector('.chat-confirms').textContent, /2 threads confirmed in a moment\s*Undo/);
  assert.equal(root.querySelectorAll('.chat-confirm-going').length, 2);
  await press('.chat-confirm-undo');
  await elapse();
  assert.deepEqual(sent, []);
  assert.equal(all().textContent, '✓ Confirm all 3');
  await press('.chat-confirm-all');
  await elapse();
  assert.deepEqual(sent, [['a', 5, false], ['b', 9, false], ['c', 5, false]], 'with the highest version that was shown');
  assert.equal(root.querySelector('.chat-confirms').textContent.trim(), '3 threads confirmed');
  assert.deepEqual(told, []);
  await mounted.unmount();
});

test('one that changed meanwhile stays, and the page says so', async (t) => {
  const { told, elapse, mounted, root, press } = await setup(t, { fails: { b: 'it changed' } });
  await press('.chat-confirm-all');
  await elapse();
  assert.equal(root.querySelector('.chat-confirm-kept').textContent, '2 threads confirmed, 1 not: it changed');
  assert.deepEqual(told, ['2 threads confirmed, 1 not: it changed']);
  assert.equal(root.querySelectorAll('.chat-waiting-confirm').length, 1);
  assert.equal(root.querySelector('.chat-confirm-note').textContent, 'not confirmed: it changed');
  assert.equal(root.querySelector('.chat-confirm-all'), null, 'one alone has its own button');
  await mounted.unmount();
});

test('what still waits is sent as the page is left, and one alone has no ticks', async (t) => {
  const { harness, confirms, waiting, sent, timers, settle, mounted, root, press } = await setup(t);
  await press('.chat-confirm-all');
  confirms.flush();
  await settle();
  assert.deepEqual(sent.map(([thread, , keepalive]) => [thread, keepalive]), [['a', true], ['b', true], ['c', true]]);
  assert.equal(timers.runs.size, 0);
  await harness.act(() => { waiting.value = { ...waiting.value, confirm: [row('d')] }; });
  assert.equal(root.querySelector('.chat-confirm-tick'), null);
  assert.equal(root.querySelector('.chat-confirm-all'), null);
  await mounted.unmount();
});

test('one with an answer after the proposal shows it, and needs its own tick', async (t) => {
  const { harness, waiting, sent, elapse, mounted, root, all, press, tick } = await setup(t);
  const [a, b, c] = [row('a'), row('b'), row('c')].map((one) => ({ ...one, last_seq: 7, proposal: { ...one.proposal, seq: 7 } }));
  await harness.act(() => { waiting.value = { ...waiting.value, confirm: [a, { ...b, last_seq: 9, last: { id: 'x', author: 'agt_b', author_name: 'bob', body: 'Wait, it leaks' } }, c] }; });
  assert.match(root.querySelector('.chat-waiting-later').textContent, /bob:\s*Wait, it leaks/);
  assert.equal(all().textContent, '✓ Confirm 2 threads');
  assert.match(root.querySelector('.chat-confirms').textContent, /1 with a newer answer/);
  await press('.chat-confirm-all');
  await elapse();
  assert.deepEqual(sent.map(([thread]) => thread), ['a', 'c']);
  await harness.act(() => { waiting.value = { ...waiting.value, confirm: [a, { ...b, last_seq: 9 }] }; });
  await tick('b');
  await press('.chat-confirm-all');
  await elapse();
  assert.deepEqual(sent.map(([thread]) => thread), ['a', 'c', 'b']);
  await mounted.unmount();
});

test('what is left of a batch is sent as the page is left in the middle of it', async (t) => {
  const harness = await createPreactHarness(t);
  const { createConfirms } = await harness.importDashboardModule('js/chat-tab-confirms.js');
  const sent = [];
  const confirms = createConfirms({ wait: () => 0, confirm: (thread, _seen, keepalive) => { sent.push(`${thread}${keepalive ? '!' : ''}`); return keepalive ? Promise.resolve() : new Promise(() => {}); } });
  confirms.choose([row('a'), row('b'), row('c')]);
  await Promise.resolve();
  assert.deepEqual(sent, ['a']);
  confirms.flush();
  assert.deepEqual(sent, ['a', 'a!', 'b!', 'c!']);
});

test('a tick goes when the thread gets an answer after it, and nothing else is confirmed instead', async (t) => {
  const { harness, waiting, sent, elapse, mounted, root, all, press, tick } = await setup(t);
  const [a, b, c] = ['a', 'b', 'c'].map(row).map((one) => ({ ...one, last_seq: 7, proposal: { ...one.proposal, seq: 7 } }));
  await harness.act(() => { waiting.value = { ...waiting.value, confirm: [a, b, c] }; });
  await tick('a');
  assert.equal(all().textContent, '✓ Confirm 1');
  const now = { ...a, last_seq: 9, version: 99 };
  await harness.act(() => { waiting.value = { ...waiting.value, confirm: [now, b, c] }; });
  assert.equal(all(), null);
  assert.match(root.querySelector('.chat-confirms').textContent, /1 changed since you ticked it/);
  await tick('a');
  await press('.chat-confirm-all');
  await elapse();
  assert.deepEqual(sent.map(([thread, seen]) => [thread, seen]), [['a', 99]]);
  await mounted.unmount();
});

test('a click anywhere on a row that waits opens its thread, one on its buttons does not', async (t) => {
  const harness = await createPreactHarness(t);
  const { WaitingPane } = await harness.importDashboardModule('js/chat-tab-waiting.js');
  const { usePostClicks } = await harness.importDashboardModule('js/chat-tab-post-click.js');
  const opened = [];
  const asks = (id, who) => ({ thread: id, updated_at: '2026-06-16T10:00:00Z', waits_for: { id: who, name: who }, channel: { id: 'ch_1', kind: 'topic', name: 'web' }, first: { id, author: 'agt_a', author_name: 'a', body: id, version: 1 } });
  const on = harness.signals.signal(true);
  const View = () => harness.html`<${WaitingPane} waiting=${{ phase: 'ready', rows: [asks('mine', 'operator'), asks('other', 'agt_b')], confirm: [row('done')] }} actions=${{}} onClick=${usePostClicks(on.value)} onOpen=${(_channel, thread) => opened.push(thread)} />`;
  const { container, unmount } = await harness.mount(harness.html`<${View} />`);
  const press = (target, to = {}, pointerType = 'mouse') => harness.act(() => {
    const send = (type, more) => target.dispatchEvent(Object.assign(new harness.window.Event(type, { bubbles: true, cancelable: true }), { clientX: 10, clientY: 10, button: 0, detail: 1, ...more }));
    harness.window.dispatchEvent(Object.assign(new harness.window.Event('pointerdown'), { clientX: 10, clientY: 10, pointerType }));
    send('click', to);
  });
  for (const line of container.querySelectorAll('.chat-waiting-facts')) await press(line);
  assert.deepEqual(opened, ['mine', 'done', 'other']);
  await press(container.querySelector('.chat-waiting-facts'), { clientX: 40 });
  await press(container.querySelector('.chat-proposed-bare, .chat-proposed'));
  assert.equal(opened.length, 3, 'text is marked, or a button is missed');
  await press(container.querySelector('.chat-waiting-facts'), { clientX: 18 }, 'touch');
  assert.equal(opened.pop(), 'mine', 'a finger moves a little with a tap');
  await harness.act(() => container.querySelector('.chat-waiting-open').click());
  assert.equal(opened.pop(), 'mine', 'the button for the keyboard');
  await harness.act(() => { on.value = false; });
  await press(container.querySelector('.chat-waiting-facts'));
  assert.equal(opened.length, 3, 'switched off');
  await unmount();
});

test('ticks stay while a thread is looked at', async (t) => {
  const harness = await createPreactHarness(t);
  const { createConfirms } = await harness.importDashboardModule('js/chat-tab-confirms.js');
  const { WaitingPane } = await harness.importDashboardModule('js/chat-tab-waiting.js');
  const confirms = createConfirms({ confirm: async () => {} });
  const show = () => harness.mount(harness.html`<${WaitingPane} waiting=${{ phase: 'ready', rows: [], confirm: [row('a'), row('b')] }} confirms=${confirms} actions=${{}} onOpen=${() => {}} />`);
  const first = await show();
  await harness.act(() => { const box = first.container.querySelector('input[name="confirm-a"]'); box.checked = true; box.dispatchEvent(new harness.window.Event('change', { bubbles: true })); });
  await first.unmount();
  const again = await show();
  assert.equal(again.container.querySelector('.chat-confirm-all').textContent, '✓ Confirm 1');
  await again.unmount();
});
