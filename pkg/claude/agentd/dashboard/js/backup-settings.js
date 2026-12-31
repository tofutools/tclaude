// backup-settings.js -- the settings on Config › Backups: config.json's
// `backup` block (docs/backup.md). BackupSettings is the markup; the form
// adapter calls populateBackup, assembleBackup and syncBackup, as for every
// other row. The server checks what is saved (config.Validate).

import { h } from 'preact';
import htm from 'htm';

const html = htm.bind(h);

const el = (id) => document.getElementById(`cfg-backup-${id}`);

const EVERY = [['10m', 'Every 10 minutes'], ['30m', 'Every 30 minutes'], ['1h', 'Every hour'], ['6h', 'Every 6 hours'], ['24h', 'Every day'], ['other', 'Other…']];
const DEFAULT_EVERY = '1h';
const KEEP = { hourly: 24, daily: 7, weekly: 5, monthly: 12 }; // config.DefaultBackupKeep

// addressHasPassword is for the warning: a login in a URL, or a secret in an
// rclone connection string or a query.
export function addressHasPassword(address) {
  return /:\/\/[^/@]*:.*@/.test(address) || /[\w-]*(pass|secret|token|key|sig|sas_url)[\w-]*=[^,:&\s]/i.test(address);
}

function EveryControl({ ui, id, label }) {
  return html`<${ui.ConfigSelect} id=${`cfg-backup-${id}`} aria-label=${label}>
      ${EVERY.map(([value, text]) => html`<option key=${value} value=${value}>${text}</option>`)}
    <//>
    <${ui.ConfigInput} type="text" id=${`cfg-backup-${id}-other`} placeholder="2h30m" aria-label=${`${label}: other`} style="width:7em" hidden />`;
}

// BackupSettings gets the form's own components, which are private to it.
export function BackupSettings({ ui }) {
  const { Group, Setting, Toggle, ConfigInput, ConfigSelect, ConfigTextarea, ConfigButton } = ui;
  return html`
    <${Group} title="Encrypted backup"
      lede=${html`<strong class="backup-warn">Built-in backups are in beta and still incomplete.</strong> Keep an independent backup and test restoring it.<br />
        Includes tclaude’s data and each harness’s conversations and settings. Excludes logins. Edit these settings on this machine.`}>
      <div class="cfg-errors" id="cfg-backup-no-restic" hidden><strong>restic is not installed</strong>. Install it to run encrypted backups (<code>apt install restic</code> or <code>brew install restic</code>).
        <${ConfigButton} type="button" class="ui-btn ui-sm" id="cfg-backup-check-restic">Check again</${ConfigButton}></div>
      <${Setting} title="Back up on schedule" forId="cfg-backup-enabled" k="backup.enabled" summary="The first one starts within a minute of saving, and can take a while.">
        <${Toggle} id="cfg-backup-enabled" />
      <//>
      <${Setting} title="Where it goes" forId="cfg-backup-repository" wide k="backup.repository"
        summary=${html`A folder, or a restic address such as <code>sftp:nas:/backups/tclaude</code>. Another disk or machine, or you can lose both at once. No password in the address.`}>
        <${ConfigInput} type="text" id="cfg-backup-repository" placeholder="/mnt/backup-disk/tclaude" autocomplete="off" spellcheck="false" />
        <div class="backup-field-note backup-bad" id="cfg-backup-repository-missing" hidden>Say where the backups go before you save.</div>
        <div class="backup-field-note backup-warn" id="cfg-backup-repository-password" hidden>This address seems to have a password in it. It would be stored readable in config.json and shown on this page. Better: an SSH key for <code>sftp:</code>, or rclone’s own settings.</div>
      <//>
      <${Setting} title="Password" wide k="backup.password_file"
        summary=${html`Encrypts the backup. tclaude reads it from here and never shows it. <strong>Keep a copy off this machine</strong>: nobody can read the backup without it.`}
        more=${html`A command (<code>backup.password_command</code>) prints the password, for example from a password manager. It runs without a shell.`}>
        <div class="backup-password">
          <${ConfigSelect} id="cfg-backup-password-kind" aria-label="Where the password comes from">
            <option value="file">From a file</option>
            <option value="command">From a command</option>
          <//>
          <${ConfigInput} type="text" id="cfg-backup-password-file" placeholder="~/.config/tclaude-backup-password" aria-label="Password file" autocomplete="off" spellcheck="false" />
          <${ConfigInput} type="text" id="cfg-backup-password-command" placeholder="pass show tclaude-backup" aria-label="Password command" autocomplete="off" spellcheck="false" hidden />
        </div>
        <div class="backup-field-note backup-bad" id="cfg-backup-password-missing" hidden>Choose the file that holds the password, or a command that prints it.</div>
      <//>
      <${Setting} title="How often" forId="cfg-backup-every" k="backup.every" summary="At least 5 minutes apart. A pass that finds little new takes seconds.">
        <${EveryControl} ui=${ui} id="every" label="How often to back up" />
      <//>
      <${Setting} title="Extra folders" forId="cfg-backup-extra-folders" wide k="backup.extra_folders" summary="Inside your home folder, one per line. For work that is in no Git repository.">
        <${ConfigTextarea} class="ui-textarea" id="cfg-backup-extra-folders" rows="2" spellcheck="false" placeholder="~/notes" />
      <//>
      <${Setting} title="How many to keep" wide k="backup.keep" summary="The newest of each of the last hours, days, weeks and months. Older ones are removed.">
        <div class="backup-keep">${Object.keys(KEEP).map((name) => html`<label key=${name} class="cfg-inline">${name}
          <${ConfigInput} type="number" id=${`cfg-backup-keep-${name}`} min="0" step="1" style="width:5em" /></label>`)}</div>
      <//>
    <//>
    <${Group} title="Readable Git copy" lede="The database as text files in a Git repository, to look things up or compare over time. It does not replace the encrypted backup.">
      <div class="cfg-notice"><strong>Not encrypted.</strong> Anyone who can read the folder can read your agents’ messages and tasks, and any password or key that was written in them.</div>
      <${Setting} title="Keep a readable copy" forId="cfg-backup-git-enabled" k="backup.git.enabled" summary="Has a schedule of its own.">
        <${Toggle} id="cfg-backup-git-enabled" />
      <//>
      <${Setting} title="Folder" forId="cfg-backup-git-repository" wide k="backup.git.repository"
        summary=${html`A new or empty folder on this machine, outside <code>~/.tclaude</code>. Only tclaude writes to it.`}>
        <${ConfigInput} type="text" id="cfg-backup-git-repository" placeholder="/mnt/backup-disk/tclaude-readable" autocomplete="off" spellcheck="false" />
        <div class="backup-field-note backup-bad" id="cfg-backup-git-repository-missing" hidden>Choose a folder before you save.</div>
      <//>
      <${Setting} title="How often" forId="cfg-backup-git-every" k="backup.git.every" summary="At least 5 minutes apart.">
        <${EveryControl} ui=${ui} id="git-every" label="How often to update the copy" />
      <//>
      <${Setting} title="Push it" forId="cfg-backup-git-push" k="backup.git.push"
        summary=${html`Also push to the repository’s remote <code>origin</code>, which you add yourself. Whoever hosts it can read everything in it.`}>
        <${Toggle} id="cfg-backup-git-push" />
      <//>
    <//>`;
}

let resticInstalled = true;

function setEvery(form, id, value) {
  const every = value || DEFAULT_EVERY;
  const listed = EVERY.some(([v]) => v === every && v !== 'other');
  form.setSelect(el(id), listed ? every : 'other');
  el(`${id}-other`).value = listed ? '' : every;
}

const readEvery = (form, id) => {
  const value = form.value(el(id));
  return value === 'other' ? el(`${id}-other`).value.trim() : value;
};

// populateBackup fills the rows from the loaded block. form has the adapter's
// helpers; hasRestic is what the node said, undefined when it did not.
export function populateBackup(form, backup = {}, hasRestic) {
  const b = backup || {};
  const git = b.git || {};
  if (hasRestic !== undefined) resticInstalled = hasRestic;
  el('enabled').checked = !!b.enabled;
  el('repository').value = b.repository || '';
  form.setSelect(el('password-kind'), b.password_command ? 'command' : 'file');
  el('password-file').value = b.password_file || '';
  el('password-command').value = b.password_command || '';
  setEvery(form, 'every', b.every);
  el('extra-folders').value = (b.extra_folders || []).join('\n');
  const keep = Object.values(b.keep || {}).some(Boolean) ? b.keep : KEEP;
  for (const name of Object.keys(KEEP)) el(`keep-${name}`).value = String(keep[name] || 0);
  el('git-enabled').checked = !!git.enabled;
  el('git-repository').value = git.repository || '';
  setEvery(form, 'git-every', git.every);
  el('git-push').checked = !!git.push;
  syncBackup(form);
}

// setResticInstalled takes a new answer and leaves the rows as they are.
export function setResticInstalled(form, installed) {
  resticInstalled = installed;
  syncBackup(form);
}

// syncBackup shows what is missing, and the control the choice needs.
export function syncBackup(form) {
  // A peer's view withholds the address and the command: they are not missing.
  const local = !form.remote();
  const on = local && el('enabled').checked;
  const kind = form.value(el('password-kind'));
  el('password-file').hidden = kind !== 'file';
  el('password-command').hidden = kind !== 'command';
  for (const id of ['every', 'git-every']) el(`${id}-other`).hidden = form.value(el(id)) !== 'other';
  const manual = local && el('repository').value.trim() && el(`password-${kind}`).value.trim();
  el('no-restic').hidden = resticInstalled || !(on || manual);
  el('repository-missing').hidden = !on || !!el('repository').value.trim();
  el('repository-password').hidden = !addressHasPassword(el('repository').value);
  el('password-missing').hidden = !on || !!el(`password-${kind}`).value.trim();
  el('git-repository-missing').hidden = !local || !el('git-enabled').checked || !!el('git-repository').value.trim();
}

const set = (obj, key, value) => { if (value) obj[key] = value; else delete obj[key]; };

// assembleBackup writes the rows into cfg.backup and keeps what it does not
// show. An untouched form adds no keys.
export function assembleBackup(form, cfg) {
  const b = { ...(cfg.backup || {}) };
  set(b, 'enabled', el('enabled').checked);
  set(b, 'repository', el('repository').value.trim());
  const kind = form.value(el('password-kind'));
  set(b, 'password_file', kind === 'file' && el('password-file').value.trim());
  set(b, 'password_command', kind === 'command' && el('password-command').value.trim());
  form.setOrDefault(b, 'every', readEvery(form, 'every'), DEFAULT_EVERY);
  const folders = el('extra-folders').value.split('\n').map((line) => line.trim()).filter(Boolean);
  set(b, 'extra_folders', folders.length && folders);

  const keep = { ...(b.keep || {}) };
  const blank = Object.keys(KEEP).every((name) => !el(`keep-${name}`).value.trim()); // The defaults.
  for (const name of Object.keys(KEEP)) {
    const n = blank ? KEEP[name] : Number(el(`keep-${name}`).value.trim() || 0);
    if (!Number.isInteger(n) || n < 0) throw new Error(`How many backups to keep: ${name} must be a whole number, 0 or more`);
    set(keep, name, n);
  }
  const kept = Object.keys(KEEP).filter((name) => keep[name]);
  // The daemon takes none at all for the defaults, which is not what 0 says.
  if (!kept.length) throw new Error('How many backups to keep: keep at least one');
  if (b.keep || Object.keys(KEEP).some((name) => keep[name] !== KEEP[name])) b.keep = keep;

  const git = { ...(b.git || {}) };
  set(git, 'enabled', el('git-enabled').checked);
  set(git, 'repository', el('git-repository').value.trim());
  form.setOrDefault(git, 'every', readEvery(form, 'git-every'), DEFAULT_EVERY);
  set(git, 'push', el('git-push').checked);
  // An empty block stays: the file may have more in it than the node sent.
  if (b.git || Object.keys(git).length) b.git = git;
  if (cfg.backup || Object.keys(b).length) cfg.backup = b;
}
