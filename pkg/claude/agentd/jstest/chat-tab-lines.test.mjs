import test from 'node:test';
import assert from 'node:assert/strict';
import { backspace, before, closeBox, codeDone, cut, enter, escape, lineBreak, opens, place, readLines, remove, settle, tab, widen, withoutLastItems } from '../dashboard/js/chat-tab-lines.js';

// | is the cursor, and two of them a selection.
const read = (marked) => { const from = marked.indexOf('|'); const to = marked.lastIndexOf('|'); return { text: marked.replaceAll('|', ''), from, to: to > from ? to - 1 : from }; };
const show = (answer) => (answer ? `${answer.text.slice(0, answer.at)}|${answer.text.slice(answer.at)}` : null);
const run = (key, ...more) => (marked) => { const { text, from } = read(marked); return show(key(text, from, ...more)); };
const kinds = (text) => readLines(text).map((line) => line.kind + (line.depth || '')).join(' ');
const table = (key, rows) => { for (const [from, to] of rows) assert.equal(key(from), to, JSON.stringify(from)); };

test('what the lines are', () => {
  for (const [text, want] of [
    ['a\n```js\nb\n\n```\nc', 'text fence code code end text'],
    ['```\nb', 'opening open'], ['```\n```', 'opening open'], ['````\n```\n````', 'fence code end'],
    ['- a\n  b\n  - c\n    d\n- e\n\nf', 'item more item1 more1 item gap text'],
    [' - a\n- b', 'item item'], ['text\n- ', 'text item'], ['text\n2. a', 'text text'], ['text\n1. a\n2. b', 'text item item'],
    ['- a\nb', 'item more'], ['- a\n\n- b', 'item blank item'], ['> a\n\nb', 'quote gap text'],
    ['- ```\n  - no\n  ```\n- b', 'item more more item'], ['\\- a', 'text'], ['-a\n1.5 b\n#x', 'text text text'],
    ['> a\nb\n\nc', 'quote quote gap text'], ['> a\n# b', 'quote text'], ['> ```\nb', 'quote text'],
    [' ```\n- a\n ```\nb', 'open open open text'], ['- a\n ```\nb', 'item opening open'],
  ]) assert.equal(kinds(text), want, JSON.stringify(text));
});

test('Enter: code, lists and quotes go on, and end when there is nothing in them', () => {
  table(run(enter), [
    ['plain|', null],
    ['```\n  a|\n```', '```\n  a\n  |\n```'],
    ['```\na\n|\n```', '```\na\n\n|\n```'],
    ['```\na\n\n|\n```', '```\na\n```\n|'],
    ['```\na\n\n|\n```\nb', '```\na\n```\n|b'],
    ['```js|', '```js\n|\n```'],
    ['- a|', '- a\n- |'], ['- a| b', '- a\n- |b'], ['1. a|\n2. b', '1. a\n2. |\n3. b'],
    ['9. a|\n10. b\n    c', '9. a\n10. |\n11. b\n    c'],
    ['- [x] a|', '- [x] a\n- [ ] |'],
    ['- a\n  b|', '- a\n  b\n- |'],
    ['- a\n- |', '- a\n\n|'], ['- |', '|'], ['- a\n- |\n- b', '- a\n\n|\n- b'],
    ['- a\n  - |', '- a\n- |'], ['1. a\n   - |', '1. a\n2. |'],
    ['> a|', '> a\n> |'], ['> a\n> |', '> a\n\n|'],
  ]);
  const { text, from, to } = read('- a|bc\n- d|e');
  assert.equal(show(enter(text, from, to)), '- a\n- |e');
});

test('Shift+Enter stays in the item', () => {
  table(run(lineBreak), [['- a|', '- a\n  |'], ['10. a|b', '10. a\n    |b'], ['plain|', 'plain\n|'], ['> a|', '> a\n> |'], ['```\na|\n```', '```\na\n|\n```'], ['```\n  a\n\n|\n```', '```\n  a\n\n\n|\n```'], ['```\n  a|\n```', '```\n  a\n  |\n```'], ['- a\n  |', '- a\n  \n  |']]);
});

test('Backspace takes the sign away, and goes back into what is above', () => {
  table(run(backspace), [
    ['- a|', null], ['- |a', '|a'], ['- b\n- |a', '- b\n\n|a'],
    ['- a\n- |', '- a\n\n|'], ['- a\n\n|', '- a|'], ['- a\n\n|b', '- a|b'], ['- a\n  - |', '- a\n- |'],
    ['- a\n  |b', '- a|b'], ['> |a', '|a'],
    ['```\n|\n```', '|'], ['x\n```js\n|a\nb\n```\ny', 'x\n|a\nb\ny'],
    ['```\na\n```\n|', '```\na|\n```'], ['```\na\n```\n|b', '```\na|\n```\nb'], ['a\n|b', null],
  ]);
});

test('Delete at the end of a line', () => {
  table(run(remove), [['- a|\n- b', '- a|b'], ['1. a|\n2. b\n3. c', '1. a|b\n2. c'], ['- a|\n\nb', '- a|b'], ['```\na|\n```', '```\na|\n```'], ['x|\n```\na\n```', 'x\n```\n|a\n```'], ['|\n```\na\n```', '```\n|a\n```'], ['a|b', null], ['a|\nb', null]]);
});

test('Tab and Shift+Tab move an item with all that is under it', () => {
  table(run(tab), [
    ['- a\n- b|', '- a\n  - b|'], ['- a|', '- a|'], ['- a\n  - b|', '- a\n  - b|'], ['plain|', null],
    ['1. a\n2. b|\n3. c', '1. a\n   1. b|\n2. c'], ['1. a\n   1. x\n2. b|', '1. a\n   1. x\n   2. b|'],
    ['- a\n- b|\n  more\n  - c', '- a\n  - b|\n    more\n    - c'], ['- a\n- b\n  more|', '- a\n  - b\n    more|'],
    ['```\n|a\n```', '```\n  |a\n```'],
  ]);
  table(run(tab, true), [
    ['- a|', null], ['- a\n  - b|', '- a\n- b|'], ['1. a\n   1. b|\n   2. c\n2. d', '1. a\n2. b|\n   1. c\n3. d'], ['```\n   a|\n```', '```\n a|\n```'],
  ]);
});

test('Tab in a further line, where a number gets shorter, keeps the cursor and every letter', () => {
  table(run(tab), [['9. a\n10. b\n    c|', '9. a\n   1. b\n      c|'], ['9. a\n10. b\n    c|\n11. d', '9. a\n   1. b\n      c|\n10. d']]);
  const { text, from } = read('- a\n1000. b|\nlazy');
  assert.match(tab(text, from).text, /lazy$/);
});

test('Enter sends from a block of code, without the empty lines at its end', () => {
  for (const [marked, want] of [
    ['```\na|\n```', '```\na\n```'], ['```\na\n|\n```', '```\na\n```'], ['```\n|a\n\nb\n\n  \n```\nbelow', '```\na\n\nb\n```\nbelow'],
    ['```\na\n\n```\n```\nb|\n\n```', '```\na\n\n```\n```\nb\n```'], ['hi\n```\n\n|\n```', 'hi\n```\n\n```'], ['- a\n  ```\n  b|\n  ```', '- a\n  ```\n  b\n  ```'],
    ['```js\n\n|\n```\n', '```js\n\n```\n'], ['a|\n```\nb\n```', null], ['```\na\n```\n|', null], ['- a|', null], ['|', null],
  ]) {
    const { text, from } = read(marked);
    assert.equal(codeDone(text, from), want, JSON.stringify(marked));
  }
});

test('nothing in a block closes it, and the cursor is never in one of its ends', () => {
  table(run(enter), [['````\n```|js\n````', '`````\n```\n|js\n`````'.replaceAll('`````', '````')]]);
  table(run(enter), [['```\n~~~|js\n```', '````\n~~~\n|js\n````']]);
  table(run(tab, true), [['```\n    ```|\n```', '````\n  ```|\n````']]);
  const settled = (marked) => { const { text, from } = read(marked); return show(settle({ text, at: from })); };
  table(settled, [['```\nb\n```|', '```\nb\n```\n|'], ['```\nb\n```|\nc', '```\nb\n```\n|c'], ['```\nb\n|```\n- c', '```\nb\n```\n- |c'], ['|- a', '- |a'], ['a|', 'a|']]);
  table(run(remove), [['- a|\n\n```\nx\n```', '- a\n\n```\n|x\n```']]);
  const { text, from } = read('- a\n|\n```\nx\n```');
  assert.equal(show({ text, at: place(readLines(text), from) }), '- a\n\n```\n|x\n```');
});

test('three ` open a block, and close it at the end of a line', () => {
  const opensAt = (marked) => { const { text, from } = read(marked); return opens(text, from); };
  assert.equal(opensAt('x\n``|\n```\na\n```'), true);
  assert.equal(opensAt('x ``|'), false);
  assert.equal(opensAt('```\n``|\n```'), false);
  table(run(closeBox), [
    ['```\na\n``|\n```', '```\na\n```\n|'], ['```\na``|\n```', '```\na\n```\n|'], ['```\na``|\nb\nc\n```\nd', '```\na\n```\n|b\nc\nd'],
    ['```\n``|\n```', '```\n\n```\n|'], ['```\na\n``|\n```\nd', '```\na\n```\n|d'], ['```\n``|a\n```', null], ['``|', null],
  ]);
  assert.equal(widen('```js\nx\n```', 0, ['a', '```', 'b']), '````');
  assert.equal(widen('```js\nx\n```', 0, ['```js']), '```');
});

test('a block that loses one end loses the other', () => {
  const less = (marked) => { const { text, from, to } = read(marked); return show(cut(text, from, to)); };
  table(less, [
    ['a|b\n```\nc|d\n```\ne', 'a|d\ne'], ['```\na|b\n```\nc|d', 'a|d'], ['a|\n```\nb\n```\n|c', 'a|c'], ['|```\nb\n```|', '|'],
    ['```\na|b\nc|d\n```', '```\na|d\n```'], ['a|b|c', 'a|c'],
  ]);
});

test('Ctrl+Z after a list began leaves its sign', () => {
  table(run(escape), [['- |', '\\- |'], ['  * |', '  \\* |'], ['1. |', '1\\. |'], ['a|', null]]);
  assert.equal(readLines('1\\. a')[0].escaped, 1);
});

test('the cursor never stands in a sign', () => {
  const put = (marked, old) => { const { text, from } = read(marked); return show({ text, at: place(readLines(text), from, old) }); };
  assert.equal(put('|- a', null), '- |a');
  assert.equal(put('a\n```|\nb\n```', 0), 'a\n```\n|b\n```');
  assert.equal(put('a\n|```\nb\n```', 6), 'a|\n```\nb\n```');
  assert.equal(put('```\nb\n|```\nc', 0), '```\nb\n```\n|c');
  assert.equal(put('```\nb\n|```', 0), '```\nb|\n```');
  assert.equal(put('- a\n|\nb', 0), '- a\n\n|b');
  assert.equal(put('- a\n|\nb', 5), '- a|\n\nb');
  const left = (marked) => { const { text, from } = read(marked); const at = before(readLines(text), from); return at === null ? null : show({ text, at }); };
  assert.equal(left('- a\n- |b'), '- a|\n- b');
  assert.equal(left('- |b'), null);
  assert.equal(left('```\na\n```\n|b'), '```\na|\n```\nb');
});

test('an empty item at the end is not sent', () => {
  for (const [text, want] of [
    ['a\n- ', 'a'], ['a\n* ', 'a'], ['a\n1. ', 'a'], ['a\n- [ ] ', 'a'], ['- a\n  - ', '- a'], ['- a\n- \n- ', '- a'], ['a\n- \n\n', 'a'], ['- ', ''],
    ['a\n- b', 'a\n- b'], ['- \n- b', '- \n- b'], ['a\n-', 'a\n-'], ['a\n5. ', 'a\n5. '], ['```\n- \n```', '```\n- \n```'], ['```\n- ', '```\n- '], ['a', 'a'], ['', ''],
  ]) assert.equal(withoutLastItems(text), want, JSON.stringify(text));
});

test('a long text is read fast', () => {
  const text = Array.from({ length: 4000 }, (_, i) => `${spacesOf(i % 4)}- item ${i} with some words\n${'-'.repeat(200)}`).join('\n');
  const began = performance.now();
  readLines(text);
  assert.ok(performance.now() - began < 500, `${performance.now() - began} ms`);
});
const spacesOf = (n) => ' '.repeat(n);
