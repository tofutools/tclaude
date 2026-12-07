import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

// A decision with three different images, a diff and a Markdown note: every
// file must show, each from its own route, and only Download downloads.
function decision(extra = {}) {
  const file = (id, filename, kind = {}) => ({
    id, filename, url: `/api/human-messages/42/attachments/${id}`, size_bytes: 2048 * id, content_type: kind.type || 'image/png', ...kind.flags,
  });
  return {
    id: 42, from_agent: 'agt_x', from_title: 'designer', subject: 'Which layout?', body: 'Three layouts, screens attached.',
    options: ['A: cards', 'B: one meter', 'C: costs first'], recommended: 1,
    attachments: [
      file(1, 'layout-a.png', { flags: { previewable: true } }),
      file(2, 'layout-b.png', { flags: { previewable: true } }),
      file(3, 'layout-c.png', { flags: { previewable: true } }),
      file(4, 'spec.diff', { type: 'text/x-diff' }),
      file(5, 'notes.md', { type: 'text/markdown', flags: { markdown: true } }),
    ],
    ...extra,
  };
}

function recorder() {
  const requests = [];
  const fetchImpl = async (url, init = {}) => {
    requests.push({ url, body: init.body ? JSON.parse(init.body) : null });
    return { ok: true, status: 200, text: async () => '{"dismissed":1}', json: async () => ({}) };
  };
  const notes = [];
  return { requests, fetchImpl, notify: (text, error) => notes.push({ text, error }), notes };
}

test('the compact preview shows every image as a thumbnail, counts the other files, and links nothing', async (t) => {
  const harness = await createPreactHarness(t);
  const { DecisionPreview, previewOptions, filesLabel, decisionFiles } = await harness.importDashboardModule('js/decision-form.js');
  const { fetchImpl, notify, requests } = recorder();
  const opened = [];
  const four = decision();
  four.attachments.splice(3, 0, { id: 6, filename: 'mobile.png', url: '/api/human-messages/42/attachments/6', previewable: true });
  const view = await harness.mount(harness.html`<${DecisionPreview} decision=${four} fetchImpl=${fetchImpl} notify=${notify}
    from="designer" onOpen=${(attachment) => opened.push(attachment?.filename ?? null)} />`);
  const card = view.container.querySelector('.decision-preview');
  const thumbs = [...card.querySelectorAll('.decision-thumb img')].map((img) => img.getAttribute('src'));
  assert.deepEqual(thumbs, ['/api/human-messages/42/attachments/1', '/api/human-messages/42/attachments/2', '/api/human-messages/42/attachments/3'],
    'three thumbnails, each its own image');
  assert.equal(card.querySelector('.decision-thumb-more').textContent, '+1');
  assert.match(card.querySelector('.decision-thumb-files').textContent, /2 files/);
  assert.equal(card.querySelector('a'), null, 'nothing on the card is a link');
  assert.equal(filesLabel(decisionFiles(four)), '4 images, 2 files');

  await harness.act(() => card.querySelectorAll('.decision-thumb')[1].click());
  await harness.act(() => card.querySelector('.decision-thumb-more').click());
  await harness.act(() => harness.getByRole(card, 'button', { name: /Open/ }).click());
  await harness.act(() => card.querySelector('.decision-preview-question').click());
  assert.deepEqual(opened, ['layout-b.png', null, null, null], 'a thumbnail opens the form on itself; the rest on the decision');

  const { picked, more } = previewOptions(four);
  assert.deepEqual(picked.map((option) => option.label), ['A: cards', 'B: one meter']);
  assert.equal(more, 1);
  assert.match(card.querySelector('.decision-preview-more').textContent, /\+1 more/);
  await harness.act(async () => { harness.getByRole(card, 'button', { name: /A: cards/ }).click(); await new Promise((r) => setTimeout(r, 0)); });
  assert.deepEqual(requests.at(-1), { url: '/api/human-messages/reply', body: { id: 42, choice: 1, body: '' } });
  await view.unmount();
});

test('the full form shows every file, opens the attachment viewer across the images, and sends the pick with a note', async (t) => {
  const harness = await createPreactHarness(t);
  const { DecisionForm } = await harness.importDashboardModule('js/decision-form.js');
  const { fetchImpl, notify, requests, notes } = recorder();
  const done = [];
  const view = await harness.mount(harness.html`<${DecisionForm} decision=${decision()} fetchImpl=${fetchImpl} notify=${notify}
    from="designer" onDone=${(sent) => done.push(sent)} onLater=${() => done.push('later')} />`);
  const form = view.container.querySelector('.decision-form');
  assert.match(form.querySelector('.decision-form-files .ui-eyebrow').textContent, /3 images, 2 files/);
  const tiles = [...form.querySelectorAll('.decision-tile img')].map((img) => img.getAttribute('src'));
  assert.deepEqual(tiles, [1, 2, 3].map((id) => `/api/human-messages/42/attachments/${id}`), 'a tile per image, never the same one twice');
  const files = [...form.querySelectorAll('.decision-file')];
  assert.deepEqual(files.map((row) => row.querySelector('strong').textContent), ['spec.diff', 'notes.md']);
  assert.deepEqual(files.map((row) => row.querySelector('a[download]').getAttribute('href')),
    ['/api/human-messages/42/attachments/4', '/api/human-messages/42/attachments/5'], 'Download is the only link, per file');
  assert.equal(files[0].querySelector('button'), null, 'a diff has no viewer: Download only');
  assert.ok(harness.getByRole(files[1], 'button', { name: 'View' }), 'a Markdown file opens the document viewer');
  assert.equal(form.querySelectorAll('a').length, 2, 'no other link in the form');

  // A tile opens Messages' media viewer, stepping across the images.
  await harness.act(() => form.querySelectorAll('.decision-tile')[1].click());
  const viewer = () => harness.document.querySelector('.image-preview-dialog');
  assert.ok(viewer(), 'the attachment viewer opens');
  assert.match(viewer().querySelector('h2').textContent, /layout-b\.png/);
  assert.match(viewer().querySelector('.attachment-preview-position').textContent, /2 of 3/);
  await harness.act(() => harness.getByRole(viewer(), 'button', { name: 'Next attachment' }).click());
  assert.match(viewer().querySelector('h2').textContent, /layout-c\.png/);
  await harness.act(() => harness.getByRole(viewer(), 'button', { name: 'Close image preview' }).click());
  assert.equal(viewer(), null);

  // Options are radio cards: the recommendation marked, 1-9 pick one, Send
  // sends the pick and the note.
  const choices = [...form.querySelectorAll('.decision-choice')];
  assert.equal(choices.length, 3);
  assert.ok(choices[0].querySelector('.decision-rec'), 'the recommended option is marked');
  const send = form.querySelector('.decision-send');
  assert.equal(send.disabled, true, 'Send waits for a pick');
  await harness.act(() => harness.fireEvent(form, 'keydown', { key: '3' }));
  assert.ok(choices[2].classList.contains('selected'));
  await harness.act(() => harness.fireEvent(choices[1].querySelector('input'), 'change'));
  assert.ok(choices[1].classList.contains('selected'), 'a click on a card picks it too');
  const note = form.querySelector('textarea.decision-note');
  await harness.input(note, 'keep B colours');
  await harness.act(() => harness.fireEvent(note, 'keydown', { key: '1' }));
  assert.ok(choices[1].classList.contains('selected'), 'digits typed in the note stay in the note');
  await harness.act(async () => { send.click(); await new Promise((r) => setTimeout(r, 0)); });
  assert.deepEqual(requests.at(-1), { url: '/api/human-messages/reply', body: { id: 42, choice: 2, body: 'keep B colours' } });
  assert.deepEqual(done, ['B: one meter']);
  assert.match(notes.at(-1).text, /Sent “B: one meter” to designer/);
  await view.unmount();
});

test('the form opens in a dialog on the page, and Dismiss withdraws the decision', async (t) => {
  const harness = await createPreactHarness(t);
  const { openDecisionForm } = await harness.importDashboardModule('js/decision-form.js');
  const { fetchImpl, notify, requests } = recorder();
  let closed = 0;
  const image = decision().attachments[2];
  await harness.act(() => { openDecisionForm({ decision: decision(), fetchImpl, notify, from: 'designer', view: image, onClosed: () => { closed += 1; } }); });
  const dialog = harness.document.querySelector('#decision-form-modal');
  assert.ok(dialog, 'the dialog is on the page');
  assert.match(dialog.textContent, /Which layout\?/);
  assert.match(dialog.textContent, /Decision from designer/);
  assert.match(harness.document.querySelector('.image-preview-dialog h2').textContent, /layout-c\.png/, 'a clicked thumbnail opens the viewer on it');
  await harness.act(() => harness.getByRole(harness.document.querySelector('.image-preview-dialog'), 'button', { name: 'Close image preview' }).click());
  await harness.act(async () => { dialog.querySelector('.decision-dismiss').click(); await new Promise((r) => setTimeout(r, 0)); });
  assert.deepEqual(requests.at(-1), { url: '/api/human-messages/dismiss', body: { ids: [42], reason: '' } });
  assert.equal(harness.document.querySelector('#decision-form-modal'), null, 'it closes once dismissed');
  assert.equal(closed, 1);
});

test('a note typed in the dialog is asked about before a close drops it, and one form opens at a time', async (t) => {
  const harness = await createPreactHarness(t);
  const { openDecisionForm } = await harness.importDashboardModule('js/decision-form.js');
  const { fetchImpl, notify } = recorder();
  const asked = [];
  let answer = false;
  const confirm = async () => { asked.push(1); return answer; };
  await harness.act(() => { openDecisionForm({ decision: decision(), fetchImpl, notify, confirm }); });
  await harness.act(() => { openDecisionForm({ decision: decision({ id: 43 }), fetchImpl, notify, confirm }); });
  assert.equal(harness.document.querySelectorAll('#decision-form-modal').length, 1, 'a second open keeps the first');
  const dialog = harness.document.querySelector('#decision-form-modal');
  const form = dialog.querySelector('.decision-form');
  assert.equal(form.dataset.decision, '42');
  await harness.input(form.querySelector('textarea.decision-note'), 'half a thought');
  await harness.act(async () => { harness.getByRole(form, 'button', { name: 'Later' }).click(); await new Promise((r) => setTimeout(r, 0)); });
  assert.equal(asked.length, 1, 'Later asks about the note');
  assert.ok(harness.document.querySelector('#decision-form-modal'), 'kept when the operator keeps it');
  answer = true;
  await harness.act(async () => { harness.getByRole(form, 'button', { name: 'Later' }).click(); await new Promise((r) => setTimeout(r, 0)); });
  assert.equal(asked.length, 2);
  assert.equal(harness.document.querySelector('#decision-form-modal'), null, 'closed once discarding is confirmed');
  await harness.act(() => { openDecisionForm({ decision: decision({ id: 43 }), fetchImpl, notify, confirm }); });
  assert.equal(harness.document.querySelector('#decision-form-modal .decision-form').dataset.decision, '43', 'a new one opens after it closed');
  await harness.act(async () => { harness.getByRole(harness.document.querySelector('#decision-form-modal'), 'button', { name: 'Later' }).click(); await new Promise((r) => setTimeout(r, 0)); });
  assert.equal(harness.document.querySelector('#decision-form-modal'), null, 'an untouched form closes without asking');
  assert.equal(asked.length, 2);
});

test('digits pressed in the attachment viewer leave the picked option alone', async (t) => {
  const harness = await createPreactHarness(t);
  const { DecisionForm } = await harness.importDashboardModule('js/decision-form.js');
  const { fetchImpl, notify } = recorder();
  const view = await harness.mount(harness.html`<${DecisionForm} decision=${decision()} fetchImpl=${fetchImpl} notify=${notify} />`);
  const form = view.container.querySelector('.decision-form');
  await harness.act(() => harness.fireEvent(form, 'keydown', { key: '1' }));
  await harness.act(() => form.querySelector('.decision-tile').click());
  const viewer = harness.document.querySelector('.image-preview-dialog');
  await harness.act(() => harness.fireEvent(viewer, 'keydown', { key: '3' }));
  assert.ok(form.querySelectorAll('.decision-choice')[0].classList.contains('selected'), 'still the first option');
  await view.unmount();
});
