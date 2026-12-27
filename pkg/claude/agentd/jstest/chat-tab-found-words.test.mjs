// js/chat-tab-found-words.js: which words of a text a search marks.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

test('what is marked is what the search finds', async (t) => {
  const { placesIn, wordsOf } = await (await createPreactHarness(t)).importDashboardModule('js/chat-tab-found-words.js');
  const marked = (q, text) => placesIn(text, wordsOf(q)).map(([from, to]) => text.slice(from, to));
  assert.deepEqual(marked('menu', 'The Menu, two menus and a submenu'), ['Menu', 'menus'], 'the beginning of the last word');
  assert.deepEqual(marked('menu closes', 'menus close; the menu closes'), ['menu', 'closes'], 'the others whole');
  assert.deepEqual(marked('the', 'The theme'), ['The'], 'short ones whole');
  assert.deepEqual(marked('"blue or green"', 'blue, or green or blue'), ['blue, or green']);
  assert.deepEqual(marked('cafe strasse', 'Das CAFÉ in der Straße'), ['CAFÉ']);
  assert.deepEqual(marked('ship', '🚢 İ ships'), ['ships'], 'behind what is longer in small letters');
  assert.deepEqual(marked('a+b.c', 'x a+b.c y'), ['a+b.c'], 'its signs are no pattern');
  assert.equal(wordsOf(' "" +'), null);
});

test('only the text of a post is searched, and a word goes over what is drawn in it', async (t) => {
  const harness = await createPreactHarness(t);
  const { placesIn, textOf, wordsOf } = await harness.importDashboardModule('js/chat-tab-found-words.js');
  const { h } = harness.preact;
  const { container } = await harness.mount(h('div', {}, h('p', {}, 'Merge the ', h('b', {}, 'bran'), 'ch'), h('p', {}, 'es'),
    h('pre', {}, h('code', {}, h('span', {}, 'git'), ' copy'), h('button', {}, 'Copy'))));
  const { text, pieces } = textOf(container);
  const marked = (q) => placesIn(text, wordsOf(q)).map(([from, to]) => text.slice(from, to));
  assert.deepEqual(marked('merge branch'), ['Merge', 'branch'], 'two paragraphs are not one word');
  assert.deepEqual(marked('copy'), ['copy'], 'not the button');
  assert.ok(pieces.every(({ node, start }) => text.slice(start, start + node.data.length) === node.data));
});
