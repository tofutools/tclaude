# Run the fleet

Start with one node. Check its version and available harnesses, apply the change there
and verify that it reconnects before updating the rest.

For a missing or stolen signing key, go straight to [identity
recovery](#identity-rotation-and-key-loss-recovery).

## Updating local and linked nodes

Check the target first. The peer downloads its own release. Existing tmux sessions
continue while agentd restarts. Restart a standalone hub separately after replacing its
binary.

In the dashboard:

1. Select the target node and open **Config → Installation → Updates**.
2. Check how tclaude was installed before updating. An update can replace local changes to a development build.

![Inspect the installed binary and update method](assets/fguide-update.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude update --node laptop --check
tclaude update --node laptop --apply
# If the new version fails
tclaude update --node laptop --rollback
```

</details>

Remote updates need `node.update` across the machine. Rollback uses the verified backup
and refuses to overwrite a binary changed outside the updater.

## How tclaude updates itself

In the dashboard:

1. Choose a method in **Config → Installation → Updates** and test it.
2. Enable a schedule or an update on start. Review the settings before saving.
3. To let a peer change the schedule, review `node.update.settings` separately.

![Preview startup and scheduled updates](assets/fguide-schedule.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude update config show
tclaude update config set method release
tclaude update config set weekday sunday
tclaude update config set window 03:00-05:00
tclaude update config set schedule weekly
```

</details>

## Remote Config tab

Open the peer's **Config** and check its name before saving. Secrets are hidden. If
someone changed the settings while you were editing, reload and review their changes
before retrying.

Every editor needs `node.config.read` plus a grant for the area they change.

| Grant | What you're handing over |
|---|---|
| `node.config.write` | General settings such as logs and display |
| `node.config.agents` | Agent permissions, sandbox choices and retention |
| `node.config.network` | Network access, routes and operator tokens |
| `node.config.credentials` | Credential proxies and keys |

### Changing a linked node's config

Use the peer label or instance ID. Read the current value first. Clearing an override
restores the default.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude config get --node bob               # every key set there
tclaude config get agent --node bob         # agent and the keys under it
tclaude config set log_level warn --node bob
tclaude config set capacity.max_live_agents 12 --node bob
tclaude config clear log_level --node bob   # back to its default
```

</details>

Keep shell commands, hub identity and remote script acceptance under local control.
**A peer with network write access can change operator tokens.** Review that grant as
carefully as dashboard access.

## Custom update scripts

Put machine-specific maintenance under `updates` in `~/.tclaude/data/config.json`. Keep
the check read-only and make the update safe to repeat. Review scripts locally before
enabling them. A peer with update rights may trigger them as the daemon user.

```json
{
  "updates": {
    "scripts": [
      {
        "name": "dotfiles",
        "status": "git -C ~/dotfiles status -sb",
        "update": "git -C ~/dotfiles pull --ff-only"
      }
    ]
  }
}
```

Peers with `node.update` can see script text and output. Keep secrets out of both.

## Installing and updating harnesses

Check [availability](#harness-availability) first. Use `tclaude harness install codex
--node laptop` to run the npm recipe as the daemon user. Remote installation takes
`node.harnesses.install`. If the version still looks old, check for another executable
earlier on PATH.

Install rights and login sharing are separate. If the harness starts but asks for
a login, sign in on the target or [push a credential](#standalone-credential-push-and-restore).

## Standalone credential push and restore

**Only push a login to a machine you trust with the account.** This copies file-based
credentials. The receiving machine needs `node.credentials.receive`. List backups and
use the backup ID to undo a push.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude harness credentials push codex --node laptop --confirm-share
tclaude harness credentials ls codex --node laptop
tclaude harness credentials restore codex --node laptop --backup BACKUP_ID
```

</details>

Restoring a backup replaces the login on the target. Revoke a leaked credential
with the provider too.

## Harness availability

Check what the daemon can launch. Refresh after an install. For a remote inventory, ask
for `node.harnesses.read`.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude harness ls
tclaude harness ls --refresh --json
tclaude harness ls --node bob --json
tclaude federation grant bob node.harnesses.read
```

</details>

## Operator scripts on nodes

**`node.exec` gives full command execution as the daemon user.** The receiver must also
enable `accept_remote_scripts` locally, even for an unrestricted peer. Review the file
and test on one machine before adding targets.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation scripts --accept-remote on
# From the authorized machine
tclaude federation run --node laptop --file maintenance.sh --timeout 2m
tclaude federation run --node laptop --job JOB_ID --log stdout
```

</details>

## Identity rotation and key-loss recovery

**Still have the key?** Preview rotation, publish the successor and check progress.
Older peers and hubs may need pairing again.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation identity rotate             # preview consequences
tclaude federation identity rotate --apply     # stage and publish successor
tclaude federation identity rotations          # local and peer transition state
```

</details>

**Lost the key?** Ordinary startup stops to protect your old identity. Create a
replacement explicitly. Verify its new fingerprint over a separate channel before
restoring access on the hub and each peer. Review inherited permissions, especially
unrestricted trust.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation identity recover-local              # preview
tclaude federation identity recover-local --apply      # new ID and fingerprint
```

</details>

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude-hub identity recover OLD_ID NEW_ID --db /path/hub.sqlite
tclaude-hub identity recover OLD_ID NEW_ID --db /path/hub.sqlite \
  --fingerprint NEW_FINGERPRINT --apply

tclaude federation identity recover-peer OLD_ID NEW_ID
tclaude federation identity recover-peer OLD_ID NEW_ID \
  --fingerprint NEW_FINGERPRINT --apply
```

</details>

**Suspect theft?** A thief can sign a rotation. Revoke the old identity on each trusting
peer and on the hub. If a successor already took over, revoke that ID too. Pair a
verified replacement and restore only the intended access.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude federation identity revoke-old OLD_ID --apply
tclaude-hub identity revoke-old OLD_ID --db /path/hub.sqlite --apply
```

</details>
