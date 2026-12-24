// Pictures in web terminals (dashboard/js/terminal-images.js).

import test from 'node:test';
import assert from 'node:assert/strict';
import {
  MARK_INDEX, attachTerminalImages, createGraphicsFilter, createImageStore, placeholderRuns, setTerminalImages,
} from '../dashboard/js/terminal-images.js';

const enc = (s) => new TextEncoder().encode(s);
const dec = (b) => new TextDecoder().decode(b);
const settle = () => new Promise((resolve) => setImmediate(resolve));
const mark = (n) => String.fromCodePoint([...MARK_INDEX.keys()][n]);
const HOLD = '\u{10eeee}';

function png(width, height) {
  const bytes = new Uint8Array(24);
  bytes.set([0x89, 0x50, 0x4e, 0x47]);
  const view = new DataView(bytes.buffer);
  view.setUint32(16, width);
  view.setUint32(20, height);
  return btoa(String.fromCharCode(...bytes));
}

function bufferOf(rows) {
  return {
    viewportY: 0,
    getLine: (y) => rows[y] && {
      length: rows[y].length,
      getCell: (x) => ({
        getChars: () => rows[y][x].chars, getFgColor: () => rows[y][x].fg ?? -1, isFgDefault: () => rows[y][x].fg === undefined,
      }),
    },
  };
}
const text = (s) => [...s].map((chars) => ({ chars }));

test('kitty\'s table of row and column marks is complete', () => {
  assert.equal(MARK_INDEX.size, 297);
  assert.equal(MARK_INDEX.get(0x305), 0);
  assert.equal(MARK_INDEX.get(0x30d), 1);
  assert.equal(MARK_INDEX.get(0x1d244), 296);
});

test('graphics sequences leave the output wherever it is split, and every other byte stays', () => {
  const stream = enc('a\x1b[1mé\x1b_Ga=T,i=7;QUJD\x1b\\b\x1b_other\x1b\\c\x1b\x1b[0m\x1bPx\x1b\\\x1b_Ga=d,d=I,i=7\x1b\\end');
  const want = 'a\x1b[1mé' + 'b\x1b_other\x1b\\c\x1b\x1b[0m\x1bPx\x1b\\' + 'end';
  for (let step = 1; step <= stream.length; step++) {
    const commands = [];
    const feed = createGraphicsFilter((keys, payload) => commands.push([keys, payload]));
    let out = '';
    const parts = [];
    for (let i = 0; i < stream.length; i += step) parts.push(feed(stream.slice(i, i + step)));
    out = dec(Uint8Array.from(parts.flatMap((p) => [...p])));
    assert.equal(out, want, `chunks of ${step}`);
    assert.deepEqual(commands, [[{ a: 'T', i: '7' }, 'QUJD'], [{ a: 'd', d: 'I', i: '7' }, '']]);
  }
});

test('plain output passes through as the same array', () => {
  const bytes = enc('plain');
  assert.equal(createGraphicsFilter(() => {})(bytes), bytes);
});

test('pictures are stored whole or in chunks, replaced, resized and deleted by id', async () => {
  let changes = 0;
  const closed = [];
  let n = 0;
  const store = createImageStore({
    onChange: () => { changes++; },
    decode: async () => { const name = ++n; return { name, close: () => closed.push(name) }; },
  });
  store.command({ a: 'T', U: '1', f: '100', i: '5', c: '4', r: '2' }, png(40, 20));
  await settle();
  assert.deepEqual([store.get(5).cols, store.get(5).rows, changes], [4, 2, 1]);
  const data = png(8, 8);
  store.command({ a: 'T', f: '100', i: '6', c: '1', r: '1', m: '1' }, data.slice(0, 8));
  store.command({ m: '1' }, data.slice(8, 16));
  assert.equal(store.size, 1, 'incomplete');
  store.command({ m: '0' }, data.slice(16));
  await settle();
  assert.equal(store.size, 2);
  store.command({ a: 'p', i: '5', c: '8', r: '4' }, '');
  assert.equal(store.get(5).cols, 8);
  store.command({ a: 'p', i: '4294967295' }, ''); // Claude Code sends these
  store.command({ a: 'T', f: '100', i: '5', c: '4', r: '2' }, png(40, 20));
  await settle();
  assert.deepEqual(closed, [1], 'the replaced picture is freed');
  store.command({ a: 'd', d: 'I', i: '5' }, '');
  assert.equal(store.get(5), undefined);
  store.dispose();
  assert.deepEqual(closed, [1, 3, 2]);
});

test('a delete that overtakes the decoding wins, and unusable pictures are ignored', async () => {
  const store = createImageStore({ onChange: () => {}, decode: async () => ({ close() {} }) });
  store.command({ a: 'T', f: '100', i: '5' }, png(4, 4));
  store.command({ a: 'd', d: 'i', i: '5' }, '');
  store.command({ a: 'T', f: '100', i: '6' }, png(100000, 100000));
  store.command({ a: 'T', f: '100', i: '7' }, btoa('not a picture, but long enough to look at'));
  store.command({ a: 'T', f: '100', i: '8', t: 'f' }, btoa('/etc/passwd'));
  store.command({ a: 'T', f: '100', i: '9' }, '%%%');
  await settle();
  assert.equal(store.size, 0);
});

test('placeholder cells are grouped into runs, with left-out marks continuing the cell before', () => {
  const at = (r, c, fg, high) => ({ chars: HOLD + mark(r) + (c === undefined ? '' : mark(c)) + (high === undefined ? '' : mark(high)), fg });
  const runs = placeholderRuns(bufferOf([
    [...text('ab'), at(0, 0, 9), at(0, 1, 9), at(0, undefined, 9), { chars: HOLD, fg: 9 }, ...text('|')],
    [...text('ab'), at(1, 2, 9), at(1, 3, 9), at(0, 0, 10), at(0, 1, 10, 2)],
    text('plain'),
  ]), 3);
  assert.deepEqual(runs, [
    { id: 9, x: 2, y: 0, length: 4, col: 0, row: 0 },
    { id: 9, x: 2, y: 1, length: 2, col: 2, row: 1 },
    { id: 10, x: 4, y: 1, length: 1, col: 0, row: 0 },
    { id: 2 * 0x1000000 + 10, x: 5, y: 1, length: 1, col: 1, row: 0 },
  ]);
});

function fakeTerm(rows) {
  const drawn = [];
  const ctx = new Proxy({}, { get: (_, name) => (...args) => drawn.push([name, ...args]), set: () => true });
  const listeners = [];
  const nodes = [];
  const documentRef = {
    defaultView: { devicePixelRatio: 1 },
    createElement: () => { const node = { style: {}, setAttribute() {}, getContext: () => ctx, remove() { nodes.splice(nodes.indexOf(node), 1); } }; return node; },
  };
  const screen = { clientWidth: 60, clientHeight: 40, append: (node) => nodes.push(node) };
  const on = (fn) => { listeners.push(fn); return { dispose: () => listeners.splice(listeners.indexOf(fn), 1) }; };
  const term = {
    rows: rows.length, cols: rows[0].length, options: {}, buffer: { active: bufferOf(rows) },
    element: { querySelector: () => screen }, onRender: on, onResize: on,
  };
  return { term, documentRef, drawn, listeners, nodes };
}

test('off, output is untouched; on, a picture is drawn over its cells and all is released on dispose', async (t) => {
  t.after(() => setTerminalImages(false));
  const cell = (r, c) => ({ chars: HOLD + mark(r) + mark(c), fg: 3 });
  const fake = fakeTerm([[...text(' '), cell(0, 0), cell(0, 1), ...text('   ')], [...text(' '), cell(1, 0), cell(1, 1), ...text('   ')]]);
  const frames = [];
  const images = attachTerminalImages(fake.term, {
    documentRef: fake.documentRef, requestFrame: (fn) => frames.push(fn), cancelFrame: () => {},
    decode: async () => ({ width: 20, height: 40, close() {} }),
  });
  const sequence = enc(`x\x1b_Ga=T,U=1,q=2,f=100,i=3,c=2,r=2,p=1;${png(20, 40)}\x1b\\y`);
  setTerminalImages(false);
  assert.equal(images.feed(sequence), sequence);
  for (const fn of fake.listeners) fn();
  assert.equal(frames.length, 0, 'no picture, no work per render');

  setTerminalImages(true);
  assert.equal(dec(images.feed(sequence)), 'xy');
  await settle();
  frames.shift()();
  assert.equal(fake.nodes.length, 1);
  const draws = fake.drawn.filter(([name]) => name === 'drawImage').map((d) => d.slice(2));
  assert.deepEqual(draws, [[10, 0, 20, 40], [10, 0, 20, 40]], 'both rows clip the same placed picture');

  images.dispose();
  assert.equal(fake.nodes.length, 0);
  assert.equal(fake.listeners.length, 0);
});
