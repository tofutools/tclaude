// backup-status.js -- how this machine's backups are doing (docs/backup.md),
// from the snapshot's `backup` (dashboard_backup.go): the footer chip, the
// status on Config › Backups, and on a phone the sheet behind
// More › Backups and the card on top of Now. Status only: backup-settings.js
// sets backups up, and a held machine is released with a command.
//
// The daemon judges (state: off, ok, warn, broken, running, waiting, never or held);
// this only words it.
// Without a `backup` (a peer that does not share it) nothing shows.

import { h } from 'preact';
import htm from 'htm';
import { InstallPart } from './config-installation.js';
import { Button } from './ui-components.js';
import { Card, SheetTitle } from './phone-ui.js';
import { openPhoneSheet } from './phone-sheet.js';

const html = htm.bind(h);

export const BACKUP_PATH = '/config/backups';

const plural = (n, word) => `${n.toLocaleString('en-US')} ${word}${n === 1 ? '' : 's'}`;

// ago is a time as [22, 'minute'], in its largest whole unit up to 48 h.
function ago(iso, now) {
  const min = Math.max(0, Math.floor((now - Date.parse(iso)) / 60_000));
  if (min < 60) return [min, 'minute', 'min'];
  if (min < 48 * 60) return [Math.floor(min / 60), 'hour', 'h'];
  return [Math.floor(min / 1440), 'day', 'd'];
}
const agoShort = (iso, now) => { const [n, , unit] = ago(iso, now); return n || unit !== 'min' ? `${n} ${unit} ago` : 'just now'; };
const agoLong = (iso, now) => { const [n, word] = ago(iso, now); return n || word !== 'minute' ? `${plural(n, word)} ago` : 'just now'; };

const at = (iso) => new Date(iso).toLocaleString('en-GB', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false }).replace(',', '');

function every(seconds) {
  const [n, word] = seconds % 3600 === 0 ? [seconds / 3600, 'hour'] : [Math.round(seconds / 60), 'minute'];
  return n === 1 ? `every ${word}` : `every ${n} ${word}s`;
}

function size(bytes) {
  if (bytes >= 2 ** 30) return `${(bytes / 2 ** 30).toFixed(1)} GB`;
  if (bytes >= 2 ** 20) return `${(bytes / 2 ** 20).toFixed(1)} MB`;
  return `${(bytes / 1024).toFixed(1)} kB`;
}

function took(seconds) {
  if (seconds < 60) return `took ${Math.max(1, Math.round(seconds))} s`;
  return `took ${Math.round(seconds / 60)} min`;
}

// backupView words a snapshot's backups: { state, tone, chip, line, attention }.
// tone is '', 'warn' or 'danger'; attention, whether the operator should look.
// null when the snapshot has none.
export function backupView(snapshot, now = Date.now()) {
  const backup = snapshot?.backup;
  if (!backup) return null;
  const git = backup.about === 'git';
  const last = (git ? backup.git : backup.encrypted)?.last_success;
  const view = (tone, chip, line) => ({ backup, state: backup.state, tone, chip, line, attention: tone !== '' });
  switch (backup.state) {
    case 'held': return view('warn', 'Held after a restore', 'Held after a restore: no agents, schedules, federation or backups until you release it.');
    case 'broken': return view('warn', 'Backups stopped', 'config.json cannot be read, so no backups are taken');
    case 'never': return view('danger', git ? 'No Git copy yet' : 'No backup yet', git ? 'Switched on, but no Git copy has worked yet' : 'Switched on, but no backup has worked yet');
    case 'running': return view('', git ? 'First Git copy running' : 'First backup running', `The first ${git ? 'Git copy' : 'backup'} is running`);
    case 'waiting': return view('', git ? 'First Git copy due' : 'First backup due', `The first ${git ? 'Git copy' : 'backup'} is about to start`);
    case 'warn':
    case 'ok': return view(backup.state === 'warn' ? 'warn' : '', `${git ? 'Git copy' : 'Backup'} ${agoShort(last, now)}`,
      `Last good ${git ? 'Git copy' : 'backup'} ${agoLong(last, now)}`);
    default: return view('', '', 'Nothing is backed up.');
  }
}

// BackupChip is the footer's chip: only while backups are on, or the machine
// is held.
export function BackupChip({ snapshot, navigate = async (path) => (await import('./nav-history.js')).navigateToPath(path) }) {
  const view = backupView(snapshot);
  if (!view?.chip) return null;
  return html`<button data-ui-exempt type="button" class="backup-chip" id="backup-chip" data-tone=${view.tone || undefined}
    title=${`${view.line}${/[.]$/.test(view.line) ? '' : '.'} Open Config › Backups`} onClick=${() => navigate(BACKUP_PATH)}>${
    view.attention && view.state !== 'held' ? '⚠ ' : ''}${view.chip}</button>`;
}

function FormFacts({ name, form, note = '' }) {
  if (!form?.on) return html`<dt>${name}</dt><dd>Off</dd>`;
  const good = !!form.last_success;
  const none = form.started && !form.failures ? `Running since ${at(form.started)}` : 'None yet';
  const facts = [good ? at(form.last_success) : none, every(form.every_seconds)];
  if (note) facts.push(note);
  else if (good && !form.failures) {
    facts.push(`${plural(form.files || 0, 'file')}, ${size(form.bytes || 0)}`, took(form.seconds || 0));
  }
  return html`<dt>${name}</dt><dd>${facts.join(' · ')}
    ${form.failures > 0 && html`<div class="backup-bad">${plural(form.failures, 'failure')}${good ? ' since then' : ''}. The last, ${at(form.last_attempt)}${form.error ? `: ${form.error}` : ''}</div>`}
    ${form.credentials > 0 && html`<div class="backup-warn">${plural(form.credentials, 'place')} look${form.credentials === 1 ? 's' : ''} like a credential</div>`}
    ${form.warnings > 0 && html`<div class="backup-warn">${plural(form.warnings, 'warning')}: see <code>tclaude backup status</code></div>`}
  </dd>`;
}

// BackupFacts is the detail under the status line, the same on a desktop and
// a phone.
function BackupFacts({ view, setUp = html`Set it up in <strong>Config › Backups</strong> on a computer.` }) {
  const { backup } = view;
  if (backup.state === 'broken') return html`<p class="backup-hint">Correct <code>~/.tclaude/data/config.json</code>. Backups go on within a minute.</p>`;
  if (backup.state === 'off') return html`<p class="backup-hint">${setUp}</p>`;
  return html`<dl class="backup-facts">
    ${backup.held && html`${backup.held.host && html`<dt>Restored from</dt><dd>a backup of ${backup.held.host}${backup.held.backup_time ? `, ${at(backup.held.backup_time)}` : ''}</dd>`}
      <dt>To release it</dt><dd>When the old machine is gone for good, run <code>tclaude backup release-hold</code></dd>`}
    <${FormFacts} name="Encrypted backup" form=${backup.encrypted} />
    ${backup.encrypted?.address && html`<dt>Goes to</dt><dd class="backup-address">${backup.encrypted.address}</dd>`}
    <${FormFacts} name="Readable Git copy" form=${backup.git} note="database only, not encrypted" />
  </dl>`;
}

const PART_STATES = { ok: 'ok', warn: 'warn', never: 'warn', broken: 'warn', held: 'held', off: 'off', running: 'running', waiting: 'waiting' };

// BackupPart is the status on Config › Backups. snapshot is the Signal, read
// here, so that a poll does not render the whole settings form again.
export function BackupPart({ snapshot }) {
  const view = backupView(snapshot.value);
  if (!view) {
    return html`<${InstallPart} id="backups" title="Status" state="unknown"
      status=${snapshot.value ? 'This node does not share how its backups are doing.' : 'Loading…'} />`;
  }
  return html`<${InstallPart} id="backups" title="Status" state=${PART_STATES[view.state]}
    status=${html`<div>${view.line}</div><${BackupFacts} view=${view} setUp="Set it up below." />`} />`;
}

function BackupSheet({ snapshot }) {
  const view = backupView(snapshot.value);
  if (!view) return null;
  return html`<${SheetTitle}>Backups<//>
    <p class="backup-line" data-tone=${view.tone || undefined}>${view.line}</p><${BackupFacts} view=${view} />`;
}

// openBackupSheet shows the facts on a phone; snapshot is the Signal, so the
// sheet follows the polls.
export function openBackupSheet(snapshot, open = openPhoneSheet) {
  open({ label: 'Backups', Body: BackupSheet, props: { snapshot } });
}

// backupNote is the note at the end of More's Backups row.
export function backupNote(view) {
  return { off: 'off', held: 'held', never: 'none yet', broken: 'stopped', running: 'first one running', waiting: 'first one due' }[view.state] || view.chip.replace(/^Backup /, '');
}

// BackupCard is on top of the phone's Now, only while the operator should look.
export function BackupCard({ snapshot, open = openBackupSheet }) {
  const view = backupView(snapshot.value);
  if (!view?.attention) return null;
  const failing = [view.backup.encrypted, view.backup.git].find((form) => form?.failures > 0 && form.error);
  return html`<${Card} accent="key" class="backup-card" data-tone=${view.tone}>
    <div class="backup-card-head"><strong>${view.state === 'held' ? '' : '⚠ '}${view.state === 'held' ? 'Held after a restore' : 'Backups need attention'}</strong>
      <${Button} size="sm" class="phone-btn" onClick=${() => open(snapshot)}>Details<//></div>
    <p>${view.state === 'held' ? html`No agents, schedules, federation or backups. When the old machine is gone for good, run <code>tclaude backup release-hold</code> on this one.` : view.line}</p>
    ${view.state !== 'held' && failing && html`<p class="backup-bad">${failing.error}</p>`}
  <//>`;
}
