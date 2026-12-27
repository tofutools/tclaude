// js/chat-tab-reactions.js and js/chat-tab-emoji.js: reactions on a post, and the picker.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const me = { id: 'operator', name: 'operator' };
const ann = { id: 'agt_a', name: 'ann' };
const bob = { id: 'agt_b', name: 'bob' };
const memory = () => { const kept = {}; return { kept, getItem: (key) => kept[key] ?? null, setItem: (key, value) => { kept[key] = value; } }; };
const LIST = [{ group: 'Smileys', emojis: [['😀', 'grinning', 'smile happy'], ['😄', 'smile', 'joy']] }, { group: 'People', emojis: [['👍', '+1 thumbsup', 'approve ok'], ['👀', 'eyes', 'look see']] }];
const wait = () => new Promise((done) => { setTimeout(done); });

async function load(t) {
  const harness = await createPreactHarness(t);
  // The tests' DOM draws no frames: one comes at once after what runs.
  const { requestAnimationFrame: frame, cancelAnimationFrame: cancel } = globalThis;
  Object.assign(globalThis, { requestAnimationFrame: (run) => setTimeout(run), cancelAnimationFrame: clearTimeout });
  t.after(() => Object.assign(globalThis, { requestAnimationFrame: frame, cancelAnimationFrame: cancel }));
  return { harness, ...await harness.importDashboardModule('js/chat-tab-reactions.js'), ...await harness.importDashboardModule('js/chat-tab-emoji.js') };
}
const said = (reactions) => reactions.map(({ emoji, who }) => `${emoji} ${who.map(({ id }) => id).join('+')}`);

test('a click shows at once, and goes again with a message when it is refused', async (t) => {
  const { createReactions } = await load(t);
  const calls = [];
  const notes = [];
  let answer;
  const reactions = createReactions({ prefs: memory(), notify: (...note) => notes.push(note), react: (...call) => { calls.push(call); return new Promise((resolve, reject) => { answer = { resolve, reject }; }); } });
  const post = { id: 'po_1', reactions: [{ emoji: '👀', who: [ann] }, { emoji: '✅', who: [me] }] };
  void reactions.toggle(post, '👀');
  void reactions.toggle(post, '✅');
  assert.deepEqual(said(reactions.of(post)), ['👀 agt_a+operator'], 'one added, one taken back');
  answer.reject(new Error('the channel is archived'));
  await wait();
  assert.deepEqual(said(reactions.of(post)), ['👀 agt_a+operator', '✅ operator']);
  assert.deepEqual(notes, [['✅ was not taken back: the channel is archived', true]]);
  assert.deepEqual(calls, [['po_1', '👀', true], ['po_1', '✅', false]]);
});

test('clicks on the same one go to the daemon one after the other, and the last one counts', async (t) => {
  const { createReactions } = await load(t);
  const calls = [];
  const answers = [];
  const reactions = createReactions({ prefs: memory(), react: (id, emoji, on) => { calls.push(on); return new Promise((resolve) => { answers.push(resolve); }); } });
  const post = { id: 'po_1' };
  void reactions.toggle(post, '👀');
  void reactions.toggle(post, '👀');
  assert.deepEqual(calls, [true]);
  answers[0]();
  await wait();
  assert.deepEqual(calls, [true, false]);
  answers[1]();
  await wait();
  assert.deepEqual(reactions.of(post), []);
});

test('the picker adds and never takes back, and remembers what was used', async (t) => {
  const { createReactions, FIRST } = await load(t);
  const prefs = memory();
  const calls = [];
  const reactions = createReactions({ prefs, react: async (...call) => { calls.push(call); } });
  assert.deepEqual(reactions.lately(), FIRST);
  await reactions.add({ id: 'po_1', reactions: [{ emoji: '🪨', who: [me] }] }, '🪨');
  assert.deepEqual(calls, []);
  assert.deepEqual(reactions.lately().slice(0, 2), ['🪨', '👍']);
  assert.equal(createReactions({ prefs, react: async () => {} }).lately()[0], '🪨');
});

test('who reacted, and pills that only say it where one cannot write', async (t) => {
  const { harness, whoReacted, Reactions } = await load(t);
  assert.equal(whoReacted([ann, me, bob]), 'You, ann and bob');
  const post = { id: 'po_1', reactions: [{ emoji: '👀', who: [ann, bob] }] };
  const { container, unmount } = await harness.mount(harness.html`<${Reactions} post=${post} />`);
  assert.equal(container.querySelector('button'), null);
  assert.equal(container.querySelector('.chat-reaction').getAttribute('title'), 'ann and bob reacted with 👀');
  await unmount();
});

test('search finds by name before other words, and arrows keep to the groups’ rows', async (t) => {
  const { findEmojis, step } = await load(t);
  const find = (text) => findEmojis(LIST, text).map(([emoji]) => emoji).join('');
  assert.deepEqual([find('smile'), find(':eyes:'), find('+1'), find('👀'), find('ok'), find('nothing'), find(' ')], ['😄😀', '👀', '👍', '👀', '👍', '', '']);
  // Rows of three: [0 1 2] [3 4] | [5].
  const go = (at, key) => step([5, 1], at, key, 3);
  assert.deepEqual([go(2, 'ArrowDown'), go(4, 'ArrowDown'), go(5, 'ArrowUp'), go(5, 'ArrowDown'), go(0, 'ArrowUp'), go(4, 'ArrowRight'), go(0, 'ArrowLeft')], [4, 5, 3, 5, 0, 5, 0]);
});

test('the picker by keyboard, and again after the list did not come', async (t) => {
  const { harness, EmojiPicker } = await load(t);
  const picked = [];
  let fails = true;
  const get = async () => { if (fails) throw new Error('no answer'); return LIST; };
  const { container, unmount } = await harness.mount(harness.html`<${EmojiPicker} lately=${['👍']} load=${get} onPick=${(emoji) => picked.push(emoji)} />`);
  const settle = () => harness.act(wait);
  await settle();
  assert.match(container.querySelector('[role="alert"]').textContent, /no answer/);
  await harness.act(() => container.querySelector('.chat-emoji-groups [title="Flags"]').click());
  assert.equal(container.querySelector('.chat-emoji-groups [aria-current]').title, 'Smileys', 'there is nothing to go to yet');
  const options = () => [...container.querySelectorAll('[role="option"]')].filter((one) => one.style.display !== 'none').length;
  assert.equal(options(), 1, 'those used lately are there without it');
  fails = false;
  await harness.act(() => container.querySelector('[role="alert"] button').click());
  await settle();
  assert.equal(options(), 5);
  const input = container.querySelector('input');
  const press = (key) => harness.act(() => input.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key })));
  await press('ArrowDown');
  await press('ArrowRight');
  assert.equal(container.querySelector('[aria-selected]').textContent, '😄');
  await press('Enter');
  input.value = 'eyes';
  await harness.act(() => input.dispatchEvent(new harness.window.Event('input', { bubbles: true })));
  await press('Enter');
  assert.deepEqual(picked, ['😄', '👀']);
  await unmount();
});

test('the picker marks the category at the top, or the one that was clicked', async (t) => {
  const { harness, EmojiPicker } = await load(t);
  const { container, unmount } = await harness.mount(harness.html`<${EmojiPicker} lately=${['👍']} load=${async () => LIST} onPick=${() => {}} />`);
  await harness.act(wait);
  const marked = () => [...container.querySelectorAll('.chat-emoji-groups [aria-current="true"]')].map((one) => one.title).join();
  const grid = container.querySelector('.chat-emoji-grid');
  const send = (type) => harness.act(async () => { grid.dispatchEvent(new harness.window.Event(type, { bubbles: true })); await wait(); });
  grid.scrollTop = 20;
  await send('scroll');
  assert.equal(marked(), 'Smileys', 'also while those used lately are above it');
  // Each group has one row here: 34 px, and 28 for its name.
  grid.scrollTop = 2 * 62 - 5;
  await send('scroll');
  assert.equal(marked(), 'People');
  // A click counts while it scrolls there, wherever that ends.
  await harness.act(() => container.querySelector('.chat-emoji-groups [title="Smileys"]').click());
  assert.equal(marked(), 'Smileys');
  await send('scroll');
  assert.equal(marked(), 'Smileys');
  grid.scrollTop = 2 * 62;
  await send('pointerdown');
  await send('scroll');
  assert.equal(marked(), 'People');
  const input = container.querySelector('input');
  input.value = 'eyes';
  await harness.act(() => input.dispatchEvent(new harness.window.Event('input', { bubbles: true })));
  assert.equal(marked(), '', 'none while one searches');
  await unmount();
});

const many = (group, count) => ({ group, emojis: Array.from({ length: count }, (_, n) => [`${group[0]}${n}`, `${group.toLowerCase()}_${n}`, '']) });

test('the picker has rows for what is near, which stay as one goes elsewhere', async (t) => {
  const { harness, EmojiPicker } = await load(t);
  const LONG = [many('Smileys', 180), many('People', 400), many('Flags', 270)];
  const { container, unmount } = await harness.mount(harness.html`<${EmojiPicker} lately=${['👍']} load=${async () => LONG} onPick=${() => {}} />`);
  const settle = () => harness.act(wait);
  await settle();
  const grid = container.querySelector('.chat-emoji-grid');
  let measured = 0;
  for (const one of [grid, ...grid.querySelectorAll('*')]) one.getBoundingClientRect = () => { measured += 1; return { top: 0 }; };
  const cells = [...grid.querySelectorAll('*')];
  const shown = () => [...grid.querySelectorAll('[role="option"]')].filter((one) => one.style.display !== 'none').map((one) => one.textContent);
  assert.ok(cells.length < 330, `${cells.length} elements for 851 emojis`);
  assert.equal(grid.firstElementChild.style.height, `${62 + 708 + 1558 + 1048}px`, 'the list is as high as all of them');
  await harness.act(() => container.querySelector('.chat-emoji-groups [title="Flags"]').click());
  assert.equal(grid.scrollTop, 62 + 708 + 1558);
  assert.ok(['F0', 'F100', 'P399'].every((one) => shown().includes(one)), 'it is there with the click, and what is around it');
  assert.equal(grid.querySelector('[role="option"][aria-label="flags 0"]').parentNode.style.top, `${62 + 708 + 1558 + 28}px`);
  assert.deepEqual([...grid.querySelectorAll('*')], cells, 'and nothing was put into the page or taken out');
  assert.equal(grid.querySelector('[hidden]'), null, 'as this would style the page again');
  assert.equal(measured, 0);
  // The arrows go on from the one that is chosen, wherever the list was scrolled to.
  const input = container.querySelector('input');
  assert.equal(input.getAttribute('aria-activedescendant'), null, 'it is not in the page');
  await harness.act(() => input.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key: 'ArrowDown' })));
  await settle();
  const chosen = container.querySelector('[aria-selected]');
  assert.equal(chosen.textContent, 'S0');
  assert.equal(input.getAttribute('aria-activedescendant'), chosen.id);
  assert.equal(grid.scrollTop, 62);
  await unmount();
});

test('emojis are drawn once, a few in each frame, those in sight first', async (t) => {
  const { harness } = await load(t);
  const { createPainter } = await harness.importDashboardModule('js/chat-tab-emoji-draw.js');
  let time = 0;
  const drawn = [];
  const pen = (canvas) => ({ measureText: () => ({}), fillText(text) { drawn.push(text); time += 3; canvas.text = text; }, clearRect() { canvas.has = []; }, drawImage(from) { (canvas.has ||= []).push(from.text); } });
  const element = () => { const canvas = { getContext: () => pen(canvas) }; return canvas; };
  globalThis.OffscreenCanvas = class { getContext() { return pen(this); } transferToImageBitmap() { return { text: this.text, close() {} }; } };
  globalThis.getComputedStyle = () => ({ fontFamily: 'x', color: 'red' });
  t.after(() => { delete globalThis.getComputedStyle; delete globalThis.OffscreenCanvas; });
  const frames = [];
  const rests = [];
  const painter = createPainter({ grid: { scrollTop: 100, clientWidth: 90 }, row: 34, columns: 3, now: () => time, frame: (fn) => frames.push(fn), idle: (fn) => rests.push(fn) });
  const above = element();
  const sight = element();
  painter.at(100);
  painter.paint(above, ['a', 'b', 'c'], 0);
  painter.paint(sight, ['d', 'e', 'f'], 100);
  painter.ahead(['a', 'z']);
  await Promise.resolve();
  assert.deepEqual(drawn, ['d', 'e', 'f'], 'as many as the time allows');
  assert.deepEqual(sight.has, ['d', 'e', 'f']);
  frames.shift()();
  assert.deepEqual(drawn.slice(3), ['a', 'b', 'c']);
  rests.pop()({ timeRemaining: () => 50 });
  assert.deepEqual(drawn.slice(6), ['z'], 'and none twice');
  const again = element();
  painter.paint(again, ['z', 'a', 'd'], 50);
  await Promise.resolve();
  assert.deepEqual(again.has, ['z', 'a', 'd']);
  assert.equal(drawn.length, 7);
  // Rows are used again: one that has to wait is empty, and not what it was before.
  painter.at(0);
  painter.paint(sight, ['g', 'h', 'i'], 0);
  painter.paint(again, ['j', 'k', 'l'], 34);
  assert.deepEqual([sight.has, again.has], [[], []]);
  await Promise.resolve();
  assert.deepEqual([sight.has, again.has], [['g', 'h', 'i'], []]);
  frames.pop()();
  assert.deepEqual(again.has, ['j', 'k', 'l']);
});
