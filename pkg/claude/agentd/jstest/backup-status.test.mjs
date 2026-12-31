// js/backup-status.js: how the backups are doing, in the footer, on the
// Installation page and on a phone.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const NOW = Date.now();
const back = (minutes) => new Date(NOW - minutes * 60_000 - 5_000).toISOString();
const good = (minutes) => ({ on: true, every_seconds: 3600, last_success: back(minutes), last_attempt: back(minutes), files: 41210, bytes: 20.4 * 2 ** 30, seconds: 38, address: '/mnt/disk/tclaude' });
const OFF = { state: 'off', encrypted: { on: false }, git: { on: false } };
const OK = { state: 'ok', about: 'encrypted', encrypted: good(22), git: { ...good(21), address: undefined, credentials: 14 } };
const WARN = { state: 'warn', about: 'encrypted', encrypted: { ...good(26 * 60), last_attempt: back(5), failures: 9, error: 'the backup repository does not exist' }, git: { on: false } };
const RUNNING = { state: 'running', about: 'encrypted', encrypted: { on: true, every_seconds: 3600, started: back(4) }, git: { on: false } };
const NEVER = { state: 'never', about: 'encrypted', encrypted: { on: true, every_seconds: 3600 }, git: { on: false } };
const HELD = { ...OFF, state: 'held', held: { host: 'old-box', backup_time: back(60) } };

async function setup(t) {
  const harness = await createPreactHarness(t);
  const mod = await harness.importDashboardModule('js/backup-status.js');
  return { harness, mod, signal: harness.signals.signal };
}

test('the footer chip shows while backups are on or the machine is held, and opens the part', async (t) => {
  const { harness, mod } = await setup(t);
  const went = [];
  const chip = async (backup) => {
    const m = await harness.mount(harness.html`<${mod.BackupChip} snapshot=${{ backup }} navigate=${(path) => went.push(path)} />`);
    const el = m.container.querySelector('#backup-chip');
    const out = el && [el.textContent, el.getAttribute('data-tone')];
    if (el) await harness.act(() => el.click());
    await m.unmount();
    return out;
  };
  assert.equal(await chip(undefined), null, 'a peer that does not share it');
  assert.equal(await chip(OFF), null);
  assert.deepEqual(await chip(OK), ['Backup 22 min ago', null]);
  assert.deepEqual(await chip(WARN), ['⚠ Backup 26 h ago', 'warn']);
  assert.deepEqual(await chip(NEVER), ['⚠ No backup yet', 'danger']);
  assert.deepEqual(await chip(RUNNING), ['First backup running', null]);
  assert.deepEqual(await chip({ ...RUNNING, state: 'waiting' }), ['First backup due', null]);
  assert.deepEqual(await chip({ state: 'broken', encrypted: { on: false }, git: { on: false } }), ['⚠ Backups stopped', 'warn']);
  assert.deepEqual(await chip(HELD), ['Held after a restore', 'warn']);
  assert.deepEqual(await chip({ ...OK, state: 'warn', about: 'git', git: good(50 * 60) }), ['⚠ Git copy 2 d ago', 'warn'], 'it names the one that is late');
  assert.deepEqual([...new Set(went)], ['/config/backups']);
});

test('the Backups page says how each form is doing', async (t) => {
  const { harness, mod, signal } = await setup(t);
  const snapshot = signal({ backup: OK });
  const m = await harness.mount(harness.html`<${mod.BackupPart} snapshot=${snapshot} />`);
  const read = async (backup) => {
    await harness.act(() => { snapshot.value = { backup }; });
    return [m.container.querySelector('#cfg-install-backups-state').textContent, m.container.textContent.replace(/\s+/g, ' ')];
  };
  let [tag, text] = await read(OK);
  assert.equal(tag, 'OK');
  assert.match(text, /Last good backup 22 minutes ago/);
  assert.match(text, /every hour · 41,210 files, 20\.4 GB · took 38 s/);
  assert.match(text, /Goes to\/mnt\/disk\/tclaude/);
  assert.match(text, /database only, not encrypted\s*14 places look like a credential/);
  [tag, text] = await read(WARN);
  assert.equal(tag, 'Needs attention');
  assert.match(text, /9 failures since then\. The last, .*: the backup repository does not exist/);
  assert.match(text, /Readable Git copyOff/);
  [tag, text] = await read(RUNNING);
  assert.equal(tag, 'Running');
  assert.match(text, /Encrypted backupRunning since .* · every hour/);
  [tag, text] = await read(OFF);
  assert.equal(tag, 'Off');
  assert.match(text, /Nothing is backed up\..*Set it up below\./);
  [tag, text] = await read(HELD);
  assert.equal(tag, 'Held');
  assert.match(text, /a backup of old-box/);
  assert.match(text, /tclaude backup release-hold/);
  [tag, text] = await read(undefined);
  assert.equal(tag, 'Unknown');
  assert.equal(m.container.querySelectorAll('button').length, 0, 'status only');
  await m.unmount();
});

test('the phone\'s card shows only when the operator should look', async (t) => {
  const { harness, mod, signal } = await setup(t);
  const snapshot = signal({ backup: OK });
  let opened = 0;
  const m = await harness.mount(harness.html`<${mod.BackupCard} snapshot=${snapshot} open=${() => { opened++; }} />`);
  const shown = async (backup) => { await harness.act(() => { snapshot.value = { backup }; }); return m.container.textContent; };
  assert.equal(await shown(OK), '');
  assert.equal(await shown(OFF), '');
  assert.equal(await shown(RUNNING), '', 'a first backup that runs is no trouble');
  assert.match(await shown(NEVER), /Switched on, but no backup has worked yet/);
  assert.match(await shown(HELD), /release-hold/);
  assert.match(await shown(WARN), /Last good backup 26 hours ago.*does not exist/);
  await harness.act(() => m.container.querySelector('button').click());
  assert.equal(opened, 1);
  assert.equal(mod.backupNote(mod.backupView({ backup: OK })), '22 min ago');
  assert.equal(mod.backupNote(mod.backupView({ backup: OFF })), 'off');
  await m.unmount();
});

test('Back up now uses saved settings, stays local and waits for verification', async (t) => {
  const { harness, mod, signal } = await setup(t);
  const snapshot = signal({ backup: { ...OFF, manual_encrypted: true } });
  const dirtyPanels = signal(['backups']);
  const m = await harness.mount(harness.html`<${mod.BackupPart} snapshot=${snapshot} dirtyPanels=${dirtyPanels} />`);
  const button = () => m.container.querySelector('#cfg-backup-now');
  assert.ok(button().hasAttribute('disabled'));
  await harness.act(() => { dirtyPanels.value = []; });
  assert.equal(button().hasAttribute('disabled'), false, 'the schedule may be off');
  const update = async (step) => {
    await harness.act(() => {
      snapshot.value = { backup: { ...OK, run: { started: back(2), running: step.phase !== 'done', encrypted: step } } };
    });
  };
  await update({ phase: 'copying', total_bytes: 4096, bytes_done: 2048 });
  assert.ok(button().hasAttribute('disabled'));
  assert.match(m.container.textContent, /50%/);
  await update({ phase: 'finalizing', bytes_done: 4096 });
  assert.doesNotMatch(m.container.textContent, /100%|Complete/);
  await update({ phase: 'done', bytes_done: 4096, files_done: 10, added: 1024 });
  assert.match(m.container.textContent, /10 files processed · 1.0 kB added/);
  assert.equal(button().hasAttribute('disabled'), false);
  await harness.act(() => { snapshot.value = { backup: HELD }; });
  assert.equal(button(), null);
  const peer = await harness.mount(harness.html`<${mod.BackupPart} snapshot=${{backup: OK}} local=${false} />`);
  assert.equal(peer.container.querySelector('#cfg-backup-now'), null);
});

test('three recent runs open in place and the cursor fetches older results only locally', async (t) => {
  const { harness, mod, signal } = await setup(t);
  const snapshot = signal({ backup: OK });
  const urls = [];
  const row = (id) => ({
    id, kind: 'state', started: back(id), destination: '/archive/team', target: '47291ace',
    source: 'scheduled', files: 48, bytes: 42 * 1024, added: 1024, seconds: 4, extra: 2,
    harnesses: ['codex'], warnings: ['Some files could not be read.'], snapshot: 'cb894d18',
  });
  t.mock.method(globalThis, 'fetch', async url => {
    urls.push(url);
    return {ok:true,json: async()=>url.endsWith('before=6')
      ? { runs: [{ ...row(5), problem: 'Permission denied.' }], more: false }
      : { runs: [row(8), row(7), row(6)], more: true }};
  });
  const panel = local => harness.mount(harness.html`<${mod.BackupPart} snapshot=${snapshot} open=${true} local=${local} />`);
  const peer = await panel(false);
  assert.equal(peer.container.querySelector('.backup-history'), null);
  const m = await panel(true);
  await harness.act(async () => { await new Promise(resolve => setImmediate(resolve)); });
  const history = () => m.container.querySelectorAll('.backup-past');
  assert.equal(history().length, 3);
  assert.match(history()[0].textContent, /codex · 2 extra folders/);
  assert.match(history()[0].textContent, /cb894d18/);
  await harness.act(() => m.container.querySelector('.backup-history button').click());
  await harness.act(async () => { await new Promise(resolve => setImmediate(resolve)); });
  assert.equal(history().length, 4);
  assert.match(history()[3].textContent, /Permission denied/);
  assert.doesNotMatch(history()[3].textContent, /cb894d18/);
  assert.equal(m.container.querySelector('.backup-history button'), null);
  assert.deepEqual(urls, ['/api/backups/history', '/api/backups/history?before=6']);
});

test('a rejected or skipped pass still has an outcome even before a journal entry exists', async t => {
  const { harness, mod, signal } = await setup(t);
  const snapshot = signal({ backup: { ...OK, run: { started: back(1), running: false,
    encrypted: { phase: 'failed', error: 'Another backup is running.' }, git: { phase: 'skipped' },
  } } });
  t.mock.method(globalThis, 'fetch', async () => ({ ok: true, json: async () => ({ runs: [] }) }));
  const m = await harness.mount(harness.html`<${mod.BackupPart} snapshot=${snapshot} open=${true} />`);
  assert.match(m.container.textContent, /Last manual run/);
  assert.match(m.container.textContent, /Another backup is running/);
  assert.match(m.container.textContent, /Skipped/);
});
