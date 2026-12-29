// js/chat-spoiler-text.js: the same cases as agentwire's TestChatWithoutSpoilers.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';
import { withoutSpoilers } from '../dashboard/js/chat-spoiler-text.js';

test('what is covered is left out of a short text', async () => {
  const cases = JSON.parse(await readFile(new URL('../../agentwire/testdata/chat_spoilers.json', import.meta.url)));
  for (const { text, short } of cases) assert.equal(withoutSpoilers(text), short, text);
});

test('odd texts take no time', () => {
  const many = 100_000;
  const began = performance.now();
  for (const text of [`*${'\t\t*'.repeat(many)}`, `>${' >'.repeat(many)}`, `${'- '.repeat(many)}\`\`\`x`, `${'> '.repeat(many)}spoiler>`, `${'||a '.repeat(many)}`, `${'`'.repeat(many)}||a||`, `spoiler>${' '.repeat(many)}x`]) withoutSpoilers(`${text}\`\`\` ||a|| spoiler>`);
  assert.ok(performance.now() - began < 5000, `${performance.now() - began} ms`);
});

test('a post covers its words, a part of its own and its files until they are opened', async (t) => {
  const harness = await createPreactHarness(t);
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { postLine, postShort } = await harness.importDashboardModule('js/chat-tab-model.js');
  const files = [{ id: 'f1', filename: 'keeper.png', url: '/f1', previewable: true, size_bytes: 9 }, { id: 'f2', filename: 'ending.md', url: '/f2', size_bytes: 9 }];
  const show = async (body, more = {}) => (await harness.mount(harness.html`<${PostRow} post=${{ id: 'po_1', seq: 1, author: 'agt_a', author_name: 'ann', created_at: '2026-01-01T10:00:00Z', body, mentions: [], ...more }} onThread=${() => {}} />`)).container;
  const click = (at) => harness.act(() => { at.dispatchEvent(new harness.window.Event('click', { bubbles: true, cancelable: true })); });

  const words = await show('The thief is ||the **old** keeper https://a.example/x||. Run `a || b`, or\n\n    ||in code||\n');
  const cover = words.querySelector('.chat-cover');
  assert.equal(cover.getAttribute('aria-label'), 'Spoiler, show');
  assert.ok(!/keeper|old|example/.test(words.querySelector('.chat-text').textContent));
  assert.match(words.textContent, /a \|\| b/);
  assert.match(words.querySelector('pre').textContent, /\|\|in code\|\|/);
  await click(cover);
  assert.equal(words.querySelector('.chat-uncovered').textContent, 'the old keeper https://a.example/x');
  assert.equal(words.querySelector('.chat-uncovered strong').textContent, 'old');

  const crossed = await show('See ||**one|| two** three');
  assert.ok(!/one/.test(crossed.querySelector('.chat-text').textContent), 'marks that do not fit together cover more, not less');

  const named = await show('[see](https://a.example "||secret||") ![||secret||](https://a.example/x.png)');
  assert.ok(!/secret/.test(named.querySelector('.chat-text').innerHTML), 'a title and a description');
  const quote = await show('I named you:\n\n> Look.\n> spoiler> the ending\n> He **did** it.');
  assert.ok(!/did/.test(quote.textContent));
  await click(quote.querySelector('.chat-spoiler-head'));
  assert.equal(quote.querySelector('.chat-spoiler-in').textContent.trim(), 'He did it.');

  const post = 'Level 3 is ready.\nspoiler> the ending\nHe ||did|| it.\nspoiler<\nTell me.';
  const fold = await show(post, { files });
  const head = fold.querySelector('.chat-spoiler-head');
  assert.match(head.textContent.replace(/\s+/g, ' '), /Spoiler: the ending · text, 1 picture, 1 file/);
  assert.equal(fold.querySelector('img'), null, 'not loaded yet');
  assert.ok(!/did|keeper\.png|ending\.md/.test(fold.textContent));
  assert.match(fold.textContent, /Tell me\./);
  await click(head);
  assert.ok(fold.querySelector('.chat-spoiler-in img'));
  assert.match(fold.querySelector('.chat-spoiler-in').textContent, /ending\.md/);
  assert.ok(!/did/.test(fold.textContent), 'covered words in there stay covered');
  await click(head);
  assert.equal(fold.querySelector('img'), null);

  assert.equal(postLine({ body: '||He did it||, I think', files }), '(spoiler), I think');
  assert.equal(postShort({ body: post, files }).text, 'Level 3 is ready.\nSpoiler: the ending\nTell me.');
});
