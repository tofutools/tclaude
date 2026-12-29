// js/chat-tab-waking.js: @silent and @only in a post.
import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const ann = { id: 'agt_a', name: 'ann' };

test('the word stands out only where it counts, and says what it does', async (t) => {
  const harness = await createPreactHarness(t);
  const { PostText } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { WakingNote } = await harness.importDashboardModule('js/chat-tab-waking.js');
  const { PlaceContext } = await harness.importDashboardModule('js/chat-tab-short.js');
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const show = async (body, more = {}, direct = false) => (await harness.mount(harness.html`<${PlaceContext.Provider} value=${{ place: '', direct }}><${PostText} post=${{ id: 'po_1', body, mentions: [], ...more }} /><//><${WakingNote} />`)).container;
  const word = (root) => root.querySelector('.chat-waking');
  for (const body of ['`@silent` is a word', '@silently', '@silent-one hi', '> thanks @silent', '- > @silent', '```\n@silent\n```', '[@silent](https://a.example)']) assert.equal(word(await show(body, { waking: 'silent' })), null, body);
  assert.equal(word(await show('thanks @silent')), null, 'an older post, in which it chose nothing');
  assert.equal(word(await show('thanks @silent', { waking: 'x|y' })), null);
  for (const [body, n] of [['thanks @silent', 1], ['@silent a\n\n- **@silent** b', 2], ['> @silent\n\nyes, @silent', 1], ['> why?\nyes, done @silent', 1], ['# All done @silent', 1]]) assert.equal((await show(body, { waking: 'silent' })).querySelectorAll('.chat-waking').length, n, body);
  const root = await show('Your turn, @Only @ann, as @silent is', { waking: 'only', mentions: [ann] });
  assert.deepEqual([...root.querySelectorAll('.chat-waking')].map((one) => one.textContent), ['@Only']);
  assert.match(root.textContent, /^\s*Your turn, @Only @ann, as @silent is\s*$/);
  assert.equal(root.querySelector('.chat-mention').textContent, '@ann');

  const says = async (...args) => word(await show(...args)).getAttribute('aria-label');
  assert.equal(await says('@only @ann x', { waking: 'only', mentions: [ann] }), '@only: Wakes only the recipients named in this post.');
  assert.equal(await says('@silent x', { waking: 'silent' }), '@silent: Wakes nobody. Agents find this post when they next look.');
  assert.equal(await says('@silent x', { waking: 'silent' }, true), '@silent: For the next turn: it wakes nobody now.');

  const page = await show('look, @only @ann', { waking: 'only', mentions: [ann] });
  const note = () => page.querySelector('.chat-waking-note')?.textContent || '';
  const send = (at, type, init) => harness.act(() => { const event = Object.assign(new harness.window.Event(type, { bubbles: true, cancelable: true }), init); at.dispatchEvent(event); return event; });
  const event = (type, init) => send(word(page), type, init);
  const wait = (ms) => harness.act(() => t.mock.timers.tick(ms));
  await event('pointermove', { pointerType: 'touch', buttons: 0 });
  await wait(1000);
  assert.equal(note(), '', 'a finger does not rest');
  await event('pointermove', { pointerType: 'mouse', buttons: 0 });
  await wait(300);
  assert.equal(note(), 'Wakes only the recipients named in this post.');
  assert.ok(!page.querySelector('.chat-text').textContent.includes('Wakes'), 'it is no part of the post');
  await event('pointerleave', {});
  await wait(5000);
  assert.equal(note(), '');
  await event('click', {});
  assert.notEqual(note(), '');
  await event('keydown', { key: 'Enter' });
  assert.equal(note(), '');
});
