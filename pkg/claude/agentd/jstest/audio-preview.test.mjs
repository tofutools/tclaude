// Audio attachments: an audio card on a message, and the shared media viewer
// with a native <audio> player that never starts on its own. Images and
// videos keep their own paths.
import test from 'node:test';
import assert from 'node:assert/strict';
import { assertSameNode } from './assertions.mjs';
import { createPreactHarness } from './preact-harness.mjs';

const audio = {
  id: 9,
  url: '/api/human-messages/42/attachments/9',
  filename: 'standup.mp3',
  content_type: 'audio/mpeg',
  size_bytes: 3 * 1024 * 1024,
  audio: true,
};
const video = { id: 7, url: '/api/human-messages/42/attachments/7', filename: 'demo.mp4', content_type: 'video/mp4', size_bytes: 10, video: true };
const image = { id: 5, url: '/api/human-messages/42/attachments/5', filename: 'chart.png', content_type: 'image/png', size_bytes: 10, previewable: true };

function stubFetch(t) {
  const savedFetch = globalThis.fetch;
  const requests = [];
  globalThis.fetch = async (url, options) => {
    requests.push({ url, options });
    return { ok: true, status: 200 };
  };
  t.after(() => { globalThis.fetch = savedFetch; });
  return requests;
}

test('an audio attachment opens a native audio player that does not autoplay', async (t) => {
  const harness = await createPreactHarness(t);
  const { AudioAttachmentPreview } = await harness.importDashboardModule('js/video-preview-overlay.js');
  const requests = stubFetch(t);

  const mounted = await harness.mount(harness.html`
    <${AudioAttachmentPreview} messageID=${42} attachment=${audio} surface="messages" />
  `);
  const trigger = mounted.container.querySelector('.audio-preview-trigger');
  assert.ok(trigger, 'an audio file gets a card button');
  assert.equal(trigger.getAttribute('aria-label'), 'Listen to standup.mp3');
  assert.ok(trigger.querySelector('.audio-preview-thumb svg'), 'the card shows the audio glyph');
  assert.equal(trigger.querySelector('img, video, audio'), null, 'and fetches nothing: no thumbnail to break');

  await harness.act(() => { trigger.focus(); trigger.click(); });
  await harness.act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });

  const dialog = mounted.container.querySelector('.audio-preview-overlay [role="dialog"]');
  assert.ok(dialog, 'clicking the card opens the player');
  assert.equal(requests[0].url, audio.url);
  assert.equal(requests[0].options.method, 'HEAD');
  const player = dialog.querySelector('audio.audio-preview-audio');
  assert.ok(player, 'the player is a native <audio>');
  assert.equal(player.getAttribute('src'), audio.url);
  assert.ok(player.hasAttribute('controls'));
  assert.ok(!player.hasAttribute('autoplay'), 'audio never starts by itself');
  assert.equal(player.getAttribute('preload'), 'metadata');
  assert.equal(dialog.querySelector('video, .image-preview-image, .image-preview-footer'), null,
    'no picture and no zoom controls');
  assert.equal(dialog.querySelector('.audio-preview-name').textContent, 'standup.mp3');
  assert.match(dialog.querySelector('.audio-preview-meta').textContent, /^3\.0 MiB$/);
  assert.equal(dialog.querySelector('.image-preview-download').getAttribute('href'), audio.url);
  assert.equal(dialog.querySelector('.image-preview-close').getAttribute('aria-label'), 'Close audio player');

  await harness.act(() => { harness.fireEvent(player, 'error'); });
  assert.match(dialog.querySelector('.image-preview-state').textContent, /can't play this audio/);

  await harness.act(() => { harness.fireEvent(harness.document, 'keydown', { key: 'Escape' }); });
  assert.equal(mounted.container.querySelector('.audio-preview-overlay'), null);
  assertSameNode(harness.document.activeElement, trigger, 'closing restores focus to the card');
  await mounted.unmount();
});

test('each card renders only for its own kind', async (t) => {
  const harness = await createPreactHarness(t);
  const { AudioAttachmentPreview, VideoAttachmentPreview } = await harness.importDashboardModule('js/video-preview-overlay.js');
  const { ImageAttachmentPreview } = await harness.importDashboardModule('js/image-preview-overlay.js');
  const cases = [
    [AudioAttachmentPreview, image], [AudioAttachmentPreview, video],
    [AudioAttachmentPreview, { ...audio, video: true }],
    [VideoAttachmentPreview, audio], [ImageAttachmentPreview, audio],
  ];
  for (const [Component, attachment] of cases) {
    const mounted = await harness.mount(harness.html`<${Component} messageID=${1} attachment=${attachment} />`);
    assert.equal(mounted.container.innerHTML, '', `${Component.name} on ${attachment.filename}`);
    await mounted.unmount();
  }
});

test('the viewer, navigation, mail row and file types know audio', async (t) => {
  const harness = await createPreactHarness(t);
  const { viewerKind } = await harness.importDashboardModule('js/attachment-viewer.js');
  const { previewAttachments, attachmentNavigationStep } = await harness.importDashboardModule('js/attachment-navigation.js');
  const { safeFileType } = await harness.importDashboardModule('js/attachment-source.js');
  const { MessageAttachmentIndicator } = await harness.importDashboardModule('js/mail-parts.js');

  assert.equal(viewerKind(audio), 'media');
  assert.equal(viewerKind(image), 'media');
  assert.equal(viewerKind(video), 'media');
  assert.equal(viewerKind({ filename: 'x.mp3', content_type: 'audio/mpeg' }), '',
    'only the daemon\'s verdict opens the player');
  const doc = { filename: 'notes.txt' };
  assert.deepEqual(previewAttachments([image, doc, audio, video]), [image, audio, video]);
  assert.equal(attachmentNavigationStep({ key: 'ArrowRight' }, true), 0, 'plain arrows seek in a player');
  assert.equal(attachmentNavigationStep({ key: 'ArrowRight', shiftKey: true }, true), 1);
  assert.equal(attachmentNavigationStep({ key: 'ArrowRight' }, false), 1);

  for (const [name, type] of [['a.mp3', 'audio/mpeg'], ['a.m4a', 'audio/mp4'], ['a.aac', 'audio/aac'],
    ['a.ogg', 'audio/ogg'], ['a.oga', 'audio/ogg'], ['a.opus', 'audio/ogg'], ['a.wav', 'audio/wav'],
    ['a.flac', 'audio/flac'], ['a.weba', 'audio/webm'], ['a.webm', 'video/webm'], ['a.mid', '']]) {
    assert.equal(safeFileType(name), type, name);
  }

  const mounted = await harness.mount(harness.html`<${MessageAttachmentIndicator} attachments=${[audio, { ...audio, id: 10 }, image, video, doc]} />`);
  const row = mounted.container.querySelector('.mail-row-attachments');
  assert.equal(row.getAttribute('aria-label'), '1 file, 1 image, 1 video, 2 audio files');
  assert.ok(row.querySelector('[data-type="audio"] svg'));
  await mounted.unmount();
});

test('decision summaries name audio as audio, not images', async (t) => {
  const harness = await createPreactHarness(t);
  const { filesLabel } = await harness.importDashboardModule('js/decision-form.js');
  const { arrivalText } = await harness.importDashboardModule('js/decision-arrival.js');
  assert.equal(filesLabel({ media: [image, audio, { ...audio, id: 10 }], files: [{ filename: 'a.txt' }] }),
    '1 image, 2 audio files, 1 file');
  const decision = { id: 3, subject: 'Which take?', options: ['A', 'B'], attachments: [audio] };
  assert.equal(arrivalText([decision], () => 'lead').sub, 'lead asks · 2 options · 1 audio file');
});
