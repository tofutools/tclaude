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
  assert.equal(container.querySelectorAll('[role="option"]').length, 1, 'those used lately are there without it');
  fails = false;
  await harness.act(() => container.querySelector('[role="alert"] button').click());
  await settle();
  assert.equal(container.querySelectorAll('[role="option"]').length, 5);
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
  grid.getBoundingClientRect = () => ({ top: 100 });
  const place = (tops) => { for (const part of grid.querySelectorAll('.chat-emoji-group')) part.getBoundingClientRect = () => ({ top: tops[part.dataset.group] ?? -500 }); };
  const send = (type) => harness.act(async () => { grid.dispatchEvent(new harness.window.Event(type, { bubbles: true })); await wait(); });
  place({ Smileys: 160, People: 400 });
  await send('scroll');
  assert.equal(marked(), 'Smileys', 'also while those used lately are above it');
  place({ Smileys: -200, People: 90 });
  await send('scroll');
  assert.equal(marked(), 'People');
  // A click counts while it scrolls there, wherever that ends.
  await harness.act(() => container.querySelector('.chat-emoji-groups [title="Smileys"]').click());
  assert.equal(marked(), 'Smileys');
  await send('scroll');
  assert.equal(marked(), 'Smileys');
  await send('pointerdown');
  await send('scroll');
  assert.equal(marked(), 'People');
  const input = container.querySelector('input');
  input.value = 'eyes';
  await harness.act(() => input.dispatchEvent(new harness.window.Event('input', { bubbles: true })));
  assert.equal(marked(), '', 'none while one searches');
  await unmount();
});
