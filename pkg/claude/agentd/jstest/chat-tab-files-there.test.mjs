import assert from 'node:assert/strict';
import test from 'node:test';
import { createPreactHarness } from './preact-harness.mjs';

const MB = 1024 * 1024;
const picture = { id: 12, filename: 'shop.png', size_bytes: 1000, width: 800, height: 400, previewable: true, url: '/v1/chat/posts/po_1%40laptop/files/12' };

async function draw(t, file, { answer = () => new Response('x'), layout = '', id = 'po_1@laptop', visible = 'visible' } = {}) {
  const harness = await createPreactHarness(t);
  const { PostFiles } = await harness.importDashboardModule('js/chat-tab-files.js');
  const asked = [];
  const before = globalThis.fetch;
  globalThis.fetch = async (url, init) => { asked.push([String(url), init?.headers?.Range || '']); return answer(url); };
  t.after(() => { globalThis.fetch = before; });
  harness.document.documentElement.dataset.layout = layout;
  Object.defineProperty(harness.document, 'visibilityState', { configurable: true, get: () => visible });
  const { container } = await harness.mount(harness.preact.h(PostFiles, { post: { id, files: [file].flat() } }));
  const settle = () => harness.act(() => new Promise((done) => { setTimeout(done, 5); }));
  const click = async (selector) => { await harness.act(() => harness.fireEvent(container.querySelector(selector), 'click')); await settle(); };
  await settle();
  return { harness, container, asked, settle, click, says: () => container.querySelector('.chat-picture-says')?.textContent, src: () => container.querySelector('img')?.getAttribute('src'),
    show: async () => { visible = 'visible'; await harness.act(() => harness.document.dispatchEvent(new harness.window.Event('visibilitychange'))); } };
}

test('a picture from another machine loads once it is seen, and says why when it does not come', async (t) => {
  const { harness, container, asked, settle, click, says, src, show } = await draw(t, picture, {
    visible: 'hidden', answer: () => new Response(JSON.stringify({ code: 'peer_unreachable', error: 'laptop does not answer' }), { status: 424 }),
  });
  assert.equal(src(), undefined, 'nothing in a hidden tab');
  await show();
  assert.equal(src(), picture.url);
  assert.equal(says(), 'Loading…');
  await harness.act(() => harness.fireEvent(container.querySelector('img'), 'error'));
  await settle();
  assert.deepEqual(asked, [[picture.url, 'bytes=0-0']]);
  assert.match(says(), /laptop does not answer Try again/);
  assert.equal(src(), undefined);
  await click('.chat-picture');
  assert.equal(src(), picture.url, 'a click asks again');
  await harness.act(() => harness.fireEvent(container.querySelector('img'), 'load'));
  assert.equal(says(), undefined);
});

test('a large picture waits for a click, on the phone a smaller one too', async (t) => {
  for (const [layout, size, waits] of [['', 5 * MB, false], ['', 11 * MB, true], ['phone', 5 * MB, true], ['phone', MB, false]]) {
    await t.test(`${layout || 'computer'} ${size / MB} MB`, async (inner) => {
      const { click, says, src } = await draw(inner, { ...picture, size_bytes: size }, { layout });
      assert.equal(!src(), waits);
      if (!waits) return;
      assert.match(says(), /^Load, /);
      await click('.chat-picture');
      assert.equal(src(), picture.url);
    });
  }
});

test('Download asks the other machine first', async (t) => {
  const file = { ...picture, filename: 'plan.zip', previewable: false };
  const { container, asked, click } = await draw(t, file, { answer: () => new Response(JSON.stringify({ code: 'file_gone', error: 'The file is not there any more.' }), { status: 410 }) });
  await click('.chat-file-rest button');
  assert.deepEqual(asked, [[file.url, 'bytes=0-0']]);
  assert.match(container.textContent, /The file is not there any more/);
});

test('View asks first too: a machine that is away is no damaged file', async (t) => {
  const file = { ...picture, filename: 'plan.md', previewable: false, markdown: true };
  let away = true;
  const { harness, container, asked, click } = await draw(t, file, { answer: () => (away ? new Response(JSON.stringify({ error: 'laptop does not answer' }), { status: 424 }) : new Response('# The plan')) });
  await click('.chat-file-rest button');
  assert.deepEqual(asked, [[file.url, 'bytes=0-0']]);
  assert.match(container.textContent, /laptop does not answer/);
  assert.equal(harness.document.querySelector('.markdown-preview-stage'), null);
  away = false;
  await click('.chat-file-rest button');
  assert.ok(harness.document.querySelector('.markdown-preview-stage'));
  assert.doesNotMatch(container.querySelector('.chat-file-rest').textContent, /does not answer/);
});

test('a click on a file’s name opens it, as View does', async (t) => {
  const plan = { ...picture, id: 1, filename: 'plan.md', previewable: false, markdown: true };
  for (const [where, layout] of [['here', ''], ['there', ''], ['here', 'phone'], ['there', 'phone']]) {
    await t.test(`${where} ${layout || 'computer'}`, async (inner) => {
      let away = where === 'there';
      const { harness, container, click } = await draw(inner, plan, { id: where === 'there' ? 'po_1@inst_a' : 'po_1', layout, answer: () => (away ? new Response(JSON.stringify({ error: 'laptop does not answer' }), { status: 424 }) : new Response('# The plan')) });
      const name = container.querySelector('button.chat-file-name');
      assert.equal(name.getAttribute('aria-label'), 'View plan.md');
      const [view] = container.querySelectorAll('.chat-file-rest button');
      assert.deepEqual([view.textContent, view.getAttribute('tabindex'), view.getAttribute('aria-hidden')], ['View', '-1', 'true']);
      if (away) {
        await click('.chat-file-name');
        assert.match(container.querySelector('.chat-file-why').textContent, /laptop does not answer/);
        assert.equal(harness.document.querySelector('.markdown-preview-stage'), null);
        away = false;
      }
      await click('.chat-file-name');
      assert.ok(harness.document.querySelector('.markdown-preview-stage'));
    });
  }
});

test('a file without a preview has a plain name, and the icon says what a file is', async (t) => {
  const file = (id, filename, more) => ({ id, filename, size_bytes: 9, url: `/files/${id}`, ...more });
  const { container } = await draw(t, [file(1, 'a.wav', { audio: true, previewable: true }), file(2, 'b.mp4', { video: true, previewable: true }), file(3, 'c.md', { markdown: true }), file(4, 'd.zip'), file(5, 'e.ogg', { content_type: 'audio/ogg' }), { ...file(6, 'f.wav', { audio: true }), url: '' }], { id: 'po_1' });
  assert.deepEqual([...container.querySelectorAll('.chat-file-name')].map((one) => [one.textContent, one.localName]),
    [['🎵 a.wav', 'button'], ['🎬 b.mp4', 'button'], ['📄 c.md', 'button'], ['📄 d.zip', 'span'], ['🎵 e.ogg', 'span'], ['🎵 f.wav', 'span']]);
});

test('a picture that came and cannot be shown goes by its name', async (t) => {
  let state = 'fetching';
  const { harness, container, settle, says, click } = await draw(t, picture, { answer: (url) => new Response(String(url).includes('state') ? JSON.stringify({ state }) : 'x') });
  const breaks = async () => { await harness.act(() => harness.fireEvent(container.querySelector('img'), 'error')); await settle(); };
  await breaks();
  assert.equal(says(), 'It did not come whole. Try again?');
  state = 'here';
  await click('.chat-picture');
  await breaks();
  assert.ok(container.querySelector('.chat-picture img'), 'the line can have broken: once more by itself');
  await breaks();
  assert.equal(container.querySelector('.chat-picture'), null);
  assert.match(container.querySelector('.chat-file').textContent, /shop\.png.*Download/s);
});

test('the viewer says why the next file does not come', async (t) => {
  const files = [1, 2].map((id) => ({ ...picture, id, filename: `${id}.png`, url: `/files/${id}` }));
  let away = false;
  const { harness, container, click, settle } = await draw(t, files, { answer: () => (away ? new Response(JSON.stringify({ error: 'laptop does not answer' }), { status: 424 }) : new Response('x')) });
  await harness.act(() => harness.fireEvent(container.querySelector('img'), 'load'));
  await click('.chat-picture');
  away = true;
  await harness.act(() => harness.fireEvent(harness.document.querySelectorAll('.attachment-preview-step')[1], 'click'));
  await settle();
  const says = harness.document.querySelector('.image-preview-stage').textContent;
  assert.match(says, /laptop does not answer/);
  assert.doesNotMatch(says, /damaged/);
});

test('three pictures load at once, the others after them', async (t) => {
  const files = [1, 2, 3, 4, 5].map((id) => ({ ...picture, id, filename: `${id}.png`, url: `/files/${id}` }));
  const { harness, container, settle } = await draw(t, files);
  const loads = () => [...container.querySelectorAll('img')].map((img) => img.getAttribute('src').slice(7)).join(' ');
  assert.equal(loads(), '1 2 3');
  await harness.act(() => harness.fireEvent(container.querySelector('img'), 'load'));
  await settle();
  assert.equal(loads(), '1 2 3 5');
  await harness.act(() => harness.fireEvent(container.querySelectorAll('img')[1], 'error'));
  await settle();
  assert.equal(loads(), '1 3 4 5', 'one that does not come makes room too');
});

test('a file of this machine is a plain link and picture', async (t) => {
  const { container, asked } = await draw(t, { ...picture, url: '/v1/chat/posts/po_1/files/12' }, { id: 'po_1' });
  assert.equal(container.querySelector('.chat-picture-there'), null);
  assert.ok(container.querySelector('img'));
  assert.deepEqual(asked, []);
});
