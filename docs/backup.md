# Backup

`tclaude backup` copies every agent and group on this machine to an encrypted
repository: agent ids, conversations, groups, members, owners, permissions,
schedules, task boards and inboxes, for offline agents too. It is off until you
turn it on, and only you can use it: agents cannot.

Storage is done by [restic](https://restic.net), which you install yourself.
It encrypts everything, stores only what changed, and can write to a folder, a
server over SSH, or S3-compatible storage.

## Set it up

1. Install restic (`apt install restic`, `brew install restic`).
2. Choose a password and store it in a file only you can read. **Keep a copy of
   it off this machine**: without it, nobody can read the backup.
3. Add this to `~/.tclaude/data/config.json`:

    ```json
    "backup": {
      "enabled": true,
      "repository": "/mnt/backup-disk/tclaude",
      "password_file": "~/.config/tclaude-backup-password"
    }
    ```

4. Take the first backup: `tclaude backup run`.

A repository on the same disk protects against mistakes, not against losing the
machine.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Run backups on schedule. `tclaude backup run` works without it |
| `repository` | | A folder, or any [restic address](https://restic.readthedocs.io/en/stable/030_preparing_a_new_repo.html) |
| `password_file` | | File holding the repository's password |
| `password_command` | | Program that prints the password, instead of a file. It runs without a shell |
| `every` | `1h` | Time between backups, at least `5m` |
| `extra_folders` | | Folders inside your home folder to include, such as `["~/notes"]`: work that is in no Git repository |
| `keep` | 24 hourly, 7 daily, 5 weekly, 12 monthly | How many backups to keep, as `{"hourly": 24, "daily": 7, "weekly": 5, "monthly": 12}` |

Changes take effect within a minute, without a restart.

## Use it

```bash
tclaude backup run                   # take a backup now
tclaude backup status                # last good backup and any trouble
tclaude backup ls                    # what is in the repository
tclaude backup check                 # look for damage
tclaude backup check --read-data 10% # also read back a tenth of the data
```

When three backups in a row fail, or the last good one is more than a day old,
you get one message in **Messages**. `tclaude backup status` then exits with 1.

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
- Uncommitted or unpushed work in your repositories and worktrees, unless they
  are in an extra folder.
- Codex's `thread_history_*.sqlite` and logs. Its conversations are in.
