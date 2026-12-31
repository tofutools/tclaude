# Backup

!!! warning "Built-in backups are in beta and still incomplete"
    Keep an independent backup of your team data and working folders on another
    disk or server. Include unpushed changes. Restore a few files from that
    copy and compare them with the originals.

An encrypted snapshot saves the tclaude team on **one machine** and selected
harness data. **Working folders stay separate by default.** To recover the
whole server, use a server snapshot that includes the disks where projects live.

Backups are off by default. You can schedule hourly encrypted snapshots.
[Check a snapshot and test recovery](#use-it) while you still have the original.

For a second team that can keep working alongside the first, [copy the group](learn/move-team.md#copy-a-group-or-agent)
instead. A full restore takes over the old machine's identity.

## Set it up

Install [restic](https://restic.net) with `brew install restic` or
`apt install restic`. Choose storage on another disk, an SSH server or an
S3-compatible service. Save the repository password in a file only you can
read. **Keep a second copy of the password off the machine.** You need it to
restore the team.

> **You, to the Steward:**
> “What should I check before relying on the new backup schedule?”

In the dashboard:

1. On the machine you're backing up, open **Config › Backups**.
2. Enter the [repository address](https://restic.readthedocs.io/en/stable/030_preparing_a_new_repo.html)
   and the path to the password file. Keep credentials out of the address.
3. Switch on **Back up on schedule** and save. Look for the first run within
   a minute. Only the local operator can change these settings.

![Review the backup location and password file before saving the schedule](assets/backup-setup.png)

<details markdown="1">
<summary>With commands</summary>

Merge this example into `~/.tclaude/data/config.json`. Use the path to your own
backup disk.

```json
{
  "backup": {
    "enabled": true,
    "repository": "/mnt/backup-disk/tclaude",
    "password_file": "~/.config/tclaude-backup-password"
  }
}
```

```bash
tclaude backup run
tclaude backup status
```

</details>

<details markdown="1">
<summary>Change the interval, retention or extra folders</summary>

| Under `backup` | What to set |
| --- | --- |
| `every` | Defaults to `1h`. Use `10m` to lose at most ten minutes between successful backups. Minimum `5m`. |
| `keep` | Defaults to `{"hourly": 24, "daily": 7, "weekly": 5, "monthly": 12}`. |
| `extra_folders` | Paths under your home folder, such as `["~/notes"]`. |
| `password_command` | An alternative to `password_file`. Runs directly and prints the password. |

Changes take effect within a minute.

</details>

## Use it

In the dashboard:

1. Check the age of the last successful backup in the dashboard footer.
2. Click it for details. On a phone, open **More › Backups**.

![Open the backup status from the footer and check the most recent run](assets/check-backup.png)

> **You, to the Steward:**
> **“How do I check that yesterday’s backup is usable?”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude backup run
tclaude backup status
tclaude backup ls
tclaude backup check
```

</details>

Read the warnings in `tclaude backup status` even after a successful run.
If tclaude can’t copy its own database, the run fails. If it can’t copy a
harness database, the snapshot can succeed without it.

Look for today’s snapshot and a clean check. To read back a sample of the
data, run `tclaude backup check --read-data 10%`.

**Test a restore.** A repository check alone can’t tell you whether you can
resume work. [Restore on a clean machine](#restore-on-a-new-machine) and leave
it on hold. Open a recent conversation, check a schedule and compare a changed
file in the working folder with the original. Make sure you can recover any
missing work from your independent copy before retiring the old machine.

**If a backup fails**, open **Config › Backups**. Check the disk or remote
connection, password file and any errors reading `config.json`. Run the backup
again and check the timestamp. Look in **Messages** after three failures or a day without a good
backup (two intervals for schedules over 12 hours). In either case,
`tclaude backup status` exits with code 1.

## What is in it

Suppose an agent edits `~/shop/checkout.go` and describes the fix in chat.
You can recover the conversation and still lose the edit. For active agents
and groups, tclaude records working paths and, when available, the Git remote,
branch, commit ID and main checkout. A commit ID helps you find a revision.
You need a copy of the commit to check it out.

| Saved | Bring separately |
| --- | --- |
| Agents, groups, permissions, schedules, chat, boards and federation keys | Repositories and worktrees, including unpushed commits, uncommitted edits and untracked files |
| Harness settings and conversations, including offline agents | Harness logins and the macOS keychain |
| Consistent copies of tclaude and harness databases | A live database in an extra folder needs its own consistent backup |

Push the branches you need and back up local changes separately. To include a
specific folder such as `~/notes`, add it to **Config › Backups › Extra folders**.
It must resolve inside your home folder and can’t overlap `~/.tclaude` or a
managed harness directory. Check for secrets before including a folder.

<details markdown="1">
<summary>Which harness files are covered?</summary>

tclaude looks for existing stores even if the harness isn’t running. It uses
the paths visible to the process running the backup.

| Harness | What the encrypted snapshot looks for |
| --- | --- |
| Claude Code, Codex, Copilot, Gemini and Vibe | Selected conversation, settings and customization files. Codex includes archived sessions. Gemini also includes sandbox sessions under `~/.cache/.gemini`. |
| OpenCode | Data and config under the XDG directories, including private agent stores under `~/.local/share/tclaude/opencode-agents` by default |
| Pi | The agent directory and a configured absolute session directory |
| Shell | No separate harness store |

In managed stores, tclaude excludes known harness login files. Messages and settings can still
contain secrets. Keep the snapshot private.

</details>

A link inside a saved folder can point outside the snapshot. Check
`tclaude backup status` for warnings about linked directories. Add the targets
you need to `extra_folders`. **Extra folders don’t get the harness login
exclusions.** If you use a sandbox-only `COPILOT_HOME` or a relative Pi
`sessionDir`, check for credentials before adding those folders. Save any
files fetched from another machine in chat separately.

If you store the repository password under your home folder, keep the backup
disk and the off-machine copy of the password in separate places.

## A readable copy in Git

Want to see when a permission changed? A local Git copy records changes to
agents, groups, boards and messages. **Anyone with access can read private
messages and secrets pasted into them, even in old commits.** Protect the
folder and any remote you push it to.

<details markdown="1">
<summary>Set up a private Git copy</summary>

Add a `git` section inside `backup` in your config. Choose an empty folder
outside `~/.tclaude`.

```json
{
  "git": {
    "enabled": true,
    "repository": "/mnt/backup-disk/tclaude-readable"
  }
}
```

Leave `git.push` off to keep every commit local. Run `tclaude backup run --git`, then check `tclaude backup status` for possible
credentials. The copy updates hourly by default. Keep the encrypted backup for
conversations, files, harness settings and federation identity.

To recover just the database on a clean machine, run:

```bash
tclaude backup restore --git /mnt/backup-disk/tclaude-readable
```

</details>

## Restore on a new machine

The new machine may have another user name, another home folder or another
system: a Linux backup restores on macOS.

1. Install tclaude, restic and your harnesses. **Do not log in to a harness or
   run `tclaude setup` yet**: a restore needs a home folder without agents,
   groups or conversations, and changes nothing otherwise.
2. See what would happen, then do it:

    ```bash
    tclaude backup restore --repository /mnt/backup-disk/tclaude --preview
    tclaude backup restore --repository /mnt/backup-disk/tclaude
    ```

    It asks for the password. `tclaude backup restore <id>` takes an older
    backup, and `--host` chooses the machine when the repository holds several.
3. Review the missing working folders. Restore the main checkout before its
   linked worktrees. Where possible, tclaude prints suggested `git clone` and
   `git worktree add` commands for you to run. Check the branch and commit in
   each checkout. Recover any unpushed commits, edits and untracked files from
   your separate copy. An existing folder can still be missing changes.
4. Log in to your harnesses, run `tclaude setup`, and start tclaude. It is
   **held**: you can look at everything, but it launches no agents, runs no
   schedules, does not connect to federation and refuses changes. A restart or
   an update does not end that.
5. Check the restored groups, schedules and the last conversation while the
   machine is on hold. **Permanently retire the original first.** Two copies would
   run the same jobs twice and share a federation identity.
   Once you are sure the original cannot restart, release the hold:

    ```bash
    tclaude backup release-hold --old-machine-is-gone
    ```

### Folders

Paths below the old home folder become paths below the new one, wherever
tclaude or a harness looks something up: working folders, sandbox profiles,
environment values, attachments, harness settings and trust lists, and the
folders Claude Code and pi name after a working folder. For folders elsewhere,
say where they are now; repeat the option as needed:

```bash
tclaude backup restore --map /data/repos=/Volumes/repos
```

Messages, chat posts, conversations, task comments, running processes and the
audit log keep the paths they were written with, and so do your own scripts and
skills.

- What was a link to a place outside the backed-up folders is an ordinary
  folder afterwards.
- Most Macs do not tell `Notes` from `notes`. If the backup has names that
  differ only in that, the restore names them and stops before it writes
  anything; use `--home` with a folder on a case-sensitive volume.
- An agent's sandbox is worked out again when it is resumed. If this machine
  cannot provide it, the agent does not start.
- An interrupted restore can be run again. What it had already put in place is
  moved to a folder that the next run names.
- A `tclaude-hub` on the old machine is a program of its own, and the hold does
  not cover it. Its data is in the backup; start it only when the old one is
  gone.
- An older tclaude does not know the hold. Do not install one on a held machine.
