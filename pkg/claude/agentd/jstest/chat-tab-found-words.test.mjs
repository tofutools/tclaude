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
