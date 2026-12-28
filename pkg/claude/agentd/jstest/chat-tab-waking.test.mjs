// js/chat-tab-waking.js: @silent and @only at the start of a post.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const ann = { id: 'agt_a', name: 'ann' }, bob = { id: 'agt_b', name: 'bob' }, operator = { id: 'operator', name: 'operator' };

test('the word stands out only where it counts, and says what it does', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostText } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { PlaceContext } = await harness.importDashboardModule('js/chat-tab-short.js');
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const show = async (body, more = {}, direct = false) => (await harness.mount(harness.html`<${PlaceContext.Provider} value=${{ place: '', direct }}><${PostText} post=${{ body, mentions: [], ...more }} /><//>`)).container;
  const word = (root) => root.querySelector('.chat-waking');
  for (const body of ['hello @silent', '`@silent` is a word', '@silently', '@only-one hi', '> @only @ann', 'first\n\n@silent second', '```\n@silent\n```']) assert.equal(word(await show(body)), null, body);
  const root = await show('@Only @ann look\n\n@only here it is text', { mentions: [ann] });
  assert.equal(root.querySelectorAll('.chat-waking').length, 1);
  assert.equal(word(root).textContent, '@Only');
  assert.match(root.textContent, /^\s*@Only @ann look\s*@only here it is text\s*$/);
  assert.equal(root.querySelector('.chat-mention').textContent, '@ann');

  const says = async (...args) => word(await show(...args)).getAttribute('aria-label');
  assert.equal(await says('@only @ann @bob x', { mentions: [ann, bob, operator] }), '@only: Wakes only those named here: ann, bob.');
  assert.equal(await says('@only x?', { question: { to: bob } }), '@only: Wakes only those named here: bob.');
  assert.equal(await says('@only @operator x', { mentions: [operator] }), '@only: Wakes no agent, as it names none.');
  assert.equal(await says('@silent x'), '@silent: Wakes nobody. Agents find this post when they next look.');
  assert.equal(await says('@silent x', {}, true), '@silent: For the next turn: it wakes nobody now.');

  const note = () => root.querySelector('.chat-waking-note')?.textContent || '';
  const event = (type, init) => harness.act(() => { word(root).dispatchEvent(Object.assign(new harness.window.Event(type, { bubbles: true, cancelable: true }), init)); });
  await event('pointermove', { pointerType: 'touch', buttons: 0 });
  await harness.act(() => t.mock.timers.tick(1000));
  assert.equal(note(), '', 'a finger does not rest');
  await event('pointermove', { pointerType: 'mouse', buttons: 0 });
  await harness.act(() => t.mock.timers.tick(300));
  assert.equal(note(), 'Wakes only those named here: ann.');
  await event('pointerleave', {});
  await harness.act(() => t.mock.timers.tick(5000));
  assert.equal(note(), '');
  await event('click', {});
  assert.notEqual(note(), '');
  await event('keydown', { key: 'Enter' });
  assert.equal(note(), '');
});
