import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const change = { was: '/home/me/git/shop', now: '/home/me/archive/shop' };

test('the question shows both folders, and a plain Enter does not start', async (t) => {
  const harness = await createPreactHarness(t);
  const [{ createShellState }, island, { askStartFolder }] = await Promise.all([
    harness.importDashboardModule('js/shell-state.js'),
    harness.importDashboardModule('js/shell-island.js'),
    harness.importDashboardModule('js/start-folder.js'),
  ]);
  const feedback = createShellState();
  const view = await harness.mount(harness.html`<${island.Confirm} feedback=${feedback} />`);
  let answer;
  await harness.act(() => { answer = askStartFolder('worker', change, (options) => feedback.confirm(options)); });
  const dialog = view.container.querySelector('#confirm-modal');
  assert.equal(dialog.querySelector('#confirm-title').textContent, "worker's start folder leads elsewhere now");
  assert.deepEqual([...dialog.querySelectorAll('dd')].map((row) => row.textContent), [change.was, change.now]);
  const no = dialog.querySelector('#confirm-cancel');
  const yes = dialog.querySelector('#confirm-ok');
  assert.equal(harness.document.activeElement, no);
  assert.equal(no.textContent.trim(), "Don't start");
  assert.equal(yes.className, no.className, 'neither button stands out');
  await harness.act(() => yes.click());
  assert.equal(await answer, true);
});

test('a yes goes back with the folder that was shown, and another change asks anew', async (t) => {
  const harness = await createPreactHarness(t);
  const { withStartFolder } = await harness.importDashboardModule('js/start-folder.js');
  const refusal = (now, decide = true) => Object.assign(new Error('changed'), { code: 'start_folder_changed', startFolder: { was: '/a', now, decide } });
  const sent = [];
  const send = async (accepted) => {
    sent.push(accepted);
    if (accepted === '') throw refusal('/b');
    if (accepted === '/b') throw refusal('/c');
    return 'started';
  };
  const shown = [];
  const say = (answer) => async (options) => { shown.push(options.rows[1][1]); return answer; };
  assert.equal(await withStartFolder('worker', send, say(true)), 'started');
  assert.deepEqual(sent, ['', '/b', '/c']);
  assert.deepEqual(shown, ['/b', '/c']);
  assert.equal(await withStartFolder('worker', send, say(false)), null);
  await assert.rejects(withStartFolder('worker', async () => { throw refusal('/b', false); }, say(true)), /changed/, 'another operator decides');
  await assert.rejects(withStartFolder('worker', async () => { throw new Error('other'); }, say(true)), /other/);
});
