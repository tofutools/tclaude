import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const PATH = '/home/a/film.mp4';
const link = (extra = {}) => ({
  start: 4, end: 4 + PATH.length, path: PATH, filename: 'film.mp4', size_bytes: 38 * 1024 * 1024,
  url: '/api/human-messages/7/file-links/0', ...extra,
});

async function load(t) {
  const harness = await createPreactHarness(t);
  return { harness, ...(await harness.importDashboardModule('js/message-text.js')) };
}

function answering(status) {
  const calls = [];
  return { calls, fetchImpl: async (url, init) => { calls.push([init.method, url]); return { ok: status === 200, status }; } };
}

async function settle(harness) {
  for (let i = 0; i < 5; i += 1) await harness.act(() => Promise.resolve());
}

test('a post in the chat has file links too, and no other address is one', async (t) => {
  const { harness, LinkifiedBody } = await load(t);
  for (const [url, links] of [['/api/chat-posts/po_0a1b2c/file-links/3', 1], ['/api/chat-posts/../x/file-links/3', 0], ['https://example.com/api/chat-posts/po_0a/file-links/3', 0]]) {
    const { container } = await harness.mount(harness.html`<${LinkifiedBody} text=${`See ${PATH}`} fileLinks=${[link({ url })]} />`);
    assert.equal(container.querySelectorAll('a').length, links, url);
  }
});

test('only the parts the daemon names are file links; the rest of the text stays', async (t) => {
  const { harness, LinkifiedBody } = await load(t);
  const text = `See ${PATH}, not /etc/passwd. More: https://example.com/x.`;
  const { container } = await harness.mount(harness.html`<${LinkifiedBody} text=${text} fileLinks=${[link()]} />`);
  const anchors = [...container.querySelectorAll('a')];
  assert.deepEqual(anchors.map((a) => a.getAttribute('href')), ['/api/human-messages/7/file-links/0', 'https://example.com/x']);
  assert.equal(container.querySelector('.file-link-size').textContent, '38 MiB');
  assert.equal(container.querySelector('.file-link-path'), null, 'the path is the text already');
  assert.match(container.textContent, /^See ⤓ \/home\/a\/film\.mp4 38 MiB, not \/etc\/passwd\. More: https:\/\/example\.com\/x\.$/);

  const plain = await harness.mount(harness.html`<${LinkifiedBody} text=${text} />`);
  assert.equal(plain.container.textContent, text);
});

test('a labelled link shows its real path, and so does one written through a symlink', async (t) => {
  const { harness, LinkifiedBody } = await load(t);
  const written = `[holiday.jpg](file://${PATH})`;
  const { container } = await harness.mount(harness.html`<${LinkifiedBody} text=${`🎬 ${written}!`}
    fileLinks=${[link({ start: 3, end: 3 + written.length, label: 'holiday.jpg' })]} />`);
  assert.equal(container.querySelector('a').textContent, '⤓ holiday.jpg');
  assert.equal(container.querySelector('.file-link-path').textContent, PATH);
  assert.match(container.textContent, /^🎬 ⤓.*!$/u);

  const other = await harness.mount(harness.html`<${LinkifiedBody} text="/a/b" fileLinks=${[link({ start: 0, end: 4 })]} />`);
  assert.equal(other.container.querySelector('.file-link-path').textContent, PATH);
});

test('a click asks first: a file that is gone or changed says so in place', async (t) => {
  const { harness, FileLink } = await load(t);
  const downloads = [];
  const click = async (status) => {
    const { calls, fetchImpl } = answering(status);
    const { container } = await harness.mount(harness.html`<${FileLink} link=${link()} written=${PATH} fetchImpl=${fetchImpl}
      download=${(...args) => downloads.push(args)} />`);
    const event = new harness.window.Event('click', { bubbles: true, cancelable: true });
    await harness.act(() => container.querySelector('a').dispatchEvent(event));
    await settle(harness);
    assert.equal(event.defaultPrevented, true, 'the browser never opens the route itself');
    assert.deepEqual(calls, [['HEAD', '/api/human-messages/7/file-links/0']]);
    return container.querySelector('[role="alert"]')?.textContent || '';
  };
  assert.match(await click(410), /gone/);
  assert.match(await click(409), /changed since the message was sent/);
  assert.match(await click(500), /could not be read/);
  assert.deepEqual(downloads, []);
  assert.equal(await click(200), '');
  assert.deepEqual(downloads, [['/api/human-messages/7/file-links/0', { filename: 'film.mp4' }]]);
});

test('Play opens the shared viewer for a video that is still there, and only then', async (t) => {
  const { harness, FileLink } = await load(t);
  const mount = (status, extra) => harness.mount(harness.html`<${FileLink} link=${link(extra)} written=${PATH} fetchImpl=${answering(status).fetchImpl} />`);
  const doc = await mount(200, {});
  assert.equal(doc.container.querySelector('.file-link-play'), null);
  const gone = await mount(410, { video: true, content_type: 'video/mp4' });
  await harness.act(() => gone.container.querySelector('.file-link-play').click());
  await settle(harness);
  assert.equal(gone.container.querySelector('video'), null);
  assert.match(gone.container.querySelector('[role="alert"]').textContent, /gone/);
  const film = await mount(200, { video: true, content_type: 'video/mp4' });
  await harness.act(() => film.container.querySelector('.file-link-play').click());
  await settle(harness);
  assert.equal(film.container.querySelector('video').getAttribute('src'), '/api/human-messages/7/file-links/0');
});

test('links that arrive while the message is open appear; odd ones are ignored', async (t) => {
  const { harness, LinkifiedBody } = await load(t);
  const text = `See ${PATH}`;
  const view = await harness.mount(harness.html`<${LinkifiedBody} text=${text} />`);
  assert.equal(view.container.querySelector('a'), null);
  await view.rerender(harness.html`<${LinkifiedBody} text=${text} fileLinks=${[link()]} />`);
  assert.ok(view.container.querySelector('a'));
  for (const bad of [{ url: 'https://example.com/' }, { url: 'javascript:alert(1)' }, { url: '/api/shutdown' }, { end: 999 }, { start: -1 }]) {
    await view.rerender(harness.html`<${LinkifiedBody} text=${text} fileLinks=${[link(bad)]} />`);
    assert.equal(view.container.querySelector('a'), null, JSON.stringify(bad));
    assert.equal(view.container.textContent, text);
  }
});

test('on a peer\'s page nothing the peer sends links this node\'s files', async (t) => {
  const { harness } = await load(t);
  const { DecisionForm } = await harness.importDashboardModule('js/decision-form.js');
  const decision = { id: 7, subject: 'Which?', body: PATH, options: ['A', 'B'], file_links: [link({ start: 0, end: PATH.length, video: true })] };
  const form = () => harness.html`<${DecisionForm} decision=${decision} fetchImpl=${answering(200).fetchImpl} notify=${() => {}} keys=${true} />`;
  const here = await harness.mount(form());
  assert.ok(here.container.querySelector('.file-link'));

  // Its player's keys do not reach the choices underneath.
  const realFetch = globalThis.fetch;
  globalThis.fetch = answering(200).fetchImpl;
  t.after(() => { globalThis.fetch = realFetch; delete globalThis.__tclaudeRemoteNode; });
  await harness.act(() => here.container.querySelector('.file-link-play').click());
  await settle(harness);
  const press = (target) => {
    const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true });
    event.key = '2';
    return harness.act(() => target.dispatchEvent(event));
  };
  await press(here.container.querySelector('video'));
  const before = here.container.querySelectorAll('.decision-choice')[1].className;
  assert.doesNotMatch(before, /selected/);
  await press(here.container.querySelector('.decision-choice'));
  assert.match(here.container.querySelectorAll('.decision-choice')[1].className, /selected/, 'the key works in the form itself');

  globalThis.__tclaudeRemoteNode = { id: 'peer1' };
  const there = await harness.mount(form());
  assert.equal(there.container.querySelector('.file-link'), null);
  assert.match(there.container.textContent, /film\.mp4/);
});

test('a peer\'s message never carries file links here', async (t) => {
  const { harness } = await load(t);
  const { withPeerAttachments } = await harness.importDashboardModule('js/human-attachments.js');
  const message = { id: 7, body: PATH, file_links: [link()] };
  assert.equal(withPeerAttachments('peer1', message).file_links, undefined);
  assert.equal(withPeerAttachments('', message), message);
});
