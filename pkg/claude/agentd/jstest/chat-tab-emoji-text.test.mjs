// js/chat-tab-emoji-text.js: an emoji in the text of a post, by its name.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const LIST = [{ group: 'Smileys', emojis: [['😀', 'grinning', 'smile happy'], ['😄', 'smile', 'joy']] }, { group: 'Things', emojis: [['🎉', 'tada', 'party'], ['👍', '+1 thumbsup', 'yes'], ['🫖', 'teapot', 'tea']] }];

test('a name is one after : and two letters, not in a word, a time, an address or code', async (t) => {
  const harness = await createPreactHarness(t);
  const { emojiQuery, emojiWritten, emojiChoices } = await harness.importDashboardModule('js/chat-tab-emoji-text.js');
  const query = (text) => emojiQuery(text, text.length)?.query ?? null;
  for (const [text, want] of [[':ta', 'ta'], ['so :ta', 'ta'], ['(:ta', 'ta'], [':+1', '+1'], ['a\n:ta', 'ta'], [':t', null], [':)', null], ['10:30', null], ['at 10:30:15', null], ['http://ab', null], ['ch:web', null], ['x:ta', null],
    ['`:ta', null], ['`a` :ta', 'ta'], ['```\n:ta', null], ['```\n:ta\n```\n:ta', 'ta']]) assert.equal(query(text), want, JSON.stringify(text));
  const written = (text) => emojiWritten(LIST, text, text.length)?.text ?? null;
  assert.equal(written('done :tada:'), 'done 🎉');
  assert.equal(written(':+1:'), '👍');
  assert.equal(written(':Tada:'), '🎉');
  for (const text of [':nothing:', 'a:tada:', '`:tada:', '10:30:']) assert.equal(written(text), null, text);
  assert.deepEqual(emojiChoices(LIST, 'smi').map(({ id, name }) => id + name), ['😄smile', '😀grinning']);
  assert.deepEqual(emojiChoices(LIST, 'smi', ['😀']).map(({ id }) => id), ['😀', '😄'], 'lately used first');
  assert.equal(emojiChoices(LIST, 'thu')[0].name, 'thumbsup', 'by the name that fits');
});

test('the field offers emojis, takes one, and makes one of a whole name', async (t) => {
  const harness = await createPreactHarness(t);
  const { known } = await harness.importDashboardModule('js/chat-tab-emoji-text.js');
  const { ChatTextarea } = await harness.importDashboardModule('js/chat-tab-textarea.js');
  known.value = LIST;
  const text = harness.signals.signal('');
  let sent = 0;
  const Field = () => harness.html`<${ChatTextarea} id="f" value=${text.value} onInput=${(next) => { text.value = next; }} people=${[]} onSubmit=${() => { sent += 1; }} label="Text" />`;
  const own = await harness.mount(harness.html`<${Field} />`);
  const box = own.container.querySelector('textarea');
  box.setSelectionRange = (from, to) => { box.selectionStart = from; box.selectionEnd = to; };
  const type = async (whole) => { for (let n = 1; n <= whole.length; n += 1) await harness.act(() => { box.value = whole.slice(0, n); box.setSelectionRange(n, n); box.dispatchEvent(new harness.window.Event('input', { bubbles: true })); }); };
  const press = (key, more = {}) => harness.act(() => { box.dispatchEvent(Object.assign(new harness.window.Event('keydown', { bubbles: true, cancelable: true }), { key, ...more })); });
  const rows = () => [...own.container.querySelectorAll('[role="option"]')].map((one) => one.textContent.replace(/\s+/g, ' ').trim());
  await type('so :t');
  assert.deepEqual(rows(), []);
  await type('so :te');
  assert.deepEqual(rows(), ['🫖:teapot:']);
  assert.equal(own.container.querySelector('[role="listbox"]').getAttribute('aria-label'), 'Emojis');
  await press('Enter');
  assert.deepEqual([text.value, sent, rows().length], ['so 🫖 ', 0, 0]);
  await type('so :te');
  await press('Escape');
  await type('so :tea');
  assert.equal(rows().length, 1, 'typed anew');
  await press('Escape');
  await harness.act(() => { box.value = 'so :teap'; box.setSelectionRange(8, 8); box.dispatchEvent(new harness.window.Event('input', { bubbles: true })); });
  assert.equal(rows().length, 0, 'closed stays closed for this one');
  await press('Enter');
  assert.equal(sent, 1);
  await type('yes :tada:');
  assert.equal(text.value, 'yes 🎉');
  await type('so :te');
  await press('Enter', { ctrlKey: true });
  assert.deepEqual([text.value, sent], ['so :te', 2], 'Ctrl+Enter sends in spite of the list');
  await own.unmount();
});
