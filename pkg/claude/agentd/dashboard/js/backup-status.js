// backup-status.js -- how this machine's backups are doing (docs/backup.md),
// from the snapshot's `backup` (dashboard_backup.go): the footer chip, the
// status on Config › Backups, and on a phone the sheet behind
// More › Backups and the card on top of Now. Status only: backup-settings.js
// sets backups up, and a held machine is released with a command.
//
// The daemon judges (state: off, ok, warn, broken, running, waiting, never or held);
// this only words it.
// Without a `backup` (a peer that does not share it) nothing shows.

import { useEffect, useState } from 'preact/hooks';
import { requestJSON } from './request-json.js';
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
  if (backup.state === 'broken') return html`<p class="backup-hint">Correct <code>~/.tclaude/data/config.json</code>. Backups then go on.</p>`;
  if (backup.state === 'off' && backup.manual_encrypted) return null;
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
export function BackupPart({ snapshot, local = true, dirtyPanels, open = false }) {
  const [pending, setPending] = useState(null);
  const [error, setError] = useState('');
  const view = backupView(snapshot.value);
  if (!view) {
    return html`<${InstallPart} id="backups" title="Status" state="unknown"
      status=${snapshot.value ? 'This node does not share how its backups are doing.' : 'Loading…'} />`;
  }
  const { backup } = view;
  // An older poll can arrive after the 202 response.
  const newer = pending?.started && (!backup.run || Date.parse(pending.started) > Date.parse(backup.run.started));
  const run = newer ? pending : backup.run;
  const busy = pending?.sending || run?.running || backup.encrypted?.started || backup.git?.started;
  // A lock conflict or a skipped second form has no journal entry.
  const interrupted = [run?.encrypted, run?.git].some(step => ['failed', 'skipped'].includes(step?.phase));
  const dirty = dirtyPanels?.value?.includes('backups');
  const forms = [];
  if (backup.manual_encrypted || backup.encrypted?.on) forms.push('encrypted backup');
  if (backup.git?.on) forms.push('readable Git copy');
  const available = local && forms.length > 0 && !['held', 'broken'].includes(view.state);
  async function start() {
    setError('');
    setPending({ sending: true });
    try {
      setPending(await requestJSON('/api/backups/run', { method: 'POST', body: {} }));
    } catch (e) {
      setPending(null);
      setError(e.message);
    }
  }
  return html`<${InstallPart} id="backups" title="Status" state=${PART_STATES[view.state]}
    actions=${available && html`<${Button} size="sm" variant="primary" id="cfg-backup-now"
      disabled=${!!busy || dirty} onClick=${start}>${busy ? 'Backing up…' : 'Back up now'}<//>`}
    status=${html`<div>${backup.manual_encrypted && view.state === 'off' ? 'Encrypted backup schedule off' : view.line}</div>
      ${available && html`<p class="backup-hint">${dirty ? 'Save changes before backing up.' : 'Runs the ' + forms.join(' and ') + ' once using saved settings.'}</p>`}
      ${local && run && (!open || run.running || interrupted) && html`<div class="backup-run" role="status">
        <strong>${run.running ? 'Backing up' : 'Last manual run'} · ${at(run.started)}</strong>
        <${BackupStep} label="Encrypted backup" step=${run.encrypted} />
        <${BackupStep} label="Readable Git copy" step=${run.git} />
      </div>`}
      ${error && html`<div class="backup-bad" role="alert">${error}</div>`}
      <${BackupFacts} view=${view} setUp="Set it up below." />`}>
    ${local && open && html`<${BackupHistory} backup=${backup} />`}
  <//>`;
}

const phases = {
  skipped: 'Skipped after settings changed', waiting: 'Waiting', preparing: 'Preparing', exporting: 'Writing database files', pushing: 'Pushing to Git', scanning: 'Scanning files', copying: 'Processing files',
  finalizing: 'Finalizing snapshot', verifying: 'Checking the saved manifest', cleanup: 'Applying retention',
  done: 'Complete', failed: 'Failed',
};

function BackupStep({ label, step }) {
  if (!step) return null;
  const { phase, bytes_done: bytes = 0, total_bytes: total, files_done: files = 0, total_files: count } = step;
  const progress = phase === 'copying' && total > bytes;
  const percent = progress ? Math.floor(100 * bytes / total) : null;
  const details = [];
  if (bytes || total) details.push(total ? `${size(bytes)} of ${size(total)}` : size(bytes));
  if (files || count) details.push(count ? `${files.toLocaleString('en-US')} of ${plural(count, 'file')}` : plural(files, 'file'));
  if (phase === 'done') {
    if (details.length) details[details.length - 1] += ' processed';
    if (step.added != null) details.push(`${step.added ? size(step.added) : '0 B'} added (packed)`);
    details.push(took(step.seconds || 0));
  }
  return html`<div class="backup-step">
    <div><strong>${label}</strong> · ${phases[phase]}${progress && ' · ' + percent + '%'}</div>
    ${['exporting', 'pushing', 'scanning', 'copying', 'finalizing', 'preparing', 'verifying', 'cleanup'].includes(phase) &&
      html`<progress aria-label=${label} max=${progress ? total : 1} value=${progress ? bytes : undefined}></progress>`}
    ${details.length > 0 && html`<div class="backup-volume">${details.join(' · ')}</div>`}
    ${step.error && html`<div class="backup-bad">${step.error}</div>`}
    ${step.warnings > 0 && html`<div class="backup-warn">${plural(step.warnings, 'warning')} · See tclaude backup status.</div>`}
  </div>`;
}

// A new snapshot object arrives on every poll. Re-read only when a pass
// finishes, not at every file count. Older pages keep their ID cursor.
function BackupHistory({ backup }) {
  const [rows, setRows] = useState([]);
  const [more, setMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const manual = !backup.run?.running && backup.run?.started;
  const encrypted = backup.encrypted?.last_attempt;
  const git = backup.git?.last_attempt;
  const version = [manual, encrypted, git].join('/');
  const [cursor, setCursor] = useState(null);
  const before = cursor?.version === version ? cursor.before : 0;
  useEffect(() => {
    let current = true;
    setLoading(true);
    setError('');
    const url = '/api/backups/history' + (before ? '?before=' + before : '');
    requestJSON(url, { cache: 'no-store' }).then(page => {
      if (!current) return;
      const runs = page.runs || [];
      setRows(old => before ? [...old, ...runs] : runs);
      setMore(page.more);
    }).catch(e => { if (current) setError(e.message); }).finally(() => { if (current) setLoading(false); });
    return () => { current = false; };
  }, [cursor, version]);
  if (!rows.length && !error) return null;
  return html`<div class="backup-history" role="region" aria-label="Recent backups">
    <strong>Recent runs</strong>
    <div class="backup-hint">The last 500 runs on this machine. Older snapshots may have expired.</div>
    ${rows.map(row => html`<${PastBackup} key=${row.id} row=${row} />`)}
    ${error && html`<div class="backup-bad" role="alert">${error}</div>`}
    ${(more || error) && html`<${Button} size="sm" disabled=${loading} onClick=${() => setCursor({ version, before: error ? before : rows[rows.length - 1].id })}>${error ? 'Try again' : 'Show more'}<//>`}
  </div>`;
}

function PastBackup({ row }) {
  const encrypted = row.kind === 'state';
  const warning = !!row.warnings?.length;
  const summary = row.problem ? 'Failed' : warning ? 'Complete with warnings' : 'Complete';
  const scope = encrypted ? ['tclaude data', ...(row.harnesses || []), row.extra && plural(row.extra, 'extra folder')].filter(Boolean).join(' · ')
    : 'Readable database export only';
  return html`<details class="backup-past">
    <summary><time dateTime=${row.started}>${new Date(row.started).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' })}</time>
      <span>${encrypted ? 'Encrypted backup' : 'Readable Git copy'} · ${row.source === 'scheduled' ? 'Scheduled' : 'Manual'}</span>
      <strong class=${row.problem ? 'backup-bad' : warning ? 'backup-warn' : ''}>${summary}</strong>
    </summary>
    <dl class="backup-facts">
      <dt>Destination</dt><dd>${row.destination} · ${row.target.slice(0, 8)}</dd>
      <dt>Duration</dt><dd>${took(row.seconds)}</dd>
      ${row.problem ? html`<dt>Problem</dt><dd class="backup-bad">${row.problem}</dd>` : html`
        <dt>Included</dt><dd>${scope}</dd>
        <dt>Processed</dt><dd>${plural(row.files || 0, 'file')} · ${size(row.bytes || 0)}</dd>
        ${encrypted && html`<dt>Added (packed)</dt><dd>${row.added ? size(row.added) : '0 B'}</dd>`}
        ${row.snapshot && html`<dt>${encrypted ? 'Snapshot' : 'Commit'}</dt><dd><code>${row.snapshot}</code></dd>`}
        ${row.pushed && html`<dt>Git push</dt><dd>Sent to origin</dd>`}
        ${warning && html`<dt>Warnings</dt><dd class="backup-warn">${row.warnings.join(' ')}</dd>`}
      `}
    </dl>
  </details>`;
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
