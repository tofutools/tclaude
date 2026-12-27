# Backup

`tclaude backup` copies every agent and group on this machine to an encrypted
repository: agent ids, conversations, groups, members, owners, permissions,
schedules, task boards, the chat and inboxes, for offline agents too. It is off
until you turn it on, and only you can use it: agents cannot.

Storage is done by [restic](https://restic.net), which you install yourself.
It encrypts everything, stores only what changed, and can write to a folder, a
server over SSH, or S3-compatible storage.

## Set it up

1. Install restic (`apt install restic`, `brew install restic`).
2. Choose a password and store it in a file only you can read. **Keep a copy of
   it off this machine**: without it, nobody can read the backup.
3. Open **Config › Backups** in the dashboard. Say where the backups go and
   where the password is, switch **Back up on schedule** on and save. The page
   says what is missing, and whether restic is installed.

   Or add this to `~/.tclaude/data/config.json`, which holds the same settings:

    ```json
    "backup": {
      "enabled": true,
      "repository": "/mnt/backup-disk/tclaude",
      "password_file": "~/.config/tclaude-backup-password"
    }
    ```

4. The first backup starts within a minute. `tclaude backup run` takes one at
   once.

These settings can only be changed on the machine itself: no agent and no peer
can.

A repository on the same disk protects against mistakes, not against losing the
machine.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Run backups on schedule. `tclaude backup run` works without it |
| `repository` | | A folder, or any [restic address](https://restic.readthedocs.io/en/stable/030_preparing_a_new_repo.html) |
| `password_file` | | File holding the repository's password |
| `password_command` | | Program that prints the password, instead of a file. It runs without a shell |
| `every` | `1h` | Time between backups, at least `5m`. With 20 GB of conversations, a backup that finds little new uses about 10 seconds of processor time, so `10m` is a reasonable choice if you want to lose less |
| `extra_folders` | | Folders inside your home folder to include, such as `["~/notes"]`: work that is in no Git repository |
| `keep` | 24 hourly, 7 daily, 5 weekly, 12 monthly | How many backups to keep, as `{"hourly": 24, "daily": 7, "weekly": 5, "monthly": 12}` |

Changes take effect within a minute, without a restart.

Use `password_file` or `password_command`. Do not write a password into the
repository's address: the settings are a plain file, and the dashboard's Config
page shows it. That page warns about one too.

## Use it

```bash
tclaude backup run                   # take a backup now
tclaude backup status                # last good backup and any trouble
tclaude backup ls                    # what is in the repository
tclaude backup check                 # look for damage
tclaude backup check --read-data 10% # also read back a tenth of the data
```

When three backups in a row fail, or the last good one is more than a day old
(two intervals, if `every` is more than 12 hours), you get one message in
**Messages**. `tclaude backup status` then exits with 1.

The dashboard shows the same. While backups are on, the footer says
how old the last good one is, and a click opens **Config ›
Backups** with the details. On a phone they are under **More › Backups**, and a
card on top of **Now** appears when something is wrong. A machine that is held
after a restore says so in all these places, also with backups off.

While the first backup runs they say so. They warn when it fails or does not start
in time, and also when `config.json` cannot be read, since no backups run then.
After you change `repository`, the next backup counts as the first again.

A login in the repository's address is left out. A peer with unrestricted trust
sees how the backups are doing, but not where they go; other peers see nothing.

## What is in it

- `~/.tclaude`, without caches, logs and sockets. This includes the machine's
  federation identity and keys, which is why the repository is encrypted.
- Each harness's conversations and settings, found the way tclaude finds them.
- A consistent copy of each live database, tclaude's own and the harnesses'.
- Your `extra_folders`, as they are. A live database in one of them is copied
  like any other file.

**Not in it:**

- Harness logins, including the copies tclaude makes for sandboxed agents.
  Log in again on a new machine.
- Anything in the macOS keychain.
- Folders that a link inside a harness's folder leads to. `tclaude backup status`
  names one when there are any. A linked skills folder or `CLAUDE.md` itself is
  in.
- Conversations that Copilot keeps in a `COPILOT_HOME` that only a sandbox
  profile sets, or pi in a relative `sessionDir`. Name those folders in
  `extra_folders`.
- Uncommitted or unpushed work in your repositories and worktrees, unless they
  are in an extra folder.
- Copies of files in the chat that this machine fetched from another one.
- Codex's logs and `thread_history_*.sqlite`. The conversations themselves are
  in, and Codex builds that file again from them when it opens one.

## A readable copy in Git

Beside the encrypted backup, tclaude can keep its database as text in a local
Git repository: one JSON object a line, one folder for each table, and a commit
whenever something changed. You can read it, search it, and see what changed
when.

```json
"backup": {
  "git": {
    "enabled": true,
    "repository": "/mnt/backup-disk/tclaude-readable"
  }
}
```

**It is not encrypted.** Messages between agents and with you, the chat with its
direct messages, task boards and settings can be read by anyone who can read the
folder, and stay in its history. Columns that hold secrets are left out, and so
are transfers between nodes that were under way, but a password that somebody
wrote in a message is not: `tclaude backup status` says how many places look
like a credential.

| Key | Default | Meaning |
|---|---|---|
| `git.enabled` | `false` | Update the copy on schedule |
| `git.repository` | | A new or empty local folder outside `~/.tclaude`, or a Git repository with nothing in it yet. Only tclaude writes to it |
| `git.every` | `1h` | Time between updates, at least `5m` |
| `git.push` | `false` | Also push each time to the repository's remote `origin`. Add it first: `git init` the folder and `git remote add origin …`. Whoever hosts it can read everything in it |

`tclaude backup run --git` updates it now. The copy has agents, groups,
messages and boards, but **no conversations, files, harness settings or
federation identity**: it does not replace the encrypted backup. To restore
from it, or from a clone:

```bash
tclaude backup restore --git /mnt/backup-disk/tclaude-readable
```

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
3. Bring back the working folders it lists. Where one came from Git, it prints
   the command.
4. Log in to your harnesses, run `tclaude setup`, and start tclaude. It is
   **held**: you can look at everything, but it launches no agents, runs no
   schedules, does not connect to federation and refuses changes. A restart or
   an update does not end that.
5. When the old machine is gone for good:

    ```bash
    tclaude backup release-hold --old-machine-is-gone
    ```

Release only then. Both machines have the same identity: with two of them
running, each schedule fires twice and federation peers see one node in two
places.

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
