// A copied picture that moves: its original takes the place of the still that the
// browser put on the clipboard.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const text = (words) => [...words].map((letter) => letter.charCodeAt(0));
const FRAME = [0x21, 0xf9, 4, 0, 10, 0, 0, 0, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0, 2, 2, 0x44, 1, 0];
const gif = (frames) => new Uint8Array([...text('GIF89a'), 1, 0, 1, 0, 0, 0, 0, ...Array(frames).fill(FRAME).flat(), 0x3b]);
const chunk = (name, body = []) => [0, 0, 0, body.length, ...text(name), ...body, 0, 0, 0, 0];
const png = (...chunks) => new Uint8Array([0x89, ...text('PNG\r\n\x1a\n'), ...chunk('IHDR', Array(13).fill(0)), ...chunks.flat()]);
const STILL = png(chunk('IDAT', [1]));
const webp = (flags) => new Uint8Array([...text('RIFF'), 0, 0, 0, 0, ...text('WEBPVP8X'), 10, 0, 0, 0, flags, 0, 0, 0, 0, 0]);

const load = async (t) => {
  const harness = await createPreactHarness(t);
  globalThis.DOMParser ||= harness.window.DOMParser;
  return { harness, its: await harness.importDashboardModule('js/chat-tab-original.js') };
};
// A browser makes the body itself, LinkeDOM does not.
const html = (words) => ({ getData: (type) => (type === 'text/html' ? words && `<html><head></head><body>${words}</body></html>` : '') });

test('which pictures move, by their bytes', async (t) => {
  const { its } = await load(t);
  assert.deepEqual([gif(2), webp(2), png(chunk('acTL', Array(8).fill(0)), chunk('IDAT', [1])), new Uint8Array([0, 0, 0, 28, ...text('ftypavis')])].map(its.moves), [true, true, true, true]);
  assert.deepEqual([gif(1), webp(0x10), STILL, new Uint8Array([0, 0, 0, 28, ...text('ftypavif')]), new Uint8Array(text('GIF8')), new Uint8Array()].map(its.moves), Array(6).fill(false));
});

test('only HTML that is one picture has an address', async (t) => {
  const { its } = await load(t);
  const one = '<meta charset="utf-8"><img src="https://pics.example/a.gif?x=1&amp;y=2" alt="a cat">';
  assert.equal(its.copiedFrom(html(one)), 'https://pics.example/a.gif?x=1&y=2');
  assert.equal(its.copiedFrom(html('<!--StartFragment--><a href="/x"><img src="data:image/gif;base64,AA=="></a><!--EndFragment-->')), 'data:image/gif;base64,AA==');
  for (const other of ['', '<p>words</p>', `${one}${one}`, `<p>words ${one}</p>`, '<img src="file:///etc/passwd">', '<img src="/relative.gif">', '<img src="javascript:alert(1)">', '<img src="blob:https://a/b">', '<img>']) {
    assert.equal(its.copiedFrom(html(other)), '', other);
  }
  assert.equal(its.copiedFrom(undefined), '');
});

test('the original is asked for only when it can be needed, and taken only when it moves', async (t) => {
  const { its } = await load(t);
  const still = { file: new File([STILL], 'image.png', { type: 'image/png' }), name: 'image.png' };
  const asked = [];
  const from = (bytes) => async (address) => { asked.push(address); return new Blob([bytes]); };
  const got = await its.movingOriginal(still, 'https://pics.example/a', from(gif(3)));
  assert.deepEqual([got.name, got.type, got.size], ['image.gif', 'image/gif', gif(3).length]);
  assert.equal(await its.movingOriginal(still, 'https://pics.example/b', from(gif(1))), null, 'it does not move');
  assert.equal(await its.movingOriginal(still, 'https://pics.example/c', from(new Uint8Array(text('<html></html>')))), null, 'no picture');
  assert.deepEqual(asked, ['https://pics.example/a', 'https://pics.example/b', 'https://pics.example/c']);
  const moving = { file: new File([gif(2)], 'a.gif', { type: 'image/gif' }), name: 'a.gif' };
  assert.equal(await its.movingOriginal(moving, 'https://pics.example/d', from(gif(2))), null);
  assert.equal(asked.length, 3, 'a file that moves already is not fetched again');
});

test('a data: address and a picture of the chat itself are read by the page, no other address of the dashboard', async (t) => {
  const { its } = await load(t);
  const still = { file: new File([STILL], 'image.png', { type: 'image/png' }), name: 'image.png' };
  const own = [];
  const daemon = [];
  const run = (address) => its.movingOriginal(still, address, async (at) => { daemon.push(at); return new Blob([gif(2)]); },
    { origin: 'http://127.0.0.1:8123', fetchImpl: async (at) => { own.push(at); return new Response(gif(2)); } });
  const picture = 'http://127.0.0.1:8123/v1/chat/posts/po_1/files/7';
  assert.equal((await run(picture)).type, 'image/gif');
  await run('data:image/gif;base64,AA==');
  await run('http://127.0.0.1:8123/api/shutdown');
  await run('http://127.0.0.1:9000/v1/chat/posts/po_1/files/7');
  assert.deepEqual(own, [picture, 'data:image/gif;base64,AA==']);
  assert.deepEqual(daemon, ['http://127.0.0.1:8123/api/shutdown', 'http://127.0.0.1:9000/v1/chat/posts/po_1/files/7'], 'the daemon refuses these');
});

test('a post that is sent at once waits for the original, and has the still when there is none', async (t) => {
  const { harness } = await load(t);
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  for (const works of [true, false]) {
    const drafts = createDrafts();
    const old = new File([STILL], 'image.png', { type: 'image/png' });
    const moving = new File([gif(2)], 'image.gif', { type: 'image/gif' });
    drafts.addFiles('c', () => [{ id: 1, file: old, name: old.name, size: old.size, url: '' }]);
    let settle;
    drafts.swap('c', { file: old }, new Promise((yes, no) => { settle = () => (works ? yes(moving) : no(new Error('no'))); }), { what: 'Getting it', lost: () => 'A still' });
    assert.equal(drafts.of('c').peek().files[0].note, 'Getting it');
    const posts = [];
    const sending = drafts.send('c', { channel: 'c' }, async (post) => { posts.push(post.files[0].name); throw new Error('down'); });
    assert.equal(drafts.of('c').peek().busy, true);
    assert.deepEqual(posts, []);
    settle();
    await sending;
    assert.deepEqual(posts, [works ? 'image.gif' : 'image.png']);
    const [left] = drafts.of('c').peek().files;
    assert.deepEqual([left.name, left.note], works ? ['image.gif', ''] : ['image.png', 'A still']);
  }
});

test('one that was taken out meanwhile does not come back', async (t) => {
  const { harness } = await load(t);
  const { createDrafts } = await harness.importDashboardModule('js/chat-tab-drafts.js');
  const drafts = createDrafts();
  const old = new File([STILL], 'image.png', { type: 'image/png' });
  drafts.addFiles('c', () => [{ id: 1, file: old, name: old.name, size: old.size, url: '' }]);
  const getting = Promise.resolve(new File([gif(2)], 'image.gif'));
  drafts.swap('c', { file: old }, getting, { what: '', lost: () => '' });
  drafts.addFiles('c', () => []);
  await getting;
  await new Promise((resolve) => setTimeout(resolve));
  assert.deepEqual(drafts.of('c').peek().files, []);
});
