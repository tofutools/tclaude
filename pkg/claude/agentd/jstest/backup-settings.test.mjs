// Tests for the settings on Config › Backups (js/backup-settings.js), through
// the real form: load, what it says, and what a save sends.

import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

async function mountConfig(t, config, extra = { restic_installed: true }) {
  const harness = await createPreactHarness(t);
  const [{ createConfigState }, { ConfigApp }, adapter] = await Promise.all([
    harness.importDashboardModule('js/config-state.js'),
    harness.importDashboardModule('js/config-island.js'),
    harness.importDashboardModule('js/config-form-adapter.js'),
  ]);
  const state = createConfigState({ activeTab: harness.signals.signal('config') });
  const mounted = await harness.mount(harness.html`<${ConfigApp} state=${state} dependencies=${{
    fetchImpl: async () => ({ ok: true, json: async () => ({ raw: JSON.stringify(config), ...extra }) }),
    toast: () => {},
  }} />`);
  t.after(() => mounted.unmount());
  await adapter.loadConfigTab();
  await harness.act(() => {});
  const el = (id) => mounted.container.querySelector(`#cfg-backup-${id}`);
  return {
    el,
    click: async (id) => { await harness.act(() => harness.fireEvent(el(id), 'click')); await harness.act(() => new Promise((r) => setTimeout(r, 0))); },
    saved: () => adapter.assembleConfig().backup,
    shown: (id) => !el(id).hidden,
    type: (id, value) => harness.act(() => { el(id).value = value; harness.fireEvent(el(id), 'input'); }),
    tick: (id, on) => harness.act(() => { el(id).checked = on; harness.fireEvent(el(id), 'change'); }),
    pick: (id, value) => harness.act(() => {
      for (const o of el(id).querySelectorAll('option')) {
        o.selected = o.getAttribute('value') === value;
        if (o.selected) o.setAttribute('selected', ''); else o.removeAttribute('selected');
      }
      harness.fireEvent(el(id), 'change');
    }),
  };
}

const FULL = {
  enabled: true, repository: '/mnt/b', password_command: 'pass show b', every: '2h30m',
  extra_folders: ['~/notes', '~/more'], keep: { hourly: 3, monthly: 1, some_future_keep: 2 }, some_future_key: { kept: true },
  git: { enabled: true, repository: '/mnt/g', every: '30m', push: true, some_future_key: 1 },
};

test('an untouched form saves the block as it was, with what it does not show', async (t) => {
  assert.deepEqual((await mountConfig(t, { backup: FULL })).saved(), FULL);
});

for (const backup of [{ repository: '/b', git: {} }, {}]) {
  test(`an empty block stays, as the file may have more in it than the node sent: ${JSON.stringify(backup)}`, async (t) => {
    assert.deepEqual((await mountConfig(t, { backup })).saved(), backup);
  });
}

test('an untouched form adds no block', async (t) => {
  assert.equal((await mountConfig(t, {})).saved(), undefined);
});

test('switched on, it says what is missing until it is there', async (t) => {
  const page = await mountConfig(t, {});
  const missing = ['repository-missing', 'password-missing'];
  assert.deepEqual(missing.map(page.shown), [false, false], 'nothing is missing while it is off');
  await page.tick('enabled', true);
  assert.deepEqual(missing.map(page.shown), [true, true]);
  await page.type('repository', '/mnt/b');
  await page.type('password-file', '~/pw');
  assert.deepEqual(missing.map(page.shown), [false, false]);
  await page.pick('password-kind', 'command');
  assert.equal(page.shown('password-missing'), true, 'the file does not count for a command');
  assert.deepEqual([page.shown('password-file'), page.shown('password-command')], [false, true]);
  await page.type('password-command', 'pass show b');
  await page.pick('every', 'other');
  await page.type('every-other', '45m');
  assert.deepEqual(page.saved(), { enabled: true, repository: '/mnt/b', password_command: 'pass show b', every: '45m' });
  await page.tick('git-enabled', true);
  assert.equal(page.shown('git-repository-missing'), true);
});

test('how many to keep: none at all is refused, as the daemon would take the defaults', async (t) => {
  const page = await mountConfig(t, {});
  await page.type('keep-hourly', '0');
  assert.deepEqual(page.saved(), { keep: { daily: 7, weekly: 5, monthly: 12 } });
  for (const name of ['daily', 'weekly', 'monthly']) await page.type(`keep-${name}`, '');
  assert.throws(page.saved, /keep at least one/);
});

test('a password in the address, and a missing restic, show a warning', async (t) => {
  const page = await mountConfig(t, {}, { restic_installed: false });
  for (const [address, warns] of [
    ['/mnt/backup-disk/tclaude', false], ['sftp:me@nas:/backups', false], ['s3:https://s3.example.com/bucket', false],
    ['rclone:remote:path', false], ['rest:https://me@host:8000/', false],
    ['rest:https://me:hunter2@host:8000/', true], ['rest:https://me:hun/ter2@host/', true], ['rclone::sftp,host=h,pass=x:path', true],
  ]) {
    await page.type('repository', address);
    assert.equal(page.shown('repository-password'), warns, address);
  }
  assert.equal(page.shown('no-restic'), false, 'not while backups are off');
  await page.type('password-file', '/made-up/key');
  assert.equal(page.shown('no-restic'), true, 'the saved form can run by hand');
  await page.type('password-file', '');
  await page.tick('enabled', true);
  assert.equal(page.shown('no-restic'), true);
});

test('Check again updates the notice and keeps what was typed', async (t) => {
  const node = { restic_installed: false };
  const page = await mountConfig(t, {}, node);
  await page.tick('enabled', true);
  await page.type('repository', '/mnt/b');
  node.restic_installed = true;
  await page.click('check-restic');
  assert.equal(page.shown('no-restic'), false);
  assert.deepEqual(page.saved(), { enabled: true, repository: '/mnt/b' });
});

test('a peer’s page leaves the block alone', async (t) => {
  const page = await mountConfig(t, { backup: { enabled: true, keep: { hourly: 2 } } }, {
    access: { level: 'unrestricted', classes: { local: 'read' } }, redacted: [{ path: 'backup.repository', set: true }],
  });
  assert.deepEqual(page.saved(), { enabled: true, keep: { hourly: 2 } });
  assert.deepEqual(['repository-missing', 'password-missing', 'no-restic'].map(page.shown), [false, false, false], 'withheld is not missing');
});
